package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamDocumentRegistryContextRejectsUnprovenAndIncompleteReceipts(t *testing.T) {
	for _, mutation := range []string{"missing", "changed", "not_loaded", "wrong_scope", "forged_source", "no_candidate", "stale_run", "different_history", "changed_current_goal"} {
		t.Run(mutation, func(t *testing.T) {
			f, candidate, _ := registryHandoffFixture(t, true)
			e := registryCandidateEnvelope(t, f, candidate)
			switch mutation {
			case "missing":
				e.FileContext = nil
			case "changed":
				e.FileContext[len(e.FileContext)-1].Body += " "
				e.FileContext[len(e.FileContext)-1].Digest = TeamBytesDigest([]byte(e.FileContext[len(e.FileContext)-1].Body))
			case "not_loaded":
				e.FileContext[len(e.FileContext)-1].State, e.FileContext[len(e.FileContext)-1].Body, e.FileContext[len(e.FileContext)-1].Digest = "not_loaded", "", ""
			case "wrong_scope":
				e.FileContext[len(e.FileContext)-1].Scope = "other"
			case "forged_source":
				var document map[string]any
				require.NoError(t, common.Unmarshal([]byte(e.Handoff.Content), &document))
				document["document_registry"].(map[string]any)["entries"].([]any)[0].(map[string]any)["source"].(map[string]any)["operation_id"] = common.GetUUID()
				registryContextSetHandoff(t, &e, document)
			case "no_candidate":
				require.NoError(t, f.s.DB.Delete(&model.TeamHandoffCandidate{}, "id = ?", candidate.ID).Error)
			case "stale_run":
				require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.task.RunID).Update("version", 99).Error)
			case "different_history":
				e.History = dto.TeamContextHistory{Mode: "full", Items: nil}
			case "changed_current_goal":
				e.CurrentGoal = "silently abandon the original goal"
			}
			_, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, e))
			require.Error(t, err, "invalid registration must not create a usable context receipt")
			var binding model.TeamWorkspaceBinding
			require.NoError(t, f.s.DB.First(&binding, "latest_receipt_id = ?", candidate.BaseReceiptID).Error)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamContextReceipt{}).Where("binding_id = ? AND idempotency_key = ?", binding.ID, e.IdempotencyKey).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func TestTeamDocumentRegistryContextAuthenticCommitFreshAndReplay(t *testing.T) {
	f, candidate, _ := registryHandoffFixture(t, true)
	ctx := context.Background()
	e := registryCandidateEnvelope(t, f, candidate)
	originalRequest := encodeTeamContext(t, e)
	receipt, err := f.contexts.Submit(ctx, f.owner, originalRequest)
	require.NoError(t, err)
	// The context must be accepted before the separate handoff ACK can refer to it.
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	first, err := f.contexts.Read(ctx, f.owner, receipt.SnapshotID)
	require.NoError(t, err)
	for _, state := range []string{"loaded", "not_loaded"} {
		e.BaseContextReceiptID, e.BaseDigest = receipt.SnapshotID, receipt.Digest
		e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
		e.IdempotencyKey = "local-fresh-" + state
		file := &e.FileContext[len(e.FileContext)-1]
		file.State, file.Body, file.Digest = state, "", ""
		if state == "loaded" {
			file.Body = string(f.body) + "\n"
			file.Digest = TeamBytesDigest([]byte(file.Body))
		}
		receipt, err = f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
		require.NoError(t, err, "historical provenance must not lock current local contents")
	}
	replay, err := f.contexts.Submit(ctx, f.owner, originalRequest)
	require.NoError(t, err)
	require.Equal(t, first.ID, replay.SnapshotID)
	stored, err := f.contexts.Read(ctx, f.owner, first.ID)
	require.NoError(t, err)
	require.Equal(t, first.EnvelopeJSON, stored.EnvelopeJSON)
	require.Equal(t, first.HistoryJSON, stored.HistoryJSON)
	var binding model.TeamWorkspaceBinding
	require.NoError(t, f.s.DB.First(&binding, "id = ?", stored.BindingID).Error)
	require.Equal(t, receipt.SnapshotID, binding.LatestReceiptID, "old idempotent replay does not rewind the binding")
	for _, mutation := range []string{"removed", "changed_source"} {
		t.Run(mutation, func(t *testing.T) {
			changed := e
			changed.IdempotencyKey = mutation
			changed.BaseContextReceiptID, changed.BaseDigest = receipt.SnapshotID, receipt.Digest
			changed.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			var document map[string]any
			require.NoError(t, common.Unmarshal([]byte(changed.Handoff.Content), &document))
			if mutation == "removed" {
				delete(document, "document_registry")
			} else {
				document["document_registry"].(map[string]any)["entries"].([]any)[0].(map[string]any)["sha256"] = TeamBytesDigest([]byte("replaced"))
			}
			registryContextSetHandoff(t, &changed, document)
			_, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, changed))
			require.Error(t, err)
		})
	}
}

func TestTeamDocumentRegistryContextNewSessionAndExplicitAdoption(t *testing.T) {
	f, candidate, _ := registryHandoffFixture(t, true)
	ctx := context.Background()
	e := registryCandidateEnvelope(t, f, candidate)
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	// Historical origin validation must not depend on the run still being live
	// or the old grant still being usable after a later coordinator transition.
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.task.RunID).Updates(map[string]any{"version": 8, "worker_epoch": 9, "state": "planning"}).Error)
	for _, mode := range []string{"same_workspace_session", "explicit_adopt"} {
		t.Run(mode, func(t *testing.T) {
			incoming := e
			incoming.BaseContextReceiptID, incoming.BaseDigest = "", ""
			incoming.SessionID, incoming.ClientTurnID, incoming.IdempotencyKey = mode, mode, mode
			incoming.History = dto.TeamContextHistory{Mode: "full", Items: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"resume from the local project"}`)}}
			incoming.FileContext = []dto.TeamContextFile{{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(f.body) + "\n", Digest: TeamBytesDigest(append(append([]byte{}, f.body...), '\n'))}}
			var next *dto.TeamContextReceipt
			if mode == "explicit_adopt" {
				incoming.ProjectID, incoming.ClientInstanceID, incoming.WorkspaceID, incoming.WorkspaceEpoch = "", "new-client", "copied-workspace", "new-epoch"
				next, err = f.contexts.Adopt(ctx, f.owner, encodeTeamContext(t, incoming))
			} else {
				next, err = f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, incoming))
			}
			require.NoError(t, err)
			stored, err := f.contexts.Read(ctx, f.owner, next.SnapshotID)
			require.NoError(t, err)
			var actual dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &actual))
			_, registry, err := teamDocumentRegistryFromHandoff([]byte(actual.Handoff.Content))
			require.NoError(t, err)
			require.Equal(t, f.task.RunID, registry.Entries[0].Source.RunID)
			require.Equal(t, TeamBytesDigest(f.body), registry.Entries[0].SHA256)
			require.NotEqual(t, registry.Entries[0].SHA256, actual.FileContext[0].Digest)
			if mode == "explicit_adopt" {
				actual.SessionID, actual.ClientTurnID, actual.IdempotencyKey = "copied-second-session", "copied-second-turn", "copied-second-context"
				actual.BaseContextReceiptID, actual.BaseDigest = "", ""
				second, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, actual))
				require.NoError(t, err, "a previously adopted physical project supports future sessions")
				require.Equal(t, next.ProjectID, second.ProjectID)
			}
		})
	}
}

func TestTeamDocumentRegistryContextUnknownAndForeignOriginsCannotAdopt(t *testing.T) {
	for _, mutation := range []string{"not_acknowledged", "missing_receipt", "other_owner", "different_entry", "ordinary_other_project"} {
		t.Run(mutation, func(t *testing.T) {
			f, candidate, _ := registryHandoffFixture(t, true)
			ctx := context.Background()
			e := registryCandidateEnvelope(t, f, candidate)
			if mutation != "not_acknowledged" {
				receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, e))
				require.NoError(t, err)
				require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
				if mutation == "missing_receipt" {
					require.NoError(t, f.s.DB.Delete(&model.TeamContextReceipt{}, "id = ?", receipt.SnapshotID).Error)
				}
			}
			e.ProjectID, e.BaseContextReceiptID, e.BaseDigest = "", "", ""
			e.SessionID, e.IdempotencyKey, e.WorkspaceID = "adopt-session", "adopt-origin", "new-workspace"
			e.History = dto.TeamContextHistory{Mode: "full", Items: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"resume"}`)}}
			owner := f.owner
			if mutation == "other_owner" {
				owner.UserID, owner.AnswerUserID, e.TeamID = 2, "other-answer", "12"
			}
			if mutation == "different_entry" {
				var document map[string]any
				require.NoError(t, common.Unmarshal([]byte(e.Handoff.Content), &document))
				document["document_registry"].(map[string]any)["entries"].([]any)[0].(map[string]any)["sha256"] = TeamBytesDigest([]byte("new bytes"))
				registryContextSetHandoff(t, &e, document)
			}
			var err error
			if mutation == "ordinary_other_project" {
				// Create the destination identity through a normal empty adoption,
				// then attempt to bypass explicit adoption using a new session.
				clean := e
				var document map[string]any
				require.NoError(t, common.Unmarshal([]byte(clean.Handoff.Content), &document))
				delete(document, "document_registry")
				registryContextSetHandoff(t, &clean, document)
				base, createErr := f.contexts.Adopt(ctx, owner, encodeTeamContext(t, clean))
				require.NoError(t, createErr)
				e.ProjectID, e.SessionID, e.IdempotencyKey = base.ProjectID, "another-session", "ordinary-import"
				_, err = f.contexts.Submit(ctx, owner, encodeTeamContext(t, e))
			} else {
				_, err = f.contexts.Adopt(ctx, owner, encodeTeamContext(t, e))
			}
			requireTeamContextError(t, err, "team_document_registry_rebind_required")
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamContextReceipt{}).Where("idempotency_key = ?", e.IdempotencyKey).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}

func registryContextSetHandoff(t *testing.T, e *dto.TeamContextEnvelope, document map[string]any) {
	t.Helper()
	raw := registryTestJSON(t, document)
	digest, err := TeamHandoffDigest(raw)
	require.NoError(t, err)
	document["payload_digest"] = digest
	raw = registryTestJSON(t, document)
	e.Handoff.Content, e.Handoff.PayloadDigest, e.Handoff.FileDigest = string(raw), digest, TeamBytesDigest(raw)
}
