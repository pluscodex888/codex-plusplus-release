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

const teamProgressCurrentVersion = "progress-current"
const teamProgressCapturePrefix = "fact-progress-v1:"

func teamProgressCapturedVersion(version string) bool {
	return version == teamProgressCurrentVersion || strings.HasPrefix(version, teamProgressCapturePrefix)
}

func (s TeamDashboardService) progressCapture(ctx context.Context, p model.TeamProject, version string) (*model.TeamProjectFactCapture, error) {
	docVersion := teamDocumentCapturePrefix + strings.TrimPrefix(version, teamProgressCapturePrefix)
	if version == teamProgressCurrentVersion {
		docVersion = teamDocumentCurrentVersion
	}
	cut, err := s.documentCapture(ctx, p, docVersion)
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) && protocol.Code == "team_document_capture_pending" {
		return nil, teamProtocolError("team_dashboard_capture_pending", 409, "project version is waiting for server maintenance")
	}
	return cut, err
}

func (s TeamDashboardService) capturedTaskQuery(ctx context.Context, p model.TeamProject, cut string) *gorm.DB {
	runs := s.DB.WithContext(ctx).Table("team_capture_runs").Select("id").Where("capture_id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", cut, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)
	return s.DB.WithContext(ctx).Table("team_capture_tasks AS t").Where("t.capture_id = ? AND t.run_id IN (?)", cut, runs)
}

type teamCapturedDashboardTask struct {
	Task            model.TeamTask `gorm:"embedded"`
	MetadataMissing bool
}

func capturedTaskColumns() string {
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		if spec.Kind == "tasks" {
			columns := []string{}
			for _, column := range spec.Columns {
				if column != "result_json" {
					columns = append(columns, "t."+column)
				}
			}
			return strings.Join(columns, ",") + ", (t.task_key IS NULL OR t.role_key IS NULL OR t.state IS NULL OR t.plan_version IS NULL) AS metadata_missing"
		}
	}
	panic("task capture schema missing")
}

// All public task facts derive from one cut. No result body is selected here.
func (s TeamDashboardService) capturedTaskSummary(ctx context.Context, p model.TeamProject, cut model.TeamProjectFactCapture, task model.TeamTask) (dto.TeamDashboardTask, []string, error) {
	gaps := []string{}
	var sub model.TeamRoleSubmission
	err := s.DB.WithContext(ctx).Table("team_capture_role_submissions").Select("id,run_id,task_id,result_digest,state").Where("capture_id = ? AND run_id = ? AND task_id = ?", cut.ID, task.RunID, task.ID).Order("COALESCE(created_at,0) DESC,id DESC").Take(&sub).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return dto.TeamDashboardTask{}, nil, err
	}
	var decision model.TeamSemanticAcceptance
	if sub.ID != "" {
		err = s.DB.WithContext(ctx).Table("team_capture_semantic_acceptances").Select("id,decision").Where("capture_id = ? AND run_id = ? AND submission_id = ?", cut.ID, task.RunID, sub.ID).Order("COALESCE(created_at,0) DESC,id DESC").Take(&decision).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return dto.TeamDashboardTask{}, nil, err
		}
	}
	var review model.TeamTaskResultReviewEpisode
	err = s.DB.WithContext(ctx).Table("team_capture_result_review_episodes").Select("id,state,detected_at,neighboring_task_ids_json,decision_json,assistant_disposition_json").Where("capture_id = ? AND owner_key = ? AND project_id = ? AND run_id = ? AND task_id = ?", cut.ID, p.OwnerKey, p.ID, task.RunID, task.ID).Order("COALESCE(detected_at,0) DESC,id DESC").Take(&review).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return dto.TeamDashboardTask{}, nil, err
	}
	documents := []string{}
	if task.DocumentVersionIDsJSON != "" && (common.Unmarshal([]byte(task.DocumentVersionIDsJSON), &documents) != nil || documents == nil) {
		documents = []string{}
		gaps = append(gaps, "task_document_versions_invalid:"+task.ID)
	}
	if task.DocumentBindingStatus == "document_versions_missing" {
		gaps = append(gaps, "task_document_versions_missing:"+task.ID)
	}
	item := teamDashboardTask(task, sub, decision.Decision, review, documents, cut.ObservedAt)
	// Result digests may alias protected plaintext identities. The immutable
	// cut remains the public identity; originals retain their exact digest.
	item.ResultDigest = nil
	return item, gaps, nil
}

// Counts and individual task summaries select the same latest submission and
// decision. Correlated subqueries use fixed identifiers supported by all DBs.
func (s TeamDashboardService) capturedRoleCounts(ctx context.Context, p model.TeamProject, cut, run, role string) (dto.TeamDashboardRoleCounts, bool, error) {
	var out struct {
		dto.TeamDashboardRoleCounts `gorm:"embedded"`
		Active                      int64
	}
	q := s.capturedTaskQuery(ctx, p, cut).Where("t.run_id = ? AND t.role_key = ?", run, role)
	q = q.Joins("LEFT JOIN team_capture_role_submissions s ON s.capture_id=t.capture_id AND s.id=(SELECT sx.id FROM team_capture_role_submissions sx WHERE sx.capture_id=t.capture_id AND sx.run_id=t.run_id AND sx.task_id=t.id ORDER BY COALESCE(sx.created_at,0) DESC,sx.id DESC LIMIT 1)")
	q = q.Joins("LEFT JOIN team_capture_semantic_acceptances a ON a.capture_id=t.capture_id AND a.id=(SELECT ax.id FROM team_capture_semantic_acceptances ax WHERE ax.capture_id=t.capture_id AND ax.run_id=t.run_id AND ax.submission_id=s.id ORDER BY COALESCE(ax.created_at,0) DESC,ax.id DESC LIMIT 1)")
	err := q.Select(`COUNT(*) AS tasks,
 COALESCE(SUM(CASE WHEN COALESCE(s.result_digest,'') <> '' THEN 1 ELSE 0 END),0) AS delivered,
 COALESCE(SUM(CASE WHEN a.decision='accept' OR (COALESCE(a.decision,'')='' AND s.state='accepted') THEN 1 ELSE 0 END),0) AS accepted,
 COALESCE(SUM(CASE WHEN COALESCE(t.waiting_reason,'') <> '' OR t.state LIKE 'waiting%' OR t.state LIKE 'awaiting%' THEN 1 ELSE 0 END),0) AS waiting,
 COALESCE(SUM(CASE WHEN t.state IN ('failed','needs_revision') THEN 1 ELSE 0 END),0) AS failed,
 COALESCE(SUM(CASE WHEN t.plan_version=(SELECT r.version FROM team_capture_runs r WHERE r.capture_id=t.capture_id AND r.id=t.run_id) AND t.state NOT IN ('succeeded','failed','canceled','skipped') THEN 1 ELSE 0 END),0) AS active`).Scan(&out).Error
	return out.TeamDashboardRoleCounts, out.Active > 0, err
}

func (s TeamDashboardService) capturedProgress(ctx context.Context, userID int, projectID string, q TeamDashboardQuery) (*dto.TeamDashboardProgress, error) {
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	repo, reason, err := s.repository(ctx, *p, p.RepositoryBindingID)
	if err != nil {
		return nil, err
	}
	if !p.AIEnabled {
		reason = "team_not_enabled"
	}
	if reason != "" {
		return nil, teamProtocolError("team_dashboard_unavailable", 409, "project team and repository binding are required")
	}
	if q.Cursor != "" && q.DataVersion == teamProgressCurrentVersion {
		return nil, teamProtocolError("team_dashboard_version_required", 409, "continuation requires its original data version")
	}
	// A new project has no execution facts to capture. Its owned role roster
	// must be visible without waiting for a worker, model request or archive job.
	// Historical/paginated reads still require their original immutable cut.
	if q.DataVersion == teamProgressCurrentVersion && q.Cursor == "" {
		var run model.TeamRun
		err := s.DB.WithContext(ctx).Select("id").Where("project_id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", p.ID, p.OwnerKey, p.UserID, p.AnswerUserID).Take(&run).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			var team model.Team
			if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", p.TeamID, userID).First(&team).Error; err != nil {
				return nil, err
			}
			var roles []model.TeamRole
			if err := s.DB.WithContext(ctx).Where("team_id = ?", team.ID).Order("sort_order, id").Find(&roles).Error; err != nil {
				return nil, err
			}
			digest := teamScopeKey("unstarted-project/v1", p.ID, p.Version, team.CatalogRevision, roles)
			v := &dto.TeamDashboardProgress{SchemaVersion: TeamDashboardSchema, ProjectID: p.ID, ProjectName: p.DisplayName, TeamID: p.TeamID, DataVersion: "unstarted-project:" + digest, ObservedAt: s.now(), Freshness: "current", BoardAvailable: true, Repository: repo, Roles: []dto.TeamDashboardRole{}, TaskRelationships: []dto.TeamDashboardTaskRelationships{}, CoverageGaps: []string{"project_not_started"}, Progress: dto.TeamDashboardProgressCount{Basis: "acceptance_baseline_unavailable"}, SourceWatermark: dto.TeamDashboardWatermark{Runs: []dto.TeamDashboardRunWatermark{}, DocumentVersionIDs: []string{}, Digest: digest}}
			for _, role := range roles {
				v.Roles = append(v.Roles, dto.TeamDashboardRole{RoleKey: role.RoleKey, DisplayName: role.DisplayName(), State: "unassigned", CurrentTaskIDs: []string{}, Tasks: []dto.TeamDashboardTask{}})
			}
			return v, nil
		}
		if err != nil {
			return nil, err
		}
	}
	cut, err := s.progressCapture(ctx, *p, q.DataVersion)
	if err != nil {
		return nil, err
	}
	version := teamProgressCapturePrefix + cut.ID
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("captured-progress/v1", p.OwnerKey, p.ID), version)
	if err != nil {
		return nil, err
	}
	if cursor.Offset != 0 {
		return nil, teamProtocolError("team_dashboard_cursor_invalid", 409, "task page requires its fixed key")
	}
	rows := []teamCapturedDashboardTask{}
	err = s.capturedTaskQuery(ctx, *p, cut.ID).Select(capturedTaskColumns()).Where("t.id > ?", cursor.After).Order("t.id").Limit(limit + 1).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	more := len(rows) > limit
	if more {
		rows = rows[:limit]
	}
	v := &dto.TeamDashboardProgress{SchemaVersion: TeamDashboardSchema, ProjectID: p.ID, ProjectName: p.DisplayName, TeamID: p.TeamID, DataVersion: version, ObservedAt: cut.ObservedAt, Freshness: "saved_version", PageScope: "task_page", BoardAvailable: true, Repository: repo, Roles: []dto.TeamDashboardRole{}, TaskRelationships: []dto.TeamDashboardTaskRelationships{}, CoverageGaps: []string{"project_acceptance_baseline_not_registered"}, Progress: dto.TeamDashboardProgressCount{Basis: "acceptance_baseline_unavailable"}, SourceWatermark: dto.TeamDashboardWatermark{Runs: []dto.TeamDashboardRunWatermark{}, DocumentVersionIDs: []string{}, Digest: cut.SourceDigest}}
	if v.ProjectName == "" {
		v.ProjectName = p.ProjectKey
	}
	runCache := map[string]model.TeamRun{}
	namesCache := map[string]map[string]string{}
	roleIndexes := map[[2]string]int{}
	for _, row := range rows {
		task := row.Task
		cursor.After = task.ID
		if row.MetadataMissing {
			v.CoverageGaps = append(v.CoverageGaps, "task_metadata_incomplete:"+task.ID)
			continue
		}
		run, found := runCache[task.RunID]
		if !found {
			if err = s.DB.WithContext(ctx).Table("team_capture_runs").Where("capture_id = ? AND id = ?", cut.ID, task.RunID).Take(&run).Error; err != nil {
				return nil, err
			}
			runCache[run.ID] = run
			v.SourceWatermark.Runs = append(v.SourceWatermark.Runs, dto.TeamDashboardRunWatermark{RunID: run.ID, Version: run.Version, WorkerEpoch: run.WorkerEpoch, EventSequence: run.EventSequence})
			names := map[string]string{}
			if run.LabelsJSON != "" && (common.Unmarshal([]byte(run.LabelsJSON), &names) != nil || names == nil) {
				names = map[string]string{}
				v.CoverageGaps = append(v.CoverageGaps, "role_labels_invalid:"+run.ID)
			}
			var configRow model.TeamExecutionSnapshot
			e := s.DB.WithContext(ctx).Table("team_capture_execution_snapshots").Where("capture_id = ? AND id = ? AND user_id = ? AND team_id = ?", cut.ID, run.ConfigSnapshotID, p.UserID, run.TeamID).Take(&configRow).Error
			if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
				return nil, e
			}
			var config model.TeamExecutionConfig
			if e == nil && configRow.Digest == run.ConfigSnapshotDigest && TeamBytesDigest([]byte(configRow.ConfigJSON)) == configRow.Digest && common.Unmarshal([]byte(configRow.ConfigJSON), &config) == nil {
				for _, r := range config.Roles {
					if names[r.RoleKey] == "" {
						names[r.RoleKey] = r.DefaultName
					}
				}
			} else {
				v.CoverageGaps = append(v.CoverageGaps, "frozen_role_configuration_missing:"+run.ID)
			}
			namesCache[run.ID] = names
		}
		key := [2]string{task.RunID, task.RoleKey}
		index, found := roleIndexes[key]
		if !found {
			counts, active, e := s.capturedRoleCounts(ctx, *p, cut.ID, task.RunID, task.RoleKey)
			if e != nil {
				return nil, e
			}
			state := "assigned"
			if active {
				state = "active"
			}
			name := namesCache[task.RunID][task.RoleKey]
			if name == "" {
				name = task.RoleKey
			}
			index = len(v.Roles)
			roleIndexes[key] = index
			v.Roles = append(v.Roles, dto.TeamDashboardRole{RunID: task.RunID, RoleKey: task.RoleKey, DisplayName: name, State: state, Counts: counts, CurrentTasksScope: "page", CurrentTaskIDs: []string{}, Tasks: []dto.TeamDashboardTask{}})
		}
		item, gaps, e := s.capturedTaskSummary(ctx, *p, *cut, task)
		if e != nil {
			return nil, e
		}
		v.CoverageGaps = append(v.CoverageGaps, gaps...)
		role := &v.Roles[index]
		role.Tasks = append(role.Tasks, item)
		if task.PlanVersion == run.Version && task.State != "succeeded" && task.State != "failed" && task.State != "canceled" && task.State != "skipped" {
			role.CurrentTaskIDs = append(role.CurrentTaskIDs, task.ID)
			role.State = "active"
		}
	}
	if more {
		v.NextCursor = writeTeamDashboardCursor(cursor)
	}
	return v, nil
}
