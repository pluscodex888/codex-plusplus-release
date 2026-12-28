package service

import (
	"context"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamVisualRevocationTask = "team_visual_revocation_recovery"

// Uses the existing leased master worker for durable grant/ledger cleanup.
// It is independent of feature flags: disabling new execution must not erase
// prior withdrawal or strand its unsent reservations.
func RegisterTeamVisualRevocationMaintenance() {
	RegisterSystemTaskHandler(teamVisualRevocationHandler{})
}

type teamVisualRevocationHandler struct{}
type teamVisualRevocationRecovery struct {
	AfterGrantID     string   `json:"after_grant_id"`
	Scanned          int      `json:"scanned"`
	Revoked          int      `json:"revoked"`
	DeferredGrantIDs []string `json:"deferred_grant_ids,omitempty"`
}

func (teamVisualRevocationHandler) Type() string            { return teamVisualRevocationTask }
func (teamVisualRevocationHandler) Enabled() bool           { return true }
func (teamVisualRevocationHandler) Interval() time.Duration { return 15 * time.Second }
func (teamVisualRevocationHandler) NewPayload() any         { return &teamVisualRevocationRecovery{} }
func (teamVisualRevocationHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if latest != nil && now.Unix()-latest.UpdatedAt < 15 {
		return nil, false
	}
	payload := teamVisualRevocationRecovery{}
	if latest != nil && latest.Result != "" && common.Unmarshal([]byte(latest.Result), &payload) != nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var row model.TeamGrant
	result := model.DB.WithContext(ctx).Select("id").Where("visual_binding_digest <> ? AND (state = ? OR (visual_revoke_decision_id <> ? AND visual_revoke_closed_at = 0))", "", "active", "").Limit(1).Find(&row)
	if result.Error != nil {
		common.SysError("team visual withdrawal recovery probe deferred: " + result.Error.Error())
		return nil, false
	}
	return teamVisualRevocationRecovery{AfterGrantID: payload.AfterGrantID}, row.ID != ""
}

func runTeamVisualRevocationRecovery(ctx context.Context, db *gorm.DB, after string) (teamVisualRevocationRecovery, error) {
	result := teamVisualRevocationRecovery{AfterGrantID: after}
	var grants []model.TeamGrant
	if err := db.WithContext(ctx).Select("id,visual_binding_digest").Where("id > ? AND visual_binding_digest <> ? AND (state = ? OR (visual_revoke_decision_id <> ? AND visual_revoke_closed_at = 0))", after, "", "active", "").Order("id").Limit(128).Find(&grants).Error; err != nil {
		return result, err
	}
	var firstErr error
	for _, grant := range grants {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if grant.VisualBindingDigest != "" {
			revoked, err := reconcileTeamVisualGrant(ctx, db, grant.ID)
			if err != nil {
				result.DeferredGrantIDs = append(result.DeferredGrantIDs, grant.ID)
				if firstErr == nil {
					firstErr = fmt.Errorf("visual grant %s deferred: %w", grant.ID, err)
				}
			} else if revoked {
				result.Revoked++
			}
		}
		result.Scanned++
		result.AfterGrantID = grant.ID
	}
	if len(grants) < 128 {
		result.AfterGrantID = ""
	}
	return result, firstErr
}

func (teamVisualRevocationHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	payload := teamVisualRevocationRecovery{}
	err := common.Unmarshal([]byte(task.Payload), &payload)
	result := teamVisualRevocationRecovery{AfterGrantID: payload.AfterGrantID}
	if err == nil {
		work, cancel := context.WithTimeout(ctx, 4*time.Second)
		result, err = runTeamVisualRevocationRecovery(work, model.DB, payload.AfterGrantID)
		cancel()
	}
	status, message := model.SystemTaskStatusSucceeded, ""
	if err != nil {
		status, message = model.SystemTaskStatusFailed, "team_visual_revocation_recovery_deferred"
		common.SysError(message + ": " + err.Error())
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
	defer cancel()
	if finishErr := model.FinishSystemTaskWithContext(finish, task.TaskID, runnerID, status, result, message); finishErr != nil {
		common.SysError("team visual withdrawal recovery result deferred: " + finishErr.Error())
	}
}
