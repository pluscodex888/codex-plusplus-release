package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// This immutable quota reservation is not an issue claim. In particular it
// never invents an issue or enters the issue diagnosis/reconciliation lifecycle.
const teamInitialDecompositionReservation = "initial_decomposition"

type preparedInitialDecomposition struct {
	claim model.TeamExpertEscalation
	quote model.TeamRoleQuote
}

// Prepare large immutable inputs outside the admission transaction. The
// accepted plan, not an arbitrary purpose field, proves this exceptional route.
func (s TeamRunService) prepareInitialDecomposition(ctx context.Context, p *VerifiedRoleBundle) (*preparedInitialDecomposition, error) {
	if p.Task.Purpose != teamInitialDecomposition {
		return nil, nil
	}
	run, task, bundle := p.Run, p.Task, p.Bundle
	denied := teamProtocolError("team_decomposition_claim_invalid", 409, "initial decomposition requires its unique frozen heavy-project assignment")
	if run.State != "running" || run.ParentRunID != "" || run.WorkstreamKind == "intake" || task.State != "ready" || task.RoleKey != model.TeamRoleTechnicalExpert || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || bundle.Purpose != task.Purpose || bundle.ProjectID != run.ProjectID || len(bundle.WritePaths) != 0 {
		return nil, denied
	}
	db := s.DB.WithContext(ctx)
	var snapshot model.TeamExecutionSnapshot
	if err := db.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return nil, err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.TemplateKey != model.TeamTemplateHeavy {
		return nil, denied
	}
	var candidate model.TeamHandoffCandidate
	if err := db.Where("id = ? AND run_id = ? AND run_version = ? AND kind = ? AND state = ?", run.AcceptedCandidateID, run.ID, run.Version, "plan", "accepted").First(&candidate).Error; err != nil {
		return nil, err
	}
	var plan dto.TeamPlan
	if common.DecodeJsonStrict([]byte(candidate.PlanJSON), &plan) != nil || len(plan.Tasks) != 1 || initialDecompositionTaskCount(plan) != 1 || plan.ComplexityAssessment == nil || plan.ComplexityAssessment.Outcome != teamComplexityComplex {
		return nil, denied
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil {
		return nil, denied
	}
	expected := plan.Tasks[0]
	expected.ComplexityAssessment, expected.GoalAnchorDigest = plan.ComplexityAssessment, task.GoalAnchorDigest
	want, err := common.Marshal(expected)
	if err != nil {
		return nil, err
	}
	got, err := common.Marshal(spec)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(want, got) || spec.TaskKey != task.TaskKey || spec.RoleKey != task.RoleKey || spec.MaxModelSteps != task.MaxModelSteps || task.GoalAnchorDigest != run.GoalAnchorDigest {
		return nil, denied
	}
	owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
	base, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, candidate.BaseReceiptID)
	if err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if base.ProjectID != run.ProjectID || base.BindingID != run.BindingID || common.DecodeJsonStrict([]byte(base.EnvelopeJSON), &envelope) != nil {
		return nil, denied
	}
	// Reuse the existing loaded-evidence, role/tool and complexity policy.
	if err := ValidateTeamPlan(plan, config, envelope, base.ID, run.MaxModelSteps-run.StartedModelSteps); err != nil {
		return nil, err
	}
	current, err := (TeamContextService{DB: s.DB}).Read(ctx, owner, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	var currentEnvelope dto.TeamContextEnvelope
	if current.BindingID != run.BindingID || current.ProjectID != run.ProjectID || current.WorkspaceEpoch != run.WorkspaceEpoch || common.DecodeJsonStrict([]byte(current.EnvelopeJSON), &currentEnvelope) != nil || currentEnvelope.CapabilitiesDigest != run.CapabilitiesDigest {
		return nil, denied
	}
	var handoff struct {
		Baseline json.RawMessage `json:"decomposition_baseline"`
	}
	if err := common.Unmarshal([]byte(currentEnvelope.Handoff.Content), &handoff); err != nil {
		return nil, err
	}
	if len(handoff.Baseline) != 0 && string(handoff.Baseline) != "null" {
		return nil, teamProtocolError("team_decomposition_duplicate", 409, "an existing decomposition baseline must be resumed, not regenerated")
	}
	var quote model.TeamRoleQuote
	if err := db.Where("id = ? AND owner_key = ? AND run_id = ? AND task_id = ?", bundle.QuoteRef, run.OwnerKey, run.ID, task.ID).First(&quote).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_expert_quote_required", 409, "initial decomposition requires its current server quote")
		}
		return nil, err
	}
	priceDigest, err := TeamJSONDigest([]byte(quote.PricesJSON))
	if err != nil || quote.PriceDigest != priceDigest || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != bundle.InputSnapshotID || bundle.Deadline > quote.ExpiresAt || quote.ExpiresAt <= time.Now().Unix() || quote.EstimatedQuota < 0 || quote.EstimatedQuota > math.MaxInt32 {
		return nil, teamProtocolError("team_expert_quote_required", 409, "initial decomposition quote does not match frozen execution")
	}
	if run.MaxModelSteps-run.StartedModelSteps < task.MaxModelSteps || run.MaxCostQuota-run.SettledQuota-run.ReservedQuota < quote.EstimatedQuota {
		return nil, teamProtocolError("team_budget_exceeded", 409, "initial decomposition requires the remaining frozen budget")
	}
	var routes int64
	if err := db.Model(&model.Ability{}).Joins("JOIN channels ON channels.id = abilities.channel_id").Where("abilities.model = ? AND abilities.enabled = ? AND channels.status = ?", task.Model, true, common.ChannelStatusEnabled).Count(&routes).Error; err != nil {
		return nil, err
	}
	if routes == 0 {
		return nil, teamProtocolError("team_expert_model_unavailable", 409, "the frozen expert model is unavailable")
	}
	assessment, err := common.Marshal(plan.ComplexityAssessment)
	if err != nil {
		return nil, err
	}
	return &preparedInitialDecomposition{quote: quote, claim: model.TeamExpertEscalation{
		OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, RunID: run.ID, ExpertTaskID: task.ID,
		InputSnapshotID: bundle.InputSnapshotID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch,
		CandidateKey: teamScopeKey("initial-decomposition/v1", run.OwnerKey, run.ProjectID), EvidenceDigest: TeamBytesDigest(assessment),
		BundleDigest: bundle.Digest, QuoteID: quote.ID, Deadline: bundle.Deadline, State: teamInitialDecompositionReservation, Version: 1,
	}}, nil
}

// Called only under the ordinary run/task admission locks, in the very same
// transaction that inserts the first grant. A rejected grant rolls it back;
// original-token replay returns before this point and consumes no second slot.
func (p *preparedInitialDecomposition) reserveLocked(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	if p == nil {
		return nil
	}
	var count int64
	if err := tx.Model(&model.TeamProject{}).Where("id = ? AND owner_key = ? AND active_run_id = ?", run.ProjectID, run.OwnerKey, run.ID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_decomposition_claim_invalid", 409, "initial decomposition requires the active primary run")
	}
	if err := tx.Model(&model.TeamTask{}).Joins("JOIN team_runs ON team_runs.id = team_tasks.run_id").Where("team_runs.owner_key = ? AND team_runs.project_id = ? AND team_tasks.purpose = ?", run.OwnerKey, run.ProjectID, teamInitialDecomposition).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_decomposition_duplicate", 409, "initial decomposition already has another persisted task")
	}
	if err := tx.Model(&model.TeamRoleQuote{}).Where("id = ? AND price_digest = ? AND expires_at > ?", p.quote.ID, p.quote.PriceDigest, time.Now().Unix()).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return teamProtocolError("team_expert_quote_required", 409, "initial decomposition quote changed before grant")
	}
	if run.MaxModelSteps-run.StartedModelSteps < task.MaxModelSteps || run.MaxCostQuota-run.SettledQuota-run.ReservedQuota < p.quote.EstimatedQuota {
		return teamProtocolError("team_budget_exceeded", 409, "initial decomposition budget changed before grant")
	}
	limited, err := teamExpertHourlyLimitReached(tx, run.OwnerKey, run.ProjectID, time.Now().Unix())
	if err != nil {
		return err
	}
	if limited {
		return teamProtocolError("team_expert_hourly_limit", 429, "technical expert assistance is limited to three escalations per hour")
	}
	claim := p.claim
	claim.ID, claim.CreatedAt, claim.UpdatedAt = common.GetUUID(), time.Now().Unix(), time.Now().Unix()
	return tx.Create(&claim).Error
}

func validateInitialDecompositionClaimLocked(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	var count int64
	err := tx.Table("team_expert_escalations AS claim").Joins("JOIN team_role_bundle_records AS bundle ON bundle.task_id = claim.expert_task_id AND bundle.run_id = claim.run_id AND bundle.input_snapshot_id = claim.input_snapshot_id AND bundle.run_version = claim.run_version AND bundle.worker_epoch = claim.worker_epoch AND bundle.digest = claim.bundle_digest").Where("claim.owner_key = ? AND claim.project_id = ? AND claim.run_id = ? AND claim.expert_task_id = ? AND claim.state = ? AND claim.issue_id = '' AND claim.candidate_key = ? AND claim.run_version = ? AND claim.worker_epoch = ? AND claim.deadline > ?", run.OwnerKey, run.ProjectID, run.ID, task.ID, teamInitialDecompositionReservation, teamScopeKey("initial-decomposition/v1", run.OwnerKey, run.ProjectID), run.Version, run.WorkerEpoch, time.Now().Unix()).Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch {
		return teamProtocolError("team_expert_claim_conflict", 409, "initial decomposition requires its original bounded reservation")
	}
	return nil
}
