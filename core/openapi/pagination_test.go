package openapi

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type paginationTransport func(*http.Request) (*http.Response, error)

func (f paginationTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestCuratedSaaSOperations(t *testing.T) {
	specsDir := filepath.Join("..", "..", "examples", "saas-openapi", "specs")
	cfg := map[string]SpecConfig{
		"salesforce": {
			BaseURL: "https://crm.example/services/data/v65.0",
			Auth:    AuthConfig{Scheme: "bearer", Token: "crm-token"},
			Joins:   map[string]JoinConfig{"getSalesforceAccount": {ParentTable: "accounts", ParentColumn: "salesforce_account_id", Param: "record_id"}},
		},
		"zendesk": {
			BaseURL: "https://support.example",
			Auth:    AuthConfig{Scheme: "bearer", Token: "support-token"},
			Joins:   map[string]JoinConfig{"listZendeskOrganizationTickets": {ParentTable: "accounts", ParentColumn: "zendesk_organization_id", Param: "organization_id"}},
			Operations: map[string]OperationOverride{"listZendeskOrganizationTickets": {
				ResultPath: "tickets", NextPagePath: "links.next", MaxPages: 2, Defaults: map[string]string{"page[size]": "100"},
			}},
		},
	}
	loaded, err := Load(LoaderOptions{SpecsDir: specsDir}, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	client := &http.Client{Transport: paginationTransport(func(req *http.Request) (*http.Response, error) {
		path := req.URL.RequestURI()
		paths = append(paths, path)
		var body, wantAuth string
		switch path {
		case "/services/data/v65.0/sobjects/Account/001A":
			body, wantAuth = `{"Id":"001A","Name":"Acme"}`, "Bearer crm-token"
		case "/api/v2/organizations/52/tickets?page%5Bsize%5D=100":
			body, wantAuth = `{"tickets":[{"id":1}],"links":{"next":"https://support.example/api/v2/organizations/52/tickets?page%5Bafter%5D=2"}}`, "Bearer support-token"
		case "/api/v2/organizations/52/tickets?page%5Bafter%5D=2":
			body, wantAuth = `{"tickets":[{"id":2}],"links":{"next":null}}`, "Bearer support-token"
		default:
			return nil, fmt.Errorf("unexpected request URI: %s", path)
		}
		if req.Header.Get("Authorization") != wantAuth {
			t.Error("missing provider credential")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	runtime, warnings, err := NewRuntime(loaded.Registry, client)
	if err != nil || len(warnings) != 0 {
		t.Fatalf("runtime: %v, %v", err, warnings)
	}
	for _, tc := range []struct{ spec, operation, param, id, want string }{
		{"salesforce", "getSalesforceAccount", "record_id", "001A", `{"Id":"001A","Name":"Acme"}`},
		{"zendesk", "listZendeskOrganizationTickets", "organization_id", "52", `[{"id":1},{"id":2}]`},
	} {
		op, ok := runtime.Operation(tc.spec, tc.operation)
		if !ok || op.Mode != OpModeRowJoin {
			t.Fatalf("expected row join for %s, got %+v", tc.operation, op)
		}
		params, err := op.ResolveCallParams(map[string]string{tc.param: tc.id})
		if err != nil {
			t.Fatal(err)
		}
		caller, ok := runtime.Caller(tc.spec, tc.operation)
		if !ok {
			t.Fatalf("no caller for %s", tc.operation)
		}
		body, err := caller.Call(context.Background(), params)
		if err != nil || string(body) != tc.want {
			t.Fatalf("%s returned %s, %v", tc.operation, body, err)
		}
	}
	if len(paths) != 3 {
		t.Fatalf("requests = %v", paths)
	}
}

func TestPaginationFailsWithoutReturningPartialRows(t *testing.T) {
	for _, tc := range []struct {
		name     string
		pages    []string
		maxPages int
		maxBytes int64
		want     string
	}{
		{"origin", []string{`{"data":[1],"next":"https://elsewhere.example/items"}`}, 2, 0, "configured HTTP origin"},
		{"cycle", []string{`{"data":[1],"next":"/items"}`}, 2, 0, "repeated a pagination URL"},
		{"page cap", []string{`{"data":[1],"next":"?page=2"}`}, 1, 0, "exceeded max_pages"},
		{"total bytes", []string{`{"data":[1],"next":"?page=2"}`, `{"data":[2]}`}, 2, 32, "paginated response exceeds"},
		{"malformed next", []string{`{"data":[1],"next":42}`}, 2, 0, "expected a URL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts []string
			client := &http.Client{Transport: paginationTransport(func(req *http.Request) (*http.Response, error) {
				i := len(hosts)
				hosts = append(hosts, req.URL.Host)
				if i >= len(tc.pages) {
					return nil, fmt.Errorf("unexpected page request")
				}
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(tc.pages[i])), Header: make(http.Header)}, nil
			})}
			op := &OpDescriptor{OperationID: "items", Method: "GET", PathTemplate: "/items", ResultPath: []string{"data"},
				NextPagePath: []string{"next"}, MaxPages: tc.maxPages, MaxResponseBytes: tc.maxBytes}
			caller := NewCaller(op, "https://provider.example", noopAuth{}, newLimiter(ConcurrencyConfig{}), client)
			body, err := caller.Call(context.Background(), CallParams{})
			if body != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q and no partial data, got %s, %v", tc.want, body, err)
			}
			if !reflect.DeepEqual(hosts, makeHosts(len(tc.pages))) {
				t.Fatalf("hosts contacted: %v", hosts)
			}
		})
	}
}

func makeHosts(n int) []string {
	hosts := make([]string, n)
	for i := range hosts {
		hosts[i] = "provider.example"
	}
	return hosts
}
