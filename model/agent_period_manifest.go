package model

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentPaymentPeriodStatusOpen     = "open"
	AgentPaymentPeriodStatusClosed   = "closed"
	AgentPaymentPeriodStatusConflict = "conflict"

	AgentPaymentManifestKind                 = "cash_payment_source"
	AgentPaymentManifestFeeStatus            = "reconciled"
	AgentPaymentManifestDestination          = "agent-system"
	AgentPaymentEventTypeExcluded            = "payment.excluded"
	AgentPaymentEventTypeRestored            = "payment.restored"
	AgentPaymentEventTypeFeeAdjusted         = "payment.fee_adjusted"
	AgentPaymentManifestDefaultPageSize      = 200
	AgentPaymentManifestMaximumPageSize      = 500
	agentPaymentManifestVersion              = 2
	agentPaymentLegacyManifestVersion        = 1
	agentPaymentManifestScanBatchSize        = 500
	agentPaymentManifestUTCMicrosecondLayout = "2006-01-02T15:04:05.000000Z"
	AgentPaymentFullSnapshotSemantics        = "full_authoritative_month_state_v2"
	AgentPaymentInitialCorrectionReason      = "initial_close"
	AgentPaymentInitialChainAnchor           = "0000000000000000000000000000000000000000000000000000000000000000"
	agentPaymentCorrectionRetrySeconds       = int64(15)
)

var (
	ErrAgentPaymentPeriodLeaseLost  = errors.New("agent payment period close lease was lost")
	ErrAgentPaymentPeriodNotReady   = errors.New("agent payment period is not ready to close")
	ErrAgentPaymentPeriodConflict   = errors.New("agent payment period has conflicting immutable content")
	ErrAgentPaymentManifestNotFound = errors.New("agent payment period manifest not found")
	ErrAgentPaymentManifestPage     = errors.New("agent payment period manifest page is invalid")
)

type AgentPaymentPeriodCloseState struct {
	ID                         int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	Period                     string `json:"period" gorm:"type:char(7);not null;uniqueIndex"`
	MonthStartAt               string `json:"month_start_at" gorm:"type:varchar(40);not null"`
	CutoffAt                   string `json:"cutoff_at" gorm:"type:varchar(40);not null"`
	ProviderCoverageJSON       string `json:"provider_coverage_json" gorm:"type:text;not null"`
	Status                     string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_period_close_ready,priority:1"`
	ManifestID                 int64  `json:"manifest_id" gorm:"not null;index"`
	PeriodClosedOutboxID       int64  `json:"period_closed_outbox_id" gorm:"not null"`
	PeriodClosedSourceSequence int64  `json:"period_closed_source_sequence" gorm:"not null"`
	Attempts                   int    `json:"attempts" gorm:"not null"`
	NextAttemptAt              int64  `json:"next_attempt_at" gorm:"not null;index:idx_agent_period_close_ready,priority:2"`
	LockedBy                   string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil                int64  `json:"locked_until" gorm:"not null;index:idx_agent_period_close_ready,priority:3"`
	LastError                  string `json:"last_error" gorm:"type:varchar(512);not null"`
	Warning60At                int64  `json:"warning_60_at" gorm:"not null"`
	Warning24At                int64  `json:"warning_24_at" gorm:"not null"`
	CreatedAt                  int64  `json:"created_at" gorm:"not null"`
	ClosedAt                   int64  `json:"closed_at" gorm:"not null"`
}

func (AgentPaymentPeriodCloseState) TableName() string { return "agent_payment_period_close_states" }

type AgentPaymentPeriodManifest struct {
	ID                             int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	Source                         string `json:"source" gorm:"type:varchar(32);not null"`
	Kind                           string `json:"kind" gorm:"type:varchar(64);not null"`
	Period                         string `json:"period" gorm:"type:char(7);not null;uniqueIndex:ux_agent_manifest_period_generation,priority:1;index"`
	ManifestVersion                int    `json:"manifest_version" gorm:"not null"`
	Generation                     int    `json:"generation,omitempty" gorm:"not null;uniqueIndex:ux_agent_manifest_period_generation,priority:2"`
	SnapshotSemantics              string `json:"snapshot_semantics,omitempty" gorm:"type:varchar(64);not null"`
	PreviousSnapshotID             string `json:"previous_snapshot_id,omitempty" gorm:"type:char(64);not null"`
	PreviousManifestIdentitySHA256 string `json:"previous_manifest_identity_sha256,omitempty" gorm:"type:char(64);not null"`
	CorrectionReason               string `json:"correction_reason,omitempty" gorm:"type:varchar(512);not null"`
	CorrectionEvidenceSHA256       string `json:"correction_evidence_sha256,omitempty" gorm:"type:char(64);not null"`
	GenerationCreatedAt            string `json:"generation_created_at,omitempty" gorm:"type:varchar(40);not null"`
	GenerationSourceSequence       int64  `json:"generation_source_sequence,omitempty" gorm:"not null;index"`
	GenerationEventID              string `json:"generation_event_id,omitempty" gorm:"type:varchar(64);not null;index"`
	GenerationOutboxID             int64  `json:"-" gorm:"not null;index"`
	GenerationOutboxSequence       int64  `json:"generation_outbox_sequence,omitempty" gorm:"not null;index"`
	IdentitySHA256                 string `json:"-" gorm:"type:char(64);not null"`
	SnapshotID                     string `json:"snapshot_id" gorm:"type:char(64);not null;uniqueIndex"`
	MonthStartAt                   string `json:"month_start_at" gorm:"type:varchar(40);not null"`
	CutoffAt                       string `json:"cutoff_at" gorm:"type:varchar(40);not null"`
	InputEventCount                int64  `json:"input_event_count" gorm:"not null"`
	InputEventsSHA256              string `json:"input_events_sha256" gorm:"type:char(64);not null"`
	CanonicalRowCount              int64  `json:"canonical_row_count" gorm:"not null"`
	CanonicalRowsSHA256            string `json:"canonical_rows_sha256" gorm:"type:char(64);not null"`
	MaxEventSequence               int64  `json:"max_event_sequence" gorm:"not null"`
	MaxOrderSequence               int64  `json:"max_order_sequence" gorm:"not null"`
	OutboxSequenceKind             string `json:"outbox_sequence_kind" gorm:"type:varchar(64);not null"`
	MinOutboxSequence              int64  `json:"min_outbox_sequence" gorm:"not null"`
	OutboxEventCount               int64  `json:"outbox_event_count" gorm:"not null"`
	MaxOutboxSequence              int64  `json:"max_outbox_sequence" gorm:"not null"`
	SuccessfulOrderCount           int64  `json:"successful_order_count" gorm:"not null"`
	PartialRefundOrderCount        int64  `json:"partial_refund_order_count" gorm:"not null"`
	FullRefundOrderCount           int64  `json:"full_refund_order_count" gorm:"not null"`
	ChargebackOrderCount           int64  `json:"chargeback_order_count" gorm:"not null"`
	ExcludedOrderCount             int64  `json:"excluded_order_count" gorm:"not null"`
	CurrencyTotalsJSON             string `json:"-" gorm:"type:text;not null"`
	ProviderStatementsSHA256       string `json:"provider_statements_sha256" gorm:"type:char(64);not null"`
	FeeReconciliationStatus        string `json:"fee_reconciliation_status" gorm:"type:varchar(64);not null"`
	PendingFeeReconciliationCount  int64  `json:"pending_fee_reconciliation_count" gorm:"not null"`
	PeriodClosedEventID            string `json:"period_closed_event_id,omitempty" gorm:"type:varchar(64);not null"`
	PeriodClosedOutboxID           int64  `json:"-" gorm:"not null;index"`
	PeriodClosedOutboxSequence     int64  `json:"period_closed_outbox_sequence,omitempty" gorm:"not null;index"`
	PeriodClosedSourceSequence     int64  `json:"period_closed_source_sequence" gorm:"not null;index"`
	FinalizedAt                    string `json:"finalized_at,omitempty" gorm:"type:varchar(40);not null"`
	PublishedAt                    string `json:"published_at,omitempty" gorm:"type:varchar(40);not null"`
	CreatedAt                      int64  `json:"-" gorm:"not null"`
}

func (AgentPaymentPeriodManifest) TableName() string { return "agent_payment_period_manifests" }

type AgentPaymentPeriodManifestRow struct {
	ID              int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	ManifestID      int64  `json:"-" gorm:"not null;index"`
	SnapshotID      string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_agent_manifest_row_sequence,priority:1;uniqueIndex:ux_agent_manifest_row_key,priority:1;index"`
	RowSequence     int64  `json:"row_sequence" gorm:"not null;uniqueIndex:ux_agent_manifest_row_sequence,priority:2"`
	CanonicalKey    string `json:"canonical_key" gorm:"type:varchar(191);not null;uniqueIndex:ux_agent_manifest_row_key,priority:2"`
	GlobalPaymentID string `json:"-" gorm:"type:varchar(128);not null"`
	OrderVersion    int64  `json:"-" gorm:"not null"`
	EventID         string `json:"event_id" gorm:"type:varchar(64);not null"`
	EventType       string `json:"event_type" gorm:"type:varchar(64);not null"`
	EventVersion    int    `json:"event_version" gorm:"not null"`
	OutboxSequence  int64  `json:"outbox_sequence" gorm:"not null"`
	OccurredAt      string `json:"occurred_at" gorm:"type:varchar(40);not null"`
	CanonicalJSON   string `json:"-" gorm:"type:text;not null"`
	RowSHA256       string `json:"row_sha256" gorm:"type:char(64);not null"`
}

func (AgentPaymentPeriodManifestRow) TableName() string { return "agent_payment_period_manifest_rows" }

// AgentPaymentExclusion is a maker-checker business exclusion. It still
// requires exact provider gross/fee/net evidence and cannot replace or mask a
// pending reconciliation row with the same provider order. Its manifest row
// is additionally bound to the approved full-month provider statement.
type AgentPaymentExclusion struct {
	ID                       int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	OrderSequence            int64  `json:"order_sequence" gorm:"not null;uniqueIndex"`
	EventID                  string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	GlobalPaymentID          string `json:"global_payment_id" gorm:"type:varchar(128);not null;uniqueIndex"`
	SourceOrderID            string `json:"source_order_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_exclusion_provider_order,priority:2"`
	OrderVersion             int64  `json:"order_version" gorm:"not null"`
	PaymentProvider          string `json:"payment_provider" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_exclusion_provider_order,priority:1"`
	ProviderPaymentReference string `json:"provider_payment_reference" gorm:"type:varchar(128);not null"`
	GrossAmount              string `json:"gross_amount" gorm:"type:decimal(24,6);not null"`
	ChannelFeeAmount         string `json:"channel_fee_amount" gorm:"type:decimal(24,6);not null"`
	NetAmount                string `json:"net_amount" gorm:"type:decimal(24,6);not null"`
	Currency                 string `json:"currency" gorm:"type:varchar(16);not null"`
	FeeEvidenceReference     string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null;uniqueIndex"`
	ExclusionReason          string `json:"exclusion_reason" gorm:"type:varchar(64);not null"`
	ExcludedAt               string `json:"excluded_at" gorm:"type:varchar(40);not null;index"`
	SubmittedBy              string `json:"submitted_by" gorm:"type:varchar(128);not null"`
	ApprovedBy               string `json:"approved_by" gorm:"type:varchar(128);not null"`
	CreatedAt                int64  `json:"created_at" gorm:"not null"`
}

func (AgentPaymentExclusion) TableName() string { return "agent_payment_exclusions" }

type AgentPaymentManifestCurrencyTotal struct {
	Currency              string `json:"currency"`
	SuccessfulGrossAmount string `json:"successful_gross_amount"`
	RefundAmount          string `json:"refund_amount"`
	ChargebackAmount      string `json:"chargeback_amount"`
	ChannelFeeAmount      string `json:"channel_fee_amount"`
	NetAmount             string `json:"net_amount"`
	ExcludedGrossAmount   string `json:"excluded_gross_amount"`
}

type AgentPaymentManifestResponse struct {
	Source                         string          `json:"source"`
	Kind                           string          `json:"kind"`
	Period                         string          `json:"period"`
	ManifestVersion                int             `json:"manifest_version"`
	Generation                     int             `json:"generation,omitempty"`
	SnapshotSemantics              string          `json:"snapshot_semantics,omitempty"`
	PreviousSnapshotID             string          `json:"previous_snapshot_id,omitempty"`
	PreviousManifestIdentitySHA256 string          `json:"previous_manifest_identity_sha256,omitempty"`
	CorrectionReason               string          `json:"correction_reason,omitempty"`
	CorrectionEvidenceSHA256       string          `json:"correction_evidence_sha256,omitempty"`
	GenerationCreatedAt            string          `json:"generation_created_at,omitempty"`
	GenerationSourceSequence       int64           `json:"generation_source_sequence,omitempty"`
	SnapshotID                     string          `json:"snapshot_id"`
	MonthStartAt                   string          `json:"month_start_at"`
	CutoffAt                       string          `json:"cutoff_at"`
	InputEventCount                int64           `json:"input_event_count"`
	InputEventsSHA256              string          `json:"input_events_sha256"`
	CanonicalRowCount              int64           `json:"canonical_row_count"`
	CanonicalRowsSHA256            string          `json:"canonical_rows_sha256"`
	MaxEventSequence               int64           `json:"max_event_sequence"`
	MaxOrderSequence               int64           `json:"max_order_sequence"`
	OutboxSequenceKind             string          `json:"outbox_sequence_kind"`
	MinOutboxSequence              int64           `json:"min_outbox_sequence"`
	OutboxEventCount               int64           `json:"outbox_event_count"`
	MaxOutboxSequence              int64           `json:"max_outbox_sequence"`
	SuccessfulOrderCount           int64           `json:"successful_order_count"`
	PartialRefundOrderCount        int64           `json:"partial_refund_order_count"`
	FullRefundOrderCount           int64           `json:"full_refund_order_count"`
	ChargebackOrderCount           int64           `json:"chargeback_order_count"`
	ExcludedOrderCount             int64           `json:"excluded_order_count"`
	CurrencyTotals                 json.RawMessage `json:"currency_totals"`
	ProviderStatementsSHA256       string          `json:"provider_statements_sha256"`
	FeeReconciliationStatus        string          `json:"fee_reconciliation_status"`
	PendingFeeReconciliationCount  int64           `json:"pending_fee_reconciliation_count"`
	PeriodClosedEventID            string          `json:"period_closed_event_id,omitempty"`
	PeriodClosedOutboxSequence     int64           `json:"period_closed_outbox_sequence,omitempty"`
	GenerationEventID              string          `json:"generation_event_id,omitempty"`
	GenerationOutboxSequence       int64           `json:"generation_outbox_sequence,omitempty"`
	PeriodClosedSourceSequence     int64           `json:"period_closed_source_sequence"`
	FinalizedAt                    string          `json:"finalized_at,omitempty"`
	PublishedAt                    string          `json:"published_at,omitempty"`
}

type AgentPaymentManifestCanonicalRowResponse struct {
	RowSequence    int64           `json:"row_sequence"`
	CanonicalKey   string          `json:"canonical_key"`
	EventID        string          `json:"event_id"`
	EventType      string          `json:"event_type"`
	EventVersion   int             `json:"event_version"`
	OutboxSequence int64           `json:"outbox_sequence"`
	OccurredAt     string          `json:"occurred_at"`
	RowSHA256      string          `json:"row_sha256"`
	Canonical      json.RawMessage `json:"canonical"`
}

type AgentPaymentManifestRowsResponse struct {
	SnapshotID string                                     `json:"snapshot_id"`
	Rows       []AgentPaymentManifestCanonicalRowResponse `json:"rows"`
	NextCursor string                                     `json:"next_cursor"`
	HasMore    bool                                       `json:"has_more"`
	PageSHA256 string                                     `json:"page_sha256"`
}

type agentPaymentManifestCandidate struct {
	Manifest                    AgentPaymentPeriodManifest
	Rows                        []AgentPaymentPeriodManifestRow
	PreviousCloseSourceSequence int64
}

type agentManifestAmountAccumulator struct {
	SuccessfulGross decimal.Decimal
	Refund          decimal.Decimal
	Chargeback      decimal.Decimal
	Fee             decimal.Decimal
	Net             decimal.Decimal
	ExcludedGross   decimal.Decimal
}

type agentStatementAccumulator struct {
	Gross, Refund, Dispute, Fee, Net, Normalized decimal.Decimal
}

type agentManifestEventEnvelope struct {
	EventID        string          `json:"event_id"`
	EventType      string          `json:"event_type"`
	EventVersion   int             `json:"event_version"`
	Source         string          `json:"source"`
	SourceSequence int64           `json:"source_sequence"`
	OccurredAt     string          `json:"occurred_at"`
	Data           json.RawMessage `json:"data"`
}

type agentManifestInputEventDigestRow struct {
	Sequence      int64  `json:"sequence"`
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	EventVersion  int    `json:"event_version"`
	Source        string `json:"source"`
	Destination   string `json:"destination"`
	OccurredAt    string `json:"occurred_at"`
	PayloadSHA256 string `json:"payload_sha256"`
}

type agentManifestEvidenceDigestRow struct {
	Provider                   string `json:"provider"`
	FeeEvidenceReference       string `json:"fee_evidence_reference,omitempty"`
	ProviderStatementReference string `json:"provider_statement_reference,omitempty"`
	EventID                    string `json:"event_id"`
	EventType                  string `json:"event_type"`
	GlobalPaymentID            string `json:"global_payment_id"`
	OrderVersion               int64  `json:"order_version"`
}

type agentPaymentExcludedCanonicalData struct {
	SourceOrderID              string `json:"source_order_id"`
	GlobalPaymentID            string `json:"global_payment_id"`
	OrderVersion               int64  `json:"order_version"`
	Currency                   string `json:"currency"`
	GrossAmount                string `json:"gross_amount"`
	PaymentProvider            string `json:"payment_provider"`
	ProviderStatementReference string `json:"provider_statement_reference"`
	ExclusionReason            string `json:"exclusion_reason"`
	ExcludedAt                 string `json:"excluded_at"`
	SnapshotGeneration         int    `json:"snapshot_generation,omitempty"`
}

// The order of these fields is the cross-service canonical byte contract.
// snapshot_generation is deliberately last so a v2 manifest can be compared
// with the protected inbox data after removing exactly that one field.
type agentPaymentSucceededSnapshotData struct {
	AccountID            string `json:"account_id"`
	SourceOrderID        string `json:"source_order_id"`
	GlobalPaymentID      string `json:"global_payment_id"`
	OrderVersion         int64  `json:"order_version"`
	Sequence             int64  `json:"sequence"`
	PaidAmount           string `json:"paid_amount"`
	GrossAmount          string `json:"gross_amount"`
	ChannelFeeAmount     string `json:"channel_fee_amount"`
	NetAmount            string `json:"net_amount"`
	Currency             string `json:"currency"`
	NormalizedU          string `json:"normalized_u_amount"`
	NormalizedNetUAmount string `json:"normalized_net_u_amount"`
	FxRate               string `json:"fx_rate"`
	FeeEvidenceReference string `json:"fee_evidence_reference"`
	FundingType          string `json:"funding_type"`
	PaymentProvider      string `json:"payment_provider"`
	CommissionEligible   bool   `json:"commission_eligible"`
	RankEligible         bool   `json:"rank_eligible"`
	PaidAt               string `json:"paid_at"`
	SnapshotGeneration   int    `json:"snapshot_generation"`
}

type agentPaymentSignedEffectCanonicalData struct {
	AdjustmentID           string `json:"adjustment_id"`
	GlobalPaymentID        string `json:"global_payment_id"`
	SourceOrderID          string `json:"source_order_id"`
	OrderVersion           int64  `json:"order_version"`
	ProviderObjectType     string `json:"provider_object_type,omitempty"`
	ProviderObjectID       string `json:"provider_object_id,omitempty"`
	AdjustmentStateVersion int64  `json:"adjustment_state_version"`
	ProviderEffectCategory string `json:"provider_effect_category"`
	ProviderGrossEffect    string `json:"provider_gross_effect"`
	ProviderFeeEffect      string `json:"provider_fee_effect"`
	ProviderNetEffect      string `json:"provider_net_effect"`
	NormalizedUEffect      string `json:"normalized_u_effect"`
	Currency               string `json:"currency"`
	FeeEvidenceReference   string `json:"fee_evidence_reference"`
	AdjustedAt             string `json:"adjusted_at"`
	Reason                 string `json:"reason,omitempty"`
	SnapshotGeneration     int    `json:"snapshot_generation,omitempty"`
}

type agentManifestPaymentState struct {
	Gross, Fee, Net, Normalized decimal.Decimal
	Refund, Chargeback          decimal.Decimal
}

type agentManifestReplayPayment struct {
	agentManifestPaymentState
	Provider                        string
	Currency                        string
	FxRate                          decimal.Decimal
	LastOrderVersion                int64
	LastAdjustmentStateVersionByKey map[string]int64
	Excluded                        bool
}

type agentManifestOrderCounts struct {
	Successful int64
	Partial    int64
	Full       int64
	Chargeback int64
}

func agentPaymentPeriodBounds(value string) (string, time.Time, time.Time, error) {
	value = strings.TrimSpace(value)
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return "", time.Time{}, time.Time{}, err
	}
	month, err := time.ParseInLocation("2006-01", value, location)
	if err != nil || month.Format("2006-01") != value {
		return "", time.Time{}, time.Time{}, errors.New("agent payment period must use yyyy-MM")
	}
	start := month.UTC().Truncate(time.Microsecond)
	cutoff := month.AddDate(0, 1, 0).UTC().Add(-time.Microsecond)
	return value, start, cutoff, nil
}

func agentPaymentPeriodForTime(value time.Time) string {
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return ""
	}
	return value.UTC().In(location).Format("2006-01")
}

func agentPaymentSucceededSnapshotCanonical(canonical []byte, generation int) ([]byte, error) {
	if generation <= 0 {
		return nil, ErrAgentPaymentPeriodConflict
	}
	var value agentPaymentSucceededSnapshotData
	if err := json.Unmarshal(canonical, &value); err != nil {
		return nil, err
	}
	value.SnapshotGeneration = generation
	return common.Marshal(value)
}

func agentPaymentLegacySignedCanonical(
	canonical []byte,
	eventType string,
	generation int,
) ([]byte, agentPaymentSignedEffectCanonicalData, error) {
	if generation <= 0 || !agentPaymentAdjustmentEventType(eventType) {
		return nil, agentPaymentSignedEffectCanonicalData{}, ErrAgentPaymentPeriodConflict
	}
	var legacy agentPaymentAdjustmentData
	if err := json.Unmarshal(canonical, &legacy); err != nil {
		return nil, agentPaymentSignedEffectCanonicalData{}, err
	}
	gross, grossErr := parseFinancialDecimal(legacy.GrossAdjustmentAmount, 6)
	adjustment, adjustmentErr := parseFinancialDecimal(legacy.AdjustmentAmount, 6)
	fee, feeErr := parseFinancialDecimal(legacy.FeeReversalAmount, 6)
	net, netErr := parseFinancialDecimal(legacy.NetAdjustmentAmount, 6)
	normalized, normalizedErr := parseFinancialDecimal(legacy.NormalizedUAmount, 6)
	if grossErr != nil || adjustmentErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil ||
		!gross.IsPositive() || !gross.Equal(adjustment) || fee.IsNegative() || net.IsNegative() ||
		!gross.Sub(fee).Equal(net) || legacy.Sequence <= 0 {
		return nil, agentPaymentSignedEffectCanonicalData{}, ErrAgentPaymentPeriodConflict
	}
	category := AgentProviderEffectRefund
	if eventType == AgentPaymentEventTypeChargeback {
		category = AgentProviderEffectChargeback
	}
	value := agentPaymentSignedEffectCanonicalData{
		AdjustmentID: legacy.AdjustmentID, GlobalPaymentID: legacy.GlobalPaymentID,
		SourceOrderID: legacy.SourceOrderID, OrderVersion: legacy.OrderVersion,
		AdjustmentStateVersion: legacy.Sequence, ProviderEffectCategory: category,
		ProviderGrossEffect: gross.Neg().StringFixed(6), ProviderFeeEffect: fee.Neg().StringFixed(6),
		ProviderNetEffect: net.Neg().StringFixed(6), NormalizedUEffect: normalized.Neg().StringFixed(6),
		Currency: legacy.Currency, FeeEvidenceReference: legacy.FeeEvidenceReference,
		AdjustedAt: legacy.AdjustedAt, Reason: legacy.Reason, SnapshotGeneration: generation,
	}
	encoded, err := common.Marshal(value)
	return encoded, value, err
}

func agentPaymentSignedEffectEventType(value *AgentPaymentSignedAdjustment) (string, error) {
	if value == nil {
		return "", ErrAgentPaymentPeriodConflict
	}
	effect, err := agentPaymentSignedBusinessEffects(value)
	if err != nil || (effect.gross.IsZero() && effect.fee.IsZero() && effect.net.IsZero()) {
		return "", ErrAgentPaymentPeriodConflict
	}
	switch value.ProviderEffectCategory {
	case AgentProviderEffectRefund:
		if effect.gross.IsNegative() {
			return AgentPaymentEventTypeRefunded, nil
		}
		if effect.gross.IsPositive() {
			return AgentPaymentEventTypeRestored, nil
		}
	case AgentProviderEffectChargeback:
		if effect.gross.IsNegative() {
			return AgentPaymentEventTypeChargeback, nil
		}
		if effect.gross.IsPositive() {
			return AgentPaymentEventTypeRestored, nil
		}
	case AgentProviderEffectFee:
		if effect.gross.IsZero() {
			return AgentPaymentEventTypeFeeAdjusted, nil
		}
	}
	return "", ErrAgentPaymentPeriodConflict
}

func agentPaymentSignedEffectEventID(adjustmentID string) string {
	digest := sha256.Sum256([]byte("agent-payment-signed-effect-v1\n" + adjustmentID))
	return "rel-peffect-" + hex.EncodeToString(digest[:20])
}

func agentPaymentSignedEffectCanonical(
	value *AgentPaymentSignedAdjustment,
	generation int,
) ([]byte, agentPaymentSignedEffectCanonicalData, error) {
	if value == nil || value.AdjustmentID == "" || value.OrderVersion <= 1 ||
		value.AdjustmentStateVersion <= 0 || generation < 0 {
		return nil, agentPaymentSignedEffectCanonicalData{}, ErrAgentPaymentPeriodConflict
	}
	if _, err := agentPaymentSignedEffectEventType(value); err != nil {
		return nil, agentPaymentSignedEffectCanonicalData{}, err
	}
	effect, err := agentPaymentSignedBusinessEffects(value)
	if err != nil {
		return nil, agentPaymentSignedEffectCanonicalData{}, ErrAgentPaymentPeriodConflict
	}
	result := agentPaymentSignedEffectCanonicalData{
		AdjustmentID: value.AdjustmentID, GlobalPaymentID: value.GlobalPaymentID,
		SourceOrderID: value.SourceOrderID, OrderVersion: value.OrderVersion,
		ProviderObjectType: value.ProviderObjectType, ProviderObjectID: value.ProviderObjectID,
		AdjustmentStateVersion: value.AdjustmentStateVersion,
		ProviderEffectCategory: value.ProviderEffectCategory,
		ProviderGrossEffect:    effect.gross.StringFixed(6), ProviderFeeEffect: effect.fee.StringFixed(6),
		ProviderNetEffect: effect.net.StringFixed(6), NormalizedUEffect: effect.normalized.StringFixed(6),
		Currency: value.Currency, FeeEvidenceReference: value.FeeEvidenceReference,
		AdjustedAt: value.AdjustedAt, Reason: value.ProviderLifecycle,
		SnapshotGeneration: generation,
	}
	encoded, err := common.Marshal(result)
	return encoded, result, err
}

func EnsureAgentPaymentPeriodCloseState(period string) (*AgentPaymentPeriodCloseState, error) {
	var state *AgentPaymentPeriodCloseState
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		state, err = ensureAgentPaymentPeriodCloseStateTx(tx, period)
		return err
	})
	return state, err
}

func ensureAgentPaymentPeriodCloseStateTx(tx *gorm.DB, period string) (*AgentPaymentPeriodCloseState, error) {
	if tx == nil {
		return nil, errors.New("agent payment period transaction is required")
	}
	period, start, cutoff, err := agentPaymentPeriodBounds(period)
	if err != nil {
		return nil, err
	}
	providers := IntegratedAgentCommissionPaymentProviders()
	sort.Strings(providers)
	providerJSON, err := common.Marshal(providers)
	if err != nil {
		return nil, err
	}
	startText, cutoffText, providerText := utcMicrosecondText(start), utcMicrosecondText(cutoff), string(providerJSON)
	var state AgentPaymentPeriodCloseState
	query := tx.Where("period = ?", period)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	lookup := query.First(&state).Error
	if lookup == nil {
		if err := validateAgentPaymentPeriodStateBounds(&state, period, startText, cutoffText, providerText); err != nil {
			return nil, err
		}
		return &state, nil
	}
	if !errors.Is(lookup, gorm.ErrRecordNotFound) {
		return nil, lookup
	}
	if recovered, foundArtifacts, err := recoverMissingAgentPaymentClosedStateTx(
		tx, period, startText, cutoffText, providerText,
	); err != nil || foundArtifacts {
		return recovered, err
	}

	now := common.GetTimestamp()
	created := &AgentPaymentPeriodCloseState{
		Period: period, MonthStartAt: startText, CutoffAt: cutoffText,
		ProviderCoverageJSON: providerText, Status: AgentPaymentPeriodStatusOpen,
		NextAttemptAt: now, CreatedAt: now,
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(created).Error; err != nil {
		return nil, err
	}
	query = tx.Where("period = ?", period)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&state).Error; err != nil {
		return nil, err
	}
	if err := validateAgentPaymentPeriodStateBounds(&state, period, startText, cutoffText, providerText); err != nil {
		return nil, err
	}
	return &state, nil
}

func lockAgentPaymentPeriodMutationTx(tx *gorm.DB, occurredAt time.Time, eventID string) error {
	if tx == nil || !tx.Migrator().HasTable(&AgentPaymentPeriodCloseState{}) {
		return nil
	}
	period := agentPaymentPeriodForTime(occurredAt)
	if period == "" {
		return errors.New("Asia/Shanghai accounting timezone is unavailable")
	}
	if tx.Migrator().HasTable(&AgentPaymentPeriodCloseReservation{}) {
		var reserved int64
		if err := tx.Model(&AgentPaymentPeriodCloseReservation{}).Where("period = ?", period).Count(&reserved).Error; err != nil {
			return err
		}
		if reserved != 0 {
			return fmt.Errorf("%w: late source mutation %s targets reserved period %s", ErrAgentPaymentPeriodConflict, strings.TrimSpace(eventID), period)
		}
	}
	state, err := ensureAgentPaymentPeriodCloseStateTx(tx, period)
	if err != nil {
		return err
	}
	if state.Status != AgentPaymentPeriodStatusOpen {
		return fmt.Errorf("%w: late source mutation %s targets frozen period %s", ErrAgentPaymentPeriodConflict, strings.TrimSpace(eventID), period)
	}
	return nil
}

func EnsureAgentPaymentPeriodStatesThrough(now time.Time) error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	now = now.UTC()
	earliest := now.AddDate(0, -1, 0)
	for _, item := range []struct {
		model  any
		column string
	}{
		{&AgentPaymentReconciliation{}, "paid_at"}, {&AgentPaymentAdjustment{}, "adjusted_at"}, {&AgentPaymentExclusion{}, "excluded_at"},
	} {
		if !DB.Migrator().HasTable(item.model) {
			continue
		}
		var value sql.NullString
		if err := DB.Model(item.model).Select("MIN(" + item.column + ")").Scan(&value).Error; err != nil {
			return err
		}
		if !value.Valid {
			continue
		}
		if parsed, err := time.Parse(time.RFC3339Nano, value.String); err == nil && parsed.Before(earliest) {
			earliest = parsed
		}
	}
	firstText := agentPaymentPeriodForTime(earliest)
	currentText := agentPaymentPeriodForTime(now)
	first, _ := time.Parse("2006-01", firstText)
	current, _ := time.Parse("2006-01", currentText)
	if first.Before(current.AddDate(0, -240, 0)) {
		return errors.New("agent payment period recovery exceeds 240 months")
	}
	for month := first; !month.After(current); month = month.AddDate(0, 1, 0) {
		if _, err := EnsureAgentPaymentPeriodCloseState(month.Format("2006-01")); err != nil {
			return err
		}
	}
	return nil
}

func ClaimAgentPaymentPeriodsForClose(workerID string, limit int, leaseDuration time.Duration) ([]*AgentPaymentPeriodCloseState, error) {
	return claimAgentPaymentPeriodsForCloseAt(workerID, limit, leaseDuration, time.Now().UTC())
}

func claimAgentPaymentPeriodsForCloseAt(workerID string, limit int, leaseDuration time.Duration, current time.Time) ([]*AgentPaymentPeriodCloseState, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 || leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent payment period close lease is invalid")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 12 {
		limit = 12
	}
	now := current.Unix()
	cutoffNow := utcMicrosecondText(current)
	var ids []int64
	if err := DB.Model(&AgentPaymentPeriodCloseState{}).Where(
		"status = ? AND cutoff_at < ? AND next_attempt_at <= ? AND locked_until <= ?",
		AgentPaymentPeriodStatusOpen, cutoffNow, now, now,
	).Order("period asc").Limit(limit*3).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	lockUntil := now + int64((leaseDuration+time.Second-1)/time.Second)
	claimed := make([]*AgentPaymentPeriodCloseState, 0, limit)
	for _, id := range ids {
		result := DB.Model(&AgentPaymentPeriodCloseState{}).Where(
			"id = ? AND status = ? AND cutoff_at < ? AND next_attempt_at <= ? AND locked_until <= ?",
			id, AgentPaymentPeriodStatusOpen, cutoffNow, now, now,
		).Updates(map[string]any{"attempts": gorm.Expr("attempts + 1"), "locked_by": workerID, "locked_until": lockUntil})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		var state AgentPaymentPeriodCloseState
		if err := DB.Where("id = ? AND locked_by = ? AND locked_until = ?", id, workerID, lockUntil).First(&state).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &state)
		if len(claimed) == limit {
			break
		}
	}
	return claimed, nil
}

func decodeAgentProviderCoverage(value string) ([]string, error) {
	var providers []string
	if err := common.Unmarshal([]byte(value), &providers); err != nil {
		return nil, err
	}
	for index, provider := range providers {
		if !agentCommissionPaymentProvider(provider) || (index > 0 && providers[index-1] >= provider) {
			return nil, errors.New("agent period provider coverage snapshot is invalid")
		}
	}
	return providers, nil
}

func buildAgentPaymentPeriodManifestCandidateTx(
	tx *gorm.DB,
	state *AgentPaymentPeriodCloseState,
	reservation *AgentPaymentPeriodCloseReservation,
	previousCloseSourceSequence int64,
	current time.Time,
) (*agentPaymentManifestCandidate, error) {
	if tx == nil || state == nil || state.Status != AgentPaymentPeriodStatusOpen || reservation == nil ||
		reservation.Period != state.Period || reservation.Status != AgentPaymentPeriodCloseReservationStatusReserved ||
		reservation.SourceSequence <= previousCloseSourceSequence {
		return nil, ErrAgentPaymentPeriodNotReady
	}
	period, start, cutoff, err := agentPaymentPeriodBounds(state.Period)
	if err != nil || state.MonthStartAt != utcMicrosecondText(start) || state.CutoffAt != utcMicrosecondText(cutoff) {
		return nil, fmt.Errorf("%w: period state bounds differ", ErrAgentPaymentPeriodConflict)
	}
	current = current.UTC().Truncate(time.Microsecond)
	now := current.Unix()
	orderBarrier, err := agentAccountingSequenceValueTx(tx, agentPaymentOrderSequenceName, now)
	if err != nil {
		return nil, err
	}
	outboxCounter, err := agentAccountingSequenceValueTx(tx, agentEventSourceSequenceName, now)
	if err != nil {
		return nil, err
	}
	if outboxCounter < reservation.SourceSequence {
		return nil, fmt.Errorf("%w: source sequence counter is behind reservation", ErrAgentPaymentPeriodConflict)
	}
	if err := validateAgentPaymentOrderSequenceBarrierTx(tx, orderBarrier); err != nil {
		return nil, err
	}
	segmentStart := previousCloseSourceSequence + 1
	minOutbox, outboxCount, maxOutbox, inputDigest, err := agentManifestInputEventDigestTx(
		tx, segmentStart, reservation.SourceSequence, start, cutoff,
	)
	if err != nil {
		return nil, err
	}

	startText, cutoffText := utcMicrosecondText(start), utcMicrosecondText(cutoff)
	var payments []AgentPaymentReconciliation
	if err := tx.Where("paid_at >= ? AND paid_at <= ?", startText, cutoffText).Order("order_sequence asc").Find(&payments).Error; err != nil {
		return nil, err
	}
	paymentIDs := make([]int64, len(payments))
	for index := range payments {
		paymentIDs[index] = payments[index].ID
	}
	var adjustments []AgentPaymentAdjustment
	var signedAdjustments []AgentPaymentSignedAdjustment
	if len(paymentIDs) > 0 {
		if err := tx.Where("payment_reconciliation_id IN ?", paymentIDs).Order("order_sequence asc").Find(&adjustments).Error; err != nil {
			return nil, err
		}
		if err := tx.Where("payment_reconciliation_id IN ? AND active = ?", paymentIDs, true).
			Order("global_payment_id asc, order_version asc, id asc").Find(&signedAdjustments).Error; err != nil {
			return nil, err
		}
	}
	var unresolvedStripeAdjustments int64
	if err := tx.Model(&AgentStripeAdjustmentNotice{}).
		Where("occurred_at >= ? AND occurred_at <= ? AND status <> ?", startText, cutoffText, AgentStripeAdjustmentNoticeResolved).
		Count(&unresolvedStripeAdjustments).Error; err != nil {
		return nil, err
	}
	if unresolvedStripeAdjustments != 0 {
		return nil, fmt.Errorf("%w: %d Stripe refund/dispute notices lack terminal provider accounting", ErrAgentPaymentPeriodNotReady, unresolvedStripeAdjustments)
	}
	var exclusions []AgentPaymentExclusion
	if err := tx.Where("excluded_at >= ? AND excluded_at <= ?", startText, cutoffText).Order("order_sequence asc").Find(&exclusions).Error; err != nil {
		return nil, err
	}

	rows := make([]AgentPaymentPeriodManifestRow, 0, len(payments)+len(adjustments)+len(signedAdjustments)+len(exclusions))
	manifestTotals := make(map[string]*agentManifestAmountAccumulator)
	statementTotals := make(map[string]map[string]*agentStatementAccumulator)
	statementCounts := make(map[string]*agentManifestProviderCounts)
	evidenceRows := make([]agentManifestEvidenceDigestRow, 0, cap(rows))
	grossByPayment := make(map[string]decimal.Decimal)
	refundByPayment := make(map[string]decimal.Decimal)
	chargebackIDs := make(map[string]struct{})
	cancelledIDs := make(map[string]struct{})
	paymentStates := make(map[string]*agentManifestPaymentState, len(payments))
	var pendingFeeCount int64

	for index := range payments {
		payment := &payments[index]
		if payment.Status == AgentPaymentReconciliationStatusPendingFee {
			pendingFeeCount++
			continue
		}
		if payment.Status != AgentPaymentReconciliationStatusOutboxReady || payment.OrderSequence <= 0 ||
			payment.SourceSequence <= 0 || payment.SourceSequence != payment.OutboxSequence ||
			payment.SourceSequence < segmentStart || payment.SourceSequence >= reservation.SourceSequence ||
			payment.ChannelFeeAmount == nil || payment.NetAmount == nil || payment.NormalizedNetUAmount == nil ||
			payment.FxRate == nil || payment.FeeEvidenceReference == nil {
			return nil, fmt.Errorf("%w: payment %s is not fully reconciled", ErrAgentPaymentPeriodNotReady, payment.SourceOrderID)
		}
		providerGrossText := payment.ExpectedProviderGrossAmount()
		providerNetText := *payment.NetAmount
		if payment.ProviderNetAmount != nil {
			providerNetText = *payment.ProviderNetAmount
		} else if payment.PricingVersion == TopUpPricingVersion {
			return nil, fmt.Errorf("%w: payment %s lacks provider net settlement", ErrAgentPaymentPeriodNotReady, payment.SourceOrderID)
		}
		facts, err := NewAuthoritativePaymentFeeReconciliation(
			payment.PaymentProvider, payment.SourceOrderID, payment.ProviderPaymentReference,
			providerGrossText, *payment.ChannelFeeAmount, providerNetText,
			payment.Currency, *payment.FeeEvidenceReference,
		)
		if err != nil {
			return nil, fmt.Errorf("%w: payment %s actual fee: %v", ErrAgentPaymentPeriodNotReady, payment.SourceOrderID, err)
		}
		// DECIMAL values are scanned without guaranteed trailing zeroes on every
		// supported database. Compare the canonical fixed-scale values bound into
		// the immutable outbox instead of the driver's textual representation.
		gross, grossErr := parseFinancialDecimal(payment.GrossAmount, 6)
		fee, feeErr := parseFinancialDecimal(*payment.ChannelFeeAmount, 6)
		net, netErr := parseFinancialDecimal(*payment.NetAmount, 6)
		normalized, normalizedErr := parseFinancialDecimal(*payment.NormalizedNetUAmount, 6)
		if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil {
			return nil, fmt.Errorf("%w: payment %s business settlement is invalid", ErrAgentPaymentPeriodNotReady, payment.SourceOrderID)
		}
		businessGrossText := gross.StringFixed(6)
		businessNetText := net.StringFixed(6)
		outbox, canonical, err := agentManifestCanonicalOutboxDataTx(tx, payment.OutboxSequence, payment.EventID, AgentPaymentEventTypeSucceeded)
		if err != nil {
			return nil, err
		}
		var data agentPaymentSucceededData
		if err := json.Unmarshal(canonical, &data); err != nil || data.GlobalPaymentID != payment.GlobalPaymentID ||
			data.SourceOrderID != payment.SourceOrderID || data.OrderVersion != payment.OrderVersion ||
			data.GrossAmount != businessGrossText || data.ChannelFeeAmount != facts.ChannelFeeAmount ||
			data.NetAmount != businessNetText || data.Currency != payment.Currency ||
			data.FeeEvidenceReference != facts.FeeEvidenceReference || !data.CommissionEligible || !data.RankEligible {
			return nil, fmt.Errorf("%w: payment %s outbox data conflicts with actual settlement", ErrAgentPaymentPeriodConflict, payment.SourceOrderID)
		}
		canonical, err = agentPaymentSucceededSnapshotCanonical(canonical, 1)
		if err != nil {
			return nil, err
		}
		rows = append(rows, newAgentManifestRow(payment.GlobalPaymentID, payment.OrderVersion, outbox, canonical))
		providerGross, _ := parseFinancialDecimal(facts.GrossAmount, 6)
		providerNet, _ := parseFinancialDecimal(facts.NetAmount, 6)
		fxRate, _ := parseFinancialDecimal(*payment.FxRate, 8)
		providerNormalized := providerNet.Div(fxRate).Round(6)
		macc := agentManifestCurrencyAccumulator(manifestTotals, payment.Currency)
		macc.SuccessfulGross = macc.SuccessfulGross.Add(gross)
		macc.Fee, macc.Net = macc.Fee.Add(fee), macc.Net.Add(net)
		sacc := agentStatementCurrencyAccumulator(statementTotals, payment.PaymentProvider, payment.Currency)
		sacc.Gross, sacc.Fee, sacc.Net, sacc.Normalized = sacc.Gross.Add(providerGross), sacc.Fee.Add(fee), sacc.Net.Add(providerNet), sacc.Normalized.Add(providerNormalized)
		agentManifestCounts(statementCounts, payment.PaymentProvider).Success++
		grossByPayment[payment.GlobalPaymentID] = gross
		paymentStates[payment.GlobalPaymentID] = &agentManifestPaymentState{
			Gross: gross, Fee: fee, Net: net, Normalized: normalized,
		}
		evidenceRows = append(evidenceRows, agentManifestEvidenceDigestRow{
			Provider: payment.PaymentProvider, FeeEvidenceReference: facts.FeeEvidenceReference,
			EventID: payment.EventID, EventType: AgentPaymentEventTypeSucceeded,
			GlobalPaymentID: payment.GlobalPaymentID, OrderVersion: payment.OrderVersion,
		})
	}
	if pendingFeeCount != 0 {
		return nil, fmt.Errorf("%w: %d payments still await authoritative provider fees", ErrAgentPaymentPeriodNotReady, pendingFeeCount)
	}

	for index := range adjustments {
		adjustment := &adjustments[index]
		if adjustment.Status != AgentPaymentAdjustmentStatusOutboxReady || adjustment.OrderSequence <= 0 ||
			adjustment.SourceSequence <= 0 || adjustment.SourceSequence != adjustment.OutboxSequence ||
			adjustment.SourceSequence < segmentStart || adjustment.SourceSequence >= reservation.SourceSequence ||
			!validFeeEvidenceReference(adjustment.PaymentProvider, adjustment.FeeEvidenceReference) {
			return nil, fmt.Errorf("%w: adjustment %s is not terminal with actual fee evidence", ErrAgentPaymentPeriodNotReady, adjustment.AdjustmentID)
		}
		gross, grossErr := parseFinancialDecimal(adjustment.GrossAdjustmentAmount, 6)
		fee, feeErr := parseFinancialDecimal(adjustment.FeeReversalAmount, 6)
		net, netErr := parseFinancialDecimal(adjustment.NetAdjustmentAmount, 6)
		normalized, normalizedErr := parseFinancialDecimal(adjustment.NormalizedUAmount, 6)
		if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil || !gross.Sub(fee).Equal(net) {
			return nil, fmt.Errorf("%w: adjustment %s amounts do not close", ErrAgentPaymentPeriodNotReady, adjustment.AdjustmentID)
		}
		outbox, canonical, err := agentManifestCanonicalOutboxDataTx(tx, adjustment.OutboxSequence, adjustment.EventID, adjustment.EventType)
		if err != nil {
			return nil, err
		}
		var data agentPaymentAdjustmentData
		if err := json.Unmarshal(canonical, &data); err != nil || data.GlobalPaymentID != adjustment.GlobalPaymentID ||
			data.SourceOrderID != adjustment.SourceOrderID || data.OrderVersion != adjustment.OrderVersion ||
			data.GrossAdjustmentAmount != gross.StringFixed(6) || data.FeeReversalAmount != fee.StringFixed(6) ||
			data.NetAdjustmentAmount != net.StringFixed(6) || data.Currency != adjustment.Currency ||
			data.FeeEvidenceReference != adjustment.FeeEvidenceReference {
			return nil, fmt.Errorf("%w: adjustment %s outbox data conflicts with provider evidence", ErrAgentPaymentPeriodConflict, adjustment.AdjustmentID)
		}
		canonical, _, err = agentPaymentLegacySignedCanonical(canonical, adjustment.EventType, 1)
		if err != nil {
			return nil, err
		}
		rows = append(rows, newAgentManifestRow(adjustment.GlobalPaymentID, adjustment.OrderVersion, outbox, canonical))
		macc := agentManifestCurrencyAccumulator(manifestTotals, adjustment.Currency)
		sacc := agentStatementCurrencyAccumulator(statementTotals, adjustment.PaymentProvider, adjustment.Currency)
		counts := agentManifestCounts(statementCounts, adjustment.PaymentProvider)
		if adjustment.EventType == AgentPaymentEventTypeChargeback {
			macc.Chargeback = macc.Chargeback.Add(gross)
			sacc.Dispute = sacc.Dispute.Add(gross)
			counts.Dispute++
			chargebackIDs[adjustment.GlobalPaymentID] = struct{}{}
		} else {
			macc.Refund = macc.Refund.Add(gross)
			sacc.Refund = sacc.Refund.Add(gross)
			counts.Refund++
			refundByPayment[adjustment.GlobalPaymentID] = refundByPayment[adjustment.GlobalPaymentID].Add(gross)
			if adjustment.EventType == AgentPaymentEventTypeCancelled {
				cancelledIDs[adjustment.GlobalPaymentID] = struct{}{}
			}
		}
		macc.Fee, macc.Net = macc.Fee.Sub(fee), macc.Net.Sub(net)
		sacc.Fee, sacc.Net, sacc.Normalized = sacc.Fee.Sub(fee), sacc.Net.Sub(net), sacc.Normalized.Sub(normalized)
		state := paymentStates[adjustment.GlobalPaymentID]
		if state == nil {
			return nil, ErrAgentPaymentPeriodConflict
		}
		if adjustment.EventType == AgentPaymentEventTypeChargeback {
			state.Chargeback = state.Chargeback.Add(gross)
		} else {
			state.Refund = state.Refund.Add(gross)
		}
		state.Fee, state.Net, state.Normalized = state.Fee.Sub(fee), state.Net.Sub(net), state.Normalized.Sub(normalized)
		evidenceRows = append(evidenceRows, agentManifestEvidenceDigestRow{
			Provider: adjustment.PaymentProvider, FeeEvidenceReference: adjustment.FeeEvidenceReference,
			EventID: adjustment.EventID, EventType: adjustment.EventType,
			GlobalPaymentID: adjustment.GlobalPaymentID, OrderVersion: adjustment.OrderVersion,
		})
	}

	for index := range signedAdjustments {
		adjustment := &signedAdjustments[index]
		eventType, err := agentPaymentSignedEffectEventType(adjustment)
		if err != nil || adjustment.BusinessPeriod != period || adjustment.EvidenceClaimID <= 0 ||
			!validFeeEvidenceReference(adjustment.PaymentProvider, adjustment.FeeEvidenceReference) {
			return nil, fmt.Errorf("%w: signed adjustment %s is invalid", ErrAgentPaymentPeriodConflict, adjustment.AdjustmentID)
		}
		eventID := agentPaymentSignedEffectEventID(adjustment.AdjustmentID)
		var mapping AgentPaymentSourceSequence
		lookup := tx.Where("event_id = ?", eventID).First(&mapping).Error
		if errors.Is(lookup, gorm.ErrRecordNotFound) {
			return nil, fmt.Errorf("%w: signed adjustment %s has no durable source event", ErrAgentPaymentPeriodNotReady, adjustment.AdjustmentID)
		}
		if lookup != nil {
			return nil, lookup
		}
		if mapping.EventType != eventType || mapping.ID <= 0 {
			return nil, ErrAgentPaymentPeriodConflict
		}
		// An after-cutoff correction is intentionally sequenced after the
		// immutable period.closed fence and first appears in generation two.
		if mapping.ID >= reservation.SourceSequence {
			continue
		}
		if mapping.ID < segmentStart {
			return nil, ErrAgentPaymentPeriodConflict
		}
		outbox, inboxCanonical, err := agentManifestCanonicalOutboxDataTx(tx, mapping.ID, eventID, eventType)
		if err != nil {
			return nil, err
		}
		expectedInbox, _, err := agentPaymentSignedEffectCanonical(adjustment, 0)
		if err != nil || !bytes.Equal(inboxCanonical, expectedInbox) {
			return nil, fmt.Errorf("%w: signed adjustment %s outbox changed", ErrAgentPaymentPeriodConflict, adjustment.AdjustmentID)
		}
		canonical, data, err := agentPaymentSignedEffectCanonical(adjustment, 1)
		if err != nil {
			return nil, err
		}
		rows = append(rows, newAgentManifestRow(adjustment.GlobalPaymentID, adjustment.OrderVersion, outbox, canonical))
		gross, _ := parseFinancialDecimal(data.ProviderGrossEffect, 6)
		fee, _ := parseFinancialDecimal(data.ProviderFeeEffect, 6)
		net, _ := parseFinancialDecimal(data.ProviderNetEffect, 6)
		normalized, _ := parseFinancialDecimal(data.NormalizedUEffect, 6)
		if err := validateProviderAndBusinessEffects(adjustment); err != nil {
			return nil, fmt.Errorf("%w: signed adjustment %s provider/business effects conflict", ErrAgentPaymentPeriodConflict, adjustment.AdjustmentID)
		}
		providerGross, _ := parseFinancialDecimal(adjustment.ProviderGrossEffect, 6)
		providerFee, _ := parseFinancialDecimal(adjustment.ProviderFeeEffect, 6)
		providerNet, _ := parseFinancialDecimal(adjustment.ProviderNetEffect, 6)
		providerNormalized, _ := parseFinancialDecimal(adjustment.NormalizedUEffect, 6)
		macc := agentManifestCurrencyAccumulator(manifestTotals, adjustment.Currency)
		if adjustment.ProviderEffectCategory == AgentProviderEffectRefund {
			macc.Refund = macc.Refund.Sub(gross)
		} else if adjustment.ProviderEffectCategory == AgentProviderEffectChargeback {
			macc.Chargeback = macc.Chargeback.Sub(gross)
		}
		macc.Fee, macc.Net = macc.Fee.Add(fee), macc.Net.Add(net)
		sacc := agentStatementCurrencyAccumulator(statementTotals, adjustment.PaymentProvider, adjustment.Currency)
		counts := agentManifestCounts(statementCounts, adjustment.PaymentProvider)
		if adjustment.ProviderEffectCategory == AgentProviderEffectRefund {
			sacc.Refund = sacc.Refund.Sub(providerGross)
			counts.Refund++
		} else if adjustment.ProviderEffectCategory == AgentProviderEffectChargeback {
			sacc.Dispute = sacc.Dispute.Sub(providerGross)
			counts.Dispute++
		}
		sacc.Fee, sacc.Net, sacc.Normalized = sacc.Fee.Add(providerFee), sacc.Net.Add(providerNet), sacc.Normalized.Add(providerNormalized)
		state := paymentStates[adjustment.GlobalPaymentID]
		if state == nil || state.Gross.IsZero() {
			return nil, ErrAgentPaymentPeriodConflict
		}
		if adjustment.ProviderEffectCategory == AgentProviderEffectRefund {
			state.Refund = state.Refund.Sub(gross)
		} else if adjustment.ProviderEffectCategory == AgentProviderEffectChargeback {
			state.Chargeback = state.Chargeback.Sub(gross)
		}
		state.Fee, state.Net, state.Normalized = state.Fee.Add(fee), state.Net.Add(net), state.Normalized.Add(normalized)
		evidenceRows = append(evidenceRows, agentManifestEvidenceDigestRow{
			Provider: adjustment.PaymentProvider, FeeEvidenceReference: adjustment.FeeEvidenceReference,
			EventID: eventID, EventType: eventType, GlobalPaymentID: adjustment.GlobalPaymentID,
			OrderVersion: adjustment.OrderVersion,
		})
	}

	exclusionFacts := make([]AuthoritativePaymentFeeReconciliation, len(exclusions))
	for index := range exclusions {
		exclusion := &exclusions[index]
		if exclusion.OrderSequence <= 0 || exclusion.OrderVersion <= 0 || exclusion.SubmittedBy == exclusion.ApprovedBy ||
			!validAgentOperatorIdentity(exclusion.SubmittedBy) || !validAgentOperatorIdentity(exclusion.ApprovedBy) {
			return nil, fmt.Errorf("%w: exclusion %s lacks maker-checker approval", ErrAgentPaymentPeriodNotReady, exclusion.EventID)
		}
		facts, err := NewAuthoritativePaymentFeeReconciliation(
			exclusion.PaymentProvider, exclusion.SourceOrderID, exclusion.ProviderPaymentReference,
			exclusion.GrossAmount, exclusion.ChannelFeeAmount, exclusion.NetAmount,
			exclusion.Currency, exclusion.FeeEvidenceReference,
		)
		if err != nil {
			return nil, fmt.Errorf("%w: exclusion %s actual fee: %v", ErrAgentPaymentPeriodNotReady, exclusion.EventID, err)
		}
		exclusionFacts[index] = facts
		var colliding int64
		if err := tx.Model(&AgentPaymentReconciliation{}).Where(
			"payment_provider = ? AND source_order_id = ?", exclusion.PaymentProvider, exclusion.SourceOrderID,
		).Count(&colliding).Error; err != nil {
			return nil, err
		}
		if colliding != 0 {
			return nil, fmt.Errorf("%w: exclusion %s cannot mask a payment reconciliation", ErrAgentPaymentPeriodNotReady, exclusion.EventID)
		}
		gross, _ := parseFinancialDecimal(facts.GrossAmount, 6)
		fee, _ := parseFinancialDecimal(facts.ChannelFeeAmount, 6)
		net, _ := parseFinancialDecimal(facts.NetAmount, 6)
		macc := agentManifestCurrencyAccumulator(manifestTotals, exclusion.Currency)
		macc.ExcludedGross = macc.ExcludedGross.Add(gross)
		sacc := agentStatementCurrencyAccumulator(statementTotals, exclusion.PaymentProvider, exclusion.Currency)
		sacc.Gross, sacc.Fee, sacc.Net = sacc.Gross.Add(gross), sacc.Fee.Add(fee), sacc.Net.Add(net)
		agentManifestCounts(statementCounts, exclusion.PaymentProvider).Success++
	}

	providers, err := decodeAgentProviderCoverage(state.ProviderCoverageJSON)
	if err != nil {
		return nil, err
	}
	_, statementReferences, err := reconcileAgentProviderStatementsTx(
		tx, period, startText, cutoffText, providers, statementTotals, statementCounts,
	)
	if err != nil {
		return nil, err
	}
	for index := range exclusions {
		exclusion := &exclusions[index]
		statementReference, exists := statementReferences[exclusion.PaymentProvider]
		if !exists {
			return nil, fmt.Errorf(
				"%w: exclusion %s is not bound to an approved provider statement",
				ErrAgentPaymentPeriodNotReady,
				exclusion.EventID,
			)
		}
		canonicalData := agentPaymentExcludedCanonicalData{
			SourceOrderID: exclusion.SourceOrderID, GlobalPaymentID: exclusion.GlobalPaymentID,
			OrderVersion: exclusion.OrderVersion, Currency: exclusion.Currency,
			GrossAmount: exclusionFacts[index].GrossAmount, PaymentProvider: exclusion.PaymentProvider,
			ProviderStatementReference: statementReference,
			ExclusionReason:            exclusion.ExclusionReason,
			ExcludedAt:                 exclusion.ExcludedAt,
			SnapshotGeneration:         1,
		}
		canonical, err := common.Marshal(canonicalData)
		if err != nil {
			return nil, err
		}
		rowDigest := sha256.Sum256(canonical)
		rows = append(rows, AgentPaymentPeriodManifestRow{
			CanonicalKey:    agentManifestCanonicalKey(exclusion.GlobalPaymentID, exclusion.OrderVersion),
			GlobalPaymentID: exclusion.GlobalPaymentID, OrderVersion: exclusion.OrderVersion,
			EventID: exclusion.EventID, EventType: AgentPaymentEventTypeExcluded, EventVersion: 1,
			OutboxSequence: 0, OccurredAt: exclusion.ExcludedAt, CanonicalJSON: string(canonical),
			RowSHA256: hex.EncodeToString(rowDigest[:]),
		})
		evidenceRows = append(evidenceRows, agentManifestEvidenceDigestRow{
			Provider: exclusion.PaymentProvider, ProviderStatementReference: statementReference,
			EventID: exclusion.EventID, EventType: AgentPaymentEventTypeExcluded,
			GlobalPaymentID: exclusion.GlobalPaymentID, OrderVersion: exclusion.OrderVersion,
		})
	}
	evidenceDigest, err := agentManifestEvidenceDigest(evidenceRows)
	if err != nil {
		return nil, err
	}

	sort.Slice(rows, func(i, j int) bool {
		if rows[i].GlobalPaymentID != rows[j].GlobalPaymentID {
			return rows[i].GlobalPaymentID < rows[j].GlobalPaymentID
		}
		if rows[i].OrderVersion != rows[j].OrderVersion {
			return rows[i].OrderVersion < rows[j].OrderVersion
		}
		return rows[i].EventID < rows[j].EventID
	})
	rowHasher := sha256.New()
	for index := range rows {
		rows[index].RowSequence = int64(index + 1)
		if index > 0 && rows[index-1].CanonicalKey == rows[index].CanonicalKey {
			return nil, fmt.Errorf("%w: duplicate canonical payment/order version", ErrAgentPaymentPeriodConflict)
		}
		_, _ = rowHasher.Write([]byte(rows[index].CanonicalJSON))
		_, _ = rowHasher.Write([]byte{'\n'})
	}
	canonicalDigest := hex.EncodeToString(rowHasher.Sum(nil))
	replayedTotals, orderCounts, replayedExcludedCount, replayedMaximumEvent, replayedEvidenceDigest, err :=
		replayAgentPaymentManifestRows(rows, 1)
	if err != nil {
		return nil, fmt.Errorf("%w: manifest row replay: %v", ErrAgentPaymentPeriodConflict, err)
	}
	if replayedExcludedCount != int64(len(exclusions)) {
		return nil, fmt.Errorf("%w: manifest exclusion replay count differs", ErrAgentPaymentPeriodConflict)
	}
	if replayedMaximumEvent > maxOutbox {
		return nil, fmt.Errorf("%w: manifest replay exceeds the reserved event segment", ErrAgentPaymentPeriodConflict)
	}
	if replayedEvidenceDigest != evidenceDigest {
		return nil, fmt.Errorf("%w: manifest replay evidence digest differs", ErrAgentPaymentPeriodConflict)
	}
	totals := replayedTotals
	totalsJSON, err := common.Marshal(totals)
	if err != nil {
		return nil, err
	}
	manifest := AgentPaymentPeriodManifest{
		Source: AgentPaymentEventSource, Kind: AgentPaymentManifestKind, Period: period,
		ManifestVersion: agentPaymentManifestVersion, Generation: 1,
		SnapshotSemantics:              AgentPaymentFullSnapshotSemantics,
		PreviousSnapshotID:             AgentPaymentInitialChainAnchor,
		PreviousManifestIdentitySHA256: AgentPaymentInitialChainAnchor,
		CorrectionReason:               AgentPaymentInitialCorrectionReason,
		CorrectionEvidenceSHA256:       AgentPaymentInitialChainAnchor,
		GenerationCreatedAt:            utcMicrosecondText(current), GenerationSourceSequence: reservation.SourceSequence,
		MonthStartAt: startText, CutoffAt: cutoffText,
		InputEventCount: outboxCount, InputEventsSHA256: inputDigest,
		CanonicalRowCount: int64(len(rows)), CanonicalRowsSHA256: canonicalDigest,
		MaxEventSequence: maxOutbox, MaxOrderSequence: orderBarrier,
		OutboxSequenceKind: AgentOutboxSequenceKind, MinOutboxSequence: minOutbox,
		OutboxEventCount: outboxCount, MaxOutboxSequence: maxOutbox,
		SuccessfulOrderCount: orderCounts.Successful, PartialRefundOrderCount: orderCounts.Partial,
		FullRefundOrderCount: orderCounts.Full, ChargebackOrderCount: orderCounts.Chargeback,
		ExcludedOrderCount: int64(len(exclusions)), CurrencyTotalsJSON: string(totalsJSON),
		ProviderStatementsSHA256: evidenceDigest,
		FeeReconciliationStatus:  AgentPaymentManifestFeeStatus, PendingFeeReconciliationCount: 0,
		PeriodClosedSourceSequence: reservation.SourceSequence,
		PublishedAt:                utcMicrosecondText(current),
		CreatedAt:                  now,
	}
	identity, err := computeAgentManifestSnapshotIdentity(&manifest)
	if err != nil {
		return nil, err
	}
	manifest.SnapshotID = identity
	for index := range rows {
		rows[index].SnapshotID = identity
	}
	return &agentPaymentManifestCandidate{
		Manifest: manifest, Rows: rows, PreviousCloseSourceSequence: previousCloseSourceSequence,
	}, nil
}

func classifyAgentManifestSignedOrders(
	payments []AgentPaymentReconciliation,
	states map[string]*agentManifestPaymentState,
	cancelledIDs map[string]struct{},
) (agentManifestOrderCounts, error) {
	var counts agentManifestOrderCounts
	for index := range payments {
		payment := &payments[index]
		state := states[payment.GlobalPaymentID]
		if state == nil || !state.Gross.IsPositive() || state.Refund.IsNegative() || state.Chargeback.IsNegative() ||
			state.Fee.IsNegative() || state.Refund.Add(state.Chargeback).GreaterThan(state.Gross) ||
			!state.Gross.Sub(state.Refund).Sub(state.Chargeback).Sub(state.Fee).Equal(state.Net) {
			return agentManifestOrderCounts{}, fmt.Errorf("%w: signed state for %s does not close", ErrAgentPaymentPeriodConflict, payment.GlobalPaymentID)
		}
		if _, cancelled := cancelledIDs[payment.GlobalPaymentID]; cancelled && !state.Refund.Equal(state.Gross) {
			return agentManifestOrderCounts{}, fmt.Errorf("%w: cancellation %s is not a full reversal", ErrAgentPaymentPeriodConflict, payment.GlobalPaymentID)
		}
		switch {
		case state.Refund.IsZero() && state.Chargeback.IsZero():
			counts.Successful++
		case state.Chargeback.IsPositive():
			counts.Chargeback++
		case state.Refund.Equal(state.Gross):
			counts.Full++
		case state.Refund.IsPositive() && state.Refund.LessThan(state.Gross):
			counts.Partial++
		default:
			return agentManifestOrderCounts{}, ErrAgentPaymentPeriodConflict
		}
	}
	return counts, nil
}

func classifyAgentManifestOrders(
	payments []AgentPaymentReconciliation,
	grossByPayment map[string]decimal.Decimal,
	refundByPayment map[string]decimal.Decimal,
	chargebackIDs map[string]struct{},
	cancelledIDs map[string]struct{},
) (agentManifestOrderCounts, error) {
	var counts agentManifestOrderCounts
	for _, payment := range payments {
		gross := grossByPayment[payment.GlobalPaymentID]
		if _, chargedBack := chargebackIDs[payment.GlobalPaymentID]; chargedBack {
			counts.Chargeback++
			continue
		}
		refunded := refundByPayment[payment.GlobalPaymentID]
		if _, cancelled := cancelledIDs[payment.GlobalPaymentID]; cancelled && !refunded.Equal(gross) {
			return agentManifestOrderCounts{}, fmt.Errorf("%w: cancellation %s is not a full reversal", ErrAgentPaymentPeriodConflict, payment.GlobalPaymentID)
		}
		if refunded.Equal(gross) {
			counts.Full++
		} else if refunded.IsPositive() && refunded.LessThan(gross) {
			counts.Partial++
		} else if refunded.IsZero() {
			counts.Successful++
		} else {
			return agentManifestOrderCounts{}, fmt.Errorf("%w: refund total for %s exceeds its gross payment", ErrAgentPaymentPeriodConflict, payment.GlobalPaymentID)
		}
	}
	return counts, nil
}

func agentManifestCanonicalForGeneration(
	row *AgentPaymentPeriodManifestRow,
	generation int,
	activeSigned map[string]bool,
) ([]byte, bool, error) {
	if row == nil || generation <= 0 || !json.Valid([]byte(row.CanonicalJSON)) {
		return nil, false, ErrAgentPaymentPeriodConflict
	}
	canonical := []byte(row.CanonicalJSON)
	switch row.EventType {
	case AgentPaymentEventTypeSucceeded:
		encoded, err := agentPaymentSucceededSnapshotCanonical(canonical, generation)
		return encoded, true, err
	case AgentPaymentEventTypeExcluded:
		var value agentPaymentExcludedCanonicalData
		if err := json.Unmarshal(canonical, &value); err != nil {
			return nil, false, err
		}
		value.SnapshotGeneration = generation
		encoded, err := common.Marshal(value)
		return encoded, true, err
	}
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(canonical, &probe); err != nil {
		return nil, false, err
	}
	if _, signed := probe["provider_gross_effect"]; !signed {
		encoded, _, err := agentPaymentLegacySignedCanonical(canonical, row.EventType, generation)
		return encoded, true, err
	}
	var value agentPaymentSignedEffectCanonicalData
	if err := json.Unmarshal(canonical, &value); err != nil {
		return nil, false, err
	}
	if active, known := activeSigned[value.AdjustmentID]; known && !active {
		return nil, false, nil
	}
	value.SnapshotGeneration = generation
	encoded, err := common.Marshal(value)
	return encoded, true, err
}

func agentManifestFixed(value string, scale int32, signed bool) (decimal.Decimal, error) {
	parsed, err := parseFinancialDecimal(value, scale)
	if err != nil || parsed.StringFixed(scale) != value || !signed && parsed.IsNegative() {
		return decimal.Zero, ErrAgentPaymentPeriodConflict
	}
	return parsed, nil
}

func agentManifestSignedEventMatches(eventType, category string, gross decimal.Decimal) bool {
	switch eventType {
	case AgentPaymentEventTypeRefunded, AgentPaymentEventTypeCancelled:
		return category == AgentProviderEffectRefund && gross.IsNegative()
	case AgentPaymentEventTypeChargeback:
		return category == AgentProviderEffectChargeback && gross.IsNegative()
	case AgentPaymentEventTypeRestored:
		return (category == AgentProviderEffectRefund || category == AgentProviderEffectChargeback) && gross.IsPositive()
	case AgentPaymentEventTypeFeeAdjusted:
		return category == AgentProviderEffectFee && gross.IsZero()
	default:
		return false
	}
}

func validateAgentPaymentOrderSequenceBarrierTx(tx *gorm.DB, barrier int64) error {
	if barrier < 0 {
		return ErrAgentPaymentPeriodConflict
	}
	var count int64
	if err := tx.Model(&AgentPaymentOrderSequence{}).Where("id > 0 AND id <= ?", barrier).Count(&count).Error; err != nil {
		return err
	}
	if count != barrier {
		return fmt.Errorf("%w: order sequence barrier=%d count=%d", ErrAgentPaymentPeriodConflict, barrier, count)
	}
	if barrier == 0 {
		return nil
	}
	var minimum, maximum int64
	if err := tx.Model(&AgentPaymentOrderSequence{}).Select("MIN(id)").Scan(&minimum).Error; err != nil {
		return err
	}
	if err := tx.Model(&AgentPaymentOrderSequence{}).Select("MAX(id)").Scan(&maximum).Error; err != nil {
		return err
	}
	if minimum != 1 || maximum != barrier {
		return ErrAgentPaymentPeriodConflict
	}
	return nil
}

func agentManifestInputEventDigestTx(
	tx *gorm.DB,
	segmentStart int64,
	periodClosedSourceSequence int64,
	monthStart time.Time,
	cutoff time.Time,
) (int64, int64, int64, string, error) {
	if segmentStart <= 0 || periodClosedSourceSequence < segmentStart || monthStart.IsZero() || cutoff.Before(monthStart) {
		return 0, 0, 0, "", ErrAgentPaymentPeriodConflict
	}
	var unsequenced int64
	if err := tx.Model(&AgentEventOutbox{}).Where("source_sequence <= 0").Count(&unsequenced).Error; err != nil {
		return 0, 0, 0, "", err
	}
	if unsequenced != 0 {
		return 0, 0, 0, "", fmt.Errorf("%w: %d outbox rows lack a dedicated source sequence", ErrAgentPaymentPeriodConflict, unsequenced)
	}
	hasher := sha256.New()
	var count, minimum, maximum int64
	cursor := segmentStart - 1
	for {
		var rows []AgentEventOutbox
		query := tx.Where("source_sequence >= ? AND source_sequence > ? AND source_sequence < ?", segmentStart, cursor, periodClosedSourceSequence).
			Order("source_sequence asc").Limit(agentPaymentManifestScanBatchSize)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Find(&rows).Error; err != nil {
			return 0, 0, 0, "", err
		}
		if len(rows) == 0 {
			break
		}
		for index := range rows {
			row := &rows[index]
			expected := segmentStart + count
			if row.SourceSequence != expected {
				return 0, 0, 0, "", fmt.Errorf("%w: event sequence expected %d got %d", ErrAgentPaymentPeriodConflict, expected, row.SourceSequence)
			}
			if row.Status != AgentEventOutboxStatusSent || row.DeliveredAt <= 0 || row.LockedBy != "" || row.LockedUntil != 0 {
				return 0, 0, 0, "", fmt.Errorf("%w: source sequence %d is not durably delivered", ErrAgentPaymentPeriodNotReady, row.SourceSequence)
			}
			if row.EventVersion != 1 || row.Source != AgentPaymentEventSource || row.OccurredAt == "" || !json.Valid([]byte(row.Payload)) {
				return 0, 0, 0, "", fmt.Errorf("%w: source sequence %d metadata is invalid", ErrAgentPaymentPeriodConflict, row.SourceSequence)
			}
			occurred, err := time.Parse(time.RFC3339Nano, row.OccurredAt)
			if err != nil || utcMicrosecondText(occurred) != row.OccurredAt || occurred.Before(monthStart) || occurred.After(cutoff) {
				return 0, 0, 0, "", fmt.Errorf("%w: source sequence %d lies outside its reserved month", ErrAgentPaymentPeriodConflict, row.SourceSequence)
			}
			var envelope agentManifestEventEnvelope
			if err := json.Unmarshal([]byte(row.Payload), &envelope); err != nil || envelope.EventID != row.EventID ||
				envelope.EventType != row.EventType || envelope.EventVersion != row.EventVersion || envelope.Source != row.Source ||
				envelope.SourceSequence != row.SourceSequence || envelope.OccurredAt != row.OccurredAt {
				return 0, 0, 0, "", fmt.Errorf("%w: source sequence %d payload metadata mismatch", ErrAgentPaymentPeriodConflict, row.SourceSequence)
			}
			var mapping AgentPaymentSourceSequence
			if err := tx.Where("id = ? AND event_id = ? AND event_type = ?", row.SourceSequence, row.EventID, row.EventType).First(&mapping).Error; err != nil {
				return 0, 0, 0, "", fmt.Errorf("%w: source sequence %d mapping: %v", ErrAgentPaymentPeriodConflict, row.SourceSequence, err)
			}
			payloadDigest := sha256.Sum256([]byte(row.Payload))
			line, err := common.Marshal(agentManifestInputEventDigestRow{
				Sequence: row.SourceSequence, EventID: row.EventID, EventType: row.EventType,
				EventVersion: row.EventVersion, Source: row.Source, Destination: AgentPaymentManifestDestination,
				OccurredAt: row.OccurredAt, PayloadSHA256: hex.EncodeToString(payloadDigest[:]),
			})
			if err != nil {
				return 0, 0, 0, "", err
			}
			_, _ = hasher.Write(line)
			_, _ = hasher.Write([]byte{'\n'})
			if minimum == 0 {
				minimum = row.SourceSequence
			}
			cursor, maximum, count = row.SourceSequence, row.SourceSequence, count+1
		}
		if len(rows) < agentPaymentManifestScanBatchSize {
			break
		}
	}
	expectedCount := periodClosedSourceSequence - segmentStart
	if count != expectedCount || (count > 0 && (minimum != segmentStart || maximum != periodClosedSourceSequence-1)) ||
		(count == 0 && (minimum != 0 || maximum != 0)) {
		return 0, 0, 0, "", fmt.Errorf("%w: monthly event segment start=%d close=%d count=%d min=%d max=%d",
			ErrAgentPaymentPeriodConflict, segmentStart, periodClosedSourceSequence, count, minimum, maximum)
	}
	return minimum, count, maximum, hex.EncodeToString(hasher.Sum(nil)), nil
}

func agentManifestCanonicalOutboxDataTx(tx *gorm.DB, sequence int64, eventID, eventType string) (*AgentEventOutbox, []byte, error) {
	var outbox AgentEventOutbox
	if err := tx.Where("source_sequence = ? AND event_id = ?", sequence, eventID).First(&outbox).Error; err != nil {
		return nil, nil, err
	}
	if outbox.EventType != eventType || outbox.EventVersion != 1 || outbox.Source != AgentPaymentEventSource ||
		outbox.Status != AgentEventOutboxStatusSent || outbox.DeliveredAt <= 0 || outbox.SourceSequence <= 0 {
		return nil, nil, fmt.Errorf("%w: event %s is not a delivered authoritative outbox", ErrAgentPaymentPeriodNotReady, eventID)
	}
	var envelope agentManifestEventEnvelope
	if err := json.Unmarshal([]byte(outbox.Payload), &envelope); err != nil || envelope.EventID != outbox.EventID ||
		envelope.EventType != outbox.EventType || envelope.EventVersion != outbox.EventVersion ||
		envelope.Source != outbox.Source || envelope.SourceSequence != outbox.SourceSequence || envelope.OccurredAt != outbox.OccurredAt {
		return nil, nil, ErrAgentPaymentPeriodConflict
	}
	buffer := bytes.NewBuffer(nil)
	if err := json.Compact(buffer, envelope.Data); err != nil {
		return nil, nil, err
	}
	return &outbox, buffer.Bytes(), nil
}

func newAgentManifestRow(globalPaymentID string, orderVersion int64, outbox *AgentEventOutbox, canonical []byte) AgentPaymentPeriodManifestRow {
	digest := sha256.Sum256(canonical)
	return AgentPaymentPeriodManifestRow{
		CanonicalKey: agentManifestCanonicalKey(globalPaymentID, orderVersion), GlobalPaymentID: globalPaymentID,
		OrderVersion: orderVersion, EventID: outbox.EventID, EventType: outbox.EventType,
		EventVersion: outbox.EventVersion, OutboxSequence: outbox.SourceSequence, OccurredAt: outbox.OccurredAt,
		CanonicalJSON: string(canonical), RowSHA256: hex.EncodeToString(digest[:]),
	}
}

func agentManifestCanonicalKey(globalPaymentID string, orderVersion int64) string {
	return globalPaymentID + "\n" + fmt.Sprintf("%020d", orderVersion)
}

type agentManifestProviderCounts struct{ Success, Refund, Dispute int64 }

func agentManifestCounts(target map[string]*agentManifestProviderCounts, provider string) *agentManifestProviderCounts {
	value := target[provider]
	if value == nil {
		value = &agentManifestProviderCounts{}
		target[provider] = value
	}
	return value
}

func agentManifestCurrencyAccumulator(target map[string]*agentManifestAmountAccumulator, currency string) *agentManifestAmountAccumulator {
	value := target[currency]
	if value == nil {
		value = &agentManifestAmountAccumulator{}
		target[currency] = value
	}
	return value
}

func agentStatementCurrencyAccumulator(target map[string]map[string]*agentStatementAccumulator, provider, currency string) *agentStatementAccumulator {
	byCurrency := target[provider]
	if byCurrency == nil {
		byCurrency = make(map[string]*agentStatementAccumulator)
		target[provider] = byCurrency
	}
	value := byCurrency[currency]
	if value == nil {
		value = &agentStatementAccumulator{}
		byCurrency[currency] = value
	}
	return value
}

func agentManifestCurrencyTotals(values map[string]*agentManifestAmountAccumulator) []AgentPaymentManifestCurrencyTotal {
	currencies := make([]string, 0, len(values))
	for currency := range values {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)
	output := make([]AgentPaymentManifestCurrencyTotal, 0, len(currencies))
	for _, currency := range currencies {
		value := values[currency]
		output = append(output, AgentPaymentManifestCurrencyTotal{
			Currency: currency, SuccessfulGrossAmount: value.SuccessfulGross.StringFixed(6),
			RefundAmount: value.Refund.StringFixed(6), ChargebackAmount: value.Chargeback.StringFixed(6),
			ChannelFeeAmount: value.Fee.StringFixed(6), NetAmount: value.Net.StringFixed(6),
			ExcludedGrossAmount: value.ExcludedGross.StringFixed(6),
		})
	}
	return output
}

func reconcileAgentProviderStatementsTx(tx *gorm.DB, period, startText, cutoffText string, providers []string,
	totals map[string]map[string]*agentStatementAccumulator, counts map[string]*agentManifestProviderCounts,
) (string, map[string]string, error) {
	statements := make([]AgentPaymentProviderStatement, 0, len(providers))
	references := make(map[string]string, len(providers))
	for _, provider := range providers {
		var statement AgentPaymentProviderStatement
		if err := tx.Where("period = ? AND payment_provider = ?", period, provider).First(&statement).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return "", nil, fmt.Errorf("%w: approved %s provider statement is missing", ErrAgentPaymentPeriodNotReady, provider)
			}
			return "", nil, err
		}
		if statement.Status != AgentProviderStatementStatusApproved || statement.SubmittedBy == statement.ReviewedBy || statement.ReviewedBy == "" ||
			statement.ReportRangeStart != startText || statement.ReportRangeEnd != cutoffText || statement.CutoffAt != cutoffText {
			return "", nil, fmt.Errorf("%w: %s provider statement lacks full-range maker-checker approval", ErrAgentPaymentPeriodNotReady, provider)
		}
		var content agentProviderStatementContent
		if err := common.Unmarshal([]byte(statement.CurrencyTotalsJSON), &content); err != nil {
			return "", nil, err
		}
		contentDigest := sha256.Sum256([]byte(statement.CurrencyTotalsJSON))
		if hex.EncodeToString(contentDigest[:]) != statement.ContentSHA256 ||
			content.Period != statement.Period || content.PaymentProvider != statement.PaymentProvider ||
			content.CutoffAt != statement.CutoffAt || content.ReportRangeStart != statement.ReportRangeStart ||
			content.ReportRangeEnd != statement.ReportRangeEnd || content.ProviderReportID != statement.ProviderReportID ||
			content.ProviderReportHash != statement.ProviderReportHash || content.SuccessCount != statement.SuccessCount ||
			content.RefundCount != statement.RefundCount || content.DisputeCount != statement.DisputeCount ||
			content.SubmittedBy != statement.SubmittedBy {
			return "", nil, fmt.Errorf("%w: %s provider statement content is not immutable", ErrAgentPaymentPeriodNotReady, provider)
		}
		providerCounts := counts[provider]
		if providerCounts == nil {
			providerCounts = &agentManifestProviderCounts{}
		}
		if statement.SuccessCount != providerCounts.Success || statement.RefundCount != providerCounts.Refund || statement.DisputeCount != providerCounts.Dispute {
			return "", nil, fmt.Errorf("%w: %s provider statement counts do not match authoritative rows", ErrAgentPaymentPeriodNotReady, provider)
		}
		expected := agentStatementTotals(totals[provider])
		if !sameAgentProviderTotals(content.CurrencyTotals, expected) {
			return "", nil, fmt.Errorf("%w: %s provider statement totals do not match authoritative rows", ErrAgentPaymentPeriodNotReady, provider)
		}
		reference := "provider_statement:v1:" + provider + ":" + statement.ContentSHA256
		if !validAgentProviderStatementReference(provider, reference) {
			return "", nil, fmt.Errorf("%w: %s provider statement reference is invalid", ErrAgentPaymentPeriodNotReady, provider)
		}
		references[provider] = reference
		statements = append(statements, statement)
	}
	digest, err := approvedAgentProviderStatementDigest(statements)
	if err != nil {
		return "", nil, err
	}
	return digest, references, nil
}

func agentStatementTotals(values map[string]*agentStatementAccumulator) []AgentProviderStatementCurrencyTotal {
	currencies := make([]string, 0, len(values))
	for currency := range values {
		currencies = append(currencies, currency)
	}
	sort.Strings(currencies)
	output := make([]AgentProviderStatementCurrencyTotal, 0, len(currencies))
	for _, currency := range currencies {
		value := values[currency]
		output = append(output, AgentProviderStatementCurrencyTotal{
			Currency: currency, GrossAmount: value.Gross.StringFixed(6), RefundAmount: value.Refund.StringFixed(6),
			DisputeAmount: value.Dispute.StringFixed(6), FeeAmount: value.Fee.StringFixed(6),
			NetAmount: value.Net.StringFixed(6), NormalizedNetUAmount: value.Normalized.StringFixed(6),
		})
	}
	return output
}

func sameAgentProviderTotals(left, right []AgentProviderStatementCurrencyTotal) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index] != right[index] {
			return false
		}
	}
	return true
}

func agentManifestEvidenceDigest(rows []agentManifestEvidenceDigestRow) (string, error) {
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].GlobalPaymentID != rows[j].GlobalPaymentID {
			return rows[i].GlobalPaymentID < rows[j].GlobalPaymentID
		}
		if rows[i].OrderVersion != rows[j].OrderVersion {
			return rows[i].OrderVersion < rows[j].OrderVersion
		}
		return rows[i].EventID < rows[j].EventID
	})
	hasher := sha256.New()
	for _, row := range rows {
		validReference := row.EventType == AgentPaymentEventTypeExcluded &&
			row.FeeEvidenceReference == "" &&
			validAgentProviderStatementReference(row.Provider, row.ProviderStatementReference)
		if row.EventType != AgentPaymentEventTypeExcluded {
			validReference = row.ProviderStatementReference == "" &&
				validFeeEvidenceReference(row.Provider, row.FeeEvidenceReference)
		}
		if !validReference || !providerReferencePattern.MatchString(row.EventID) ||
			!providerReferencePattern.MatchString(row.GlobalPaymentID) || row.OrderVersion <= 0 ||
			(row.EventType != AgentPaymentEventTypeSucceeded &&
				!agentPaymentManifestAdjustmentEventType(row.EventType) &&
				row.EventType != AgentPaymentEventTypeExcluded) {
			return "", errors.New("agent manifest provider evidence digest row is invalid")
		}
		line, err := common.Marshal(row)
		if err != nil {
			return "", err
		}
		_, _ = hasher.Write(line)
		_, _ = hasher.Write([]byte{'\n'})
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func agentPaymentManifestAdjustmentEventType(eventType string) bool {
	return agentPaymentAdjustmentEventType(eventType) ||
		eventType == AgentPaymentEventTypeRestored || eventType == AgentPaymentEventTypeFeeAdjusted
}

func validAgentProviderStatementReference(provider, reference string) bool {
	if provider != strings.TrimSpace(provider) || provider != strings.ToLower(provider) {
		return false
	}
	prefix := "provider_statement:v1:" + provider + ":"
	return agentCommissionPaymentProvider(provider) &&
		strings.HasPrefix(reference, prefix) &&
		len(reference) == len(prefix)+64 &&
		lowerHexSHA256Pattern.MatchString(reference[len(prefix):])
}

type agentManifestSnapshotIdentity struct {
	Source                         string `json:"source"`
	Kind                           string `json:"kind"`
	Period                         string `json:"period"`
	ManifestVersion                int    `json:"manifest_version"`
	Generation                     int    `json:"generation,omitempty"`
	SnapshotSemantics              string `json:"snapshot_semantics,omitempty"`
	PreviousSnapshotID             string `json:"previous_snapshot_id,omitempty"`
	PreviousManifestIdentitySHA256 string `json:"previous_manifest_identity_sha256,omitempty"`
	CorrectionReason               string `json:"correction_reason,omitempty"`
	CorrectionEvidenceSHA256       string `json:"correction_evidence_sha256,omitempty"`
	GenerationCreatedAt            string `json:"generation_created_at,omitempty"`
	GenerationSourceSequence       int64  `json:"generation_source_sequence,omitempty"`
	MonthStartAt                   string `json:"month_start_at"`
	CutoffAt                       string `json:"cutoff_at"`
	InputEventCount                int64  `json:"input_event_count"`
	InputEventsSHA256              string `json:"input_events_sha256"`
	CanonicalRowCount              int64  `json:"canonical_row_count"`
	CanonicalRowsSHA256            string `json:"canonical_rows_sha256"`
	MaxEventSequence               int64  `json:"max_event_sequence"`
	MaxOrderSequence               int64  `json:"max_order_sequence"`
	OutboxSequenceKind             string `json:"outbox_sequence_kind"`
	MinOutboxSequence              int64  `json:"min_outbox_sequence"`
	OutboxEventCount               int64  `json:"outbox_event_count"`
	MaxOutboxSequence              int64  `json:"max_outbox_sequence"`
	SuccessfulOrderCount           int64  `json:"successful_order_count"`
	PartialRefundOrderCount        int64  `json:"partial_refund_order_count"`
	FullRefundOrderCount           int64  `json:"full_refund_order_count"`
	ChargebackOrderCount           int64  `json:"chargeback_order_count"`
	ExcludedOrderCount             int64  `json:"excluded_order_count"`
	CurrencyTotalsJSON             string `json:"currency_totals_json"`
	ProviderStatementsSHA256       string `json:"provider_statements_sha256"`
	FeeReconciliationStatus        string `json:"fee_reconciliation_status"`
	PendingFeeReconciliationCount  int64  `json:"pending_fee_reconciliation_count"`
	PeriodClosedSourceSequence     int64  `json:"period_closed_source_sequence"`
}

func computeAgentManifestSnapshotIdentity(manifest *AgentPaymentPeriodManifest) (string, error) {
	identity := agentManifestSnapshotIdentity{
		Source: manifest.Source, Kind: manifest.Kind, Period: manifest.Period, ManifestVersion: manifest.ManifestVersion,
		Generation: manifest.Generation, SnapshotSemantics: manifest.SnapshotSemantics,
		PreviousSnapshotID:             manifest.PreviousSnapshotID,
		PreviousManifestIdentitySHA256: manifest.PreviousManifestIdentitySHA256,
		CorrectionReason:               manifest.CorrectionReason, CorrectionEvidenceSHA256: manifest.CorrectionEvidenceSHA256,
		GenerationCreatedAt: manifest.GenerationCreatedAt, GenerationSourceSequence: manifest.GenerationSourceSequence,
		MonthStartAt: manifest.MonthStartAt, CutoffAt: manifest.CutoffAt,
		InputEventCount: manifest.InputEventCount, InputEventsSHA256: manifest.InputEventsSHA256,
		CanonicalRowCount: manifest.CanonicalRowCount, CanonicalRowsSHA256: manifest.CanonicalRowsSHA256,
		MaxEventSequence: manifest.MaxEventSequence, MaxOrderSequence: manifest.MaxOrderSequence,
		OutboxSequenceKind: manifest.OutboxSequenceKind, MinOutboxSequence: manifest.MinOutboxSequence,
		OutboxEventCount: manifest.OutboxEventCount, MaxOutboxSequence: manifest.MaxOutboxSequence,
		SuccessfulOrderCount: manifest.SuccessfulOrderCount, PartialRefundOrderCount: manifest.PartialRefundOrderCount,
		FullRefundOrderCount: manifest.FullRefundOrderCount, ChargebackOrderCount: manifest.ChargebackOrderCount,
		ExcludedOrderCount: manifest.ExcludedOrderCount, CurrencyTotalsJSON: manifest.CurrencyTotalsJSON,
		ProviderStatementsSHA256:      manifest.ProviderStatementsSHA256,
		FeeReconciliationStatus:       manifest.FeeReconciliationStatus,
		PendingFeeReconciliationCount: manifest.PendingFeeReconciliationCount,
		PeriodClosedSourceSequence:    manifest.PeriodClosedSourceSequence,
	}
	encoded, err := common.Marshal(identity)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

// Field order is frozen to SourceManifestContract.IdentitySha256. Currency
// total objects use ordinal property ordering because the central contract
// normalizes nested JSON before hashing it.
type agentManifestCanonicalIdentity struct {
	Source                         string          `json:"source"`
	Kind                           string          `json:"kind"`
	Period                         string          `json:"period"`
	ManifestVersion                int             `json:"manifest_version"`
	Generation                     int             `json:"generation,omitempty"`
	SnapshotSemantics              string          `json:"snapshot_semantics,omitempty"`
	PreviousSnapshotID             string          `json:"previous_snapshot_id,omitempty"`
	PreviousManifestIdentitySHA256 string          `json:"previous_manifest_identity_sha256,omitempty"`
	CorrectionReason               string          `json:"correction_reason,omitempty"`
	CorrectionEvidenceSHA256       string          `json:"correction_evidence_sha256,omitempty"`
	GenerationCreatedAt            string          `json:"generation_created_at,omitempty"`
	GenerationSourceSequence       int64           `json:"generation_source_sequence,omitempty"`
	SnapshotID                     string          `json:"snapshot_id"`
	MonthStartAt                   string          `json:"month_start_at"`
	CutoffAt                       string          `json:"cutoff_at"`
	InputEventCount                int64           `json:"input_event_count"`
	InputEventsSHA256              string          `json:"input_events_sha256"`
	CanonicalRowCount              int64           `json:"canonical_row_count"`
	CanonicalRowsSHA256            string          `json:"canonical_rows_sha256"`
	MaxEventSequence               int64           `json:"max_event_sequence"`
	MaxOrderSequence               int64           `json:"max_order_sequence"`
	MinOutboxSequence              int64           `json:"min_outbox_sequence"`
	MaxOutboxSequence              int64           `json:"max_outbox_sequence"`
	OutboxEventCount               int64           `json:"outbox_event_count"`
	OutboxSequenceKind             string          `json:"outbox_sequence_kind"`
	PeriodClosedSourceSequence     int64           `json:"period_closed_source_sequence"`
	SuccessfulOrderCount           int64           `json:"successful_order_count"`
	PartialRefundOrderCount        int64           `json:"partial_refund_order_count"`
	FullRefundOrderCount           int64           `json:"full_refund_order_count"`
	ChargebackOrderCount           int64           `json:"chargeback_order_count"`
	ExcludedOrderCount             int64           `json:"excluded_order_count"`
	CurrencyTotals                 json.RawMessage `json:"currency_totals"`
	ProviderStatementsSHA256       string          `json:"provider_statements_sha256"`
	FeeReconciliationStatus        string          `json:"fee_reconciliation_status"`
	PendingFeeReconciliationCount  int64           `json:"pending_fee_reconciliation_count"`
}

type agentManifestCanonicalCurrencyTotal struct {
	ChannelFeeAmount      string `json:"channel_fee_amount"`
	ChargebackAmount      string `json:"chargeback_amount"`
	Currency              string `json:"currency"`
	ExcludedGrossAmount   string `json:"excluded_gross_amount"`
	NetAmount             string `json:"net_amount"`
	RefundAmount          string `json:"refund_amount"`
	SuccessfulGrossAmount string `json:"successful_gross_amount"`
}

func agentManifestNormalizedCurrencyTotals(value string) (json.RawMessage, error) {
	var totals []AgentPaymentManifestCurrencyTotal
	if err := json.Unmarshal([]byte(value), &totals); err != nil {
		return nil, err
	}
	normalized := make([]agentManifestCanonicalCurrencyTotal, len(totals))
	for index := range totals {
		item := totals[index]
		if index > 0 && totals[index-1].Currency >= item.Currency {
			return nil, ErrAgentPaymentPeriodConflict
		}
		normalized[index] = agentManifestCanonicalCurrencyTotal{
			ChannelFeeAmount: item.ChannelFeeAmount, ChargebackAmount: item.ChargebackAmount,
			Currency: item.Currency, ExcludedGrossAmount: item.ExcludedGrossAmount,
			NetAmount: item.NetAmount, RefundAmount: item.RefundAmount,
			SuccessfulGrossAmount: item.SuccessfulGrossAmount,
		}
	}
	return common.Marshal(normalized)
}

func computeAgentManifestIdentitySHA256(manifest *AgentPaymentPeriodManifest) (string, error) {
	if manifest == nil || manifest.ManifestVersion != agentPaymentLegacyManifestVersion &&
		manifest.ManifestVersion != agentPaymentManifestVersion {
		return "", ErrAgentPaymentPeriodConflict
	}
	totals, err := agentManifestNormalizedCurrencyTotals(manifest.CurrencyTotalsJSON)
	if err != nil {
		return "", err
	}
	identity := agentManifestCanonicalIdentity{
		Source: manifest.Source, Kind: manifest.Kind, Period: manifest.Period,
		ManifestVersion: manifest.ManifestVersion, SnapshotID: manifest.SnapshotID,
		MonthStartAt: manifest.MonthStartAt, CutoffAt: manifest.CutoffAt,
		InputEventCount: manifest.InputEventCount, InputEventsSHA256: manifest.InputEventsSHA256,
		CanonicalRowCount: manifest.CanonicalRowCount, CanonicalRowsSHA256: manifest.CanonicalRowsSHA256,
		MaxEventSequence: manifest.MaxEventSequence, MaxOrderSequence: manifest.MaxOrderSequence,
		MinOutboxSequence: manifest.MinOutboxSequence, MaxOutboxSequence: manifest.MaxOutboxSequence,
		OutboxEventCount: manifest.OutboxEventCount, OutboxSequenceKind: manifest.OutboxSequenceKind,
		PeriodClosedSourceSequence: manifest.PeriodClosedSourceSequence,
		SuccessfulOrderCount:       manifest.SuccessfulOrderCount,
		PartialRefundOrderCount:    manifest.PartialRefundOrderCount,
		FullRefundOrderCount:       manifest.FullRefundOrderCount,
		ChargebackOrderCount:       manifest.ChargebackOrderCount,
		ExcludedOrderCount:         manifest.ExcludedOrderCount, CurrencyTotals: totals,
		ProviderStatementsSHA256:      manifest.ProviderStatementsSHA256,
		FeeReconciliationStatus:       manifest.FeeReconciliationStatus,
		PendingFeeReconciliationCount: manifest.PendingFeeReconciliationCount,
	}
	if manifest.ManifestVersion == agentPaymentManifestVersion {
		identity.Generation = manifest.Generation
		identity.SnapshotSemantics = manifest.SnapshotSemantics
		identity.PreviousSnapshotID = manifest.PreviousSnapshotID
		identity.PreviousManifestIdentitySHA256 = manifest.PreviousManifestIdentitySHA256
		identity.CorrectionReason = manifest.CorrectionReason
		identity.CorrectionEvidenceSHA256 = manifest.CorrectionEvidenceSHA256
		identity.GenerationCreatedAt = manifest.GenerationCreatedAt
		identity.GenerationSourceSequence = manifest.GenerationSourceSequence
	}
	encoded, err := common.Marshal(identity)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

type agentPeriodClosedEnvelope struct {
	EventID        string                        `json:"event_id"`
	EventType      string                        `json:"event_type"`
	EventVersion   int                           `json:"event_version"`
	Source         string                        `json:"source"`
	SourceSequence int64                         `json:"source_sequence"`
	OccurredAt     string                        `json:"occurred_at"`
	Data           agentPeriodClosedEnvelopeData `json:"data"`
}

type agentPeriodClosedEnvelopeData struct {
	Period                         string          `json:"period"`
	ManifestVersion                int             `json:"manifest_version"`
	Generation                     int             `json:"generation,omitempty"`
	SnapshotSemantics              string          `json:"snapshot_semantics,omitempty"`
	PreviousSnapshotID             string          `json:"previous_snapshot_id,omitempty"`
	PreviousManifestIdentitySHA256 string          `json:"previous_manifest_identity_sha256,omitempty"`
	CorrectionReason               string          `json:"correction_reason,omitempty"`
	CorrectionEvidenceSHA256       string          `json:"correction_evidence_sha256,omitempty"`
	GenerationCreatedAt            string          `json:"generation_created_at,omitempty"`
	GenerationSourceSequence       int64           `json:"generation_source_sequence,omitempty"`
	SnapshotID                     string          `json:"snapshot_id"`
	Kind                           string          `json:"kind"`
	MonthStartAt                   string          `json:"month_start_at"`
	PeriodClosedSourceSequence     int64           `json:"period_closed_source_sequence"`
	MaxOrderSequence               int64           `json:"max_order_sequence"`
	OutboxSequenceKind             string          `json:"outbox_sequence_kind"`
	MinOutboxSequence              int64           `json:"min_outbox_sequence"`
	OutboxEventCount               int64           `json:"outbox_event_count"`
	MaxEventSequence               int64           `json:"max_event_sequence"`
	MaxOutboxSequence              int64           `json:"max_outbox_sequence"`
	CanonicalRowCount              int64           `json:"canonical_row_count"`
	CanonicalRowsSHA256            string          `json:"canonical_rows_sha256"`
	InputEventCount                int64           `json:"input_event_count"`
	InputEventsSHA256              string          `json:"input_events_sha256"`
	CutoffAt                       string          `json:"cutoff_at"`
	SuccessfulOrderCount           int64           `json:"successful_order_count"`
	PartialRefundOrderCount        int64           `json:"partial_refund_order_count"`
	FullRefundOrderCount           int64           `json:"full_refund_order_count"`
	ChargebackOrderCount           int64           `json:"chargeback_order_count"`
	ExcludedOrderCount             int64           `json:"excluded_order_count"`
	CurrencyTotals                 json.RawMessage `json:"currency_totals"`
	ProviderStatementsSHA256       string          `json:"provider_statements_sha256"`
	FeeReconciliationStatus        string          `json:"fee_reconciliation_status"`
	PendingFeeReconciliationCount  int64           `json:"pending_fee_reconciliation_count"`
}

func agentPaymentPeriodSegmentStartTx(
	tx *gorm.DB,
	state *AgentPaymentPeriodCloseState,
	reservation *AgentPaymentPeriodCloseReservation,
) (int64, int64, error) {
	if tx == nil || state == nil || reservation == nil || reservation.Period != state.Period ||
		reservation.Status != AgentPaymentPeriodCloseReservationStatusReserved {
		return 0, 0, ErrAgentPaymentPeriodConflict
	}
	if err := validateAgentPaymentPeriodCloseReservation(reservation); err != nil {
		return 0, 0, err
	}
	location, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		return 0, 0, err
	}
	month, err := time.ParseInLocation("2006-01", state.Period, location)
	if err != nil || month.Format("2006-01") != state.Period {
		return 0, 0, ErrAgentPaymentPeriodConflict
	}
	previousPeriod := month.AddDate(0, -1, 0).Format("2006-01")
	var previous AgentPaymentPeriodCloseReservation
	query := tx.Where("period = ?", previousPeriod)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	lookup := query.First(&previous).Error
	if errors.Is(lookup, gorm.ErrRecordNotFound) {
		var older int64
		if err := tx.Model(&AgentPaymentPeriodCloseReservation{}).Where("period < ?", state.Period).Count(&older).Error; err != nil {
			return 0, 0, err
		}
		if older != 0 || reservation.SourceSequence <= 0 {
			return 0, 0, ErrAgentPaymentPeriodConflict
		}
		return 1, 0, nil
	}
	if lookup != nil {
		return 0, 0, lookup
	}
	if err := validateAgentPaymentPeriodCloseReservation(&previous); err != nil ||
		previous.Status != AgentPaymentPeriodCloseReservationStatusEmitted ||
		previous.SourceSequence >= reservation.SourceSequence {
		return 0, 0, ErrAgentPaymentPeriodConflict
	}
	var previousManifest AgentPaymentPeriodManifest
	if err := tx.Where("period = ?", previousPeriod).First(&previousManifest).Error; err != nil ||
		previousManifest.PeriodClosedSourceSequence != previous.SourceSequence ||
		previousManifest.PeriodClosedEventID != previous.EventID ||
		previousManifest.PeriodClosedOutboxID != previous.OutboxID {
		return 0, 0, ErrAgentPaymentPeriodConflict
	}
	var previousOutbox AgentEventOutbox
	if err := tx.Where("id = ?", previous.OutboxID).First(&previousOutbox).Error; err != nil ||
		previousOutbox.EventID != previous.EventID || previousOutbox.EventType != "period.closed" ||
		previousOutbox.SourceSequence != previous.SourceSequence || previousOutbox.Status != AgentEventOutboxStatusSent ||
		previousOutbox.DeliveredAt <= 0 || previousOutbox.LockedBy != "" || previousOutbox.LockedUntil != 0 {
		return 0, 0, fmt.Errorf("%w: previous period.closed is not durably delivered", ErrAgentPaymentPeriodNotReady)
	}
	return previous.SourceSequence + 1, previous.SourceSequence, nil
}

func CloseClaimedAgentPaymentPeriod(id int64, workerID string, attempts int) (*AgentPaymentPeriodManifest, error) {
	return closeClaimedAgentPaymentPeriodAt(id, workerID, attempts, time.Now().UTC())
}

func closeClaimedAgentPaymentPeriodAt(id int64, workerID string, attempts int, current time.Time) (*AgentPaymentPeriodManifest, error) {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || len(workerID) > 128 || attempts < 1 {
		return nil, errors.New("agent payment period close lease is invalid")
	}
	var manifest AgentPaymentPeriodManifest
	var blocker error
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := current.Unix()
		var state AgentPaymentPeriodCloseState
		query := tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&state).Error; err != nil {
			return err
		}
		if state.Status == AgentPaymentPeriodStatusClosed {
			if state.ManifestID <= 0 {
				return ErrAgentPaymentPeriodConflict
			}
			return tx.Where("id = ?", state.ManifestID).First(&manifest).Error
		}
		if state.Status != AgentPaymentPeriodStatusOpen || state.LockedBy != workerID || state.LockedUntil <= now || state.Attempts != attempts {
			return ErrAgentPaymentPeriodLeaseLost
		}
		_, _, cutoff, err := agentPaymentPeriodBounds(state.Period)
		if err != nil || !current.After(cutoff) {
			blocker = fmt.Errorf("%w: period cutoff has not passed", ErrAgentPaymentPeriodNotReady)
			return releaseAgentPaymentPeriodCloseLeaseTx(tx, &state, blocker, now)
		}
		if err := agentPaymentPeriodReservationReadyTx(tx, state.Period); err != nil {
			blocker = err
			return releaseAgentPaymentPeriodCloseLeaseTx(tx, &state, err, now)
		}
		reservation, err := reserveAgentPaymentPeriodCloseThroughTx(tx, state.Period, now)
		if err != nil {
			blocker = err
			return releaseAgentPaymentPeriodCloseLeaseTx(tx, &state, err, now)
		}
		_, previousCloseSourceSequence, err := agentPaymentPeriodSegmentStartTx(tx, &state, reservation)
		if err != nil {
			blocker = err
			return releaseAgentPaymentPeriodCloseLeaseTx(tx, &state, err, now)
		}
		candidate, err := buildAgentPaymentPeriodManifestCandidateTx(tx, &state, reservation, previousCloseSourceSequence, current)
		if err != nil {
			blocker = err
			return releaseAgentPaymentPeriodCloseLeaseTx(tx, &state, err, now)
		}
		var existing AgentPaymentPeriodManifest
		lookup := tx.Where("period = ?", state.Period).Order("manifest_version desc").First(&existing).Error
		if lookup == nil {
			return markAgentPaymentPeriodConflictTx(tx, &state, "manifest exists while close state is open")
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}

		manifest = candidate.Manifest
		manifest.FinalizedAt = utcMicrosecondText(current)
		manifest.PeriodClosedEventID = "rel-pclosed-" + manifest.SnapshotID[:32]
		manifest.GenerationEventID = manifest.PeriodClosedEventID
		periodSequence := reservation.SourceSequence
		if periodSequence != candidate.PreviousCloseSourceSequence+manifest.OutboxEventCount+1 ||
			(manifest.OutboxEventCount > 0 && periodSequence != manifest.MaxOutboxSequence+1) ||
			(manifest.OutboxEventCount == 0 && (manifest.MinOutboxSequence != 0 || manifest.MaxOutboxSequence != 0)) {
			return errors.New("period.closed did not immediately follow the frozen event barrier")
		}
		if manifest.PeriodClosedSourceSequence != periodSequence {
			return ErrAgentPaymentPeriodConflict
		}
		if err := bindAgentPaymentPeriodCloseReservationTx(tx, reservation, manifest.PeriodClosedEventID, now); err != nil {
			return err
		}
		totals := json.RawMessage(manifest.CurrencyTotalsJSON)
		envelope := agentPeriodClosedEnvelope{
			EventID: manifest.PeriodClosedEventID, EventType: "period.closed", EventVersion: 1,
			Source: AgentPaymentEventSource, SourceSequence: periodSequence, OccurredAt: manifest.FinalizedAt,
			Data: agentPeriodClosedEnvelopeData{
				Period: manifest.Period, ManifestVersion: manifest.ManifestVersion,
				Generation: manifest.Generation, SnapshotSemantics: manifest.SnapshotSemantics,
				PreviousSnapshotID:             manifest.PreviousSnapshotID,
				PreviousManifestIdentitySHA256: manifest.PreviousManifestIdentitySHA256,
				CorrectionReason:               manifest.CorrectionReason,
				CorrectionEvidenceSHA256:       manifest.CorrectionEvidenceSHA256,
				GenerationCreatedAt:            manifest.GenerationCreatedAt,
				GenerationSourceSequence:       manifest.GenerationSourceSequence,
				SnapshotID:                     manifest.SnapshotID,
				Kind:                           manifest.Kind, MonthStartAt: manifest.MonthStartAt, PeriodClosedSourceSequence: periodSequence,
				MaxOrderSequence: manifest.MaxOrderSequence, OutboxSequenceKind: manifest.OutboxSequenceKind,
				MinOutboxSequence: manifest.MinOutboxSequence, OutboxEventCount: manifest.OutboxEventCount,
				MaxEventSequence: manifest.MaxEventSequence, MaxOutboxSequence: manifest.MaxOutboxSequence,
				CanonicalRowCount: manifest.CanonicalRowCount, CanonicalRowsSHA256: manifest.CanonicalRowsSHA256,
				InputEventCount: manifest.InputEventCount, InputEventsSHA256: manifest.InputEventsSHA256,
				CutoffAt: manifest.CutoffAt, SuccessfulOrderCount: manifest.SuccessfulOrderCount,
				PartialRefundOrderCount: manifest.PartialRefundOrderCount, FullRefundOrderCount: manifest.FullRefundOrderCount,
				ChargebackOrderCount: manifest.ChargebackOrderCount, ExcludedOrderCount: manifest.ExcludedOrderCount,
				CurrencyTotals: totals, ProviderStatementsSHA256: manifest.ProviderStatementsSHA256,
				FeeReconciliationStatus:       manifest.FeeReconciliationStatus,
				PendingFeeReconciliationCount: manifest.PendingFeeReconciliationCount,
			},
		}
		payload, err := common.Marshal(envelope)
		if err != nil {
			return err
		}
		outbox := &AgentEventOutbox{
			SourceSequence: periodSequence, EventID: manifest.PeriodClosedEventID, EventType: "period.closed",
			EventVersion: 1, Source: AgentPaymentEventSource, SourceOrderID: "period:" + manifest.Period,
			OrderVersion: int64(manifest.ManifestVersion), OccurredAt: manifest.FinalizedAt, Payload: string(payload),
			Status: AgentEventOutboxStatusPending, AvailableAt: now, CreatedAt: now,
		}
		if err := tx.Create(outbox).Error; err != nil {
			return err
		}
		manifest.PeriodClosedOutboxID = outbox.ID
		manifest.PeriodClosedOutboxSequence = periodSequence
		manifest.GenerationOutboxID = outbox.ID
		manifest.GenerationOutboxSequence = periodSequence
		identitySHA, err := computeAgentManifestIdentitySHA256(&manifest)
		if err != nil {
			return err
		}
		manifest.IdentitySHA256 = identitySHA
		reservationResult := tx.Model(&AgentPaymentPeriodCloseReservation{}).Where(
			"period = ? AND status = ? AND source_sequence = ?", manifest.Period,
			AgentPaymentPeriodCloseReservationStatusReserved, periodSequence,
		).Updates(map[string]any{
			"status": AgentPaymentPeriodCloseReservationStatusEmitted, "event_id": manifest.PeriodClosedEventID,
			"outbox_id": outbox.ID, "emitted_at": now, "updated_at": now,
		})
		if reservationResult.Error != nil {
			return reservationResult.Error
		}
		if reservationResult.RowsAffected != 1 {
			return ErrAgentPaymentPeriodConflict
		}
		if err := tx.Create(&manifest).Error; err != nil {
			return err
		}
		for index := range candidate.Rows {
			candidate.Rows[index].ManifestID = manifest.ID
		}
		if len(candidate.Rows) > 0 {
			if err := tx.Create(&candidate.Rows).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&AgentPaymentPeriodCloseState{}).Where(
			"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
			state.ID, AgentPaymentPeriodStatusOpen, workerID, now, attempts,
		).Updates(map[string]any{
			"status": AgentPaymentPeriodStatusClosed, "manifest_id": manifest.ID,
			"period_closed_outbox_id": outbox.ID, "period_closed_source_sequence": periodSequence,
			"closed_at": now, "next_attempt_at": 0, "locked_by": "", "locked_until": 0, "last_error": "",
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAgentPaymentPeriodLeaseLost
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if blocker != nil {
		return nil, blocker
	}
	return &manifest, nil
}

func releaseAgentPaymentPeriodCloseLeaseTx(tx *gorm.DB, state *AgentPaymentPeriodCloseState, cause error, now int64) error {
	reason := strings.Join(strings.Fields(cause.Error()), " ")
	if len(reason) > 512 {
		reason = reason[:512]
	}
	result := tx.Model(&AgentPaymentPeriodCloseState{}).Where(
		"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
		state.ID, AgentPaymentPeriodStatusOpen, state.LockedBy, now, state.Attempts,
	).Updates(map[string]any{
		"next_attempt_at": now + agentPaymentReconciliationRetryDelay(state.Attempts),
		"locked_by":       "", "locked_until": 0, "last_error": reason,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentPeriodLeaseLost
	}
	return nil
}

func markAgentPaymentPeriodConflictTx(tx *gorm.DB, state *AgentPaymentPeriodCloseState, reason string) error {
	if len(reason) > 512 {
		reason = reason[:512]
	}
	return tx.Model(&AgentPaymentPeriodCloseState{}).Where("id = ?", state.ID).Updates(map[string]any{
		"status": AgentPaymentPeriodStatusConflict, "next_attempt_at": 0,
		"locked_by": "", "locked_until": 0, "last_error": reason,
	}).Error
}

func GetAgentPaymentPeriodManifest(period string) (*AgentPaymentPeriodManifest, error) {
	period, _, _, err := agentPaymentPeriodBounds(period)
	if err != nil {
		return nil, err
	}
	var manifest AgentPaymentPeriodManifest
	if err := DB.Where("period = ?", period).Order("generation desc, manifest_version desc, id desc").First(&manifest).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentPaymentManifestNotFound
		}
		return nil, err
	}
	return &manifest, nil
}

func GetAgentPaymentPeriodManifestBySnapshot(snapshotID string) (*AgentPaymentPeriodManifest, error) {
	snapshotID = strings.TrimSpace(snapshotID)
	if len(snapshotID) != 64 || snapshotID != strings.ToLower(snapshotID) || !lowerHexSHA256Pattern.MatchString(snapshotID) {
		return nil, ErrAgentPaymentManifestPage
	}
	var manifest AgentPaymentPeriodManifest
	if err := DB.Where("snapshot_id = ?", snapshotID).First(&manifest).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentPaymentManifestNotFound
		}
		return nil, err
	}
	return &manifest, nil
}

func AgentPaymentPeriodManifestResponse(manifest *AgentPaymentPeriodManifest) (AgentPaymentManifestResponse, error) {
	if manifest == nil || !json.Valid([]byte(manifest.CurrencyTotalsJSON)) {
		return AgentPaymentManifestResponse{}, ErrAgentPaymentPeriodConflict
	}
	response := AgentPaymentManifestResponse{
		Source: manifest.Source, Kind: manifest.Kind, Period: manifest.Period, ManifestVersion: manifest.ManifestVersion,
		SnapshotID: manifest.SnapshotID, MonthStartAt: manifest.MonthStartAt, CutoffAt: manifest.CutoffAt,
		InputEventCount: manifest.InputEventCount, InputEventsSHA256: manifest.InputEventsSHA256,
		CanonicalRowCount: manifest.CanonicalRowCount, CanonicalRowsSHA256: manifest.CanonicalRowsSHA256,
		MaxEventSequence: manifest.MaxEventSequence, MaxOrderSequence: manifest.MaxOrderSequence,
		OutboxSequenceKind: manifest.OutboxSequenceKind, MinOutboxSequence: manifest.MinOutboxSequence,
		OutboxEventCount: manifest.OutboxEventCount, MaxOutboxSequence: manifest.MaxOutboxSequence,
		SuccessfulOrderCount: manifest.SuccessfulOrderCount, PartialRefundOrderCount: manifest.PartialRefundOrderCount,
		FullRefundOrderCount: manifest.FullRefundOrderCount, ChargebackOrderCount: manifest.ChargebackOrderCount,
		ExcludedOrderCount: manifest.ExcludedOrderCount, CurrencyTotals: json.RawMessage(manifest.CurrencyTotalsJSON),
		ProviderStatementsSHA256:      manifest.ProviderStatementsSHA256,
		FeeReconciliationStatus:       manifest.FeeReconciliationStatus,
		PendingFeeReconciliationCount: manifest.PendingFeeReconciliationCount,
		PeriodClosedSourceSequence:    manifest.PeriodClosedSourceSequence,
	}
	if manifest.ManifestVersion == agentPaymentManifestVersion {
		response.Generation = manifest.Generation
		response.SnapshotSemantics = manifest.SnapshotSemantics
		response.PreviousSnapshotID = manifest.PreviousSnapshotID
		response.PreviousManifestIdentitySHA256 = manifest.PreviousManifestIdentitySHA256
		response.CorrectionReason = manifest.CorrectionReason
		response.CorrectionEvidenceSHA256 = manifest.CorrectionEvidenceSHA256
		response.GenerationCreatedAt = manifest.GenerationCreatedAt
		response.GenerationSourceSequence = manifest.GenerationSourceSequence
		response.GenerationEventID = manifest.GenerationEventID
		response.GenerationOutboxSequence = manifest.GenerationOutboxSequence
		response.PublishedAt = manifest.PublishedAt
	} else {
		response.PeriodClosedEventID = manifest.PeriodClosedEventID
		response.PeriodClosedOutboxSequence = manifest.PeriodClosedOutboxSequence
		response.FinalizedAt = manifest.FinalizedAt
	}
	return response, nil
}

func ListAgentPaymentPeriodManifestRows(snapshotID string, cursor int64, pageSize int) (AgentPaymentManifestRowsResponse, error) {
	manifest, err := GetAgentPaymentPeriodManifestBySnapshot(snapshotID)
	if err != nil {
		return AgentPaymentManifestRowsResponse{}, err
	}
	if cursor < 0 || cursor > manifest.CanonicalRowCount || pageSize < 1 || pageSize > AgentPaymentManifestMaximumPageSize {
		return AgentPaymentManifestRowsResponse{}, ErrAgentPaymentManifestPage
	}
	var rows []AgentPaymentPeriodManifestRow
	if err := DB.Where("snapshot_id = ? AND row_sequence > ?", snapshotID, cursor).
		Order("row_sequence asc").Limit(pageSize + 1).Find(&rows).Error; err != nil {
		return AgentPaymentManifestRowsResponse{}, err
	}
	hasMore := len(rows) > pageSize
	if hasMore {
		rows = rows[:pageSize]
	}
	response := AgentPaymentManifestRowsResponse{SnapshotID: snapshotID, Rows: make([]AgentPaymentManifestCanonicalRowResponse, 0, len(rows)), HasMore: hasMore}
	hasher := sha256.New()
	for index := range rows {
		row := &rows[index]
		if row.RowSequence != cursor+int64(index)+1 || !json.Valid([]byte(row.CanonicalJSON)) {
			return AgentPaymentManifestRowsResponse{}, ErrAgentPaymentPeriodConflict
		}
		digest := sha256.Sum256([]byte(row.CanonicalJSON))
		if row.RowSHA256 != hex.EncodeToString(digest[:]) {
			return AgentPaymentManifestRowsResponse{}, ErrAgentPaymentPeriodConflict
		}
		_, _ = hasher.Write([]byte(row.CanonicalJSON))
		_, _ = hasher.Write([]byte{'\n'})
		response.Rows = append(response.Rows, AgentPaymentManifestCanonicalRowResponse{
			RowSequence: row.RowSequence, CanonicalKey: row.CanonicalKey, EventID: row.EventID,
			EventType: row.EventType, EventVersion: row.EventVersion, OutboxSequence: row.OutboxSequence,
			OccurredAt: row.OccurredAt, RowSHA256: row.RowSHA256, Canonical: json.RawMessage(row.CanonicalJSON),
		})
	}
	response.PageSHA256 = hex.EncodeToString(hasher.Sum(nil))
	if hasMore && len(rows) != 0 {
		response.NextCursor = strconv.FormatInt(rows[len(rows)-1].RowSequence, 10)
	}
	return response, nil
}

func ValidateAgentPaymentManifestSequenceReadiness() error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	var unsafe int64
	if err := DB.Model(&AgentEventOutbox{}).Where(
		"source_sequence <= 0 OR event_version <= 0 OR source = '' OR occurred_at = ''",
	).Count(&unsafe).Error; err != nil {
		return err
	}
	if unsafe != 0 {
		return fmt.Errorf("agent manifest cutover is unsafe: %d historical outbox rows lack dedicated immutable metadata", unsafe)
	}
	var attemptedUnsequenced int64
	if err := DB.Model(&AgentEventOutbox{}).Where("source_sequence <= 0 AND (attempts > 0 OR status <> ? OR delivered_at > 0)", AgentEventOutboxStatusPending).
		Count(&attemptedUnsequenced).Error; err != nil {
		return err
	}
	if attemptedUnsequenced != 0 {
		return errors.New("agent manifest cutover requires an explicit bilateral baseline; delivered/attempted payloads are never rewritten")
	}
	return nil
}
