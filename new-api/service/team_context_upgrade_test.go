package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func preObjectivesContext(t *testing.T, e dto.TeamContextEnvelope) []byte {
	t.Helper()
	var fields map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(encodeTeamContext(t, e), &fields))
	delete(fields, "objectives")
	raw, err := common.Marshal(fields)
	require.NoError(t, err)
	return raw
}

// Install the durable result of the previous DTO's Adopt -> Submit. The
// previous server resolved project_id but had no objectives field in either
// the normalized request or the immutable accepted envelope. Its response was
// lost; no current implementation is used to manufacture the old identity.
func installPreObjectivesAdoption(t *testing.T, s TeamContextService, owner TeamOwner, e dto.TeamContextEnvelope) model.TeamContextReceipt {
	t.Helper()
	e.ProjectID = common.GetUUID()
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	teamID := int64(11)
	project := model.TeamProject{ID: e.ProjectID, OwnerKey: ownerKey, SourceKey: teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectKey), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectKey: e.ProjectKey}
	resolved := preObjectivesContext(t, e)
	digest, err := TeamJSONDigest(resolved)
	require.NoError(t, err)
	history, err := common.Marshal(e.History.Items)
	require.NoError(t, err)
	bindingID := teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectID, e.SessionID, e.BranchID)
	receipt := model.TeamContextReceipt{ID: common.GetUUID(), OwnerKey: ownerKey, BindingID: bindingID, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectID: e.ProjectID, SessionID: e.SessionID, ClientTurnID: e.ClientTurnID, WorkspaceEpoch: e.WorkspaceEpoch, ContextRevision: 1, IdempotencyKey: e.IdempotencyKey, RequestDigest: digest, Digest: digest, EnvelopeJSON: model.TeamDocument(resolved), HistoryJSON: model.TeamDocument(history), HistoryBytes: len(history)}
	binding := model.TeamWorkspaceBinding{ID: bindingID, OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ClientInstanceID: e.ClientInstanceID, WorkspaceID: e.WorkspaceID, WorkspaceEpoch: e.WorkspaceEpoch, ProjectID: e.ProjectID, SessionID: e.SessionID, BranchID: e.BranchID, Version: 1, LatestReceiptID: receipt.ID, LatestDigest: receipt.Digest}
	require.NoError(t, s.DB.Create(&project).Error)
	require.NoError(t, s.DB.Create(&binding).Error)
	require.NoError(t, s.DB.Create(&receipt).Error)
	return receipt
}

func TestTeamContextAdoptUpgradeReplaysLegacyReceipt(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	old := installPreObjectivesAdoption(t, s, owner, e)
	raw := preObjectivesContext(t, e)
	receipt, err := s.Adopt(context.Background(), owner, raw)
	require.NoError(t, err)
	require.Equal(t, old.ID, receipt.ContextReceiptID)
	require.Equal(t, old.Digest, receipt.Digest)
	var persisted model.TeamContextReceipt
	require.NoError(t, s.DB.First(&persisted, "id = ?", old.ID).Error)
	require.Equal(t, old, persisted, "replay changed the immutable old receipt")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Count(&count).Error)
	require.EqualValues(t, 1, count, "replay created another receipt")
}

func TestTeamContextAdoptUpgradeKeepsCurrentReceiptIdentity(t *testing.T) {
	for _, omitted := range []bool{true, false} {
		t.Run(map[bool]string{true: "omitted", false: "explicit-empty"}[omitted], func(t *testing.T) {
			s, owner, e := teamContextFixture(t)
			raw := encodeTeamContext(t, e)
			if omitted {
				raw = preObjectivesContext(t, e)
			}
			first, err := s.Adopt(context.Background(), owner, raw)
			require.NoError(t, err)
			var before model.TeamContextReceipt
			require.NoError(t, s.DB.First(&before, "id = ?", first.ContextReceiptID).Error)
			replayed, err := s.Adopt(context.Background(), owner, raw)
			require.NoError(t, err)
			require.Equal(t, first, replayed)
			var after model.TeamContextReceipt
			require.NoError(t, s.DB.First(&after, "id = ?", first.ContextReceiptID).Error)
			require.Equal(t, before, after)
		})
	}
}

func TestTeamContextAdoptUpgradeRejectsChangedOrExplicitObjectives(t *testing.T) {
	for _, mode := range []string{"goal", "history", "empty", "null", "populated", "case-alias"} {
		t.Run(mode, func(t *testing.T) {
			s, owner, e := teamContextFixture(t)
			old := installPreObjectivesAdoption(t, s, owner, e)
			var fields map[string]json.RawMessage
			require.NoError(t, common.Unmarshal(preObjectivesContext(t, e), &fields))
			switch mode {
			case "goal":
				fields["current_goal"] = json.RawMessage(`"different goal"`)
			case "history":
				fields["history"] = json.RawMessage(`{"mode":"full","base_snapshot_id":"","items":[]}`)
			case "empty":
				fields["objectives"] = json.RawMessage(`{}`)
			case "null":
				fields["objectives"] = json.RawMessage(`null`)
			case "case-alias":
				fields["Objectives"] = json.RawMessage(`{}`)
			case "populated":
				objectives := dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "long", MidTerm: "mid", ShortTerm: "short", DocumentRefs: []string{"goals.md"}}
				body, err := common.Marshal(objectives)
				require.NoError(t, err)
				objectives.Digest, err = TeamJSONDigest(body)
				require.NoError(t, err)
				fields["objectives"], err = common.Marshal(objectives)
				require.NoError(t, err)
			}
			raw, err := common.Marshal(fields)
			require.NoError(t, err)
			_, err = s.Adopt(context.Background(), owner, raw)
			requireTeamContextError(t, err, "team_idempotency_conflict")
			var persisted model.TeamContextReceipt
			require.NoError(t, s.DB.First(&persisted, "id = ?", old.ID).Error)
			require.Equal(t, old, persisted)
		})
	}
}

func TestTeamContextAdoptUpgradeVerifiesLegacyMirrorAndOwner(t *testing.T) {
	t.Run("corrupted-mirror", func(t *testing.T) {
		s, owner, e := teamContextFixture(t)
		old := installPreObjectivesAdoption(t, s, owner, e)
		require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", old.ID).Update("digest", strings.Repeat("0", 64)).Error)
		_, err := s.Adopt(context.Background(), owner, preObjectivesContext(t, e))
		requireTeamContextError(t, err, "team_context_integrity_error")
	})
	t.Run("current-mirror-is-not-legacy", func(t *testing.T) {
		s, owner, e := teamContextFixture(t)
		old := installPreObjectivesAdoption(t, s, owner, e)
		e.ProjectID = old.ProjectID
		modern := encodeTeamContext(t, e)
		digest, err := TeamJSONDigest(modern)
		require.NoError(t, err)
		require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", old.ID).Updates(map[string]any{"envelope_json": model.TeamDocument(modern), "digest": digest}).Error)
		e.ProjectID = ""
		_, err = s.Adopt(context.Background(), owner, preObjectivesContext(t, e))
		requireTeamContextError(t, err, "team_idempotency_conflict")
	})
	t.Run("other-answer-owner", func(t *testing.T) {
		s, owner, e := teamContextFixture(t)
		old := installPreObjectivesAdoption(t, s, owner, e)
		owner.AnswerUserID = "other-answer-owner"
		other, err := s.Adopt(context.Background(), owner, preObjectivesContext(t, e))
		require.NoError(t, err)
		require.NotEqual(t, old.ID, other.ContextReceiptID)
		require.NotEqual(t, old.ProjectID, other.ProjectID)
	})
}
