package core

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3/openapi"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type saasTransport func(*http.Request) (*http.Response, error)

func (f saasTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

type saasTracer struct {
	tracer
	client *http.Client
}

func (s saasTracer) NewHTTPClient() *http.Client { return s.client }

func TestCuratedSaaSAccountJoin(t *testing.T) {
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "saas.db"))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	_, err = db.Exec(`CREATE TABLE accounts (id INTEGER PRIMARY KEY, salesforce_account_id TEXT, zendesk_organization_id INTEGER);
		INSERT INTO accounts VALUES (1, '001A', 52)`)
	require.NoError(t, err)

	client := &http.Client{Transport: saasTransport(func(req *http.Request) (*http.Response, error) {
		var body string
		switch req.URL.Host + req.URL.RequestURI() {
		case "crm.example/services/data/v65.0/sobjects/Account/001A":
			body = `{"Id":"001A","Name":"Acme","OwnerId":"005A"}`
		case "support.example/api/v2/organizations/52/tickets?page%5Bsize%5D=100":
			body = `{"tickets":[{"id":15,"status":"closed","subject":"Done"}],"links":{"next":"?page%5Bafter%5D=15"}}`
		case "support.example/api/v2/organizations/52/tickets?page%5Bafter%5D=15":
			body = `{"tickets":[{"id":16,"status":"open","subject":"Blocked"}],"links":{"next":null}}`
		default:
			return nil, fmt.Errorf("unexpected provider call: %s", req.URL)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	specDir, err := filepath.Abs(filepath.Join("..", "examples", "saas-openapi", "specs"))
	require.NoError(t, err)
	conf := &Config{
		DisableAllowList: true,
		Sources: []SourceConfig{
			{Name: DefaultDBName, Kind: "database", Type: "sqlite", Default: true, Access: SourceAccessConfig{Read: AccessModePublic}},
			{
				Name: "salesforce_api", Kind: "api", SpecsDir: specDir, Access: SourceAccessConfig{Read: AccessModePublic},
				Specs: map[string]openapi.SpecConfig{"salesforce": {
					BaseURL: "https://crm.example/services/data/v65.0",
					Joins: map[string]openapi.JoinConfig{"getSalesforceAccount": {
						ParentTable: "accounts", ParentColumn: "salesforce_account_id", Param: "record_id", ExposeAs: "salesforce_account",
					}},
				}},
			},
			{
				Name: "zendesk_api", Kind: "api", SpecsDir: specDir, Access: SourceAccessConfig{Read: AccessModePublic},
				Specs: map[string]openapi.SpecConfig{"zendesk": {
					BaseURL: "https://support.example",
					Joins: map[string]openapi.JoinConfig{"listZendeskOrganizationTickets": {
						ParentTable: "accounts", ParentColumn: "zendesk_organization_id", Param: "organization_id", ExposeAs: "zendesk_tickets",
					}},
					Operations: map[string]openapi.OperationOverride{"listZendeskOrganizationTickets": {
						ResultPath: "tickets", NextPagePath: "links.next", Defaults: map[string]string{"page[size]": "100"},
					}},
				}},
			},
		},
	}
	gj, err := NewGraphJin(conf, db, OptionSetTrace(&saasTracer{client: client}))
	require.NoError(t, err)
	res, err := gj.GraphQL(context.Background(), `query {
		accounts(id: 1) {
			id
			salesforce_account { Id Name OwnerId }
			zendesk_tickets(where: {status: {eq: "open"}}, order_by: {id: asc}) { id subject }
		}
	}`, nil, nil)
	require.NoError(t, err)
	require.Empty(t, res.Errors)
	require.JSONEq(t, `{"accounts":{"id":1,"salesforce_account":{"Id":"001A","Name":"Acme","OwnerId":"005A"},"zendesk_tickets":[{"id":16,"subject":"Blocked"}]}}`, string(res.Data))
}
