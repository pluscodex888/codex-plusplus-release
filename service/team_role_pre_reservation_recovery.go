package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamPreReservationReceipt = "team-role-pre-reservation-reconciliation/v1"
const teamPreReservationEvent = "role.pre_reservation_rejection_reconciled"

// Trusted adapter input, never decoded from a client assertion. The adapter
// verifies retained HTTP bytes, the closed provider window and joined executor.
// Database absence alone, a timeout or an HTTP status is not no-send evidence.
type TeamRolePreReservationProof struct {
	Schema                string `json:"schema"`
	RunID                 string `json:"run_id"`
	TaskID                string `json:"task_id"`
	GrantID               string `json:"grant_id"`
	RequestKey            string `json:"request_key"`
	ClientInstanceID      string `json:"client_instance_id"`
	ClientAttemptID       string `json:"client_attempt_id"`
	NativeThreadID        string `json:"native_thread_id"`
	RunVersion            int64  `json:"run_version"`
	WorkerEpoch           int64  `json:"worker_epoch"`
	TaskRevision          int64  `json:"task_revision"`
	SourceEventSequence   int64  `json:"source_event_sequence"`
	StartedModelSteps     int    `json:"started_model_steps"`
	TaskStartedModelSteps int    `json:"task_started_model_steps"`
	MaxModelSteps         int    `json:"max_model_steps"`
	MaxCostQuota          int64  `json:"max_cost_quota"`
	SettledQuota          int64  `json:"settled_quota"`
	RequestSHA256         string `json:"request_sha256"`
	ResponseSHA256        string `json:"response_sha256"`
	ClosureSHA256         string `json:"closure_sha256"`
	ExecutorSHA256        string `json:"executor_sha256"`
	HTTPStatus            int    `json:"http_status"`
	ResponseComplete      bool   `json:"response_complete"`
	ExecutorJoined        bool   `json:"executor_joined"`
	ProviderClosed        bool   `json:"provider_closed"`
	SendIntents           int    `json:"send_intents"`
	Forwarded             int    `json:"forwarded"`
	ToolOperations        int    `json:"tool_operations"`
	ObservedAt            int64  `json:"observed_at"`
}

// Records an honest rejection with no model-step/claim ID. No counters, old
// grants, planning results, task state or tool history are replaced.
func (s TeamRunService) ReconcileVerifiedRolePreReservation(ctx context.Context, owner TeamOwner, raw model.TeamDocument, digest string) (*TeamRoleNotForwardedReconciliation, error) {
	denied := teamRoleNotForwardedInvalid()
	var p TeamRolePreReservationProof
	if len(raw) == 0 || len(raw) > 16384 || !teamSHA256Digest(digest) || TeamBytesDigest([]byte(raw)) != digest || common.ValidateJSONNoDuplicateObjectKeys([]byte(raw)) != nil || common.DecodeJsonStrict([]byte(raw), &p) != nil {
		return nil, denied
	}
	if p.Schema != "team-role-pre-reservation-evidence/v1" || !p.ResponseComplete || !p.ExecutorJoined || !p.ProviderClosed || p.SendIntents != 0 || p.Forwarded != 0 || p.ToolOperations != 0 || p.HTTPStatus < 400 || p.HTTPStatus > 599 || p.ObservedAt <= 0 || p.ObservedAt > time.Now().Unix()+5 {
		return nil, denied
	}
	for _, value := range []string{p.RunID, p.TaskID, p.GrantID, p.RequestKey, p.ClientInstanceID, p.ClientAttemptID, p.NativeThreadID} {
		if !validTeamIdentifier(value) {
			return nil, denied
		}
	}
	for _, value := range []string{p.RequestSHA256, p.ResponseSHA256, p.ClosureSHA256, p.ExecutorSHA256} {
		if !teamSHA256Digest(value) {
			return nil, denied
		}
	}
	var result TeamRoleNotForwardedReconciliation
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), p.RunID)
		if err != nil {
			return err
		}
		var task model.TeamTask
		var grant model.TeamGrant
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", p.TaskID, p.RunID).First(&task).Error != nil || tx.Where("id = ? AND run_id = ? AND task_id = ?", p.GrantID, p.RunID, p.TaskID).First(&grant).Error != nil {
			return denied
		}
		if run.ClientInstanceID != p.ClientInstanceID || run.Version != p.RunVersion || run.WorkerEpoch != p.WorkerEpoch || task.PlanVersion != p.RunVersion || task.WorkerEpoch != p.WorkerEpoch || task.Version != p.TaskRevision || task.State != "running" || grant.RunVersion != p.RunVersion || grant.WorkerEpoch != p.WorkerEpoch || grant.State != "active" || grant.ExpiresAt > time.Now().Unix() || grant.TransportRecoveryID != "" || grant.ReportCorrectionID != "" || grant.FlowCheckID != "" || grant.VisualBindingDigest != "" {
			return denied
		}
		var events []model.TeamRunEvent
		if err = tx.Where("run_id = ? AND kind = ?", run.ID, teamPreReservationEvent).Find(&events).Error; err != nil {
			return err
		}
		for _, event := range events {
			var saved struct {
				Result TeamRoleNotForwardedReconciliation `json:"result"`
				Proof  model.TeamDocument                 `json:"proof"`
			}
			if common.Unmarshal([]byte(event.Payload), &saved) != nil {
				return denied
			}
			if saved.Result.GrantID != p.GrantID {
				continue
			}
			if saved.Result.EvidenceDigest != digest || TeamBytesDigest([]byte(saved.Proof)) != digest {
				return denied
			}
			result = saved.Result
			result.AlreadyReconciled = true
			return nil
		}
		if run.State != "running" || run.EventSequence != p.SourceEventSequence || run.StartedModelSteps != p.StartedModelSteps || task.StartedModelSteps != p.TaskStartedModelSteps || run.MaxModelSteps != p.MaxModelSteps || run.MaxCostQuota != p.MaxCostQuota || run.SettledQuota != p.SettledQuota || run.ReservedQuota != 0 {
			return denied
		}
		if err = requireTeamPreReservationUnconsumed(tx, run.ID, task.ID, grant.ID, p.RequestKey); err != nil {
			return err
		}
		result = TeamRoleNotForwardedReconciliation{Schema: teamPreReservationReceipt, RunID: run.ID, TaskID: task.ID, GrantID: grant.ID, RequestDigest: p.RequestSHA256, WireDigest: p.RequestSHA256, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, SourceEventSequence: run.EventSequence, ReceiptSequence: run.EventSequence + 1, EvidenceDigest: digest, State: "not_created", RunState: "paused", TaskState: "running", NextAction: "await_explicit_same_task_continuation"}
		result.OriginalRequestKey, result.ResponseDigest = p.RequestKey, p.ResponseSHA256
		if err = tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("state", "paused").Error; err != nil {
			return err
		}
		run.State = "paused"
		return persistTeamRunEventTx(tx, run, teamPreReservationEvent, struct {
			Result TeamRoleNotForwardedReconciliation `json:"result"`
			Proof  model.TeamDocument                 `json:"proof"`
		}{result, raw})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}

func requireTeamPreReservationUnconsumed(tx *gorm.DB, runID, taskID, grantID, requestKey string) error {
	if err := requireRoleTransportRecoveryQuiescent(tx, runID); err != nil {
		return err
	}
	for _, query := range []*gorm.DB{
		tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND (grant_id = ? OR idempotency_key = ?)", runID, grantID, requestKey),
		tx.Model(&model.TeamRoleRelayAttempt{}).Where("run_id = ? AND id NOT IN (?)", runID, tx.Model(&model.TeamModelStep{}).Select("id").Where("run_id = ?", runID)),
		tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ?", runID, taskID),
		tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", runID, taskID),
	} {
		var n int64
		if err := query.Count(&n).Error; err != nil {
			return err
		}
		if n != 0 {
			return roleTransportRecoveryDenied()
		}
	}
	return nil
}
