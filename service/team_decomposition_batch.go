package service

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamDecompositionBatch = "decomposition_batch"

// The original blueprint and accepted task/submission rows are authoritative.
// This projection is reconstructed, never a second mutable backlog.
type teamDecompositionProgress struct {
	Baseline         *dto.TeamDecompositionBaseline
	Source           *model.TeamTask
	Accepted         map[string]string
	AcceptedVersions map[string]int64
	Pending          []string
}

func readTeamDecompositionProgressTx(tx *gorm.DB, run model.TeamRun) (*teamDecompositionProgress, error) {
	var origin model.TeamContextContinuation
	err := tx.Where("run_id = ? AND trigger_kind = ?", run.ID, teamInitialDecomposition).Order("source_plan_version, id").First(&origin).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var source model.TeamTask
	var candidate model.TeamHandoffCandidate
	if tx.Where("id = ? AND run_id = ?", origin.TriggerCandidateID, run.ID).First(&candidate).Error != nil || tx.Where("id = ? AND run_id = ?", candidate.TaskID, run.ID).First(&source).Error != nil {
		return nil, teamContinuationConflict()
	}
	baseline, sourceRow, err := readCommittedTeamInitialDecompositionTx(tx, run, origin.TriggerCandidateID, origin.CommittedReceiptID, source.State == "succeeded")
	if err != nil {
		return nil, err
	}
	if source.State == "succeeded" {
		if _, _, _, err := readTeamAcceptedSourceProof(tx, run, source.ID); err != nil {
			return nil, err
		}
	}
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	var handoff map[string]json.RawMessage
	if tx.Where("id = ? AND owner_key = ? AND binding_id = ? AND project_id = ?", run.InputSnapshotID, run.OwnerKey, run.BindingID, run.ProjectID).First(&receipt).Error != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || common.DecodeJsonStrict([]byte(envelope.Handoff.Content), &handoff) != nil {
		return nil, teamContinuationConflict()
	}
	full, _ := common.Marshal(baseline)
	if !equalTeamVerificationJSON(handoff["decomposition_baseline"], full) {
		return nil, teamContinuationConflict()
	}
	p := &teamDecompositionProgress{Baseline: baseline, Source: sourceRow, Accepted: map[string]string{}, AcceptedVersions: map[string]int64{}, Pending: []string{}}
	var tasks []model.TeamTask
	if err = tx.Where("run_id = ? AND state = ? AND plan_version > ?", run.ID, "succeeded", source.PlanVersion).Order("plan_version, id").Find(&tasks).Error; err != nil {
		return nil, err
	}
	for _, item := range baseline.Tasks {
		for _, task := range tasks {
			if task.TaskKey != item.TaskID {
				continue
			}
			var spec dto.TeamPlannedTask
			if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil || !teamDecompositionTaskMatches(item, spec) || task.GoalAnchorDigest != run.GoalAnchorDigest {
				return nil, teamContinuationConflict()
			}
			if _, _, _, err = readTeamAcceptedSourceProof(tx, run, task.ID); err != nil {
				return nil, err
			}
			// More than one accepted execution of the same immutable obligation
			// is ambiguous; never select a convenient latest result.
			if p.Accepted[item.TaskID] != "" {
				return nil, teamContinuationConflict()
			}
			p.Accepted[item.TaskID] = task.ID
			p.AcceptedVersions[item.TaskID] = task.PlanVersion
		}
		if p.Accepted[item.TaskID] == "" {
			p.Pending = append(p.Pending, item.TaskID)
		}
	}
	return p, nil
}

func (p *teamDecompositionProgress) projection(version int64) map[string]any {
	pending, _ := common.Marshal(p.Pending)
	next := "continue_original_blueprint"
	if len(p.Pending) == 0 {
		next = "whole_project_acceptance"
	}
	return map[string]any{"source_task_id": p.Source.ID, "blueprint_id": p.Baseline.BlueprintID, "blueprint_revision": p.Baseline.Revision, "blueprint_digest": p.Baseline.Digest, "plan_version": version, "total_tasks": len(p.Baseline.Tasks), "remaining_tasks": len(p.Pending), "remaining_digest": TeamBytesDigest(pending), "coordinator_role": model.TeamRoleAssistant, "next_action": next, "project_complete": false}
}

// Empty old-task obligations are valid only for a genuinely accepted batch.
// Its remaining obligations are still the complete original blueprint.
func validateTeamDecompositionBatchRecordTx(tx *gorm.DB, run model.TeamRun, row model.TeamContextContinuation) error {
	if row.TriggerKind != teamDecompositionBatch {
		return nil
	}
	var cause model.TeamCoordinatorTransition
	var final model.TeamTask
	var proof struct {
		Kind              string `json:"trigger_kind"`
		FinalizerID       string `json:"finalizer_id"`
		ModelStepID       string `json:"model_step_id"`
		SourceID          string `json:"source_task_id"`
		Remaining         int    `json:"remaining_tasks"`
		BlueprintID       string `json:"blueprint_id"`
		BlueprintDigest   string `json:"blueprint_digest"`
		BlueprintRevision int64  `json:"blueprint_revision"`
		Total             int    `json:"total_tasks"`
		RemainingDigest   string `json:"remaining_digest"`
	}
	if tx.Where("id = ? AND run_id = ?", row.TriggerCauseID, run.ID).First(&cause).Error != nil || cause.FromVersion != row.SourcePlanVersion || cause.ToVersion != row.TargetPlanVersion || common.Unmarshal([]byte(cause.CauseJSON), &proof) != nil || proof.Kind != teamDecompositionBatch || proof.Remaining < 1 || tx.Where("id = ? AND run_id = ? AND plan_version = ? AND role_key = ? AND state = ? AND next_action = ?", proof.FinalizerID, run.ID, row.SourcePlanVersion, model.TeamRoleAssistant, "succeeded", "batch_accepted").First(&final).Error != nil || cause.Fingerprint != TeamBytesDigest([]byte("decomposition-batch/v1:"+run.ID+":"+final.ID)) {
		return teamContinuationConflict()
	}
	var step model.TeamModelStep
	var accepted model.TeamSemanticAcceptance
	var candidate model.TeamHandoffCandidate
	if tx.Where("id = ? AND run_id = ? AND task_id = ?", proof.ModelStepID, run.ID, final.ID).First(&step).Error != nil || validateTeamCompletedStep(tx, step) != nil || tx.Where("run_id = ? AND review_task_id = ? AND model_step_id = ? AND decision = ?", run.ID, final.ID, step.ID, "accept").First(&accepted).Error != nil || !teamStepContainsJSON(step, []byte(accepted.EvidenceJSON)) || tx.Where("id = ? AND run_id = ? AND run_version = ? AND kind = ? AND state = ?", row.TriggerCandidateID, run.ID, row.SourcePlanVersion, "plan", "accepted").First(&candidate).Error != nil {
		return teamContinuationConflict()
	}
	p, err := readTeamDecompositionProgressTx(tx, run)
	if err != nil || p == nil || p.Source.ID != proof.SourceID || p.Baseline.BlueprintID != proof.BlueprintID || p.Baseline.Digest != proof.BlueprintDigest || p.Baseline.Revision != proof.BlueprintRevision || len(p.Baseline.Tasks) != proof.Total {
		return teamContinuationConflict()
	}
	pendingAtClose := []string{}
	for _, item := range p.Baseline.Tasks {
		if acceptedVersion := p.AcceptedVersions[item.TaskID]; acceptedVersion == 0 || acceptedVersion > row.SourcePlanVersion {
			pendingAtClose = append(pendingAtClose, item.TaskID)
		}
	}
	pendingBytes, _ := common.Marshal(pendingAtClose)
	if len(pendingAtClose) != proof.Remaining || TeamBytesDigest(pendingBytes) != proof.RemainingDigest {
		return teamContinuationConflict()
	}
	return nil
}

func teamDecompositionCompletionGate(tx *gorm.DB, run model.TeamRun) error {
	p, err := readTeamDecompositionProgressTx(tx, run)
	if err != nil {
		return err
	}
	if p != nil && (p.Source.State != "succeeded" || len(p.Pending) != 0) {
		return teamProtocolError("team_project_not_ready", 409, "project still has unaccepted blueprint work")
	}
	return nil
}

type TeamDecompositionBatchAdvance struct {
	Handled        bool   `json:"handled"`
	State          string `json:"state,omitempty"`
	ContinuationID string `json:"continuation_id,omitempty"`
	RemainingTasks int    `json:"remaining_tasks,omitempty"`
	NextAction     string `json:"next_action,omitempty"`
}

// AdvanceDecompositionBatch is called after actual final-assistant acceptance,
// before whole-project completion. It retains the run, quota counters, original
// blueprint and user turn. A batch is not a project_result or another user turn.
func (s TeamRunService) AdvanceDecompositionBatch(ctx context.Context, owner TeamOwner, runID, finalizerID, stepID string) (*TeamDecompositionBatchAdvance, error) {
	result := &TeamDecompositionBatchAdvance{}
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", runID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error; err != nil {
			return err
		}
		p, err := readTeamDecompositionProgressTx(tx, run)
		if err != nil || p == nil {
			return err
		}
		var final model.TeamTask
		var spec dto.TeamPlannedTask
		if tx.Where("id = ? AND run_id = ?", finalizerID, run.ID).First(&final).Error != nil || final.RoleKey != model.TeamRoleAssistant || common.DecodeJsonStrict([]byte(final.Specification), &spec) != nil || spec.ActivityKind != "handoff" {
			return teamContinuationConflict()
		}
		fingerprint := TeamBytesDigest([]byte("decomposition-batch/v1:" + run.ID + ":" + final.ID))
		var previous model.TeamCoordinatorTransition
		err = tx.Where("run_id = ? AND fingerprint = ?", run.ID, fingerprint).First(&previous).Error
		if err == nil {
			var proof struct {
				ModelStepID string `json:"model_step_id"`
			}
			var row model.TeamContextContinuation
			if common.Unmarshal([]byte(previous.CauseJSON), &proof) != nil || proof.ModelStepID != stepID || tx.Where("run_id = ? AND trigger_kind = ? AND trigger_cause_id = ?", run.ID, teamDecompositionBatch, previous.ID).First(&row).Error != nil || row.State == "canceled" || run.State == "canceled" || run.State == "cancel_requested" || run.State == "failed" {
				return teamContinuationConflict()
			}
			if err := validateTeamDecompositionBatchRecordTx(tx, run, row); err != nil {
				return err
			}
			*result = TeamDecompositionBatchAdvance{Handled: true, State: run.State, ContinuationID: row.ID, RemainingTasks: len(p.Pending), NextAction: run.NextAction}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if len(p.Pending) == 0 {
			return nil
		}
		budgetWaiting := run.State == "awaiting_user" && run.NextAction == "decomposition_budget_required"
		if run.State != "running" && !budgetWaiting || final.State != "running" || final.PlanVersion != run.Version || p.Source.State != "succeeded" {
			return teamContinuationConflict()
		}
		var acceptance model.TeamSemanticAcceptance
		var step model.TeamModelStep
		if tx.Where("run_id = ? AND review_task_id = ? AND model_step_id = ? AND decision = ?", run.ID, final.ID, stepID, "accept").First(&acceptance).Error != nil || tx.Where("id = ? AND run_id = ? AND task_id = ?", stepID, run.ID, final.ID).First(&step).Error != nil || validateTeamCompletedStep(tx, step) != nil || !teamStepContainsJSON(step, []byte(acceptance.EvidenceJSON)) {
			return teamContinuationConflict()
		}
		if budgetWaiting {
			*result = TeamDecompositionBatchAdvance{Handled: true, State: run.State, RemainingTasks: len(p.Pending), NextAction: run.NextAction}
			return nil
		}
		// A final assistant may review several sources. Until its current graph
		// is closed, leave the ordinary completion-pending path unchanged.
		if err = teamProjectExecutionCompletionGate(tx, run, final.ID, "running"); err != nil {
			var protocol *dto.TeamProtocolError
			if errors.As(err, &protocol) && protocol.Code == "team_project_not_ready" {
				return nil
			}
			return err
		}
		now := time.Now().Unix()
		if run.MaxModelSteps-run.StartedModelSteps < 2 || run.SettledQuota+run.ReservedQuota >= run.MaxCostQuota {
			run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "awaiting_user", "decomposition_budget_required", 0, now
			if err = tx.Save(&run).Error; err != nil {
				return err
			}
			*result = TeamDecompositionBatchAdvance{Handled: true, State: run.State, RemainingTasks: len(p.Pending), NextAction: run.NextAction}
			return appendTeamRunEvent(tx, &run, "decomposition.budget_required", p.projection(run.Version))
		}
		if run.Version >= 9007199254740991 {
			return teamContinuationConflict()
		}
		var candidate model.TeamHandoffCandidate
		if tx.Where("id = ? AND run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.AcceptedCandidateID, run.ID, run.Version, "plan", "accepted").First(&candidate).Error != nil {
			return teamContinuationConflict()
		}
		proof := p.projection(run.Version)
		proof["trigger_kind"] = teamDecompositionBatch
		proof["finalizer_id"], proof["model_step_id"] = final.ID, step.ID
		body, err := common.Marshal(proof)
		if err != nil {
			return err
		}
		cause := model.TeamCoordinatorTransition{ID: common.GetUUID(), RunID: run.ID, Fingerprint: fingerprint, FromVersion: run.Version, ToVersion: run.Version + 1, CauseJSON: model.TeamDocument(body), CreatedAt: now}
		if err = tx.Create(&cause).Error; err != nil {
			return err
		}
		// This coordinator's actual acceptance closes a batch, not a fabricated
		// independently reviewed role submission or whole-project completion.
		if err = tx.Model(&final).Updates(map[string]any{"state": "succeeded", "next_action": "batch_accepted", "updated_at": now}).Error; err != nil {
			return err
		}
		if err = succeedTeamTaskDispatchTx(tx, run, final.ID, map[string]any{"batch_transition_id": cause.ID, "project_completed": false}); err != nil {
			return err
		}
		var receipt model.TeamContextReceipt
		var envelope dto.TeamContextEnvelope
		if tx.Where("id = ? AND owner_key = ?", run.InputSnapshotID, run.OwnerKey).First(&receipt).Error != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil {
			return teamContinuationConflict()
		}
		registry, _, err := teamDocumentRegistryFromHandoff([]byte(envelope.Handoff.Content))
		if err != nil {
			return err
		}
		row := model.TeamContextContinuation{ID: common.GetUUID(), RunID: run.ID, TriggerCandidateID: candidate.ID, TriggerKind: teamDecompositionBatch, TriggerCauseID: cause.ID, CommittedReceiptID: receipt.ID, RegistryDigest: TeamBytesDigest(registry), SourcePlanVersion: run.Version, TargetPlanVersion: run.Version + 1, ObligationsJSON: "[]", State: "pending_quiescence", CreatedAt: now, UpdatedAt: now}
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		run.ContextContinuationID, run.State, run.NextAction = row.ID, "awaiting_quiescence", "reconcile_context_continuation"
		run.NextCheckAt, run.UpdatedAt = now, now
		if err = tx.Model(&model.TeamGrant{}).Where("run_id = ? AND state = ?", run.ID, "active").Update("state", "revoked").Error; err != nil {
			return err
		}
		if err = tx.Save(&run).Error; err != nil {
			return err
		}
		*result = TeamDecompositionBatchAdvance{Handled: true, State: run.State, ContinuationID: row.ID, RemainingTasks: len(p.Pending), NextAction: run.NextAction}
		return appendTeamRunEvent(tx, &run, "decomposition.batch_accepted", proof)
	})
	return result, err
}
