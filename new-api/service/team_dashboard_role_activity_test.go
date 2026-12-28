package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTeamRoleActivityOwnedResultsMessagesAndPagination(t *testing.T) {
	s, p := teamDashboardFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamDispatchRecord{}, &model.TeamDispatchEvent{}))
	for i, id := range []string{"sub-1", "sub-2"} {
		body, e := common.Marshal(dto.TeamRoleResult{SchemaVersion: 1, TaskID: "task-a", RoleKey: "main_program", Summary: "implemented bounded output", NextRecipient: "assistant", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "file:result.txt", Digest: "artifact-digest", Status: "delivered"}}})
		require.NoError(t, e)
		digest, e := TeamJSONDigest(body)
		require.NoError(t, e)
		// Separate tasks obey the real one-submission-per-task uniqueness.
		taskID := "task-a"
		if i == 1 {
			taskID = "task-b"
			var value dto.TeamRoleResult
			require.NoError(t, common.Unmarshal(body, &value))
			value.TaskID = taskID
			body, e = common.Marshal(value)
			require.NoError(t, e)
			digest, e = TeamJSONDigest(body)
			require.NoError(t, e)
		}
		require.NoError(t, s.DB.Create(&model.TeamRoleSubmission{ID: id, TaskID: taskID, RunID: "run-a", ModelStepID: id, State: "accepted", ResultJSON: model.TeamDocument(body), ResultDigest: digest, CreatedAt: int64(100 + i), UpdatedAt: int64(100 + i)}).Error)
	}
	first, e := s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "results", Limit: 1})
	require.NoError(t, e)
	require.Len(t, first.Items, 1)
	require.Equal(t, "sub-2", first.Items[0].ID)
	require.Equal(t, "assistant", first.Items[0].Recipient)
	require.Len(t, first.Items[0].Files, 1)
	require.NotNil(t, first.NextCursor)
	second, e := s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "results", Limit: 1, Cursor: *first.NextCursor})
	require.NoError(t, e)
	require.Equal(t, "sub-1", second.Items[0].ID)
	require.Nil(t, second.NextCursor)
	_, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "assistant", TeamDashboardQuery{Kind: "results", Cursor: *first.NextCursor})
	require.Error(t, e)
	_, e = s.RoleActivity(t.Context(), 2, p.ID, "run-a", "main_program", TeamDashboardQuery{})
	require.Error(t, e)
	_, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "foreign-run", "main_program", TeamDashboardQuery{})
	require.Error(t, e)
	require.NoError(t, s.DB.Create(&model.TeamDispatchRecord{ID: "dispatch", OwnerKey: p.OwnerKey, UserID: p.UserID, AnswerUserID: p.AnswerUserID, RunID: "run-a", TaskID: "task-a", State: "queued", RequestJSON: `{"token":"DO_NOT_EXPOSE"}`, CreatedAt: 110, UpdatedAt: 111}).Error)
	page, e := s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "dispatches"})
	require.NoError(t, e)
	require.Len(t, page.Items, 1)
	require.Equal(t, "queued", page.Items[0].State)
	raw, e := common.Marshal(page)
	require.NoError(t, e)
	require.NotContains(t, string(raw), "DO_NOT_EXPOSE")
	for _, event := range []model.TeamDispatchEvent{
		{ID: 9, DispatchID: "dispatch", Sequence: 1, State: "queued", CreatedAt: 110, Payload: `{"secret":"NEVER_SERIALIZE"}`},
		{ID: 10, DispatchID: "dispatch", Sequence: 2, State: "claimed", CreatedAt: 110},
	} {
		require.NoError(t, s.DB.Create(&event).Error)
	}
	page, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "dispatch_history", Limit: 1})
	require.NoError(t, e)
	require.Equal(t, "10", page.Items[0].ID)
	require.Equal(t, "claimed", page.Items[0].State)
	require.NotNil(t, page.NextCursor)
	page, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "dispatch_history", Limit: 1, Cursor: *page.NextCursor})
	require.NoError(t, e)
	require.Equal(t, "9", page.Items[0].ID)
	require.Nil(t, page.NextCursor)
	raw, e = common.Marshal(page)
	require.NoError(t, e)
	require.NotContains(t, string(raw), "NEVER_SERIALIZE")
	require.NoError(t, s.DB.Create(&model.TeamGap{ID: "gap", RunID: "run-a", TaskID: "task-a", GapKey: "missing", MissingItem: "missing dependency", NextAction: "inspect original output", ResolutionOwner: "assistant", State: "open", CreatedAt: 112}).Error)
	page, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "problems"})
	require.NoError(t, e)
	require.Equal(t, "missing dependency", page.Items[0].Summary)
	require.Equal(t, "inspect original output", page.Items[0].NextAction)
	require.NoError(t, s.DB.Model(&model.TeamRoleSubmission{}).Where("id = ?", "sub-2").Update("result_digest", "changed").Error)
	page, e = s.RoleActivity(t.Context(), p.UserID, p.ID, "run-a", "main_program", TeamDashboardQuery{Kind: "results", Limit: 1})
	require.NoError(t, e)
	require.Empty(t, page.Items[0].Summary)
	require.Contains(t, page.CoverageGaps, "result_body_unverified:sub-2")
}
