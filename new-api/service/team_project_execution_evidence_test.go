package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func executionEvidenceFixture(t *testing.T) (TeamDashboardService, model.TeamProject) {
	t.Helper()
	s, p := teamDashboardFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamToolOperation{}, &model.TeamGap{}))
	return s, p
}

func TestTeamProjectExecutionOriginalsPreserveBytesAndDatabaseScope(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	ctx := context.Background()
	body := " {\r\n  \"result\": \"中文证据\", \"input_tokens\": 12\r\n}\n"
	canonical, err := TeamJSONDigest([]byte(body))
	require.NoError(t, err)
	require.NotEqual(t, TeamBytesDigest([]byte(body)), canonical)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": body, "result_digest": canonical}).Error)
	sub := model.TeamRoleSubmission{ID: "submission-a", RunID: "run-a", TaskID: "task-a", ResultJSON: model.TeamDocument(body), ResultDigest: canonical, ValidationJSON: `{"state":"validated"}`, State: "accepted"}
	require.NoError(t, s.DB.Create(&sub).Error)
	toolBody := `{"stdout":"actual command output","exit_code":0}`
	toolDigest, err := TeamJSONDigest([]byte(toolBody))
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "tool-a", RunID: "run-a", TaskID: "task-a", OperationKey: "a", State: "completed", ResultJSON: model.TeamDocument(toolBody), ResultDigest: toolDigest}).Error)
	require.NoError(t, s.DB.Create(&model.TeamGap{ID: "gap-a", RunID: "run-a", TaskID: "task-a", GapKey: "a", State: "open", EvidenceJSON: `["tool:tool-a"]`}).Error)
	decision := " {\"decision\":\"accept\",\"evidence_refs\":[\"tool:tool-a\"]} "
	decisionDigest, err := TeamJSONDigest([]byte(decision))
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamSemanticAcceptance{ID: "accept-a", RunID: "run-a", SubmissionID: sub.ID, Decision: "accept", EvidenceJSON: model.TeamDocument(decision), DecisionDigest: decisionDigest}).Error)
	require.NoError(t, s.DB.Create(&model.TeamTaskResultReviewEpisode{ID: "episode-a", EpisodeKey: "episode-a", OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: "run-a", TaskID: "task-a", State: "assistant_disposition_recorded", DecisionJSON: `{"decision":"keep_scope"}`, AssistantDispositionJSON: `{"disposition":"adopt"}`}).Error)
	col, err := CollectTeamProjectExecutionEvidence(ctx, s.DB, p)
	require.NoError(t, err)
	require.Empty(t, col.CoverageGaps)
	require.Len(t, col.Descriptors, 8)
	var taskDescriptor TeamProjectExecutionEvidenceDescriptor
	for _, d := range col.Descriptors {
		raw, readErr := ReadTeamProjectExecutionEvidence(ctx, s.DB, p, d)
		require.NoError(t, readErr)
		require.Equal(t, d.OriginalSHA256, TeamBytesDigest(raw))
		require.Equal(t, d.Bytes, int64(len(raw)))
		if d.SourceKind == "task_result" {
			taskDescriptor = d
			require.Equal(t, body, string(raw))
		}
	}
	again, err := CollectTeamProjectExecutionEvidence(ctx, s.DB, p)
	require.NoError(t, err)
	require.Equal(t, col, again)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Update("updated_at", 999999).Error)
	again, err = CollectTeamProjectExecutionEvidence(ctx, s.DB, p)
	require.NoError(t, err)
	require.Equal(t, col.SourceDigest, again.SourceDigest)
	wrong := p
	wrong.OwnerKey = "foreign-owner"
	_, err = ReadTeamProjectExecutionEvidence(ctx, s.DB, wrong, taskDescriptor)
	require.Error(t, err)
	forged := taskDescriptor
	forged.Field = "request_json"
	_, err = ReadTeamProjectExecutionEvidence(ctx, s.DB, p, forged)
	require.ErrorContains(t, err, "source_invalid")
	changed := `{"result":"new real result"}`
	changedDigest, err := TeamJSONDigest([]byte(changed))
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", "task-a").Updates(map[string]any{"result_json": changed, "result_digest": changedDigest}).Error)
	_, err = ReadTeamProjectExecutionEvidence(ctx, s.DB, p, taskDescriptor)
	require.ErrorContains(t, err, "original_changed")
	again, err = CollectTeamProjectExecutionEvidence(ctx, s.DB, p)
	require.NoError(t, err)
	require.NotEqual(t, col.SourceDigest, again.SourceDigest)
}

func TestTeamProjectExecutionOriginalsProtectSecretsAndDoNotInventMissingBytes(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	for _, tc := range []struct{ id, body, digest, reason string }{
		{"password", `{"password":"x"}`, "", "protected_archive_unavailable"},
		{"nested", `{"result":{"api_key":"short"}}`, "", "protected_archive_unavailable"},
		{"bearer", `{"stdout":"Authorization: Bearer abc"}`, "", "protected_archive_unavailable"},
		{"prose", `{"stderr":"password: x"}`, "", "protected_archive_unavailable"},
		{"encoded", `{"stdout":"{\"api_key\":\"x\"}"}`, "", "protected_archive_unavailable"},
		{"url", `{"output":"https://sample:invalid@example.test/"}`, "", "protected_archive_unavailable"},
		{"duplicate", `{"result":1,"result":2}`, "", "original_json_unreadable"},
		{"missing", "", strings.Repeat("a", 64), "original_not_recorded"},
		{"mismatch", `{"result":"original"}`, strings.Repeat("a", 64), "recorded_digest_mismatch"},
	} {
		require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: tc.id, RunID: "run-a", TaskID: "task-a", OperationKey: tc.id, State: "completed", ResultJSON: model.TeamDocument(tc.body), ResultDigest: tc.digest}).Error)
		col, err := CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
		require.NoError(t, err)
		var found bool
		for _, d := range col.Descriptors {
			if d.SourceID == tc.id {
				found = true
				if tc.reason == "protected_archive_unavailable" {
					require.Equal(t, "received_protected", d.Availability)
					require.True(t, d.ProtectionRequired)
					require.Empty(t, d.MissingReason)
				} else {
					require.Equal(t, tc.reason, d.MissingReason)
				}
				_, err = ReadTeamProjectExecutionEvidence(context.Background(), s.DB, p, d)
				require.Error(t, err)
				if tc.body != "" {
					require.Equal(t, TeamBytesDigest([]byte(tc.body)), d.OriginalSHA256)
				}
			}
		}
		require.True(t, found)
	}
	// Ordinary token accounting does not contain an access credential.
	require.Empty(t, teamExecutionEvidenceProtectionReason([]byte(`{"token_usage":{"input_tokens":12,"output_tokens":4},"total_tokens":16}`)))
}

func TestTeamProjectExecutionOriginalsEmptyProjectAndPendingTasksHaveNoInventedGap(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	col, err := CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Empty(t, col.Descriptors)
	require.Empty(t, col.CoverageGaps)
	empty := model.TeamProject{ID: "empty-project", OwnerKey: p.OwnerKey, UserID: p.UserID, AnswerUserID: p.AnswerUserID, SourceKey: "empty"}
	require.NoError(t, s.DB.Create(&empty).Error)
	col, err = CollectTeamProjectExecutionEvidence(context.Background(), s.DB, empty)
	require.NoError(t, err)
	require.Zero(t, col.ApplicableTasks)
	require.Empty(t, col.CoverageGaps)
	// A task row can be lost while the real run/tool journal still exists.
	// Zero surviving tasks must not be reported as "nothing applicable" then.
	require.NoError(t, s.DB.Create(&model.TeamRun{ID: "orphan-only-run", OwnerKey: empty.OwnerKey, ProjectID: empty.ID, UserID: empty.UserID, AnswerUserID: empty.AnswerUserID}).Error)
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "orphan-only-tool", RunID: "orphan-only-run", TaskID: "lost-task", OperationKey: "lost", State: "completed", ResultJSON: `{"output":"received before task loss"}`}).Error)
	col, err = CollectTeamProjectExecutionEvidence(context.Background(), s.DB, empty)
	require.NoError(t, err)
	require.Zero(t, col.ApplicableTasks)
	require.Len(t, col.Descriptors, 1)
	require.Equal(t, "task_binding_missing", col.Descriptors[0].MissingReason)
	require.Len(t, col.CoverageGaps, 1)
	foreign := model.TeamRun{ID: "foreign-run", OwnerKey: "foreign", ProjectID: p.ID, UserID: 2, AnswerUserID: "foreign"}
	require.NoError(t, s.DB.Create(&foreign).Error)
	require.NoError(t, s.DB.Create(&model.TeamTask{ID: "foreign-task", RunID: foreign.ID, TaskKey: "a", PlanVersion: 1, ResultJSON: `{"password":"must-not-export"}`}).Error)
	col, err = CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Empty(t, col.Descriptors)
}

func TestTeamProjectExecutionOriginalsUseCallerTransactionAndRejectOrphan(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	rollback := errors.New("rollback-only")
	err := s.DB.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, tx.Create(&model.TeamToolOperation{ID: "uncommitted", RunID: "run-a", TaskID: "task-a", OperationKey: "uncommitted", State: "completed", ResultJSON: `{"output":"in caller transaction"}`}).Error)
		col, err := CollectTeamProjectExecutionEvidence(context.Background(), tx, p)
		require.NoError(t, err)
		require.Len(t, col.Descriptors, 1)
		raw, err := ReadTeamProjectExecutionEvidence(context.Background(), tx, p, col.Descriptors[0])
		require.NoError(t, err)
		require.Equal(t, `{"output":"in caller transaction"}`, string(raw))
		return rollback
	})
	require.ErrorIs(t, err, rollback)
	col, err := CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Empty(t, col.Descriptors)
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "orphan", RunID: "run-a", TaskID: "wrong-task", OperationKey: "orphan", State: "completed", ResultJSON: `{"output":"not bound"}`}).Error)
	col, err = CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Len(t, col.Descriptors, 1)
	require.Equal(t, "task_binding_missing", col.Descriptors[0].MissingReason)
}

func TestTeamProjectExecutionOriginalsOversizeIsExplicitAndUnreadable(t *testing.T) {
	s, p := executionEvidenceFixture(t)
	body := `{"output":"` + strings.Repeat("x", int(TeamProjectExecutionOriginalLimit)) + `"}`
	require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: "large", RunID: "run-a", TaskID: "task-a", OperationKey: "large", State: "completed", ResultJSON: model.TeamDocument(body)}).Error)
	col, err := CollectTeamProjectExecutionEvidence(context.Background(), s.DB, p)
	require.NoError(t, err)
	require.Len(t, col.Descriptors, 1)
	d := col.Descriptors[0]
	require.Equal(t, "original_exceeds_object_limit", d.MissingReason)
	require.Empty(t, d.OriginalSHA256)
	require.Equal(t, int64(len(body)), d.Bytes)
	_, err = ReadTeamProjectExecutionEvidence(context.Background(), s.DB, p, d)
	require.Error(t, err)
}
