package service

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamPatrolActivityPolicy = "team-patrol-low-activity/v1"
const TeamPatrolActivityMinimum = 10
const TeamPatrolActivityWindowSeconds int64 = 3600

// A restart or capture failure cannot prove the preceding hour was idle.
// Ten persisted identities still prove activity without waiting for warm-up.
var teamPatrolActivityCoverageStart = func() *atomic.Int64 {
	v := &atomic.Int64{}
	v.Store(time.Now().Unix())
	return v
}()

// The caller supplies the server-owned original request identity after auth
// and protocol validation. Conflicts never refresh AcceptedAt, including a
// retry arriving after the original window. Provider fallback is not an event.
func RecordTeamBusinessActivity(ctx context.Context, db *gorm.DB, userID int, requestID string, now int64) error {
	if db == nil || userID <= 0 || requestID == "" || len(requestID) > 256 || now <= 0 {
		return errors.New("business activity requires authenticated request identity")
	}
	row := model.TeamPatrolActivity{UserID: userID, RequestDigest: TeamBytesDigest([]byte(requestID)), AcceptedAt: now}
	return db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error
}

// Capture is best-effort observation, never an admission gate on ordinary work.
// Only trusted role metadata can classify patrol traffic; arbitrary client
// labels do not make a request count or change another account's activity.
func CaptureTeamBusinessActivity(ctx context.Context, db *gorm.DB, userID int, requestID string, maintenance bool) error {
	if maintenance {
		return nil
	}
	if role := TeamRoleRelayFromContext(ctx); role != nil {
		if role.Authorization == nil {
			return errors.New("activity role authorization missing")
		}
		a := role.Authorization
		if a.Owner.UserID != userID {
			return errors.New("activity owner mismatch")
		}
		if a.FlowCheckID != "" || teamAutomaticPatrolTask(a.Task) {
			return nil
		}
	}
	// Keep a telemetry/database stall from becoming an unbounded model delay.
	bounded, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err := RecordTeamBusinessActivity(bounded, db, userID, requestID, time.Now().Unix())
	if err != nil {
		teamPatrolActivityCoverageStart.Store(time.Now().Unix())
	}
	return err
}

func teamAutomaticPatrolTask(task model.TeamTask) bool {
	return task.Purpose == teamGoalPatrolTask || task.Purpose == teamFlowAssistantPurpose
}

// A bounded threshold query; 10 means "at least 10", never an exact traffic
// total. Missing migration/unreadable data is unknown, not an invented zero.
func ReadTeamPatrolActivity(db *gorm.DB, userID int, now int64) dto.TeamPatrolActivityStatus {
	out := dto.TeamPatrolActivityStatus{Policy: TeamPatrolActivityPolicy, WindowStart: now - TeamPatrolActivityWindowSeconds,
		WindowEnd: now, Minimum: TeamPatrolActivityMinimum, State: "activity_unknown"}
	if db == nil || userID <= 0 || now <= 0 {
		return out
	}
	var rows []model.TeamPatrolActivity
	if err := db.Select("accepted_at").Where("user_id = ? AND accepted_at > ? AND accepted_at <= ?", userID, out.WindowStart, now).
		Order("accepted_at DESC").Limit(TeamPatrolActivityMinimum).Find(&rows).Error; err != nil {
		return out
	}
	count := len(rows)
	out.ObservedRequests = &count
	out.CountCapped = count == TeamPatrolActivityMinimum
	out.WindowComplete = teamPatrolActivityCoverageStart.Load() <= out.WindowStart
	out.AllowModelReview = out.CountCapped
	if out.AllowModelReview {
		out.State = "active"
	} else if out.WindowComplete {
		out.State = "idle_skipped"
	}
	return out
}

func requireTeamPatrolActivity(db *gorm.DB, userID int, now int64) error {
	state := ReadTeamPatrolActivity(db, userID, now)
	if state.AllowModelReview {
		return nil
	}
	return teamProtocolError("team_patrol_"+state.State, 409, "automatic review skipped by hourly business activity policy")
}
