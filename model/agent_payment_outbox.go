package model

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentPaymentEventTypeSucceeded = "payment.succeeded"
	AgentPaymentEventSource        = "relay"
	AgentPaymentFundingExternal    = "external_cash"

	AgentPaymentReconciliationStatusPendingFee  = "pending_fee_reconciliation"
	AgentPaymentReconciliationStatusOutboxReady = "outbox_ready"

	AgentEventOutboxStatusPending = "pending"
	AgentEventOutboxStatusSending = "sending"
	AgentEventOutboxStatusSent    = "sent"
)

var (
	paymentCurrencyPattern                 = regexp.MustCompile(`^[A-Z0-9-]{2,16}$`)
	providerReferencePattern               = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]{0,127}$`)
	lowerHexSHA256Pattern                  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	ErrAgentPaymentReconciliationLeaseLost = errors.New("agent payment reconciliation lease was lost")
)

var integratedAgentCommissionProviders = []string{
	PaymentProviderStripe,
	PaymentProviderCreem,
	PaymentProviderWaffo,
	PaymentProviderWaffoPancake,
	PaymentProviderEpay,
}

func IntegratedAgentCommissionPaymentProviders() []string {
	return append([]string(nil), integratedAgentCommissionProviders...)
}

func agentCommissionPaymentProvider(provider string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	for _, supported := range integratedAgentCommissionProviders {
		if provider == supported {
			return true
		}
	}
	return false
}

// AgentEventOutbox is the durable source-side delivery record. It is inserted
// in the same transaction that applies authoritative fee reconciliation. A
// delivery retry reuses EventID and Payload verbatim.
type AgentEventOutbox struct {
	ID             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	SourceSequence int64  `json:"source_sequence" gorm:"not null;uniqueIndex"`
	EventID        string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	EventType      string `json:"event_type" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_event_business,priority:1"`
	EventVersion   int    `json:"event_version" gorm:"not null"`
	Source         string `json:"source" gorm:"type:varchar(32);not null;index"`
	SourceOrderID  string `json:"source_order_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_event_business,priority:2"`
	OrderVersion   int64  `json:"order_version" gorm:"not null;uniqueIndex:ux_agent_event_business,priority:3"`
	OccurredAt     string `json:"occurred_at" gorm:"type:varchar(40);not null;index"`
	Payload        string `json:"payload" gorm:"type:text;not null"`
	Status         string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_outbox_ready,priority:1"`
	Attempts       int    `json:"attempts" gorm:"not null"`
	AvailableAt    int64  `json:"available_at" gorm:"not null;index:idx_agent_outbox_ready,priority:2"`
	LockedBy       string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil    int64  `json:"locked_until" gorm:"not null;index"`
	LastError      string `json:"last_error" gorm:"type:varchar(512);not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null;index"`
	DeliveredAt    int64  `json:"delivered_at" gorm:"not null"`
}

func (AgentEventOutbox) TableName() string { return "agent_event_outboxes" }

// AgentPaymentReconciliation is the durable, fail-closed bridge between a
// provider's payment-completed callback and an eligible commission event.
//
// Payment callbacks currently prove the gross charge but do not, for any of
// the enabled providers, carry a trustworthy actual processing fee. The
// payment transaction therefore inserts this record instead of an outbox row.
// A later provider settlement/backfill must prove gross, fee and net before the
// same database transaction can create the deliverable outbox row.
type AgentPaymentReconciliation struct {
	ID                       int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	OrderSequence            int64  `json:"order_sequence" gorm:"not null;uniqueIndex"`
	SourceSequence           int64  `json:"source_sequence" gorm:"not null;index"`
	EventID                  string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	SourceOrderID            string `json:"source_order_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_payment_reconciliation_business,priority:1"`
	OrderVersion             int64  `json:"order_version" gorm:"not null;uniqueIndex:ux_agent_payment_reconciliation_business,priority:2"`
	AccountID                string `json:"account_id" gorm:"type:varchar(128);not null"`
	GlobalPaymentID          string `json:"global_payment_id" gorm:"type:varchar(128);not null;uniqueIndex"`
	PaymentProvider          string `json:"payment_provider" gorm:"type:varchar(64);not null;index;index:idx_agent_payment_reconciliation_ready,priority:2;uniqueIndex:ux_agent_provider_payment_reference,priority:1"`
	ProviderPaymentReference string `json:"provider_payment_reference" gorm:"type:varchar(128);not null;index;uniqueIndex:ux_agent_provider_payment_reference,priority:2"`
	// GrossAmount is the business base eligible for rank/commission. For a v1
	// top-up it excludes the platform handling fee.
	GrossAmount string `json:"gross_amount" gorm:"type:decimal(24,6);not null"`
	// ProviderGrossAmount is the amount actually charged by the payment
	// provider. HandlingFeeAmount is platform revenue, never provider fee.
	ProviderGrossAmount string  `json:"provider_gross_amount" gorm:"type:decimal(24,6);not null;default:0"`
	HandlingFeeAmount   string  `json:"handling_fee_amount" gorm:"type:decimal(24,6);not null;default:0"`
	PricingVersion      int     `json:"pricing_version" gorm:"not null;default:0"`
	PricingDigest       string  `json:"pricing_digest" gorm:"type:char(64);not null;default:'';index"`
	Currency            string  `json:"currency" gorm:"type:varchar(16);not null"`
	FxRate              *string `json:"fx_rate,omitempty" gorm:"type:decimal(24,8)"`
	PaidAt              string  `json:"paid_at" gorm:"type:varchar(40);not null"`
	PaidAtSource        string  `json:"paid_at_source" gorm:"type:varchar(32);not null;default:'';index"`
	Status              string  `json:"status" gorm:"type:varchar(40);not null;index;index:idx_agent_payment_reconciliation_ready,priority:1"`
	OutboxSequence      int64   `json:"outbox_sequence" gorm:"not null;index"`
	ChannelFeeAmount    *string `json:"channel_fee_amount,omitempty" gorm:"type:decimal(24,6)"`
	// ProviderNetAmount preserves the provider's actual net settlement. NetAmount
	// is the business net after removing the platform handling fee.
	ProviderNetAmount    *string `json:"provider_net_amount,omitempty" gorm:"type:decimal(24,6)"`
	NetAmount            *string `json:"net_amount,omitempty" gorm:"type:decimal(24,6)"`
	NormalizedNetUAmount *string `json:"normalized_net_u_amount,omitempty" gorm:"type:decimal(24,6)"`
	FeeEvidenceReference *string `json:"fee_evidence_reference,omitempty" gorm:"type:varchar(128);uniqueIndex"`
	CreatedAt            int64   `json:"created_at" gorm:"not null;index"`
	ReconciledAt         int64   `json:"reconciled_at" gorm:"not null"`
	ReconcileAttempts    int     `json:"reconcile_attempts" gorm:"not null"`
	NextReconcileAt      int64   `json:"next_reconcile_at" gorm:"not null;index:idx_agent_payment_reconciliation_ready,priority:3"`
	LockedBy             string  `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil          int64   `json:"locked_until" gorm:"not null;index:idx_agent_payment_reconciliation_ready,priority:4"`
	LastReconcileError   string  `json:"last_reconcile_error" gorm:"type:varchar(512);not null"`
}

func (AgentPaymentReconciliation) TableName() string {
	return "agent_payment_reconciliations"
}

// ExpectedProviderGrossAmount returns the immutable amount a settlement
// artifact must prove. The fallback is only for explicit legacy/subscription
// rows created before provider_gross_amount existed.
func (row *AgentPaymentReconciliation) ExpectedProviderGrossAmount() string {
	if row == nil {
		return ""
	}
	providerGross, err := parseFinancialDecimal(row.ProviderGrossAmount, 6)
	if err == nil && providerGross.IsPositive() {
		return providerGross.StringFixed(6)
	}
	legacyGross, err := parseFinancialDecimal(row.GrossAmount, 6)
	if err != nil {
		return ""
	}
	return legacyGross.StringFixed(6)
}

// AuthoritativePaymentCompletion contains only facts taken from a verified
// provider completion record. GrossAmount is a major-unit decimal string,
// never a float64 projection. It is not commission eligible until a separate
// authoritative fee reconciliation closes gross = fee + net. A zero PaidAt
// means that the first atomic success time in this database is the provider
// mapping's documented fallback.
type AuthoritativePaymentCompletion struct {
	Provider                 string
	GrossAmount              string
	Currency                 string
	PaidAt                   time.Time
	PaidAtSource             string
	ProviderPaymentReference string
	// TopUpPricingDigest is populated only from a provider-signed metadata or
	// reference binding. Top-up completion fails closed when it is absent.
	TopUpPricingDigest string
}

type authoritativePaymentSnapshot struct {
	PaidCNYAmount      *string
	GrossAmount        string
	Currency           string
	FxRate             *string
	PaidAt             time.Time
	PaidAtSource       string
	PaymentEventID     string
	GlobalPaymentID    string
	Provider           string
	SourceOrderID      string
	CanonicalAccount   string
	CommissionEligible bool
}

const (
	PaymentPaidAtSourceCallbackLocalFallback = "callback_local_fallback"
	PaymentPaidAtSourceProviderQuery         = "provider_query"
	PaymentPaidAtSourceProviderAuthoritative = "provider_authoritative"
)

type agentPaymentSucceededEnvelope struct {
	EventID        string                    `json:"event_id"`
	EventType      string                    `json:"event_type"`
	EventVersion   int                       `json:"event_version"`
	Source         string                    `json:"source"`
	SourceSequence int64                     `json:"source_sequence"`
	OccurredAt     string                    `json:"occurred_at"`
	Data           agentPaymentSucceededData `json:"data"`
}

type agentPaymentSucceededData struct {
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
}

// AuthoritativePaymentFeeReconciliation freezes the gross amount, actual
// provider fee, net amount and immutable provider settlement artifact. The
// provider evidence is the authority; no configured percentage is accepted.
type AuthoritativePaymentFeeReconciliation struct {
	Provider                 string
	SourceOrderID            string
	ProviderPaymentReference string
	GrossAmount              string
	ChannelFeeAmount         string
	NetAmount                string
	Currency                 string
	FeeEvidenceReference     string
}

// NewAuthoritativePaymentCompletion validates an exact major-unit amount from
// a verified provider webhook. It intentionally does not accept float64.
func NewAuthoritativePaymentCompletion(provider, grossAmount, currency string, paidAt time.Time, providerPaymentReferences ...string) (AuthoritativePaymentCompletion, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !agentCommissionPaymentProvider(provider) {
		return AuthoritativePaymentCompletion{}, fmt.Errorf("payment provider %q is not an eligible external-cash provider", provider)
	}

	amount, err := parseFinancialDecimal(grossAmount, 6)
	if err != nil || !amount.IsPositive() {
		return AuthoritativePaymentCompletion{}, errors.New("provider paid amount must be a positive decimal with at most 6 fractional digits")
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !paymentCurrencyPattern.MatchString(currency) {
		return AuthoritativePaymentCompletion{}, errors.New("provider currency must be uppercase ASCII")
	}

	providerPaymentReference, err := optionalProviderPaymentReference(providerPaymentReferences)
	if err != nil {
		return AuthoritativePaymentCompletion{}, err
	}

	paidAtSource := PaymentPaidAtSourceProviderAuthoritative
	if paidAt.IsZero() {
		paidAtSource = PaymentPaidAtSourceCallbackLocalFallback
	}
	return AuthoritativePaymentCompletion{
		Provider:                 provider,
		GrossAmount:              amount.StringFixed(6),
		Currency:                 currency,
		PaidAt:                   paidAt.UTC().Truncate(time.Microsecond),
		PaidAtSource:             paidAtSource,
		ProviderPaymentReference: providerPaymentReference,
	}, nil
}

// NewAuthoritativePaymentCompletionFromMinorUnits maps an integer provider
// amount (Stripe/Creem) into major units without passing through float64.
func NewAuthoritativePaymentCompletionFromMinorUnits(provider, minorAmount, currency string, paidAt time.Time, providerPaymentReferences ...string) (AuthoritativePaymentCompletion, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	major, err := paymentMinorUnitsToMajor(minorAmount, currency, true)
	if err != nil {
		return AuthoritativePaymentCompletion{}, err
	}
	return NewAuthoritativePaymentCompletion(provider, major, currency, paidAt, providerPaymentReferences...)
}

// NewAuthoritativePaymentFeeReconciliation accepts only facts obtained from an
// authoritative provider settlement importer. Gross, actual fee and net must
// close exactly, and the evidence reference must name that provider's immutable
// settlement artifact.
func NewAuthoritativePaymentFeeReconciliation(
	provider string,
	sourceOrderID string,
	providerPaymentReference string,
	grossAmount string,
	channelFeeAmount string,
	netAmount string,
	currency string,
	feeEvidenceReference string,
) (AuthoritativePaymentFeeReconciliation, error) {
	return normalizeAuthoritativePaymentFeeReconciliation(AuthoritativePaymentFeeReconciliation{
		Provider:                 provider,
		SourceOrderID:            sourceOrderID,
		ProviderPaymentReference: providerPaymentReference,
		GrossAmount:              grossAmount,
		ChannelFeeAmount:         channelFeeAmount,
		NetAmount:                netAmount,
		Currency:                 currency,
		FeeEvidenceReference:     feeEvidenceReference,
	})
}

// NewAuthoritativePaymentFeeReconciliationFromMinorUnits maps exact integer
// provider units without a float64 projection. It remains available for
// settlement API adapters and audited imports.
func NewAuthoritativePaymentFeeReconciliationFromMinorUnits(
	provider string,
	sourceOrderID string,
	providerPaymentReference string,
	grossMinorAmount string,
	channelFeeMinorAmount string,
	netMinorAmount string,
	currency string,
	feeEvidenceReference string,
) (AuthoritativePaymentFeeReconciliation, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	gross, err := paymentMinorUnitsToMajor(grossMinorAmount, currency, true)
	if err != nil {
		return AuthoritativePaymentFeeReconciliation{}, fmt.Errorf("gross minor amount: %w", err)
	}
	fee, err := paymentMinorUnitsToMajor(channelFeeMinorAmount, currency, false)
	if err != nil {
		return AuthoritativePaymentFeeReconciliation{}, fmt.Errorf("channel fee minor amount: %w", err)
	}
	net, err := paymentMinorUnitsToMajor(netMinorAmount, currency, true)
	if err != nil {
		return AuthoritativePaymentFeeReconciliation{}, fmt.Errorf("net minor amount: %w", err)
	}
	return NewAuthoritativePaymentFeeReconciliation(
		provider,
		sourceOrderID,
		providerPaymentReference,
		gross,
		fee,
		net,
		currency,
		feeEvidenceReference,
	)
}

func normalizeAuthoritativePaymentFeeReconciliation(facts AuthoritativePaymentFeeReconciliation) (AuthoritativePaymentFeeReconciliation, error) {
	facts.Provider = strings.ToLower(strings.TrimSpace(facts.Provider))
	if !agentCommissionPaymentProvider(facts.Provider) {
		return AuthoritativePaymentFeeReconciliation{}, fmt.Errorf("payment provider %q is not eligible for fee reconciliation", facts.Provider)
	}
	facts.SourceOrderID = strings.TrimSpace(facts.SourceOrderID)
	if facts.SourceOrderID == "" || len(facts.SourceOrderID) > 128 {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("source order id is invalid")
	}
	facts.ProviderPaymentReference = strings.TrimSpace(facts.ProviderPaymentReference)
	if !validProviderReference(facts.ProviderPaymentReference) {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("provider payment reference is invalid")
	}
	facts.Currency = strings.ToUpper(strings.TrimSpace(facts.Currency))
	if !paymentCurrencyPattern.MatchString(facts.Currency) {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("provider currency must be uppercase ASCII")
	}

	gross, grossErr := parseFinancialDecimal(facts.GrossAmount, 6)
	fee, feeErr := parseFinancialDecimal(facts.ChannelFeeAmount, 6)
	net, netErr := parseFinancialDecimal(facts.NetAmount, 6)
	if grossErr != nil || feeErr != nil || netErr != nil || !gross.IsPositive() || fee.IsNegative() || !net.IsPositive() {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("provider gross, fee, and net amounts are invalid")
	}
	if !gross.Sub(fee).Equal(net) {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("gross minus actual provider fee must exactly equal net")
	}
	facts.FeeEvidenceReference = strings.TrimSpace(facts.FeeEvidenceReference)
	if !validFeeEvidenceReference(facts.Provider, facts.FeeEvidenceReference) {
		return AuthoritativePaymentFeeReconciliation{}, errors.New("fee evidence reference is not an immutable artifact for the payment provider")
	}
	facts.GrossAmount = gross.StringFixed(6)
	facts.ChannelFeeAmount = fee.StringFixed(6)
	facts.NetAmount = net.StringFixed(6)
	return facts, nil
}

// ReconcileAgentPaymentFee is the manual/audited reconciliation entry point.
// Runtime workers must use ReconcileClaimedAgentPaymentFee so a stale process
// cannot publish after another process has recovered its expired lease.
func ReconcileAgentPaymentFee(input AuthoritativePaymentFeeReconciliation) error {
	return reconcileAgentPaymentFee(nil, input)
}

type agentPaymentReconciliationLease struct {
	ID       int64
	WorkerID string
	Attempts int
}

// ReconcileClaimedAgentPaymentFee atomically converts the worker-owned pending
// row and its immutable provider evidence into the outbox event. The lease,
// attempt generation, source order and provider reference are all checked in
// the same transaction.
func ReconcileClaimedAgentPaymentFee(
	id int64,
	workerID string,
	attempts int,
	input AuthoritativePaymentFeeReconciliation,
) error {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || len(workerID) > 128 || attempts < 1 {
		return errors.New("agent payment reconciliation lease is invalid")
	}
	return reconcileAgentPaymentFee(&agentPaymentReconciliationLease{
		ID:       id,
		WorkerID: workerID,
		Attempts: attempts,
	}, input)
}

func reconcileAgentPaymentFee(lease *agentPaymentReconciliationLease, input AuthoritativePaymentFeeReconciliation) error {
	return DB.Transaction(func(tx *gorm.DB) error {
		return reconcileAgentPaymentFeeTx(tx, lease, input)
	})
}

// reconcileAgentPaymentFeeTx is the single transactional promotion path used
// by both the provider worker and maker-checker settlement imports. Callers
// that already own a transaction can reconcile several rows atomically. A
// worker lease remains mandatory whenever lease is non-nil.
func reconcileAgentPaymentFeeTx(tx *gorm.DB, lease *agentPaymentReconciliationLease, input AuthoritativePaymentFeeReconciliation) error {
	if tx == nil {
		return errors.New("agent payment reconciliation transaction is required")
	}
	facts, err := normalizeAuthoritativePaymentFeeReconciliation(input)
	if err != nil {
		return err
	}

	var pending AgentPaymentReconciliation
	query := tx
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if lease == nil {
		query = query.Where("source_order_id = ? AND order_version = ?", facts.SourceOrderID, 1)
	} else {
		query = query.Where("id = ?", lease.ID)
	}
	if err := query.First(&pending).Error; err != nil {
		return err
	}
	now := common.GetTimestamp()
	if lease != nil {
		if pending.Status != AgentPaymentReconciliationStatusPendingFee ||
			pending.LockedBy != lease.WorkerID ||
			pending.LockedUntil <= now ||
			pending.ReconcileAttempts != lease.Attempts {
			return ErrAgentPaymentReconciliationLeaseLost
		}
	} else if pending.Status == AgentPaymentReconciliationStatusPendingFee &&
		pending.LockedBy != "" && pending.LockedUntil > now {
		return ErrAgentPaymentReconciliationLeaseLost
	}
	if pending.PaymentProvider != facts.Provider ||
		pending.SourceOrderID != facts.SourceOrderID ||
		pending.ProviderPaymentReference != facts.ProviderPaymentReference ||
		pending.Currency != facts.Currency {
		return ErrPaymentCompletionConflict
	}
	stagedGross, stagedGrossErr := parseFinancialDecimal(pending.ExpectedProviderGrossAmount(), 6)
	incomingGross, incomingGrossErr := parseFinancialDecimal(facts.GrossAmount, 6)
	if stagedGrossErr != nil || incomingGrossErr != nil || !stagedGross.Equal(incomingGross) {
		return ErrPaymentCompletionConflict
	}
	if pending.Status == AgentPaymentReconciliationStatusOutboxReady {
		if reconciliationMatchesExisting(&pending, facts) {
			return claimAgentPaymentEvidenceTx(
				tx, pending.PaymentProvider, facts.FeeEvidenceReference,
				AgentPaymentEvidenceFactReconciliation, pending.ID,
			)
		}
		return ErrPaymentCompletionConflict
	}
	if pending.Status != AgentPaymentReconciliationStatusPendingFee {
		return fmt.Errorf("agent payment reconciliation has invalid status %q", pending.Status)
	}
	if pending.FxRate == nil {
		return errors.New("staged payment is still waiting for an audited paid-time FX mapping")
	}
	fxRate, err := parseFinancialDecimal(*pending.FxRate, 8)
	if err != nil || !fxRate.IsPositive() {
		return errors.New("staged payment FX rate is invalid")
	}
	businessGross, actualProviderFee, providerNet, businessNet, err := paymentBusinessSettlementAmounts(&pending, facts)
	if err != nil {
		return err
	}
	normalizedNetU := businessNet.Div(fxRate).Round(6)
	if !normalizedNetU.IsPositive() {
		return errors.New("normalized net payment amount is invalid")
	}
	paidAt, err := time.Parse(time.RFC3339Nano, pending.PaidAt)
	if err != nil || paidAt.Location() != time.UTC {
		return errors.New("staged payment paid_at is invalid")
	}
	paidAtText := utcMicrosecondText(paidAt)
	if err := lockAgentPaymentPeriodMutationTx(tx, paidAt, pending.EventID); err != nil {
		return err
	}
	if err := claimAgentPaymentEvidenceTx(
		tx, pending.PaymentProvider, facts.FeeEvidenceReference,
		AgentPaymentEvidenceFactReconciliation, pending.ID,
	); err != nil {
		return err
	}
	sourceSequence, err := allocateAgentPaymentSourceSequenceForEventTx(
		tx, pending.EventID, AgentPaymentEventTypeSucceeded, paidAt, now,
	)
	if err != nil {
		return err
	}
	envelope := agentPaymentSucceededEnvelope{
		EventID:        pending.EventID,
		EventType:      AgentPaymentEventTypeSucceeded,
		EventVersion:   1,
		Source:         AgentPaymentEventSource,
		SourceSequence: sourceSequence,
		OccurredAt:     paidAtText,
		Data: agentPaymentSucceededData{
			AccountID:            pending.AccountID,
			SourceOrderID:        pending.SourceOrderID,
			GlobalPaymentID:      pending.GlobalPaymentID,
			OrderVersion:         pending.OrderVersion,
			Sequence:             pending.OrderVersion,
			PaidAmount:           businessGross.StringFixed(6),
			GrossAmount:          businessGross.StringFixed(6),
			ChannelFeeAmount:     actualProviderFee.StringFixed(6),
			NetAmount:            businessNet.StringFixed(6),
			Currency:             pending.Currency,
			NormalizedU:          normalizedNetU.StringFixed(6),
			NormalizedNetUAmount: normalizedNetU.StringFixed(6),
			FxRate:               fxRate.StringFixed(8),
			FeeEvidenceReference: facts.FeeEvidenceReference,
			FundingType:          AgentPaymentFundingExternal,
			PaymentProvider:      pending.PaymentProvider,
			CommissionEligible:   true,
			RankEligible:         true,
			PaidAt:               paidAtText,
		},
	}
	payload, err := common.Marshal(envelope)
	if err != nil {
		return err
	}
	outbox := &AgentEventOutbox{
		SourceSequence: sourceSequence,
		EventID:        pending.EventID,
		EventType:      AgentPaymentEventTypeSucceeded,
		EventVersion:   1,
		Source:         AgentPaymentEventSource,
		SourceOrderID:  pending.SourceOrderID,
		OrderVersion:   pending.OrderVersion,
		OccurredAt:     paidAtText,
		Payload:        string(payload),
		Status:         AgentEventOutboxStatusPending,
		AvailableAt:    now,
		CreatedAt:      now,
	}
	if err := tx.Create(outbox).Error; err != nil {
		return err
	}
	update := tx.Model(&AgentPaymentReconciliation{}).
		Where("id = ? AND status = ?", pending.ID, AgentPaymentReconciliationStatusPendingFee)
	if lease != nil {
		update = update.Where(
			"locked_by = ? AND locked_until > ? AND reconcile_attempts = ?",
			lease.WorkerID,
			now,
			lease.Attempts,
		)
	} else {
		update = update.Where("locked_until <= ?", now)
	}
	result := update.
		Updates(map[string]any{
			"status":                  AgentPaymentReconciliationStatusOutboxReady,
			"source_sequence":         sourceSequence,
			"outbox_sequence":         sourceSequence,
			"channel_fee_amount":      actualProviderFee.StringFixed(6),
			"provider_net_amount":     providerNet.StringFixed(6),
			"net_amount":              businessNet.StringFixed(6),
			"normalized_net_u_amount": normalizedNetU.StringFixed(6),
			"fee_evidence_reference":  facts.FeeEvidenceReference,
			"reconciled_at":           now,
			"next_reconcile_at":       0,
			"locked_by":               "",
			"locked_until":            0,
			"last_reconcile_error":    "",
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentReconciliationLeaseLost
	}

	orderSnapshot := map[string]any{"normalized_u_amount": normalizedNetU.StringFixed(6)}
	if err := tx.Model(&TopUp{}).
		Where("trade_no = ? AND payment_event_id = ?", pending.SourceOrderID, pending.EventID).
		Updates(orderSnapshot).Error; err != nil {
		return err
	}
	if err := tx.Model(&SubscriptionOrder{}).
		Where("trade_no = ? AND payment_event_id = ?", pending.SourceOrderID, pending.EventID).
		Updates(orderSnapshot).Error; err != nil {
		return err
	}
	return nil
}

func reconciliationMatchesExisting(existing *AgentPaymentReconciliation, facts AuthoritativePaymentFeeReconciliation) bool {
	if existing == nil || existing.ChannelFeeAmount == nil || existing.NetAmount == nil || existing.FeeEvidenceReference == nil {
		return false
	}
	_, incomingFeeValue, incomingProviderNet, incomingBusinessNet, amountsErr := paymentBusinessSettlementAmounts(existing, facts)
	if amountsErr != nil {
		return false
	}
	existingFee, existingFeeErr := parseFinancialDecimal(*existing.ChannelFeeAmount, 6)
	existingNet, existingNetErr := parseFinancialDecimal(*existing.NetAmount, 6)
	existingProviderNetText := *existing.NetAmount
	if existing.ProviderNetAmount != nil {
		existingProviderNetText = *existing.ProviderNetAmount
	} else if existing.PricingVersion == TopUpPricingVersion {
		return false
	}
	existingProviderNet, existingProviderNetErr := parseFinancialDecimal(existingProviderNetText, 6)
	return existingFeeErr == nil && existingNetErr == nil && existingProviderNetErr == nil &&
		existingFee.Equal(incomingFeeValue) && existingNet.Equal(incomingBusinessNet) &&
		existingProviderNet.Equal(incomingProviderNet) &&
		*existing.FeeEvidenceReference == facts.FeeEvidenceReference
}

func paymentBusinessSettlementAmounts(pending *AgentPaymentReconciliation, facts AuthoritativePaymentFeeReconciliation) (
	businessGross decimal.Decimal,
	actualProviderFee decimal.Decimal,
	providerNet decimal.Decimal,
	businessNet decimal.Decimal,
	err error,
) {
	if pending == nil {
		err = ErrPaymentCompletionConflict
		return
	}
	businessGross, grossErr := parseFinancialDecimal(pending.GrossAmount, 6)
	actualProviderFee, feeErr := parseFinancialDecimal(facts.ChannelFeeAmount, 6)
	providerNet, providerNetErr := parseFinancialDecimal(facts.NetAmount, 6)
	handling := decimal.Zero
	if strings.TrimSpace(pending.HandlingFeeAmount) != "" {
		var handlingErr error
		handling, handlingErr = parseFinancialDecimal(pending.HandlingFeeAmount, 6)
		if handlingErr != nil {
			err = ErrPaymentCompletionConflict
			return
		}
	}
	if grossErr != nil || feeErr != nil || providerNetErr != nil || !businessGross.IsPositive() ||
		actualProviderFee.IsNegative() || !providerNet.IsPositive() || handling.IsNegative() {
		err = ErrPaymentCompletionConflict
		return
	}
	if pending.PricingVersion == TopUpPricingVersion {
		providerGross, providerGrossErr := parseFinancialDecimal(pending.ExpectedProviderGrossAmount(), 6)
		scale, scaleErr := topUpCurrencyScale(pending.Currency)
		if providerGrossErr != nil || pending.PricingDigest == "" ||
			!providerGross.Equal(businessGross.Add(handling)) ||
			scaleErr != nil ||
			!handling.Equal(businessGross.Mul(decimal.NewFromInt(TopUpHandlingFeeBasisPoints)).Div(decimal.NewFromInt(10000)).Round(scale)) {
			err = ErrPaymentCompletionConflict
			return
		}
	} else if !handling.IsZero() {
		err = ErrPaymentCompletionConflict
		return
	}
	businessNet = providerNet.Sub(handling)
	if !businessNet.IsPositive() || !businessGross.Sub(actualProviderFee).Equal(businessNet) {
		err = errors.New("provider settlement does not close after excluding the platform handling fee")
		return
	}
	return
}

func appendAgentPaymentPendingFeeTx(
	tx *gorm.DB,
	userID int,
	sourceOrderID string,
	orderProvider string,
	completion AuthoritativePaymentCompletion,
	atomicCompletedAt int64,
	pricingSnapshots ...*TopUpPricingSnapshot,
) (*authoritativePaymentSnapshot, error) {
	if tx == nil {
		return nil, errors.New("payment transaction is required")
	}
	sourceOrderID = strings.TrimSpace(sourceOrderID)
	if sourceOrderID == "" || len(sourceOrderID) > 128 {
		return nil, errors.New("source order id is invalid")
	}
	orderProvider = strings.ToLower(strings.TrimSpace(orderProvider))
	if !agentCommissionPaymentProvider(orderProvider) || completion.Provider != orderProvider {
		return nil, ErrPaymentMethodMismatch
	}

	grossAmount, err := parseFinancialDecimal(completion.GrossAmount, 6)
	if err != nil || !grossAmount.IsPositive() {
		return nil, errors.New("authoritative gross amount is invalid")
	}
	if len(pricingSnapshots) > 1 {
		return nil, errors.New("at most one top-up pricing snapshot is allowed")
	}
	businessGross := grossAmount
	handlingAmount := decimal.Zero
	pricingVersion := 0
	pricingDigest := ""
	if len(pricingSnapshots) == 1 {
		pricing := pricingSnapshots[0]
		if pricing == nil || pricing.Version != TopUpPricingVersion ||
			pricing.BasisPoints != TopUpHandlingFeeBasisPoints ||
			pricing.Currency != completion.Currency || pricing.Digest == "" {
			return nil, ErrTopUpPricingConflict
		}
		businessGross, err = parseFinancialDecimal(pricing.BaseAmount, 6)
		if err != nil || !businessGross.IsPositive() {
			return nil, ErrTopUpPricingConflict
		}
		handlingAmount, err = parseFinancialDecimal(pricing.HandlingAmount, 6)
		if err != nil || !handlingAmount.IsPositive() || !grossAmount.Equal(businessGross.Add(handlingAmount)) {
			return nil, ErrTopUpPricingConflict
		}
		pricingVersion = pricing.Version
		pricingDigest = pricing.Digest
	}
	var fxRateValue *string
	fxRateText := ""
	if fxRate, fxErr := paymentFxRate(completion.Currency); fxErr == nil {
		fxRateText = fxRate.StringFixed(8)
		fxRateValue = &fxRateText
	}
	paidAt := completion.PaidAt.UTC()
	paidAtSource := strings.TrimSpace(completion.PaidAtSource)
	if paidAt.IsZero() {
		if paidAtSource != PaymentPaidAtSourceCallbackLocalFallback {
			return nil, errors.New("local paid_at fallback source is invalid")
		}
		if atomicCompletedAt <= 0 {
			return nil, errors.New("atomic payment completion time is required")
		}
		paidAt = time.Unix(atomicCompletedAt, 0).UTC()
	} else if paidAtSource != PaymentPaidAtSourceProviderQuery &&
		paidAtSource != PaymentPaidAtSourceProviderAuthoritative {
		return nil, errors.New("provider paid_at source is invalid")
	}
	// Provider timestamps too far in the future are not accepted as accounting
	// dates. A delayed historical webhook remains valid.
	paidAt = paidAt.Truncate(time.Microsecond)
	if paidAt.After(time.Now().UTC().Add(10 * time.Minute)) {
		return nil, errors.New("provider paid_at is in the future")
	}
	providerPaymentReference := strings.TrimSpace(completion.ProviderPaymentReference)
	if !validProviderReference(providerPaymentReference) {
		return nil, errors.New("provider payment reference is required for fee reconciliation")
	}
	accountID, err := canonicalPaymentAccountIDTx(tx, userID)
	if err != nil {
		return nil, err
	}
	eventKey, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return nil, err
	}
	eventID := "pay_" + eventKey
	globalPaymentID := fmt.Sprintf("%s:%s:%s", AgentPaymentEventSource, orderProvider, sourceOrderID)
	if len(globalPaymentID) > 128 {
		return nil, errors.New("global payment id is too long")
	}
	paidAtText := utcMicrosecondText(paidAt)
	now := common.GetTimestamp()
	if err := lockAgentPaymentPeriodMutationTx(tx, paidAt, eventID); err != nil {
		return nil, err
	}
	orderSequence, err := allocateAgentPaymentOrderSequenceTx(
		tx, eventID, AgentPaymentEventTypeSucceeded, now,
	)
	if err != nil {
		return nil, err
	}
	reconciliation := &AgentPaymentReconciliation{
		OrderSequence:            orderSequence,
		EventID:                  eventID,
		SourceOrderID:            sourceOrderID,
		OrderVersion:             1,
		AccountID:                accountID,
		GlobalPaymentID:          globalPaymentID,
		PaymentProvider:          orderProvider,
		ProviderPaymentReference: providerPaymentReference,
		GrossAmount:              businessGross.StringFixed(6),
		ProviderGrossAmount:      grossAmount.StringFixed(6),
		HandlingFeeAmount:        handlingAmount.StringFixed(6),
		PricingVersion:           pricingVersion,
		PricingDigest:            pricingDigest,
		Currency:                 completion.Currency,
		FxRate:                   fxRateValue,
		PaidAt:                   paidAtText,
		PaidAtSource:             paidAtSource,
		Status:                   AgentPaymentReconciliationStatusPendingFee,
		CreatedAt:                now,
		NextReconcileAt:          now,
	}
	if err := tx.Create(reconciliation).Error; err != nil {
		return nil, err
	}

	// Freeze the existing audited currency mapping at the atomic credit event.
	// Ranking never reads a current exchange rate for historical orders.
	var paidCNY *string
	if completion.Currency == "CNY" {
		value := grossAmount.StringFixed(2)
		paidCNY = &value
	} else if sourceRate, sourceErr := paymentFxRate(completion.Currency); sourceErr == nil {
		if cnyRate, cnyErr := paymentFxRate("CNY"); cnyErr == nil {
			value := grossAmount.Div(sourceRate).Mul(cnyRate).Round(2).StringFixed(2)
			paidCNY = &value
		}
	}
	return &authoritativePaymentSnapshot{
		PaidCNYAmount: paidCNY,
		GrossAmount:   grossAmount.StringFixed(6), Currency: completion.Currency, FxRate: fxRateValue,
		PaidAt: paidAt, PaidAtSource: paidAtSource, Provider: orderProvider, SourceOrderID: sourceOrderID,
		PaymentEventID: eventID, GlobalPaymentID: globalPaymentID, CanonicalAccount: accountID,
		CommissionEligible: true,
	}, nil
}

func canonicalPaymentAccountIDTx(tx *gorm.DB, userID int) (string, error) {
	if userID <= 0 {
		return "", errors.New("payment user id is invalid")
	}
	var user User
	if err := tx.Select("id", "identity_provider", "external_user_id").Where("id = ?", userID).First(&user).Error; err != nil {
		return "", err
	}
	if user.IdentityProvider != nil && user.ExternalUserID != nil &&
		strings.EqualFold(strings.TrimSpace(*user.IdentityProvider), answerIdentityProvider) {
		externalID := strings.TrimSpace(*user.ExternalUserID)
		if externalID != "" {
			return externalID, nil
		}
	}
	return fmt.Sprintf("relay-user-%d", userID), nil
}

func paymentFxRate(currency string) (decimal.Decimal, error) {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "USD", "USDT", "USDC":
		return decimal.NewFromInt(1), nil
	case "CNY":
		// OptionMap preserves the operator-entered decimal text. Reading it here
		// avoids converting USDExchangeRate through its legacy float64 mirror.
		common.OptionMapRWMutex.RLock()
		rawRate := strings.TrimSpace(common.OptionMap["USDExchangeRate"])
		common.OptionMapRWMutex.RUnlock()
		rate, err := parseFinancialDecimal(rawRate, 8)
		if err != nil || !rate.IsPositive() {
			return decimal.Zero, errors.New("exact USDExchangeRate option is required for CNY payment normalization")
		}
		return rate, nil
	default:
		return decimal.Zero, fmt.Errorf("currency %q has no audited U normalization mapping", currency)
	}
}

func parseFinancialDecimal(value string, maximumScale int32) (decimal.Decimal, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.ContainsAny(value, "eE") {
		return decimal.Zero, errors.New("financial decimal is empty or uses exponent notation")
	}
	parsed, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Zero, err
	}
	if parsed.Exponent() < -maximumScale || parsed.Abs().GreaterThanOrEqual(decimal.New(1, 18)) {
		return decimal.Zero, errors.New("financial decimal scale or magnitude is invalid")
	}
	return parsed, nil
}

func optionalProviderPaymentReference(values []string) (string, error) {
	if len(values) > 1 {
		return "", errors.New("at most one provider payment reference is allowed")
	}
	if len(values) == 0 {
		return "", nil
	}
	value := strings.TrimSpace(values[0])
	if value != "" && !validProviderReference(value) {
		return "", errors.New("provider payment reference is invalid")
	}
	return value, nil
}

func paymentMinorUnitsToMajor(value string, currency string, requirePositive bool) (string, error) {
	minor, err := decimal.NewFromString(strings.TrimSpace(value))
	if err != nil || !minor.IsInteger() || (requirePositive && !minor.IsPositive()) || (!requirePositive && minor.IsNegative()) {
		if requirePositive {
			return "", errors.New("provider minor-unit amount must be a positive integer")
		}
		return "", errors.New("provider minor-unit amount must be a non-negative integer")
	}
	exponent := int32(-2)
	if zeroDecimalPaymentCurrency(currency) {
		exponent = 0
	} else if threeDecimalPaymentCurrency(currency) {
		exponent = -3
	}
	return minor.Shift(exponent).String(), nil
}

func validProviderReference(value string) bool {
	return providerReferencePattern.MatchString(strings.TrimSpace(value))
}

// Fee evidence names an immutable settlement artifact emitted by the same
// payment provider. Configured percentages and webhook-only facts are rejected.
func validFeeEvidenceReference(provider string, value string) bool {
	provider = strings.ToLower(strings.TrimSpace(provider))
	value = strings.TrimSpace(value)
	prefixes := map[string]string{
		PaymentProviderStripe:       "stripe:balance_transaction:txn_",
		PaymentProviderCreem:        "creem:settlement:",
		PaymentProviderWaffo:        "waffo:settlement:",
		PaymentProviderWaffoPancake: "waffo_pancake:settlement:",
		PaymentProviderEpay:         "epay:settlement:",
	}
	prefix, ok := prefixes[provider]
	if !ok || !strings.HasPrefix(value, prefix) || !providerReferencePattern.MatchString(value) {
		return false
	}
	return validProviderReference(strings.TrimPrefix(value, prefix))
}

func zeroDecimalPaymentCurrency(currency string) bool {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	// UGX is deliberately absent. Although Stripe classifies it as a
	// zero-decimal currency, its backwards-compatible charge API requires two
	// trailing zero digits (for example, 500 represents UGX 5).
	case "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG", "RWF", "VND", "VUV", "XAF", "XOF", "XPF":
		return true
	default:
		return false
	}
}

func threeDecimalPaymentCurrency(currency string) bool {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "BHD", "JOD", "KWD", "OMR", "TND":
		return true
	default:
		return false
	}
}

// ClaimAgentPaymentReconciliations leases a bounded number of due rows using
// optimistic compare-and-swap updates. It works across SQLite, MySQL and
// PostgreSQL without holding a transaction open during provider API calls.
// Expired leases are naturally reclaimable after a worker crash. Rows without
// an audited paid-time FX rate remain durable but are not fetched repeatedly.
func ClaimAgentPaymentReconciliations(
	provider string,
	workerID string,
	limit int,
	leaseDuration time.Duration,
) ([]*AgentPaymentReconciliation, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !agentCommissionPaymentProvider(provider) {
		return nil, errors.New("agent payment reconciliation provider is invalid")
	}
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 {
		return nil, errors.New("agent payment reconciliation worker id is invalid")
	}
	if limit <= 0 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	if leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent payment reconciliation lease duration is invalid")
	}

	now := common.GetTimestamp()
	leaseSeconds := int64((leaseDuration + time.Second - 1) / time.Second)
	lockUntil := now + leaseSeconds
	claimed := make([]*AgentPaymentReconciliation, 0, limit)
	// A concurrent worker can win every ID returned by the first SELECT. A few
	// bounded re-queries let this worker move on to later due rows without ever
	// scanning or locking the entire table.
	for round := 0; round < 4 && len(claimed) < limit; round++ {
		remaining := limit - len(claimed)
		var candidateIDs []int64
		if err := DB.Model(&AgentPaymentReconciliation{}).
			Where(
				"status = ? AND payment_provider = ? AND fx_rate IS NOT NULL AND next_reconcile_at <= ? AND locked_until <= ?",
				AgentPaymentReconciliationStatusPendingFee,
				provider,
				now,
				now,
			).
			Order("next_reconcile_at asc, id asc").
			Limit(remaining*3).
			Pluck("id", &candidateIDs).Error; err != nil {
			return nil, err
		}
		if len(candidateIDs) == 0 {
			break
		}
		claimedThisRound := 0
		for _, id := range candidateIDs {
			result := DB.Model(&AgentPaymentReconciliation{}).
				Where(
					"id = ? AND status = ? AND payment_provider = ? AND fx_rate IS NOT NULL AND next_reconcile_at <= ? AND locked_until <= ?",
					id,
					AgentPaymentReconciliationStatusPendingFee,
					provider,
					now,
					now,
				).
				Updates(map[string]any{
					"reconcile_attempts": gorm.Expr("reconcile_attempts + 1"),
					"locked_by":          workerID,
					"locked_until":       lockUntil,
				})
			if result.Error != nil {
				return nil, result.Error
			}
			if result.RowsAffected == 0 {
				continue
			}
			var row AgentPaymentReconciliation
			if err := DB.Where(
				"id = ? AND status = ? AND locked_by = ? AND locked_until = ?",
				id,
				AgentPaymentReconciliationStatusPendingFee,
				workerID,
				lockUntil,
			).First(&row).Error; err != nil {
				return nil, err
			}
			claimed = append(claimed, &row)
			claimedThisRound++
			if len(claimed) == limit {
				break
			}
		}
		if claimedThisRound == 0 && len(candidateIDs) < remaining*3 {
			break
		}
	}
	return claimed, nil
}

// MarkAgentPaymentReconciliationRetry releases the caller's current lease,
// stores a bounded diagnostic and exponentially backs off the next provider
// lookup. The attempt generation prevents a stale worker from mutating a lease
// recovered by another process.
func MarkAgentPaymentReconciliationRetry(id int64, workerID string, attempts int, reconciliationError string) error {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || len(workerID) > 128 || attempts < 1 {
		return errors.New("agent payment reconciliation retry lease is invalid")
	}
	reconciliationError = strings.Join(strings.Fields(reconciliationError), " ")
	if errorRunes := []rune(reconciliationError); len(errorRunes) > 512 {
		reconciliationError = string(errorRunes[:512])
	}
	delay := agentPaymentReconciliationRetryDelay(attempts)
	now := common.GetTimestamp()
	result := DB.Model(&AgentPaymentReconciliation{}).
		Where(
			"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND reconcile_attempts = ?",
			id,
			AgentPaymentReconciliationStatusPendingFee,
			workerID,
			now,
			attempts,
		).
		Updates(map[string]any{
			"next_reconcile_at":    now + delay,
			"locked_by":            "",
			"locked_until":         0,
			"last_reconcile_error": reconciliationError,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentReconciliationLeaseLost
	}
	return nil
}

func agentPaymentReconciliationRetryDelay(attempts int) int64 {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 10 {
		shift = 10
	}
	delay := int64(30 * (1 << shift))
	if delay > 6*60*60 {
		delay = 6 * 60 * 60
	}
	return delay
}

// ClaimAgentEventOutbox uses optimistic compare-and-swap updates instead of a
// database-specific SKIP LOCKED feature, so the same lease behavior works on
// SQLite, MySQL and PostgreSQL. Attempts is incremented when a delivery lease
// is acquired, including leases that later expire after a worker crash.
func ClaimAgentEventOutbox(workerID string, limit int, leaseDuration time.Duration) ([]*AgentEventOutbox, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 {
		return nil, errors.New("agent outbox worker id is invalid")
	}
	if limit <= 0 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	if leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent outbox lease duration is invalid")
	}

	now := common.GetTimestamp()
	if err := DB.Model(&AgentEventOutbox{}).
		Where("status = ? AND locked_until < ?", AgentEventOutboxStatusSending, now).
		Updates(map[string]any{
			"status":       AgentEventOutboxStatusPending,
			"available_at": now,
			"locked_by":    "",
			"locked_until": 0,
		}).Error; err != nil {
		return nil, err
	}

	var reservationBarrier AgentPaymentPeriodCloseReservation
	barrierLookup := DB.Where("status = ?", AgentPaymentPeriodCloseReservationStatusReserved).
		Order("source_sequence asc").First(&reservationBarrier).Error
	if barrierLookup != nil && !errors.Is(barrierLookup, gorm.ErrRecordNotFound) {
		return nil, barrierLookup
	}

	var candidateIDs []int64
	candidateQuery := DB.Model(&AgentEventOutbox{}).
		Where("status = ? AND available_at <= ?", AgentEventOutboxStatusPending, now)
	if barrierLookup == nil {
		candidateQuery = candidateQuery.Where("source_sequence < ?", reservationBarrier.SourceSequence)
	}
	if err := candidateQuery.
		Order("source_sequence asc, id asc").
		Limit(limit*3).
		Pluck("id", &candidateIDs).Error; err != nil {
		return nil, err
	}

	claimed := make([]*AgentEventOutbox, 0, limit)
	lockUntil := now + int64(leaseDuration/time.Second)
	for _, id := range candidateIDs {
		claimQuery := DB.Model(&AgentEventOutbox{}).
			Where("id = ? AND status = ? AND available_at <= ?", id, AgentEventOutboxStatusPending, now)
		if barrierLookup == nil {
			claimQuery = claimQuery.Where("source_sequence < ?", reservationBarrier.SourceSequence)
		}
		result := claimQuery.
			Updates(map[string]any{
				"status":       AgentEventOutboxStatusSending,
				"attempts":     gorm.Expr("attempts + 1"),
				"locked_by":    workerID,
				"locked_until": lockUntil,
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}

		var row AgentEventOutbox
		if err := DB.Where("id = ? AND status = ? AND locked_by = ?", id, AgentEventOutboxStatusSending, workerID).
			First(&row).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &row)
		if len(claimed) == limit {
			break
		}
	}
	return claimed, nil
}

func MarkAgentEventOutboxDelivered(id int64, workerID string) error {
	now := common.GetTimestamp()
	result := DB.Model(&AgentEventOutbox{}).
		Where("id = ? AND status = ? AND locked_by = ? AND locked_until >= ?", id, AgentEventOutboxStatusSending, workerID, now).
		Updates(map[string]any{
			"status":       AgentEventOutboxStatusSent,
			"delivered_at": now,
			"locked_by":    "",
			"locked_until": 0,
			"last_error":   "",
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("agent outbox delivery lease was lost")
	}
	return nil
}

func MarkAgentEventOutboxRetry(id int64, workerID string, attempts int, deliveryError string) error {
	if attempts < 1 {
		attempts = 1
	}
	shift := attempts - 1
	if shift > 10 {
		shift = 10
	}
	delay := int64(2 * (1 << shift))
	if delay > 3600 {
		delay = 3600
	}
	deliveryError = strings.Join(strings.Fields(deliveryError), " ")
	if len(deliveryError) > 512 {
		deliveryError = deliveryError[:512]
	}
	now := common.GetTimestamp()
	result := DB.Model(&AgentEventOutbox{}).
		Where("id = ? AND status = ? AND locked_by = ?", id, AgentEventOutboxStatusSending, workerID).
		Updates(map[string]any{
			"status":       AgentEventOutboxStatusPending,
			"available_at": now + delay,
			"locked_by":    "",
			"locked_until": 0,
			"last_error":   deliveryError,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return errors.New("agent outbox delivery lease was lost")
	}
	return nil
}
