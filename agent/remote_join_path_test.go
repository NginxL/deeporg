package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Run 969337b6 counted 32 top-level account_health queries, every one an error:
// the table is an API join with no rows of its own, GraphJin knew the only route in
// was through accounts, and the SQL error said neither. Several episodes burned
// their whole step budget on it. These tests pin the redirection.

type remoteJoinRuntime struct {
	fakeRuntime
	execCalls int
	queries   []string
}

func (r *remoteJoinRuntime) ExecuteGraphQL(_ context.Context, args map[string]any) (any, error) {
	query, _ := args["query"].(string)
	r.queries = append(r.queries, query)
	// The fake used to count calls without reading the query. That is exactly
	// how a repair with the braces dropped from its where argument — `where:
	// name: {eq: "x"}` — passed every test in this file and then reached seven
	// benchmark episodes labelled "execute exactly as given". A stand-in for a
	// GraphQL endpoint has to reject what a GraphQL endpoint rejects.
	if err := checkGraphQLParses(query); err != nil {
		return nil, err
	}
	r.execCalls++
	return map[string]any{"data": map[string]any{"accounts": []any{map[string]any{
		"name": "Meridian Robotics", "account_health": map[string]any{"health": "red", "open_risk_count": 4},
	}}}}, nil
}

// checkGraphQLParses applies the two things a parser would reject on to any
// string this package hands a model as ready to run: delimiters must balance,
// and every argument value must actually be a value. A bare name where a value
// belongs, followed by its own colon, is an object that lost its braces.
func checkGraphQLParses(query string) error {
	if strings.TrimSpace(query) == "" {
		return fmt.Errorf("empty query")
	}
	if strings.ContainsAny(query, "<>") {
		return fmt.Errorf("placeholder text is not executable: %s", query)
	}
	closers := map[byte]byte{'}': '{', ')': '(', ']': '['}
	var open []byte
	for i := 0; i < len(query); i++ {
		switch c := query[i]; c {
		case '"':
			for i++; i < len(query); i++ {
				if query[i] == '\\' {
					i++
					continue
				}
				if query[i] == '"' {
					break
				}
			}
			if i >= len(query) {
				return fmt.Errorf("unterminated string: %s", query)
			}
		case '{', '(', '[':
			open = append(open, c)
		case '}', ')', ']':
			if len(open) == 0 || open[len(open)-1] != closers[c] {
				return fmt.Errorf("unbalanced %q at %d: %s", string(c), i, query)
			}
			open = open[:len(open)-1]
		case ':':
			value := i + 1
			for value < len(query) && (query[value] == ' ' || query[value] == '\t' || query[value] == '\n') {
				value++
			}
			end := value
			for end < len(query) && isGraphQLNameContinue(query[end]) {
				end++
			}
			if end == value {
				continue
			}
			next := end
			for next < len(query) && (query[next] == ' ' || query[next] == '\t' || query[next] == '\n') {
				next++
			}
			if next < len(query) && query[next] == ':' {
				return fmt.Errorf("argument value at %d lost its braces (%q is a key, not a value): %s", value, query[value:end], query)
			}
		}
	}
	if len(open) != 0 {
		return fmt.Errorf("unclosed %q: %s", string(open[len(open)-1]), query)
	}
	return nil
}

// TestCheckGraphQLParsesCatchesTheDroppedBraces pins the checker itself: a test
// helper that silently accepts everything is how the original bug survived.
func TestCheckGraphQLParsesCatchesTheDroppedBraces(t *testing.T) {
	broken := `query { accounts(where: name: {eq: "Meridian Robotics"}, limit: 20) { id name } }`
	if err := checkGraphQLParses(broken); err == nil {
		t.Fatal("the shipped round-2 shape must not be accepted")
	}
	for _, good := range []string{
		`query { accounts(where: {name: {eq: "Meridian Robotics"}}, limit: 20) { id name account_health { health } } }`,
		`query { accounts(where: {and: [{plan: {eq: "pro"}}, {status: {eq: "active"}}]}) { id } }`,
		`query { accounts { id alias: name other: plan } }`,
		`query { accounts(where: {name: {eq: "a: b"}}) { id } }`,
	} {
		if err := checkGraphQLParses(good); err != nil {
			t.Fatalf("valid query rejected: %v", err)
		}
	}
}

func remoteJoinTestRuntime(t *testing.T) (*protocolRuntime, *remoteJoinRuntime) {
	t.Helper()
	base := &remoteJoinRuntime{}
	runtime := newProtocolRuntime(base, "How healthy is Meridian Robotics right now?", "", 8, nil, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.catalogDetails = []string{"table:app:main.account_health"}
	// Register the join the way a live run does: through the relationship card.
	runtime.state.recordCatalogRows(map[string]any{"cards": []any{map[string]any{
		"id":            "relationship:app:main.account_health.__account_health_id->app:main.accounts.id",
		"kind":          "relationship",
		"source":        "remote_join",
		"evidence_json": `{"FromTableName":"account_health","ToTableName":"accounts","Source":"remote_join"}`,
	}}})
	return runtime, base
}

func TestTopLevelRemoteJoinIsRedirected(t *testing.T) {
	runtime, base := remoteJoinTestRuntime(t)

	_, err := runtime.ExecuteGraphQL(context.Background(),
		map[string]any{"query": `query { account_health(where: {account_id: {eq: 1}}) { health open_risk_count } }`})
	if err == nil {
		t.Fatal("the doomed top-level query must throw")
	}
	if base.execCalls != 0 {
		t.Fatalf("the doomed top-level query must not execute, calls=%d", base.execCalls)
	}
	for _, want := range []string{"did NOT execute", "nested under accounts", "accounts(where:"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the exception must carry %q: %v", want, err)
		}
	}
	// The route is named; the query is the model's to write. A rewrite with a
	// grafted or guessed filter is never handed back.
	if strings.Contains(err.Error(), "exactly as given") || strings.Contains(err.Error(), "account_id: {eq: 1}") {
		t.Fatalf("the exception must not carry a rewritten query: %v", err)
	}
	found := false
	for _, violation := range runtime.state.violations {
		if violation.Code == "remote_join_path_required" && violation.Blocking {
			found = true
		}
	}
	if !found {
		t.Fatalf("the interception should record its violation: %+v", runtime.state.violations)
	}

	// The nested route executes untouched, and its success discharges the guard.
	if _, err := runtime.ExecuteGraphQL(context.Background(),
		map[string]any{"query": `query { accounts(where: {id: {eq: 1}}) { name account_health { health open_risk_count } } }`}); err != nil {
		t.Fatalf("nested join should execute: %v", err)
	}
	if base.execCalls != 1 {
		t.Fatalf("nested join should reach the runtime once, calls=%d", base.execCalls)
	}
	if runtime.state.hasBlockingViolation() {
		t.Fatal("a successful nested execution must discharge the interception")
	}
}

// TestRemoteJoinInterceptionStaysScoped keeps ordinary tables and unknown roots
// out of its reach: only a table a remote_join relationship names is join-only.
func TestRemoteJoinInterceptionStaysScoped(t *testing.T) {
	runtime, base := remoteJoinTestRuntime(t)

	if _, err := runtime.ExecuteGraphQL(context.Background(),
		map[string]any{"query": `query { accounts(where: {id: {eq: 1}}) { name } }`}); err != nil {
		t.Fatalf("an ordinary table must not be intercepted: %v", err)
	}
	if base.execCalls != 1 {
		t.Fatalf("ordinary query should execute, calls=%d", base.execCalls)
	}

	// A run that never saw the relationship card has nothing to intercept with.
	bare := &remoteJoinRuntime{}
	plain := newProtocolRuntime(bare, "How healthy is Meridian?", "", 8, nil, nil, CatalogSearchFeatures{})
	plain.state.seedOK = true
	plain.state.modelDiscoveryAction = true
	plain.state.catalogDetails = []string{"table:app:main.account_health"}
	if _, err := plain.ExecuteGraphQL(context.Background(),
		map[string]any{"query": `query { account_health { health } }`}); err != nil {
		t.Fatalf("without the relationship card the query passes through: %v", err)
	}
	if bare.execCalls != 1 {
		t.Fatalf("unregistered root should execute, calls=%d", bare.execCalls)
	}
}

// TestRemoteJoinRegistersFromEdges pins the wider registration path. Run baa86d61
// armed the redirect in 3 episodes via relationship cards while 19 doomed
// top-level queries ran in episodes that had inspected the table detail — which
// carries the same join in edges_json — but never the relationship card itself.
func TestRemoteJoinRegistersFromEdges(t *testing.T) {
	got := relationshipIDsInText(`{"edges":[{"id":"relationship:app:main.account_health.__account_health_id->app:main.accounts.id","kind":"relationship"},{"id":"relationship:app:main.invoices.account_id->app:main.accounts.id"}]}`)
	if len(got) != 2 || !strings.Contains(got[0], "account_health") {
		t.Fatalf("edge scan = %v", got)
	}
	// The live payload spells the arrow -\u003e: Go's JSON encoder escapes > inside
	// string content, and the first scanner version cut the id at the backslash.
	escaped := relationshipIDsInText(`[{"id":"edge:relationship:app:main.account_health.__account_health_id-\u003eapp:main.accounts.id","kind":"served_under"}]`)
	if len(escaped) != 1 {
		t.Fatalf("escaped-arrow scan = %v", escaped)
	}
	if from, parent, ok := parseRemoteJoinRelationshipID(escaped[0]); !ok || from != "account_health" || parent != "accounts" {
		t.Fatalf("escaped-arrow parse = %q %q %v", from, parent, ok)
	}

	base := &remoteJoinRuntime{}
	runtime := newProtocolRuntime(base, "How healthy is Meridian Robotics right now?", "", 8, nil, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.catalogDetails = []string{"table:app:main.account_health"}
	// Only the table card, as a detail response: no relationship card anywhere.
	runtime.state.recordCatalogRows(map[string]any{"cards": []any{map[string]any{
		"id":         "table:app:main.account_health",
		"kind":       "table",
		"table_name": "account_health",
		"edges_json": `[{"id":"relationship:app:main.account_health.__account_health_id->app:main.accounts.id","kind":"relationship"}]`,
	}}})

	_, err := runtime.ExecuteGraphQL(context.Background(),
		map[string]any{"query": `query { account_health { health } }`})
	if err == nil || !strings.Contains(err.Error(), "nested under accounts") {
		t.Fatalf("the interception must throw and name the parent: %v", err)
	}
	if base.execCalls != 0 {
		t.Fatalf("the doomed query must not execute, calls=%d", base.execCalls)
	}
	// The ordinary foreign-key edge in the same payload must register nothing:
	// invoices is a real table, freely queryable at the top level.
	if _, joined := runtime.state.remoteJoinParents["invoices"]; joined {
		t.Fatal("an ordinary foreign-key edge must not mark its table join-only")
	}
}
