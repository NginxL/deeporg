package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dosco/graphjin/core/v3"
)

// A failed payments insert with created_at (real column: recorded_at) retried
// the identical query until the duplicate guard locked it out, because the
// recovery neither resolved the mutation's table nor named its columns. These
// tests pin the three repairs: mutation roots resolve to catalog ids, the
// recovery carries a machine-readable kind, and unknown-column failures name
// the table's real columns from the catalog.

func TestExecutionRecoveryNamesMutationTargetTables(t *testing.T) {
	state := newDiscoveryState("Record payment DEEPORG-PAY-002 for invoice 2.")
	state.catalogIDs["table:app:main.payments"] = true

	recovery := executionRecovery(state, `mutation { payments(insert: { id: 900002, invoice_id: 2 }) { id } }`)
	if recovery["kind"] != "execution_error" || recovery["code"] != "execution_error" {
		t.Fatalf("execution recovery must carry its kind for summaries and replay: %v", recovery)
	}
	next, _ := recovery["next"].(map[string]any)
	args, _ := next["args"].(map[string]any)
	ids, _ := args["ids"].([]any)
	if len(ids) == 0 || ids[0] != "table:app:main.payments" {
		t.Fatalf("a failed write must name its table's catalog id: %v", next)
	}
}

// paymentsColumnRuntime fails the write with a chosen engine error and serves
// payments column cards, the way the live catalog does.
type paymentsColumnRuntime struct {
	fakeRuntime
	errorMessage string
	catalogCalls int
}

func (r *paymentsColumnRuntime) ExecuteGraphQL(_ context.Context, args map[string]any) (any, error) {
	return map[string]any{"errors": []any{map[string]any{"message": r.errorMessage}}}, nil
}

func (r *paymentsColumnRuntime) QueryCatalog(_ context.Context, args map[string]any) (any, error) {
	r.catalogCalls++
	if table, _ := args["table"].(string); table != "payments" {
		return map[string]any{"cards": []any{}}, nil
	}
	cards := []any{}
	for _, column := range []string{"id", "invoice_id", "amount_cents", "reference", "recorded_at"} {
		cards = append(cards, map[string]any{
			"id": "column:app:main.payments." + column, "kind": "column", "table_name": "payments",
		})
	}
	return map[string]any{"cards": cards}, nil
}

func TestExecutionRecoveryNamesRealColumnsOnUnknownColumn(t *testing.T) {
	for _, errorMessage := range []string{
		`insert: column: 'payments.created_at' not found`,
		`NOT NULL constraint failed: payments.recorded_at`,
	} {
		base := &paymentsColumnRuntime{errorMessage: errorMessage}
		profile := &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataInsert}}
		runtime := newProtocolRuntime(base, "Record payment DEEPORG-PAY-002.", "", 8, profile, nil, CatalogSearchFeatures{})
		runtime.state.seedOK = true
		runtime.state.modelDiscoveryAction = true
		runtime.state.tablesDetailed["payments"] = true
		runtime.state.catalogDetails = []string{"table:app:main.payments"}

		_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
			"query": `mutation { payments(insert: { id: 900002, invoice_id: 2, created_at: "2027-01-15T12:00:00Z" }) { id } }`,
		})
		if err == nil {
			t.Fatalf("%q: a dataless engine failure must throw", errorMessage)
		}
		for _, want := range []string{"did NOT return data", errorMessage, "recorded_at"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("%q: the exception must name the real columns, missing %q: %v", errorMessage, want, err)
			}
		}
		if strings.Contains(err.Error(), "exactly as given") {
			t.Fatalf("%q: the exception must not hand back a guessed write: %v", errorMessage, err)
		}
		if columns, ok := runtime.state.tableColumnNames["payments"]; !ok || len(columns) != 5 {
			t.Fatalf("%q: column names must be cached for the run: %v", errorMessage, runtime.state.tableColumnNames)
		}
	}
}

func TestExecuteResultFromCorePrefersStructuredErrors(t *testing.T) {
	// Mirrors what core returns on a compile failure: err non-nil AND
	// res.Errors populated with repair extensions.
	compileErr := errors.New("column: 'payments.created_at' not found")
	res := &core.Result{Errors: []core.Error{{
		Message:    compileErr.Error(),
		Extensions: map[string]any{"graphjin_repair": map[string]any{"kind": "column_not_found"}},
	}}}
	out := executeResultFromCore(res, compileErr)
	if len(out.Errors) != 1 {
		t.Fatalf("structured errors must survive, got %+v", out.Errors)
	}
	if out.Errors[0].Extensions == nil {
		t.Fatalf("extensions (graphjin_repair) must survive: %+v", out.Errors[0])
	}
	// Without structured errors the message fallback remains.
	fallback := executeResultFromCore(nil, compileErr)
	if len(fallback.Errors) != 1 || fallback.Errors[0].Message != compileErr.Error() {
		t.Fatalf("nil result must fall back to the plain message: %+v", fallback.Errors)
	}
}

// A NOT NULL failure on a write whose keys are all real columns names a
// column that exists and was left empty. The recovery used to call it
// nonexistent while listing it among the table's columns
// ("account_id does not exist on support_tickets; its columns are:
// account_id, ..."), which sent the model looking for a column it already had.
func TestExecutionRecoveryNamesMissingRequiredValue(t *testing.T) {
	for _, errorMessage := range []string{
		`NOT NULL constraint failed: payments.recorded_at`,
		`ERROR: null value in column "recorded_at" of relation "payments" violates not-null constraint (SQLSTATE 23502)`,
		`Error 1048 (23000): Column 'recorded_at' cannot be null`,
	} {
		base := &paymentsColumnRuntime{errorMessage: errorMessage}
		profile := &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataInsert}}
		runtime := newProtocolRuntime(base, "Record payment DEEPORG-PAY-002.", "", 8, profile, nil, CatalogSearchFeatures{})
		runtime.state.seedOK = true
		runtime.state.modelDiscoveryAction = true
		runtime.state.tablesDetailed["payments"] = true
		runtime.state.catalogDetails = []string{"table:app:main.payments"}

		_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
			"query": `mutation { payments(insert: { id: 900002, invoice_id: 2, amount_cents: 500 }) { id } }`,
		})
		if err == nil {
			t.Fatalf("%q: a dataless engine failure must throw", errorMessage)
		}
		text := err.Error()
		if strings.Contains(text, "does not exist") {
			t.Fatalf("%q: a required column was called nonexistent: %v", errorMessage, text)
		}
		for _, want := range []string{"payments.recorded_at no value", "amount_cents, reference, recorded_at"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%q: missing %q: %v", errorMessage, want, text)
			}
		}
		if strings.Contains(text, "repaired_query") {
			t.Fatalf("%q: a write with only real keys has nothing to rename: %v", errorMessage, text)
		}
	}
}

// A read that names a column the table lacks is told the table's real
// columns and nothing else. It used to be handed a rewrite to the nearest
// name, to "execute exactly as given", which was never compiled: for
// sum(expr: { mul: [quantity, products.price] }) it guessed product_id, the
// rewrite failed too, and the agent resent it until the time limit.
func TestExecutionRecoveryGivesAReadTheColumnsNotAGuess(t *testing.T) {
	base := &paymentsColumnRuntime{errorMessage: `column: 'payments.amount' not found`}
	runtime := newProtocolRuntime(base, "How much was paid?", "", 8, &CapabilityProfile{RoleClass: "user"}, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.tablesDetailed["payments"] = true
	runtime.state.catalogDetails = []string{"table:app:main.payments"}

	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `query { payments { id amount } }`,
	})
	if err == nil {
		t.Fatal("a dataless engine failure must throw")
	}
	text := err.Error()
	if !strings.Contains(text, "id, invoice_id, amount_cents, reference, recorded_at") {
		t.Fatalf("the table's real columns are missing: %v", text)
	}
	for _, guess := range []string{"exactly as given", "repaired_query", "amount_cents } }"} {
		if strings.Contains(text, guess) {
			t.Fatalf("a read was handed a guessed rewrite (%q): %v", guess, text)
		}
	}
}

// A watch whose subscription names a column its table lacks used to be told
// only to inspect the watch contract and catalog ids, while a failed write got
// the table's real columns. The column the watch got wrong lives in the
// embedded subscription, so the columns named are that table's, never
// gj_watch's own.
func TestFailedWatchNamesItsSubscriptionTablesColumns(t *testing.T) {
	for _, errorMessage := range []string{
		`gj_watch subscription probe failed: field 'created_at' is not a column or a function`,
		`gj_watch subscription probe failed: column: 'payments.created_at' not found`,
	} {
		base := &paymentsColumnRuntime{errorMessage: errorMessage}
		runtime := newProtocolRuntime(base, "Watch for new payments.", "", 8, profileWithRoleAndRoots("user", systemRootWatch), nil, CatalogSearchFeatures{})
		runtime.state.seedOK = true
		runtime.state.modelDiscoveryAction = true
		runtime.state.catalogIDs["help:watches"] = true
		runtime.state.catalogIDs["table:app:main.payments"] = true
		runtime.state.catalogDetails = []string{"help:watches", "table:app:main.payments"}

		_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
			"query": `mutation { gj_watch(insert: {name: "new_payments", query: "subscription($cursor: Cursor) { payments(first: 25, after: $cursor) { id created_at } payments_cursor }"}) { id } }`,
		})
		if err == nil {
			t.Fatalf("%q: the failed watch must throw", errorMessage)
		}
		text := err.Error()
		for _, want := range []string{`"created_at" does not exist on payments`, "amount_cents, reference, recorded_at"} {
			if !strings.Contains(text, want) {
				t.Fatalf("%q: missing %q: %v", errorMessage, want, text)
			}
		}
		if ids := runtime.state.pendingFailedCatalogIDs; !containsString(ids, "help:watches") {
			t.Fatalf("%q: the watch repair ids must survive: %v", errorMessage, ids)
		}
	}
}
