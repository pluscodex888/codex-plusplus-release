package service

import (
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// teamStagnationSnapshot is a server observation. It is deliberately kept
// separate from plan/task state so a heartbeat, document write or patrol report
// cannot make a stalled task look active.
type teamStagnationSnapshot struct {
	LastVerifiedStepProgressAt int64
	LastBusinessAcceptanceAt   int64
	EpisodeKey                 string
	StagnationSeconds          int64
	Detected                   bool
}

type teamEvidenceTimestamp struct {
	UpdatedAt int64
	CreatedAt int64
}

func (s TeamRunService) latestTeamEvidenceTime(tx *gorm.DB, table any, where string, args ...any) (int64, error) {
	var row teamEvidenceTimestamp
	if err := tx.Model(table).Where(where, args...).Order("updated_at DESC, created_at DESC, id DESC").Limit(1).Find(&row).Error; err != nil {
		return 0, err
	}
	if row.UpdatedAt > row.CreatedAt {
		return row.UpdatedAt, nil
	}
	return row.CreatedAt, nil
}

func (s TeamRunService) latestTeamAcceptanceTime(tx *gorm.DB, runID string) (int64, error) {
	var row struct {
		CreatedAt int64
	}
	if err := tx.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ? AND decision = ?", runID, "accept").Order("created_at DESC, id DESC").Limit(1).Find(&row).Error; err != nil {
		return 0, err
	}
	return row.CreatedAt, nil
}

// refreshTeamStagnation is called while the run row is locked by the hourly
// patrol. It advances clocks only from durable terminal evidence and emits one
// event for each new episode. A missing optional relation means the timing
// evidence is unknown; it must not be converted into a zero or a timeout.
func (s TeamRunService) refreshTeamStagnation(run *model.TeamRun, now int64) (teamStagnationSnapshot, error) {
	snapshot := teamStagnationSnapshot{
		LastVerifiedStepProgressAt: run.LastVerifiedStepProgressAt,
		LastBusinessAcceptanceAt:   run.LastBusinessAcceptanceAt,
		EpisodeKey:                 run.StagnationEpisodeKey,
	}
	if now <= 0 {
		return snapshot, nil
	}
	for _, table := range []any{&model.TeamModelStep{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		if !s.DB.Migrator().HasTable(table) {
			return snapshot, nil
		}
	}
	stepAt, err := s.latestTeamEvidenceTime(s.DB, &model.TeamModelStep{}, "run_id = ? AND state = ?", run.ID, "completed")
	if err != nil {
		return snapshot, err
	}
	toolAt, err := s.latestTeamEvidenceTime(s.DB, &model.TeamToolOperation{}, "run_id = ? AND state = ?", run.ID, "completed")
	if err != nil {
		return snapshot, err
	}
	acceptanceAt, err := s.latestTeamAcceptanceTime(s.DB, run.ID)
	if err != nil {
		return snapshot, err
	}
	progressAt := stepAt
	if toolAt > progressAt {
		progressAt = toolAt
	}
	updates := map[string]any{}
	if progressAt > run.LastVerifiedStepProgressAt {
		run.LastVerifiedStepProgressAt = progressAt
		snapshot.LastVerifiedStepProgressAt = progressAt
		updates["last_verified_step_progress_at"] = progressAt
	}
	if acceptanceAt > run.LastBusinessAcceptanceAt {
		run.LastBusinessAcceptanceAt = acceptanceAt
		snapshot.LastBusinessAcceptanceAt = acceptanceAt
		updates["last_business_acceptance_at"] = acceptanceAt
	}
	// A migrated server no longer creates run-wide five-hour episodes. Keep
	// historical clocks and frozen reports intact; task-level six-hour episodes
	// own all new escalation, including tasks that have never produced a result.
	if s.DB.Migrator().HasTable(&model.TeamTaskResultReviewEpisode{}) || progressAt <= 0 || now < progressAt || now-progressAt < int64(TeamStagnationExpertThreshold.Seconds()) {
		if len(updates) != 0 {
			if err := s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Updates(updates).Error; err != nil {
				return snapshot, err
			}
		}
		return snapshot, nil
	}

	snapshot.StagnationSeconds = now - progressAt
	snapshot.Detected = true
	episode := teamScopeKey("team-stagnation/v1", run.ID, progressAt, run.GoalAnchorDigest)
	snapshot.EpisodeKey = episode
	if run.StagnationEpisodeKey != episode {
		run.StagnationEpisodeKey = episode
		run.StagnationEscalationState = "pending"
		run.StagnationEscalationAt = now
		updates["stagnation_episode_key"] = episode
		updates["stagnation_escalation_state"] = "pending"
		updates["stagnation_escalation_at"] = now
	}
	if run.StagnationEscalationState == "" {
		run.StagnationEscalationState = "pending"
		updates["stagnation_escalation_state"] = "pending"
		if run.StagnationEscalationAt == 0 {
			run.StagnationEscalationAt = now
			updates["stagnation_escalation_at"] = now
		}
	}
	if len(updates) != 0 {
		if err := s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Updates(updates).Error; err != nil {
			return snapshot, err
		}
	}
	if run.StagnationEpisodeKey == episode && updates["stagnation_episode_key"] != nil {
		if err := appendTeamRunEvent(s.DB, run, "team.stagnation_detected", map[string]any{
			"episode_key": episode, "last_verified_step_progress_at": progressAt,
			"last_business_acceptance_at": run.LastBusinessAcceptanceAt,
			"stagnation_seconds":          snapshot.StagnationSeconds,
			"threshold_seconds":           int64(TeamStagnationExpertThreshold.Seconds()),
			"next_action":                 "queue_one_expert_second_decomposition",
		}); err != nil {
			return snapshot, err
		}
	}
	return snapshot, nil
}
