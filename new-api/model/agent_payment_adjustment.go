package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AgentPaymentEventTypeRefunded   = "payment.refunded"
	AgentPaymentEventTypeChargeback = "payment.chargeback"
	AgentPaymentEventTypeCancelled  = "payment.cancelled"

	AgentPaymentAdjustmentStatusPendingParent = "pending_parent"
	AgentPaymentAdjustmentStatusOutboxReady   = "outbox_ready"
	AgentPaymentAdjustmentStatusConflict      = "conflict"
)

var ErrAgentPaymentAdjustmentLeaseLost = errors.New("agent payment adjustment lease was lost")

// AgentPaymentAdjustment durably records a provider refund, dispute or
// cancellation before it is eligible for delivery. Provider evidence freezes
// the actual gross reversal, fee reversal and net correction.
type AgentPaymentAdjustment struct {
	ID                          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	OrderSequence               int64  `json:"order_sequence" gorm:"not null;uniqueIndex"`
	SourceSequence              int64  `json:"source_sequence" gorm:"not null;index"`
	EventID                     string `json:"event_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	AdjustmentID                string `json:"adjustment_id" gorm:"type:varchar(128);not null;uniqueIndex"`
	PaymentReconciliationID     int64  `json:"payment_reconciliation_id" gorm:"not null;index"`
	GlobalPaymentID             string `json:"global_payment_id" gorm:"type:varchar(128);not null;index"`
	SourceOrderID               string `json:"source_order_id" gorm:"type:varchar(128);not null;index"`
	PaymentProvider             string `json:"payment_provider" gorm:"type:varchar(64);not null;index;uniqueIndex:ux_agent_provider_adjustment,priority:1"`
	ProviderAdjustmentReference string `json:"provider_adjustment_reference" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_provider_adjustment,priority:2"`
	EventType                   string `json:"event_type" gorm:"type:varchar(64);not null"`
	OrderVersion                int64  `json:"order_version" gorm:"not null;index"`
	GrossAdjustmentAmount       string `json:"gross_adjustment_amount" gorm:"type:decimal(24,6);not null"`
	FeeReversalAmount           string `json:"fee_reversal_amount" gorm:"type:decimal(24,6);not null"`
	NetAdjustmentAmount         string `json:"net_adjustment_amount" gorm:"type:decimal(24,6);not null"`
	FeeEvidenceReference        string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null;uniqueIndex"`
	CumulativeGrossAdjustment   string `json:"cumulative_gross_adjustment" gorm:"type:decimal(24,6);not null"`
	CumulativeFeeReversal       string `json:"cumulative_fee_reversal" gorm:"type:decimal(24,6);not null"`
	NormalizedUAmount           string `json:"normalized_u_amount" gorm:"type:decimal(24,6);not null"`
	CumulativeNormalizedUAmount string `json:"cumulative_normalized_u_amount" gorm:"type:decimal(24,6);not null"`
	Currency                    string `json:"currency" gorm:"type:varchar(16);not null"`
	AdjustedAt                  string `json:"adjusted_at" gorm:"type:varchar(40);not null;index"`
	Reason                      string `json:"reason" gorm:"type:varchar(256);not null"`
	Status                      string `json:"status" gorm:"type:varchar(32);not null;index:idx_agent_adjustment_ready,priority:1"`
	OutboxSequence              int64  `json:"outbox_sequence" gorm:"not null;index"`
	Attempts                    int    `json:"attempts" gorm:"not null"`
	NextAttemptAt               int64  `json:"next_attempt_at" gorm:"not null;index:idx_agent_adjustment_ready,priority:2"`
	LockedBy                    string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil                 int64  `json:"locked_until" gorm:"not null;index:idx_agent_adjustment_ready,priority:3"`
	LastError                   string `json:"last_error" gorm:"type:varchar(512);not null"`
	CreatedAt                   int64  `json:"created_at" gorm:"not null;index"`
}

func (AgentPaymentAdjustment) TableName() string { return "agent_payment_adjustments" }

type AuthoritativeAgentPaymentAdjustment struct {
	Provider                    string
	SourceOrderID               string
	ProviderAdjustmentReference string
	EventType                   string
	GrossAdjustmentAmount       string
	FeeReversalAmount           string
	NetAdjustmentAmount         string
	NormalizedUAmount           string
	FeeEvidenceReference        string
	Currency                    string
	AdjustedAt                  time.Time
	Reason                      string
}

type agentPaymentAdjustmentEnvelope struct {
	EventID        string                     `json:"event_id"`
	EventType      string                     `json:"event_type"`
	EventVersion   int                        `json:"event_version"`
	Source         string                     `json:"source"`
	SourceSequence int64                      `json:"source_sequence"`
	OccurredAt     string                     `json:"occurred_at"`
	Data           agentPaymentAdjustmentData `json:"data"`
}

type agentPaymentAdjustmentData struct {
	AdjustmentID             string `json:"adjustment_id"`
	GlobalPaymentID          string `json:"global_payment_id"`
	SourceOrderID            string `json:"source_order_id"`
	OrderVersion             int64  `json:"order_version"`
	Sequence                 int64  `json:"sequence"`
	AdjustmentAmount         string `json:"adjustment_amount"`
	GrossAdjustmentAmount    string `json:"gross_adjustment_amount"`
	FeeReversalAmount        string `json:"fee_reversal_amount"`
	NetAdjustmentAmount      string `json:"net_adjustment_amount"`
	CumulativeAdjustedAmount string `json:"cumulative_adjusted_amount"`
	Currency                 string `json:"currency"`
	NormalizedUAmount        string `json:"normalized_u_amount"`
	FeeEvidenceReference     string `json:"fee_evidence_reference"`
	AdjustedAt               string `json:"adjusted_at"`
	Reason                   string `json:"reason,omitempty"`
}

func NewAuthoritativeAgentPaymentAdjustment(
	provider string,
	sourceOrderID string,
	providerAdjustmentReference string,
	eventType string,
	grossAdjustmentAmount string,
	feeReversalAmount string,
	netAdjustmentAmount string,
	normalizedUAmount string,
	currency string,
	feeEvidenceReference string,
	adjustedAt time.Time,
	reason string,
) (AuthoritativeAgentPaymentAdjustment, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if !agentCommissionPaymentProvider(provider) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment payment provider is not integrated")
	}
	sourceOrderID = strings.TrimSpace(sourceOrderID)
	providerAdjustmentReference = strings.TrimSpace(providerAdjustmentReference)
	if !validProviderReference(sourceOrderID) || !validProviderReference(providerAdjustmentReference) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment source or provider reference is invalid")
	}
	if !agentPaymentAdjustmentEventType(eventType) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment event type is invalid")
	}
	gross, grossErr := parseFinancialDecimal(grossAdjustmentAmount, 6)
	feeReversal, feeErr := parseFinancialDecimal(feeReversalAmount, 6)
	net, netErr := parseFinancialDecimal(netAdjustmentAmount, 6)
	normalized, normalizedErr := parseFinancialDecimal(normalizedUAmount, 6)
	if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil ||
		!gross.IsPositive() || feeReversal.IsNegative() || !net.IsPositive() || !normalized.IsPositive() {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment gross, fee reversal, net, and normalized amounts are invalid")
	}
	if !gross.Sub(feeReversal).Equal(net) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment gross minus actual provider fee reversal must exactly equal net")
	}
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if !paymentCurrencyPattern.MatchString(currency) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment currency is invalid")
	}
	feeEvidenceReference = strings.TrimSpace(feeEvidenceReference)
	if !validFeeEvidenceReference(provider, feeEvidenceReference) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment fee evidence reference is not an immutable provider artifact")
	}
	adjustedAt = adjustedAt.UTC().Truncate(time.Microsecond)
	if adjustedAt.IsZero() || adjustedAt.After(time.Now().UTC().Add(10*time.Minute)) {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment timestamp is invalid")
	}
	reason = strings.Join(strings.Fields(reason), " ")
	if len(reason) > 256 {
		return AuthoritativeAgentPaymentAdjustment{}, errors.New("adjustment reason is too long")
	}
	return AuthoritativeAgentPaymentAdjustment{
		Provider:                    provider,
		SourceOrderID:               sourceOrderID,
		ProviderAdjustmentReference: providerAdjustmentReference,
		EventType:                   eventType,
		GrossAdjustmentAmount:       gross.StringFixed(6),
		FeeReversalAmount:           feeReversal.StringFixed(6),
		NetAdjustmentAmount:         net.StringFixed(6),
		NormalizedUAmount:           normalized.StringFixed(6),
		FeeEvidenceReference:        feeEvidenceReference,
		Currency:                    currency,
		AdjustedAt:                  adjustedAt,
		Reason:                      reason,
	}, nil
}

// RecordAgentPaymentAdjustment is callback-safe: it stores the provider fact
// even when the parent success has not arrived or been delivered yet. A
// separate leased worker creates the ordered outbox event later.
func RecordAgentPaymentAdjustment(input AuthoritativeAgentPaymentAdjustment) (*AgentPaymentAdjustment, error) {
	facts, err := NewAuthoritativeAgentPaymentAdjustment(
		input.Provider,
		input.SourceOrderID,
		input.ProviderAdjustmentReference,
		input.EventType,
		input.GrossAdjustmentAmount,
		input.FeeReversalAmount,
		input.NetAdjustmentAmount,
		input.NormalizedUAmount,
		input.Currency,
		input.FeeEvidenceReference,
		input.AdjustedAt,
		input.Reason,
	)
	if err != nil {
		return nil, err
	}
	var created AgentPaymentAdjustment
	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing AgentPaymentAdjustment
		lookup := tx.Where(
			"payment_provider = ? AND provider_adjustment_reference = ?",
			facts.Provider,
			facts.ProviderAdjustmentReference,
		).First(&existing).Error
		if lookup == nil {
			if sameAgentPaymentAdjustment(&existing, facts) {
				if err := claimAgentPaymentEvidenceTx(
					tx, existing.PaymentProvider, existing.FeeEvidenceReference,
					AgentPaymentEvidenceFactAdjustment, existing.ID,
				); err != nil {
					return err
				}
				created = existing
				return nil
			}
			return ErrPaymentCompletionConflict
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}

		eventKey, keyErr := common.GenerateRandomCharsKey(32)
		if keyErr != nil {
			return keyErr
		}
		eventID := "adj_" + eventKey
		now := common.GetTimestamp()
		if err := lockAgentPaymentPeriodMutationTx(tx, facts.AdjustedAt, eventID); err != nil {
			return err
		}
		orderSequence, err := allocateAgentPaymentOrderSequenceTx(tx, eventID, facts.EventType, now)
		if err != nil {
			return err
		}
		globalPaymentID := fmt.Sprintf("%s:%s:%s", AgentPaymentEventSource, facts.Provider, facts.SourceOrderID)
		if len(globalPaymentID) > 128 {
			return errors.New("adjustment global payment id is too long")
		}
		created = AgentPaymentAdjustment{
			OrderSequence:               orderSequence,
			EventID:                     eventID,
			AdjustmentID:                agentPaymentAdjustmentIdentity(facts.Provider, facts.ProviderAdjustmentReference),
			GlobalPaymentID:             globalPaymentID,
			SourceOrderID:               facts.SourceOrderID,
			PaymentProvider:             facts.Provider,
			ProviderAdjustmentReference: facts.ProviderAdjustmentReference,
			EventType:                   facts.EventType,
			GrossAdjustmentAmount:       facts.GrossAdjustmentAmount,
			FeeReversalAmount:           facts.FeeReversalAmount,
			NetAdjustmentAmount:         facts.NetAdjustmentAmount,
			NormalizedUAmount:           facts.NormalizedUAmount,
			FeeEvidenceReference:        facts.FeeEvidenceReference,
			Currency:                    facts.Currency,
			AdjustedAt:                  utcMicrosecondText(facts.AdjustedAt),
			Reason:                      facts.Reason,
			Status:                      AgentPaymentAdjustmentStatusPendingParent,
			NextAttemptAt:               now,
			CreatedAt:                   now,
		}
		if err := tx.Create(&created).Error; err != nil {
			return err
		}
		return claimAgentPaymentEvidenceTx(
			tx, created.PaymentProvider, created.FeeEvidenceReference,
			AgentPaymentEvidenceFactAdjustment, created.ID,
		)
	})
	if err == nil {
		return &created, nil
	}
	// Concurrent exact callbacks can race on the unique provider reference.
	// Re-read after the losing transaction rolls back and apply the same
	// immutable-content rule.
	var existing AgentPaymentAdjustment
	if lookupErr := DB.Where(
		"payment_provider = ? AND provider_adjustment_reference = ?",
		facts.Provider,
		facts.ProviderAdjustmentReference,
	).First(&existing).Error; lookupErr == nil && sameAgentPaymentAdjustment(&existing, facts) {
		claimErr := DB.Transaction(func(tx *gorm.DB) error {
			return claimAgentPaymentEvidenceTx(
				tx, existing.PaymentProvider, existing.FeeEvidenceReference,
				AgentPaymentEvidenceFactAdjustment, existing.ID,
			)
		})
		if claimErr == nil {
			return &existing, nil
		}
		return nil, claimErr
	}
	return nil, err
}

func sameAgentPaymentAdjustment(existing *AgentPaymentAdjustment, facts AuthoritativeAgentPaymentAdjustment) bool {
	return existing != nil && existing.SourceOrderID == facts.SourceOrderID &&
		existing.EventType == facts.EventType && existing.GrossAdjustmentAmount == facts.GrossAdjustmentAmount &&
		existing.FeeReversalAmount == facts.FeeReversalAmount && existing.NetAdjustmentAmount == facts.NetAdjustmentAmount &&
		existing.NormalizedUAmount == facts.NormalizedUAmount && existing.FeeEvidenceReference == facts.FeeEvidenceReference &&
		existing.Currency == facts.Currency && existing.AdjustedAt == utcMicrosecondText(facts.AdjustedAt) &&
		existing.Reason == facts.Reason
}

func ClaimAgentPaymentAdjustments(workerID string, limit int, leaseDuration time.Duration) ([]*AgentPaymentAdjustment, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 || leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent payment adjustment lease is invalid")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 50 {
		limit = 50
	}
	now := common.GetTimestamp()
	lockUntil := now + int64((leaseDuration+time.Second-1)/time.Second)
	var candidateIDs []int64
	if err := DB.Model(&AgentPaymentAdjustment{}).
		Where("status = ? AND next_attempt_at <= ? AND locked_until <= ?", AgentPaymentAdjustmentStatusPendingParent, now, now).
		Order("order_sequence asc").Limit(limit*3).Pluck("id", &candidateIDs).Error; err != nil {
		return nil, err
	}
	claimed := make([]*AgentPaymentAdjustment, 0, limit)
	for _, id := range candidateIDs {
		result := DB.Model(&AgentPaymentAdjustment{}).
			Where("id = ? AND status = ? AND next_attempt_at <= ? AND locked_until <= ?", id, AgentPaymentAdjustmentStatusPendingParent, now, now).
			Updates(map[string]any{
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
		var row AgentPaymentAdjustment
		if err := DB.Where("id = ? AND locked_by = ? AND locked_until = ?", id, workerID, lockUntil).First(&row).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &row)
		if len(claimed) == limit {
			break
		}
	}
	return claimed, nil
}

func PromoteClaimedAgentPaymentAdjustment(id int64, workerID string, attempts int) error {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || attempts < 1 {
		return errors.New("agent payment adjustment lease is invalid")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		now := common.GetTimestamp()
		var adjustment AgentPaymentAdjustment
		if err := tx.Set("gorm:query_option", "FOR UPDATE").Where("id = ?", id).First(&adjustment).Error; err != nil {
			return err
		}
		if adjustment.Status != AgentPaymentAdjustmentStatusPendingParent || adjustment.LockedBy != workerID ||
			adjustment.LockedUntil <= now || adjustment.Attempts != attempts {
			return ErrAgentPaymentAdjustmentLeaseLost
		}
		var parent AgentPaymentReconciliation
		if err := tx.Set("gorm:query_option", "FOR UPDATE").Where(
			"payment_provider = ? AND source_order_id = ? AND order_version = ?",
			adjustment.PaymentProvider,
			adjustment.SourceOrderID,
			1,
		).First(&parent).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return errors.New("adjustment parent payment is not available")
			}
			return err
		}
		if parent.Status != AgentPaymentReconciliationStatusOutboxReady || parent.OutboxSequence <= 0 {
			return errors.New("adjustment parent payment fee reconciliation is not complete")
		}
		var parentOutbox AgentEventOutbox
		if err := tx.Where("source_sequence = ? AND event_id = ?", parent.OutboxSequence, parent.EventID).First(&parentOutbox).Error; err != nil {
			return err
		}
		if parentOutbox.Status != AgentEventOutboxStatusSent {
			return errors.New("adjustment parent payment outbox has not been delivered")
		}
		// Once a payment has entered the signed correction ledger, that ledger is
		// the version authority for the payment. A later legacy callback must be
		// retained as claimed evidence but cannot allocate a conflicting v1 order
		// version or publish another incremental outbox event.
		var signedStateCount int64
		if err := tx.Model(&AgentPaymentSignedAdjustment{}).
			Where("global_payment_id = ?", parent.GlobalPaymentID).Count(&signedStateCount).Error; err != nil {
			return err
		}
		if signedStateCount > 0 {
			return markAgentPaymentAdjustmentConflictTx(
				tx, &adjustment, now, "signed adjustment correction authority already exists for this payment",
			)
		}
		var prior []AgentPaymentAdjustment
		if err := tx.Where("global_payment_id = ? AND order_sequence < ?", adjustment.GlobalPaymentID, adjustment.OrderSequence).
			Order("order_sequence asc").Find(&prior).Error; err != nil {
			return err
		}
		cumulativeGross := decimal.Zero
		cumulativeFee := decimal.Zero
		cumulativeNet := decimal.Zero
		cumulativeNormalized := decimal.Zero
		lastVersion := int64(1)
		for _, row := range prior {
			if row.Status != AgentPaymentAdjustmentStatusOutboxReady || row.OutboxSequence <= 0 ||
				row.OrderVersion != lastVersion+1 || row.PaymentProvider != parent.PaymentProvider || row.Currency != parent.Currency {
				return errors.New("an earlier payment adjustment is not ready")
			}
			var outbox AgentEventOutbox
			if err := tx.Select("status").Where("source_sequence = ?", row.OutboxSequence).First(&outbox).Error; err != nil {
				return err
			}
			if outbox.Status != AgentEventOutboxStatusSent {
				return errors.New("an earlier payment adjustment outbox has not been delivered")
			}
			gross, grossParseErr := parseFinancialDecimal(row.GrossAdjustmentAmount, 6)
			fee, feeParseErr := parseFinancialDecimal(row.FeeReversalAmount, 6)
			net, netParseErr := parseFinancialDecimal(row.NetAdjustmentAmount, 6)
			normalized, normalizedParseErr := parseFinancialDecimal(row.NormalizedUAmount, 6)
			if grossParseErr != nil || feeParseErr != nil || netParseErr != nil || normalizedParseErr != nil ||
				!gross.Sub(fee).Equal(net) || !validFeeEvidenceReference(row.PaymentProvider, row.FeeEvidenceReference) {
				return errors.New("an earlier payment adjustment is invalid")
			}
			cumulativeGross = cumulativeGross.Add(gross)
			cumulativeFee = cumulativeFee.Add(fee)
			cumulativeNet = cumulativeNet.Add(net)
			cumulativeNormalized = cumulativeNormalized.Add(normalized)
			lastVersion = row.OrderVersion
		}

		if parent.ChannelFeeAmount == nil || parent.NetAmount == nil || parent.NormalizedNetUAmount == nil || parent.FxRate == nil {
			return errors.New("payment adjustment parent reconciliation snapshot is incomplete")
		}
		parentGross, grossErr := parseFinancialDecimal(parent.GrossAmount, 6)
		parentFee, feeErr := parseFinancialDecimal(*parent.ChannelFeeAmount, 6)
		parentNet, netErr := parseFinancialDecimal(*parent.NetAmount, 6)
		parentNormalized, normalizedErr := parseFinancialDecimal(*parent.NormalizedNetUAmount, 6)
		adjustmentGross, adjustmentErr := parseFinancialDecimal(adjustment.GrossAdjustmentAmount, 6)
		feeReversal, adjustmentFeeErr := parseFinancialDecimal(adjustment.FeeReversalAmount, 6)
		netAdjustment, adjustmentNetErr := parseFinancialDecimal(adjustment.NetAdjustmentAmount, 6)
		normalized, adjustmentNormalizedErr := parseFinancialDecimal(adjustment.NormalizedUAmount, 6)
		if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil || adjustmentErr != nil ||
			adjustmentFeeErr != nil || adjustmentNetErr != nil || adjustmentNormalizedErr != nil ||
			!parentGross.IsPositive() || parentFee.IsNegative() || !parentNet.IsPositive() || !parentNormalized.IsPositive() ||
			!parentGross.Sub(parentFee).Equal(parentNet) || !adjustmentGross.Sub(feeReversal).Equal(netAdjustment) ||
			!validFeeEvidenceReference(adjustment.PaymentProvider, adjustment.FeeEvidenceReference) {
			return errors.New("payment adjustment basis is invalid")
		}
		newCumulativeGross := cumulativeGross.Add(adjustmentGross)
		newCumulativeFee := cumulativeFee.Add(feeReversal)
		newCumulativeNet := cumulativeNet.Add(netAdjustment)
		newCumulativeNormalized := cumulativeNormalized.Add(normalized)
		if adjustment.Currency != parent.Currency || newCumulativeGross.GreaterThan(parentGross) ||
			newCumulativeFee.GreaterThan(parentFee) || newCumulativeNet.GreaterThan(parentNet) ||
			newCumulativeNormalized.GreaterThan(parentNormalized) {
			return markAgentPaymentAdjustmentConflictTx(tx, &adjustment, now, "adjustment exceeds or mismatches the parent payment")
		}
		fxRate, fxErr := parseFinancialDecimal(*parent.FxRate, 8)
		if fxErr != nil || !fxRate.IsPositive() {
			return errors.New("payment adjustment parent FX is invalid")
		}
		if !normalized.Equal(netAdjustment.Div(fxRate).Round(6)) {
			return markAgentPaymentAdjustmentConflictTx(tx, &adjustment, now, "adjustment normalized amount does not match the frozen payment FX")
		}
		if newCumulativeGross.Equal(parentGross) &&
			(!newCumulativeFee.Equal(parentFee) || !newCumulativeNet.Equal(parentNet) || !newCumulativeNormalized.Equal(parentNormalized)) {
			return markAgentPaymentAdjustmentConflictTx(tx, &adjustment, now, "a full adjustment must exactly reverse the parent settlement")
		}
		if adjustment.EventType == AgentPaymentEventTypeCancelled && !newCumulativeGross.Equal(parentGross) {
			return markAgentPaymentAdjustmentConflictTx(tx, &adjustment, now, "a cancellation must close the full payment")
		}
		orderVersion := lastVersion + 1
		adjustedAt := adjustment.AdjustedAt
		adjustedTime, err := time.Parse(time.RFC3339Nano, adjustedAt)
		if err != nil {
			return errors.New("payment adjustment timestamp is invalid")
		}
		if err := lockAgentPaymentPeriodMutationTx(tx, adjustedTime, adjustment.EventID); err != nil {
			return err
		}
		sourceSequence, err := allocateAgentPaymentSourceSequenceForEventTx(
			tx, adjustment.EventID, adjustment.EventType, adjustedTime, now,
		)
		if err != nil {
			return err
		}
		envelope := agentPaymentAdjustmentEnvelope{
			EventID:        adjustment.EventID,
			EventType:      adjustment.EventType,
			EventVersion:   1,
			Source:         AgentPaymentEventSource,
			SourceSequence: sourceSequence,
			OccurredAt:     adjustedAt,
			Data: agentPaymentAdjustmentData{
				AdjustmentID:             adjustment.AdjustmentID,
				GlobalPaymentID:          adjustment.GlobalPaymentID,
				SourceOrderID:            adjustment.SourceOrderID,
				OrderVersion:             orderVersion,
				Sequence:                 orderVersion,
				AdjustmentAmount:         adjustmentGross.StringFixed(6),
				GrossAdjustmentAmount:    adjustmentGross.StringFixed(6),
				FeeReversalAmount:        feeReversal.StringFixed(6),
				NetAdjustmentAmount:      netAdjustment.StringFixed(6),
				CumulativeAdjustedAmount: newCumulativeGross.StringFixed(6),
				Currency:                 adjustment.Currency,
				NormalizedUAmount:        normalized.StringFixed(6),
				FeeEvidenceReference:     adjustment.FeeEvidenceReference,
				AdjustedAt:               adjustedAt,
				Reason:                   adjustment.Reason,
			},
		}
		payload, err := common.Marshal(envelope)
		if err != nil {
			return err
		}
		outbox := &AgentEventOutbox{
			SourceSequence: sourceSequence,
			EventID:        adjustment.EventID,
			EventType:      adjustment.EventType,
			EventVersion:   1,
			Source:         AgentPaymentEventSource,
			SourceOrderID:  adjustment.SourceOrderID,
			OrderVersion:   orderVersion,
			OccurredAt:     adjustedAt,
			Payload:        string(payload),
			Status:         AgentEventOutboxStatusPending,
			AvailableAt:    now,
			CreatedAt:      now,
		}
		if err := tx.Create(outbox).Error; err != nil {
			return err
		}
		result := tx.Model(&AgentPaymentAdjustment{}).Where(
			"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
			adjustment.ID,
			AgentPaymentAdjustmentStatusPendingParent,
			workerID,
			now,
			attempts,
		).Updates(map[string]any{
			"payment_reconciliation_id":      parent.ID,
			"order_version":                  orderVersion,
			"fee_reversal_amount":            feeReversal.StringFixed(6),
			"net_adjustment_amount":          netAdjustment.StringFixed(6),
			"fee_evidence_reference":         adjustment.FeeEvidenceReference,
			"cumulative_gross_adjustment":    newCumulativeGross.StringFixed(6),
			"cumulative_fee_reversal":        newCumulativeFee.StringFixed(6),
			"normalized_u_amount":            normalized.StringFixed(6),
			"cumulative_normalized_u_amount": newCumulativeNormalized.StringFixed(6),
			"status":                         AgentPaymentAdjustmentStatusOutboxReady,
			"source_sequence":                sourceSequence,
			"outbox_sequence":                sourceSequence,
			"next_attempt_at":                0,
			"locked_by":                      "",
			"locked_until":                   0,
			"last_error":                     "",
		})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAgentPaymentAdjustmentLeaseLost
		}
		return nil
	})
}

func MarkAgentPaymentAdjustmentRetry(id int64, workerID string, attempts int, cause string) error {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || attempts < 1 {
		return errors.New("agent payment adjustment retry lease is invalid")
	}
	cause = strings.Join(strings.Fields(cause), " ")
	if len(cause) > 512 {
		cause = cause[:512]
	}
	now := common.GetTimestamp()
	delay := agentPaymentReconciliationRetryDelay(attempts)
	result := DB.Model(&AgentPaymentAdjustment{}).Where(
		"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
		id,
		AgentPaymentAdjustmentStatusPendingParent,
		workerID,
		now,
		attempts,
	).Updates(map[string]any{
		"next_attempt_at": now + delay,
		"locked_by":       "",
		"locked_until":    0,
		"last_error":      cause,
	})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentAdjustmentLeaseLost
	}
	return nil
}

func markAgentPaymentAdjustmentConflictTx(tx *gorm.DB, adjustment *AgentPaymentAdjustment, now int64, reason string) error {
	if tx == nil || adjustment == nil {
		return errors.New("payment adjustment conflict target is invalid")
	}
	result := tx.Model(&AgentPaymentAdjustment{}).Where("id = ? AND status = ?", adjustment.ID, AgentPaymentAdjustmentStatusPendingParent).
		Updates(map[string]any{
			"status":          AgentPaymentAdjustmentStatusConflict,
			"next_attempt_at": 0,
			"locked_by":       "",
			"locked_until":    0,
			"last_error":      reason,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentAdjustmentLeaseLost
	}
	return nil
}

func agentPaymentAdjustmentIdentity(provider, providerReference string) string {
	digest := sha256.Sum256([]byte(provider + "\n" + providerReference))
	return "adj_" + hex.EncodeToString(digest[:])
}

func agentPaymentAdjustmentEventType(value string) bool {
	switch value {
	case AgentPaymentEventTypeRefunded, AgentPaymentEventTypeChargeback, AgentPaymentEventTypeCancelled:
		return true
	default:
		return false
	}
}
