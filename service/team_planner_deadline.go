package service

import (
	"context"
	"encoding/json"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// The root window includes preparation and queueing. Each claimed attempt has
// its own execution window including authentication, routing and the upstream.
// These values are frozen only for new requests; missing policy is legacy.
type teamPlannerDeadlinePolicy struct {
	Schema                string `json:"schema"`
	RootAttemptID         string `json:"root_attempt_id"`
	HardDeadlineAt        int64  `json:"hard_deadline_at"`
	AttemptTimeoutSeconds int64  `json:"attempt_timeout_seconds"`
}

const teamPlannerDeadlineSchema = "team-planner-deadline/v1"
const teamPlannerDeadlineSchemaV2 = "team-planner-deadline/v2"

func (p teamPlannerDeadlinePolicy) rootWindowSeconds() int64 {
	if p.Schema == teamPlannerDeadlineSchemaV2 {
		return 360
	}
	return 240
}

// Select only while preparing a new request. Persisted requests and repairs
// retain their original policy, even after a restart or server upgrade.
func newTeamPlannerDeadline(modelName, effort, rootID string, now int64) teamPlannerDeadlinePolicy {
	p := teamPlannerDeadlinePolicy{Schema: teamPlannerDeadlineSchema, RootAttemptID: rootID, AttemptTimeoutSeconds: 120}
	if modelName == "glm-5.3-flash" && effort == "high" {
		p.Schema, p.AttemptTimeoutSeconds = teamPlannerDeadlineSchemaV2, 180
	}
	p.HardDeadlineAt = now + p.rootWindowSeconds()
	return p
}

func (s TeamPlannerService) plannerNow() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func teamPlannerRequestDeadline(raw model.TeamDocument) (*teamPlannerDeadlinePolicy, error) {
	invalid := teamProtocolError("team_planner_deadline_invalid", 409, "frozen planner timing is invalid")
	var request struct {
		Model           string
		Reasoning       struct{ Effort string }
		MaxOutputTokens int `json:"max_output_tokens"`
		Input           []struct{ Role, Content string }
	}
	var view map[string]json.RawMessage
	if common.Unmarshal([]byte(raw), &request) != nil || len(request.Input) != 1 || request.Input[0].Role != "user" || common.Unmarshal([]byte(request.Input[0].Content), &view) != nil {
		return nil, invalid
	}
	rawPolicy, present := view["planner_deadline"]
	if !present {
		return nil, nil
	}
	var policy teamPlannerDeadlinePolicy
	if common.DecodeJsonStrict(rawPolicy, &policy) != nil || policy.RootAttemptID == "" || policy.HardDeadlineAt <= 0 || policy.HardDeadlineAt > 9007199254740991 {
		return nil, invalid
	}
	switch policy.Schema {
	case teamPlannerDeadlineSchema:
		if policy.AttemptTimeoutSeconds != 120 {
			return nil, invalid
		}
	case teamPlannerDeadlineSchemaV2:
		if policy.AttemptTimeoutSeconds != 180 || request.Model != "glm-5.3-flash" || request.Reasoning.Effort != "high" || request.MaxOutputTokens != TeamPlannerMaxOutputTokens {
			return nil, invalid
		}
	default:
		return nil, invalid
	}
	return &policy, nil
}

// Always read the authoritative request and its shared step digest. Neither
// caller timestamps nor a model's returned fields can supply execution rights.
func loadTeamPlannerDeadline(tx *gorm.DB, identity model.TeamPlannerAttempt) (model.TeamPlannerAttempt, *teamPlannerDeadlinePolicy, error) {
	invalid := teamProtocolError("team_planner_deadline_invalid", 409, "frozen planner timing or identity changed")
	var saved model.TeamPlannerAttempt
	if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", identity.ID, identity.RunID, identity.OwnerKey).First(&saved).Error; err != nil {
		return saved, nil, err
	}
	var step model.TeamModelStep
	if err := tx.Where("id = ? AND run_id = ?", saved.ID, saved.RunID).First(&step).Error; err != nil {
		return saved, nil, err
	}
	digest, err := TeamJSONDigest([]byte(saved.RequestJSON))
	if err != nil || digest != saved.RequestDigest || step.RequestDigest != digest || step.RequestJSON != saved.RequestJSON || identity.RequestDigest != digest || identity.RequestJSON != saved.RequestJSON || identity.RunVersion != saved.RunVersion || identity.WorkerEpoch != saved.WorkerEpoch || identity.InputSnapshotID != saved.InputSnapshotID {
		return saved, nil, invalid
	}
	policy, err := teamPlannerRequestDeadline(saved.RequestJSON)
	if err == nil && policy == nil && (saved.AttemptStartedAt != 0 || saved.AttemptDeadlineAt != 0) {
		return saved, nil, invalid
	}
	if err != nil || policy == nil {
		return saved, policy, err
	}
	root := saved
	recovered := saved.ParentAttemptID != "" && policy.RootAttemptID == saved.ID
	if recovered {
		if err := verifyTeamPlannerRecoveredDeadline(tx, saved, *policy); err != nil {
			return saved, nil, err
		}
	} else if saved.ParentAttemptID != "" {
		if saved.RepairGeneration != 1 || saved.ParentAttemptID != policy.RootAttemptID {
			return saved, nil, invalid
		}
		root = model.TeamPlannerAttempt{}
		if err := tx.Where("id = ? AND run_id = ? AND owner_key = ?", policy.RootAttemptID, saved.RunID, saved.OwnerKey).First(&root).Error; err != nil {
			return saved, nil, err
		}
		if root.ParentAttemptID != "" || root.RepairGeneration != 0 {
			return saved, nil, invalid
		}
		rootSaved, rootPolicy, err := loadTeamPlannerDeadline(tx, root)
		if err != nil || rootPolicy == nil || *rootPolicy != *policy || rootSaved.ParentAttemptID != "" || rootSaved.RunVersion != saved.RunVersion || rootSaved.WorkerEpoch != saved.WorkerEpoch || rootSaved.InputSnapshotID != saved.InputSnapshotID {
			return saved, nil, invalid
		}
	}
	if root.ID != policy.RootAttemptID || !recovered && (root.ParentAttemptID != "" || root.RepairGeneration != 0) || root.CreatedAt <= 0 || policy.HardDeadlineAt != root.CreatedAt+policy.rootWindowSeconds() {
		return saved, nil, invalid
	}
	// The original request and birth deadline above remain immutable. Only a
	// separately signed, server-recorded once-only pre-claim window may extend
	// this exact ingress child; normal and historical planners are unchanged.
	window, err := readPreparedIngressWindow(tx, saved, *policy)
	if err != nil {
		return saved, nil, err
	}
	if window != nil {
		policy.HardDeadlineAt = window.Authorization.ExpiresAt
	}
	if saved.AttemptStartedAt == 0 {
		if saved.AttemptDeadlineAt != 0 {
			return saved, nil, invalid
		}
	} else if saved.AttemptStartedAt < saved.CreatedAt || saved.AttemptDeadlineAt != saved.AttemptStartedAt+policy.AttemptTimeoutSeconds || saved.AttemptDeadlineAt > policy.HardDeadlineAt {
		return saved, nil, invalid
	}
	return saved, policy, nil
}

func teamPlannerDeadlineReason(attempt model.TeamPlannerAttempt, policy *teamPlannerDeadlinePolicy, now int64, fullWindow bool) string {
	if policy == nil {
		return ""
	}
	if now < policy.HardDeadlineAt-policy.rootWindowSeconds() || now < attempt.AttemptStartedAt {
		return "execution_clock_regressed"
	}
	if now >= policy.HardDeadlineAt {
		return "root_deadline_expired"
	}
	if attempt.AttemptDeadlineAt != 0 && now >= attempt.AttemptDeadlineAt {
		return "attempt_deadline_expired"
	}
	if fullWindow && policy.HardDeadlineAt-now < policy.AttemptTimeoutSeconds {
		return "insufficient_attempt_window"
	}
	return ""
}

func stopTeamPlannerDeadline(tx *gorm.DB, run *model.TeamRun, attempt model.TeamPlannerAttempt, reason string, now int64) error {
	if run.Version != attempt.RunVersion || run.WorkerEpoch != attempt.WorkerEpoch || (run.State != "planning" && run.State != "paused") {
		return nil
	}
	const next = "assistant_review_planner_deadline"
	if run.State == "paused" {
		owned, err := teamPlannerOwnsPausedRun(tx, *run, attempt)
		if err != nil || !owned {
			return err
		}
		if run.NextAction == next {
			return recordTeamPlannerDeadlineWait(tx, *run, attempt, now)
		}
	}
	run.State, run.NextAction, run.NextCheckAt, run.UpdatedAt = "paused", next, 0, now
	if err := tx.Save(run).Error; err != nil {
		return err
	}
	if err := appendTeamRunEvent(tx, run, "planner.deadline_exhausted", map[string]any{
		"attempt_id": attempt.ID, "reason": reason, "coordinator": model.TeamRoleAssistant,
		"observed_at": now,
		"next_action": next, "recovery": "reconcile_original_attempt_and_request_a_new_authorized_turn; never_replay_unknown",
	}); err != nil {
		return err
	}
	return recordTeamPlannerDeadlineWait(tx, *run, attempt, now)
}

// Commit the stop fact before returning the deadline error. Returning it from
// inside the transaction would roll back the assistant-owned recovery state.
func (s TeamPlannerService) withPlannerDeadline(ctx context.Context, identity model.TeamPlannerAttempt, fullWindow bool, action func(*gorm.DB, *model.TeamRun, model.TeamPlannerAttempt, *teamPlannerDeadlinePolicy, int64) error) error {
	var deadlineErr error
	err := s.withPlannerAuthorization(ctx, identity.RunID, identity.OwnerKey, func(tx *gorm.DB, run *model.TeamRun) error {
		saved, policy, err := loadTeamPlannerDeadline(tx, identity)
		if err != nil {
			return err
		}
		if saved.ParentAttemptID != "" {
			ingress, err := readTeamPlannerIngressRepair(tx, saved.RunID, saved.ID)
			if err != nil {
				return err
			}
			if ingress != nil {
				return teamProtocolError("team_planner_claim_lost", 409, "sent ingress-rejected correction was superseded; follow its committed successor")
			}
			successor, err := readTeamPlannerUnsentRepair(tx, saved.RunID, saved.ID)
			if err != nil {
				return err
			}
			if successor != nil {
				return teamProtocolError("team_planner_claim_lost", 409, "unsent planner correction was superseded; follow its committed successor")
			}
			precreate, err := readTeamPlannerPreCreateRepair(tx, saved.RunID, saved.ID)
			if err != nil {
				return err
			}
			if precreate != nil {
				return teamProtocolError("team_planner_claim_lost", 409, "reconciled planner correction was superseded; follow its committed successor")
			}
		}
		now := s.plannerNow().Unix()
		if reason := teamPlannerDeadlineReason(saved, policy, now, fullWindow && saved.AttemptStartedAt == 0); reason != "" {
			deadlineErr = teamProtocolError("team_planner_deadline_exhausted", 409, "planner deadline exhausted; assistant must reconcile the original attempt before a new authorized turn")
			return stopTeamPlannerDeadline(tx, run, saved, reason, now)
		}
		return action(tx, run, saved, policy, now)
	})
	if err != nil {
		return err
	}
	if deadlineErr != nil {
		notifyTeamStoppedWorkstreams(s.DB, identity.RunID)
	}
	return deadlineErr
}

// ExecutionDeadlines reads fresh database facts. Zero values mean the legacy
// worker retains its original shared timeout. It never starts or extends work.
func (s TeamPlannerService) ExecutionDeadlines(ctx context.Context, identity model.TeamPlannerAttempt) (time.Time, time.Time, error) {
	var root, attempt time.Time
	err := s.withPlannerDeadline(ctx, identity, false, func(_ *gorm.DB, _ *model.TeamRun, saved model.TeamPlannerAttempt, policy *teamPlannerDeadlinePolicy, _ int64) error {
		if policy != nil {
			if saved.AttemptDeadlineAt == 0 {
				return teamProtocolError("team_planner_claim_lost", 409, "planner execution window has not been claimed")
			}
			root, attempt = time.Unix(policy.HardDeadlineAt, 0), time.Unix(saved.AttemptDeadlineAt, 0)
		}
		return nil
	})
	return root, attempt, err
}
