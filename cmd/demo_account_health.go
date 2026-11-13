package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/dosco/graphjin/serv/v3"
)

// The saas-ops demo joins its accounts table to an account-health API (source
// account_health_api, examples/saas-ops/specs/account-health.yaml). That API is
// a fixture: no real service stands behind it, so whoever boots the demo has to
// serve it. The eval harness always did. `deeporg serve --demo` did not, so
// every account_health read there failed with a transport error while the
// catalog went on advertising the table, and agents were sent to a source that
// could only fail.
const (
	demoAccountHealthSource = "account_health_api"

	// demoAccountHealthBaseURL is the address the shipped config names. A spec
	// still pointing at it is one nobody else serves. Any other value is the
	// operator's own server and is left alone.
	//
	// The config file itself is not edited to say so: its hash is part of the
	// demo manifest, which is part of a benchmark run's dataset fingerprint.
	demoAccountHealthBaseURL = "http://127.0.0.1:18094"
)

// demoAccountHealthRecords is the one definition of the fixture, keyed by
// account id. The plain demo and the eval harness both serve it, and the
// benchmark's cross-source tasks are graded against what it returns.
func demoAccountHealthRecords() map[string]map[string]any {
	return map[string]map[string]any{
		"1": {"account_id": 1, "health": "red", "executive_owner": "Avery Chen", "open_risk_count": 4},
		"2": {"account_id": 2, "health": "green", "executive_owner": "Jordan Lee", "open_risk_count": 0},
		"3": {"account_id": 3, "health": "yellow", "executive_owner": "Morgan Diaz", "open_risk_count": 1},
		"4": {"account_id": 4, "health": "red", "executive_owner": "Sam Rivera", "open_risk_count": 3},
	}
}

// demoAccountHealthHandler answers GET /account-health/{account_id} from the
// fixture records.
func demoAccountHealthHandler() http.Handler {
	records := demoAccountHealthRecords()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id := strings.TrimPrefix(r.URL.Path, "/account-health/")
		value, ok := records[id]
		if !ok {
			http.Error(w, `{"error":"account not found"}`, http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(value)
	})
}

// startDemoAccountHealthAPI serves the fixture for a demo whose config still
// names the shipped address, and points those specs at the listener. It returns
// a nil cleanup when there is nothing to serve.
//
// The listener takes a free loopback port rather than the configured one, as
// the eval harness does. Two demos on one machine would otherwise share the
// first one's listener, and the second would lose its API when the first exits.
func startDemoAccountHealthAPI(config *serv.Config, status demoStatus) (func(context.Context) error, error) {
	if !demoAccountHealthUnserved(config) {
		return nil, nil
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("failed to start demo account-health API: %w", err)
	}
	server := &http.Server{Handler: demoAccountHealthHandler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			status.Emit("account-health", "failed", err.Error())
		}
	}()
	baseURL := "http://" + listener.Addr().String()
	setDemoAccountHealthBaseURL(config, baseURL, true)
	status.Emit("account-health", "serving", fmt.Sprintf("fixture API at %s (set base_url to use your own)", baseURL))
	return server.Shutdown, nil
}

// demoAccountHealthUnserved reports whether the config has an account-health
// spec still pointing at the address the demo ships with.
func demoAccountHealthUnserved(config *serv.Config) bool {
	if config == nil {
		return false
	}
	for _, source := range config.Core.Sources {
		if source.Name != demoAccountHealthSource {
			continue
		}
		for _, spec := range source.Specs {
			if isDemoAccountHealthBaseURL(spec.BaseURL) {
				return true
			}
		}
	}
	return false
}

func isDemoAccountHealthBaseURL(baseURL string) bool {
	return strings.TrimRight(strings.TrimSpace(baseURL), "/") == demoAccountHealthBaseURL
}

// setDemoAccountHealthBaseURL points the account-health source's specs at
// baseURL. With shippedOnly it skips a spec whose base_url is no longer the
// shipped address, so an operator's own server keeps receiving the calls.
//
// Both copies of a spec are written. sources[] is what a later renormalize
// rebuilds from; the per-spec map derived from it is what the engine reads once
// the sources have been normalized, which demo boot does before it gets here.
func setDemoAccountHealthBaseURL(config *serv.Config, baseURL string, shippedOnly bool) {
	if config == nil {
		return
	}
	for sourceIndex := range config.Core.Sources {
		source := &config.Core.Sources[sourceIndex]
		if source.Name != demoAccountHealthSource {
			continue
		}
		for name, spec := range source.Specs {
			if shippedOnly && !isDemoAccountHealthBaseURL(spec.BaseURL) {
				continue
			}
			spec.BaseURL = baseURL
			source.Specs[name] = spec
			if derived, ok := config.Core.OpenAPI[name]; ok && derived.SourceName == source.Name {
				derived.BaseURL = baseURL
				config.Core.OpenAPI[name] = derived
			}
		}
	}
}
