package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
)

const (
	Pro20ResetKindNone       = "none"
	Pro20ResetKindManual     = "manual"
	Pro20ResetKindWeekly     = "weekly"
	Pro20ResetKindCorrection = "correction"
)

type Pro20QuotaSnapshot struct {
	Provider             string  `json:"provider" gorm:"type:varchar(32)"`
	ID                   int64   `json:"id" gorm:"primaryKey"`
	ChannelID            int     `json:"-" gorm:"index:idx_pro20_channel_sample,priority:1"`
	ChannelName          string  `json:"-" gorm:"type:varchar(255)"`
	CardID               string  `json:"card_id" gorm:"type:varchar(128);index:idx_pro20_card_sample,priority:1"`
	CardName             string  `json:"card_name" gorm:"type:varchar(255)"`
	SampledAt            int64   `json:"sampled_at" gorm:"bigint;index:idx_pro20_card_sample,priority:2;index"`
	ObservedAt           int64   `json:"observed_at" gorm:"bigint;index"`
	Observed             bool    `json:"observed"`
	QuotaSource          string  `json:"quota_source" gorm:"type:varchar(32)"`
	RefreshError         string  `json:"refresh_error" gorm:"type:varchar(64)"`
	SourceEpoch          string  `json:"source_epoch" gorm:"type:varchar(64)"`
	SourceSequence       int64   `json:"source_sequence" gorm:"bigint"`
	CumulativePercent    float64 `json:"cumulative_percent"`
	SourceResetCount     int64   `json:"source_reset_count" gorm:"bigint"`
	PlanType             string  `json:"plan_type" gorm:"type:varchar(32)"`
	WeeklyUsedPercent    float64 `json:"weekly_used_percent"`
	WeeklyResetAt        int64   `json:"weekly_reset_at" gorm:"bigint"`
	ResetCredits         *int    `json:"reset_credits"`
	PreviousUsedPercent  float64 `json:"previous_used_percent"`
	PreviousResetAt      int64   `json:"previous_reset_at" gorm:"bigint"`
	PreviousResetCredits *int    `json:"previous_reset_credits"`
	DeltaPercent         float64 `json:"delta_percent"`
	CostCNY              float64 `json:"cost_cny"`
	ResetKind            string  `json:"reset_kind" gorm:"type:varchar(32);index"`
	ResetBeforePercent   float64 `json:"reset_before_percent"`
	ResetAfterPercent    float64 `json:"reset_after_percent"`
	Priority             int     `json:"priority"`
	Weight               int     `json:"weight"`
	Disabled             bool    `json:"disabled"`
	Unavailable          bool    `json:"unavailable"`
}

type Pro20BillingLog struct {
	UserID           int
	CreatedAt        int64
	Type             int
	RequestID        string
	ModelName        string
	Quota            int
	ReceivableQuota  int
	PromptTokens     int
	CompletionTokens int
	Other            string
	UseGroup         string
}

type Pro20PaidQuotaEvent struct {
	UserID     int
	CreatedAt  int64
	EventType  string
	QuotaDelta int
	SourceKey  string
}

func GetLatestPro20QuotaSnapshot(ctx context.Context, cardID string) (*Pro20QuotaSnapshot, error) {
	snapshot := &Pro20QuotaSnapshot{}
	if err := DB.WithContext(ctx).Where("card_id = ?", cardID).
		Order("sampled_at DESC, id DESC").First(snapshot).Error; err != nil {
		return nil, err
	}
	return snapshot, nil
}

func CreatePro20QuotaSnapshot(ctx context.Context, snapshot *Pro20QuotaSnapshot) error {
	return DB.WithContext(ctx).Create(snapshot).Error
}

func GetPro20QuotaSnapshots(ctx context.Context, startAt, endAt int64) ([]*Pro20QuotaSnapshot, error) {
	snapshots := make([]*Pro20QuotaSnapshot, 0)
	query := DB.WithContext(ctx).Model(&Pro20QuotaSnapshot{})
	if startAt > 0 {
		query = query.Where("sampled_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("sampled_at < ?", endAt)
	}
	if err := query.Order("sampled_at ASC, id ASC").Find(&snapshots).Error; err != nil {
		return nil, err
	}
	return snapshots, nil
}

func GetLatestPro20QuotaSnapshots(ctx context.Context) ([]*Pro20QuotaSnapshot, error) {
	latestSnapshots := make([]*Pro20QuotaSnapshot, 0)
	subquery := DB.WithContext(ctx).Model(&Pro20QuotaSnapshot{}).
		Select("card_id, MAX(id) AS max_id").Where("card_id <> ?", "").Group("card_id")
	if err := DB.WithContext(ctx).Table("pro20_quota_snapshots AS snapshots").
		Joins("JOIN (?) AS latest ON latest.max_id = snapshots.id", subquery).
		Order("snapshots.card_name ASC, snapshots.card_id ASC").
		Find(&latestSnapshots).Error; err != nil {
		return nil, err
	}
	return latestSnapshots, nil
}

func GetPro20BillingLogs(ctx context.Context, startAt, endAt int64) ([]Pro20BillingLog, error) {
	logs := make([]Pro20BillingLog, 0)
	// A bounded reporting window must use the chronological index on MySQL.
	// The low-cardinality group index can scan years of payload rows before
	// filtering the selected week. The existing log migration owns this index.
	table := "logs"
	if startAt > 0 && common.UsingLogDatabase(common.DatabaseTypeMySQL) {
		table = "logs FORCE INDEX (idx_created_at_id)"
	}
	query := LOG_DB.WithContext(ctx).Table(table).
		Select("user_id, created_at, type, request_id, model_name, quota, prompt_tokens, completion_tokens, other, "+logGroupCol+" AS use_group").
		Where("type IN ?", []int{LogTypeConsume, LogTypeRefund}).
		Where(logGroupCol+" = ?", "default")
	if startAt > 0 {
		query = query.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("created_at < ?", endAt)
	}
	if err := query.Order("created_at ASC").Scan(&logs).Error; err != nil {
		return nil, err
	}
	return logs, nil
}

func GetPro20PaidQuotaEvents(ctx context.Context, startAt, endAt int64) ([]Pro20PaidQuotaEvent, error) {
	events := make([]Pro20PaidQuotaEvent, 0)
	// Keep the paid-ledger scan bounded too: account_type is low cardinality.
	table := "quota_transactions"
	if startAt > 0 && common.UsingMainDatabase(common.DatabaseTypeMySQL) {
		table = "quota_transactions FORCE INDEX (idx_quota_transactions_created_at)"
	}
	query := DB.WithContext(ctx).Table(table).
		Select("user_id, created_at, event_type, quota_delta, source_key").
		Where("account_type = ?", QuotaAccountPaid).
		Where("event_type IN ?", []string{QuotaEventDebit, QuotaEventRefund})
	if startAt > 0 {
		query = query.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("created_at < ?", endAt)
	}
	if err := query.Order("created_at ASC, id ASC").Scan(&events).Error; err != nil {
		return nil, err
	}
	return events, nil
}
