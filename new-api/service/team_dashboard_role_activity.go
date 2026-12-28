package service

import (
	"context"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

type TeamRoleActivity struct {
	ID         string                    `json:"id"`
	TaskID     string                    `json:"task_id"`
	State      string                    `json:"state"`
	Summary    string                    `json:"summary"`
	NextAction string                    `json:"next_action"`
	Recipient  string                    `json:"recipient"`
	CreatedAt  int64                     `json:"created_at"`
	UpdatedAt  int64                     `json:"updated_at"`
	Files      []dto.TeamRoleDeliverable `json:"files"`
}
type TeamRoleActivityPage struct {
	ProjectID    string             `json:"project_id"`
	RunID        string             `json:"run_id"`
	RoleKey      string             `json:"role_key"`
	Kind         string             `json:"kind"`
	Source       string             `json:"source"`
	ObservedAt   int64              `json:"observed_at"`
	Items        []TeamRoleActivity `json:"items"`
	NextCursor   *string            `json:"next_cursor"`
	CoverageGaps []string           `json:"coverage_gaps"`
}

func teamRoleActivityText(text string) string {
	if len(text) > 4096 {
		text = text[:4096]
		for !utf8.ValidString(text) {
			text = text[:len(text)-1]
		}
		text += "…"
	}
	return text
}

// Live ledger projection is deliberately separate from immutable progress cuts.
// It never writes task state, triggers a model or substitutes for a Git receipt.
func (s TeamDashboardService) RoleActivity(ctx context.Context, userID int, projectID, runID, role string, q TeamDashboardQuery) (*TeamRoleActivityPage, error) {
	limit, err := teamDashboardLimit(q.Limit)
	if err != nil {
		return nil, err
	}
	if q.DataVersion != "" || q.TaskID != "" || len(role) == 0 || len(role) > 64 || strings.TrimSpace(role) != role {
		return nil, teamProtocolError("team_role_activity_query_invalid", 400, "role activity is a scoped live ledger")
	}
	if q.Kind == "" {
		q.Kind = "results"
	}
	if q.Kind != "results" && q.Kind != "problems" && q.Kind != "dispatches" && q.Kind != "dispatch_history" {
		return nil, teamProtocolError("team_role_activity_query_invalid", 400, "unknown activity kind")
	}
	p, err := s.project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	_, reason, err := s.repository(ctx, *p, p.RepositoryBindingID)
	if err != nil {
		return nil, err
	}
	if !p.AIEnabled || reason != "" {
		return nil, teamProtocolError("team_dashboard_unavailable", 409, "project team and repository binding are required")
	}
	var run model.TeamRun
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", runID, p.OwnerKey, p.ID, userID, p.AnswerUserID).First(&run).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	cursor, err := readTeamDashboardCursor(q.Cursor, teamScopeKey("role-activity/v1", p.OwnerKey, p.ID, run.ID, role, q.Kind), "live-role-activity/v1")
	if err != nil {
		return nil, err
	}
	out := &TeamRoleActivityPage{ProjectID: p.ID, RunID: run.ID, RoleKey: role, Kind: q.Kind, Source: "live_task_ledger", ObservedAt: s.now(), Items: []TeamRoleActivity{}, CoverageGaps: []string{}}
	tasks := s.DB.WithContext(ctx).Model(&model.TeamTask{}).Select("id").Where("run_id = ? AND role_key = ?", run.ID, role)
	query := s.DB.WithContext(ctx).Where("run_id = ? AND task_id IN (?)", run.ID, tasks).Order("created_at DESC,id DESC").Limit(limit + 1)
	if cursor.After != "" {
		query = query.Where("created_at < ? OR (created_at = ? AND id < ?)", cursor.Sequence, cursor.Sequence, cursor.After)
	}
	switch q.Kind {
	case "dispatch_history":
		// Read immutable transitions, not just the latest dispatch state. Never
		// serialize event payloads, which may contain internal request material.
		var rows []struct {
			ID        int64
			TaskID    string
			State     string
			CreatedAt int64
		}
		history := s.DB.WithContext(ctx).Table("team_dispatch_events AS event").
			Select("event.id, dispatch.task_id, event.state, event.created_at").
			Joins("JOIN team_dispatch_records AS dispatch ON dispatch.id = event.dispatch_id").
			Where("dispatch.run_id = ? AND dispatch.task_id IN (?) AND dispatch.owner_key = ? AND dispatch.user_id = ? AND dispatch.answer_user_id = ?", run.ID, tasks, p.OwnerKey, userID, p.AnswerUserID).
			Order("event.created_at DESC, event.id DESC").Limit(limit + 1)
		if cursor.After != "" {
			id, parseErr := strconv.ParseInt(cursor.After, 10, 64)
			if parseErr != nil || id < 1 {
				return nil, teamProtocolError("team_role_activity_query_invalid", 400, "invalid dispatch event cursor")
			}
			history = history.Where("event.created_at < ? OR (event.created_at = ? AND event.id < ?)", cursor.Sequence, cursor.Sequence, id)
		}
		if err = history.Scan(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out.Items = append(out.Items, TeamRoleActivity{ID: strconv.FormatInt(row.ID, 10), TaskID: row.TaskID, State: row.State, Recipient: role, CreatedAt: row.CreatedAt, UpdatedAt: row.CreatedAt, Files: []dto.TeamRoleDeliverable{}})
		}
	case "results":
		var rows []model.TeamRoleSubmission
		if err = query.Select("id,run_id,task_id,state,result_json,result_digest,created_at,updated_at").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			item := TeamRoleActivity{ID: row.ID, TaskID: row.TaskID, State: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Files: []dto.TeamRoleDeliverable{}}
			var result dto.TeamRoleResult
			digest, e := TeamJSONDigest([]byte(row.ResultJSON))
			if e != nil || digest != row.ResultDigest || common.DecodeJsonStrict([]byte(row.ResultJSON), &result) != nil || result.TaskID != row.TaskID || result.RoleKey != role {
				out.CoverageGaps = append(out.CoverageGaps, "result_body_unverified:"+row.ID)
			} else {
				item.Summary = teamRoleActivityText(result.Summary)
				item.Recipient = result.NextRecipient
				if len(result.Deliverables) > 32 {
					item.Files = result.Deliverables[:32]
					out.CoverageGaps = append(out.CoverageGaps, "file_list_truncated:"+row.ID)
				} else if result.Deliverables != nil {
					item.Files = result.Deliverables
				}
			}
			out.Items = append(out.Items, item)
		}
	case "problems":
		var rows []model.TeamGap
		if err = query.Select("id,task_id,state,missing_item,next_action,resolution_owner,created_at,updated_at").Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out.Items = append(out.Items, TeamRoleActivity{ID: row.ID, TaskID: row.TaskID, State: row.State, Summary: teamRoleActivityText(string(row.MissingItem)), NextAction: teamRoleActivityText(string(row.NextAction)), Recipient: row.ResolutionOwner, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Files: []dto.TeamRoleDeliverable{}})
		}
	case "dispatches":
		var rows []model.TeamDispatchRecord
		if err = query.Select("id,task_id,state,error_code,created_at,updated_at").Where("owner_key = ? AND user_id = ? AND answer_user_id = ?", p.OwnerKey, userID, p.AnswerUserID).Find(&rows).Error; err != nil {
			return nil, err
		}
		for _, row := range rows {
			out.Items = append(out.Items, TeamRoleActivity{ID: row.ID, TaskID: row.TaskID, State: row.State, Summary: row.ErrorCode, Recipient: role, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, Files: []dto.TeamRoleDeliverable{}})
		}
	}
	if len(out.Items) > limit {
		out.Items = out.Items[:limit]
		last := out.Items[len(out.Items)-1]
		cursor.After = last.ID
		cursor.Sequence = last.CreatedAt
		out.NextCursor = writeTeamDashboardCursor(cursor)
	}
	return out, nil
}
