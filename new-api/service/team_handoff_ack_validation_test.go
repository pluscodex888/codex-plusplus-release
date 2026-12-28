package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func designAckValidationContext(t *testing.T, owner TeamOwner, body []byte) context.Context {
	t.Helper()
	now := time.Now()
	return WithTeamCommandGatewaySource(t.Context(), dto.TeamCommandGatewaySource{
		Gateway: dto.TeamVisualGatewaySource{Version: dto.TeamCommandGatewayVersion, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, FrameMethod: 82, BodySHA256: TeamBytesDigest(body), VerifiedAt: now.Unix()},
		Device:  dto.TeamVisualGatewayDeviceBinding{DeviceID: "current-test-device", ObservedAtMS: now.UnixMilli(), ValidUntilMS: now.Add(30 * time.Second).UnixMilli(), AuthorizationExpiresAtMS: now.Add(time.Minute).UnixMilli()},
	})
}

func designAckBusinessSnapshot(t *testing.T, db *gorm.DB) []byte {
	t.Helper()
	facts := map[string]any{}
	for _, table := range []string{"team_runs", "team_tasks", "team_grants", "team_model_steps", "team_tool_operations", "team_handoff_candidates", "team_role_submissions", "team_run_events", "team_context_receipts", "team_workspace_bindings", "team_gaps", "team_dispatch_records", "team_semantic_acceptances"} {
		var rows []map[string]any
		require.NoError(t, db.Table(table).Order("id").Find(&rows).Error)
		facts[table] = rows
	}
	raw, err := common.Marshal(facts)
	require.NoError(t, err)
	return raw
}

func TestTeamHandoffACKValidationDesignRepair(t *testing.T) {
	f := newSmallDesignFixture(t, false)
	f.deliver(t)
	receipt, err := f.contexts.Submit(t.Context(), f.owner, encodeTeamContext(t, f.ackEnvelope(t)))
	require.NoError(t, err)
	body := []byte("{ \"commit_id\":\"" + f.candidate.CommitID + "\", \"context_receipt_id\":\"" + receipt.SnapshotID + "\" }\n")
	ctx := designAckValidationContext(t, f.owner, body)
	// A damaged persisted operation is the real validation failure; neither
	// a read nor a deployment timestamp can turn it into a successful ACK.
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.ops[0].ID).Update("result_digest", "invalid-original-result").Error)
	before := designAckBusinessSnapshot(t, f.s.DB)
	proof, err := f.s.ValidateHandoffAck(ctx, f.owner, f.run.ID, f.candidate.ID, body)
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	require.Equal(t, "team_design_document_invalid", protocol.Code)
	require.Equal(t, 422, protocol.HTTPStatus)
	require.Nil(t, proof)
	require.Equal(t, before, designAckBusinessSnapshot(t, f.s.DB))
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.ops[0].ID).Update("result_digest", f.ops[0].ResultDigest).Error)
	before = designAckBusinessSnapshot(t, f.s.DB)
	proof, err = f.s.ValidateHandoffAck(ctx, f.owner, f.run.ID, f.candidate.ID, body)
	require.NoError(t, err)
	require.Equal(t, dto.TeamHandoffAckValidationSchema, proof.Schema)
	require.True(t, proof.Ready)
	require.Equal(t, TeamBytesDigest(body), proof.BodySHA256)
	require.Equal(t, f.run.Version, proof.RunVersion)
	require.Equal(t, f.run.WorkerEpoch, proof.WorkerEpoch)
	require.Equal(t, f.run.ClientInstanceID, proof.ClientInstanceID)
	require.Equal(t, f.run.WorkspaceID, proof.WorkspaceID)
	require.Equal(t, f.run.WorkspaceEpoch, proof.WorkspaceEpoch)
	require.Equal(t, f.run.SessionID, proof.SessionID)
	require.Len(t, proof.EvidenceDigest, 64)
	require.Equal(t, before, designAckBusinessSnapshot(t, f.s.DB))
	// Observation freshness and unrelated UpdatedAt do not create new evidence.
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("updated_at", time.Now().Unix()+10).Error)
	again, err := f.s.ValidateHandoffAck(designAckValidationContext(t, f.owner, body), f.owner, f.run.ID, f.candidate.ID, body)
	require.NoError(t, err)
	require.Equal(t, proof.EvidenceDigest, again.EvidenceDigest)
	// The proof is not acceptance: only the ordinary independently authorized
	// recovery call writes the original candidate; the repeat remains idempotent.
	require.NoError(t, f.s.RecoverHandoffAck(ctx, f.owner, f.run.ID, f.candidate.ID, f.candidate.CommitID, receipt.SnapshotID))
	accepted := designAckBusinessSnapshot(t, f.s.DB)
	require.NoError(t, f.s.RecoverHandoffAck(ctx, f.owner, f.run.ID, f.candidate.ID, f.candidate.CommitID, receipt.SnapshotID))
	require.Equal(t, accepted, designAckBusinessSnapshot(t, f.s.DB))
}

func TestTeamHandoffACKValidationFences(t *testing.T) {
	for _, mode := range []string{"owner", "paused", "cancel_requested", "worker_epoch", "workspace", "body", "expired", "canceled", "not-design"} {
		t.Run(mode, func(t *testing.T) {
			f := newSmallDesignFixture(t, false)
			f.deliver(t)
			receipt, err := f.contexts.Submit(t.Context(), f.owner, encodeTeamContext(t, f.ackEnvelope(t)))
			require.NoError(t, err)
			body, err := common.Marshal(dto.TeamHandoffAckRequest{CommitID: f.candidate.CommitID, ContextReceiptID: receipt.SnapshotID})
			require.NoError(t, err)
			owner := f.owner
			ctx := designAckValidationContext(t, owner, body)
			switch mode {
			case "owner":
				owner.AnswerUserID = "different-owner"
			case "paused", "cancel_requested":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("state", mode).Error)
			case "worker_epoch":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Update("worker_epoch", f.run.WorkerEpoch+1).Error)
			case "workspace":
				require.NoError(t, f.s.DB.Model(&model.TeamWorkspaceBinding{}).Where("id = ?", f.run.BindingID).Update("workspace_id", "foreign-workspace").Error)
			case "body":
				body = append(body, ' ')
			case "expired":
				source, _ := GetTeamCommandGatewaySource(ctx)
				source.Device.ValidUntilMS = time.Now().Add(-time.Second).UnixMilli()
				ctx = WithTeamCommandGatewaySource(t.Context(), source)
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			case "not-design":
				var spec dto.TeamPlannedTask
				require.NoError(t, common.Unmarshal([]byte(f.source.Specification), &spec))
				spec.Purpose = ""
				raw, e := common.Marshal(spec)
				require.NoError(t, e)
				require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("specification", model.TeamDocument(raw)).Error)
			}
			before := designAckBusinessSnapshot(t, f.s.DB)
			proof, err := f.s.ValidateHandoffAck(ctx, owner, f.run.ID, f.candidate.ID, body)
			require.Error(t, err)
			require.Nil(t, proof)
			require.Equal(t, before, designAckBusinessSnapshot(t, f.s.DB))
		})
	}
}

// Keep the design-document ACK failure boundary explicit.  These mutations
// represent damaged persisted delivery facts or a client file readback; they
// must be rejected as a design-document error, without accepting the candidate
// or invoking an upstream model.  The valid and duplicate paths above remain
// the only paths that can commit the handoff.
func TestTeamHandoffACKValidationDesignCriticalFields(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*smallDesignFixture, *model.TeamRoleSubmission) []byte
	}{
		{
			name: "missing_deliverable",
			mutate: func(f *smallDesignFixture, submission *model.TeamRoleSubmission) []byte {
				var result dto.TeamRoleResult
				require.NoError(t, common.Unmarshal([]byte(submission.ResultJSON), &result))
				result.Deliverables = nil
				raw, err := common.Marshal(result)
				require.NoError(t, err)
				return raw
			},
		},
		{
			name: "wrong_artifact_digest",
			mutate: func(f *smallDesignFixture, submission *model.TeamRoleSubmission) []byte {
				var result dto.TeamRoleResult
				require.NoError(t, common.Unmarshal([]byte(submission.ResultJSON), &result))
				require.NotEmpty(t, result.Deliverables)
				result.Deliverables[0].Digest = strings.Repeat("0", 64)
				raw, err := common.Marshal(result)
				require.NoError(t, err)
				return raw
			},
		},
		{
			name: "invalid_tool_result",
			mutate: func(f *smallDesignFixture, submission *model.TeamRoleSubmission) []byte {
				// Keep the operation identity and request intact, but make its
				// recorded result fail the fixed write contract.
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.ops[0].ID).Updates(map[string]any{
					"result_json":   `{"success":false,"exit_code":1,"contentItems":[],"artifacts":[]}`,
					"result_digest": TeamBytesDigest([]byte(`{"success":false,"exit_code":1,"contentItems":[],"artifacts":[]}`)),
				}).Error)
				return []byte(submission.ResultJSON)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newSmallDesignFixture(t, false)
			f.deliver(t)
			receipt, err := f.contexts.Submit(t.Context(), f.owner, encodeTeamContext(t, f.ackEnvelope(t)))
			require.NoError(t, err)
			body, err := common.Marshal(dto.TeamHandoffAckRequest{CommitID: f.candidate.CommitID, ContextReceiptID: receipt.SnapshotID})
			require.NoError(t, err)
			var submission model.TeamRoleSubmission
			require.NoError(t, f.s.DB.Where("candidate_id = ?", f.candidate.ID).First(&submission).Error)
			raw := tc.mutate(f, &submission)
			if string(raw) != string(submission.ResultJSON) {
				require.NoError(t, f.s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", submission.ID).Update("result_json", model.TeamDocument(raw)).Error)
			}

			before := designAckBusinessSnapshot(t, f.s.DB)
			proof, err := f.s.ValidateHandoffAck(designAckValidationContext(t, f.owner, body), f.owner, f.run.ID, f.candidate.ID, body)
			var protocol *dto.TeamProtocolError
			require.ErrorAs(t, err, &protocol)
			require.Equal(t, "team_design_document_invalid", protocol.Code)
			require.Equal(t, 422, protocol.HTTPStatus)
			require.Nil(t, proof)
			require.Equal(t, before, designAckBusinessSnapshot(t, f.s.DB), "invalid design evidence must not commit or advance the run")
		})
	}
}
