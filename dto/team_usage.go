package dto

import "encoding/json"

// All amounts are ordinary New API quota units, never an estimated token price.
// Nullable token counters distinguish absent upstream evidence from reported 0.
type TeamUsageTokens struct {
	Input      *int64 `json:"input"`
	Output     *int64 `json:"output"`
	CacheRead  *int64 `json:"cache_read"`
	CacheWrite *int64 `json:"cache_write"`
	Reasoning  *int64 `json:"reasoning"`
}

type TeamUsageMeasurement struct {
	Schema                    string          `json:"schema"`
	Source                    string          `json:"source"`
	Semantic                  string          `json:"semantic"`
	InputIncludesCache        bool            `json:"input_includes_cache"`
	ReasoningIncludedInOutput bool            `json:"reasoning_included_in_output"`
	Tokens                    TeamUsageTokens `json:"tokens"`
	RawUsage                  json.RawMessage `json:"raw_usage"`
	RawUsageSHA256            string          `json:"raw_usage_sha256"`
	ProviderUsageSHA256       string          `json:"provider_usage_sha256,omitempty"`
	// Canonical billing DTO is an audit/repricing input; its absent integer
	// details must NOT be interpreted as reported upstream zero counters.
	BillingUsage       json.RawMessage `json:"billing_usage,omitempty"`
	BillingPrice       json.RawMessage `json:"billing_price,omitempty"`
	BillingPriceDigest string          `json:"billing_price_digest,omitempty"`
	Actual             bool            `json:"actual"`
}

type TeamUsageSnapshot struct {
	Schema          string          `json:"schema"`
	RoleKey         string          `json:"role_key"`
	RoleName        string          `json:"role_name"`
	Purpose         string          `json:"purpose"`
	Model           string          `json:"model"`
	ReasoningEffort string          `json:"reasoning_effort"`
	Price           json.RawMessage `json:"price"`
	PriceDigest     string          `json:"price_digest"`
	QuotaPerUnit    float64         `json:"quota_per_unit"`
	Group           string          `json:"group"`
	CapturedAt      int64           `json:"captured_at"`
}

type TeamUsageCounter struct {
	Value      int64 `json:"value"`
	KnownSteps int   `json:"known_steps"`
}
type TeamUsageTokenTotals struct {
	Input      TeamUsageCounter `json:"input"`
	Output     TeamUsageCounter `json:"output"`
	CacheRead  TeamUsageCounter `json:"cache_read"`
	CacheWrite TeamUsageCounter `json:"cache_write"`
	Reasoning  TeamUsageCounter `json:"reasoning"`
}
type TeamUsageTotals struct {
	RecordedQuota          int64                `json:"recorded_quota"`
	ReservedQuota          int64                `json:"reserved_quota"`
	Steps                  int                  `json:"steps"`
	ModelAttempts          int                  `json:"model_attempts"`
	UnknownAttemptSteps    int                  `json:"unknown_attempt_steps"`
	LogicalTasks           int                  `json:"logical_tasks"`
	SettledSteps           int                  `json:"settled_steps"`
	UnsettledSteps         int                  `json:"unsettled_steps"`
	HistoricalUnknownSteps int                  `json:"historical_unknown_steps"`
	Tokens                 TeamUsageTokenTotals `json:"tokens"`
	States                 map[string]int       `json:"states"`
}
type TeamUsageRole struct {
	RoleKey     string `json:"role_key"`
	DisplayName string `json:"display_name"`
	TeamUsageTotals
}
type TeamUsagePurpose struct {
	Purpose string `json:"purpose"`
	TeamUsageTotals
}
type TeamUsageBucket struct {
	Start int64 `json:"start"`
	TeamUsageTotals
}
type TeamUsageSummary struct {
	TeamID                int64              `json:"team_id"`
	Start                 int64              `json:"start"`
	End                   int64              `json:"end"`
	TimezoneOffsetMinutes int                `json:"timezone_offset_minutes"`
	BucketSeconds         int64              `json:"bucket_seconds"`
	AsOf                  int64              `json:"as_of"`
	TimeBasis             string             `json:"time_basis"`
	Totals                TeamUsageTotals    `json:"totals"`
	Roles                 []TeamUsageRole    `json:"roles"`
	Purposes              []TeamUsagePurpose `json:"purposes"`
	Trend                 []TeamUsageBucket  `json:"trend"`
}
type TeamUsageStep struct {
	ID              string `json:"id"`
	RunID           string `json:"run_id"`
	TaskID          string `json:"task_id"`
	RoleKey         string `json:"role_key"`
	DisplayName     string `json:"display_name"`
	Purpose         string `json:"purpose"`
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort"`
	State           string `json:"state"`
	CreatedAt       int64  `json:"created_at"`
	SentAt          int64  `json:"sent_at"`
	// Local relay observation, including settlement; not provider compute time.
	RelayDurationMS *int64                `json:"relay_duration_ms"`
	UpdatedAt       int64                 `json:"updated_at"`
	ModelAttempt    *bool                 `json:"model_attempt"`
	RecordedQuota   int64                 `json:"recorded_quota"`
	ReservedQuota   int64                 `json:"reserved_quota"`
	Settlement      string                `json:"settlement"`
	Snapshot        *TeamUsageSnapshot    `json:"snapshot"`
	Usage           *TeamUsageMeasurement `json:"usage"`
}
type TeamUsagePage struct {
	Steps      []TeamUsageStep `json:"steps"`
	NextCursor string          `json:"next_cursor"`
}

type TeamUsageComparison struct {
	Model           string              `json:"model"`
	EstimatedQuota  *int64              `json:"estimated_quota"`
	SourceQuota     *int64              `json:"source_quota"`
	DifferenceQuota *int64              `json:"difference_quota"`
	MatchedSteps    int                 `json:"matched_steps"`
	ExcludedSteps   int                 `json:"excluded_steps"`
	Exclusions      map[string]int      `json:"exclusions"`
	Prices          []TeamUsageSnapshot `json:"prices"`
	Components      map[string]int64    `json:"components"`
}
type TeamUsageCompareResult struct {
	TeamID       int64                 `json:"team_id"`
	Start        int64                 `json:"start"`
	End          int64                 `json:"end"`
	AsOf         int64                 `json:"as_of"`
	TotalSteps   int                   `json:"total_steps"`
	EstimateOnly bool                  `json:"estimate_only"`
	Assumption   string                `json:"assumption"`
	Comparisons  []TeamUsageComparison `json:"comparisons"`
}
