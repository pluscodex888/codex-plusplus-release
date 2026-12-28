package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	retentionExportPath       = "/answer/api/internal/v1/retention/facts/export"
	retentionExportAppID      = "new-api-retention"
	retentionExportKeyVersion = "v1"
	retentionSnapshotDays     = 30
	retentionFactKeepDays     = 35
)

type retentionExportRequest struct {
	Kind     string `json:"kind"`
	FromDate string `json:"from_date"`
	ToDate   string `json:"to_date"`
	AfterID  int64  `json:"after_id"`
	PageSize int    `json:"page_size"`
}

type retentionExportEnvelope struct {
	Success bool `json:"success"`
	Data    struct {
		Items       json.RawMessage `json:"items"`
		NextAfterID int64           `json:"next_after_id"`
		HasMore     bool            `json:"has_more"`
	} `json:"data"`
}

type answerRegistrationFact struct {
	ID           int64     `json:"id"`
	AnswerUserID string    `json:"answer_user_id"`
	Email        string    `json:"email"`
	DisplayName  string    `json:"display_name"`
	RegisteredAt time.Time `json:"registered_at"`
}

type answerActivityFact struct {
	ID               int64      `json:"id"`
	AnswerUserID     string     `json:"answer_user_id"`
	BusinessDate     string     `json:"business_date"`
	HadInstallLog    bool       `json:"had_install_log"`
	InstallLogCount  int64      `json:"install_log_count"`
	HadPCHeartbeat   bool       `json:"had_pc_heartbeat"`
	FirstPCSeenAt    *time.Time `json:"first_pc_seen_at"`
	LastPCSeenAt     *time.Time `json:"last_pc_seen_at"`
	LastInstallLogAt *time.Time `json:"last_install_log_at"`
}

type answerRiskFact struct {
	ID            int64     `json:"id"`
	RelayUserID   int       `json:"relay_user_id"`
	AnswerUserID  string    `json:"answer_user_id"`
	Grade         string    `json:"grade"`
	PrimaryReason string    `json:"primary_reason"`
	PolicyVersion string    `json:"policy_version"`
	AssessedAt    time.Time `json:"assessed_at"`
}

type RetentionSnapshotResult struct {
	AsOfDate        string `json:"as_of_date"`
	Cohorts         int    `json:"cohorts"`
	PaymentCohorts  int    `json:"payment_cohorts"`
	UsageDays       int    `json:"usage_days"`
	Registrations   int    `json:"registrations"`
	Activities      int    `json:"activities"`
	RiskAssessments int    `json:"risk_assessments"`
	AnswerWatermark int64  `json:"answer_watermark"`
}

func retentionServiceLocation() *time.Location {
	location, err := time.LoadLocation(model.RetentionBusinessTimezone)
	if err != nil {
		return time.FixedZone(model.RetentionBusinessTimezone, 8*60*60)
	}
	return location
}

func retentionSecret() ([]byte, error) {
	path := strings.TrimSpace(os.Getenv("NEW_API_RETENTION_EXPORT_HMAC_KEY_FILE"))
	if path == "" {
		return nil, errors.New("NEW_API_RETENTION_EXPORT_HMAC_KEY_FILE is not configured")
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	value = bytes.TrimSpace(value)
	if len(value) < 32 {
		return nil, errors.New("retention export HMAC key must contain at least 32 bytes")
	}
	return value, nil
}

func signRetentionRequest(request *http.Request, body, secret []byte, now time.Time) error {
	nonceBytes := make([]byte, 24)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	timestamp, nonce := fmt.Sprintf("%d", now.Unix()), hex.EncodeToString(nonceBytes)
	bodyHash := sha256.Sum256(body)
	canonical := strings.Join([]string{"v1", http.MethodPost, retentionExportPath, timestamp, nonce, hex.EncodeToString(bodyHash[:])}, "\n")
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(canonical))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-App-Id", retentionExportAppID)
	request.Header.Set("X-Key-Version", retentionExportKeyVersion)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Nonce", nonce)
	request.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	return nil
}

func fetchRetentionFacts(ctx context.Context, kind, fromDate, toDate string, target any) (int64, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("ANSWER_RETENTION_EXPORT_BASE_URL")), "/")
	if baseURL == "" {
		return 0, errors.New("ANSWER_RETENTION_EXPORT_BASE_URL is not configured")
	}
	secret, err := retentionSecret()
	if err != nil {
		return 0, err
	}
	afterID, watermark := int64(0), int64(0)
	all := make([]json.RawMessage, 0)
	timeout := 20 * time.Second
	if kind == "risk_assessments" {
		timeout = 2 * time.Minute
	}
	client := &http.Client{Timeout: timeout}
	for {
		payload, _ := json.Marshal(retentionExportRequest{Kind: kind, FromDate: fromDate, ToDate: toDate, AfterID: afterID, PageSize: 1000})
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+retentionExportPath, bytes.NewReader(payload))
		if requestErr != nil {
			return watermark, requestErr
		}
		if requestErr = signRetentionRequest(request, payload, secret, time.Now()); requestErr != nil {
			return watermark, requestErr
		}
		response, requestErr := client.Do(request)
		if requestErr != nil {
			return watermark, requestErr
		}
		responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024))
		_ = response.Body.Close()
		if readErr != nil || response.StatusCode != http.StatusOK {
			return watermark, fmt.Errorf("Answer retention export %s returned status %d", kind, response.StatusCode)
		}
		var envelope retentionExportEnvelope
		if json.Unmarshal(responseBody, &envelope) != nil || !envelope.Success {
			return watermark, fmt.Errorf("Answer retention export %s returned an invalid envelope", kind)
		}
		var page []json.RawMessage
		if err = json.Unmarshal(envelope.Data.Items, &page); err != nil {
			return watermark, err
		}
		all = append(all, page...)
		if envelope.Data.NextAfterID > watermark {
			watermark = envelope.Data.NextAfterID
		}
		if !envelope.Data.HasMore || envelope.Data.NextAfterID <= afterID {
			break
		}
		afterID = envelope.Data.NextAfterID
	}
	wire, _ := json.Marshal(all)
	return watermark, json.Unmarshal(wire, target)
}

type retentionFactsFetcher func(context.Context, string, string, string, any) (int64, error)

func fetchRetentionRiskFactsByDay(ctx context.Context, fromDate, toDate string, fetch retentionFactsFetcher) ([]answerRiskFact, int64, error) {
	location := retentionServiceLocation()
	from, err := time.ParseInLocation("2006-01-02", fromDate, location)
	if err != nil {
		return nil, 0, err
	}
	to, err := time.ParseInLocation("2006-01-02", toDate, location)
	if err != nil || to.Before(from) {
		return nil, 0, errors.New("invalid risk export date range")
	}
	risks := make([]answerRiskFact, 0)
	var watermark int64
	for day := from; !day.After(to); day = day.AddDate(0, 0, 1) {
		if err := ctx.Err(); err != nil {
			return nil, watermark, err
		}
		dayValue := day.Format("2006-01-02")
		daily := make([]answerRiskFact, 0)
		dailyWatermark, fetchErr := fetch(ctx, "risk_assessments", dayValue, dayValue, &daily)
		if fetchErr != nil {
			return nil, watermark, fetchErr
		}
		risks = append(risks, daily...)
		if dailyWatermark > watermark {
			watermark = dailyWatermark
		}
	}
	return risks, watermark, nil
}

func unixTime(value *time.Time) int64 {
	if value == nil || value.IsZero() {
		return 0
	}
	return value.UTC().Unix()
}

func retentionRiskRank(grade string) int {
	switch strings.ToUpper(strings.TrimSpace(grade)) {
	case "A":
		return 4
	case "B":
		return 3
	case "C":
		return 2
	case "D":
		return 1
	default:
		return 0
	}
}

func importRetentionFacts(ctx context.Context, registrations []answerRegistrationFact, activities []answerActivityFact, risks []answerRiskFact) error {
	now := common.GetTimestamp()
	answerIDs := make([]string, 0, len(registrations))
	for _, item := range registrations {
		answerIDs = append(answerIDs, item.AnswerUserID)
		row := model.RetentionUserProfile{AnswerUserID: item.AnswerUserID, Email: strings.TrimSpace(item.Email),
			DisplayName: strings.TrimSpace(item.DisplayName), RegisteredAt: item.RegisteredAt.Unix(),
			CohortDate: item.RegisteredAt.In(retentionServiceLocation()).Format("2006-01-02"), RiskGrade: model.RetentionRiskGradeUnknown,
			CreatedAt: now, UpdatedAt: now}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "answer_user_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"email", "display_name", "registered_at", "cohort_date", "updated_at"})}).Create(&row).Error; err != nil {
			return err
		}
	}
	if len(answerIDs) > 0 {
		users := make([]model.User, 0)
		if err := model.DB.WithContext(ctx).Select("id", "external_user_id").
			Where("identity_provider = ? AND external_user_id IN ?", "answer", answerIDs).Find(&users).Error; err != nil {
			return err
		}
		for i := range users {
			if users[i].ExternalUserID != nil {
				if err := model.DB.WithContext(ctx).Model(&model.RetentionUserProfile{}).
					Where("answer_user_id = ?", *users[i].ExternalUserID).Updates(map[string]any{"relay_user_id": users[i].Id, "updated_at": now}).Error; err != nil {
					return err
				}
			}
		}
	}
	for _, item := range activities {
		row := model.RetentionUserActivityDaily{AnswerUserID: item.AnswerUserID, BusinessDate: item.BusinessDate,
			HadInstallLog: item.HadInstallLog, InstallLogCount: item.InstallLogCount, HadPCHeartbeat: item.HadPCHeartbeat,
			FirstPCSeenAt: unixTime(item.FirstPCSeenAt), LastPCSeenAt: unixTime(item.LastPCSeenAt),
			LastInstallLogAt: unixTime(item.LastInstallLogAt), CreatedAt: now, UpdatedAt: now}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "answer_user_id"}, {Name: "business_date"}},
			DoUpdates: clause.AssignmentColumns([]string{"had_install_log", "install_log_count", "had_pc_heartbeat", "first_pc_seen_at", "last_pc_seen_at", "last_install_log_at", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return err
		}
	}
	for _, item := range risks {
		row := model.RetentionRiskAssessment{SourceID: item.ID, RelayUserID: item.RelayUserID, AnswerUserID: item.AnswerUserID, Grade: item.Grade,
			PrimaryReason: item.PrimaryReason, PolicyVersion: item.PolicyVersion, AssessedAt: item.AssessedAt.Unix(), CreatedAt: now, UpdatedAt: now}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "source_id"}},
			DoUpdates: clause.AssignmentColumns([]string{"relay_user_id", "answer_user_id", "grade", "primary_reason", "policy_version", "assessed_at", "updated_at"})}).Create(&row).Error; err != nil {
			return err
		}
		profiles := make([]model.RetentionUserProfile, 0)
		profileQuery := model.DB.WithContext(ctx)
		if strings.TrimSpace(item.AnswerUserID) != "" {
			profileQuery = profileQuery.Where("answer_user_id = ?", strings.TrimSpace(item.AnswerUserID))
		} else {
			profileQuery = profileQuery.Where("relay_user_id = ?", item.RelayUserID)
		}
		if err := profileQuery.Find(&profiles).Error; err != nil {
			return err
		}
		for i := range profiles {
			if retentionRiskRank(item.Grade) > retentionRiskRank(profiles[i].RiskGrade) {
				if err := model.DB.WithContext(ctx).Model(&model.RetentionUserProfile{}).Where("id = ?", profiles[i].ID).Updates(map[string]any{
					"risk_grade": item.Grade, "risk_reason": item.PrimaryReason, "risk_assessed_at": item.AssessedAt.Unix(),
					"risk_policy": item.PolicyVersion, "updated_at": now,
				}).Error; err != nil {
					return err
				}
			}
		}
	}
	return nil
}

type retentionUserAggregate struct {
	install, pc, tokenTask, d1, d3, d7, paid bool
	spentMicros, paymentMicros               int64
}

type retentionLoginAggregate struct {
	UserID    int   `gorm:"column:user_id"`
	DayBucket int64 `gorm:"column:day_bucket"`
}

// loadRetentionDailyActiveUsers reads compact login and terminal-heartbeat
// projections needed for the bounded daily snapshot. The login query groups by
// account and local calendar day in the log database, while the heartbeat query
// uses the already-imported daily fact. No login rows are materialized and the
// admin page never scans a live activity table.
func loadRetentionDailyActiveUsers(ctx context.Context, fromInclusive, toExclusive time.Time, profiles []model.RetentionUserProfile) (map[string]int64, map[string]int64, error) {
	dailyActive := make(map[string]map[int]struct{})
	retainedActive := make(map[string]map[int]struct{})
	if !toExclusive.After(fromInclusive) {
		return make(map[string]int64), make(map[string]int64), nil
	}
	cohortByRelayID := make(map[int]string, len(profiles))
	for _, profile := range profiles {
		if profile.RelayUserID > 0 {
			cohortByRelayID[profile.RelayUserID] = profile.CohortDate
		}
	}
	if model.LOG_DB != nil {
		dayBucket, err := model.RetentionLogDayBucketExpressionForService()
		if err != nil {
			return nil, nil, err
		}
		aggregates := make([]retentionLoginAggregate, 0)
		if err := model.LOG_DB.WithContext(ctx).Model(&model.Log{}).
			Select("user_id, "+dayBucket+" AS day_bucket").
			Where("user_id > 0 AND type = ? AND created_at >= ? AND created_at < ?", model.LogTypeLogin, fromInclusive.Unix(), toExclusive.Unix()).
			Group("user_id, " + dayBucket).
			Scan(&aggregates).Error; err != nil {
			return nil, nil, err
		}
		for _, item := range aggregates {
			day := time.Unix(item.DayBucket*86400, 0).UTC().Format("2006-01-02")
			if dailyActive[day] == nil {
				dailyActive[day] = make(map[int]struct{})
				retainedActive[day] = make(map[int]struct{})
			}
			dailyActive[day][item.UserID] = struct{}{}
			// A missing profile is not treated as a same-day registration. It remains
			// visible in daily active and retained daily active until the next export
			// imports the account's registration identity.
			if cohortByRelayID[item.UserID] != day {
				retainedActive[day][item.UserID] = struct{}{}
			}
		}
	}
	answerIDs := make([]string, 0, len(profiles))
	profileByAnswerID := make(map[string]model.RetentionUserProfile, len(profiles))
	for _, profile := range profiles {
		if strings.TrimSpace(profile.AnswerUserID) == "" {
			continue
		}
		answerIDs = append(answerIDs, profile.AnswerUserID)
		profileByAnswerID[profile.AnswerUserID] = profile
	}
	if len(answerIDs) > 0 && model.DB != nil {
		activities := make([]model.RetentionUserActivityDaily, 0)
		if err := model.DB.WithContext(ctx).
			Where("answer_user_id IN ? AND business_date >= ? AND business_date < ? AND had_pc_heartbeat = ?",
				answerIDs, fromInclusive.In(retentionServiceLocation()).Format("2006-01-02"), toExclusive.In(retentionServiceLocation()).Format("2006-01-02"), true).
			Find(&activities).Error; err != nil {
			return nil, nil, err
		}
		for _, activity := range activities {
			profile, ok := profileByAnswerID[activity.AnswerUserID]
			if !ok || profile.RelayUserID <= 0 {
				continue
			}
			day := activity.BusinessDate
			if dailyActive[day] == nil {
				dailyActive[day] = make(map[int]struct{})
				retainedActive[day] = make(map[int]struct{})
			}
			dailyActive[day][profile.RelayUserID] = struct{}{}
			if profile.CohortDate != day {
				retainedActive[day][profile.RelayUserID] = struct{}{}
			}
		}
	}
	activeCounts, retainedCounts := make(map[string]int64, len(dailyActive)), make(map[string]int64, len(retainedActive))
	for day, users := range dailyActive {
		activeCounts[day] = int64(len(users))
		retainedCounts[day] = int64(len(retainedActive[day]))
	}
	return activeCounts, retainedCounts, nil
}

// loadRetentionAPIDailyActiveUsers counts users with a recorded request through
// the allowlisted model API routes. It deliberately reads the compact daily
// fact instead of terminal telemetry, so a resident watcher cannot make a
// user active in this alternate metric.
func loadRetentionAPIDailyActiveUsers(ctx context.Context, fromInclusive, toExclusive time.Time, profiles []model.RetentionUserProfile) (map[string]int64, map[string]int64, error) {
	activeByDay := make(map[string]map[int]struct{})
	retainedByDay := make(map[string]map[int]struct{})
	if !toExclusive.After(fromInclusive) || model.DB == nil {
		return map[string]int64{}, map[string]int64{}, nil
	}
	cohortByRelayID := make(map[int]string, len(profiles))
	relayIDs := make([]int, 0, len(profiles))
	for _, profile := range profiles {
		if profile.RelayUserID <= 0 {
			continue
		}
		cohortByRelayID[profile.RelayUserID] = profile.CohortDate
		relayIDs = append(relayIDs, profile.RelayUserID)
	}
	if len(relayIDs) == 0 {
		return map[string]int64{}, map[string]int64{}, nil
	}
	fromDate := fromInclusive.In(retentionServiceLocation()).Format("2006-01-02")
	toDate := toExclusive.In(retentionServiceLocation()).Format("2006-01-02")
	usage := make([]model.RetentionUsageDaily, 0)
	if err := model.DB.WithContext(ctx).
		Where("user_id IN ? AND business_date >= ? AND business_date < ? AND api_request_count > 0",
			relayIDs, fromDate, toDate).
		Find(&usage).Error; err != nil {
		return nil, nil, err
	}
	for _, item := range usage {
		if activeByDay[item.BusinessDate] == nil {
			activeByDay[item.BusinessDate] = make(map[int]struct{})
			retainedByDay[item.BusinessDate] = make(map[int]struct{})
		}
		activeByDay[item.BusinessDate][item.UserID] = struct{}{}
		if cohortByRelayID[item.UserID] != item.BusinessDate {
			retainedByDay[item.BusinessDate][item.UserID] = struct{}{}
		}
	}
	activeCounts := make(map[string]int64, len(activeByDay))
	retainedCounts := make(map[string]int64, len(retainedByDay))
	for day, users := range activeByDay {
		activeCounts[day] = int64(len(users))
		retainedCounts[day] = int64(len(retainedByDay[day]))
	}
	return activeCounts, retainedCounts, nil
}

func paymentCNYMicros(item *model.TopUp) (int64, bool) {
	currency := strings.ToUpper(strings.TrimSpace(item.PricingCurrency))
	if currency == "" && item.PaymentProvider == model.PaymentProviderEpay {
		currency = "CNY"
	}
	if currency != "CNY" {
		return 0, false
	}
	charged := decimal.NewFromFloat(item.Money)
	if item.PricingVersion > 0 {
		var err error
		charged, err = decimal.NewFromString(strings.TrimSpace(item.ChargedAmount))
		if err != nil {
			return 0, false
		}
	}
	refunded, err := decimal.NewFromString(strings.TrimSpace(item.RefundedChargedAmount))
	if err != nil && strings.TrimSpace(item.RefundedChargedAmount) != "" {
		return 0, false
	}
	return charged.Sub(refunded).Mul(decimal.NewFromInt(1_000_000)).Round(0).IntPart(), true
}

func retentionCashPaymentProviders() []string {
	return []string{
		model.PaymentProviderEpay,
		model.PaymentProviderStripe,
		model.PaymentProviderCreem,
		model.PaymentProviderWaffo,
		model.PaymentProviderWaffoPancake,
	}
}

func retentionPaymentCompletedAt(item *model.TopUp) int64 {
	if paidAt, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(item.PaymentPaidAt)); err == nil && !paidAt.IsZero() {
		return paidAt.Unix()
	}
	if item.CompleteTime > 0 {
		return item.CompleteTime
	}
	return item.CreateTime
}

type retentionActiveLoader func(context.Context, time.Time, time.Time, []model.RetentionUserProfile) (map[string]int64, map[string]int64, error)

func buildRetentionSnapshots(ctx context.Context, asOf time.Time, answerWatermark int64) (int, error) {
	return buildRetentionSnapshotsWithMetric(ctx, asOf, answerWatermark, model.RetentionMetricVersion, loadRetentionDailyActiveUsers)
}

func buildRetentionSnapshotsWithMetric(ctx context.Context, asOf time.Time, answerWatermark int64, metricVersion string, activeLoader retentionActiveLoader) (int, error) {
	location := retentionServiceLocation()
	asOf = time.Date(asOf.In(location).Year(), asOf.In(location).Month(), asOf.In(location).Day(), 0, 0, 0, 0, location)
	from := asOf.AddDate(0, 0, -retentionSnapshotDays+1)
	profiles := make([]model.RetentionUserProfile, 0)
	if err := model.DB.WithContext(ctx).Where("cohort_date >= ? AND cohort_date <= ?", from.Format("2006-01-02"), asOf.Format("2006-01-02")).Find(&profiles).Error; err != nil {
		return 0, err
	}
	answerIDs, relayIDs := make([]string, 0, len(profiles)), make([]int, 0, len(profiles))
	for i := range profiles {
		answerIDs = append(answerIDs, profiles[i].AnswerUserID)
		if profiles[i].RelayUserID > 0 {
			relayIDs = append(relayIDs, profiles[i].RelayUserID)
		}
	}
	activities := make([]model.RetentionUserActivityDaily, 0)
	if len(answerIDs) > 0 {
		if err := model.DB.WithContext(ctx).Where("answer_user_id IN ? AND business_date <= ?", answerIDs, asOf.Format("2006-01-02")).Find(&activities).Error; err != nil {
			return 0, err
		}
	}
	usage := make([]model.RetentionUsageDaily, 0)
	if len(relayIDs) > 0 {
		if err := model.DB.WithContext(ctx).Where("user_id IN ? AND business_date <= ?", relayIDs, asOf.Format("2006-01-02")).Find(&usage).Error; err != nil {
			return 0, err
		}
	}
	topups := make([]model.TopUp, 0)
	if len(relayIDs) > 0 {
		if err := model.DB.WithContext(ctx).Where("user_id IN ? AND payment_provider IN ? AND status = ?",
			relayIDs, retentionCashPaymentProviders(), common.TopUpStatusSuccess).Find(&topups).Error; err != nil {
			return 0, err
		}
	}
	activityByUser := make(map[string][]model.RetentionUserActivityDaily)
	for _, item := range activities {
		activityByUser[item.AnswerUserID] = append(activityByUser[item.AnswerUserID], item)
	}
	usageByUser := make(map[int][]model.RetentionUsageDaily)
	for _, item := range usage {
		usageByUser[item.UserID] = append(usageByUser[item.UserID], item)
	}
	topupByUser := make(map[int][]model.TopUp)
	for _, item := range topups {
		topupByUser[item.UserId] = append(topupByUser[item.UserId], item)
	}
	profilesByCohort := make(map[string][]model.RetentionUserProfile)
	for _, item := range profiles {
		profilesByCohort[item.CohortDate] = append(profilesByCohort[item.CohortDate], item)
	}
	dailyActiveUsers, retainedDailyActiveUsers, err := activeLoader(ctx, from, asOf.AddDate(0, 0, 1), profiles)
	if err != nil {
		return 0, err
	}

	computedAt, snapshots := common.GetTimestamp(), 0
	for day := from; !day.After(asOf); day = day.AddDate(0, 0, 1) {
		cohortKey := day.Format("2006-01-02")
		row := model.RetentionCohortDailySnapshot{CohortDate: cohortKey, AsOfDate: asOf.Format("2006-01-02"),
			Timezone: model.RetentionBusinessTimezone, MetricVersion: metricVersion, Complete: true,
			DailyActiveUsers: dailyActiveUsers[cohortKey], RetainedDailyActiveUsers: retainedDailyActiveUsers[cohortKey],
			AnswerWatermark: answerWatermark, ComputedAt: computedAt, CreatedAt: computedAt, UpdatedAt: computedAt}
		for _, profile := range profilesByCohort[cohortKey] {
			row.RegisteredUsers++
			switch profile.RiskGrade {
			case "A":
				row.RiskAUsers++
			case "B":
				row.RiskBUsers++
			case "C":
				row.RiskCUsers++
			case "D":
				row.RiskDUsers++
			default:
				row.RiskUnknownUsers++
			}
			agg := retentionUserAggregate{}
			for _, event := range activityByUser[profile.AnswerUserID] {
				if event.BusinessDate >= cohortKey && event.BusinessDate <= row.AsOfDate {
					agg.install = agg.install || event.HadInstallLog
					agg.pc = agg.pc || event.HadPCHeartbeat
				}
			}
			for _, daily := range usageByUser[profile.RelayUserID] {
				if daily.BusinessDate < cohortKey || daily.BusinessDate > row.AsOfDate {
					continue
				}
				active := daily.NetQuota > 0 || daily.PromptTokens+daily.CompletionTokens > 0
				agg.tokenTask = agg.tokenTask || active
				agg.spentMicros += daily.NetCNYMicros
				usageDay, _ := time.ParseInLocation("2006-01-02", daily.BusinessDate, location)
				offset := int(usageDay.Sub(day).Hours() / 24)
				if active && offset == 1 {
					agg.d1 = true
				}
				if active && offset == 3 {
					agg.d3 = true
				}
				if active && offset == 7 {
					agg.d7 = true
				}
			}
			for i := range topupByUser[profile.RelayUserID] {
				item := &topupByUser[profile.RelayUserID][i]
				completed := retentionPaymentCompletedAt(item)
				if completed < profile.RegisteredAt || completed >= asOf.AddDate(0, 0, 1).Unix() {
					continue
				}
				agg.paid = true
				if micros, ok := paymentCNYMicros(item); ok {
					agg.paymentMicros += micros
				} else {
					row.Complete = false
					row.SourceError = "non-CNY or invalid payment amount excluded from payment total"
				}
			}
			if agg.install {
				row.InstallLogUsers++
			}
			// A billed Token task is conclusive evidence that the terminal was
			// opened even when the later-added heartbeat projection is missing.
			if agg.pc || agg.tokenTask {
				row.PCOpenedUsers++
			}
			if agg.tokenTask {
				row.TokenTaskUsers++
			}
			if agg.spentMicros >= 4_500_000 {
				row.Spent45CNYUsers++
			}
			if agg.paid {
				row.PaidUsers++
			}
			row.NetPaymentCNYMicros += agg.paymentMicros
			if !day.AddDate(0, 0, 1).After(asOf) {
				row.D1EligibleUsers++
				if agg.d1 {
					row.D1RetainedUsers++
				}
			}
			if !day.AddDate(0, 0, 3).After(asOf) {
				row.D3EligibleUsers++
				if agg.d3 {
					row.D3RetainedUsers++
				}
			}
			if !day.AddDate(0, 0, 7).After(asOf) {
				row.D7EligibleUsers++
				if agg.d7 {
					row.D7RetainedUsers++
				}
			}
		}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "cohort_date"}, {Name: "as_of_date"}, {Name: "timezone"}, {Name: "metric_version"}},
			DoUpdates: clause.AssignmentColumns([]string{"registered_users", "daily_active_users", "retained_daily_active_users", "risk_a_users", "risk_b_users", "risk_c_users", "risk_d_users", "risk_unknown_users", "install_log_users", "pc_opened_users", "token_task_users", "spent_45_cny_users", "paid_users", "net_payment_cny_micros", "d1_retained_users", "d3_retained_users", "d7_retained_users", "d1_eligible_users", "d3_eligible_users", "d7_eligible_users", "complete", "source_error", "answer_watermark", "computed_at", "updated_at"}),
		}).Create(&row).Error; err != nil {
			return snapshots, err
		}
		snapshots++
	}
	return snapshots, nil
}

func buildPaymentRetentionSnapshots(ctx context.Context, asOf time.Time) (int, error) {
	location := retentionServiceLocation()
	asOf = time.Date(asOf.In(location).Year(), asOf.In(location).Month(), asOf.In(location).Day(), 0, 0, 0, 0, location)
	from := asOf.AddDate(0, 0, -retentionSnapshotDays+1)
	fromUnix, endUnix := from.Unix(), asOf.AddDate(0, 0, 1).Unix()

	topups := make([]model.TopUp, 0)
	paidAtStart := from.UTC().Format(time.RFC3339Nano)
	paidAtEnd := asOf.AddDate(0, 0, 1).UTC().Format(time.RFC3339Nano)
	if err := model.DB.WithContext(ctx).
		Where("payment_provider IN ? AND status = ?", retentionCashPaymentProviders(), common.TopUpStatusSuccess).
		Where("payment_paid_at >= ? AND payment_paid_at < ?", paidAtStart, paidAtEnd).
		Find(&topups).Error; err != nil {
		return 0, err
	}
	legacyCompletedTopups := make([]model.TopUp, 0)
	if err := model.DB.WithContext(ctx).
		Where("payment_provider IN ? AND status = ?", retentionCashPaymentProviders(), common.TopUpStatusSuccess).
		Where("complete_time >= ? AND complete_time < ?", fromUnix, endUnix).
		Find(&legacyCompletedTopups).Error; err != nil {
		return 0, err
	}
	legacyCreatedTopups := make([]model.TopUp, 0)
	if err := model.DB.WithContext(ctx).
		Where("payment_provider IN ? AND status = ?", retentionCashPaymentProviders(), common.TopUpStatusSuccess).
		Where("complete_time <= 0 AND create_time >= ? AND create_time < ?", fromUnix, endUnix).
		Find(&legacyCreatedTopups).Error; err != nil {
		return 0, err
	}
	topups = append(topups, legacyCompletedTopups...)
	topups = append(topups, legacyCreatedTopups...)

	usersByPaymentDay := make(map[string]map[int]struct{})
	userIDSet := make(map[int]struct{})
	for i := range topups {
		completedAt := retentionPaymentCompletedAt(&topups[i])
		if completedAt < fromUnix || completedAt >= endUnix || topups[i].UserId <= 0 {
			continue
		}
		day := time.Unix(completedAt, 0).In(location).Format("2006-01-02")
		if usersByPaymentDay[day] == nil {
			usersByPaymentDay[day] = make(map[int]struct{})
		}
		usersByPaymentDay[day][topups[i].UserId] = struct{}{}
		userIDSet[topups[i].UserId] = struct{}{}
	}

	userIDs := make([]int, 0, len(userIDSet))
	for userID := range userIDSet {
		userIDs = append(userIDs, userID)
	}
	type dailyRegistrationCount struct {
		CohortDate      string `gorm:"column:cohort_date"`
		RegisteredUsers int64  `gorm:"column:registered_users"`
	}
	registrationCounts := make([]dailyRegistrationCount, 0)
	if err := model.DB.WithContext(ctx).Model(new(model.RetentionUserProfile)).
		Select("cohort_date, COUNT(*) AS registered_users").
		Where("cohort_date >= ? AND cohort_date <= ?", from.Format("2006-01-02"), asOf.Format("2006-01-02")).
		Group("cohort_date").Scan(&registrationCounts).Error; err != nil {
		return 0, err
	}
	registeredByDay := make(map[string]int64, len(registrationCounts))
	for i := range registrationCounts {
		registeredByDay[registrationCounts[i].CohortDate] = registrationCounts[i].RegisteredUsers
	}
	usage := make([]model.RetentionUsageDaily, 0)
	if len(userIDs) > 0 {
		if err := model.DB.WithContext(ctx).
			Where("user_id IN ? AND business_date >= ? AND business_date <= ?", userIDs, from.Format("2006-01-02"), asOf.Format("2006-01-02")).
			Find(&usage).Error; err != nil {
			return 0, err
		}
	}
	activeByUserDay := make(map[int]map[string]bool)
	for i := range usage {
		if usage[i].NetQuota <= 0 && usage[i].PromptTokens+usage[i].CompletionTokens <= 0 {
			continue
		}
		if activeByUserDay[usage[i].UserID] == nil {
			activeByUserDay[usage[i].UserID] = make(map[string]bool)
		}
		activeByUserDay[usage[i].UserID][usage[i].BusinessDate] = true
	}

	computedAt, snapshots := common.GetTimestamp(), 0
	for day := from; !day.After(asOf); day = day.AddDate(0, 0, 1) {
		paymentDate := day.Format("2006-01-02")
		row := model.RetentionPaymentCohortDailySnapshot{
			PaymentDate: paymentDate, AsOfDate: asOf.Format("2006-01-02"),
			Timezone: model.RetentionBusinessTimezone, MetricVersion: model.RetentionPaymentMetricVersion,
			RegisteredUsers: registeredByDay[paymentDate],
			Complete:        true, ComputedAt: computedAt, CreatedAt: computedAt, UpdatedAt: computedAt,
		}
		users := usersByPaymentDay[paymentDate]
		row.PaidUsers = int64(len(users))
		for userID := range users {
			for _, retentionDay := range []struct {
				offset   int
				retained *int64
				eligible *int64
			}{
				{offset: 1, retained: &row.D1RetainedUsers, eligible: &row.D1EligibleUsers},
				{offset: 2, retained: &row.D2RetainedUsers, eligible: &row.D2EligibleUsers},
				{offset: 3, retained: &row.D3RetainedUsers, eligible: &row.D3EligibleUsers},
				{offset: 4, retained: &row.D4RetainedUsers, eligible: &row.D4EligibleUsers},
				{offset: 5, retained: &row.D5RetainedUsers, eligible: &row.D5EligibleUsers},
				{offset: 6, retained: &row.D6RetainedUsers, eligible: &row.D6EligibleUsers},
				{offset: 7, retained: &row.D7RetainedUsers, eligible: &row.D7EligibleUsers},
			} {
				target := day.AddDate(0, 0, retentionDay.offset)
				if target.After(asOf) {
					continue
				}
				*retentionDay.eligible++
				if activeByUserDay[userID][target.Format("2006-01-02")] {
					*retentionDay.retained++
				}
			}
		}
		if err := model.DB.WithContext(ctx).Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "payment_date"}, {Name: "as_of_date"}, {Name: "timezone"}, {Name: "metric_version"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"registered_users", "paid_users",
				"d1_retained_users", "d2_retained_users", "d3_retained_users", "d4_retained_users",
				"d5_retained_users", "d6_retained_users", "d7_retained_users",
				"d1_eligible_users", "d2_eligible_users", "d3_eligible_users", "d4_eligible_users",
				"d5_eligible_users", "d6_eligible_users", "d7_eligible_users",
				"complete", "source_error", "computed_at", "updated_at",
			}),
		}).Create(&row).Error; err != nil {
			return snapshots, err
		}
		snapshots++
	}
	return snapshots, nil
}

func BuildRetentionSnapshots(ctx context.Context, requestedAsOf string) (*RetentionSnapshotResult, error) {
	location := retentionServiceLocation()
	asOf := time.Now().In(location).AddDate(0, 0, -1)
	if strings.TrimSpace(requestedAsOf) != "" {
		parsed, err := time.ParseInLocation("2006-01-02", requestedAsOf, location)
		latestFullDay := time.Now().In(location).AddDate(0, 0, -1)
		latestFullDay = time.Date(latestFullDay.Year(), latestFullDay.Month(), latestFullDay.Day(), 0, 0, 0, 0, location)
		if err != nil || parsed.After(latestFullDay) {
			return nil, errors.New("invalid as_of_date")
		}
		asOf = parsed
	}
	fromDate, toDate := asOf.AddDate(0, 0, -retentionSnapshotDays+1).Format("2006-01-02"), asOf.Format("2006-01-02")
	registrations := make([]answerRegistrationFact, 0)
	activities := make([]answerActivityFact, 0)
	registrationWatermark, err := fetchRetentionFacts(ctx, "registrations", fromDate, toDate, &registrations)
	if err != nil {
		return nil, err
	}
	activityWatermark, err := fetchRetentionFacts(ctx, "activities", fromDate, toDate, &activities)
	if err != nil {
		return nil, err
	}
	// Registration identity and PC activity are independently useful facts. Persist
	// them before the more expensive risk backfill so a risk export timeout cannot
	// leave email, display name, or heartbeat projections stale.
	if err = importRetentionFacts(ctx, registrations, activities, nil); err != nil {
		return nil, err
	}
	risks, riskWatermark, err := fetchRetentionRiskFactsByDay(ctx, fromDate, toDate, fetchRetentionFacts)
	if err != nil {
		return nil, err
	}
	watermark := registrationWatermark
	if activityWatermark > watermark {
		watermark = activityWatermark
	}
	if riskWatermark > watermark {
		watermark = riskWatermark
	}
	if err = importRetentionFacts(ctx, nil, nil, risks); err != nil {
		return nil, err
	}
	usageDays, err := model.BackfillRetentionUsageDailiesFromLogs(
		ctx,
		asOf.AddDate(0, 0, -retentionFactKeepDays),
		asOf.AddDate(0, 0, 1),
	)
	if err != nil {
		return nil, err
	}
	cohorts, err := buildRetentionSnapshotsWithMetric(ctx, asOf, watermark, model.RetentionMetricVersion, loadRetentionDailyActiveUsers)
	if err != nil {
		return nil, err
	}
	apiCohorts, err := buildRetentionSnapshotsWithMetric(ctx, asOf, watermark, model.RetentionAPIActivityMetricVersion, loadRetentionAPIDailyActiveUsers)
	if err != nil {
		return nil, err
	}
	cohorts += apiCohorts
	paymentCohorts, err := buildPaymentRetentionSnapshots(ctx, asOf)
	if err != nil {
		return nil, err
	}
	if err = pruneRetentionFacts(ctx, asOf); err != nil {
		return nil, err
	}
	return &RetentionSnapshotResult{AsOfDate: toDate, Cohorts: cohorts, PaymentCohorts: paymentCohorts, UsageDays: usageDays, Registrations: len(registrations), Activities: len(activities), RiskAssessments: len(risks), AnswerWatermark: watermark}, nil
}

func pruneRetentionFacts(ctx context.Context, asOf time.Time) error {
	cutoffDate := asOf.AddDate(0, 0, -retentionFactKeepDays).Format("2006-01-02")
	cutoffTimestamp := asOf.AddDate(0, 0, -retentionFactKeepDays).Unix()
	return model.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, item := range []struct {
			model any
			where string
			value any
		}{
			{model: &model.RetentionUsageEvent{}, where: "business_date < ?", value: cutoffDate},
			{model: &model.RetentionUsageDaily{}, where: "business_date < ?", value: cutoffDate},
			{model: &model.RetentionUserActivityDaily{}, where: "business_date < ?", value: cutoffDate},
			{model: &model.RetentionUserProfile{}, where: "cohort_date < ?", value: cutoffDate},
			{model: &model.RetentionCohortDailySnapshot{}, where: "cohort_date < ?", value: cutoffDate},
			{model: &model.RetentionPaymentCohortDailySnapshot{}, where: "payment_date < ?", value: cutoffDate},
			{model: &model.RetentionRiskAssessment{}, where: "assessed_at < ?", value: cutoffTimestamp},
		} {
			if err := tx.Where(item.where, item.value).Delete(item.model).Error; err != nil {
				return err
			}
		}
		return nil
	})
}
