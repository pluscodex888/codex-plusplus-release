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

func TestTeamVisualExecutionGrantRequiresWholeScopeAndCapability(t *testing.T) {
	for _, variant := range []string{"missing_capability", "unsupported_tool", "omitted_refs", "omitted_state", "unacknowledged_layer_spec"} {
		t.Run(variant, func(t *testing.T) {
			newVisualExecutionFixtureVariant(t, variant)
		})
	}
}

func TestTeamVisualExecutionBeginParametersAndReadOnlyCompatibility(t *testing.T) {
	f := newVisualExecutionFixture(t)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "boundary-create", "create_file", f.request)
	require.NoError(t, err)
	original := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	for _, variant := range []string{"operation", "grant", "token", "client", "request_digest", "binding_digest", "owner", "answer_owner", "run"} {
		t.Run(variant, func(t *testing.T) {
			r, owner, runID := original, f.f.owner, op.RunID
			switch variant {
			case "operation":
				r.OperationID = strings.Repeat("e", 32)
			case "grant":
				r.GrantID = strings.Repeat("e", 32)
			case "token":
				r.GrantToken = "wrong"
			case "client":
				r.ClientInstanceID = "other-client"
			case "request_digest":
				r.RequestDigest = strings.Repeat("e", 64)
			case "binding_digest":
				r.BindingDigest = strings.Repeat("e", 64)
			case "owner":
				owner.UserID++
			case "answer_owner":
				owner.AnswerUserID += "-other"
			case "run":
				runID = strings.Repeat("e", 32)
			}
			got, err := f.f.s.BeginToolOperation(t.Context(), owner, runID, r)
			require.Error(t, err)
			require.Nil(t, got)
			var count int64
			require.NoError(t, f.f.s.DB.Model(&model.TeamToolOperationStart{}).Where("operation_id = ?", op.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
	for _, path := range []string{"web/checkout-other/file", "mobile/checkout/file", "../web/checkout/file"} {
		_, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "outside-"+TeamBytesDigest([]byte(path))[:8], "create_file", visualDesignJSON(t, map[string]any{"path": path, "content": "x"}))
		require.Error(t, err)
	}
	read, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "ordinary-read", "read_file", []byte(`{"path":"web/checkout/button.txt"}`))
	require.NoError(t, err)
	require.Empty(t, read.VisualBindingDigest)
	require.Nil(t, TeamVisualOperationAdmissionFor(*read))
	readBegin := original
	readBegin.OperationID, readBegin.RequestDigest = read.ID, read.RequestDigest
	_, err = f.f.s.BeginToolOperation(t.Context(), f.f.owner, read.RunID, readBegin)
	requireTeamContextError(t, err, "team_operation_begin_invalid")
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, read.ID, "client1", []byte(`{"content":"fixture"}`), "completed"))
	for _, state := range []string{"completed", "failed"} {
		requireTeamContextError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", []byte(`{"success":false}`), state), "team_operation_not_started")
	}
	started, err := f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, original)
	require.NoError(t, err)
	require.True(t, started.MayExecute)
	require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", []byte(`{"reason":"actual started operation failed"}`), "failed"))
}

func TestTeamVisualExecutionIndependentConnectionsAllowOnlyOneBegin(t *testing.T) {
	f := newVisualExecutionFixture(t)
	op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "concurrent-begin", "create_file", f.request)
	require.NoError(t, err)
	r := dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest}
	path := filepath.Join(t.TempDir(), "visual-begin.db")
	require.NoError(t, f.f.s.DB.Exec("VACUUM INTO ?", path).Error)
	services := make([]TeamRunService, 2)
	for i := range services {
		db, err := gorm.Open(sqlite.Open(path), &gorm.Config{})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		require.NoError(t, db.Exec("PRAGMA busy_timeout=5000").Error)
		t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
		services[i] = TeamRunService{DB: db}
	}
	type result struct {
		response *dto.TeamToolOperationBeginResponse
		err      error
	}
	start, results := make(chan struct{}), make(chan result, 2)
	for _, s := range services {
		go func(s TeamRunService) {
			<-start
			response, err := s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, r)
			results <- result{response, err}
		}(s)
	}
	close(start)
	permissions, conflicts := 0, 0
	var startID string
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			requireTeamContextError(t, got.err, "team_operation_already_begun")
			conflicts++
		} else {
			require.True(t, got.response.MayExecute)
			permissions++
			startID = got.response.StartID
		}
	}
	require.Equal(t, 1, permissions)
	require.Equal(t, 1, conflicts)
	var count int64
	require.NoError(t, services[0].DB.Model(&model.TeamToolOperationStart{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
	for _, s := range services {
		read, err := s.ReadToolOperationStart(t.Context(), f.f.owner, op.RunID, op.ID)
		require.NoError(t, err)
		require.Equal(t, startID, read.StartID)
		require.False(t, read.MayExecute)
	}
}

func TestTeamVisualExecutionWithdrawalFencesRoleAndHandoffAdoption(t *testing.T) {
	for _, stage := range []string{"role_submit", "handoff_ack", "unchanged_ack"} {
		t.Run(stage, func(t *testing.T) {
			f := newVisualExecutionFixture(t)
			op, err := f.f.s.AdmitToolOperation(t.Context(), f.f.owner, f.f.grant.GrantID, f.f.grant.Token, "client1", "handoff-create", "create_file", f.request)
			require.NoError(t, err)
			_, err = f.f.s.BeginToolOperation(t.Context(), f.f.owner, op.RunID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", RequestDigest: op.RequestDigest, BindingDigest: op.VisualBindingDigest})
			require.NoError(t, err)
			digest := TeamBytesDigest([]byte("fixture"))
			output := visualDesignJSON(t, map[string]any{"creation": map[string]any{"path": "web/checkout/button.txt", "kind": "file", "created": true}, "artifacts": []any{map[string]any{"path": "web/checkout/button.txt", "digest": digest, "state": "completed"}}})
			require.NoError(t, f.f.s.RecordToolResult(t.Context(), f.f.owner, op.ID, "client1", output, "completed"))
			require.NoError(t, f.f.s.DB.First(op, "id = ?", op.ID).Error)
			result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.f.task.ID, RoleKey: f.f.task.RoleKey, ContractVersion: f.f.bundle.Contract.ContractVersion, InputSnapshotID: f.f.bundle.InputSnapshotID, ActivityKind: f.f.bundle.ActivityKind, Outcome: "delivered", Summary: "Actual started fixture write; independent review remains", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":web/checkout/button.txt", Digest: digest, Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
			raw := visualDesignJSON(t, result)
			step := teamCompletedJSONStep(t, f.f.s, f.f.owner, f.f.grant, "visual-role-output", raw)
			request := TeamRoleSubmitRequest{GrantID: f.f.grant.GrantID, GrantToken: f.f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw}
			before, err := f.f.s.Read(t.Context(), f.f.owner, op.RunID)
			require.NoError(t, err)
			var candidate *model.TeamHandoffCandidate
			if stage != "role_submit" {
				candidate, err = f.f.s.SubmitRoleResult(t.Context(), f.f.owner, op.RunID, request)
				require.NoError(t, err)
			}
			if stage != "unchanged_ack" {
				revoke := visualRevokeRequest(t, f.visual, f.decision, f.visual.request.StateIDs[:1], "late-"+stage, f.decision.CurrentScopeVersion)
				_, err = visualRevoke(t, f.visual, revoke)
				require.NoError(t, err)
			}
			if stage == "role_submit" {
				_, err = f.f.s.SubmitRoleResult(t.Context(), f.f.owner, op.RunID, request)
				requireTeamContextError(t, err, "team_visual_execution_unavailable")
			} else {
				base, err := f.f.contexts.Read(t.Context(), f.f.owner, candidate.BaseReceiptID)
				require.NoError(t, err)
				var envelope dto.TeamContextEnvelope
				require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
				envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
				envelope.IdempotencyKey = "commit-late-" + stage
				envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
				envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
				receipt, err := f.f.contexts.Submit(t.Context(), f.f.owner, encodeTeamContext(t, envelope))
				require.NoError(t, err)
				err = f.f.s.AcceptHandoff(t.Context(), f.f.owner, op.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID)
				if stage == "unchanged_ack" {
					require.NoError(t, err)
				} else {
					requireTeamContextError(t, err, "team_visual_execution_unavailable")
					var stored model.TeamHandoffCandidate
					require.NoError(t, f.f.s.DB.First(&stored, "id = ?", candidate.ID).Error)
					require.Equal(t, "proposed", stored.State)
					require.Empty(t, stored.CommittedReceiptID)
				}
			}
			after, err := f.f.s.Read(t.Context(), f.f.owner, op.RunID)
			require.NoError(t, err)
			require.Equal(t, before.SettledQuota, after.SettledQuota)
			require.Greater(t, after.SettledQuota, int64(0))
			require.NoError(t, f.f.s.DB.First(op, "id = ?", op.ID).Error)
			require.Equal(t, "completed", op.State)
			require.JSONEq(t, string(output), string(op.ResultJSON))
		})
	}
}
