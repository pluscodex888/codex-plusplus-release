package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func cancellationFixture(t *testing.T) (TeamPlannerService, model.TeamPlannerAttempt, []byte, []byte) {
	t.Helper()
	s, _, _, a := plannerFixture(t)
	ctx := context.Background()
	claimed, err := s.Claim(ctx, a)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *a, 500))
	wire := []byte(a.RequestJSON)
	digest, err := TeamJSONDigest(wire)
	require.NoError(t, err)
	require.NoError(t, s.BeginSend(ctx, *a, "responses", digest))
	require.NoError(t, s.DB.First(a, "id = ?", a.ID).Error)
	require.NoError(t, s.Finish(ctx, *a, nil, false, true, 0))
	requestDigest := TeamBytesDigest([]byte("external request"))
	stages := []any{}
	ops := []any{}
	for i, ref := range []string{"pool:first", "pool:last"} {
		receipt, _ := json.Marshal(map[string]any{"request_id": "external-request", "request_digest": requestDigest, "kind": "receipt", "outcome": "canceled", "stage_index": i, "billing_reference": ref})
		stages = append(stages, map[string]any{"request_id": "external-request", "stage_index": i, "billing_reference": ref, "state": "refunded", "reserved_quota": 500, "actual_quota": 0, "output_committed": 0, "usage_pending": 0, "receipt_digest": TeamBytesDigest(receipt), "receipt_json": string(receipt)})
		for _, kind := range []string{"reserve", "refund"} {
			ops = append(ops, map[string]any{"billing_reference": ref, "operation_key": ref + ":" + kind, "kind": kind, "amount": 500})
		}
	}
	raw, err := json.Marshal(map[string]any{"request": map[string]any{"request_id": "external-request", "user_id": 15, "state": "canceled", "original_digest": TeamBytesDigest(wire), "request_digest": requestDigest, "requested_model": a.Model, "current_stage": 1, "updated_at": time.Now().Unix()}, "stages": stages, "operations": ops, "bounded": true})
	require.NoError(t, err)
	return s, *a, raw, wire
}

func TestTeamPlannerCancellationPreservesHistoryBudgetAndStop(t *testing.T) {
	for _, state := range []string{"paused", "cancel_requested"} {
		t.Run(state, func(t *testing.T) {
			s, a, raw, wire := cancellationFixture(t)
			var before model.TeamRun
			require.NoError(t, s.DB.First(&before, "id = ?", a.RunID).Error)
			var original model.TeamModelStep
			require.NoError(t, s.DB.First(&original, "id = ?", a.ID).Error)
			var originalEvents []model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence").Find(&originalEvents).Error)
			// An unrelated reservation and incremental version must survive accounting.
			require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Updates(map[string]any{"state": state, "reserved_quota": 700, "version": before.Version + 1, "worker_epoch": before.WorkerEpoch + 1}).Error)
			result, err := s.ReconcileVerifiedCancellation(context.Background(), a, 15, raw, wire, TeamBytesDigest(raw))
			require.NoError(t, err)
			require.EqualValues(t, 500, result.ReleasedQuota)
			again, err := s.ReconcileVerifiedCancellation(context.Background(), a, 15, raw, wire, TeamBytesDigest(raw))
			require.NoError(t, err)
			require.True(t, again.AlreadyReconciled)
			var after model.TeamRun
			require.NoError(t, s.DB.First(&after, "id = ?", a.RunID).Error)
			require.Equal(t, state, after.State)
			require.EqualValues(t, 200, after.ReservedQuota)
			require.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
			require.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
			require.Equal(t, before.SettledQuota, after.SettledQuota)
			require.Equal(t, before.Version+1, after.Version)
			require.Equal(t, before.WorkerEpoch+1, after.WorkerEpoch)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
			require.Equal(t, "failed", step.State)
			require.Zero(t, step.ReservedQuota)
			require.Zero(t, step.ActualQuota)
			require.Empty(t, step.ResponseJSON)
			require.Equal(t, original.SentAt, step.SentAt)
			require.Equal(t, original.RequestJSON, step.RequestJSON)
			var saved model.TeamPlannerAttempt
			require.NoError(t, s.DB.First(&saved, "id = ?", a.ID).Error)
			require.Equal(t, a, saved)
			var old []model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND sequence <= ?", a.RunID, before.EventSequence).Order("sequence").Find(&old).Error)
			require.Equal(t, originalEvents, old)
			var p plannerCancellationLedger
			require.NoError(t, json.Unmarshal(raw, &p))
			p.Request.UpdatedAt++
			changed, _ := json.Marshal(p)
			_, err = s.ReconcileVerifiedCancellation(context.Background(), a, 15, changed, wire, TeamBytesDigest(changed))
			require.Error(t, err)
		})
	}
}

func TestTeamPlannerCancellationRejectsIncompleteOrForeignLedger(t *testing.T) {
	for _, name := range []string{"snapshot_hash", "wrong_user", "claim", "owner", "wire", "model", "request_state", "request_bytes", "not_bounded", "stage_missing", "stage_duplicate", "foreign_stage", "partial_refund", "charged", "output", "pending", "receipt_hash", "receipt_success", "operation_missing", "operation_duplicate", "operation_amount", "operation_kind", "underflow", "step_completed", "local_charge"} {
		t.Run(name, func(t *testing.T) {
			s, a, raw, wire := cancellationFixture(t)
			user := 15
			var p plannerCancellationLedger
			require.NoError(t, json.Unmarshal(raw, &p))
			switch name {
			case "wrong_user":
				user = 16
			case "claim":
				a.ClaimID = "other"
			case "owner":
				a.OwnerKey = "other"
			case "wire":
				wire = []byte(`{"other":true}`)
			case "model":
				p.Request.RequestedModel = "other"
			case "request_state":
				p.Request.State = "active"
			case "request_bytes":
				p.Request.OriginalDigest = TeamBytesDigest([]byte("wrong"))
			case "not_bounded":
				p.Bounded = false
			case "stage_missing":
				p.Stages = p.Stages[:1]
			case "stage_duplicate":
				p.Stages[1] = p.Stages[0]
			case "foreign_stage":
				p.Stages[0].RequestID = "other"
			case "partial_refund":
				p.Stages[1].State = "reserved"
			case "charged":
				p.Stages[1].ActualQuota = 1
			case "output":
				p.Stages[1].OutputCommitted = 1
			case "pending":
				p.Stages[1].UsagePending = 1
			case "receipt_hash":
				p.Stages[0].ReceiptJSON = "{}"
			case "receipt_success":
				var r map[string]any
				require.NoError(t, json.Unmarshal([]byte(p.Stages[1].ReceiptJSON), &r))
				r["outcome"] = "success"
				b, _ := json.Marshal(r)
				p.Stages[1].ReceiptJSON = string(b)
				p.Stages[1].ReceiptDigest = TeamBytesDigest(b)
			case "operation_missing":
				p.Operations = p.Operations[:3]
			case "operation_duplicate":
				p.Operations[1] = p.Operations[0]
			case "operation_amount":
				p.Operations[1].Amount--
			case "operation_kind":
				p.Operations[1].Kind = "settle"
			case "underflow":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("reserved_quota", 499).Error)
			case "step_completed":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("state", "completed").Error)
			case "local_charge":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("actual_quota", 1).Error)
			}
			raw, err := json.Marshal(p)
			require.NoError(t, err)
			digest := TeamBytesDigest(raw)
			if name == "snapshot_hash" {
				digest = TeamBytesDigest([]byte("wrong"))
			}
			_, err = s.ReconcileVerifiedCancellation(context.Background(), a, user, raw, wire, digest)
			require.Error(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
			require.EqualValues(t, 500, step.ReservedQuota)
			var n int64
			require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", a.RunID, "planner.cancellation_reconciled").Count(&n).Error)
			require.Zero(t, n)
		})
	}
}

func TestTeamPlannerCancellationRejectsMissingZeroFields(t *testing.T) {
	for _, field := range []string{"actual_quota", "output_committed", "usage_pending", "stage_index"} {
		t.Run(field, func(t *testing.T) {
			s, a, raw, wire := cancellationFixture(t)
			var p map[string]any
			require.NoError(t, json.Unmarshal(raw, &p))
			delete(p["stages"].([]any)[0].(map[string]any), field)
			raw, err := json.Marshal(p)
			require.NoError(t, err)
			_, err = s.ReconcileVerifiedCancellation(context.Background(), a, 15, raw, wire, TeamBytesDigest(raw))
			require.Error(t, err)
		})
	}
}
