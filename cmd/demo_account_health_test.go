package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/serv/v3"
	"go.uber.org/zap"
)

// demoAccountHealthRow is one account as the accounts → account_health join
// returns it.
type demoAccountHealthRow struct {
	ID     int    `json:"id"`
	Name   string `json:"name"`
	Health *struct {
		Health        string `json:"health"`
		Owner         string `json:"executive_owner"`
		OpenRiskCount int    `json:"open_risk_count"`
	} `json:"account_health"`
}

// bootPlainDemo boots a demo project the way `deeporg serve --demo` does —
// setup reads the config, StartDemo provisions, the service runs over the
// databases StartDemo opened — and returns the base URL it answers on. No eval
// harness is involved, so nothing here serves the account-health API except
// what demo boot itself starts.
func bootPlainDemo(t *testing.T, project string) string {
	t.Helper()
	originalPath, originalConf, originalDB, originalOpened, originalLog := cpath, conf, db, dbOpened, log
	t.Cleanup(func() {
		cpath, conf, db, dbOpened, log = originalPath, originalConf, originalDB, originalOpened, originalLog
	})
	t.Setenv("GO_ENV", "dev")
	log = zap.NewNop().Sugar()

	// StartDemo reads the command globals, so it takes the same lock every
	// other provisioning path in this package takes.
	demoBootMu.Lock()
	cpath, conf = project, nil
	setup(cpath)
	demo, err := StartDemo(context.Background(), nil, io.Discard)
	bootConf := conf
	demoBootMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cleanupAll(context.Background(), demo.Cleanups) })

	service, err := serv.NewGraphJinService(bootConf,
		serv.OptionSetDatabases(demo.Databases),
		serv.OptionSetRuntimeSchemaDDLDir(demoRuntimeSchemaDDLDir()),
		serv.OptionSetZapLogger(zap.NewNop()),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	mux := http.NewServeMux()
	if err := service.Attach(mux); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server.URL
}

// queryDemoAccountHealth runs a query against a booted demo and returns the
// accounts rows together with the raw body, which carries any error.
func queryDemoAccountHealth(t *testing.T, baseURL, query string) ([]demoAccountHealthRow, string) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"query": query})
	request, err := http.NewRequest(http.MethodPost, baseURL+"/api/v1/graphql", bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	// The demo's dev config trusts header identity, and the API source is
	// closed to an anonymous caller.
	request.Header.Set("X-User-ID", "demo-user")
	request.Header.Set("X-User-Role", "user")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close() //nolint:errcheck
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Data struct {
			Accounts []demoAccountHealthRow `json:"accounts"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("undecodable response: %s", raw)
	}
	return decoded.Data.Accounts, string(raw)
}

// TestPlainDemoServesAccountHealthAPI pins that a demo booted outside the eval
// harness can read the API source its own config lists.
//
// It could not: only the eval harness served the account-health fixture, so
// under `deeporg serve --demo` the join failed with "remote field
// account_health: openapi: GET getAccountHealth transport error" while the
// catalog went on advertising the table. An agent shown that table for a
// question queried it and failed, in 12 of 43 runs of one measurement.
//
// The values are written out rather than read from the fixture on purpose: the
// benchmark's cross-source tasks are graded against them, so a change to the
// fixture should have to be made twice.
func TestPlainDemoServesAccountHealthAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	baseURL := bootPlainDemo(t, project)

	// The query the benchmark's own oracle runs for account 1.
	rows, raw := queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {eq: 1}}, limit: 1) { name account_health { health executive_owner open_risk_count } } }`)
	if strings.Contains(raw, `"errors"`) {
		t.Fatalf("the plain demo cannot read its own account-health API: %s", raw)
	}
	if len(rows) != 1 || rows[0].Health == nil {
		t.Fatalf("account 1 came back without account_health: %s", raw)
	}
	if rows[0].Name != "Meridian Robotics" || rows[0].Health.Health != "red" || rows[0].Health.OpenRiskCount != 4 || rows[0].Health.Owner != "Avery Chen" {
		t.Fatalf("account 1 should be Meridian Robotics, red, 4 open risks, owned by Avery Chen: %s", raw)
	}

	rows, raw = queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {in: [1, 2, 3, 4]}}, order_by: {id: asc}) { id account_health { health open_risk_count } } }`)
	if strings.Contains(raw, `"errors"`) {
		t.Fatalf("reading all four fixture accounts failed: %s", raw)
	}
	want := []struct {
		health string
		risks  int
	}{{"red", 4}, {"green", 0}, {"yellow", 1}, {"red", 3}}
	if len(rows) != len(want) {
		t.Fatalf("want %d accounts, got %d: %s", len(want), len(rows), raw)
	}
	for index, expected := range want {
		row := rows[index]
		if row.ID != index+1 || row.Health == nil || row.Health.Health != expected.health || row.Health.OpenRiskCount != expected.risks {
			t.Fatalf("account %d should be %s with %d open risks: %s", index+1, expected.health, expected.risks, raw)
		}
	}
}

// TestPlainDemoKeepsOperatorAccountHealthAPI pins the other half: the demo
// serves the fixture only while the config still names the shipped address. An
// operator who points base_url at their own server keeps getting their own
// server's answers.
func TestPlainDemoKeepsOperatorAccountHealthAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("embedded service integration")
	}
	own := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"account_id": 1, "health": "blue", "executive_owner": "Operator Own", "open_risk_count": 9}`)
	}))
	defer own.Close()

	project := t.TempDir()
	if err := extractDefaultDemo(project); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(project, "dev.yml")
	config, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(config, []byte("base_url: "+demoAccountHealthBaseURL)) {
		t.Fatalf("the demo config no longer names %s; the fixture would never start", demoAccountHealthBaseURL)
	}
	config = bytes.Replace(config, []byte("base_url: "+demoAccountHealthBaseURL), []byte("base_url: "+own.URL), 1)
	if err := os.WriteFile(configPath, config, 0o644); err != nil {
		t.Fatal(err)
	}
	baseURL := bootPlainDemo(t, project)

	rows, raw := queryDemoAccountHealth(t, baseURL,
		`query { accounts(where: {id: {eq: 1}}, limit: 1) { name account_health { health executive_owner open_risk_count } } }`)
	if len(rows) != 1 || rows[0].Health == nil {
		t.Fatalf("account 1 came back without account_health: %s", raw)
	}
	if rows[0].Health.Health != "blue" || rows[0].Health.OpenRiskCount != 9 {
		t.Fatalf("the demo answered from its fixture instead of the operator's server: %s", raw)
	}
}
