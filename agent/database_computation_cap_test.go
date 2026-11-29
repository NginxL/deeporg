package agent

import (
	"context"
	"strings"
	"testing"

	ax "github.com/ax-llm/ax/packages/go"
)

const rankedLotsQuery = `query { green_lots(order_by: { remaining_kg: desc }, limit: 1) { lot_code remaining_kg } }`

func rankedLotsState() *discoveryState {
	state := newDiscoveryState("Which green coffee lot has the most kilograms in stock?")
	state.executions = append(state.executions, map[string]any{
		"tool": toolExecuteGraphQL, "has_data": true, "error_count": 0, "query": rankedLotsQuery,
	})
	return state
}

// A correct ranking whose column the request names in other words is refused
// once, then let through and recorded, never refused until the step budget
// runs out. Running the same kind of query again earns no second refusal.
func TestAFinalIsRefusedOnceForDatabaseComputation(t *testing.T) {
	state := rankedLotsState()
	if !strings.HasPrefix(state.gateFinalization(), "database_computation_required:") {
		t.Fatal("the first final should be refused")
	}
	state.executions = append(state.executions, state.executions[0])
	if got := state.gateFinalization(); got != "" {
		t.Fatalf("second final = %q, want it let through", got)
	}
	if !state.databaseComputationWaived || state.pendingDatabaseComputation() != "" {
		t.Fatal("the requirement must stay off for the rest of the run")
	}
	evidence := mapValue(state.mergeEvidence(nil))
	if evidence["database_computation_waived"] != true || evidence["database_computation_refusals"] != 1 {
		t.Fatalf("evidence = %v, want one refusal and the let-through recorded", evidence)
	}
}

// A run that answers the refusal with the query it asks for finishes with
// nothing waived: the refusal is on record, the answer is proven.
func TestARefusedFinalThatIsAnsweredIsNotWaived(t *testing.T) {
	state := newDiscoveryState("How many support tickets are open?")
	state.executions = append(state.executions, map[string]any{
		"tool": toolExecuteGraphQL, "has_data": true, "error_count": 0,
		"query": `query { support_tickets(where: { status: { eq: "open" } }) { id } }`,
	})
	if !strings.HasPrefix(state.gateFinalization(), "database_computation_required:") {
		t.Fatal("a count taken from a row list should be refused")
	}
	state.executions = append(state.executions, map[string]any{
		"tool": toolExecuteGraphQL, "has_data": true, "error_count": 0,
		"query": `query { support_tickets(where: { status: { eq: "open" } }) { count_id } }`,
	})
	if got := state.gateFinalization(); got != "" {
		t.Fatalf("final after the aggregate = %q, want it accepted", got)
	}
	evidence := mapValue(state.mergeEvidence(nil))
	if state.databaseComputationWaived || evidence["database_computation_waived"] == true {
		t.Fatal("an answer computed in the database must not be recorded as let through")
	}
	if evidence["database_computation_refusals"] != 1 {
		t.Fatalf("evidence = %v, want the one refusal recorded", evidence)
	}
}

// The model is told why its final() was not accepted. The reason used to be
// returned as the step's result, which no later prompt shows: the next model
// call read "(no output)" and called final() again.
func TestARefusedFinalTellsTheModelWhy(t *testing.T) {
	const finish = `{"javascriptCode":"await final('Answer from the rows.', {rows: globalThis.graphjinLastExecution.result.data});"}`
	rt := &feedbackRuntime{}
	rec := &recordingClient{responses: []string{oneProgram, finish, reply, reply}}
	rt.client = rec
	runner := newAgent(
		Config{Provider: "openai", APIKeyEnv: "GRAPHJIN_UNUSED", TimeoutSeconds: 50, MaxSteps: 6},
		rt,
		WithClientFactory(func(Config) (ax.AIClient, error) { return rec, nil }),
	)
	resp, err := runner.Run(context.Background(), Request{Instruction: "Which account is most at risk of churning?", Capabilities: profileWithRoleAndRoots("user")})
	if err != nil {
		t.Fatal(err)
	}
	if len(rec.calls) < 2 {
		t.Fatalf("%d model calls, want the refused final followed by another step", len(rec.calls))
	}
	second := dumpAXValue(rec.calls[1].values)
	for _, want := range []string{refusedFinalNotice, "order_by"} {
		if !strings.Contains(second, want) {
			t.Errorf("the model call after the refused final does not carry %q", want)
		}
	}
	if rt.queries != 1 {
		t.Errorf("%d queries ran, want the one the program made", rt.queries)
	}
	protocol := mapValue(mapValue(resp.Evidence)["protocol"])
	if protocol == nil {
		protocol = mapValue(resp.Evidence)
	}
	if protocol["database_computation_refusals"] != 1 || protocol["database_computation_waived"] != true {
		t.Errorf("evidence = refusals %v, waived %v; want 1 and true", protocol["database_computation_refusals"], protocol["database_computation_waived"])
	}
}
