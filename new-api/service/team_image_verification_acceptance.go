package service

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Called only after validateTeamImageVerificationOperation has authenticated
// the complete frozen request, result and source provenance. Explicit plan
// authority is separate from both a spec's claims and the client's verdict.
func deriveTeamImageVerificationAcceptance(tx *gorm.DB, reviewer model.TeamTask, bundle TeamRoleBundle, operation model.TeamToolOperation, verifiedFacts json.RawMessage) (string, []string, error) {
	if operation.State != "completed" || len(verifiedFacts) == 0 {
		return "", nil, nil
	}
	if operation.ToolName != teamImageVerificationTool || operation.TaskID != reviewer.ID || operation.RunID != reviewer.RunID || reviewer.ID != bundle.TaskID || reviewer.RoleKey != bundle.RoleSnapshot.RoleKey || operation.RequestJSON == nil {
		return "", nil, teamImageVerificationInvalid()
	}
	var facts teamImageVerificationFacts
	if decodeTeamVerificationJSON(verifiedFacts, &facts) != nil {
		return "", nil, teamImageVerificationInvalid()
	}
	if facts.Status != "pass" && facts.Status != "fail" {
		return "", nil, nil
	}
	input, err := selectTeamImageVerificationBinding(bundle, []byte(*operation.RequestJSON))
	if err != nil {
		return "", nil, err
	}
	binding, _, err := parseTeamImageVerificationBinding([]byte(input.Body))
	if err != nil {
		return "", nil, err
	}
	if facts.BindingDigest != input.Digest {
		return "", nil, teamImageVerificationInvalid()
	}
	var source model.TeamTask
	if err = tx.Where("id = ? AND run_id = ?", binding.Target.TaskID, reviewer.RunID).First(&source).Error; err != nil {
		return "", nil, err
	}
	if source.ID == reviewer.ID || source.RoleKey == reviewer.RoleKey || source.AcceptanceOwner != reviewer.RoleKey {
		return "", nil, nil
	}
	var row model.TeamRoleBundleRecord
	if err = tx.Where("task_id = ? AND run_id = ?", source.ID, source.RunID).First(&row).Error; err != nil {
		return "", nil, err
	}
	sourceBundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return "", nil, err
	}
	sourceVersion := binding.PlanVersion
	if source.PlanVersion != binding.PlanVersion {
		var run model.TeamRun
		if err = tx.Where("id = ?", reviewer.RunID).First(&run).Error; err != nil {
			return "", nil, err
		}
		if binding.PlanVersion != reviewer.PlanVersion {
			return "", nil, teamImageVerificationInvalid()
		}
		// This derives evidence from an already completed operation, including
		// historical reviewers. It cannot grant new execution at that version.
		run.Version, run.WorkerEpoch = reviewer.PlanVersion, reviewer.WorkerEpoch
		if _, _, err = readTeamReviewSourceBundle(tx, run, reviewer, source); err != nil {
			return "", nil, err
		}
		sourceVersion = source.PlanVersion
	}
	ids, authorized := teamImageVerificationMachineAuthorityAtVersion(source, *sourceBundle, *binding, sourceVersion)
	if !authorized {
		return "", nil, nil
	}
	// This does not alter the source's other acceptance IDs. Existing semantic
	// review still requires coverage of every criterion, including visual work.
	return facts.Status, append([]string(nil), ids...), nil
}

// Keep this instruction in the actual planner request; an optional field in a
// DTO alone does not teach the coordinator how to produce a valid declaration.
const teamImageAcceptancePlannerInstruction = `For fixed image checks, declare optional image_acceptance_rules on the source delivery task only when its acceptance_ids contain separate, entirely machine-checkable criteria. Each rule is {"acceptance_id":"an existing acceptance_id of the source task","kind":"machine_image_v1","spec_ref":"file:an actually loaded JSON specification path","spec_sha256":"copy the exact loaded file digest","check_ids":["every check_id for that coverage in the specification"]}. Bind the same loaded file in input_refs and input_bindings under asset_specification, visual_specification or asset_manifest. The file must use team-image-verification-spec/v1; its coverage, asset_list and checks must be complete and match these IDs. Do not calculate or invent a digest, omit a check, weaken a standard, or relabel an existing visual or integration criterion as machine-only. Keep visual, text/brand quality, licensing, accessibility and page integration as separate acceptance IDs with their own real evidence. Only dimensions, MIME, max_bytes and alpha rules are supported by this fixed verifier. Assign verify_image_assets only to an independent review task with a real dependency on the source delivery and only when the client capability is present. Its parameters select the frozen specification and exact submission_id, never new expected values. A complete tool result plus the source's accepted typed declaration can cover only the declared machine IDs; it never completes the project or proves visual quality. Omit image_acceptance_rules for ordinary tasks or missing/unloaded specifications; leave the gap owned by assistant and plan the missing work without inventing a file or requiring the user to hand-write a protocol. First-slice verification is review-only; do not assign it to the image-only art role or assume self-check can replace independent acceptance.`
