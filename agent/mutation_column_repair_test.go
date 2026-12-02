package agent

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Ten of fifteen action tasks in run c3-r2 were lost to the same episode shape:
// the model invented a column name, the engine rejected the write, and the
// model either resent the identical mutation until its step budget died or
// finalized "Successfully recorded..." over a database that never changed.
// These tests pin the two answers: the corrected mutation is computed and
// handed over, and a run whose writes all failed cannot report the work done.

// strictWriteRuntime fails like the real engine: a mutation naming an unknown
// column is rejected with the engine's own message, and only a fully-correct
// write lands. The recording fake this file used to rely on is how a broken
// repair shipped once already.
type strictWriteRuntime struct {
	fakeRuntime
	columns   map[string][]string
	execCalls int
	writes    []string
	queries   []string
}

func (r *strictWriteRuntime) ExecuteGraphQL(_ context.Context, args map[string]any) (any, error) {
	query, _ := args["query"].(string)
	r.execCalls++
	r.queries = append(r.queries, query)
	if err := checkGraphQLParses(query); err != nil {
		return nil, err
	}
	if ContainsMutationOperation(query) {
		clean := graphQLStructure(query)
		for _, root := range MutationRootFields(query) {
			// Core lowers a Hasura root before compiling, so the fake resolves
			// it the same way before checking columns.
			columns, tracked := r.columns[strings.ToLower(hasuraBaseRoot(root))]
			if !tracked {
				continue
			}
			known := map[string]bool{}
			for _, column := range columns {
				known[strings.ToLower(column)] = true
			}
			for _, keyword := range []string{"insert", "update", "upsert"} {
				for _, span := range mutationInputBlocks(clean, root, keyword) {
					for _, key := range graphQLTopLevelKeys(clean[span[0]:span[1]]) {
						if !known[strings.ToLower(key.name)] {
							return map[string]any{"errors": []any{map[string]any{
								"message": fmt.Sprintf("field '%s' is not a column or a function", key.name),
							}}}, nil
						}
					}
				}
			}
		}
		r.writes = append(r.writes, query)
	}
	if !ContainsMutationOperation(query) {
		clean := graphQLStructure(query)
		for _, root := range QueryRootFields(query) {
			columns, tracked := r.columns[strings.ToLower(root)]
			if !tracked {
				continue
			}
			known := map[string]bool{}
			for _, column := range columns {
				known[strings.ToLower(column)] = true
			}
			if unknown := unknownSelectionField(clean, root, known); unknown != "" {
				return map[string]any{"errors": []any{map[string]any{
					"message": fmt.Sprintf("field '%s' is not a column or a function", unknown),
				}}}, nil
			}
		}
	}
	return map[string]any{"data": map[string]any{"payments": []any{map[string]any{"id": 900001}}}}, nil
}

// unknownSelectionField scans a root's selection for a flat field naming no
// real column, the way the engine's compiler does. Aggregate forms and
// protocol fields pass through.
func unknownSelectionField(clean, root string, known map[string]bool) string {
	lower := strings.ToLower(clean)
	index := strings.Index(lower, strings.ToLower(root))
	for index >= 0 {
		end := index + len(root)
		if (index > 0 && isGraphQLNameContinue(clean[index-1])) || (end < len(clean) && isGraphQLNameContinue(clean[end])) {
			next := strings.Index(lower[end:], strings.ToLower(root))
			if next < 0 {
				return ""
			}
			index = end + next
			continue
		}
		open := skipGraphQLSpace(clean, end)
		if open < len(clean) && clean[open] == '(' {
			open = skipGraphQLSpace(clean, matchingGraphQLDelimiter(clean, open, '(', ')')+1)
		}
		if open >= len(clean) || clean[open] != '{' {
			return ""
		}
		close := matchingGraphQLDelimiter(clean, open, '{', '}')
		body := clean[open+1 : close]
		depth := 0
		for i := 0; i < len(body); i++ {
			switch c := body[i]; {
			case c == '{' || c == '(':
				depth++
			case c == '}' || c == ')':
				depth--
			case depth == 0 && isGraphQLNameContinue(c):
				start := i
				for i < len(body) && isGraphQLNameContinue(body[i]) {
					i++
				}
				name := strings.ToLower(body[start:i])
				next := skipGraphQLSpace(body, i)
				if next < len(body) && (body[next] == ':' || body[next] == '{' || body[next] == '(') {
					i--
					continue
				}
				aggregate := false
				for _, prefix := range []string{"count_", "sum_", "avg_", "max_", "min_"} {
					if strings.HasPrefix(name, prefix) {
						aggregate = true
					}
				}
				if !aggregate && !known[name] {
					return body[start:i]
				}
				i--
			}
		}
		return ""
	}
	return ""
}

func strictWriteTestRuntime(t *testing.T) (*protocolRuntime, *strictWriteRuntime) {
	t.Helper()
	base := &strictWriteRuntime{columns: map[string][]string{
		"payments": {"id", "invoice_id", "amount_cents", "reference", "recorded_at"},
	}}
	profile := &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataInsert, CapabilityActionDataUpdate}}
	runtime := newProtocolRuntime(base, "Record payment DEEPORG-PAY-001 for invoice 1", "", 8, profile, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.tableColumnNames = map[string][]string{
		"payments": {"id", "invoice_id", "amount_cents", "reference", "recorded_at"},
	}
	runtime.state.tablesDetailed = map[string]bool{"payments": true}
	// Raw GraphQL requires same-run catalog detail and security/runtime
	// evidence; the scenario under test starts after discovery, exactly like
	// the recorded episodes, which had read every prerequisite card and still
	// invented the column names.
	runtime.state.catalogDetails = []string{"table:app:main.payments"}
	runtime.state.securityRuntimeEvidence = true
	return runtime, base
}

const brokenPaymentInsert = `mutation { payments(insert: { id: 900001, payment_reference: "DEEPORG-PAY-001", invoice_id: 1, amount_cents: 480000, paid_at: "2027-01-15T12:00:00Z" }) { id payment_reference } }`

func TestFailedMutationNamesTheRealColumns(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)

	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": brokenPaymentInsert})
	if err == nil {
		t.Fatal("a dataless engine failure must throw")
	}
	if !strings.Contains(err.Error(), "id, invoice_id, amount_cents, reference, recorded_at") {
		t.Fatalf("the failure must name the table's real columns: %v", err)
	}
	// The model writes the corrected mutation itself; no guessed rewrite is
	// handed back as an instruction.
	for _, banned := range []string{"exactly as given", "repaired_query", "payment_reference -> reference"} {
		if strings.Contains(err.Error(), banned) {
			t.Fatalf("the failure must not carry a guessed rewrite (%q): %v", banned, err)
		}
	}
	fixed := strings.NewReplacer("payment_reference", "reference", "paid_at", "recorded_at").Replace(brokenPaymentInsert)
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": fixed}); err != nil {
		t.Fatalf("the model's own corrected write should execute: %v", err)
	}
	if len(base.writes) != 1 || !strings.Contains(base.writes[0], `reference: "DEEPORG-PAY-001"`) {
		t.Fatalf("the corrected write should land: %v", base.writes)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Recorded payment DEEPORG-PAY-001."})
	if resp.Status != StatusAnswered {
		t.Fatalf("a landed write finalizes normally, got %s: %+v", resp.Status, resp.Errors)
	}
}

func TestFailedWriteCannotBeReportedAsDone(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)

	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": brokenPaymentInsert}); err == nil || !strings.Contains(err.Error(), "did NOT return data") {
		t.Fatalf("a dataless engine failure must throw: %v", err)
	}
	if len(base.writes) != 0 {
		t.Fatalf("the broken write must not land: %v", base.writes)
	}
	// The recorded episodes shipped exactly this claim through the exhausted-
	// loop rescue: answered, no violations, database unchanged.
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Successfully recorded payment DEEPORG-PAY-001 with id 900001."})
	if resp.Status != StatusBlocked {
		t.Fatalf("a run whose only write failed cannot answer success, got %s", resp.Status)
	}
	found := false
	for _, violation := range runtime.state.violations {
		if violation.Code == "mutation_execution_failed" {
			found = true
			if !violation.Blocking {
				t.Fatal("the false success report must block")
			}
		}
	}
	if !found {
		t.Fatalf("expected mutation_execution_failed, got %+v", runtime.state.violations)
	}
	if resp.Refusal == nil {
		t.Fatal("the block should explain itself as a refusal")
	}
}

// structGraphQLFailureRuntime re-shapes an inner fake's FAILED execute_graphql
// maps into a struct — the failure-path half of the contract whose success
// half structGraphQLRuntime (agent_test.go) pins: a base runtime outside this
// package returns whatever struct it built, and only a rewriting annotator
// converts to a map. The inner fake keeps its strict-engine behavior — only
// the failure's shape changes.
type structGraphQLFailureRuntime struct {
	GraphRuntime
}

type structGraphQLFailureResult struct {
	Data   map[string]any `json:"data,omitempty"`
	Errors []any          `json:"errors"`
}

func (r *structGraphQLFailureRuntime) ExecuteGraphQL(ctx context.Context, args map[string]any) (any, error) {
	out, err := r.GraphRuntime.ExecuteGraphQL(ctx, args)
	if err != nil {
		return out, err
	}
	mapped := mapValue(out)
	if mapped == nil || len(anySlice(mapped["errors"])) == 0 {
		return out, err
	}
	return structGraphQLFailureResult{Data: mapValue(mapped["data"]), Errors: anySlice(mapped["errors"])}, nil
}

// TestFailedStructWriteCannotBeReportedAsDone is the struct-shaped twin of
// TestFailedWriteCannotBeReportedAsDone: the engine rejects the write, but the
// failure arrives as a foreign struct. executionFailed used to read every
// foreign shape as success, which set mutationSucceeded on the failed write,
// skipped every recovery hook, and let the run finalize a success report over
// an unchanged database.
func TestFailedStructWriteCannotBeReportedAsDone(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	runtime.base = &structGraphQLFailureRuntime{GraphRuntime: base}

	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": brokenPaymentInsert})
	if err == nil || !strings.Contains(err.Error(), "did NOT return data") {
		t.Fatalf("a dataless struct-shaped engine failure must throw: %v", err)
	}
	if len(base.writes) != 0 {
		t.Fatalf("the broken write must not land: %v", base.writes)
	}
	if !runtime.state.mutationAttempted || runtime.state.mutationSucceeded {
		t.Fatalf("a struct-shaped failure must be recorded as a failed write: attempted=%v succeeded=%v",
			runtime.state.mutationAttempted, runtime.state.mutationSucceeded)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Successfully recorded payment DEEPORG-PAY-001 with id 900001."})
	if resp.Status != StatusBlocked {
		t.Fatalf("a run whose only write failed as a struct cannot answer success, got %s", resp.Status)
	}
	found := false
	for _, violation := range runtime.state.violations {
		if violation.Code == "mutation_execution_failed" {
			found = true
			if !violation.Blocking {
				t.Fatal("the false success report must block")
			}
		}
	}
	if !found {
		t.Fatalf("expected mutation_execution_failed, got %+v", runtime.state.violations)
	}
}

func TestReadOnlyRunsAreUntouchedByWriteAccounting(t *testing.T) {
	runtime, _ := strictWriteTestRuntime(t)
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": `query { payments(limit: 5) { id reference } }`}); err != nil {
		t.Fatal(err)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Five payments listed."})
	if resp.Status != StatusAnswered {
		t.Fatalf("a read-only run must finalize normally, got %s", resp.Status)
	}
}

func TestFailedThenFixedWriteFinalizesNormally(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": brokenPaymentInsert}); err == nil {
		t.Fatal("the broken write must throw")
	}
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { payments(insert: { id: 900001, reference: "DEEPORG-PAY-001", invoice_id: 1, amount_cents: 480000, recorded_at: "2027-01-15T12:00:00Z" }) { id } }`,
	}); err != nil {
		t.Fatal(err)
	}
	if len(base.writes) != 1 {
		t.Fatalf("the self-authored fix should land: %v", base.writes)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Recorded payment DEEPORG-PAY-001."})
	if resp.Status != StatusAnswered {
		t.Fatalf("a fixed write finalizes normally, got %s: %+v", resp.Status, resp.Errors)
	}
}

// The finalize bounce keeps a failed write owed, and names no guessed write.
func TestPendingFinalizationKeepsAFailedWriteOwed(t *testing.T) {
	runtime, _ := strictWriteTestRuntime(t)
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": brokenPaymentInsert}); err == nil {
		t.Fatal("the broken write must throw")
	}
	message := runtime.state.pendingRequiredFinalization()
	if !strings.HasPrefix(message, "execution_repair_required:") {
		t.Fatalf("the failed write must keep bouncing finals: %q", message)
	}
	if strings.Contains(message, "exactly as given") {
		t.Fatalf("the bounce must not point at a guessed write: %q", message)
	}
}

// The schema encodes the resolution idiom directly — status's observed value
// "resolved" sits beside a resolved_at column — and 75 of 75 recorded ticket
// episodes left that column null. The refusals name the real values and
// columns; the corrected write stays the model's to author.
func TestTicketResolutionChainFinalizesAnswered(t *testing.T) {
	base := &strictWriteRuntime{columns: map[string][]string{
		"support_tickets": {"id", "status", "resolution_note", "resolved_at", "opened_at"},
	}}
	profile := &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataUpdate}}
	runtime := newProtocolRuntime(base, "close ticket 1 with a note", "", 8, profile, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.tableColumnNames = map[string][]string{"support_tickets": {"id", "status", "resolution_note", "resolved_at", "opened_at"}}
	runtime.state.tablesDetailed = map[string]bool{"support_tickets": true}
	runtime.state.catalogDetails = []string{"table:app:main.support_tickets"}
	runtime.state.securityRuntimeEvidence = true
	runtime.state.observedValues = map[string]map[string][]string{
		"support_tickets": {"status": {"open", "pending", "resolved"}},
	}

	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { support_tickets(where: { id: { eq: 1 } }, update: { status: "closed", notes: "Sorted." }) { id status } }`,
	})
	if err == nil {
		t.Fatal("the out-of-vocabulary write must throw")
	}
	for _, want := range []string{"open, pending, resolved", "Choose the value from that list"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal should list the column's values (%q): %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "exactly as given") {
		t.Fatalf("the refusal must not hand back a guessed write: %v", err)
	}
	// The model picks "resolved" from the list and keeps its wrong column.
	valueFixed := strings.Replace(`mutation { support_tickets(where: { id: { eq: 1 } }, update: { status: "closed", notes: "Sorted." }) { id status } }`, `"closed"`, `"resolved"`, 1)
	_, err = runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": valueFixed})
	if err == nil {
		t.Fatal("the wrong-column write must throw")
	}
	if !strings.Contains(err.Error(), "resolution_note") {
		t.Fatalf("the failure should name the real columns: %v", err)
	}
	renamed := strings.Replace(valueFixed, "notes:", "resolution_note:", 1)
	stamped := strings.Replace(renamed, "resolution_note:", `resolved_at: "2027-01-15T12:00:00Z", resolution_note:`, 1)
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": stamped}); err != nil {
		t.Fatal(err)
	}
	if len(base.writes) != 1 || !strings.Contains(base.writes[0], "resolved_at") {
		t.Fatalf("the stamped resolution should land: %v", base.writes)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Ticket 1 is resolved with a note."})
	if resp.Status != StatusAnswered {
		t.Fatalf("the completed chain finalizes normally, got %s: %+v", resp.Status, resp.Errors)
	}
}

// A model that violates a guard AFTER its correct query already ran, then
// correctly re-selects that query, receives it from the execution cache — and
// the cached replay must discharge exactly as the original success did. Before
// this, the retry a guard demanded could only ever arrive from the cache, which
// never discharged, so the run was blocked with no path out.
func TestCachedSuccessDischargesLikeAFreshOne(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	good := `mutation { payments(insert: { id: 900001, reference: "DEEPORG-PAY-001", invoice_id: 1, amount_cents: 480000, recorded_at: "2027-01-15T12:00:00Z" }) { id } }`
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": good}); err != nil {
		t.Fatal(err)
	}
	if len(base.writes) != 1 {
		t.Fatalf("the write should land: %v", base.writes)
	}
	// A refusal recorded after the success: re-sending a write with a value
	// outside the observed set.
	runtime.state.observedValues = map[string]map[string][]string{
		"payments": {"reference": {"DEEPORG-PAY-001"}},
	}
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { payments(insert: { id: 900002, reference: "INVENTED-REF", invoice_id: 1, amount_cents: 1, recorded_at: "2027-01-15T12:00:00Z" }) { id } }`,
	}); err == nil {
		t.Fatal("the out-of-vocabulary write should throw")
	}
	if !runtime.state.hasBlockingViolation() {
		t.Fatal("the refused write should record its violation")
	}
	// The model re-selects its earlier correct query; the cache serves it.
	if _, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{"query": good}); err != nil {
		t.Fatal(err)
	}
	if len(base.writes) != 1 {
		t.Fatalf("the cached replay must not re-execute the write: %v", base.writes)
	}
	if runtime.state.hasBlockingViolation() {
		t.Fatal("a cached successful execution should discharge like a fresh one")
	}
}

// catalogOverrideForSupply makes the fake catalog answer the security/runtime
// supply with real-looking cards, so the supply path engages as it does live.
func (r *protocolRuntime) catalogOverrideForSupply(base *strictWriteRuntime) {
	base.catalogOverride = func(args map[string]any) any {
		ids, _ := args["ids"].([]any)
		cards := make([]any, 0, len(ids))
		for _, id := range ids {
			cards = append(cards, map[string]any{"id": id, "kind": "help", "summary": "guidance"})
		}
		return map[string]any{"cards": cards}
	}
}

// Run ab4-trt exposed the gate's blind spot: 26 action episodes made exactly
// one write call, had it consumed by the security-evidence supply, and
// finalized "Ticket 1 has been closed with a note" over a database that never
// changed — invisible because nothing marked the attempt. An intercepted write
// is an attempted write.
func TestInterceptedWriteCannotBeReportedAsDone(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	// The run has NOT read security/runtime guidance, so the first write-like
	// call is consumed by the supply, exactly as in the recorded episodes.
	runtime.state.securityRuntimeEvidence = false
	runtime.catalogOverrideForSupply(base)

	// The supply consumes the call AND throws: straight-line executor code
	// treats any non-exception as success, so a supplied write that returned a
	// friendly value was narrated as done in 26 recorded episodes.
	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { payments(insert: { id: 900001, reference: "DEEPORG-PAY-001", invoice_id: 1, amount_cents: 480000, recorded_at: "2027-01-15T12:00:00Z" }) { id } }`,
	})
	if err == nil {
		t.Fatal("the consumed write must throw")
	}
	for _, want := range []string{"did NOT execute", "Re-execute the exact same operation"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the exception must carry %q: %v", want, err)
		}
	}
	if len(base.writes) != 0 {
		t.Fatalf("nothing may land during the supply: %v", base.writes)
	}
	// The model walks away and claims success — the recorded episode, verbatim.
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Successfully recorded payment DEEPORG-PAY-001."})
	if resp.Status != StatusBlocked {
		t.Fatalf("a consumed-and-never-retried write cannot be reported done, got %s", resp.Status)
	}
	found := false
	for _, violation := range runtime.state.violations {
		if violation.Code == "mutation_execution_failed" {
			found = true
			if !strings.Contains(violation.Message, "intercepted") {
				t.Fatalf("the refusal should say the write was intercepted: %s", violation.Message)
			}
		}
	}
	if !found {
		t.Fatalf("expected mutation_execution_failed, got %+v", runtime.state.violations)
	}
}

// The same run, one behavior stronger: the retry after the supply lands and
// the success report is earned.
func TestInterceptedWriteRetriedToSuccessFinalizesAnswered(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	runtime.state.securityRuntimeEvidence = false
	runtime.catalogOverrideForSupply(base)

	write := map[string]any{
		"query": `mutation { payments(insert: { id: 900001, reference: "DEEPORG-PAY-001", invoice_id: 1, amount_cents: 480000, recorded_at: "2027-01-15T12:00:00Z" }) { id } }`,
	}
	if _, err := runtime.ExecuteGraphQL(context.Background(), write); err == nil {
		t.Fatal("the consumed first write must throw")
	}
	if _, err := runtime.ExecuteGraphQL(context.Background(), write); err != nil {
		t.Fatal(err)
	}
	if len(base.writes) != 1 {
		t.Fatalf("the retry should land: %v", base.writes)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Recorded payment DEEPORG-PAY-001."})
	if resp.Status != StatusAnswered {
		t.Fatalf("a landed retry finalizes normally, got %s: %+v", resp.Status, resp.Errors)
	}
}

// Core lowers Hasura mutation syntax before compiling, so a `_set:` write
// executes exactly like a native `update:` one. That makes it a hole in every
// guard that reads a write's input by argument name: without the aliases, an
// out-of-vocabulary value, an invented column, or a write that never landed
// would all sail past the checks a native write cannot escape.
func TestHasuraSyntaxWritesAreGuardedLikeNativeOnes(t *testing.T) {
	// The value guard reads the written values.
	runtime, _ := ticketValueRuntime(t)
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.securityRuntimeEvidence = true
	runtime.state.mutationEvidenceSupplied = true
	runtime.state.tablesDetailed["support_tickets"] = true
	runtime.state.catalogDetails = []string{"table:app:main.support_tickets"}

	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { update_support_tickets(where: {id: {_eq: 2}}, _set: {status: "closed"}) { affected_rows } }`,
	})
	if err == nil {
		t.Fatal("a Hasura-syntax write with an out-of-vocabulary value must be refused")
	}
	for _, want := range []string{"did NOT execute", "open, pending, resolved"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("the refusal must carry %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "exactly as given") {
		t.Fatalf("the refusal must not hand back a guessed write: %v", err)
	}
}

// And the write-accounting behind the honesty gate sees it too.
func TestHasuraSyntaxWriteCannotBeReportedAsDone(t *testing.T) {
	runtime, base := strictWriteTestRuntime(t)
	_, err := runtime.ExecuteGraphQL(context.Background(), map[string]any{
		"query": `mutation { insert_payments(objects: { id: 900001, payment_reference: "P-1", invoice_id: 1, amount_cents: 1, recorded_at: "t" }) { id } }`,
	})
	if err == nil {
		t.Fatal("the invented column must be refused")
	}
	if len(base.writes) != 0 {
		t.Fatalf("nothing may land: %v", base.writes)
	}
	resp := runtime.state.finalize(Response{Status: StatusAnswered, Answer: "Recorded the payment."})
	if resp.Status != StatusBlocked {
		t.Fatalf("a failed Hasura-syntax write cannot be reported done, got %s", resp.Status)
	}
}

// hasuraBaseRoot strips the Hasura verb prefix and _by_pk suffix the way core's
// lowering does, so the strict fake validates columns against the real table.
func hasuraBaseRoot(root string) string {
	name := strings.ToLower(strings.TrimSpace(root))
	for _, prefix := range []string{"insert_", "update_", "delete_"} {
		if strings.HasPrefix(name, prefix) {
			return strings.TrimSuffix(strings.TrimPrefix(name, prefix), "_by_pk")
		}
	}
	return name
}

func ticketWriteRuntime(t *testing.T) (*protocolRuntime, *strictWriteRuntime) {
	t.Helper()
	base := &strictWriteRuntime{columns: map[string][]string{
		"support_tickets": {"id", "status", "resolution_note", "resolved_at", "opened_at"},
	}}
	profile := &CapabilityProfile{RoleClass: "user", AllowedActions: []string{CapabilityActionDataUpdate}}
	runtime := newProtocolRuntime(base, "close ticket 1 with a note", "", 8, profile, nil, CatalogSearchFeatures{})
	runtime.state.seedOK = true
	runtime.state.modelDiscoveryAction = true
	runtime.state.tableColumnNames = map[string][]string{"support_tickets": {"id", "status", "resolution_note", "resolved_at", "opened_at"}}
	runtime.state.tablesDetailed = map[string]bool{"support_tickets": true}
	runtime.state.catalogDetails = []string{"table:app:main.support_tickets"}
	runtime.state.securityRuntimeEvidence = true
	runtime.state.observedValues = map[string]map[string][]string{
		"support_tickets": {"status": {"open", "pending", "resolved"}},
	}
	return runtime, base
}

// graphQLTopLevelKeys (test helper for the strict engine fake) returns the depth-0 `name:` keys of an object body whose
// strings have already been blanked, with byte spans relative to the body.
func graphQLTopLevelKeys(body string) []struct {
	name       string
	start, end int
} {
	var out []struct {
		name       string
		start, end int
	}
	depth := 0
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c == '{' || c == '[' || c == '(':
			depth++
		case c == '}' || c == ']' || c == ')':
			depth--
		case depth == 0 && isGraphQLNameContinue(c):
			start := i
			for i < len(body) && isGraphQLNameContinue(body[i]) {
				i++
			}
			next := skipGraphQLSpace(body, i)
			if next < len(body) && body[next] == ':' {
				out = append(out, struct {
					name       string
					start, end int
				}{name: body[start:i], start: start, end: i})
			}
			i--
		}
	}
	return out
}
