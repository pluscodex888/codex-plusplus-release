package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Only a bounded projection. This reader never retries a failed index or
// assigns a business/expert task. Missing history does not become success.
func (s TeamProjectArchiveService) readRestorationStatus(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding, current string) (*dto.TeamProjectRestorationStatus, error) {
	db := s.DB.WithContext(ctx)
	eligible := db.Table("team_project_record_gits AS h").
		Joins("JOIN team_project_fact_captures AS c ON c.id = h.capture_id AND c.owner_key = h.owner_key AND c.project_id = h.project_id AND c.binding_id = h.binding_id AND c.binding_revision = h.binding_revision").
		Joins("LEFT JOIN team_project_record_lookups AS l ON l.head_id = h.id").
		Where("h.owner_key = ? AND h.project_id = ? AND h.binding_id = ? AND h.binding_revision = ? AND h.state = ? AND c.state = ? AND c.cancel_requested = ?", p.OwnerKey, p.ID, b.ID, b.Revision, "verified", "ready", false)
	out := &dto.TeamProjectRestorationStatus{ReviewItems: []dto.TeamProjectRestorationItem{}}
	invalid := "l.head_id IS NOT NULL AND (l.revision < 1 OR l.next_sequence < 1 OR l.next_sequence > h.step_count + 1 OR l.open_first_sequence < 0 OR (l.open_first_sequence <> 0 AND l.open_first_sequence >= l.next_sequence) OR l.failure_count < 0 OR l.consecutive_failures < 0 OR l.consecutive_failures > l.failure_count OR l.state NOT IN ('pending','retry_pending','needs_review','indexed') OR (l.state = 'indexed' AND (l.next_sequence <> h.step_count + 1 OR l.open_first_sequence <> 0)))"
	if err := eligible.Session(&gorm.Session{}).Where("l.head_id IS NULL OR l.state <> ? OR ("+invalid+")", "indexed").Count(&out.PendingVersions).Error; err != nil {
		return nil, err
	}
	reviews := eligible.Session(&gorm.Session{}).Where("l.state = ? OR ("+invalid+")", "needs_review")
	if err := reviews.Session(&gorm.Session{}).Count(&out.ReviewVersions).Error; err != nil {
		return nil, err
	}
	var heads []model.TeamProjectRecordGit
	if err := reviews.Session(&gorm.Session{}).Select("h.*").Order("h.id").Limit(11).Find(&heads).Error; err != nil {
		return nil, err
	}
	out.MoreReviews = len(heads) > 10
	if out.MoreReviews {
		heads = heads[:10]
	}
	for _, h := range heads {
		item, err := s.restorationStatusItem(ctx, h, b)
		if err != nil {
			return nil, err
		}
		out.ReviewItems = append(out.ReviewItems, *item)
	}
	if current != "" {
		var h model.TeamProjectRecordGit
		err := eligible.Session(&gorm.Session{}).Select("h.*").Where("h.capture_id = ?", current).Take(&h).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			out.Current, err = s.restorationStatusItem(ctx, h, b)
			if err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s TeamProjectArchiveService) restorationStatusItem(ctx context.Context, h model.TeamProjectRecordGit, b model.TeamProjectRepositoryBinding) (*dto.TeamProjectRestorationItem, error) {
	item := &dto.TeamProjectRestorationItem{CaptureID: h.CaptureID, PublicationID: h.ID, Stage: "pending", TotalSteps: h.StepCount}
	if _, err := s.verifyRecordStatusHead(ctx, h, b); err != nil {
		item.Stage = "integrity_failed"
		item.FailureCode = teamDashboardString(teamRecordSafeError(err))
		return item, nil
	}
	var lookup model.TeamProjectRecordLookup
	err := s.DB.WithContext(ctx).First(&lookup, "head_id = ?", h.ID).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		zero := int64(0)
		item.CompletedSteps = &zero
		return item, nil
	}
	if err != nil {
		return nil, err
	}
	validState := lookup.State == "pending" || lookup.State == "retry_pending" || lookup.State == "needs_review" || lookup.State == "indexed"
	if !validState || lookup.Revision < 1 || lookup.NextSequence < 1 || lookup.NextSequence > h.StepCount+1 || lookup.OpenFirstSequence < 0 || lookup.OpenFirstSequence >= lookup.NextSequence && lookup.OpenFirstSequence != 0 || lookup.FailureCount < 0 || lookup.ConsecutiveFailures < 0 || lookup.ConsecutiveFailures > lookup.FailureCount || lookup.State == "indexed" && (lookup.NextSequence != h.StepCount+1 || lookup.OpenFirstSequence != 0) {
		item.Stage = "integrity_failed"
		item.FailureCode = teamDashboardString("team_record_lookup_state_invalid")
		return item, nil
	}
	item.Revision = lookup.Revision
	item.Stage = lookup.State
	completed := lookup.NextSequence - 1
	item.CompletedSteps = &completed
	item.FailureCount = lookup.FailureCount
	item.FailureCode = teamDashboardString(lookup.FailureCode)
	item.NextRetryAt = teamRecordTime(lookup.NextRetryAt)
	if item.Stage == "retry_pending" && lookup.NextRetryAt > s.now() {
		item.Stage = "retry_wait"
	}
	return item, nil
}
