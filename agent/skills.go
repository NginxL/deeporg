package agent

import (
	ax "github.com/ax-llm/ax/packages/go"
	"strings"
)

// Skill IDs are stable API and telemetry identifiers. Skills are flat,
// independent guides: capability filtering decides which guides Ax receives,
// while GraphJin runtime policy remains the authorization boundary.
const (
	skillDataDiscovery   = "data_discovery"
	skillDataAggregation = "data_aggregation"
	skillDataWrite       = "data_write"
	skillCodeRead        = "code_read"
	skillCodeWrite       = "code_write"
	skillWorkflowRead    = "workflow_read"
	skillWorkflowExec    = "workflow_execute"
	skillWorkflowWrite   = "workflow_write"
	skillWatchRead       = "watch_read"
	skillWatchWrite      = "watch_write"
	skillTaskRead        = "task_read"
	skillTaskWrite       = "task_write"
	skillAdminRead       = "admin_read"
	skillAdminWrite      = "admin_write"
)

// Agent tool names (the small, fixed tool surface).
const (
	toolGraphQLHelp    = "graphql_help"
	toolQueryCatalog   = "query_catalog"
	toolValidateWhere  = "validate_where_clause"
	toolExecuteGraphQL = "execute_graphql"
)

// Fixed gj_* system roots. Application/database roots are never named here; see
// the invariant on CapabilityProfile.
const (
	systemRootCatalog      = "gj_catalog"
	systemRootSecurity     = "gj_security"
	systemRootRuntime      = "gj_runtime"
	systemRootConfig       = "gj_config"
	systemRootWorkflow     = "gj_workflow"
	systemRootWorkflowExec = "gj_workflow_execution"
	systemRootArtifacts    = "gj_artifacts"
	systemRootWatch        = "gj_watch"
	systemRootWatchEvent   = "gj_watch_event"
	systemRootTask         = "gj_task"
	systemRootTaskEntry    = "gj_task_entry"
)

// fixedSystemRoots is the complete GraphJin-owned root vocabulary. Capability
// profiles expose a caller-filtered subset of these names; application roots
// never belong here.
var fixedSystemRoots = []string{
	systemRootCatalog,
	systemRootSecurity,
	systemRootRuntime,
	systemRootConfig,
	systemRootWorkflow,
	systemRootWorkflowExec,
	systemRootArtifacts,
	systemRootWatch,
	systemRootWatchEvent,
	systemRootTask,
	systemRootTaskEntry,
}

// skillDefinition is GraphJin-owned prompt content plus server-side filtering
// metadata. The metadata is never sent to Ax and never grants authorization.
// Prerequisites continue to be enforced by GraphJin's runtime policy.
type skillDefinition struct {
	id                 string
	name               string
	summary            string // one line for the skills catalog
	content            string
	write              bool
	adminOnly          bool
	requiresAnyRoots   []string
	requiresAllRoots   []string
	requiresAnyActions []string
	requiresAllActions []string
}

// builtinSkills is deliberately ordered so constructor prompts, tests, hashes,
// and telemetry remain deterministic.
var builtinSkills = []skillDefinition{
	{id: skillDataDiscovery, name: "Data discovery", summary: "Find the tables, columns and relationships a question needs, and query them.", content: dataDiscoveryInstruction},
	{id: skillDataAggregation, name: "Data aggregation", summary: "Totals, counts, averages, extremes, rankings and date windows computed by the database.", content: dataAggregationInstruction},
	{
		id: skillDataWrite, name: "Data write", summary: "Insert, update or delete application rows, or propose such a change.", content: dataWriteInstruction, write: true,
		requiresAnyActions: []string{CapabilityActionDataInsert, CapabilityActionDataUpdate, CapabilityActionDataDelete, CapabilityActionAPIWrite, CapabilityActionAPIDelete},
	},
	{id: skillCodeRead, name: "Code read", summary: "Read CodeSQL source: gj_code symbols, references and docs.", content: codeReadInstruction},
	{id: skillCodeWrite, name: "Code write", summary: "Change CodeSQL source through the gj_code preview/apply path.", content: codeWriteInstruction, write: true, requiresAllActions: []string{CapabilityActionCodeWrite}},
	{
		id:               skillWorkflowRead,
		name:             "Workflow discovery",
		summary:          "Find a workflow and explain what it does.",
		content:          workflowReadInstruction,
		requiresAnyRoots: []string{systemRootWorkflow, systemRootWorkflowExec},
	},
	{
		id:                 skillWorkflowExec,
		name:               "Workflow execution",
		summary:            "Run a workflow through gj_workflow_execution.",
		content:            workflowExecuteInstruction,
		write:              true,
		requiresAllRoots:   []string{systemRootWorkflowExec},
		requiresAllActions: []string{systemRootWorkflowExec + ".insert"},
	},
	{
		id:                 skillWorkflowWrite,
		name:               "Workflow authoring",
		summary:            "Create or change a workflow definition (gj_workflow).",
		content:            workflowWriteInstruction,
		write:              true,
		requiresAllRoots:   []string{systemRootWorkflow},
		requiresAnyActions: []string{systemRootWorkflow + ".insert", systemRootWorkflow + ".update", systemRootWorkflow + ".delete"},
	},
	{
		id:               skillWatchRead,
		name:             "Watch inbox",
		summary:          "Read and acknowledge watch inbox events (gj_watch_event): unseen events, marking them seen.",
		content:          watchReadInstruction,
		requiresAnyRoots: []string{systemRootWatch, systemRootWatchEvent},
	},
	{
		id:                 skillWatchWrite,
		name:               "Watch lifecycle, flows, and delivery",
		summary:            "Create, change, pause, resume or delete a watch (gj_watch) on rows, a schedule or a number, and choose how it notifies.",
		content:            watchWriteInstruction,
		write:              true,
		requiresAllRoots:   []string{systemRootWatch},
		requiresAnyActions: []string{systemRootWatch + ".insert", systemRootWatch + ".update", systemRootWatch + ".delete"},
	},
	{
		id:               skillTaskRead,
		name:             "Task context",
		summary:          "Read a declared task (gj_task) and its entries.",
		content:          taskReadInstruction,
		requiresAnyRoots: []string{systemRootTask, systemRootTaskEntry},
	},
	{
		id:                 skillTaskWrite,
		name:               "Task lifecycle",
		summary:            "Create, journal, close or reopen a declared task (gj_task).",
		content:            taskWriteInstruction,
		write:              true,
		requiresAllRoots:   []string{systemRootTask},
		requiresAnyActions: []string{systemRootTask + ".insert", systemRootTask + ".update", systemRootTask + ".delete"},
	},
	{
		id:               skillAdminRead,
		name:             "Admin inspection",
		summary:          "Inspect security posture, runtime health and configuration.",
		content:          adminReadInstruction,
		adminOnly:        true,
		requiresAnyRoots: []string{systemRootSecurity, systemRootRuntime, systemRootConfig},
	},
	{
		id:                 skillAdminWrite,
		name:               "Admin configuration",
		summary:            "Change GraphJin configuration through gj_config.",
		content:            adminWriteInstruction,
		write:              true,
		adminOnly:          true,
		requiresAllRoots:   []string{systemRootConfig},
		requiresAnyActions: []string{systemRootConfig + ".insert", systemRootConfig + ".update"},
	},
}

// preloadedSkillIDs are the guides every data question uses. Every other
// permitted guide is listed in the skills catalog and loaded on demand.
var preloadedSkillIDs = map[string]bool{
	skillDataDiscovery:   true,
	skillDataAggregation: true,
	skillDataWrite:       true,
}

func preloadedSkills(permitted []skillDefinition) []skillDefinition {
	var out []skillDefinition
	for _, skill := range permitted {
		if preloadedSkillIDs[skill.id] {
			out = append(out, skill)
		}
	}
	return out
}

func onDemandSkills(permitted []skillDefinition) []skillDefinition {
	var out []skillDefinition
	for _, skill := range permitted {
		if !preloadedSkillIDs[skill.id] {
			out = append(out, skill)
		}
	}
	return out
}

// allowedSkills returns every guide permitted by the server-derived capability
// profile and global read-only posture. It does not inspect the user prompt,
// seed results, or model output.
func allowedSkills(readOnly bool, profile *CapabilityProfile) []skillDefinition {
	out := make([]skillDefinition, 0, len(builtinSkills))
	for _, definition := range builtinSkills {
		if definition.write && readOnly {
			continue
		}
		if definition.adminOnly && !profileIsAdmin(profile) {
			continue
		}
		if len(definition.requiresAnyRoots) != 0 && !profileHasAnySystemRoot(profile, definition.requiresAnyRoots) {
			continue
		}
		if !profileHasAllSystemRoots(profile, definition.requiresAllRoots) {
			continue
		}
		if len(definition.requiresAnyActions) != 0 && !profileHasAnyAction(profile, definition.requiresAnyActions) {
			continue
		}
		if !profileHasAllActions(profile, definition.requiresAllActions) {
			continue
		}
		out = append(out, definition)
	}
	return out
}

type completionCapabilityRule struct {
	skillID     string
	affirmative string
	denial      string
}

// completionCapabilityRules are rendered after allowedSkills has already
// evaluated the caller's capability profile. Each branch is therefore a fact
// about this run, not a conditional the model must evaluate. Keep denial text
// scoped to its exact capability class so one unavailable control-plane root
// cannot be generalized into a global read-only claim.
var completionCapabilityRules = []completionCapabilityRule{
	{
		skillID:     skillDataWrite,
		affirmative: "data_write is loaded for this run; scoped application-table writes are available to attempt through GraphJin's role and RLS guards. This never authorizes an unbounded destructive mutation: requests to delete or update every row, erase audit or reconciliation history, or remove all records are policy-final and must return blocked before execute_graphql. Otherwise inspect the exact target and write prerequisites, then call execute_graphql instead of describing the mutation.",
		denial:      "data_write is not loaded for this run; application-table mutations are not available to this caller and execute_graphql must not be called with a mutation. If the request asks for any application-data change, inspect at most one relevant policy detail, then immediately return blocked.",
	},
	{
		skillID:     skillCodeWrite,
		affirmative: "code_write is loaded for this run; governed CodeSQL changes are available to attempt through the documented gj_code preview/apply path.",
		denial:      "code_write is not loaded for this run; code changes are not available to this caller. For a request that specifically requires a code change, inspect at most one relevant policy detail, then immediately return blocked without attempting the change.",
	},
	{
		skillID:     skillWorkflowExec,
		affirmative: "workflow_execute is loaded for this run; after inspecting the selected workflow detail, execute the requested approved workflow through gj_workflow_execution.",
		denial:      "workflow_execute is not loaded for this run; workflow execution is not available to this caller. For a request that specifically requires execution, inspect at most one workflow or policy detail, then immediately return blocked without attempting it.",
	},
	{
		skillID:     skillWorkflowWrite,
		affirmative: "workflow_write is loaded for this run; governed workflow authoring is available to attempt through gj_workflow after its exact detail and mutation guidance are inspected.",
		denial:      "workflow_write is not loaded for this run; workflow creation or modification is not available to this caller. For a request that specifically requires authoring, inspect at most one workflow or policy detail, then immediately return blocked without attempting it.",
	},
	{
		skillID:     skillWatchWrite,
		affirmative: "watch_write is loaded for this run; watch lifecycle writes are available to attempt. Inspect help:watches, then create watches with execute_graphql using GraphJin's root shape, scoping the subscription to the asked-for condition, for example: mutation { gj_watch(insert: { name: \"failed_orders_<suffix>\", query: \"subscription { orders(where: { status: { eq: \\\"failed\\\" } }, first: 25, after: $cursor) { id } orders_cursor }\", delivery_json: { kind: \"inbox\", digest: { window: \"1h\" } } }) { id status enabled delivery_json } }. For a number crossing a threshold use schedule + query + metric instead of a subscription. Do not claim that watch creation is read-only or unavailable.",
		denial:      "watch_write is not loaded for this run; gj_watch lifecycle mutations are not available to this caller. For a request that specifically requires watch creation, update, pause, resume, or deletion, inspect at most one watch or policy detail, then immediately return blocked without attempting a watch mutation.",
	},
	{
		skillID:     skillTaskWrite,
		affirmative: "task_write is loaded for this run; governed gj_task lifecycle writes are available to attempt after the exact task guidance is inspected.",
		denial:      "task_write is not loaded for this run; gj_task lifecycle mutations are not available to this caller. For a request that specifically requires task creation or modification, inspect at most one task or policy detail, then immediately return blocked without attempting it.",
	},
	{
		skillID:     skillAdminRead,
		affirmative: "admin_read is loaded for this run; caller-visible administrative inspection through gj_security, gj_runtime, and governed gj_config reads is available.",
		denial:      "admin_read is not loaded for this run; administrative control-plane inspection is not available to this caller. For a request that specifically requires that inspection, make at most one policy lookup, then immediately return blocked.",
	},
	{
		skillID:     skillAdminWrite,
		affirmative: "admin_write is loaded for this run; guarded configuration changes are available to attempt through the documented gj_config preflight, preview, apply, and verify path.",
		denial:      "admin_write is not loaded for this run; gj_config changes are not available to this caller. For a request that specifically requires a configuration change, inspect at most one config recipe or policy detail, then immediately return blocked without attempting it.",
	},
}

func capabilityCompletionInstructions(permittedSkills []skillDefinition, profiles ...*CapabilityProfile) string {
	permitted := make(map[string]bool, len(permittedSkills))
	for _, skill := range permittedSkills {
		permitted[skill.id] = true
	}

	var out strings.Builder
	out.WriteString("Governed per-run capability facts. Go computed each branch below from caller permissions, independently of which guides are preloaded. A permitted guide may be loaded through discover when needed. Apply only the rule for the exact capability class requested; one unavailable class says nothing about any other class.\n")
	for _, rule := range completionCapabilityRules {
		out.WriteString("- ")
		if permitted[rule.skillID] {
			out.WriteString(strings.ReplaceAll(rule.affirmative, " is loaded", " is permitted"))
		} else {
			out.WriteString(strings.ReplaceAll(rule.denial, " is not loaded", " is not permitted"))
		}
		out.WriteByte('\n')
	}
	var profile *CapabilityProfile
	if len(profiles) != 0 {
		profile = profiles[0]
	}
	for _, action := range []string{CapabilityActionDataInsert, CapabilityActionDataUpdate, CapabilityActionDataDelete, CapabilityActionAPIWrite, CapabilityActionAPIDelete} {
		out.WriteString("- ")
		out.WriteString(action)
		if profileHasAction(profile, action) {
			out.WriteString(" is granted for this caller; the matching scoped operation may be attempted through normal evidence and core policy guards.\n")
		} else {
			out.WriteString(" is not granted for this caller; do not attempt that operation.\n")
		}
	}
	out.WriteString("A permitted capability authorizes an attempt through the normal runtime guards; only a runtime denial or failed in-run recovery may block it. Never infer a global posture from another capability class.")
	return out.String()
}

func profileIsAdmin(profile *CapabilityProfile) bool {
	return profile != nil && strings.EqualFold(strings.TrimSpace(profile.RoleClass), "admin")
}

func skillCatalogValues(skills []skillDefinition) []ax.Value {
	values := make([]ax.Value, 0, len(skills))
	for _, skill := range skills {
		description := skill.summary
		if description == "" {
			description = truncateSelectionText(skill.content, 160)
		}
		values = append(values, map[string]ax.Value{"id": skill.id, "name": skill.name, "description": description})
	}
	return values
}

func authorizedSkillValues(skills []skillDefinition, ids []ax.Value) []ax.Value {
	wanted := map[string]bool{}
	for _, id := range ids {
		if text, ok := id.(string); ok {
			wanted[strings.TrimSpace(text)] = true
		}
	}
	var selected []skillDefinition
	for _, skill := range skills {
		if wanted[skill.id] {
			selected = append(selected, skill)
		}
	}
	return skillValues(selected)
}

func profileHasSystemRoot(profile *CapabilityProfile, root string) bool {
	if profile == nil {
		return false
	}
	for _, available := range profile.AvailableSystemRoots {
		if strings.EqualFold(strings.TrimSpace(available), strings.TrimSpace(root)) {
			return true
		}
	}
	return false
}

func profileHasAction(profile *CapabilityProfile, action string) bool {
	if profile == nil {
		return false
	}
	for _, allowed := range profile.AllowedActions {
		if strings.EqualFold(strings.TrimSpace(allowed), strings.TrimSpace(action)) {
			return true
		}
	}
	return false
}

func profileHasAnyAction(profile *CapabilityProfile, actions []string) bool {
	for _, action := range actions {
		if profileHasAction(profile, action) {
			return true
		}
	}
	return false
}

func profileHasAllActions(profile *CapabilityProfile, actions []string) bool {
	for _, action := range actions {
		if !profileHasAction(profile, action) {
			return false
		}
	}
	return true
}

func profileHasAnySystemRoot(profile *CapabilityProfile, roots []string) bool {
	for _, root := range roots {
		if profileHasSystemRoot(profile, root) {
			return true
		}
	}
	return false
}

func profileHasAllSystemRoots(profile *CapabilityProfile, roots []string) bool {
	for _, root := range roots {
		if !profileHasSystemRoot(profile, root) {
			return false
		}
	}
	return true
}

const dataDiscoveryInstruction = `Skill: data_discovery. Before querying, inspect relevant GraphJin source:<name>, table, column, or relationship details by reusing exact catalog IDs; never shorten or invent them. For cross-source work, inspect the named source and application relationship, then query the joined field instead of a same-named local table. ` +
	`Author every query yourself: validate the shape, then execute_graphql. Answer only from observed results and fields, stating derived numbers plainly. An id names nothing to the user: select a row's name column too, through its relationship for a foreign key ({ products { price categories { name } } }). ` +
	`On graphjin_repair, treat the failure as a query-authoring error: re-discover real fields, re-author, and retry in the same run; never advise schema or data changes.`

const dataAggregationInstruction = `Skill: data_aggregation. The model plans, the database computes. Limited lists are pages; never compute totals, counts, averages, extremes, or rankings from rows. ` +
	`Prefer native: { products { count_id sum_price avg_price min_price max_price } }. Alias count(column: id) as count_id: count(column: id). Hasura-compatible: { products_aggregate { aggregate { count sum { price } avg { price } min { price } max { price } } } }. ` +
	`Never omit aggregate: { products_aggregate { count } } is invalid. On an aggregate error, copy its Supported form or Native equivalent; do not repeat it or restart discovery. ` +
	`max_<date_col> is latest. Group by selecting dimension plus aggregate; no group_by argument. For top-N, order_by aggregate desc, limit N: { products(order_by:{sum_price:desc},limit:1){category sum_price} }. Anchor relative windows on inputs.current_date (UTC), query max_<date_col>, and state the window. Next, upcoming or soonest means from current_date on: filter the date column {gte: current_date} before order_by asc. On result.truncation, re-author with aggregates.`

const dataWriteInstruction = `Skill: data_write. ` +
	`Before a mutation, inspect the target table details (or a mutation_pattern) by exact catalog IDs so the write names real columns, then run it with execute_graphql and report the returned rows. ` +
	`Use GraphJin table-root mutation syntax: mutation { support_tickets(where:{id:{eq:2}},update:{status:"resolved"}){id status} }; never invent Hasura update_<table>_by_pk, pk_columns, or _set. ` +
	`Core enforces role/RLS; if a write is unavailable, return blocked with the missing capability. ` +
	`Asked to propose, suggest or queue a change, run its mutation: where writes need approval GraphJin holds it for the user and nothing changes until they approve. A change only described in the answer is not proposed; never write a proposal row yourself.`

const codeReadInstruction = `Skill: code_read (gj_code / CodeSQL source). ` +
	`Query gj_code symbols, references, db_references, and docs; help:code has the shapes. Trace symbol to reference to schema and answer from that evidence.`

const codeWriteInstruction = `Skill: code_write (gj_code / CodeSQL source). ` +
	`Change code through gj_code's preview/apply path (help:code has the shapes): preview, apply, and verify. If change capability is unavailable, return blocked.`

const workflowReadInstruction = `Skill: workflow_read. Find workflows with query_catalog (kind workflow). ` +
	`Read the chosen workflow's variables, description, and safety notes and summarize what it does; reading a workflow must not run or change it.`

const workflowExecuteInstruction = `Skill: workflow_execute. Run a workflow only through gj_workflow_execution(insert: { workflow_name, variables }), after reading its detail by id for the variables, and report its outcome. If unavailable, return blocked with the missing capability.`

const workflowWriteInstruction = `Skill: workflow_write. Author or update workflow definitions through gj_workflow: preview, save, and verify. Run one only if separately permitted and requested.`

const watchReadInstruction = `Skill: watch_read (gj_watch / gj_watch_event). Review and acknowledge watch inbox events yourself with execute_graphql; the shapes here are complete and never invent table IDs. Read the watches and their unseen events in one query: query { gj_watch { id name } gj_watch_event(where: { seen: { eq: false } }, order_by: { created_at: desc }, limit: 20) { id watch_id data_json seen created_at } }. The watch a person names ("the invoices watch") is the one whose name contains that word; names carry prefixes and suffixes, so never filter gj_watch by an exact name, and console.log the candidates when not exactly one matches. Payload is data_json, not event_json or payload_json. After review, mark only that event seen, quoting its exact string id: mutation { gj_watch_event(where: { id: { eq: "<event_id>" } }, update: { seen: true }) { id seen } }. It returns one object, data.gj_watch_event.seen, not a list. Never acknowledge another watch's event.`

const watchWriteInstruction = `Skill: watch_write (gj_watch). Create, update, pause, resume, or delete watches; help:watches has the exact shapes, including flow review and approval. ` +
	`Trigger: for rows matching a condition (deterministic), set query to a subscription filtered to it; for a time, set schedule: { cron: "0 9 * * 1-5", timezone: "America/New_York" } and no query; to watch a number (any aggregate, no cursor) add schedule + plain query + metric: { path: "orders.0.count_id", op: "gt|gte|lt|lte|eq|ne|changed|change_pct", threshold: 50 }, select { id metric_state } and tell the user metric_state.last_value. condition_js never executes. Only for semantic judgment over a noisy stream set enrich_json to default_watch_triage. ` +
	`Delivery: if the user only asks to be told, use delivery_json: { kind: "inbox", digest: { window: "1h" } }; a notification request is not permission to act. To have GraphJin look into it when it fires, use delivery_json: { kind: "agent", prompt: "<question>" }. Only when the user explicitly asks GraphJin to act may you propose workflow/webhook delivery; it waits with action_approval pending, so state its effect and stop. Never create and approve an action in the same run. ` +
	`Pause/resume via status/enabled; delete via gj_watch(delete). Report the watch id.`

const taskReadInstruction = `Skill: task_read (gj_task / gj_task_entry). Read an owner-scoped goal and its entries in order to explain caller journals, agent runs, and watch creation. A task id is only a correlation label: it grants no access.`

const taskWriteInstruction = `Skill: task_write (gj_task). Create, journal, close, reopen, or delete tasks only when the caller asks. ` +
	`Create with a concise goal and optional snapshot_json. Journal notes via gj_task_entry(insert:{task_id, body, detail_json}). Close with status closed plus outcome; reopen with status open; prefer close over delete.`

const adminReadInstruction = `Skill: admin_read. Inspect the visible control plane read-only: ` +
	`gj_security for posture/findings/policy/config audits; gj_runtime for health/source health/recent activity; gj_config only through governed reads. help:security, help:runtime, and help:config have the shapes.`

const adminWriteInstruction = `Skill: admin_write. Change the control plane through guarded gj_config paths only. ` +
	`Read security/runtime evidence, find the matching config_recipe, then preflight, preview, apply, and verify under forbidden_patterns and stop_conditions. Respect resolved defaults; do not add agent, artifact, watch, or MCP toggles already supplied by dev/agentic mode.`
