package service

import (
	"context"
	"encoding/base64"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Each stream advances independently. Empty filtered pages are not EOF.
type teamCapturedTaskCursor struct {
	Scope        string `json:"s"`
	Version      string `json:"v"`
	Dependencies int64  `json:"d"`
	Children     string `json:"c"`
	Reviews      string `json:"r"`
	Experts      string `json:"x"`
	Events       int64  `json:"e"`
	Documents    string `json:"o"`
	EvidencePage int64  `json:"p"`
	Done         uint16 `json:"f"`
}

const (
	capturedDependencies uint16 = 1 << iota
	capturedChildren
	capturedReplaces
	capturedReviews
	capturedExperts
	capturedEvents
	capturedDocuments
	capturedEvidence
	capturedAll = capturedDependencies | capturedChildren | capturedReplaces | capturedReviews | capturedExperts | capturedEvents | capturedDocuments | capturedEvidence
)

func readCapturedTaskCursor(raw, scope, version string) (teamCapturedTaskCursor, error) {
	c := teamCapturedTaskCursor{Scope: scope, Version: version, EvidencePage: 1}
	if raw == "" {
		return c, nil
	}
	b, e := base64.RawURLEncoding.DecodeString(raw)
	if len(raw) > 2048 || e != nil || common.Unmarshal(b, &c) != nil || c.Scope != scope || c.Version != version || c.Dependencies < 0 || c.Events < 0 || c.EvidencePage < 1 || c.Done & ^uint16(capturedAll) != 0 || len(c.Children) > 128 || len(c.Reviews) > 128 || len(c.Experts) > 128 || len(c.Documents) > 768 {
		return c, teamProtocolError("team_dashboard_cursor_invalid", 409, "task cursor does not belong to this task and fixed version")
	}
	return c, nil
}

func (s TeamDashboardService) capturedTaskDetail(ctx context.Context, userID int, projectID, taskID string, q TeamDashboardQuery) (*dto.TeamDashboardTaskDetail, error) {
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
	_, reason, err := s.repository(ctx, *p, p.RepositoryBindingID)
	if err != nil {
		return nil, err
	}
	if !p.AIEnabled || reason != "" {
		return nil, teamProtocolError("team_dashboard_unavailable", 409, "project team and repository binding are required")
	}
	if q.Cursor != "" && q.DataVersion == teamProgressCurrentVersion {
		return nil, teamProtocolError("team_dashboard_version_required", 409, "continuation requires its original version")
	}
	cut, err := s.progressCapture(ctx, *p, q.DataVersion)
	if err != nil {
		return nil, err
	}
	version := teamProgressCapturePrefix + cut.ID
	c, err := readCapturedTaskCursor(q.Cursor, teamScopeKey("captured-task/v1", p.OwnerKey, p.ID, taskID), version)
	if err != nil {
		return nil, err
	}
	var row teamCapturedDashboardTask
	found := s.capturedTaskQuery(ctx, *p, cut.ID).Select(capturedTaskColumns()).Where("t.id = ?", taskID).Scan(&row)
	if found.Error != nil {
		return nil, found.Error
	}
	if found.RowsAffected == 0 {
		return nil, model.ErrTeamNotFound
	}
	if row.MetadataMissing {
		return nil, teamProtocolError("team_dashboard_task_incomplete", 409, "captured task metadata is incomplete")
	}
	task := row.Task
	summary, gaps, err := s.capturedTaskSummary(ctx, *p, *cut, task)
	if err != nil {
		return nil, err
	}
	out := &dto.TeamDashboardTaskDetail{Task: summary, DataVersion: version, CoverageGaps: gaps, Dependencies: []dto.TeamDashboardTaskLink{}, Children: []dto.TeamDashboardTaskLink{}, Replaces: []dto.TeamDashboardTaskLink{}, Events: []dto.TeamDashboardEvent{}, ExpertFeedback: []dto.TeamDashboardFeedback{}, Evidence: []dto.TeamDashboardEvidence{}, Documents: []dto.TeamDashboardDocument{}}
	if err = s.capturedTaskRelations(ctx, *p, *cut, task, limit, &c, out); err != nil {
		return nil, err
	}
	if err = s.capturedTaskFeedback(ctx, *p, *cut, task, limit, &c, out); err != nil {
		return nil, err
	}
	if c.Done&capturedEvents == 0 {
		var rows []model.TeamRunEvent
		if err = s.DB.WithContext(ctx).Table("team_capture_run_events").Where("capture_id = ? AND run_id = ? AND id > ?", cut.ID, task.RunID, c.Events).Order("id").Limit(limit + 1).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > limit {
			rows = rows[:limit]
		} else {
			c.Done |= capturedEvents
		}
		for _, event := range rows {
			c.Events = event.ID
			var relation struct {
				TaskID       string `json:"task_id"`
				TargetTaskID string `json:"target_task_id"`
			}
			if common.Unmarshal([]byte(event.Payload), &relation) != nil {
				out.CoverageGaps = append(out.CoverageGaps, "event_task_binding_invalid")
				continue
			}
			if relation.TaskID == task.ID || relation.TargetTaskID == task.ID {
				out.Events = append(out.Events, dto.TeamDashboardEvent{ID: event.ID, Sequence: event.Sequence, Kind: event.Kind, CreatedAt: teamDashboardTime(event.CreatedAt)})
			}
		}
	}
	if c.Done&capturedDocuments == 0 {
		docs, e := s.capturedDocuments(ctx, *p, "", TeamDashboardQuery{DataVersion: teamDocumentCapturePrefix + cut.ID, TaskID: task.ID, Cursor: c.Documents}, limit)
		if e != nil {
			return nil, e
		}
		out.Documents = docs.Items
		out.CoverageGaps = append(out.CoverageGaps, docs.CoverageGaps...)
		if docs.NextCursor == nil {
			c.Done |= capturedDocuments
			c.Documents = ""
		} else {
			c.Documents = *docs.NextCursor
		}
	}
	if c.Done&capturedEvidence == 0 {
		if err = s.capturedTaskEvidence(ctx, *p, *cut, task, &c, out); err != nil {
			return nil, err
		}
	}
	if c.Done != capturedAll {
		b, e := common.Marshal(c)
		if e != nil {
			return nil, e
		}
		value := base64.RawURLEncoding.EncodeToString(b)
		if len(value) > 2048 {
			return nil, errors.New("team_captured_task_cursor_overflow")
		}
		out.NextCursor = &value
	}
	return out, nil
}

func (s TeamDashboardService) capturedTaskRelations(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, task model.TeamTask, limit int, c *teamCapturedTaskCursor, out *dto.TeamDashboardTaskDetail) error {
	link := func(id string) (*dto.TeamDashboardTaskLink, error) {
		var row model.TeamTask
		r := s.capturedTaskQuery(ctx, p, cut.ID).Select("t.id,t.run_id,t.task_key,t.state").Where("t.id = ?", id).Scan(&row)
		if r.Error != nil {
			return nil, r.Error
		}
		if r.RowsAffected == 0 {
			out.CoverageGaps = append(out.CoverageGaps, "linked_task_missing:"+id)
			return nil, nil
		}
		return &dto.TeamDashboardTaskLink{TaskID: row.ID, RunID: row.RunID, TaskKey: row.TaskKey, State: row.State}, nil
	}
	if c.Done&capturedDependencies == 0 {
		var rows []model.TeamTaskDependency
		if e := s.DB.WithContext(ctx).Table("team_capture_task_dependencies").Where("capture_id = ? AND run_id = ? AND task_id = ? AND id > ?", cut.ID, task.RunID, task.ID, c.Dependencies).Order("id").Limit(limit + 1).Find(&rows).Error; e != nil {
			return e
		}
		if len(rows) > limit {
			rows = rows[:limit]
		} else {
			c.Done |= capturedDependencies
		}
		for _, edge := range rows {
			c.Dependencies = edge.ID
			v, e := link(edge.DependsOnID)
			if e != nil {
				return e
			}
			if v != nil {
				out.Dependencies = append(out.Dependencies, *v)
			}
		}
	}
	if c.Done&capturedChildren == 0 {
		var rows []model.TeamTask
		if e := s.capturedTaskQuery(ctx, p, cut.ID).Select("t.id,t.run_id,t.task_key,t.state").Where("t.parent_task_id = ? AND t.id > ?", task.ID, c.Children).Order("t.id").Limit(limit + 1).Scan(&rows).Error; e != nil {
			return e
		}
		if len(rows) > limit {
			rows = rows[:limit]
		} else {
			c.Done |= capturedChildren
		}
		for _, row := range rows {
			c.Children = row.ID
			out.Children = append(out.Children, dto.TeamDashboardTaskLink{TaskID: row.ID, RunID: row.RunID, TaskKey: row.TaskKey, State: row.State})
		}
	}
	if c.Done&capturedReplaces == 0 {
		c.Done |= capturedReplaces
		if task.ReplacesTaskID != "" {
			v, e := link(task.ReplacesTaskID)
			if e != nil {
				return e
			}
			if v != nil {
				out.Replaces = append(out.Replaces, *v)
			}
		}
	}
	return nil
}

func (s TeamDashboardService) capturedTaskFeedback(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, task model.TeamTask, limit int, c *teamCapturedTaskCursor, out *dto.TeamDashboardTaskDetail) error {
	if c.Done&capturedReviews == 0 {
		var rows []model.TeamTaskResultReviewEpisode
		e := s.DB.WithContext(ctx).Table("team_capture_result_review_episodes").Select("id,task_id,state,decision_json,assistant_disposition_json,decision_ref,created_at").Where("capture_id = ? AND owner_key = ? AND project_id = ? AND run_id = ? AND task_id = ? AND id > ?", cut.ID, p.OwnerKey, p.ID, task.RunID, task.ID, c.Reviews).Order("id").Limit(limit + 1).Find(&rows).Error
		if e != nil {
			return e
		}
		if len(rows) > limit {
			rows = rows[:limit]
		} else {
			c.Done |= capturedReviews
		}
		for _, row := range rows {
			c.Reviews = row.ID
			out.ExpertFeedback = append(out.ExpertFeedback, dto.TeamDashboardFeedback{ID: row.ID, Kind: "task_result_review", State: row.State, TaskID: row.TaskID, Summary: teamDashboardSummary(row.DecisionJSON), Disposition: teamDashboardSummary(row.AssistantDispositionJSON), ResultRef: teamDashboardString(row.DecisionRef), CreatedAt: teamDashboardTime(row.CreatedAt)})
		}
	}
	if c.Done&capturedExperts == 0 {
		var rows []model.TeamExpertEscalation
		e := s.DB.WithContext(ctx).Table("team_capture_expert_escalations").Where("capture_id = ? AND owner_key = ? AND project_id = ? AND run_id = ? AND (source_task_id = ? OR expert_task_id = ?) AND id > ?", cut.ID, p.OwnerKey, p.ID, task.RunID, task.ID, task.ID, c.Experts).Order("id").Limit(limit + 1).Find(&rows).Error
		if e != nil {
			return e
		}
		if len(rows) > limit {
			rows = rows[:limit]
		} else {
			c.Done |= capturedExperts
		}
		for _, row := range rows {
			c.Experts = row.ID
			out.ExpertFeedback = append(out.ExpertFeedback, dto.TeamDashboardFeedback{ID: row.ID, Kind: "issue_expert", State: row.State, TaskID: row.SourceTaskID, ResultRef: teamDashboardString(row.ResultRef), CreatedAt: teamDashboardTime(row.CreatedAt)})
		}
	}
	return nil
}

func (s TeamDashboardService) capturedTaskEvidence(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, task model.TeamTask, c *teamCapturedTaskCursor, out *dto.TeamDashboardTaskDetail) error {
	var head model.TeamProjectExecutionIndex
	err := s.DB.WithContext(ctx).First(&head, "capture_id = ?", cut.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.Done |= capturedEvidence
		out.CoverageGaps = append(out.CoverageGaps, "execution_index_pending")
		return nil
	}
	if err != nil {
		return err
	}
	if _, err = executionIndexState(head, p, cut); err != nil {
		return err
	}
	if head.State != "indexed" {
		out.CoverageGaps = append(out.CoverageGaps, "execution_index_incomplete")
	}
	if c.EvidencePage > head.PageCount {
		c.Done |= capturedEvidence
		return nil
	}
	page, err := (TeamProjectArchiveService{DB: s.DB}).ReadExecutionIndexPage(ctx, p.UserID, p.ID, cut.ID, c.EvidencePage)
	if err != nil {
		return err
	}
	out.CoverageGaps = append(out.CoverageGaps, page.CoverageGaps...)
	gitEvidence := map[string]teamDashboardGitEvidence{}
	for _, d := range page.Descriptors {
		if d.RunID == task.RunID && d.TaskID == task.ID && (d.Availability == "received" || d.Availability == "received_protected") {
			var gaps []string
			gitEvidence, gaps, err = s.capturedEvidenceGit(ctx, p, cut, head, *page, c.EvidencePage)
			if err != nil {
				return err
			}
			out.CoverageGaps = append(out.CoverageGaps, gaps...)
			break
		}
	}
	for _, d := range page.Descriptors {
		if d.RunID != task.RunID || d.TaskID != task.ID {
			continue
		}
		// This is an authenticated metadata view. A captured digest is not a Git receipt.
		hash := d.OriginalSHA256
		sourceVersion := d.SourceVersion
		if d.ProtectionRequired {
			hash = ""
			// Some source versions are the raw plaintext digest. Keep the
			// server-side identity intact, but expose only the immutable cut.
			sourceVersion = teamProgressCapturePrefix + cut.ID
		}
		availability := "indexed_not_git_verified"
		if d.Availability != "received" && d.Availability != "received_protected" {
			availability = d.Availability
		}
		item := dto.TeamDashboardEvidence{EvidenceID: d.EvidenceID, SourceKind: d.SourceKind, SourceID: d.SourceID, SourceVersion: sourceVersion, ContentSHA256: hash, Bytes: &d.Bytes, Availability: availability}
		if proof, ok := gitEvidence[d.EvidenceID]; ok {
			item.Availability = "git_verified_encrypted"
			item.RelativeGitPath = proof.Path
			item.GitCommit = teamDashboardString(proof.Commit)
			item.GitRemoteRef = teamDashboardString(proof.RemoteRef)
			item.GitSHA256 = teamDashboardString(proof.SHA256)
			item.GitVerifiedAt = teamDashboardTime(proof.VerifiedAt)
			item.ReceiptRef = teamDashboardString(proof.ReceiptRef)
			item.UploaderScript = teamDashboardString("service/team_project_execution_git.go:AdvanceExecutionGit")
		}
		out.Evidence = append(out.Evidence, item)
	}
	c.EvidencePage++
	if c.EvidencePage > head.PageCount {
		c.Done |= capturedEvidence
	}
	return nil
}
