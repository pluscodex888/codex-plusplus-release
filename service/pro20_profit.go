package service

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
)

const (
	Pro20MonthlyCostCNY       = 1600.0
	Pro20WeeklyCostCNY        = 400.0
	PlusMonthlyCostCNY        = 107.0
	PlusWeeklyCostCNY         = PlusMonthlyCostCNY / 4
	XAIMonthlyCostCNY         = 180.0
	XAIWeeklyCostCNY          = 45.0
	AntigravityMonthlyCostCNY = 10.0
	AntigravityWeeklyCostCNY  = 2.5
	Pro20MaxCardWeight        = 100
	Pro20TrackingStartOption  = "Pro20ProfitTrackingStartAt"
)

type pro20RelayQuotaCard struct {
	Provider          string     `json:"provider"`
	CredentialValid   bool       `json:"credential_valid"`
	TestCard          bool       `json:"test_card"`
	CardID            string     `json:"card_id"`
	Name              string     `json:"name"`
	PlanType          string     `json:"plan_type"`
	WeeklyUsedPercent *float64   `json:"weekly_used_percent"`
	WeeklyResetAt     *time.Time `json:"weekly_reset_at"`
	ResetCredits      *int       `json:"reset_credits"`
	ObservedAt        *time.Time `json:"observed_at"`
	SourceEpoch       string     `json:"source_epoch"`
	SourceSequence    int64      `json:"source_sequence"`
	CumulativePercent float64    `json:"cumulative_percent"`
	SourceResetCount  int64      `json:"source_reset_count"`
	LastResetKind     string     `json:"last_reset_kind"`
	LastResetBefore   float64    `json:"last_reset_before"`
	LastResetAfter    float64    `json:"last_reset_after"`
	QuotaSource       string     `json:"quota_source"`
	RefreshError      string     `json:"refresh_error"`
	Priority          int        `json:"priority"`
	Weight            int        `json:"weight"`
	Disabled          bool       `json:"disabled"`
	Unavailable       bool       `json:"unavailable"`
}

type pro20RelayQuotaResponse struct {
	Cards []pro20RelayQuotaCard `json:"cards"`
}

type Pro20QuotaObservation struct {
	Provider          string
	CredentialValid   bool
	TestCard          bool
	CardID            string
	CardName          string
	PlanType          string
	WeeklyUsedPercent *float64
	WeeklyResetAt     int64
	ResetCredits      *int
	ObservedAt        int64
	SourceEpoch       string
	SourceSequence    int64
	CumulativePercent float64
	SourceResetCount  int64
	LastResetKind     string
	LastResetBefore   float64
	LastResetAfter    float64
	QuotaSource       string
	RefreshError      string
	Priority          int
	Weight            int
	Disabled          bool
	Unavailable       bool
}

type Pro20ScanSummary struct {
	Scanned   int      `json:"scanned"`
	Saved     int      `json:"saved"`
	Unchanged int      `json:"unchanged"`
	Failed    int      `json:"failed"`
	Errors    []string `json:"errors,omitempty"`
}

func UpdatePro20CardWeight(ctx context.Context, cardID string, weight int) error {
	cardID = strings.TrimSpace(cardID)
	if cardID == "" {
		return errors.New("invalid Pro20 card id")
	}
	if weight < 1 || weight > Pro20MaxCardWeight {
		return fmt.Errorf("Pro20 card weight must be between 1 and %d", Pro20MaxCardWeight)
	}
	secret := strings.TrimSpace(os.Getenv("ANSWER_POOL_HEALTH_SECRET"))
	if secret == "" {
		return errors.New("relay quota snapshots are not configured")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL")), "/")
	if baseURL == "" {
		baseURL = "http://cli-proxy-api:8317"
	}
	body, err := common.Marshal(map[string]int{"weight": weight})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPatch, baseURL+"/v0/internal/answer/codex-cards/"+url.PathEscape(cardID)+"/weight", strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Answer-Pool-Secret", secret)
	response, err := (&http.Client{Timeout: 5 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("update relay card weight: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("update relay card weight returned HTTP %d", response.StatusCode)
	}
	return nil
}

type Pro20RevenuePart struct {
	Name       string  `json:"name"`
	RevenueCNY float64 `json:"revenue_cny"`
	Share      float64 `json:"share"`
}

type Pro20PeriodMetrics struct {
	StartAt        int64   `json:"start_at"`
	EndAt          int64   `json:"end_at"`
	RevenueCNY     float64 `json:"revenue_cny"`
	CostCNY        float64 `json:"cost_cny"`
	GrossProfitCNY float64 `json:"gross_profit_cny"`
	GrossMargin    float64 `json:"gross_margin"`
	ActiveUsers    int     `json:"active_users"`
	RequestCount   int     `json:"request_count"`
}

type CardCostBaseline struct {
	Provider       string  `json:"provider"`
	MonthlyCostCNY float64 `json:"monthly_cost_cny"`
	WeeklyCostCNY  float64 `json:"weekly_cost_cny"`
}

type Pro20ProfitReport struct {
	CardCostBaselines  []CardCostBaseline          `json:"card_cost_baselines"`
	CostPendingCards   int                         `json:"cost_pending_cards"`
	GeneratedAt        int64                       `json:"generated_at"`
	TrackingStartAt    int64                       `json:"tracking_start_at"`
	StartAt            int64                       `json:"start_at"`
	EndAt              int64                       `json:"end_at"`
	Granularity        string                      `json:"granularity"`
	MonthlyCostCNY     float64                     `json:"monthly_cost_cny"`
	WeeklyCostCNY      float64                     `json:"weekly_cost_cny"`
	PlusMonthlyCostCNY float64                     `json:"plus_monthly_cost_cny"`
	PlusWeeklyCostCNY  float64                     `json:"plus_weekly_cost_cny"`
	Current            Pro20PeriodMetrics          `json:"current"`
	PreviousHour       Pro20PeriodMetrics          `json:"previous_hour"`
	Today              Pro20PeriodMetrics          `json:"today"`
	TodayForecast      Pro20PeriodMetrics          `json:"today_forecast"`
	Hourly             []Pro20PeriodMetrics        `json:"hourly"`
	Daily              []Pro20PeriodMetrics        `json:"daily"`
	Models             []Pro20RevenuePart          `json:"models"`
	ReasoningEfforts   []Pro20RevenuePart          `json:"reasoning_efforts"`
	RevenueComposition []Pro20RevenuePart          `json:"revenue_composition"`
	LatestCards        []*model.Pro20QuotaSnapshot `json:"latest_cards"`
}

func pro20TrackingStartAt() int64 {
	common.OptionMapRWMutex.RLock()
	raw := common.OptionMap[Pro20TrackingStartOption]
	common.OptionMapRWMutex.RUnlock()
	value, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || value < 0 {
		return 0
	}
	return value
}

func clampPro20PeriodStart(startAt, endAt, trackingStartAt int64) int64 {
	if trackingStartAt <= startAt {
		return startAt
	}
	if trackingStartAt >= endAt {
		return endAt
	}
	return trackingStartAt
}

type pro20RevenueWeights struct {
	Input  float64
	Output float64
	Cache  float64
	Image  float64
	Other  float64
}

func pro20AnyFloat(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case string:
		var parsed float64
		_, _ = fmt.Sscanf(v, "%f", &parsed)
		return parsed
	default:
		return 0
	}
}

func pro20AnyBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case string:
		return strings.EqualFold(v, "true")
	default:
		return false
	}
}

func pro20LogOther(raw string) map[string]any {
	if strings.TrimSpace(raw) == "" {
		return map[string]any{}
	}
	var other map[string]any
	if common.Unmarshal([]byte(raw), &other) != nil || other == nil {
		return map[string]any{}
	}
	return other
}

type pro20ReceivableKey struct {
	UserID    int
	Reference string
	EventType string
}

func pro20BillingReference(log model.Pro20BillingLog, other map[string]any) (string, string) {
	source, _ := other["billing_source"].(string)
	source = strings.ToLower(strings.TrimSpace(source))
	if reference, ok := other["billing_reference"].(string); ok && strings.TrimSpace(reference) != "" {
		return source, strings.TrimSpace(reference)
	}
	if strings.TrimSpace(log.RequestID) != "" {
		return source, strings.TrimSpace(log.RequestID)
	}
	if taskID, ok := other["task_id"].(string); ok {
		return source, strings.TrimSpace(taskID)
	}
	return source, ""
}

// attachPro20ReceivableQuota projects only proven paid consumption onto each
// billing log. Gift buckets have no paid-account debit transaction, regardless
// of whether they came from registration, device rewards, redemption codes,
// red packets, or creative-coin exchange, so their contribution is zero.
func attachPro20ReceivableQuota(logs []model.Pro20BillingLog, events []model.Pro20PaidQuotaEvent) {
	logGroups := make(map[pro20ReceivableKey][]int)
	for index := range logs {
		logs[index].ReceivableQuota = 0
		other := pro20LogOther(logs[index].Other)
		source, reference := pro20BillingReference(logs[index], other)
		if source == BillingSourceSubscription {
			logs[index].ReceivableQuota = logs[index].Quota
			continue
		}
		if reference == "" || logs[index].Quota <= 0 {
			continue
		}
		eventType := model.QuotaEventDebit
		if logs[index].Type == model.LogTypeRefund {
			eventType = model.QuotaEventRefund
		}
		key := pro20ReceivableKey{UserID: logs[index].UserID, Reference: reference, EventType: eventType}
		logGroups[key] = append(logGroups[key], index)
	}

	paidByGroup := make(map[pro20ReceivableKey]int)
	for _, event := range events {
		reference := strings.TrimSpace(event.SourceKey)
		if reference == "" {
			continue
		}
		amount := 0
		switch event.EventType {
		case model.QuotaEventDebit:
			if event.QuotaDelta < 0 {
				amount = -event.QuotaDelta
			}
		case model.QuotaEventRefund:
			if event.QuotaDelta > 0 {
				amount = event.QuotaDelta
			}
		}
		if amount > 0 {
			paidByGroup[pro20ReceivableKey{UserID: event.UserID, Reference: reference, EventType: event.EventType}] += amount
		}
	}

	for key, indexes := range logGroups {
		paid := paidByGroup[key]
		totalQuota := 0
		for _, index := range indexes {
			totalQuota += logs[index].Quota
		}
		if paid > totalQuota {
			paid = totalQuota
		}
		remainingPaid, remainingQuota := paid, totalQuota
		for _, index := range indexes {
			if remainingPaid <= 0 || remainingQuota <= 0 {
				break
			}
			allocated := remainingPaid * logs[index].Quota / remainingQuota
			if allocated > logs[index].Quota {
				allocated = logs[index].Quota
			}
			logs[index].ReceivableQuota = allocated
			remainingPaid -= allocated
			remainingQuota -= logs[index].Quota
		}
	}
}

func calculatePro20RevenueWeights(log model.Pro20BillingLog, other map[string]any) pro20RevenueWeights {
	if pro20AnyBool(other["image"]) || pro20AnyBool(other["image_generation_call"]) {
		return pro20RevenueWeights{Image: 1}
	}
	if pro20AnyBool(other["is_task"]) {
		requestPath, _ := other["request_path"].(string)
		if strings.Contains(strings.ToLower(requestPath), "image") {
			return pro20RevenueWeights{Image: 1}
		}
		return pro20RevenueWeights{Other: 1}
	}

	promptTokens := float64(log.PromptTokens)
	completionTokens := float64(log.CompletionTokens)
	cacheReadTokens := pro20AnyFloat(other["cache_tokens"])
	cacheWriteTokens := pro20AnyFloat(other["cache_write_tokens"])
	imageTokens := pro20AnyFloat(other["image_output"])
	inputTokens := promptTokens - cacheReadTokens - cacheWriteTokens - imageTokens
	if inputTokens < 0 {
		inputTokens = 0
	}

	completionRatio := pro20AnyFloat(other["completion_ratio"])
	if completionRatio <= 0 {
		completionRatio = 1
	}
	cacheRatio := pro20AnyFloat(other["cache_ratio"])
	if cacheRatio <= 0 {
		cacheRatio = 1
	}
	cacheWriteRatio := pro20AnyFloat(other["cache_creation_ratio"])
	if cacheWriteRatio <= 0 {
		cacheWriteRatio = 1
	}
	imageRatio := pro20AnyFloat(other["image_ratio"])
	if imageRatio <= 0 {
		imageRatio = 1
	}

	weights := pro20RevenueWeights{
		Input: inputTokens, Output: completionTokens * completionRatio,
		Cache: cacheReadTokens*cacheRatio + cacheWriteTokens*cacheWriteRatio,
		Image: imageTokens * imageRatio,
	}
	if weights.Input+weights.Output+weights.Cache+weights.Image == 0 {
		weights.Other = 1
	}
	return weights
}

func allocatePro20Revenue(revenue float64, weights pro20RevenueWeights) map[string]float64 {
	totalWeight := weights.Input + weights.Output + weights.Cache + weights.Image + weights.Other
	if totalWeight <= 0 {
		return map[string]float64{"other": revenue}
	}
	return map[string]float64{
		"input":  revenue * weights.Input / totalWeight,
		"output": revenue * weights.Output / totalWeight,
		"cache":  revenue * weights.Cache / totalWeight,
		"image":  revenue * weights.Image / totalWeight,
		"other":  revenue * weights.Other / totalWeight,
	}
}

func clampPro20Percent(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Max(0, math.Min(100, value))
}

func pro20PlanIsFree(planType string) bool {
	return strings.EqualFold(strings.TrimSpace(planType), "free")
}

func providerWeeklyCostCNY(provider, planType string) float64 {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case "xai":
		return XAIWeeklyCostCNY
	case "antigravity":
		return AntigravityWeeklyCostCNY
	case "", "codex":
		return cardWeeklyCostCNY(planType)
	default:
		return 0
	}
}

func cardWeeklyCostCNY(planType string) float64 {
	switch strings.ToLower(strings.TrimSpace(planType)) {
	case "free":
		return 0
	case "plus":
		return PlusWeeklyCostCNY
	default:
		return Pro20WeeklyCostCNY
	}
}

// Older Plus snapshots used the Pro20 baseline. Correct their report projection
// from the recorded usage delta without rewriting the historical observations.
func cardSnapshotCostCNY(snapshot *model.Pro20QuotaSnapshot) float64 {
	if (snapshot.Provider == "" || snapshot.Provider == "codex") && pro20PlanIsFree(snapshot.PlanType) {
		return 0
	}
	if snapshot.Provider == "xai" || snapshot.Provider == "antigravity" || strings.EqualFold(strings.TrimSpace(snapshot.PlanType), "plus") {
		if snapshot.DeltaPercent < 0 || math.IsNaN(snapshot.DeltaPercent) || math.IsInf(snapshot.DeltaPercent, 0) {
			return 0
		}
		return snapshot.DeltaPercent / 100 * providerWeeklyCostCNY(snapshot.Provider, snapshot.PlanType)
	}
	return snapshot.CostCNY
}

func calculatePro20Snapshot(previous *model.Pro20QuotaSnapshot, observation Pro20QuotaObservation, sampledAt int64) *model.Pro20QuotaSnapshot {
	snapshot := &model.Pro20QuotaSnapshot{
		CardID: observation.CardID, CardName: observation.CardName, SampledAt: sampledAt,
		Provider:   strings.ToLower(strings.TrimSpace(observation.Provider)),
		ObservedAt: observation.ObservedAt, Observed: observation.WeeklyUsedPercent != nil,
		QuotaSource: observation.QuotaSource, RefreshError: observation.RefreshError,
		SourceEpoch: observation.SourceEpoch, SourceSequence: observation.SourceSequence,
		CumulativePercent: observation.CumulativePercent, SourceResetCount: observation.SourceResetCount,
		PlanType: observation.PlanType, WeeklyResetAt: observation.WeeklyResetAt,
		ResetCredits: observation.ResetCredits, ResetKind: model.Pro20ResetKindNone,
		Priority: observation.Priority, Weight: observation.Weight,
		Disabled: observation.Disabled, Unavailable: observation.Unavailable,
	}
	if snapshot.Provider == "" && previous != nil {
		snapshot.Provider = previous.Provider
	}
	if observation.WeeklyUsedPercent == nil {
		if previous != nil {
			snapshot.Observed = previous.Observed
			snapshot.WeeklyUsedPercent = previous.WeeklyUsedPercent
			snapshot.WeeklyResetAt = previous.WeeklyResetAt
			snapshot.ResetCredits = previous.ResetCredits
			snapshot.PlanType = previous.PlanType
			snapshot.ObservedAt = previous.ObservedAt
			if snapshot.QuotaSource == "" {
				snapshot.QuotaSource = previous.QuotaSource
			}
		}
		return snapshot
	}
	currentPercent := clampPro20Percent(*observation.WeeklyUsedPercent)
	if strings.TrimSpace(snapshot.PlanType) == "" && previous != nil {
		snapshot.PlanType = previous.PlanType
	}
	snapshot.WeeklyUsedPercent = currentPercent
	if previous == nil {
		return snapshot
	}

	snapshot.PreviousUsedPercent = previous.WeeklyUsedPercent
	snapshot.PreviousResetAt = previous.WeeklyResetAt
	snapshot.PreviousResetCredits = previous.ResetCredits
	if (snapshot.Provider == "" || snapshot.Provider == "codex") && pro20PlanIsFree(snapshot.PlanType) {
		return snapshot
	}
	weeklyCost := providerWeeklyCostCNY(snapshot.Provider, snapshot.PlanType)
	if observation.SourceEpoch != "" && observation.SourceEpoch == previous.SourceEpoch &&
		observation.SourceSequence > previous.SourceSequence && observation.CumulativePercent >= previous.CumulativePercent &&
		!math.IsInf(observation.CumulativePercent, 0) && !math.IsNaN(observation.CumulativePercent) &&
		!math.IsInf(previous.CumulativePercent, 0) && !math.IsNaN(previous.CumulativePercent) {
		snapshot.DeltaPercent = observation.CumulativePercent - previous.CumulativePercent
		snapshot.CostCNY = snapshot.DeltaPercent / 100 * weeklyCost
		if observation.SourceResetCount > previous.SourceResetCount {
			snapshot.ResetKind = observation.LastResetKind
			if snapshot.ResetKind == "" {
				snapshot.ResetKind = model.Pro20ResetKindWeekly
			}
			snapshot.ResetBeforePercent = observation.LastResetBefore
			snapshot.ResetAfterPercent = observation.LastResetAfter
		}
		return snapshot
	}
	delta := currentPercent - previous.WeeklyUsedPercent
	manualReset := observation.ResetCredits != nil && previous.ResetCredits != nil && *observation.ResetCredits < *previous.ResetCredits
	weeklyReset := observation.WeeklyResetAt > previous.WeeklyResetAt && currentPercent < previous.WeeklyUsedPercent
	if manualReset || weeklyReset {
		snapshot.ResetBeforePercent = previous.WeeklyUsedPercent
		snapshot.ResetAfterPercent = currentPercent
		snapshot.DeltaPercent = currentPercent
		if manualReset {
			snapshot.ResetKind = model.Pro20ResetKindManual
		} else {
			snapshot.ResetKind = model.Pro20ResetKindWeekly
		}
		snapshot.CostCNY = snapshot.DeltaPercent / 100 * weeklyCost
		return snapshot
	}
	if delta >= 0 {
		snapshot.DeltaPercent = delta
		snapshot.CostCNY = delta / 100 * weeklyCost
		return snapshot
	}

	snapshot.ResetBeforePercent = previous.WeeklyUsedPercent
	snapshot.ResetAfterPercent = currentPercent
	switch {
	default:
		snapshot.ResetKind = model.Pro20ResetKindCorrection
	}
	snapshot.CostCNY = snapshot.DeltaPercent / 100 * weeklyCost
	return snapshot
}

func FetchPro20Observations(ctx context.Context) ([]Pro20QuotaObservation, error) {
	return fetchPro20RelayObservations(ctx)
}

func fetchPro20RelayObservations(ctx context.Context) ([]Pro20QuotaObservation, error) {
	secret := strings.TrimSpace(os.Getenv("ANSWER_POOL_HEALTH_SECRET"))
	if secret == "" {
		return nil, errors.New("relay quota snapshots are not configured")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL")), "/")
	if baseURL == "" {
		baseURL = "http://cli-proxy-api:8317"
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/v0/internal/answer/codex-quota-snapshots", nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("X-Answer-Pool-Secret", secret)
	response, err := (&http.Client{Timeout: 30 * time.Second}).Do(request)
	if err != nil {
		return nil, fmt.Errorf("read relay quota snapshots: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("relay quota snapshots returned HTTP %d", response.StatusCode)
	}
	payload := pro20RelayQuotaResponse{}
	if err = common.DecodeJson(response.Body, &payload); err != nil {
		return nil, fmt.Errorf("decode relay quota snapshots: %w", err)
	}
	observations := make([]Pro20QuotaObservation, 0, len(payload.Cards))
	for _, card := range payload.Cards {
		observation := Pro20QuotaObservation{
			CardID: card.CardID, CardName: card.Name, PlanType: card.PlanType, Provider: card.Provider,
			WeeklyUsedPercent: card.WeeklyUsedPercent, ResetCredits: card.ResetCredits,
			Priority: card.Priority, Weight: card.Weight,
			Disabled: card.Disabled, Unavailable: card.Unavailable, CredentialValid: card.CredentialValid, TestCard: card.TestCard,
			SourceEpoch: card.SourceEpoch, SourceSequence: card.SourceSequence,
			CumulativePercent: card.CumulativePercent, SourceResetCount: card.SourceResetCount,
			LastResetKind: card.LastResetKind, LastResetBefore: card.LastResetBefore, LastResetAfter: card.LastResetAfter,
			QuotaSource: card.QuotaSource, RefreshError: card.RefreshError,
		}
		if card.WeeklyResetAt != nil {
			observation.WeeklyResetAt = card.WeeklyResetAt.Unix()
		}
		if card.ObservedAt != nil {
			observation.ObservedAt = card.ObservedAt.Unix()
		}
		observations = append(observations, observation)
	}
	return observations, nil
}

func ScanPro20Quota(ctx context.Context) (Pro20ScanSummary, error) {
	observations, err := FetchPro20Observations(ctx)
	if err != nil {
		return Pro20ScanSummary{}, err
	}
	summary := Pro20ScanSummary{Scanned: len(observations)}
	for _, observation := range observations {
		previous, previousErr := model.GetLatestPro20QuotaSnapshot(ctx, observation.CardID)
		if previousErr != nil && !errors.Is(previousErr, gorm.ErrRecordNotFound) {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("card %s: %v", observation.CardID, previousErr))
			continue
		}
		if previous != nil && observation.ObservedAt <= previous.ObservedAt &&
			observation.QuotaSource == previous.QuotaSource && observation.RefreshError == previous.RefreshError &&
			observation.Provider == previous.Provider && observation.PlanType == previous.PlanType &&
			observation.Priority == previous.Priority && observation.Weight == previous.Weight &&
			observation.Disabled == previous.Disabled && observation.Unavailable == previous.Unavailable {
			summary.Unchanged++
			continue
		}
		snapshot := calculatePro20Snapshot(previous, observation, time.Now().Unix())
		if err := model.CreatePro20QuotaSnapshot(ctx, snapshot); err != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("card %s: %v", observation.CardID, err))
			continue
		}
		summary.Saved++
	}
	return summary, nil
}

func quotaToCNY(quota int) float64 {
	if common.QuotaPerUnit <= 0 {
		return 0
	}
	return float64(quota) / common.QuotaPerUnit * operation_setting.USDExchangeRate
}

func pro20Period(logs []model.Pro20BillingLog, snapshots []*model.Pro20QuotaSnapshot, startAt, endAt int64) Pro20PeriodMetrics {
	metrics := Pro20PeriodMetrics{StartAt: startAt, EndAt: endAt}
	users := make(map[int]struct{})
	for _, log := range logs {
		if log.CreatedAt < startAt || log.CreatedAt >= endAt {
			continue
		}
		sign := 1.0
		if log.Type == model.LogTypeRefund {
			sign = -1
		} else {
			metrics.RequestCount++
			users[log.UserID] = struct{}{}
		}
		metrics.RevenueCNY += sign * quotaToCNY(log.ReceivableQuota)
	}
	for _, snapshot := range snapshots {
		if snapshot.SampledAt >= startAt && snapshot.SampledAt < endAt {
			metrics.CostCNY += cardSnapshotCostCNY(snapshot)
		}
	}
	metrics.ActiveUsers = len(users)
	metrics.GrossProfitCNY = metrics.RevenueCNY - metrics.CostCNY
	if metrics.RevenueCNY != 0 {
		metrics.GrossMargin = metrics.GrossProfitCNY / metrics.RevenueCNY
	}
	return metrics
}

func pro20Buckets(logs []model.Pro20BillingLog, snapshots []*model.Pro20QuotaSnapshot, startAt, endAt int64, size time.Duration) []Pro20PeriodMetrics {
	if endAt <= startAt || size <= 0 {
		return []Pro20PeriodMetrics{}
	}
	buckets := make([]Pro20PeriodMetrics, 0)
	for cursor := startAt; cursor < endAt; cursor += int64(size.Seconds()) {
		bucketEnd := cursor + int64(size.Seconds())
		if bucketEnd > endAt {
			bucketEnd = endAt
		}
		buckets = append(buckets, pro20Period(logs, snapshots, cursor, bucketEnd))
	}
	return buckets
}

func pro20RevenueParts(values map[string]float64, total float64) []Pro20RevenuePart {
	parts := make([]Pro20RevenuePart, 0, len(values))
	for name, revenue := range values {
		share := 0.0
		if total != 0 {
			share = revenue / total
		}
		parts = append(parts, Pro20RevenuePart{Name: name, RevenueCNY: revenue, Share: share})
	}
	sort.Slice(parts, func(i, j int) bool {
		return math.Abs(parts[i].RevenueCNY) > math.Abs(parts[j].RevenueCNY)
	})
	return parts
}

func buildPro20Dimensions(logs []model.Pro20BillingLog, startAt, endAt int64) ([]Pro20RevenuePart, []Pro20RevenuePart, []Pro20RevenuePart) {
	models := make(map[string]float64)
	reasoning := make(map[string]float64)
	composition := map[string]float64{"input": 0, "output": 0, "cache": 0, "image": 0, "other": 0}
	totalRevenue := 0.0
	for _, log := range logs {
		if log.CreatedAt < startAt || log.CreatedAt >= endAt {
			continue
		}
		sign := 1.0
		if log.Type == model.LogTypeRefund {
			sign = -1
		}
		revenue := sign * quotaToCNY(log.ReceivableQuota)
		totalRevenue += revenue
		modelName := strings.TrimSpace(log.ModelName)
		if modelName == "" {
			modelName = "unknown"
		}
		models[modelName] += revenue
		other := pro20LogOther(log.Other)
		effort, _ := other["reasoning_effort"].(string)
		if strings.TrimSpace(effort) == "" {
			effort = "standard"
		}
		reasoning[effort] += revenue
		for name, value := range allocatePro20Revenue(revenue, calculatePro20RevenueWeights(log, other)) {
			composition[name] += value
		}
	}
	return pro20RevenueParts(models, totalRevenue), pro20RevenueParts(reasoning, totalRevenue), pro20RevenueParts(composition, totalRevenue)
}

func BuildPro20ProfitReport(ctx context.Context, startAt, endAt int64, granularity string) (*Pro20ProfitReport, error) {
	now := time.Now()
	if endAt <= 0 || endAt > now.Unix() {
		endAt = now.Unix()
	}
	if startAt <= 0 || startAt >= endAt {
		startAt = now.Add(-7 * 24 * time.Hour).Unix()
	}
	if granularity != "day" {
		granularity = "hour"
	}
	trackingStartAt := pro20TrackingStartAt()
	startAt = clampPro20PeriodStart(startAt, endAt, trackingStartAt)

	currentHour := now.Truncate(time.Hour)
	previousHourStart := currentHour.Add(-time.Hour).Unix()
	previousHourEnd := currentHour.Unix()
	todayStartTime := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	todayStart := todayStartTime.Unix()
	previousHourStart = clampPro20PeriodStart(previousHourStart, previousHourEnd, trackingStartAt)
	todayStart = clampPro20PeriodStart(todayStart, endAt, trackingStartAt)
	loadStart := min(startAt, previousHourStart, todayStart)

	logs, err := model.GetPro20BillingLogs(ctx, loadStart, endAt)
	if err != nil {
		return nil, err
	}
	paidEvents, err := model.GetPro20PaidQuotaEvents(ctx, loadStart, endAt)
	if err != nil {
		return nil, err
	}
	attachPro20ReceivableQuota(logs, paidEvents)
	snapshots, err := model.GetPro20QuotaSnapshots(ctx, loadStart, endAt)
	if err != nil {
		return nil, err
	}
	latestCards, err := model.GetLatestPro20QuotaSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	for _, card := range latestCards {
		card.CostCNY = cardSnapshotCostCNY(card)
	}
	models, efforts, composition := buildPro20Dimensions(logs, startAt, endAt)
	report := &Pro20ProfitReport{
		CardCostBaselines: []CardCostBaseline{
			{Provider: "xai", MonthlyCostCNY: XAIMonthlyCostCNY, WeeklyCostCNY: XAIWeeklyCostCNY},
			{Provider: "antigravity", MonthlyCostCNY: AntigravityMonthlyCostCNY, WeeklyCostCNY: AntigravityWeeklyCostCNY},
		},
		GeneratedAt: now.Unix(), TrackingStartAt: trackingStartAt,
		StartAt: startAt, EndAt: endAt, Granularity: granularity,
		MonthlyCostCNY: Pro20MonthlyCostCNY, WeeklyCostCNY: Pro20WeeklyCostCNY,
		PlusMonthlyCostCNY: PlusMonthlyCostCNY, PlusWeeklyCostCNY: PlusWeeklyCostCNY,
		Current:      pro20Period(logs, snapshots, startAt, endAt),
		PreviousHour: pro20Period(logs, snapshots, previousHourStart, previousHourEnd),
		Today:        pro20Period(logs, snapshots, todayStart, endAt),
		Models:       models, ReasoningEfforts: efforts, RevenueComposition: composition, LatestCards: latestCards,
	}
	for _, card := range latestCards {
		if !card.Observed || card.RefreshError != "" {
			report.CostPendingCards++
		}
	}
	todayMetricStart := time.Unix(todayStart, 0).In(now.Location())
	elapsedToday := now.Sub(todayMetricStart).Seconds()
	if elapsedToday > 0 {
		forecastEnd := todayStartTime.Add(24 * time.Hour)
		factor := forecastEnd.Sub(todayMetricStart).Seconds() / elapsedToday
		report.TodayForecast = report.Today
		report.TodayForecast.EndAt = forecastEnd.Unix()
		report.TodayForecast.RevenueCNY *= factor
		report.TodayForecast.CostCNY *= factor
		report.TodayForecast.GrossProfitCNY = report.TodayForecast.RevenueCNY - report.TodayForecast.CostCNY
		if report.TodayForecast.RevenueCNY != 0 {
			report.TodayForecast.GrossMargin = report.TodayForecast.GrossProfitCNY / report.TodayForecast.RevenueCNY
		}
	}
	report.Hourly = pro20Buckets(logs, snapshots, startAt, endAt, time.Hour)
	dailyStart := time.Unix(startAt, 0).In(now.Location())
	dailyStart = time.Date(dailyStart.Year(), dailyStart.Month(), dailyStart.Day(), 0, 0, 0, 0, dailyStart.Location())
	dailyStartAt := clampPro20PeriodStart(dailyStart.Unix(), endAt, trackingStartAt)
	report.Daily = pro20Buckets(logs, snapshots, dailyStartAt, endAt, 24*time.Hour)
	return report, nil
}
