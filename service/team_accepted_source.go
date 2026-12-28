package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamAcceptedSourceInstruction = `Historical accepted_sources are read-only original deliveries. To reuse one, copy its exact accepted:<task_id> ref into both input_refs and a semantic input_bindings entry. This creates an explicit read dependency, not another execution or review assignment. Do not guess IDs, rewrite the original delivery, repeat completed asset production, or use continuation: for already accepted work. Pending independent reviews still require context_continuation assignments. Validate actual current local file bytes before using any historical artifact.`

func teamAcceptedSourceError() error {
	return teamProtocolError("team_accepted_source_invalid", 409, "accepted source is unavailable for this assignment")
}

func teamAcceptedSourceID(ref string) string {
	if !strings.HasPrefix(ref, "accepted:") {
		return ""
	}
	id := strings.TrimPrefix(ref, "accepted:")
	if len(id) != 32 {
		return ""
	}
	for _, c := range id {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return ""
		}
	}
	return id
}

// Resolve original records without relaxing the execution bundle's version
// fence. A successful task flag alone is not independent semantic acceptance.
func readTeamAcceptedSource(tx *gorm.DB, run model.TeamRun, id string) (*model.TeamTask, *TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	source, bundle, row, err := readTeamAcceptedSourceProof(tx, run, id)
	if err != nil {
		return nil, nil, nil, err
	}
	if source.PlanVersion >= run.Version {
		return nil, nil, nil, teamAcceptedSourceError()
	}
	return source, bundle, row, nil
}

// Read-only proof shared with consumers of already accepted current-plan
// dependencies. The public accepted:<id> path above remains historical-only.
// This does not rewrite run.Version or grant pending sources acceptance.
func readTeamAcceptedSourceProof(tx *gorm.DB, run model.TeamRun, id string) (*model.TeamTask, *TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	denied := teamAcceptedSourceError()
	var source model.TeamTask
	var submission model.TeamRoleSubmission
	var row model.TeamRoleBundleRecord
	var acceptance model.TeamSemanticAcceptance
	if teamAcceptedSourceID("accepted:"+id) == "" {
		return nil, nil, nil, denied
	}
	if err := tx.Where("id = ? AND run_id = ?", id, run.ID).First(&source).Error; err != nil {
		return nil, nil, nil, denied
	}
	if source.State != "succeeded" || source.PlanVersion > run.Version || source.PlanVersion < 1 || source.WorkerEpoch < 1 || source.WorkerEpoch > run.WorkerEpoch {
		return nil, nil, nil, denied
	}
	if tx.Where("task_id = ? AND run_id = ? AND state = ?", id, run.ID, "accepted").First(&submission).Error != nil ||
		tx.Where("id = ? AND task_id = ? AND run_id = ?", submission.BundleID, id, run.ID).First(&row).Error != nil ||
		tx.Where("submission_id = ? AND run_id = ? AND decision = ?", submission.ID, run.ID, "accept").First(&acceptance).Error != nil {
		return nil, nil, nil, denied
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil || row.RunVersion != source.PlanVersion || row.WorkerEpoch != source.WorkerEpoch || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch || bundle.RoleSnapshot.RoleKey != source.RoleKey {
		return nil, nil, nil, denied
	}
	resultDigest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	sourceDigest, sourceErr := TeamJSONDigest([]byte(source.ResultJSON))
	if err != nil || sourceErr != nil || resultDigest != submission.ResultDigest || resultDigest != source.ResultDigest || sourceDigest != resultDigest {
		return nil, nil, nil, denied
	}
	var original model.TeamContextReceipt
	if tx.Where("id = ? AND owner_key = ?", row.InputSnapshotID, run.OwnerKey).First(&original).Error != nil || verifyTeamContextMirror(original) != nil {
		return nil, nil, nil, denied
	}
	var envelope dto.TeamContextEnvelope
	if common.Unmarshal([]byte(original.EnvelopeJSON), &envelope) != nil || original.UserID != run.UserID || original.AnswerUserID != run.AnswerUserID || original.TeamID != run.TeamID || original.ProjectID != run.ProjectID || original.BindingID != run.BindingID || original.SessionID != run.SessionID || original.WorkspaceEpoch != run.WorkspaceEpoch || envelope.WorkspaceID != run.WorkspaceID || envelope.ClientInstanceID != run.ClientInstanceID || original.Digest != bundle.InputDigest {
		return nil, nil, nil, denied
	}
	// The original specification must still be the one accepted by the client.
	var planCandidate model.TeamHandoffCandidate
	var plan dto.TeamPlan
	if tx.Where("run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.ID, source.PlanVersion, "plan", "accepted").First(&planCandidate).Error != nil || common.DecodeJsonStrict([]byte(planCandidate.PlanJSON), &plan) != nil {
		return nil, nil, nil, denied
	}
	originalSpec := false
	for _, spec := range plan.Tasks {
		if spec.TaskKey != source.TaskKey || spec.RoleKey != source.RoleKey {
			continue
		}
		spec.GoalAnchorDigest = source.GoalAnchorDigest
		if spec.Purpose == teamInitialDecomposition {
			spec.ComplexityAssessment = plan.ComplexityAssessment
		}
		body, e := common.Marshal(spec)
		expected, e1 := TeamJSONDigest(body)
		actual, e2 := TeamJSONDigest([]byte(source.Specification))
		originalSpec = e == nil && e1 == nil && e2 == nil && expected == actual
	}
	var candidate model.TeamHandoffCandidate
	if !originalSpec || tx.Where("id = ? AND run_id = ? AND task_id = ? AND kind = ? AND state = ?", submission.CandidateID, run.ID, source.ID, "role_result", "accepted").First(&candidate).Error != nil || candidate.CommittedReceiptID == "" {
		return nil, nil, nil, denied
	}
	var committed model.TeamContextReceipt
	var committedEnvelope dto.TeamContextEnvelope
	if tx.Where("id = ? AND owner_key = ? AND binding_id = ? AND team_id = ? AND project_id = ? AND workspace_epoch = ?", candidate.CommittedReceiptID, run.OwnerKey, run.BindingID, run.TeamID, run.ProjectID, run.WorkspaceEpoch).First(&committed).Error != nil || verifyTeamContextMirror(committed) != nil || common.Unmarshal([]byte(committed.EnvelopeJSON), &committedEnvelope) != nil || committedEnvelope.Handoff.Content != string(candidate.Content) || committedEnvelope.Handoff.FileDigest != candidate.FileDigest || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest {
		return nil, nil, nil, denied
	}
	var handoff map[string]any
	if committedEnvelope.BaseContextReceiptID != candidate.BaseReceiptID || committedEnvelope.Handoff.PayloadDigest != candidate.PayloadDigest || common.Unmarshal([]byte(candidate.Content), &handoff) != nil || handoff["last_commit_id"] != candidate.CommitID {
		return nil, nil, nil, denied
	}
	var decision TeamReviewDecision
	decisionDigest, err := TeamJSONDigest([]byte(acceptance.EvidenceJSON))
	if err != nil || decisionDigest != acceptance.DecisionDigest || common.DecodeJsonStrict([]byte(acceptance.EvidenceJSON), &decision) != nil || decision.Decision != "accept" || decision.SubmissionID != submission.ID || decision.ResultDigest != resultDigest || len(decision.EvidenceRefs) == 0 {
		return nil, nil, nil, denied
	}
	var reviewer model.TeamTask
	var step model.TeamModelStep
	if tx.Where("id = ? AND run_id = ? AND role_key = ?", acceptance.ReviewTaskID, run.ID, source.AcceptanceOwner).First(&reviewer).Error != nil || reviewer.ID == source.ID || tx.Where("id = ? AND run_id = ? AND task_id = ?", acceptance.ModelStepID, run.ID, reviewer.ID).First(&step).Error != nil || validateTeamCompletedStep(tx, step) != nil || !teamStepContainsJSON(step, []byte(acceptance.EvidenceJSON)) {
		return nil, nil, nil, denied
	}
	var edges int64
	if err = tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, reviewer.ID, source.ID).Count(&edges).Error; err != nil {
		return nil, nil, nil, err
	}
	if edges != 1 {
		return nil, nil, nil, denied
	}
	return &source, bundle, &row, nil
}

// Proposal and client plan ACK both revalidate the original proof. The returned
// edges are persisted only by AcceptPlan's existing transaction.
func teamAcceptedPlanDependencies(tx *gorm.DB, run model.TeamRun, plan dto.TeamPlan, ids map[string]string) ([]model.TeamTaskDependency, error) {
	edges := []model.TeamTaskDependency{}
	for _, task := range plan.Tasks {
		seen := map[string]bool{}
		for _, ref := range task.InputRefs {
			if !strings.HasPrefix(ref, "accepted:") {
				continue
			}
			id := teamAcceptedSourceID(ref)
			bound := false
			for _, binding := range task.InputBindings {
				bound = bound || binding.Ref == ref
			}
			if id == "" || !bound {
				return nil, teamAcceptedSourceError()
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			if _, _, _, err := readTeamAcceptedSource(tx, run, id); err != nil {
				return nil, err
			}
			if ids != nil {
				if ids[task.TaskKey] == "" {
					return nil, teamAcceptedSourceError()
				}
				edges = append(edges, model.TeamTaskDependency{RunID: run.ID, TaskID: ids[task.TaskKey], DependsOnID: id})
			}
		}
	}
	return edges, nil
}

func readTeamAcceptedSourceBundle(tx *gorm.DB, run model.TeamRun, consumer, source model.TeamTask) (*TeamRoleBundle, *model.TeamRoleBundleRecord, error) {
	denied := teamAcceptedSourceError()
	if consumer.RunID != run.ID || source.RunID != run.ID || consumer.ID == source.ID || consumer.PlanVersion != run.Version || consumer.WorkerEpoch != run.WorkerEpoch {
		return nil, nil, denied
	}
	var spec dto.TeamPlannedTask
	ref, bound := "accepted:"+source.ID, false
	if common.DecodeJsonStrict([]byte(consumer.Specification), &spec) != nil || !teamStringContains(spec.InputRefs, ref) {
		return nil, nil, denied
	}
	for _, binding := range spec.InputBindings {
		bound = bound || binding.Ref == ref
	}
	var edges int64
	if !bound || tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, consumer.ID, source.ID).Count(&edges).Error != nil || edges != 1 {
		return nil, nil, denied
	}
	_, bundle, row, err := readTeamAcceptedSource(tx, run, source.ID)
	return bundle, row, err
}
