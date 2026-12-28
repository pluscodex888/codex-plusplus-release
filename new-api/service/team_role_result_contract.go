package service

import (
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

// This is guidance for the existing strict decoder/validator, not a separate
// acceptance authority. Field names and nested shapes come from the wire DTO.
func teamRoleResultJSONSchema(bundle TeamRoleBundle) map[string]any {
	schema := teamRoleResultDTOShape(reflect.TypeOf(dto.TeamRoleResult{}))
	properties := schema["properties"].(map[string]any)
	for key, value := range map[string]any{
		"schema_version": 1, "task_id": bundle.TaskID, "role_key": bundle.RoleSnapshot.RoleKey,
		"contract_version": bundle.Contract.ContractVersion, "input_snapshot_id": bundle.InputSnapshotID, "activity_kind": bundle.ActivityKind,
	} {
		properties[key].(map[string]any)["const"] = value
	}
	properties["outcome"].(map[string]any)["enum"] = []string{"delivered", "needs_input", "needs_decision", "needs_capability", "failed"}
	properties["next_recipient"].(map[string]any)["enum"] = bundle.AvailableRoles
	if bundle.Purpose != teamInitialDecomposition {
		delete(properties, "decomposition_baseline")
	}
	if !teamRoleMayExportAssets(bundle) {
		delete(properties, "asset_manifest")
	} else {
		constrainTeamAssetManifestSpec(properties["asset_manifest"].(map[string]any), bundle)
	}
	if bundle.Purpose == teamDesignDocumentPurpose {
		// The client already supports const; preserve its frozen schema vocabulary.
		properties["test_results"].(map[string]any)["const"] = []any{}
	}
	return schema
}

func teamRoleResultDTOShape(t reflect.Type) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.Struct:
		properties := map[string]any{}
		required := []string{}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			tag := strings.Split(f.Tag.Get("json"), ",")
			if f.PkgPath != "" || tag[0] == "" || tag[0] == "-" {
				continue
			}
			properties[tag[0]] = teamRoleResultDTOShape(f.Type)
			if !strings.Contains(f.Tag.Get("json"), ",omitempty") {
				required = append(required, tag[0])
			}
		}
		switch t {
		case reflect.TypeOf(dto.TeamRoleDeliverable{}):
			properties["status"].(map[string]any)["enum"] = []string{"draft", "final"}
			properties["acceptance_ids"].(map[string]any)["minItems"] = 1
		case reflect.TypeOf(dto.TeamRoleTestResult{}):
			properties["status"].(map[string]any)["enum"] = []string{"pass", "fail", "not_run", "blocked", "inconclusive"}
		case reflect.TypeOf(dto.TeamAssetManifest{}):
			properties["schema"].(map[string]any)["const"] = teamAssetManifestSchema
			properties["assets"].(map[string]any)["minItems"] = 1
		}
		return map[string]any{"type": "object", "additionalProperties": false, "properties": properties, "required": required}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": teamRoleResultDTOShape(t.Elem())}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	default:
		return map[string]any{"type": "string"}
	}
}

const teamRoleResultEvidenceInstruction = teamAssetManifestInstruction + `The role_result_json_schema below gives the exact RoleResult field names, nested objects, arrays and enums. It is a format contract, not a sample answer or new permission. Do not add a schema string, owner, state, or unlisted field. Use empty arrays when a list has no actual entries. Copy the frozen task/role/contract/input/activity identities; use only the bundle's available next_recipient roles and acceptance_ids for this task. Every reported deliverable needs at least one applicable acceptance_id. A non-delivered outcome must retain a concrete gap or remaining_work with a next action and recovery condition; a delivered outcome still needs actual deliverables, evidence or test results (except an explicitly assigned assistant side reply). For gaps.kind or remaining_work.responsibility_kind, prefer the existing responsibility categories when they match: implementation/code/bug_fix/asset_integration, business_decision/requirements, interface/design_conflict, asset_content, asset_specification/asset_export/asset_manifest/asset_self_check, test_infrastructure, or environment/permission/capability/unknown. These are routing guidance, not a closed enum; unknown work remains owned by assistant for clarification instead of automatically returning it to the coder.

Distinguish unfinished work in this assignment from independent acceptance already assigned to a downstream role. Preserve real defects and missing inputs as ordinary gaps or remaining_work. If a delivered result only awaits its assigned independent review, describe that review in remaining_work with responsibility_kind=planned_acceptance and next_recipient set to the frozen acceptance owner. The server must bind this obligation to exactly one existing reviewer in the accepted dependency graph; a label alone does not create a reviewer or establish acceptance. The legacy independent_regression_verification label has the same meaning. Keep not_run truthful when this role has not executed a test; do not rerun the implementation or claim pass merely because independent verification is next. The pending review stays in the ledger until an actual evidenced review decision; a rejected review creates a repair obligation.

After a real tool result is acknowledged, the client may append team-tool-evidence/v1 as a separate model-visible note. Its evidence object is already the RoleResult evidence shape: source=tool_journal, version=the original operation receipt result_digest, actual_result_ref=operation:<operation_id>. Copy those exact values; never hash the decorated tool reply, stdout or the note to invent a version. An artifact observation in that note has ref/path/digest/state; map its ref to deliverables[].artifact_ref and its FILE digest to deliverables[].digest. The operation result_digest and file digest are different identities and are not interchangeable. Set deliverable status to draft or final according to actual readiness; observation state=completed is not a valid deliverable status, independent acceptance, or project completion. Associate only the applicable acceptance_ids from this frozen bundle. Do not place path, ref or state fields into the RoleResult deliverable. An artifact:<operation_id>:<original-relative-path> reference exists only for the actual recorded artifact; reading a file does not establish fixed-write provenance for a declared context document. Without an acknowledged exact reference, report the missing evidence instead of inventing an operation or artifact ID. Image-manifest and context-receipt evidence use their own supplied exact source/version/ref, not a fabricated tool operation.

Tool success, exit_code=0, a completed read/write, or merely obtaining a receipt does not prove an acceptance test passed. Ordinary read_file results provide content and file artifacts but no test_outcome/acceptance_ids. For such reads, report the actual evidence/deliverable and leave test_results empty, or use not_run/blocked/inconclusive with a concrete reason. Use test_results pass/fail only when the recorded trusted tool evidence supplies that actual outcome and covers that exact task acceptance_id; evidence_ref must be the same operation reference also listed in evidence. For fixed verifiers, use their complete frozen policy/binding coverage and actual check outcomes, not a selected passing subset or another task's acceptance IDs. For command_test_v1, success means observations were collected, not all tests passed. Read facts.status and all mapped case outcomes: the source review uses the original spec coverage, while your own test_results can use only the bundle's command_acceptance_rules. Without an explicit reviewer rule, cite the real operation as evidence but do not invent a passing reviewer criterion. A self check does not replace an assigned independent review. Keep source delivery, client HANDOFF ACK, and downstream semantic review separate: a reviewer can only accept a real acknowledged source submission after its required independent checks. When review_targets remain unresolved, follow the TeamReviewDecision format instead of RoleResult; after accepted review continue any remaining work under the same original grant, and hand off your own RoleResult only when that work is ready.`
