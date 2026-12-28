package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func (s TeamDashboardService) Task(ctx context.Context, userID int, projectID, taskID string, q TeamDashboardQuery) (*dto.TeamDashboardTaskDetail, error) {
	var result *dto.TeamDashboardTaskDetail
	err := s.readSnapshot(ctx, func(reader TeamDashboardService) error {
		var e error
		result, e = reader.taskView(ctx, userID, projectID, taskID, q)
		return e
	})
	return result, err
}

func (s TeamDashboardService) taskView(ctx context.Context, userID int, projectID, taskID string, q TeamDashboardQuery) (*dto.TeamDashboardTaskDetail, error) {
	if teamProgressCapturedVersion(q.DataVersion) {
		return s.capturedTaskDetail(ctx, userID, projectID, taskID, q)
	}
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if !validTeamIdentifier(taskID) {
		return nil, model.ErrTeamNotFound
	}
	var task model.TeamTask
	ownedRuns := s.DB.WithContext(ctx).Model(&model.TeamRun{}).Select("id").Where("project_id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", p.ID, p.OwnerKey, userID, p.AnswerUserID)
	err = s.DB.WithContext(ctx).Where("id = ? AND run_id IN (?)", taskID, ownedRuns).First(&task).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, model.ErrTeamNotFound
	}
	if err != nil {
		return nil, err
	}
	view, err := s.captureProject(ctx, *p)
	if err != nil {
		return nil, err
	}
	if !view.BoardAvailable {
		return nil, teamProtocolError("team_dashboard_unavailable", 409, "project team and repository binding are required")
	}
	responseVersion := view.DataVersion
	if q.DataVersion != "" && !strings.HasPrefix(q.DataVersion, "live-") {
		snapshot, e := s.latestSnapshot(ctx, *p, q.DataVersion)
		if e != nil {
			return nil, e
		}
		if snapshot == nil {
			return nil, model.ErrTeamNotFound
		}
		var frozen dto.TeamDashboardProgress
		if snapshot.SchemaVersion != TeamDashboardSchema || TeamBytesDigest([]byte(snapshot.PayloadJSON)) != snapshot.PayloadSHA256 || common.Unmarshal([]byte(snapshot.PayloadJSON), &frozen) != nil || frozen.ProjectID != p.ID {
			return nil, teamProtocolError("team_dashboard_snapshot_invalid", 409, "saved project snapshot needs reconciliation")
		}
		// Even equal source digests cannot prove that an older payload captured
		// every detail. Never fill an explicit historical request from live experts.
		return s.historicalTask(ctx, *p, *snapshot, frozen, taskID, q)
	}
	if q.DataVersion != "" && q.DataVersion != responseVersion {
		return nil, teamProtocolError("team_dashboard_version_changed", 409, "task data changed; reload the first page")
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("team-dashboard-task-events", p.OwnerKey, p.ID, task.ID), responseVersion)
	if err != nil {
		return nil, err
	}
	more := false
	var submission model.TeamRoleSubmission
	err = s.DB.WithContext(ctx).Select("id, task_id, result_digest, state").Where("task_id = ? AND run_id = ?", task.ID, task.RunID).First(&submission).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var acceptance model.TeamSemanticAcceptance
	if submission.ID != "" {
		err = s.DB.WithContext(ctx).Select("id, decision").Where("submission_id = ? AND run_id = ?", submission.ID, task.RunID).First(&acceptance).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	var episodes []model.TeamTaskResultReviewEpisode
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND task_id = ?", p.OwnerKey, p.ID, task.ID).Order("detected_at DESC, id DESC").Offset(cursor.Offset).Limit(limit + 1).Find(&episodes).Error; err != nil {
		return nil, err
	}
	if len(episodes) > limit {
		more = true
		episodes = episodes[:limit]
	}
	var review model.TeamTaskResultReviewEpisode
	if len(episodes) > 0 {
		review = episodes[0]
	}
	docs := &dto.TeamDashboardDocumentList{Items: []dto.TeamDashboardDocument{}}
	if !cursor.DocumentsDone {
		docs, err = s.Documents(ctx, userID, projectID, "", TeamDashboardQuery{TaskID: task.ID, Limit: limit, Cursor: cursor.DocumentsCursor})
		if err != nil {
			return nil, err
		}
		if docs.NextCursor != nil {
			cursor.DocumentsCursor = *docs.NextCursor
			more = true
		} else {
			cursor.DocumentsDone = true
		}
	}
	documentIDs := []string{}
	for _, d := range docs.Items {
		documentIDs = append(documentIDs, d.VersionID)
	}
	result := &dto.TeamDashboardTaskDetail{CoverageGaps: []string{}, Task: teamDashboardTask(task, submission, acceptance.Decision, review, documentIDs, view.ObservedAt), Dependencies: []dto.TeamDashboardTaskLink{}, Children: []dto.TeamDashboardTaskLink{}, Replaces: []dto.TeamDashboardTaskLink{}, Events: []dto.TeamDashboardEvent{}, ExpertFeedback: []dto.TeamDashboardFeedback{}, Evidence: []dto.TeamDashboardEvidence{}, Documents: docs.Items, DataVersion: responseVersion}
	for _, role := range view.Roles {
		for _, current := range role.Tasks {
			if current.TaskID == task.ID {
				result.Task = current
			}
		}
	}
	var edges []model.TeamTaskDependency
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND task_id = ?", task.RunID, task.ID).Limit(teamDashboardCaptureLimit + 1).Find(&edges).Error; err != nil {
		return nil, err
	}
	if len(edges) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "dependency graph exceeds the view budget")
	}
	dependencyIDs := []string{}
	for _, e := range edges {
		dependencyIDs = append(dependencyIDs, e.DependsOnID)
	}
	var links []model.TeamTask
	if err = s.DB.WithContext(ctx).Select("id, run_id, task_key, state, parent_task_id, replaces_task_id").Where("run_id IN (?)", ownedRuns).Where("id IN ? OR parent_task_id = ? OR id = ?", dependencyIDs, task.ID, task.ReplacesTaskID).Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&links).Error; err != nil {
		return nil, err
	}
	if len(links) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "task relationship view exceeds the budget")
	}
	for _, linked := range links {
		item := dto.TeamDashboardTaskLink{TaskID: linked.ID, RunID: linked.RunID, TaskKey: linked.TaskKey, State: linked.State}
		if containsTeamString(dependencyIDs, linked.ID) {
			result.Dependencies = append(result.Dependencies, item)
		}
		if linked.ParentTaskID == task.ID {
			result.Children = append(result.Children, item)
		}
		if linked.ID == task.ReplacesTaskID {
			result.Replaces = append(result.Replaces, item)
		}
	}
	var upper int64
	for _, mark := range view.SourceWatermark.Runs {
		if mark.RunID == task.RunID {
			upper = mark.EventSequence
		}
	}
	var events []model.TeamRunEvent
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND sequence > ? AND sequence <= ?", task.RunID, cursor.Sequence, upper).Order("sequence").Limit(limit + 1).Find(&events).Error; err != nil {
		return nil, err
	}
	if len(events) > limit {
		events = events[:limit]
		more = true
	}
	if len(events) > 0 {
		cursor.Sequence = events[len(events)-1].Sequence
	}
	for _, event := range events {
		var relation struct {
			TaskID       string `json:"task_id"`
			TargetTaskID string `json:"target_task_id"`
		}
		if common.Unmarshal([]byte(event.Payload), &relation) != nil {
			continue
		}
		if relation.TaskID != task.ID && relation.TargetTaskID != task.ID {
			continue
		}
		result.Events = append(result.Events, dto.TeamDashboardEvent{ID: event.ID, Sequence: event.Sequence, Kind: event.Kind, CreatedAt: teamDashboardTime(event.CreatedAt)})
	}
	for _, episode := range episodes {
		result.ExpertFeedback = append(result.ExpertFeedback, dto.TeamDashboardFeedback{ID: episode.ID, Kind: "task_result_review", State: episode.State, TaskID: episode.TaskID, Summary: teamDashboardSummary(episode.DecisionJSON), Disposition: teamDashboardSummary(episode.AssistantDispositionJSON), ResultRef: teamDashboardString(episode.DecisionRef), CreatedAt: teamDashboardTime(episode.CreatedAt)})
	}
	if result.Task.IssueExpertFeedback != nil {
		feedback := *result.Task.IssueExpertFeedback
		end := cursor.Offset + limit
		if end < len(feedback) {
			more = true
		} else {
			end = len(feedback)
		}
		if cursor.Offset < len(feedback) {
			result.ExpertFeedback = append(result.ExpertFeedback, feedback[cursor.Offset:end]...)
		}
	}
	snapshot, err := s.latestSnapshot(ctx, *p, "")
	if err != nil {
		return nil, err
	}
	if snapshot != nil {
		if snapshot.ManifestJSON != "" && TeamBytesDigest([]byte(snapshot.ManifestJSON)) != snapshot.ManifestSHA256 {
			return nil, teamProtocolError("team_evidence_manifest_invalid", 409, "evidence manifest digest mismatch")
		}
		evidence, _, e := teamDashboardManifest(snapshot.ManifestJSON)
		if e != nil {
			return nil, e
		}
		for _, item := range evidence {
			if item.SourceID == task.ID || submission.ID != "" && item.SourceID == submission.ID {
				result.Evidence = append(result.Evidence, item)
			}
		}
	}
	if more {
		cursor.Offset += limit
		result.NextCursor = writeTeamDashboardCursor(cursor)
	}
	return result, nil
}

// Old snapshots may predate detailed relationship capture. Return their actual
// frozen facts and explicit gaps, never fill historical state from live rows.
func (s TeamDashboardService) historicalTask(ctx context.Context, p model.TeamProject, snapshot model.TeamProjectProgressSnapshot, frozen dto.TeamDashboardProgress, taskID string, q TeamDashboardQuery) (*dto.TeamDashboardTaskDetail, error) {
	var task *dto.TeamDashboardTask
	for _, role := range frozen.Roles {
		for _, candidate := range role.Tasks {
			if candidate.TaskID == taskID {
				copy := candidate
				task = &copy
			}
		}
	}
	if task == nil {
		return nil, model.ErrTeamNotFound
	}
	result := &dto.TeamDashboardTaskDetail{Task: *task, Dependencies: []dto.TeamDashboardTaskLink{}, Children: []dto.TeamDashboardTaskLink{}, Replaces: []dto.TeamDashboardTaskLink{}, Events: []dto.TeamDashboardEvent{}, ExpertFeedback: []dto.TeamDashboardFeedback{}, Evidence: []dto.TeamDashboardEvidence{}, Documents: []dto.TeamDashboardDocument{}, DataVersion: snapshot.DataVersion, CoverageGaps: []string{"historical_relationship_details_not_captured"}}
	for _, relations := range frozen.TaskRelationships {
		if relations.TaskID == taskID {
			result.Dependencies, result.Children, result.Replaces = relations.Dependencies, relations.Children, relations.Replaces
			result.CoverageGaps = []string{}
			break
		}
	}
	if task.Review != nil {
		result.ExpertFeedback = append(result.ExpertFeedback, dto.TeamDashboardFeedback{ID: task.Review.EpisodeID, Kind: "task_result_review", State: task.Review.State, TaskID: taskID, Summary: task.Review.Summary, Disposition: task.Review.Disposition, CreatedAt: task.Review.DetectedAt})
	}
	if task.IssueExpertFeedback == nil {
		result.CoverageGaps = append(result.CoverageGaps, "historical_issue_expert_feedback_not_captured")
	}
	var docs []model.TeamProjectDocumentVersion
	if len(task.DocumentVersionIDs) > 0 {
		if err := s.DB.WithContext(ctx).Omit("content", "object_ref").Where("owner_key = ? AND project_id = ? AND id IN ?", p.OwnerKey, p.ID, task.DocumentVersionIDs).Order("id").Find(&docs).Error; err != nil {
			return nil, err
		}
		for _, doc := range docs {
			result.Documents = append(result.Documents, teamDashboardDocument(doc))
		}
		if len(docs) != len(task.DocumentVersionIDs) {
			result.CoverageGaps = append(result.CoverageGaps, "historical_document_version_missing")
		}
	}
	var upper int64
	for _, mark := range frozen.SourceWatermark.Runs {
		if mark.RunID == task.RunID {
			upper = mark.EventSequence
		}
	}
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("team-dashboard-task-events", p.OwnerKey, p.ID, taskID), snapshot.DataVersion)
	if err != nil {
		return nil, err
	}
	more := false
	if task.IssueExpertFeedback != nil {
		feedback := *task.IssueExpertFeedback
		end := cursor.Offset + limit
		if end < len(feedback) {
			more = true
		} else {
			end = len(feedback)
		}
		if cursor.Offset < len(feedback) {
			result.ExpertFeedback = append(result.ExpertFeedback, feedback[cursor.Offset:end]...)
		}
	}
	var events []model.TeamRunEvent
	if err = s.DB.WithContext(ctx).Where("run_id = ? AND sequence > ? AND sequence <= ?", task.RunID, cursor.Sequence, upper).Order("sequence").Limit(limit + 1).Find(&events).Error; err != nil {
		return nil, err
	}
	if len(events) > limit {
		events = events[:limit]
		more = true
	}
	if len(events) > 0 {
		cursor.Sequence = events[len(events)-1].Sequence
	}
	if more {
		cursor.Offset += limit
		result.NextCursor = writeTeamDashboardCursor(cursor)
	}
	for _, event := range events {
		var relation struct {
			TaskID       string `json:"task_id"`
			TargetTaskID string `json:"target_task_id"`
		}
		if common.Unmarshal([]byte(event.Payload), &relation) == nil && (relation.TaskID == taskID || relation.TargetTaskID == taskID) {
			result.Events = append(result.Events, dto.TeamDashboardEvent{ID: event.ID, Sequence: event.Sequence, Kind: event.Kind, CreatedAt: teamDashboardTime(event.CreatedAt)})
		}
	}
	if snapshot.ManifestJSON != "" && TeamBytesDigest([]byte(snapshot.ManifestJSON)) != snapshot.ManifestSHA256 {
		return nil, teamProtocolError("team_evidence_manifest_invalid", 409, "evidence manifest digest mismatch")
	}
	evidence, gaps, err := teamDashboardManifest(snapshot.ManifestJSON)
	if err != nil {
		return nil, err
	}
	result.CoverageGaps = append(result.CoverageGaps, gaps...)
	for _, item := range evidence {
		if item.SourceID == taskID {
			result.Evidence = append(result.Evidence, item)
		}
	}
	return result, nil
}
