package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// RFC 8785 JCS + SHA256 of the client object after removing only
// metadata.aiopentool_team (and an emptied metadata object), before server
// instructions/store/task-budget injection. No original body is persisted here.
const TeamRoleClientCanonicalVersion = "team-role-client-request/v1"

const teamBudgetRejectionEvent = "task.budget_request_rejected"

type teamBudgetRejectedRequest struct {
	Schema                  string `json:"schema"`
	RejectedRequestKey      string `json:"rejected_request_key"`
	ClientCanonicalVersion  string `json:"client_canonical_version"`
	ClientCanonicalDigest   string `json:"client_canonical_digest"`
	AuthorizedRequestDigest string `json:"authorized_request_digest"`
	OwnerKey                string `json:"owner_key"`
	RunID                   string `json:"run_id"`
	TaskID                  string `json:"task_id"`
	GrantID                 string `json:"grant_id"`
	SessionID               string `json:"session_id"`
	ClientInstanceID        string `json:"client_instance_id"`
	WorkspaceID             string `json:"workspace_id"`
	WorkspaceEpoch          string `json:"workspace_epoch"`
	RunVersion              int64  `json:"run_version"`
	WorkerEpoch             int64  `json:"worker_epoch"`
	TaskRevision            int64  `json:"task_revision"`
	BundleDigest            string `json:"bundle_digest"`
	CapabilitiesDigest      string `json:"capabilities_digest"`
	ContextReceiptID        string `json:"context_receipt_id"`
	RejectedStepState       string `json:"rejected_step_state"`
	Authorization           string `json:"authorization"`
}

func teamBudgetRejectedRequestFact(a *TeamRoleRelayAuthorization, run model.TeamRun, task model.TeamTask, authorizedDigest string) teamBudgetRejectedRequest {
	return teamBudgetRejectedRequest{
		Schema: "team-role-budget-rejection/v1", RejectedRequestKey: a.Metadata.ModelStepIdempotencyKey,
		ClientCanonicalVersion: TeamRoleClientCanonicalVersion, ClientCanonicalDigest: a.clientCanonicalDigest,
		AuthorizedRequestDigest: authorizedDigest, OwnerKey: run.OwnerKey, RunID: run.ID, TaskID: task.ID,
		GrantID: a.Metadata.GrantID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID,
		WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version,
		WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, BundleDigest: a.Bundle.Digest,
		CapabilitiesDigest: run.CapabilitiesDigest, ContextReceiptID: run.InputSnapshotID,
		RejectedStepState: "not_created", Authorization: "none",
	}
}

// The caller holds the authenticated run lock and has already checked both
// the exact key and all unresolved steps. Events are scoped by run; no JSON
// database operators or coordinator transition records are involved.
func checkTeamBudgetRejectedRequest(tx *gorm.DB, a *TeamRoleRelayAuthorization, run model.TeamRun, task model.TeamTask, authorizedDigest string) (bool, error) {
	if run.ID != a.Metadata.RunID || task.ID != a.Metadata.TaskID || run.SessionID != a.Run.SessionID || run.ClientInstanceID != a.Run.ClientInstanceID || run.WorkspaceID != a.Run.WorkspaceID || run.WorkspaceEpoch != a.Run.WorkspaceEpoch || run.CapabilitiesDigest != a.Run.CapabilitiesDigest || task.Version != a.Task.Version {
		return false, teamProtocolError("team_rejected_request_conflict", 409, "request scope changed before reservation")
	}
	var events []model.TeamRunEvent
	if err := tx.Select("payload").Where("run_id = ? AND kind = ?", run.ID, teamBudgetRejectionEvent).Find(&events).Error; err != nil {
		return false, err
	}
	expected := teamBudgetRejectedRequestFact(a, run, task, authorizedDigest)
	for _, event := range events {
		var saved struct {
			Request teamBudgetRejectedRequest `json:"request"`
		}
		if err := common.Unmarshal([]byte(event.Payload), &saved); err != nil {
			return false, err
		}
		if saved.Request.RejectedRequestKey != expected.RejectedRequestKey {
			continue
		}
		if !teamSHA256Digest(a.clientCanonicalDigest) || saved.Request != expected {
			return false, teamProtocolError("team_rejected_request_conflict", 409, "rejected request identity or evidence changed; recovery remains deferred")
		}
		return true, nil
	}
	return false, nil
}

// This event proves only that this request had no step at the locked denial.
// It never authorizes another request, changes budgets or creates a model step.
func recordTeamBudgetRejectedRequest(tx *gorm.DB, a *TeamRoleRelayAuthorization, run *model.TeamRun, task model.TeamTask, authorizedDigest string, now int64) error {
	if !teamSHA256Digest(a.clientCanonicalDigest) {
		return teamProtocolError("team_rejected_request_evidence_missing", 409, "original client request evidence is missing; recovery remains deferred")
	}
	fingerprint := teamTaskBudgetFingerprint(*run, task)
	var wait model.TeamWaitRecord
	if err := tx.Where("run_id = ? AND kind = ? AND source_id = ?", run.ID, teamTaskBudgetWait, fingerprint).First(&wait).Error; err != nil {
		return err
	}
	return appendTeamRunEvent(tx, run, teamBudgetRejectionEvent, map[string]any{
		"request": teamBudgetRejectedRequestFact(a, *run, task, authorizedDigest),
		"wait_id": wait.ID, "failure_fingerprint": fingerprint, "budget_event_id": wait.SourceEventID,
		"first_rejected_at": now, "http_status": 409, "code": "team_budget_exhausted",
		"state": "deferred", "reason": "requires_budget_decision", "responsible_role": model.TeamRoleAssistant,
	})
}
