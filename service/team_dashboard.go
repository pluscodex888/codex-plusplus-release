package service

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamDashboardSchema = "team-project-progress/v1"
const TeamDashboardDocumentBodyLimit = 1 << 20
const teamDashboardCaptureLimit = 5000

type TeamDashboardService struct {
	DB                 *gorm.DB
	Now                func() time.Time
	RepositoryRegistry *TeamProjectRepositoryRegistry
	// Controlled object storage only; callers never select filesystem paths.
	ReadContent func(context.Context, model.TeamProjectDocumentVersion) ([]byte, error)
}

type TeamDashboardQuery struct {
	Cursor      string
	Limit       int
	DataVersion string
	TaskID      string
	Kind        string
}

type teamDashboardCursor struct {
	DocumentsCursor string `json:"documents_cursor,omitempty"`
	DocumentsDone   bool   `json:"documents_done,omitempty"`
	Scope           string `json:"scope"`
	Version         string `json:"version"`
	After           string `json:"after"`
	Offset          int    `json:"offset"`
	Sequence        int64  `json:"sequence"`
}

func (s TeamDashboardService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}

func (s TeamDashboardService) readSnapshot(ctx context.Context, read func(TeamDashboardService) error) error {
	if s.DB == nil {
		return errors.New("dashboard database unavailable")
	}
	var opts *sql.TxOptions
	if s.DB.Dialector.Name() != "sqlite" {
		opts = &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}
	}
	return s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { reader := s; reader.DB = tx; return read(reader) }, opts)
}

func teamDashboardLimit(limit int) (int, error) {
	if limit == 0 {
		return 20, nil
	}
	if limit < 1 || limit > 100 {
		return 0, teamProtocolError("team_dashboard_page_invalid", 400, "limit must be between 1 and 100")
	}
	return limit, nil
}

func readTeamDashboardCursor(raw, scope, version string) (teamDashboardCursor, error) {
	c := teamDashboardCursor{Scope: scope, Version: version}
	if raw == "" {
		return c, nil
	}
	if len(raw) > 2048 {
		return c, teamProtocolError("team_dashboard_cursor_invalid", 400, "invalid dashboard cursor")
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || common.Unmarshal(b, &c) != nil || c.Scope != scope || c.Version != version || c.Offset < 0 || c.Offset > teamDashboardCaptureLimit || c.Sequence < 0 || len(c.After) > 128 {
		return c, teamProtocolError("team_dashboard_cursor_invalid", 409, "cursor does not belong to this project and data version")
	}
	return c, nil
}

func writeTeamDashboardCursor(c teamDashboardCursor) *string {
	b, err := common.Marshal(c)
	if err != nil {
		return nil
	}
	v := base64.RawURLEncoding.EncodeToString(b)
	return &v
}

func teamDashboardString(v string) *string {
	if v == "" {
		return nil
	}
	return &v
}

func teamDashboardTime(v int64) *int64 {
	if v <= 0 {
		return nil
	}
	return &v
}

func (s TeamDashboardService) project(ctx context.Context, userID int, projectID string) (*model.TeamProject, error) {
	if s.DB == nil {
		return nil, errors.New("dashboard database unavailable")
	}
	if userID <= 0 || !validTeamIdentifier(projectID) {
		return nil, model.ErrTeamNotFound
	}
	var p model.TeamProject
	err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", projectID, userID).First(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, model.ErrTeamNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.OwnerKey != teamScopeKey(userID, p.AnswerUserID) {
		return nil, model.ErrTeamNotFound
	}
	return &p, nil
}

func teamDashboardRemote(raw string) string {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return ""
	}
	u, err := url.Parse(raw)
	if err == nil && u.Host != "" && (u.Scheme == "https" || u.Scheme == "http" || u.Scheme == "ssh") {
		u.User, u.RawQuery, u.Fragment = nil, "", ""
		return u.String()
	}
	// SCP-style Git remotes have no password/query; expose only host:path.
	if at := strings.Index(raw, "@"); at >= 0 {
		raw = raw[at+1:]
	}
	if colon := strings.Index(raw, ":"); colon > 0 && !strings.ContainsAny(raw, "?# \\") && strings.Contains(raw[:colon], ".") {
		return raw
	}
	return ""
}

func (s TeamDashboardService) repository(ctx context.Context, p model.TeamProject, bindingID string) (*dto.TeamDashboardRepository, string, error) {
	if bindingID == "" {
		return nil, "repository_not_bound", nil
	}
	var row model.TeamProjectRepositoryBinding
	err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", bindingID, p.OwnerKey, p.ID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, "repository_binding_missing", nil
	}
	if err != nil {
		return nil, "", err
	}
	view := &dto.TeamDashboardRepository{Revision: row.Revision, BindingID: row.ID, State: row.State, RepositoryID: row.RepositoryID, RemoteURL: teamDashboardRemote(row.NormalizedRemote), Branch: row.Branch, GitObjectFormat: row.GitObjectFormat, VerifiedCommit: teamDashboardString(row.VerifiedCommit), VerifiedAt: teamDashboardTime(row.VerifiedAt)}
	if row.AuthorizationRef == "" {
		return view, "repository_not_authorized", nil
	}
	if !row.Private || (row.State != "authorized" && row.State != "verified") || view.RemoteURL == "" {
		return view, "repository_not_verified", nil
	}
	return view, "", nil
}

func (s TeamDashboardService) latestSnapshot(ctx context.Context, p model.TeamProject, version string) (*model.TeamProjectProgressSnapshot, error) {
	q := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ?", p.OwnerKey, p.ID)
	if version != "" {
		q = q.Where("data_version = ?", version)
	}
	var row model.TeamProjectProgressSnapshot
	err := q.Order("captured_at DESC, id DESC").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &row, err
}

func teamDashboardArchive(row *model.TeamProjectProgressSnapshot) *dto.TeamDashboardArchive {
	if row == nil {
		return nil
	}
	state := row.ArchiveState
	if state == "" {
		state = "not_archived"
	}
	return &dto.TeamDashboardArchive{State: state, GitCommit: teamDashboardString(row.GitCommit), GitObjectFormat: row.GitObjectFormat, ManifestSHA256: teamDashboardString(row.ManifestSHA256), VerifiedAt: teamDashboardTime(row.VerifiedAt), ErrorCode: teamDashboardString(row.ArchiveErrorCode)}
}

func (s TeamDashboardService) Projects(ctx context.Context, userID int, q TeamDashboardQuery) (*dto.TeamDashboardProjectList, error) {
	return s.projects(ctx, userID, "", q)
}

// Runtime credentials pin both local and Answer account identities. Browser
// administration keeps its existing user-owned view; client selection cannot
// inherit projects from a prior external-account association.
func (s TeamDashboardService) ProjectsForOwner(ctx context.Context, owner TeamOwner, q TeamDashboardQuery) (*dto.TeamDashboardProjectList, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, model.ErrTeamNotFound
	}
	return s.projects(ctx, owner.UserID, teamScopeKey(owner.UserID, owner.AnswerUserID), q)
}

func (s TeamDashboardService) projects(ctx context.Context, userID int, ownerKey string, q TeamDashboardQuery) (*dto.TeamDashboardProjectList, error) {
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	if userID <= 0 {
		return nil, model.ErrTeamNotFound
	}
	scope := teamScopeKey("team-dashboard-projects", userID)
	if ownerKey != "" {
		scope = teamScopeKey("team-workspace-projects", ownerKey)
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, scope, "")
	if err != nil {
		return nil, err
	}
	var projects []model.TeamProject
	query := s.DB.WithContext(ctx).Where("user_id = ? AND id > ?", userID, cursor.After)
	if ownerKey != "" {
		query = query.Where("owner_key = ?", ownerKey)
	}
	if err = query.Order("id").Limit(limit + 1).Find(&projects).Error; err != nil {
		return nil, err
	}
	result := &dto.TeamDashboardProjectList{Items: []dto.TeamDashboardProject{}, ObservedAt: s.now()}
	if len(projects) > limit {
		projects = projects[:limit]
		cursor.After = projects[len(projects)-1].ID
		result.NextCursor = writeTeamDashboardCursor(cursor)
	}
	for _, p := range projects {
		if p.OwnerKey != teamScopeKey(userID, p.AnswerUserID) {
			return nil, teamProtocolError("team_dashboard_identity_invalid", 409, "project ownership needs reconciliation")
		}
		repository, reason, e := s.repository(ctx, p, p.RepositoryBindingID)
		if e != nil {
			return nil, e
		}
		if !p.AIEnabled {
			reason = "team_not_enabled"
		}
		item := dto.TeamDashboardProject{ProjectID: p.ID, ProjectName: p.DisplayName, TeamID: p.TeamID, TeamEnabled: p.AIEnabled, BoardAvailable: reason == "", UnavailableReason: teamDashboardString(reason), Repository: repository}
		if item.ProjectName == "" {
			item.ProjectName = p.ProjectKey
		}
		var team model.Team
		if e = s.DB.WithContext(ctx).Select("id, name").Where("id = ? AND user_id = ?", p.TeamID, userID).First(&team).Error; e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
			return nil, e
		}
		item.TeamName = team.Name
		if errors.Is(e, gorm.ErrRecordNotFound) {
			item.BoardAvailable = false
			item.UnavailableReason = teamDashboardString("team_configuration_missing")
		}
		snapshot, e := s.latestSnapshot(ctx, p, "")
		if e != nil {
			return nil, e
		}
		if snapshot != nil {
			item.LatestDataVersion = teamDashboardString(snapshot.DataVersion)
		}
		var progress struct{ At *int64 }
		if e = s.DB.WithContext(ctx).Model(&model.TeamRun{}).Select("MAX(last_business_acceptance_at) AS at").Where("project_id = ? AND owner_key = ? AND user_id = ?", p.ID, p.OwnerKey, userID).Scan(&progress).Error; e != nil {
			return nil, e
		}
		if progress.At != nil {
			item.LastBusinessProgressAt = teamDashboardTime(*progress.At)
		}
		if e = s.DB.WithContext(ctx).Model(&model.TeamTaskResultReviewEpisode{}).Where("owner_key = ? AND project_id = ? AND state NOT IN ?", p.OwnerKey, p.ID, []string{"completed", "resolved", "canceled"}).Count(&item.PendingReviewCount).Error; e != nil {
			return nil, e
		}
		result.Items = append(result.Items, item)
	}
	return result, nil
}
