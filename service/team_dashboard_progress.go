package service

import (
	"context"
	"errors"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Capture reads a bounded, consistent source view. It does not persist the
// snapshot, create a task, refresh a lifecycle clock, or touch Git.
func (s TeamDashboardService) Capture(ctx context.Context, userID int, projectID string) (*dto.TeamDashboardProgress, error) {
	var view *dto.TeamDashboardProgress
	err := s.readSnapshot(ctx, func(reader TeamDashboardService) error {
		p, err := reader.project(ctx, userID, projectID)
		if err != nil {
			return err
		}
		view, err = reader.captureProject(ctx, *p)
		return err
	})
	return view, err
}

func (s TeamDashboardService) captureProject(ctx context.Context, p model.TeamProject) (*dto.TeamDashboardProgress, error) {
	repo, reason, err := s.repository(ctx, p, p.RepositoryBindingID)
	if err != nil {
		return nil, err
	}
	if !p.AIEnabled {
		reason = "team_not_enabled"
	}
	v := &dto.TeamDashboardProgress{SchemaVersion: TeamDashboardSchema, ProjectID: p.ID, ProjectName: p.DisplayName, TeamID: p.TeamID, ObservedAt: s.now(), Freshness: "current", CoverageGaps: []string{}, BoardAvailable: reason == "", UnavailableReason: teamDashboardString(reason), Repository: repo, Roles: []dto.TeamDashboardRole{}, Progress: dto.TeamDashboardProgressCount{Basis: "acceptance_baseline_unavailable"}, SourceWatermark: dto.TeamDashboardWatermark{Runs: []dto.TeamDashboardRunWatermark{}, DocumentVersionIDs: []string{}}}
	if v.ProjectName == "" {
		v.ProjectName = p.ProjectKey
	}
	var runs []model.TeamRun
	if err = s.DB.WithContext(ctx).Where("project_id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", p.ID, p.OwnerKey, p.UserID, p.AnswerUserID).Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&runs).Error; err != nil {
		return nil, err
	}
	if len(runs) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "project requires a bounded persisted snapshot")
	}
	runIDs := []string{}
	runByID := map[string]model.TeamRun{}
	roleNames := map[string]map[string]string{}
	for _, run := range runs {
		runIDs = append(runIDs, run.ID)
		runByID[run.ID] = run
		v.SourceWatermark.Runs = append(v.SourceWatermark.Runs, dto.TeamDashboardRunWatermark{RunID: run.ID, Version: run.Version, WorkerEpoch: run.WorkerEpoch, EventSequence: run.EventSequence})
		names := map[string]string{}
		if run.LabelsJSON != "" && common.Unmarshal([]byte(run.LabelsJSON), &names) != nil {
			v.CoverageGaps = append(v.CoverageGaps, "role_labels_invalid:"+run.ID)
		}
		var configRow model.TeamExecutionSnapshot
		e := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", run.ConfigSnapshotID, p.UserID, run.TeamID).First(&configRow).Error
		if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return nil, e
		}
		var config model.TeamExecutionConfig
		if e == nil && configRow.Digest == run.ConfigSnapshotDigest && TeamBytesDigest([]byte(configRow.ConfigJSON)) == configRow.Digest && common.Unmarshal([]byte(configRow.ConfigJSON), &config) == nil {
			for _, role := range config.Roles {
				if names[role.RoleKey] == "" {
					names[role.RoleKey] = role.DefaultName
				}
				v.Roles = append(v.Roles, dto.TeamDashboardRole{RunID: run.ID, RoleKey: role.RoleKey, DisplayName: names[role.RoleKey], State: "unassigned", CurrentTaskIDs: []string{}, Tasks: []dto.TeamDashboardTask{}})
			}
		} else {
			v.CoverageGaps = append(v.CoverageGaps, "frozen_role_configuration_missing:"+run.ID)
		}
		roleNames[run.ID] = names
	}
	var tasks []model.TeamTask
	if len(runIDs) > 0 {
		if err = s.DB.WithContext(ctx).Where("run_id IN ?", runIDs).Order("run_id, plan_version, ordinal, id").Limit(teamDashboardCaptureLimit + 1).Find(&tasks).Error; err != nil {
			return nil, err
		}
	}
	if len(tasks) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "project requires a bounded persisted snapshot")
	}
	var dependencies []model.TeamTaskDependency
	if len(runIDs) > 0 {
		if err = s.DB.WithContext(ctx).Where("run_id IN ?", runIDs).Order("run_id,task_id,depends_on_id").Limit(teamDashboardCaptureLimit + 1).Find(&dependencies).Error; err != nil {
			return nil, err
		}
	}
	if len(dependencies) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "dependency graph requires a bounded persisted snapshot")
	}
	taskLinks := map[string]dto.TeamDashboardTaskLink{}
	for _, task := range tasks {
		taskLinks[task.ID] = dto.TeamDashboardTaskLink{TaskID: task.ID, RunID: task.RunID, TaskKey: task.TaskKey, State: task.State}
	}
	dependencyLinks := map[string][]dto.TeamDashboardTaskLink{}
	childLinks := map[string][]dto.TeamDashboardTaskLink{}
	for _, edge := range dependencies {
		if link, ok := taskLinks[edge.DependsOnID]; ok {
			dependencyLinks[edge.TaskID] = append(dependencyLinks[edge.TaskID], link)
		} else {
			v.CoverageGaps = append(v.CoverageGaps, "dependency_source_missing:"+edge.TaskID)
		}
	}
	for _, task := range tasks {
		if task.ParentTaskID != "" {
			childLinks[task.ParentTaskID] = append(childLinks[task.ParentTaskID], taskLinks[task.ID])
		}
	}
	v.TaskRelationships = []dto.TeamDashboardTaskRelationships{}
	for _, task := range tasks {
		relations := dto.TeamDashboardTaskRelationships{TaskID: task.ID, Dependencies: []dto.TeamDashboardTaskLink{}, Children: []dto.TeamDashboardTaskLink{}, Replaces: []dto.TeamDashboardTaskLink{}}
		relations.Dependencies = append(relations.Dependencies, dependencyLinks[task.ID]...)
		relations.Children = append(relations.Children, childLinks[task.ID]...)
		if link, ok := taskLinks[task.ReplacesTaskID]; ok {
			relations.Replaces = append(relations.Replaces, link)
		}
		v.TaskRelationships = append(v.TaskRelationships, relations)
	}
	var documents []model.TeamProjectDocumentVersion
	// Frozen execution originals belong to the evidence manifest. Treating our
	// own archive objects as newly adopted project documents would create an
	// endless freeze -> new source version -> freeze loop.
	if err = s.DB.WithContext(ctx).Omit("content", "object_ref").Where("project_id = ? AND owner_key = ? AND (source_kind IS NULL OR source_kind <> ?)", p.ID, p.OwnerKey, "execution_original_frozen").Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&documents).Error; err != nil {
		return nil, err
	}
	if len(documents) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "document index requires a bounded persisted snapshot")
	}
	documentsByTask := map[string][]string{}
	for _, doc := range documents {
		v.SourceWatermark.DocumentVersionIDs = append(v.SourceWatermark.DocumentVersionIDs, doc.ID)
		var adopted []string
		if doc.AdoptedTaskIDsJSON != "" && common.Unmarshal([]byte(doc.AdoptedTaskIDsJSON), &adopted) != nil {
			v.CoverageGaps = append(v.CoverageGaps, "document_adoption_invalid:"+doc.ID)
			continue
		}
		for _, taskID := range adopted {
			documentsByTask[taskID] = append(documentsByTask[taskID], doc.ID)
		}
	}
	var reviews []model.TeamTaskResultReviewEpisode
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ?", p.OwnerKey, p.ID).Order("detected_at, id").Limit(teamDashboardCaptureLimit + 1).Find(&reviews).Error; err != nil {
		return nil, err
	}
	if len(reviews) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "review history requires a bounded persisted snapshot")
	}
	reviewByTask := map[string]model.TeamTaskResultReviewEpisode{}
	for _, row := range reviews {
		reviewByTask[row.TaskID] = row
	}
	var escalations []model.TeamExpertEscalation
	if len(runIDs) > 0 {
		if err = s.DB.WithContext(ctx).Select("id,run_id,source_task_id,expert_task_id,state,result_ref,created_at").Where("owner_key = ? AND project_id = ? AND run_id IN ?", p.OwnerKey, p.ID, runIDs).Order("id").Limit(teamDashboardCaptureLimit + 1).Find(&escalations).Error; err != nil {
			return nil, err
		}
	}
	if len(escalations) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "expert history requires a bounded persisted snapshot")
	}
	expertByTask := map[[2]string][]dto.TeamDashboardFeedback{}
	var expertFacts []any
	for _, e := range escalations {
		expertFacts = append(expertFacts, []any{e.ID, e.RunID, e.SourceTaskID, e.ExpertTaskID, e.State, e.ResultRef, e.CreatedAt})
		feedback := dto.TeamDashboardFeedback{ID: e.ID, Kind: "issue_expert", State: e.State, TaskID: e.SourceTaskID, ResultRef: teamDashboardString(e.ResultRef), CreatedAt: teamDashboardTime(e.CreatedAt)}
		if e.SourceTaskID != "" {
			key := [2]string{e.RunID, e.SourceTaskID}
			expertByTask[key] = append(expertByTask[key], feedback)
		}
		if e.ExpertTaskID != "" && e.ExpertTaskID != e.SourceTaskID {
			key := [2]string{e.RunID, e.ExpertTaskID}
			expertByTask[key] = append(expertByTask[key], feedback)
		}
	}
	for _, feedback := range expertByTask {
		sort.Slice(feedback, func(i, j int) bool {
			left, right := int64(0), int64(0)
			if feedback[i].CreatedAt != nil {
				left = *feedback[i].CreatedAt
			}
			if feedback[j].CreatedAt != nil {
				right = *feedback[j].CreatedAt
			}
			if left != right {
				return left > right
			}
			return feedback[i].ID > feedback[j].ID
		})
	}
	var submissions []model.TeamRoleSubmission
	var acceptances []model.TeamSemanticAcceptance
	if len(runIDs) > 0 {
		if err = s.DB.WithContext(ctx).Select("id, run_id, task_id, result_digest, state, created_at, updated_at").Where("run_id IN ?", runIDs).Limit(teamDashboardCaptureLimit + 1).Find(&submissions).Error; err != nil {
			return nil, err
		}
		if err = s.DB.WithContext(ctx).Select("id, run_id, submission_id, decision, decision_digest, created_at").Where("run_id IN ?", runIDs).Limit(teamDashboardCaptureLimit + 1).Find(&acceptances).Error; err != nil {
			return nil, err
		}
	}
	if len(submissions) > teamDashboardCaptureLimit || len(acceptances) > teamDashboardCaptureLimit {
		return nil, teamProtocolError("team_dashboard_capture_limit", 409, "acceptance history requires a bounded persisted snapshot")
	}
	subByTask := map[string]model.TeamRoleSubmission{}
	decisionBySubmission := map[string]string{}
	for _, row := range submissions {
		subByTask[row.TaskID] = row
	}
	for _, row := range acceptances {
		decisionBySubmission[row.SubmissionID] = row.Decision
	}
	roleIndex := map[string]int{}
	for i, role := range v.Roles {
		roleIndex[role.RunID+":"+role.RoleKey] = i
	}
	for _, task := range tasks {
		// Original tasks remain visible across plan revisions. Only the
		// current plan contributes to current_task_ids; IDs are never merged.
		key := task.RunID + ":" + task.RoleKey
		index, ok := roleIndex[key]
		if !ok {
			name := roleNames[task.RunID][task.RoleKey]
			if name == "" {
				name = task.RoleKey
			}
			index = len(v.Roles)
			roleIndex[key] = index
			v.Roles = append(v.Roles, dto.TeamDashboardRole{RunID: task.RunID, RoleKey: task.RoleKey, DisplayName: name, State: "unassigned", CurrentTaskIDs: []string{}, Tasks: []dto.TeamDashboardTask{}})
		}
		item := teamDashboardTask(task, subByTask[task.ID], decisionBySubmission[subByTask[task.ID].ID], reviewByTask[task.ID], documentsByTask[task.ID], v.ObservedAt)
		feedback := append([]dto.TeamDashboardFeedback{}, expertByTask[[2]string{task.RunID, task.ID}]...)
		item.IssueExpertFeedback = &feedback
		role := &v.Roles[index]
		role.Tasks = append(role.Tasks, item)
		role.Counts.Tasks++
		if subByTask[task.ID].ResultDigest != "" {
			role.Counts.Delivered++
		}
		if item.AcceptanceState == "accepted" {
			role.Counts.Accepted++
		}
		if task.State == "failed" || task.State == "needs_revision" {
			role.Counts.Failed++
		}
		if task.WaitingReason != "" || strings.HasPrefix(task.State, "waiting") || strings.HasPrefix(task.State, "awaiting") {
			role.Counts.Waiting++
		}
		if task.PlanVersion == runByID[task.RunID].Version && task.State != "succeeded" && task.State != "failed" && task.State != "canceled" && task.State != "skipped" {
			role.CurrentTaskIDs = append(role.CurrentTaskIDs, task.ID)
		}
		role.State = "assigned"
		if len(role.CurrentTaskIDs) > 0 {
			role.State = "active"
		}
		if task.DocumentBindingStatus == "document_versions_missing" {
			v.CoverageGaps = append(v.CoverageGaps, "task_document_versions_missing:"+task.ID)
		}
	}
	// Hash immutable source facts only. A newer observation time, elapsed
	// counter or Git outbox lease must not manufacture a new data version.
	sort.Slice(submissions, func(i, j int) bool { return submissions[i].ID < submissions[j].ID })
	sort.Slice(acceptances, func(i, j int) bool { return acceptances[i].ID < acceptances[j].ID })
	var taskFacts []any
	for _, t := range tasks {
		taskFacts = append(taskFacts, []any{t.ID, t.RunID, t.PlanVersion, t.Version, t.State, t.RoleKey, t.TaskLineageID, t.ParentTaskID, t.RootTaskID, t.ReplacesTaskID, t.Ordinal, t.FirstStartedAt, t.FinishedAt, t.CurrentAttemptStartedAt, t.AttemptCount, t.LastQualifyingResultAt, t.ResultAnchor, t.TimingStatus, t.TimingSourceCursor, t.ActiveDurationMS, t.ExplicitPauseDurationMS, t.ResultDigest, TeamBytesDigest([]byte(t.Specification)), t.WaitingReason, t.NextAction, t.DocumentVersionIDsJSON, t.DocumentBindingStatus})
	}
	var reviewFacts []any
	for _, r := range reviews {
		reviewFacts = append(reviewFacts, []any{r.ID, r.TaskID, r.State, r.ReasonCode, r.ResultAnchor, r.DetectedAt, r.NeighborhoodDigest, r.DecisionRef, r.AssistantDispositionRef, TeamBytesDigest([]byte(r.DecisionJSON)), TeamBytesDigest([]byte(r.AssistantDispositionJSON))})
	}
	var docFacts []any
	for _, d := range documents {
		docFacts = append(docFacts, []any{d.ID, d.DocumentID, d.Revision, d.ContentSHA256, d.Availability, d.ReceivedAt, TeamBytesDigest([]byte(d.AdoptedTaskIDsJSON))})
	}
	execution, err := CollectTeamProjectExecutionEvidence(ctx, s.DB, p)
	if err != nil {
		return nil, err
	}
	v.SourceWatermark.ExecutionEvidenceDigest = execution.SourceDigest
	v.CoverageGaps = append(v.CoverageGaps, execution.CoverageGaps...)
	bytes, err := common.Marshal([]any{p.ID, p.Version, p.AIEnabled, p.RepositoryBindingID, p.DocumentInventoryVersionID, p.DocumentImportPageID, p.DisplayName, v.SourceWatermark.Runs, taskFacts, dependencies, submissions, acceptances, reviewFacts, docFacts, execution.SourceDigest, expertFacts})
	if err != nil {
		return nil, err
	}
	v.SourceWatermark.Digest = TeamBytesDigest(bytes)
	v.DataVersion = "live-" + v.SourceWatermark.Digest
	v.CoverageGaps = append(v.CoverageGaps, "project_acceptance_baseline_not_registered")
	return v, nil
}

func teamDashboardTask(task model.TeamTask, submission model.TeamRoleSubmission, decision string, review model.TeamTaskResultReviewEpisode, documents []string, now int64) dto.TeamDashboardTask {
	if documents == nil {
		documents = []string{}
	}
	item := dto.TeamDashboardTask{TaskID: task.ID, RunID: task.RunID, TaskKey: task.TaskKey, Title: task.TaskKey, RoleKey: task.RoleKey, State: task.State, PlanVersion: task.PlanVersion, ParentTaskID: teamDashboardString(task.ParentTaskID), TaskLineageID: teamDashboardString(task.TaskLineageID), WaitingReason: teamDashboardString(task.WaitingReason), NextAction: teamDashboardString(task.NextAction), AcceptanceState: "not_reviewed", ResultDigest: teamDashboardString(task.ResultDigest), DocumentVersionIDs: documents, Timing: dto.TeamDashboardTiming{StartedAt: teamDashboardTime(task.FirstStartedAt), EndedAt: teamDashboardTime(task.FinishedAt), CurrentAttemptStartedAt: teamDashboardTime(task.CurrentAttemptStartedAt), Status: task.TimingStatus}}
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) == nil && spec.Goal != "" {
		item.Title = spec.Goal
	}
	if task.AttemptCount > 0 {
		n := task.AttemptCount
		item.AttemptCount = &n
	}
	if submission.ID != "" {
		item.AcceptanceState = submission.State
	}
	if decision == "accept" {
		item.AcceptanceState = "accepted"
	} else if decision != "" {
		item.AcceptanceState = decision
	}
	if item.Timing.Status == "" {
		item.Timing.Status = "time_evidence_missing"
	}
	end := now
	if task.FinishedAt > 0 {
		end = task.FinishedAt
	}
	terminal := task.State == "succeeded" || task.State == "failed" || task.State == "canceled" || task.State == "skipped"
	if task.FirstStartedAt > 0 && end >= task.FirstStartedAt && (!terminal || task.FinishedAt > 0) {
		wall := end - task.FirstStartedAt
		item.Timing.WallSeconds = &wall
		anchor := task.FirstStartedAt
		if task.LastQualifyingResultAt > anchor {
			anchor = task.LastQualifyingResultAt
		}
		if end >= anchor {
			elapsed := end - anchor
			item.Timing.NoResultSeconds = &elapsed
		}
		if task.CurrentAttemptStartedAt >= task.FirstStartedAt && task.CurrentAttemptStartedAt <= end {
			elapsed := end - task.CurrentAttemptStartedAt
			item.Timing.CurrentAttemptSeconds = &elapsed
		}
	}
	if task.ActiveDurationMS != nil && *task.ActiveDurationMS >= 0 {
		seconds := *task.ActiveDurationMS / 1000
		item.Timing.ActiveSeconds = &seconds
	}
	if review.ID != "" {
		neighbors := []string{}
		if review.NeighboringTaskIDsJSON != "" {
			_ = common.Unmarshal([]byte(review.NeighboringTaskIDsJSON), &neighbors)
		}
		item.Review = &dto.TeamDashboardReview{State: review.State, EpisodeID: review.ID, DetectedAt: teamDashboardTime(review.DetectedAt), NeighborTaskIDs: neighbors, Summary: teamDashboardSummary(review.DecisionJSON), Disposition: teamDashboardSummary(review.AssistantDispositionJSON)}
	}
	return item
}

// Whitelist the public conclusion; do not serialize arbitrary expert inputs.
func teamDashboardSummary(raw model.TeamDocument) *string {
	var data struct {
		Summary string `json:"summary"`
	}
	if raw == "" || common.Unmarshal([]byte(raw), &data) != nil {
		return nil
	}
	return teamDashboardString(data.Summary)
}

func (s TeamDashboardService) Progress(ctx context.Context, userID int, projectID string, q TeamDashboardQuery) (*dto.TeamDashboardProgress, error) {
	if teamProgressCapturedVersion(q.DataVersion) {
		var result *dto.TeamDashboardProgress
		err := s.readSnapshot(ctx, func(reader TeamDashboardService) error { var e error; result,e=reader.capturedProgress(ctx,userID,projectID,q);return e })
		return result,err
	}
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	currentRepo, currentReason, err := s.repository(ctx, *p, p.RepositoryBindingID)
	if err != nil {
		return nil, err
	}
	if !p.AIEnabled {
		currentReason = "team_not_enabled"
	}
	if q.Cursor != "" && q.DataVersion == "" {
		return nil, teamProtocolError("team_dashboard_version_required", 409, "continuation requires its original data_version")
	}
	snapshot, err := s.latestSnapshot(ctx, *p, q.DataVersion)
	if err != nil {
		return nil, err
	}
	var v *dto.TeamDashboardProgress
	if snapshot != nil {
		var saved dto.TeamDashboardProgress
		if snapshot.SchemaVersion != TeamDashboardSchema || TeamBytesDigest([]byte(snapshot.PayloadJSON)) != snapshot.PayloadSHA256 || common.Unmarshal([]byte(snapshot.PayloadJSON), &saved) != nil || saved.ProjectID != p.ID {
			return nil, teamProtocolError("team_dashboard_snapshot_invalid", 409, "saved project snapshot needs reconciliation")
		}
		v = &saved
		v.DataVersion = snapshot.DataVersion
		v.Archive = teamDashboardArchive(snapshot)
		current, e := s.Capture(ctx, userID, projectID)
		if e != nil {
			v.Freshness = "stale"
			v.CoverageGaps = append(v.CoverageGaps, "current_sources_unavailable")
		} else {
			v.BoardAvailable, v.UnavailableReason, v.Repository = current.BoardAvailable, current.UnavailableReason, current.Repository
			if current.SourceWatermark.Digest != saved.SourceWatermark.Digest {
				v.Freshness = "stale"
				v.CoverageGaps = append(v.CoverageGaps, "newer_source_facts_available")
			}
		}
	} else {
		v, err = s.Capture(ctx, userID, projectID)
		if err != nil {
			return nil, err
		}
		if q.DataVersion != "" && q.DataVersion != v.DataVersion {
			return nil, teamProtocolError("team_dashboard_version_changed", 409, "project data changed; reload the first page")
		}
		v.CoverageGaps = append(v.CoverageGaps, "progress_snapshot_not_archived")
	}
	if !p.AIEnabled {
		v.BoardAvailable = false
		v.UnavailableReason = teamDashboardString("team_not_enabled")
	}
	v.Repository, v.BoardAvailable, v.UnavailableReason = currentRepo, currentReason == "", teamDashboardString(currentReason)
	if !v.BoardAvailable {
		v.Roles = []dto.TeamDashboardRole{}
		v.TaskRelationships = []dto.TeamDashboardTaskRelationships{}
		v.NextCursor = nil
		return v, nil
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("team-dashboard-progress", p.OwnerKey, p.ID), v.DataVersion)
	if err != nil {
		return nil, err
	}
	position := 0
	visibleTasks := map[string]bool{}
	remaining := limit
	more := false
	for i := range v.Roles {
		page := []dto.TeamDashboardTask{}
		for _, task := range v.Roles[i].Tasks {
			if position >= cursor.Offset {
				if remaining > 0 {
					page = append(page, task)
					visibleTasks[task.TaskID] = true
					remaining--
				} else {
					more = true
				}
			}
			position++
		}
		v.Roles[i].Tasks = page
	}
	relations := []dto.TeamDashboardTaskRelationships{}
	for _, relation := range v.TaskRelationships {
		if visibleTasks[relation.TaskID] {
			relations = append(relations, relation)
		}
	}
	v.TaskRelationships = relations
	if cursor.Offset > position {
		return nil, teamProtocolError("team_dashboard_cursor_invalid", 409, "task cursor exceeds this data version")
	}
	v.NextCursor = nil
	if more {
		cursor.Offset += limit
		v.NextCursor = writeTeamDashboardCursor(cursor)
	}
	return v, nil
}
