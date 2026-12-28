package service

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Real service plan/grant/Begin/tool fact/model terminal/role proposal. The
// client file observation is a synthetic context fixture, not installed-host
// evidence; no business acceptance or withdrawal row is manually seeded.
func visualRecoveryCandidate(t *testing.T, document bool) (visualExecutionFixture, *model.TeamHandoffCandidate, dto.TeamContextEnvelope) {
	t.Helper()
	variant := ""
	if document {
		variant = "recovery_document"
	}
	f := newVisualExecutionFixtureVariant(t, variant)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "recovery-file", "create_file", f.request)
	require.NoError(t, err)
	_, err = f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest})
	require.NoError(t, err)
	var input struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	require.NoError(t, common.Unmarshal(f.request, &input))
	digest := TeamBytesDigest([]byte(input.Content))
	// Both ordinary and registered documents use the production create_file
	// result shape; the document flag only controls registry/context evidence.
	output := map[string]any{"creation": map[string]any{"path": input.Path, "kind": "file", "created": true, "sha256": digest, "bytes": len(input.Content)}}
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", visualDesignJSON(t, output), "completed"))
	require.NoError(t, f.f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.f.task.ID, RoleKey: f.f.task.RoleKey, ContractVersion: f.f.bundle.Contract.ContractVersion, InputSnapshotID: f.f.bundle.InputSnapshotID, ActivityKind: f.f.bundle.ActivityKind, Outcome: "delivered", Summary: "Actual fixture write awaits local commit", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":" + input.Path, Digest: digest, Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := visualDesignJSON(t, result)
	step := teamCompletedJSONStep(t, f.f.s, f.f.owner, f.f.grant, "recovery-result", raw)
	candidate, err := f.f.s.SubmitRoleResult(t.Context(), f.f.owner, op.RunID, TeamRoleSubmitRequest{GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	base, err := f.f.contexts.Read(t.Context(), f.f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = base.ID, base.Digest, "recovery-commit-"+candidate.ID
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	if document {
		envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: input.Path, Scope: "project", State: "loaded", Body: input.Content, Digest: digest})
	}
	return f, candidate, envelope
}

func withdrawRecoveryCandidate(t *testing.T, f visualExecutionFixture) {
	t.Helper()
	_, err := visualRevoke(t, f.visual, visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "recover-withdraw", f.decision.CurrentScopeVersion))
	require.NoError(t, err)
	_, err = reconcileTeamVisualGrant(t.Context(), f.f.s.DB, f.f.grant.GrantID)
	require.NoError(t, err)
}

func visualRecoveryRequest(c *model.TeamHandoffCandidate, receiptID string) dto.TeamVisualHandoffRecoveryRequest {
	return dto.TeamVisualHandoffRecoveryRequest{Schema: dto.TeamVisualHandoffRecoverySchema, CommitID: c.CommitID, ContextReceiptID: receiptID, FileDigest: c.FileDigest}
}

func TestTeamVisualHandoffRecoverySavedFactReplansWithoutAcceptance(t *testing.T) {
	for _, timing := range []string{"before_context", "after_context"} {
		t.Run(timing, func(t *testing.T) {
			f, candidate, envelope := visualRecoveryCandidate(t, true)
			if timing == "before_context" {
				withdrawRecoveryCandidate(t, f)
			}
			receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			if timing == "after_context" {
				withdrawRecoveryCandidate(t, f)
			}
			require.Error(t, f.f.s.AcceptHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			before, err := f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			var protectionCount int64
			require.NoError(t, f.f.s.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&protectionCount).Error)
			projection, err := f.f.s.VisualHandoffRecoveries(t.Context(), f.f.owner, candidate.RunID, []model.TeamHandoffCandidate{*candidate})
			require.NoError(t, err)
			require.Len(t, projection, 1)
			require.Equal(t, "recovery_required", projection[0].Disposition)
			got, err := f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, visualRecoveryRequest(candidate, receipt.SnapshotID))
			require.NoError(t, err)
			require.Equal(t, teamVisualHandoffCommitted, got.Disposition)
			require.False(t, got.SemanticAccepted)
			require.False(t, got.MayExecute)
			require.False(t, got.QuiescencePending)
			after, err := f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.Equal(t, receipt.SnapshotID, after.InputSnapshotID)
			require.Equal(t, before.SettledQuota, after.SettledQuota)
			require.Equal(t, before.ReservedQuota, after.ReservedQuota)
			var current model.TeamTask
			require.NoError(t, f.f.s.DB.First(&current, "id = ?", f.f.task.ID).Error)
			require.Equal(t, "canceled", current.State)
			var n int64
			require.NoError(t, f.f.s.DB.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ?", candidate.RunID).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, f.f.s.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&n).Error)
			require.Equal(t, protectionCount, n)
			// A new same-physical session retains the saved document origin;
			// no semantic acceptance or execution permission is manufactured.
			stored, err := f.f.contexts.Read(t.Context(), f.f.owner, receipt.SnapshotID)
			require.NoError(t, err)
			var next dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &next))
			next.SessionID, next.IdempotencyKey, next.BaseContextReceiptID, next.BaseDigest = "recovered-next-session", "recovered-next", "", ""
			_, err = f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, next))
			require.NoError(t, err)
			transition, err := f.f.s.ReplanForOpenGaps(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.Equal(t, "gap_replan", transition.Reason)
			require.NoError(t, f.f.s.ReconcileQuiescence(t.Context(), f.f.owner, candidate.RunID, "client1"))
			after, err = f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.Equal(t, "planning", after.State)
			// Late old ACK and replay never become accepted or reapply the file.
			require.Error(t, f.f.s.AcceptHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
			replay, err := f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, visualRecoveryRequest(candidate, receipt.SnapshotID))
			require.NoError(t, err)
			require.True(t, replay.Replayed)
			require.False(t, replay.SemanticAccepted)
		})
	}
}

func TestTeamVisualHandoffRecoveryRejectsMissingOrChangedFacts(t *testing.T) {
	for _, fault := range []string{"not_written", "not_withdrawn", "owner", "epoch", "client", "sha", "commit", "external_edit", "receipt_tampered", "schema"} {
		t.Run(fault, func(t *testing.T) {
			f, candidate, envelope := visualRecoveryCandidate(t, false)
			receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			if fault != "not_withdrawn" {
				withdrawRecoveryCandidate(t, f)
			}
			request, owner := visualRecoveryRequest(candidate, receipt.SnapshotID), f.f.owner
			switch fault {
			case "not_written":
				request.ContextReceiptID = candidate.BaseReceiptID
			case "owner":
				owner.AnswerUserID += "-other"
			case "epoch":
				require.NoError(t, f.f.s.DB.Model(&model.TeamWorkspaceBinding{}).Where("latest_receipt_id = ?", receipt.SnapshotID).Update("workspace_epoch", "new-epoch").Error)
			case "client":
				require.NoError(t, f.f.s.DB.Model(&model.TeamWorkspaceBinding{}).Where("latest_receipt_id = ?", receipt.SnapshotID).Update("client_instance_id", "other-client").Error)
			case "sha":
				request.FileDigest = strings.Repeat("1", 64)
			case "commit":
				request.CommitID = strings.Repeat("1", 32)
			case "external_edit":
				envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "external-change"
				envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
				_, err = f.f.contexts.Submit(t.Context(), owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
			case "receipt_tampered":
				require.NoError(t, f.f.s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", receipt.SnapshotID).Update("envelope_json", `{}`).Error)
			case "schema":
				request.Schema = "not-applied"
			}
			_, err = f.f.s.RecoverVisualHandoff(t.Context(), owner, candidate.RunID, candidate.ID, request)
			require.Error(t, err)
			var stored model.TeamHandoffCandidate
			require.NoError(t, f.f.s.DB.First(&stored, "id = ?", candidate.ID).Error)
			require.Equal(t, "proposed", stored.State)
			require.Equal(t, candidate.Content, stored.Content)
			require.Empty(t, stored.VisualRecoveryDigest)
		})
	}
}

func TestTeamVisualHandoffRecoveryKeepsUnknownAndNewGrantPending(t *testing.T) {
	for _, mode := range []string{"unknown_model", "unknown_tool", "new_grant"} {
		t.Run(mode, func(t *testing.T) {
			f, candidate, envelope := visualRecoveryCandidate(t, false)
			receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			// Persisted uncertain facts simulate a crashed peer's ledger; do
			// not invent a successful finish to make this recovery quiescent.
			if mode == "unknown_model" {
				step := model.TeamModelStep{ID: common.GetUUID(), RunID: candidate.RunID, TaskID: candidate.TaskID, GrantID: f.f.grant.GrantID, IdempotencyKey: "unknown-recovery", State: "unknown", ReservedQuota: 7, ActualQuota: 3}
				require.NoError(t, f.f.s.DB.Create(&step).Error)
				require.NoError(t, f.f.s.DB.Model(&model.TeamRun{}).Where("id = ?", candidate.RunID).UpdateColumn("reserved_quota", gorm.Expr("reserved_quota + ?", 7)).Error)
			} else if mode == "unknown_tool" {
				require.NoError(t, f.f.s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: candidate.RunID, TaskID: candidate.TaskID, GrantID: f.f.grant.GrantID, OperationKey: "unknown-recovery", State: "unknown"}).Error)
			} else {
				require.NoError(t, f.f.s.DB.Create(&model.TeamGrant{ID: common.GetUUID(), RunID: candidate.RunID, TaskID: candidate.TaskID, TokenHash: "new-assignment", State: "active"}).Error)
			}
			withdrawRecoveryCandidate(t, f)
			before, err := f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			result, err := f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, visualRecoveryRequest(candidate, receipt.SnapshotID))
			require.NoError(t, err)
			require.True(t, result.QuiescencePending)
			var task model.TeamTask
			require.NoError(t, f.f.s.DB.First(&task, "id = ?", candidate.TaskID).Error)
			require.Equal(t, "awaiting_client_commit", task.State)
			after, err := f.f.s.Read(t.Context(), f.f.owner, candidate.RunID)
			require.NoError(t, err)
			require.Equal(t, before.ReservedQuota, after.ReservedQuota)
			require.Equal(t, before.SettledQuota, after.SettledQuota)
			var gaps int64
			require.NoError(t, f.f.s.DB.Model(&model.TeamGap{}).Where("task_id = ?", candidate.TaskID).Count(&gaps).Error)
			require.Zero(t, gaps)
		})
	}
}

func TestTeamVisualHandoffRecoveryLostACKRestartReadsSameFact(t *testing.T) {
	f, candidate, envelope := visualRecoveryCandidate(t, false)
	receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	withdrawRecoveryCandidate(t, f)
	request := visualRecoveryRequest(candidate, receipt.SnapshotID)
	_, err = f.f.s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, request)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "visual-recovery.db")
	require.NoError(t, f.f.s.DB.Exec("VACUUM INTO ?", path).Error)
	db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	s := TeamRunService{DB: db}
	result, err := s.ReadVisualHandoffRecovery(t.Context(), f.f.owner, candidate.RunID, candidate.ID)
	require.NoError(t, err)
	require.Equal(t, teamVisualHandoffCommitted, result.Disposition)
	require.False(t, result.SemanticAccepted)
	replay, err := s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, request)
	require.NoError(t, err)
	require.True(t, replay.Replayed)
	request.ContextReceiptID = candidate.BaseReceiptID
	_, err = s.RecoverVisualHandoff(t.Context(), f.f.owner, candidate.RunID, candidate.ID, request)
	require.Error(t, err)
	var events int64
	require.NoError(t, db.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", candidate.RunID, "handoff.withdrawn_local_committed").Count(&events).Error)
	require.EqualValues(t, 1, events)
	var stored model.TeamHandoffCandidate
	require.NoError(t, db.First(&stored, "id = ?", candidate.ID).Error)
	require.Equal(t, candidate.Content, stored.Content)
}
