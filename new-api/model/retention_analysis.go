package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RetentionRiskGradeUnknown         = "U"
	RetentionMetricVersion            = "retention_v1"
	RetentionAPIActivityMetricVersion = "retention_api_v1"
	RetentionPaymentMetricVersion     = "payment_retention_v2"
	RetentionBusinessTimezone         = "Asia/Shanghai"
)

type RetentionUserProfile struct {
	ID             int64  `json:"id" gorm:"primaryKey"`
	AnswerUserID   string `json:"answer_user_id" gorm:"type:varchar(32);uniqueIndex"`
	Email          string `json:"email" gorm:"type:varchar(100);index"`
	DisplayName    string `json:"display_name" gorm:"type:varchar(64);index"`
	RelayUserID    int    `json:"relay_user_id" gorm:"index"`
	RegisteredAt   int64  `json:"registered_at" gorm:"index"`
	CohortDate     string `json:"cohort_date" gorm:"type:char(10);index"`
	RiskGrade      string `json:"risk_grade" gorm:"type:char(1);default:U;index"`
	RiskReason     string `json:"risk_reason" gorm:"type:varchar(64)"`
	RiskAssessedAt int64  `json:"risk_assessed_at" gorm:"index"`
	RiskPolicy     string `json:"risk_policy" gorm:"type:varchar(32)"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
}

type RetentionRiskAssessment struct {
	ID            int64  `json:"id" gorm:"primaryKey"`
	SourceID      int64  `json:"source_id" gorm:"uniqueIndex"`
	RelayUserID   int    `json:"relay_user_id" gorm:"index"`
	AnswerUserID  string `json:"answer_user_id" gorm:"type:varchar(32);index"`
	Grade         string `json:"grade" gorm:"type:char(1);index"`
	PrimaryReason string `json:"primary_reason" gorm:"type:varchar(64)"`
	PolicyVersion string `json:"policy_version" gorm:"type:varchar(32)"`
	AssessedAt    int64  `json:"assessed_at" gorm:"index"`
	CreatedAt     int64  `json:"created_at"`
	UpdatedAt     int64  `json:"updated_at"`
}

type RetentionUserActivityDaily struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	AnswerUserID     string `json:"answer_user_id" gorm:"type:varchar(32);uniqueIndex:idx_retention_activity_user_day"`
	BusinessDate     string `json:"business_date" gorm:"type:char(10);uniqueIndex:idx_retention_activity_user_day;index"`
	HadInstallLog    bool   `json:"had_install_log"`
	InstallLogCount  int64  `json:"install_log_count"`
	HadPCHeartbeat   bool   `json:"had_pc_heartbeat"`
	FirstPCSeenAt    int64  `json:"first_pc_seen_at"`
	LastPCSeenAt     int64  `json:"last_pc_seen_at"`
	LastInstallLogAt int64  `json:"last_install_log_at"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

type RetentionUsageDaily struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	UserID           int    `json:"user_id" gorm:"uniqueIndex:idx_retention_usage_user_day"`
	BusinessDate     string `json:"business_date" gorm:"type:char(10);uniqueIndex:idx_retention_usage_user_day;index"`
	NetQuota         int64  `json:"net_quota"`
	NetCNYMicros     int64  `json:"net_cny_micros"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TaskCount        int64  `json:"task_count"`
	APIRequestCount  int64  `json:"api_request_count"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

// RetentionUsageEvent is a compact idempotency ledger. It stores no prompt,
// response, API key, or IP; only the stable business event key and billing
// deltas needed to ensure retries cannot inflate a daily aggregate.
type RetentionUsageEvent struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	EventKey         string `json:"-" gorm:"type:char(64);uniqueIndex"`
	UserID           int    `json:"user_id" gorm:"index"`
	OccurredAt       int64  `json:"occurred_at" gorm:"index"`
	BusinessDate     string `json:"business_date" gorm:"type:char(10);index"`
	QuotaDelta       int64  `json:"quota_delta"`
	CNYMicrosDelta   int64  `json:"cny_micros_delta"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	TaskDelta        int64  `json:"task_delta"`
	RequestPath      string `json:"request_path" gorm:"type:varchar(128)"`
	CreatedAt        int64  `json:"created_at"`
}

type RetentionCohortDailySnapshot struct {
	ID                       int64  `json:"id" gorm:"primaryKey"`
	CohortDate               string `json:"cohort_date" gorm:"type:char(10);uniqueIndex:idx_retention_snapshot_identity"`
	AsOfDate                 string `json:"as_of_date" gorm:"type:char(10);uniqueIndex:idx_retention_snapshot_identity;index"`
	Timezone                 string `json:"timezone" gorm:"type:varchar(40);uniqueIndex:idx_retention_snapshot_identity"`
	MetricVersion            string `json:"metric_version" gorm:"type:varchar(32);uniqueIndex:idx_retention_snapshot_identity"`
	RegisteredUsers          int64  `json:"registered_users"`
	DailyActiveUsers         int64  `json:"daily_active_users"`
	RetainedDailyActiveUsers int64  `json:"retained_daily_active_users"`
	RiskAUsers               int64  `json:"risk_a_users"`
	RiskBUsers               int64  `json:"risk_b_users"`
	RiskCUsers               int64  `json:"risk_c_users"`
	RiskDUsers               int64  `json:"risk_d_users"`
	RiskUnknownUsers         int64  `json:"risk_unknown_users"`
	InstallLogUsers          int64  `json:"install_log_users"`
	PCOpenedUsers            int64  `json:"pc_opened_users"`
	TokenTaskUsers           int64  `json:"token_task_users"`
	Spent45CNYUsers          int64  `json:"spent_45_cny_users" gorm:"column:spent_45_cny_users"`
	PaidUsers                int64  `json:"paid_users"`
	NetPaymentCNYMicros      int64  `json:"net_payment_cny_micros"`
	D1RetainedUsers          int64  `json:"d1_retained_users"`
	D3RetainedUsers          int64  `json:"d3_retained_users"`
	D7RetainedUsers          int64  `json:"d7_retained_users"`
	D1EligibleUsers          int64  `json:"d1_eligible_users"`
	D3EligibleUsers          int64  `json:"d3_eligible_users"`
	D7EligibleUsers          int64  `json:"d7_eligible_users"`
	Complete                 bool   `json:"complete" gorm:"index"`
	SourceError              string `json:"source_error" gorm:"type:text"`
	AnswerWatermark          int64  `json:"answer_watermark"`
	ComputedAt               int64  `json:"computed_at" gorm:"index"`
	CreatedAt                int64  `json:"created_at"`
	UpdatedAt                int64  `json:"updated_at"`
}

// RetentionPaymentCohortDailySnapshot follows users from the Shanghai
// calendar day on which their cash payment completed. A user is counted once
// per payment day even when several successful orders complete that day.
type RetentionPaymentCohortDailySnapshot struct {
	ID              int64  `json:"id" gorm:"primaryKey"`
	PaymentDate     string `json:"payment_date" gorm:"type:char(10);uniqueIndex:idx_retention_payment_snapshot_identity"`
	AsOfDate        string `json:"as_of_date" gorm:"type:char(10);uniqueIndex:idx_retention_payment_snapshot_identity;index"`
	Timezone        string `json:"timezone" gorm:"type:varchar(40);uniqueIndex:idx_retention_payment_snapshot_identity"`
	MetricVersion   string `json:"metric_version" gorm:"type:varchar(32);uniqueIndex:idx_retention_payment_snapshot_identity"`
	RegisteredUsers int64  `json:"registered_users" gorm:"column:registered_users"`
	PaidUsers       int64  `json:"paid_users"`
	D1RetainedUsers int64  `json:"d1_retained_users" gorm:"column:d1_retained_users"`
	D2RetainedUsers int64  `json:"d2_retained_users" gorm:"column:d2_retained_users"`
	D3RetainedUsers int64  `json:"d3_retained_users" gorm:"column:d3_retained_users"`
	D4RetainedUsers int64  `json:"d4_retained_users" gorm:"column:d4_retained_users"`
	D5RetainedUsers int64  `json:"d5_retained_users" gorm:"column:d5_retained_users"`
	D6RetainedUsers int64  `json:"d6_retained_users" gorm:"column:d6_retained_users"`
	D7RetainedUsers int64  `json:"d7_retained_users" gorm:"column:d7_retained_users"`
	D1EligibleUsers int64  `json:"d1_eligible_users" gorm:"column:d1_eligible_users"`
	D2EligibleUsers int64  `json:"d2_eligible_users" gorm:"column:d2_eligible_users"`
	D3EligibleUsers int64  `json:"d3_eligible_users" gorm:"column:d3_eligible_users"`
	D4EligibleUsers int64  `json:"d4_eligible_users" gorm:"column:d4_eligible_users"`
	D5EligibleUsers int64  `json:"d5_eligible_users" gorm:"column:d5_eligible_users"`
	D6EligibleUsers int64  `json:"d6_eligible_users" gorm:"column:d6_eligible_users"`
	D7EligibleUsers int64  `json:"d7_eligible_users" gorm:"column:d7_eligible_users"`
	Complete        bool   `json:"complete" gorm:"index"`
	SourceError     string `json:"source_error" gorm:"type:text"`
	ComputedAt      int64  `json:"computed_at" gorm:"index"`
	CreatedAt       int64  `json:"created_at"`
	UpdatedAt       int64  `json:"updated_at"`
}

func retentionLocation() *time.Location {
	location, err := time.LoadLocation(RetentionBusinessTimezone)
	if err != nil {
		return time.FixedZone(RetentionBusinessTimezone, 8*60*60)
	}
	return location
}

func retentionQuotaCNYMicros(quota int64) int64 {
	if quota == 0 || common.QuotaPerUnit <= 0 {
		return 0
	}
	common.OptionMapRWMutex.RLock()
	rawRate := strings.TrimSpace(common.OptionMap["USDExchangeRate"])
	common.OptionMapRWMutex.RUnlock()
	rate, err := decimal.NewFromString(rawRate)
	if err != nil || !rate.IsPositive() {
		if operation_setting.USDExchangeRate <= 0 {
			return 0
		}
		rate = decimal.NewFromFloat(operation_setting.USDExchangeRate)
	}
	return decimal.NewFromInt(quota).
		Div(decimal.NewFromFloat(common.QuotaPerUnit)).
		Mul(rate).
		Mul(decimal.NewFromInt(1_000_000)).Round(0).IntPart()
}

// RecordRetentionUsage writes the minimal billing fact independently from the
// optional detailed log and data-export switches. Failure never interrupts a
// user request; callers only emit an operational warning.
func RecordRetentionUsage(ctx context.Context, eventKey string, userID int, occurredAt int64, quotaDelta, promptTokens, completionTokens, taskDelta int64) error {
	return RecordRetentionUsageWithPath(ctx, eventKey, userID, occurredAt, quotaDelta, promptTokens, completionTokens, taskDelta, "")
}

// RecordRetentionUsageWithPath records the compact billing fact and marks
// supported model API activity without retaining request or response bodies.
func RecordRetentionUsageWithPath(ctx context.Context, eventKey string, userID int, occurredAt int64, quotaDelta, promptTokens, completionTokens, taskDelta int64, requestPath string) error {
	requestPath = retentionAPIActivityPath(requestPath)
	if DB == nil || userID <= 0 || (requestPath == "" && quotaDelta == 0 && promptTokens == 0 && completionTokens == 0 && taskDelta == 0) {
		return nil
	}
	eventKey = strings.ToLower(strings.TrimSpace(eventKey))
	if len(eventKey) != 64 {
		return errors.New("retention usage event key must be a 64-character digest")
	}
	if occurredAt <= 0 {
		occurredAt = common.GetTimestamp()
	}
	day := time.Unix(occurredAt, 0).In(retentionLocation()).Format("2006-01-02")
	now := common.GetTimestamp()
	apiRequestCount := int64(0)
	if requestPath != "" {
		apiRequestCount = 1
	}
	row := RetentionUsageDaily{UserID: userID, BusinessDate: day, NetQuota: quotaDelta,
		NetCNYMicros: retentionQuotaCNYMicros(quotaDelta), PromptTokens: promptTokens,
		CompletionTokens: completionTokens, TaskCount: taskDelta, APIRequestCount: apiRequestCount, CreatedAt: now, UpdatedAt: now}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		event := RetentionUsageEvent{EventKey: eventKey, UserID: userID, OccurredAt: occurredAt, BusinessDate: day,
			QuotaDelta: quotaDelta, CNYMicrosDelta: row.NetCNYMicros, PromptTokens: promptTokens,
			CompletionTokens: completionTokens, TaskDelta: taskDelta, RequestPath: requestPath, CreatedAt: now}
		created := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "event_key"}}, DoNothing: true}).Create(&event)
		if created.Error != nil || created.RowsAffected == 0 {
			return created.Error
		}
		return tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "business_date"}},
			DoUpdates: clause.Assignments(map[string]any{
				"net_quota":         clause.Expr{SQL: "net_quota + ?", Vars: []any{row.NetQuota}},
				"net_cny_micros":    clause.Expr{SQL: "net_cny_micros + ?", Vars: []any{row.NetCNYMicros}},
				"prompt_tokens":     clause.Expr{SQL: "prompt_tokens + ?", Vars: []any{row.PromptTokens}},
				"completion_tokens": clause.Expr{SQL: "completion_tokens + ?", Vars: []any{row.CompletionTokens}},
				"task_count":        clause.Expr{SQL: "task_count + ?", Vars: []any{row.TaskCount}},
				"api_request_count": clause.Expr{SQL: "COALESCE(api_request_count, 0) + ?", Vars: []any{row.APIRequestCount}},
				"updated_at":        now,
			}),
		}).Create(&row).Error
	})
}

func retentionAPIActivityPath(path string) string {
	path = strings.TrimSpace(path)
	if idx := strings.IndexByte(path, '?'); idx >= 0 {
		path = path[:idx]
	}
	switch path {
	case "/v1/chat/completions", "/v1/responses", "/v1/completions", "/v1/messages":
		return path
	default:
		return ""
	}
}

// IsRetentionAPIActivityPath applies the same allowlist to historical logs.
func IsRetentionAPIActivityPath(path string) bool {
	return retentionAPIActivityPath(path) != ""
}

type retentionUsageLogAggregate struct {
	UserID           int   `gorm:"column:user_id"`
	DayBucket        int64 `gorm:"column:day_bucket"`
	NetQuota         int64 `gorm:"column:net_quota"`
	PromptTokens     int64 `gorm:"column:prompt_tokens"`
	CompletionTokens int64 `gorm:"column:completion_tokens"`
	TaskCount        int64 `gorm:"column:task_count"`
}

type retentionAPIActivityLog struct {
	UserID    int    `gorm:"column:user_id"`
	CreatedAt int64  `gorm:"column:created_at"`
	Other     string `gorm:"column:other"`
}

func retentionLogDayBucketExpression() (string, error) {
	// Shanghai has no daylight-saving transitions. Shifting the Unix timestamp
	// before integer division gives a stable local-calendar bucket without
	// depending on the database session timezone or installed timezone tables.
	const shanghaiOffsetSeconds = 8 * 60 * 60
	switch common.LogDatabaseType() {
	case common.DatabaseTypeMySQL:
		return fmt.Sprintf("FLOOR((created_at + %d) / 86400)", shanghaiOffsetSeconds), nil
	case common.DatabaseTypePostgreSQL:
		return fmt.Sprintf("FLOOR((created_at + %d)::numeric / 86400)", shanghaiOffsetSeconds), nil
	case common.DatabaseTypeClickHouse:
		return fmt.Sprintf("intDiv(created_at + %d, 86400)", shanghaiOffsetSeconds), nil
	case common.DatabaseTypeSQLite:
		return fmt.Sprintf("CAST((created_at + %d) / 86400 AS INTEGER)", shanghaiOffsetSeconds), nil
	default:
		return "", fmt.Errorf("unsupported retention log database type %q", common.LogDatabaseType())
	}
}

// RetentionLogDayBucketExpressionForService exposes the dialect-aware local
// calendar bucket to the scheduled retention aggregator without duplicating
// SQL differences in the service package.
func RetentionLogDayBucketExpressionForService() (string, error) {
	return retentionLogDayBucketExpression()
}

// BackfillRetentionUsageDailiesFromLogs restores the compact daily facts for
// the bounded retention window from the durable billing log. The aggregate is
// computed in one grouped range scan; no prompt or response content is read.
// Existing rows in the range are replaced with the log-derived totals, making
// retries idempotent and preventing the live event hook from being double-counted.
func BackfillRetentionUsageDailiesFromLogs(ctx context.Context, fromInclusive, toExclusive time.Time) (int, error) {
	if DB == nil || LOG_DB == nil {
		return 0, errors.New("retention databases are not initialized")
	}
	if !toExclusive.After(fromInclusive) {
		return 0, errors.New("invalid retention usage backfill window")
	}
	dayBucket, err := retentionLogDayBucketExpression()
	if err != nil {
		return 0, err
	}

	aggregates := make([]retentionUsageLogAggregate, 0)
	selectSQL := fmt.Sprintf(`user_id, %s AS day_bucket,
		SUM(CASE WHEN type = ? THEN quota WHEN type = ? THEN -quota ELSE 0 END) AS net_quota,
		SUM(CASE WHEN type = ? THEN prompt_tokens ELSE 0 END) AS prompt_tokens,
		SUM(CASE WHEN type = ? THEN completion_tokens ELSE 0 END) AS completion_tokens,
		SUM(CASE WHEN type = ? THEN 1 ELSE 0 END) AS task_count`, dayBucket)
	if err = LOG_DB.WithContext(ctx).Model(&Log{}).
		Select(selectSQL, LogTypeConsume, LogTypeRefund, LogTypeConsume, LogTypeConsume, LogTypeConsume).
		Where("user_id > 0 AND created_at >= ? AND created_at < ? AND type IN ?",
			fromInclusive.Unix(), toExclusive.Unix(), []int{LogTypeConsume, LogTypeRefund}).
		Group("user_id, " + dayBucket).
		Scan(&aggregates).Error; err != nil {
		return 0, err
	}
	if len(aggregates) == 0 {
		return 0, nil
	}
	apiRequestCounts := make(map[string]int64)
	apiLogs := make([]retentionAPIActivityLog, 0)
	if err = LOG_DB.WithContext(ctx).Model(&Log{}).
		Select("user_id, created_at, other").
		Where("user_id > 0 AND created_at >= ? AND created_at < ? AND type = ?",
			fromInclusive.Unix(), toExclusive.Unix(), LogTypeConsume).
		Find(&apiLogs).Error; err != nil {
		return 0, err
	}
	for _, item := range apiLogs {
		var other map[string]any
		if common.Unmarshal([]byte(item.Other), &other) != nil {
			continue
		}
		path, _ := other["request_path"].(string)
		if !IsRetentionAPIActivityPath(path) {
			continue
		}
		day := time.Unix(item.CreatedAt, 0).In(retentionLocation()).Format("2006-01-02")
		apiRequestCounts[fmt.Sprintf("%d\x00%s", item.UserID, day)]++
	}

	now := common.GetTimestamp()
	rows := make([]RetentionUsageDaily, 0, len(aggregates))
	for i := range aggregates {
		item := &aggregates[i]
		rows = append(rows, RetentionUsageDaily{
			UserID:           item.UserID,
			BusinessDate:     time.Unix(item.DayBucket*86400, 0).UTC().Format("2006-01-02"),
			NetQuota:         item.NetQuota,
			NetCNYMicros:     retentionQuotaCNYMicros(item.NetQuota),
			PromptTokens:     item.PromptTokens,
			CompletionTokens: item.CompletionTokens,
			TaskCount:        item.TaskCount,
			APIRequestCount:  apiRequestCounts[fmt.Sprintf("%d\x00%s", item.UserID, time.Unix(item.DayBucket*86400, 0).UTC().Format("2006-01-02"))],
			CreatedAt:        now,
			UpdatedAt:        now,
		})
	}
	// Detailed logs may be disabled or partially pruned. Never erase activity
	// already captured by the independent live hook when replaying those logs.
	// Reading existing rows first keeps the upsert portable across all supported
	// SQL dialects and treats a legacy NULL count as zero.
	userIDs := make([]int, 0, len(rows))
	seenUsers := make(map[int]struct{}, len(rows))
	businessDates := make([]string, 0, len(rows))
	seenDates := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		if _, ok := seenUsers[row.UserID]; !ok {
			seenUsers[row.UserID] = struct{}{}
			userIDs = append(userIDs, row.UserID)
		}
		if _, ok := seenDates[row.BusinessDate]; !ok {
			seenDates[row.BusinessDate] = struct{}{}
			businessDates = append(businessDates, row.BusinessDate)
		}
	}
	existing := make([]RetentionUsageDaily, 0)
	if err = DB.WithContext(ctx).
		Where("user_id IN ? AND business_date IN ?", userIDs, businessDates).
		Find(&existing).Error; err != nil {
		return 0, err
	}
	existingAPI := make(map[string]int64, len(existing))
	for _, item := range existing {
		existingAPI[fmt.Sprintf("%d\x00%s", item.UserID, item.BusinessDate)] = item.APIRequestCount
	}
	for i := range rows {
		previous := existingAPI[fmt.Sprintf("%d\x00%s", rows[i].UserID, rows[i].BusinessDate)]
		if previous > rows[i].APIRequestCount {
			rows[i].APIRequestCount = previous
		}
	}
	err = DB.WithContext(ctx).Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "user_id"}, {Name: "business_date"}},
		DoUpdates: clause.AssignmentColumns([]string{
			"net_quota", "net_cny_micros", "prompt_tokens", "completion_tokens", "task_count", "api_request_count", "updated_at",
		}),
	}).CreateInBatches(&rows, 500).Error
	return len(rows), err
}
