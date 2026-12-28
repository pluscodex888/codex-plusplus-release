package service

import (
	"context"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type TeamLoopDashboardFinding struct {
	ID              string   `json:"id"`
	ParentStage     string   `json:"parent_stage"`
	Node            string   `json:"node"`
	Code            string   `json:"code"`
	State           string   `json:"state"`
	FirstDetectedAt int64    `json:"first_detected_at"`
	LastDetectedAt  int64    `json:"last_detected_at"`
	EvidenceRefs    []string `json:"evidence_refs"`
}
type TeamLoopDashboardWorkflow struct {
	WorkflowID     string                     `json:"workflow_id"`
	WorkflowKey    string                     `json:"workflow_key"`
	Status         string                     `json:"status"`
	LastCheckedAt  int64                      `json:"last_checked_at"`
	NextDueAt      int64                      `json:"next_due_at"`
	LastDueAt      int64                      `json:"last_due_at"`
	DelaySeconds   int64                      `json:"delay_seconds"`
	LastError      string                     `json:"last_error,omitempty"`
	EvidenceStatus string                     `json:"evidence_status"`
	Findings       []TeamLoopDashboardFinding `json:"findings"`
	MoreFindings   bool                       `json:"more_findings"`
}
type TeamLoopDashboard struct {
	ProjectID          string                      `json:"project_id"`
	ObservedAt         int64                       `json:"observed_at"`
	Workflows          []TeamLoopDashboardWorkflow `json:"workflows"`
	NextCursor         string                      `json:"next_cursor"`
	ExecutionAuthority bool                        `json:"execution_authority"`
}

func (s TeamLoopObservationService) Dashboard(ctx context.Context, userID int, projectID, cursor string, now int64) (TeamLoopDashboard, error) {
	result := TeamLoopDashboard{ProjectID: projectID, ObservedAt: now, Workflows: []TeamLoopDashboardWorkflow{}}
	p, err := (TeamDashboardService{DB: s.DB}).project(ctx, userID, projectID)
	if err != nil {
		return result, err
	}
	if now <= 0 || cursor != "" && !validTeamIdentifier(cursor) {
		return result, teamProtocolError("team_loop_cursor_invalid", 400, "invalid workflow cursor")
	}
	var workflows []model.TeamLoopWorkflow
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND id > ?", p.OwnerKey, p.ID, cursor).Order("id").Limit(21).Find(&workflows).Error; err != nil {
		return result, err
	}
	if len(workflows) > 20 {
		result.NextCursor = workflows[19].ID
		workflows = workflows[:20]
	}
	for _, w := range workflows {
		status, e := s.Status(ctx, userID, p.ID, w.WorkflowKey, now)
		if e != nil {
			return result, e
		}
		row := TeamLoopDashboardWorkflow{WorkflowID: w.ID, WorkflowKey: w.WorkflowKey, Status: status.Status, LastCheckedAt: status.LastCheckedAt, NextDueAt: status.NextDueAt, LastError: status.LastError, EvidenceStatus: "reported_git_references_not_independently_verified", Findings: []TeamLoopDashboardFinding{}, MoreFindings: status.MoreFindings}
		if status.ObservationDueAt > 0 && status.ObservationDueAt < row.NextDueAt {
			row.NextDueAt = status.ObservationDueAt
		}
		if status.LastReceipt != nil {
			row.LastDueAt = status.LastReceipt.DueAt
			row.DelaySeconds = status.LastReceipt.DelaySeconds
		}
		for _, record := range status.Findings {
			var f TeamLoopFinding
			if e = common.Unmarshal([]byte(record.FindingJSON), &f); e != nil {
				return result, e
			}
			if f.ID != record.ID || f.AuthorityEffect != "none" {
				return result, teamProtocolError("team_loop_finding_invalid", 409, "workflow finding integrity mismatch")
			}
			row.Findings = append(row.Findings, TeamLoopDashboardFinding{ID: f.ID, ParentStage: f.ParentStage, Node: f.Node, Code: f.Code, State: record.State, FirstDetectedAt: record.FirstDetectedAt, LastDetectedAt: record.LastDetectedAt, EvidenceRefs: f.EvidenceRefs})
		}
		result.Workflows = append(result.Workflows, row)
	}
	return result, nil
}
