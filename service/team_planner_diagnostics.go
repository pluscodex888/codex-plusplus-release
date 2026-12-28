package service

import (
	"encoding/json"
	"fmt"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamPlannerPlanShapeInstruction = `TeamPlan uses a closed JSON schema. Its only root fields are version, action, summary, intent, assistant_work, complexity_assessment, tasks, deferred_gap_ids, objectives_update, and context_continuation. Omit optional fields that are not needed. objectives_update allows only mode, base_revision, base_digest, long_term, mid_term, and short_term. Document references and digests are server-owned; never supply refined_document_refs or document_refs inside objectives_update. Sum all task max_model_steps against remaining_model_steps in this request, not the original run limit. The current planning request is already excluded from that remaining value; include mandatory review decisions, final reports and needed tool continuation rounds in task allocations. Omit context_continuation unless the request supplies an actual frozen continuation. That object permits only id, reviews:[{source_task_id,review_task_key}], and reassignments:[{source_task_id,task_key}]; it is not a place for notes or future-work prose. tasks[].purpose is a protocol enum, never a task description: omit it or use "" for ordinary work. The only nonempty proposal values are initial_decomposition (heavy-team technical_expert under the confirmed complexity rules), issue_debug (technical_expert under the existing issue/escalation authority), and design_document_maintenance (qualified small_elite assistant draft of the frozen objective document refs). Put task descriptions in goal, not purpose. Do not invent server-owned purposes. file_acceptance_rules, image_acceptance_rules, and context_outputs belong to an individual tasks[] object, never the plan root. Every input_bindings[] entry has exactly the two literal fields key and ref, for example {"key":"source_code","ref":"file:README.md"}; never use a semantic name as a JSON field such as {"source_code":"file:README.md"}. Every binding ref must also occur in that same task's input_refs; a task: ref must name a declared dependency. Each dependencies entry is a literal declared task_key (for example "design-docs"), never "task:design-docs"; only input_refs and input_bindings.ref use the task: prefix. A task cannot bind its own future outputs as an input, including self_test_results; report actual self-test evidence in its later RoleResult instead. When acceptance_ids are supplied, give exactly one unique acceptance_id per acceptance_criteria entry, in corresponding order. Machine acceptance rules refer to an acceptance_id of the same task, with the specification also present in that task's input_refs and semantic input_bindings. Each fixed-file rule's check_ids must equal the entire check_ids set of its selected coverage_id in the actual frozen specification, not a per-criterion subset. Multiple criteria may use that complete coverage; never split it or rewrite the frozen specification to fit a plan. verify_task_files is a reviewer tool over an acknowledged source delivery with real artifacts, not a way to create missing source evidence from file paths. Loaded context/specification is not a role delivery. Reuse a supplied authenticated source or plan an authorized source task that actually reads the existing files with read_file, reports only the returned artifact refs/digests in RoleResult and awaits the ordinary local ACK; then an independent reviewer uses that source dependency and the same frozen specification. Read-only delivery needs no write permission or rewrite of existing files. Preserve existing accepted:/continuation: identities and intermediate handoff obligations; do not invent source IDs, force a fixed task count, or grant the reviewer authority to accept its own read. These are proposal fields only; do not invent server-generated evidence or permissions.`

// These diagnostics describe the schema, never the model's field values or
// arbitrary unknown field names. They are durable repair input, not a relaxed
// decoder or a replacement for semantic plan validation.
type teamPlannerDiagnostic struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

type teamPlannerValidationError struct {
	public      error
	diagnostics []teamPlannerDiagnostic
}

func (e *teamPlannerValidationError) Error() string { return e.public.Error() }
func (e *teamPlannerValidationError) Unwrap() error { return e.public }

func invalidTeamPlannerPlan(raw []byte) error {
	diagnostics := make([]teamPlannerDiagnostic, 0, 8)
	if len(raw) > 0 && common.ValidateJSONNoDuplicateObjectKeys(raw) == nil {
		collectTeamPlannerSchemaDiagnostics(raw, reflect.TypeOf(dto.TeamPlan{}), "$", &diagnostics)
	}
	if len(diagnostics) == 0 {
		diagnostics = append(diagnostics, teamPlannerDiagnostic{Path: "$", Reason: "invalid_plan_json"})
	}
	return &teamPlannerValidationError{
		public:      teamProtocolError("team_planner_invalid", 422, "planner did not return a valid structured plan"),
		diagnostics: diagnostics,
	}
}

// Walk only fields declared in the actual DTO, in declaration order. Unknown
// names are reported at their containing object; do not echo provider text in
// an event (even an apparent JSON field name can contain private data).
func collectTeamPlannerSchemaDiagnostics(raw []byte, schema reflect.Type, path string, out *[]teamPlannerDiagnostic) {
	if len(*out) >= 8 || string(raw) == "null" || schema == reflect.TypeOf(json.RawMessage{}) {
		return
	}
	for schema.Kind() == reflect.Pointer {
		schema = schema.Elem()
	}
	switch schema.Kind() {
	case reflect.Struct:
		var object map[string]json.RawMessage
		if common.Unmarshal(raw, &object) != nil || object == nil {
			*out = append(*out, teamPlannerDiagnostic{Path: path, Reason: "expected_object"})
			return
		}
		known := make(map[string]bool, schema.NumField())
		for i := 0; i < schema.NumField(); i++ {
			field := schema.Field(i)
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if name != "" && name != "-" {
				known[name] = true
			}
		}
		// This common placement error has a safe, fixed field path.
		if schema == reflect.TypeOf(dto.TeamPlan{}) {
			for _, name := range []string{"file_acceptance_rules", "image_acceptance_rules", "context_outputs"} {
				if _, exists := object[name]; exists && len(*out) < 8 {
					*out = append(*out, teamPlannerDiagnostic{Path: path + "." + name, Reason: "task_field_at_plan_root"})
					known[name] = true
				}
			}
		}
		for name := range object {
			if !known[name] && len(*out) < 8 {
				*out = append(*out, teamPlannerDiagnostic{Path: path, Reason: "unknown_field"})
				break
			}
		}
		for i := 0; i < schema.NumField() && len(*out) < 8; i++ {
			field := schema.Field(i)
			name := strings.Split(field.Tag.Get("json"), ",")[0]
			if value, exists := object[name]; exists {
				collectTeamPlannerSchemaDiagnostics(value, field.Type, path+"."+name, out)
			}
		}
	case reflect.Slice:
		var values []json.RawMessage
		if common.Unmarshal(raw, &values) != nil {
			*out = append(*out, teamPlannerDiagnostic{Path: path, Reason: "expected_array"})
			return
		}
		for i, value := range values {
			if len(*out) >= 8 {
				break
			}
			collectTeamPlannerSchemaDiagnostics(value, schema.Elem(), fmt.Sprintf("%s[%d]", path, i), out)
		}
	default:
		if common.Unmarshal(raw, reflect.New(schema).Interface()) != nil {
			*out = append(*out, teamPlannerDiagnostic{Path: path, Reason: "invalid_field_type"})
		}
	}
}
