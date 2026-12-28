package model

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrAgentPaymentCorrectionNotReady = errors.New("agent payment correction is not ready")

func agentPaymentCorrectionEventID(requestID string) string {
	digest := sha256.Sum256([]byte("agent-payment-period-correction-v2\n" + requestID))
	return "rel-pcorrected-" + hex.EncodeToString(digest[:20])
}

func ClaimAgentPaymentCorrections(
	workerID string,
	limit int,
	leaseDuration time.Duration,
) ([]*AgentPaymentCorrectionRequest, error) {
	return claimAgentPaymentCorrectionsAt(workerID, limit, leaseDuration, time.Now().UTC())
}

func claimAgentPaymentCorrectionsAt(
	workerID string,
	limit int,
	leaseDuration time.Duration,
	current time.Time,
) ([]*AgentPaymentCorrectionRequest, error) {
	workerID = strings.TrimSpace(workerID)
	if workerID == "" || len(workerID) > 128 || leaseDuration < 5*time.Second || leaseDuration > 10*time.Minute {
		return nil, errors.New("agent payment correction lease is invalid")
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 20 {
		limit = 20
	}
	now := current.UTC().Unix()
	statuses := []string{
		AgentPaymentCorrectionStatusPending,
		AgentPaymentCorrectionStatusFailed,
		AgentPaymentCorrectionStatusBlockedPolicy,
	}
	var ids []int64
	if err := DB.Model(&AgentPaymentCorrectionRequest{}).
		Where("published_at = 0 AND manifest_id = 0 AND status IN ? AND next_attempt_at <= ? AND locked_until <= ?", statuses, now, now).
		Order("id asc").Limit(limit*3).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	lockUntil := now + int64((leaseDuration+time.Second-1)/time.Second)
	claimed := make([]*AgentPaymentCorrectionRequest, 0, limit)
	for _, id := range ids {
		result := DB.Model(&AgentPaymentCorrectionRequest{}).
			Where("id = ? AND published_at = 0 AND manifest_id = 0 AND status IN ? AND next_attempt_at <= ? AND locked_until <= ?", id, statuses, now, now).
			Updates(map[string]any{
				"attempts": gorm.Expr("attempts + 1"), "locked_by": workerID, "locked_until": lockUntil,
			})
		if result.Error != nil {
			return nil, result.Error
		}
		if result.RowsAffected == 0 {
			continue
		}
		var request AgentPaymentCorrectionRequest
		if err := DB.Where("id = ? AND locked_by = ? AND locked_until = ?", id, workerID, lockUntil).
			First(&request).Error; err != nil {
			return nil, err
		}
		claimed = append(claimed, &request)
		if len(claimed) == limit {
			break
		}
	}
	return claimed, nil
}

func releaseAgentPaymentCorrectionTx(
	tx *gorm.DB,
	request *AgentPaymentCorrectionRequest,
	cause error,
	now int64,
) error {
	message := "waiting for immutable correction prerequisites"
	if cause != nil {
		message = strings.Join(strings.Fields(cause.Error()), " ")
	}
	if len(message) > 512 {
		message = message[:512]
	}
	result := tx.Model(&AgentPaymentCorrectionRequest{}).
		Where("id = ? AND locked_by = ? AND locked_until > ? AND attempts = ?", request.ID, request.LockedBy, now, request.Attempts).
		Updates(map[string]any{
			"next_attempt_at": now + agentPaymentCorrectionRetrySeconds,
			"locked_by":       "", "locked_until": 0, "last_error": message,
		})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAgentPaymentPeriodLeaseLost
	}
	return nil
}

func ensureAgentPaymentSignedEffectOutboxesTx(
	tx *gorm.DB,
	period string,
	now int64,
) (bool, error) {
	var adjustments []AgentPaymentSignedAdjustment
	if err := tx.Where("business_period = ? AND active = ?", period, true).
		Order("global_payment_id asc, order_version asc, id asc").Find(&adjustments).Error; err != nil {
		return false, err
	}
	allDelivered := true
	for index := range adjustments {
		adjustment := &adjustments[index]
		eventType, err := agentPaymentSignedEffectEventType(adjustment)
		if err != nil || adjustment.BusinessPeriod != period || adjustment.EvidenceClaimID <= 0 ||
			!validFeeEvidenceReference(adjustment.PaymentProvider, adjustment.FeeEvidenceReference) {
			return false, ErrAgentPaymentPeriodConflict
		}
		adjustedAt, err := time.Parse(time.RFC3339Nano, adjustment.AdjustedAt)
		if err != nil || adjustedAt.Location() != time.UTC || utcMicrosecondText(adjustedAt) != adjustment.AdjustedAt {
			return false, ErrAgentPaymentPeriodConflict
		}
		eventID := agentPaymentSignedEffectEventID(adjustment.AdjustmentID)
		var mapping AgentPaymentSourceSequence
		lookup := tx.Where("event_id = ?", eventID).First(&mapping).Error
		if errors.Is(lookup, gorm.ErrRecordNotFound) {
			var reservation AgentPaymentPeriodCloseReservation
			reservationLookup := tx.Where("period = ?", period).First(&reservation).Error
			var sequence int64
			if reservationLookup == nil {
				sequence, err = allocateAgentPaymentSourceSequenceTx(tx, eventID, eventType, now)
			} else if errors.Is(reservationLookup, gorm.ErrRecordNotFound) {
				sequence, err = allocateAgentPaymentSourceSequenceForEventTx(tx, eventID, eventType, adjustedAt, now)
			} else {
				return false, reservationLookup
			}
			if err != nil {
				return false, err
			}
			mapping = AgentPaymentSourceSequence{ID: sequence, EventID: eventID, EventType: eventType}
		} else if lookup != nil {
			return false, lookup
		}
		if mapping.ID <= 0 || mapping.EventType != eventType {
			return false, ErrAgentPaymentPeriodConflict
		}
		canonical, _, err := agentPaymentSignedEffectCanonical(adjustment, 0)
		if err != nil {
			return false, err
		}
		envelope := agentManifestEventEnvelope{
			EventID: eventID, EventType: eventType, EventVersion: 1,
			Source: AgentPaymentEventSource, SourceSequence: mapping.ID,
			OccurredAt: adjustment.AdjustedAt, Data: json.RawMessage(canonical),
		}
		payload, err := common.Marshal(envelope)
		if err != nil {
			return false, err
		}
		var outbox AgentEventOutbox
		outboxLookup := tx.Where("source_sequence = ?", mapping.ID).First(&outbox).Error
		if errors.Is(outboxLookup, gorm.ErrRecordNotFound) {
			outbox = AgentEventOutbox{
				SourceSequence: mapping.ID, EventID: eventID, EventType: eventType,
				EventVersion: 1, Source: AgentPaymentEventSource,
				SourceOrderID: adjustment.SourceOrderID, OrderVersion: adjustment.OrderVersion,
				OccurredAt: adjustment.AdjustedAt, Payload: string(payload),
				Status: AgentEventOutboxStatusPending, AvailableAt: now, CreatedAt: now,
			}
			if err := tx.Create(&outbox).Error; err != nil {
				return false, err
			}
		} else if outboxLookup != nil {
			return false, outboxLookup
		}
		if outbox.EventID != eventID || outbox.EventType != eventType || outbox.EventVersion != 1 ||
			outbox.Source != AgentPaymentEventSource || outbox.SourceSequence != mapping.ID ||
			outbox.SourceOrderID != adjustment.SourceOrderID || outbox.OrderVersion != adjustment.OrderVersion ||
			outbox.OccurredAt != adjustment.AdjustedAt || outbox.Payload != string(payload) {
			return false, ErrAgentPaymentPeriodConflict
		}
		if outbox.Status != AgentEventOutboxStatusSent || outbox.DeliveredAt <= 0 ||
			outbox.LockedBy != "" || outbox.LockedUntil != 0 {
			allDelivered = false
		}
	}
	return allDelivered, nil
}

func validateAgentPaymentLatestGenerationTx(
	tx *gorm.DB,
	manifest *AgentPaymentPeriodManifest,
) (string, error) {
	if tx == nil || manifest == nil || manifest.ID <= 0 || manifest.PeriodClosedSourceSequence <= 0 ||
		manifest.Source != AgentPaymentEventSource || manifest.Kind != AgentPaymentManifestKind ||
		manifest.ManifestVersion != agentPaymentLegacyManifestVersion && manifest.ManifestVersion != agentPaymentManifestVersion {
		return "", ErrAgentPaymentPeriodConflict
	}
	var rows []AgentPaymentPeriodManifestRow
	if err := tx.Where("manifest_id = ?", manifest.ID).Order("row_sequence asc").Find(&rows).Error; err != nil {
		return "", err
	}
	hasher := sha256.New()
	for index := range rows {
		row := &rows[index]
		if row.RowSequence != int64(index+1) || row.SnapshotID != manifest.SnapshotID ||
			row.CanonicalKey != agentManifestCanonicalKey(row.GlobalPaymentID, row.OrderVersion) {
			return "", ErrAgentPaymentPeriodConflict
		}
		digest := sha256.Sum256([]byte(row.CanonicalJSON))
		if row.RowSHA256 != hex.EncodeToString(digest[:]) {
			return "", ErrAgentPaymentPeriodConflict
		}
		_, _ = hasher.Write([]byte(row.CanonicalJSON))
		_, _ = hasher.Write([]byte{'\n'})
	}
	if manifest.CanonicalRowCount != int64(len(rows)) ||
		manifest.CanonicalRowsSHA256 != hex.EncodeToString(hasher.Sum(nil)) {
		return "", ErrAgentPaymentPeriodConflict
	}
	identitySHA, err := computeAgentManifestIdentitySHA256(manifest)
	if err != nil || manifest.IdentitySHA256 != "" && manifest.IdentitySHA256 != identitySHA {
		return "", ErrAgentPaymentPeriodConflict
	}
	outboxID := manifest.PeriodClosedOutboxID
	eventID := manifest.PeriodClosedEventID
	eventType := "period.closed"
	sourceSequence := manifest.PeriodClosedSourceSequence
	if manifest.ManifestVersion == agentPaymentManifestVersion {
		outboxID, eventID, sourceSequence = manifest.GenerationOutboxID, manifest.GenerationEventID, manifest.GenerationSourceSequence
		if manifest.Generation > 1 {
			eventType = "period.corrected"
		}
	}
	var outbox AgentEventOutbox
	if outboxID <= 0 || tx.Where("id = ?", outboxID).First(&outbox).Error != nil ||
		outbox.EventID != eventID || outbox.EventType != eventType || outbox.SourceSequence != sourceSequence ||
		outbox.Status != AgentEventOutboxStatusSent || outbox.DeliveredAt <= 0 ||
		outbox.LockedBy != "" || outbox.LockedUntil != 0 {
		return "", ErrAgentPaymentCorrectionNotReady
	}
	return identitySHA, nil
}

func buildAgentPaymentCorrectionRowsTx(
	tx *gorm.DB,
	latest *AgentPaymentPeriodManifest,
	generation int,
) ([]AgentPaymentPeriodManifestRow, string, error) {
	var signedStates []AgentPaymentSignedAdjustment
	if err := tx.Where("business_period = ?", latest.Period).Order("id asc").Find(&signedStates).Error; err != nil {
		return nil, "", err
	}
	active := make(map[string]bool, len(signedStates))
	for index := range signedStates {
		active[signedStates[index].AdjustmentID] = signedStates[index].Active
	}
	var previousRows []AgentPaymentPeriodManifestRow
	if err := tx.Where("manifest_id = ?", latest.ID).Order("row_sequence asc").Find(&previousRows).Error; err != nil {
		return nil, "", err
	}
	rows := make([]AgentPaymentPeriodManifestRow, 0, len(previousRows)+len(signedStates))
	seenAdjustments := make(map[string]struct{})
	for index := range previousRows {
		previous := &previousRows[index]
		canonical, include, err := agentManifestCanonicalForGeneration(previous, generation, active)
		if err != nil {
			return nil, "", err
		}
		if !include {
			continue
		}
		row := *previous
		row.ID, row.ManifestID, row.RowSequence = 0, 0, 0
		row.SnapshotID = ""
		row.CanonicalJSON = string(canonical)
		digest := sha256.Sum256(canonical)
		row.RowSHA256 = hex.EncodeToString(digest[:])
		rows = append(rows, row)
		if row.EventType != AgentPaymentEventTypeSucceeded && row.EventType != AgentPaymentEventTypeExcluded {
			var value agentPaymentSignedEffectCanonicalData
			if err := json.Unmarshal(canonical, &value); err != nil {
				return nil, "", err
			}
			seenAdjustments[value.AdjustmentID] = struct{}{}
		}
	}
	for index := range signedStates {
		adjustment := &signedStates[index]
		if !adjustment.Active {
			continue
		}
		if _, exists := seenAdjustments[adjustment.AdjustmentID]; exists {
			continue
		}
		eventType, err := agentPaymentSignedEffectEventType(adjustment)
		if err != nil {
			return nil, "", err
		}
		eventID := agentPaymentSignedEffectEventID(adjustment.AdjustmentID)
		var mapping AgentPaymentSourceSequence
		if err := tx.Where("event_id = ?", eventID).First(&mapping).Error; err != nil {
			return nil, "", err
		}
		outbox, inboxCanonical, err := agentManifestCanonicalOutboxDataTx(tx, mapping.ID, eventID, eventType)
		if err != nil {
			return nil, "", err
		}
		expectedInbox, _, err := agentPaymentSignedEffectCanonical(adjustment, 0)
		if err != nil || !bytes.Equal(inboxCanonical, expectedInbox) {
			return nil, "", ErrAgentPaymentPeriodConflict
		}
		canonical, _, err := agentPaymentSignedEffectCanonical(adjustment, generation)
		if err != nil {
			return nil, "", err
		}
		rows = append(rows, newAgentManifestRow(adjustment.GlobalPaymentID, adjustment.OrderVersion, outbox, canonical))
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
	hasher := sha256.New()
	for index := range rows {
		rows[index].RowSequence = int64(index + 1)
		if index > 0 && rows[index-1].CanonicalKey == rows[index].CanonicalKey {
			return nil, "", ErrAgentPaymentPeriodConflict
		}
		_, _ = hasher.Write([]byte(rows[index].CanonicalJSON))
		_, _ = hasher.Write([]byte{'\n'})
	}
	return rows, hex.EncodeToString(hasher.Sum(nil)), nil
}

func replayAgentPaymentManifestRows(
	rows []AgentPaymentPeriodManifestRow,
	generation int,
) ([]AgentPaymentManifestCurrencyTotal, agentManifestOrderCounts, int64, int64, string, error) {
	totals := make(map[string]*agentManifestAmountAccumulator)
	payments := make(map[string]*agentManifestReplayPayment)
	evidence := make([]agentManifestEvidenceDigestRow, 0, len(rows))
	var excludedCount int64
	var maximumEventSequence int64
	for index := range rows {
		row := &rows[index]
		if row.EventVersion != 1 || row.OrderVersion <= 0 || row.GlobalPaymentID == "" ||
			row.CanonicalKey != agentManifestCanonicalKey(row.GlobalPaymentID, row.OrderVersion) {
			return nil, agentManifestOrderCounts{}, 0, 0, "", ErrAgentPaymentPeriodConflict
		}
		if row.EventType == AgentPaymentEventTypeExcluded {
			if row.OutboxSequence != 0 {
				return nil, agentManifestOrderCounts{}, 0, 0, "", ErrAgentPaymentPeriodConflict
			}
		} else {
			if row.OutboxSequence <= 0 {
				return nil, agentManifestOrderCounts{}, 0, 0, "", ErrAgentPaymentPeriodConflict
			}
			if row.OutboxSequence > maximumEventSequence {
				maximumEventSequence = row.OutboxSequence
			}
		}
		var err error
		switch row.EventType {
		case AgentPaymentEventTypeSucceeded:
			err = replayAgentManifestSuccess(row, generation, payments, totals, &evidence)
		case AgentPaymentEventTypeExcluded:
			err = replayAgentManifestExclusion(row, generation, payments, totals, &evidence)
			if err == nil {
				excludedCount++
			}
		default:
			err = replayAgentManifestSignedEffect(row, generation, payments, totals, &evidence)
		}
		if err != nil {
			return nil, agentManifestOrderCounts{}, 0, 0, "", err
		}
	}
	counts := agentManifestOrderCounts{}
	for _, state := range payments {
		if state.Excluded {
			continue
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
			return nil, agentManifestOrderCounts{}, 0, 0, "", ErrAgentPaymentPeriodConflict
		}
	}
	for _, total := range totals {
		if total.Refund.IsNegative() || total.Chargeback.IsNegative() || total.Fee.IsNegative() {
			return nil, agentManifestOrderCounts{}, 0, 0, "", ErrAgentPaymentPeriodConflict
		}
	}
	evidenceDigest, err := agentManifestEvidenceDigest(evidence)
	if err != nil {
		return nil, agentManifestOrderCounts{}, 0, 0, "", err
	}
	return agentManifestCurrencyTotals(totals), counts, excludedCount, maximumEventSequence, evidenceDigest, nil
}

func replayAgentManifestSuccess(
	row *AgentPaymentPeriodManifestRow,
	generation int,
	payments map[string]*agentManifestReplayPayment,
	totals map[string]*agentManifestAmountAccumulator,
	evidence *[]agentManifestEvidenceDigestRow,
) error {
	var value agentPaymentSucceededSnapshotData
	if err := json.Unmarshal([]byte(row.CanonicalJSON), &value); err != nil ||
		value.SnapshotGeneration != generation || value.GlobalPaymentID != row.GlobalPaymentID ||
		value.OrderVersion != row.OrderVersion || value.Sequence != 1 || payments[row.GlobalPaymentID] != nil ||
		!value.CommissionEligible || !value.RankEligible || value.Currency == "" {
		return ErrAgentPaymentPeriodConflict
	}
	gross, grossErr := agentManifestFixed(value.GrossAmount, 6, false)
	paid, paidErr := agentManifestFixed(value.PaidAmount, 6, false)
	fee, feeErr := agentManifestFixed(value.ChannelFeeAmount, 6, false)
	net, netErr := agentManifestFixed(value.NetAmount, 6, false)
	normalized, normalizedErr := agentManifestFixed(value.NormalizedU, 6, false)
	normalizedNet, normalizedNetErr := agentManifestFixed(value.NormalizedNetUAmount, 6, false)
	fxRate, fxErr := agentManifestFixed(value.FxRate, 8, false)
	if grossErr != nil || paidErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil ||
		normalizedNetErr != nil || fxErr != nil || !gross.IsPositive() || !paid.Equal(gross) ||
		!gross.Sub(fee).Equal(net) || !net.IsPositive() || !normalized.Equal(normalizedNet) ||
		!fxRate.IsPositive() || !net.Div(fxRate).Round(6).Equal(normalized) ||
		!validFeeEvidenceReference(value.PaymentProvider, value.FeeEvidenceReference) {
		return ErrAgentPaymentPeriodConflict
	}
	payments[row.GlobalPaymentID] = &agentManifestReplayPayment{
		agentManifestPaymentState: agentManifestPaymentState{
			Gross: gross, Fee: fee, Net: net, Normalized: normalized,
		},
		Provider: value.PaymentProvider, Currency: value.Currency, FxRate: fxRate,
		LastOrderVersion: value.OrderVersion,
	}
	macc := agentManifestCurrencyAccumulator(totals, value.Currency)
	macc.SuccessfulGross, macc.Fee, macc.Net = macc.SuccessfulGross.Add(gross), macc.Fee.Add(fee), macc.Net.Add(net)
	*evidence = append(*evidence, agentManifestEvidenceDigestRow{
		Provider: value.PaymentProvider, FeeEvidenceReference: value.FeeEvidenceReference,
		EventID: row.EventID, EventType: row.EventType, GlobalPaymentID: row.GlobalPaymentID,
		OrderVersion: row.OrderVersion,
	})
	return nil
}

func replayAgentManifestSignedEffect(
	row *AgentPaymentPeriodManifestRow,
	generation int,
	payments map[string]*agentManifestReplayPayment,
	totals map[string]*agentManifestAmountAccumulator,
	evidence *[]agentManifestEvidenceDigestRow,
) error {
	var value agentPaymentSignedEffectCanonicalData
	if err := json.Unmarshal([]byte(row.CanonicalJSON), &value); err != nil ||
		value.SnapshotGeneration != generation || value.GlobalPaymentID != row.GlobalPaymentID ||
		value.OrderVersion != row.OrderVersion {
		return ErrAgentPaymentPeriodConflict
	}
	state := payments[row.GlobalPaymentID]
	if state == nil || state.Excluded || value.OrderVersion <= state.LastOrderVersion || value.Currency != state.Currency {
		return ErrAgentPaymentPeriodConflict
	}
	objectKey := "legacy:" + value.AdjustmentID
	if value.ProviderObjectType != "" || value.ProviderObjectID != "" {
		if !validProviderReference(value.ProviderObjectType) || !validProviderReference(value.ProviderObjectID) {
			return ErrAgentPaymentPeriodConflict
		}
		objectKey = value.ProviderObjectType + "\x00" + value.ProviderObjectID
	}
	if state.LastAdjustmentStateVersionByKey == nil {
		state.LastAdjustmentStateVersionByKey = make(map[string]int64)
	}
	if value.AdjustmentStateVersion <= state.LastAdjustmentStateVersionByKey[objectKey] {
		return ErrAgentPaymentPeriodConflict
	}
	gross, grossErr := agentManifestFixed(value.ProviderGrossEffect, 6, true)
	fee, feeErr := agentManifestFixed(value.ProviderFeeEffect, 6, true)
	net, netErr := agentManifestFixed(value.ProviderNetEffect, 6, true)
	normalized, normalizedErr := agentManifestFixed(value.NormalizedUEffect, 6, true)
	if grossErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil ||
		(gross.IsZero() && fee.IsZero() && net.IsZero()) || !gross.Sub(fee).Equal(net) ||
		!agentManifestSignedEventMatches(row.EventType, value.ProviderEffectCategory, gross) ||
		!net.Div(state.FxRate).Round(6).Equal(normalized) ||
		!validFeeEvidenceReference(state.Provider, value.FeeEvidenceReference) {
		return ErrAgentPaymentPeriodConflict
	}
	if value.ProviderEffectCategory == AgentProviderEffectRefund {
		state.Refund = state.Refund.Sub(gross)
	} else if value.ProviderEffectCategory == AgentProviderEffectChargeback {
		state.Chargeback = state.Chargeback.Sub(gross)
	}
	state.Fee = state.Fee.Add(fee)
	state.Net = state.Net.Add(net)
	state.Normalized = state.Normalized.Add(normalized)
	if state.Refund.IsNegative() || state.Chargeback.IsNegative() || state.Fee.IsNegative() ||
		state.Refund.Add(state.Chargeback).GreaterThan(state.Gross) ||
		!state.Gross.Sub(state.Refund).Sub(state.Chargeback).Sub(state.Fee).Equal(state.Net) {
		return ErrAgentPaymentPeriodConflict
	}
	state.LastOrderVersion = value.OrderVersion
	state.LastAdjustmentStateVersionByKey[objectKey] = value.AdjustmentStateVersion
	macc := agentManifestCurrencyAccumulator(totals, value.Currency)
	if value.ProviderEffectCategory == AgentProviderEffectRefund {
		macc.Refund = macc.Refund.Sub(gross)
	} else if value.ProviderEffectCategory == AgentProviderEffectChargeback {
		macc.Chargeback = macc.Chargeback.Sub(gross)
	}
	macc.Fee, macc.Net = macc.Fee.Add(fee), macc.Net.Add(net)
	*evidence = append(*evidence, agentManifestEvidenceDigestRow{
		Provider: state.Provider, FeeEvidenceReference: value.FeeEvidenceReference,
		EventID: row.EventID, EventType: row.EventType, GlobalPaymentID: row.GlobalPaymentID,
		OrderVersion: row.OrderVersion,
	})
	return nil
}

func replayAgentManifestExclusion(
	row *AgentPaymentPeriodManifestRow,
	generation int,
	payments map[string]*agentManifestReplayPayment,
	totals map[string]*agentManifestAmountAccumulator,
	evidence *[]agentManifestEvidenceDigestRow,
) error {
	var value agentPaymentExcludedCanonicalData
	if err := json.Unmarshal([]byte(row.CanonicalJSON), &value); err != nil ||
		value.SnapshotGeneration != generation || value.GlobalPaymentID != row.GlobalPaymentID ||
		value.OrderVersion != row.OrderVersion || payments[row.GlobalPaymentID] != nil ||
		!validAgentProviderStatementReference(value.PaymentProvider, value.ProviderStatementReference) {
		return ErrAgentPaymentPeriodConflict
	}
	gross, err := agentManifestFixed(value.GrossAmount, 6, false)
	if err != nil || !gross.IsPositive() {
		return ErrAgentPaymentPeriodConflict
	}
	payments[row.GlobalPaymentID] = &agentManifestReplayPayment{
		Excluded: true, LastOrderVersion: row.OrderVersion,
	}
	macc := agentManifestCurrencyAccumulator(totals, value.Currency)
	macc.ExcludedGross = macc.ExcludedGross.Add(gross)
	*evidence = append(*evidence, agentManifestEvidenceDigestRow{
		Provider: value.PaymentProvider, ProviderStatementReference: value.ProviderStatementReference,
		EventID: row.EventID, EventType: row.EventType, GlobalPaymentID: row.GlobalPaymentID,
		OrderVersion: row.OrderVersion,
	})
	return nil
}

func buildAgentPaymentPeriodCorrectionCandidateTx(
	tx *gorm.DB,
	latest *AgentPaymentPeriodManifest,
	request *AgentPaymentCorrectionRequest,
	generationSourceSequence int64,
	createdAt time.Time,
) (*agentPaymentManifestCandidate, error) {
	if tx == nil || latest == nil || request == nil || latest.ID <= 0 || request.Period != latest.Period ||
		generationSourceSequence <= latest.PeriodClosedSourceSequence ||
		request.Reason == "" || request.Reason == AgentPaymentInitialCorrectionReason ||
		!lowerHexSHA256Pattern.MatchString(request.EvidenceSHA256) || request.EvidenceSHA256 == AgentPaymentInitialChainAnchor {
		return nil, ErrAgentPaymentPeriodConflict
	}
	_, start, cutoff, err := agentPaymentPeriodBounds(latest.Period)
	if err != nil || latest.MonthStartAt != utcMicrosecondText(start) || latest.CutoffAt != utcMicrosecondText(cutoff) {
		return nil, ErrAgentPaymentPeriodConflict
	}
	createdAt = createdAt.UTC().Truncate(time.Microsecond)
	previousCreatedAt, err := time.Parse(time.RFC3339Nano, latest.GenerationCreatedAt)
	if latest.ManifestVersion == agentPaymentLegacyManifestVersion {
		previousCreatedAt, err = time.Parse(time.RFC3339Nano, latest.FinalizedAt)
	}
	if err != nil || createdAt.Before(cutoff) {
		return nil, ErrAgentPaymentPeriodConflict
	}
	if !createdAt.After(previousCreatedAt) {
		createdAt = previousCreatedAt.Add(time.Microsecond)
	}
	previousGeneration := latest.Generation
	if latest.ManifestVersion == agentPaymentLegacyManifestVersion {
		previousGeneration = 1
	}
	generation := previousGeneration + 1
	if generation < 2 {
		return nil, ErrAgentPaymentPeriodConflict
	}
	rows, rowsDigest, err := buildAgentPaymentCorrectionRowsTx(tx, latest, generation)
	if err != nil {
		return nil, err
	}
	totals, counts, excludedCount, replayMaximum, evidenceDigest, err := replayAgentPaymentManifestRows(rows, generation)
	if err != nil {
		return nil, err
	}
	totalsJSON, err := common.Marshal(totals)
	if err != nil {
		return nil, err
	}
	orderBarrier, err := agentAccountingSequenceValueTx(tx, agentPaymentOrderSequenceName, createdAt.Unix())
	if err != nil {
		return nil, err
	}
	if orderBarrier < latest.MaxOrderSequence {
		return nil, ErrAgentPaymentPeriodConflict
	}
	maximumEvent := replayMaximum
	if maximumEvent < latest.MaxEventSequence {
		maximumEvent = latest.MaxEventSequence
	}
	if maximumEvent >= generationSourceSequence {
		return nil, ErrAgentPaymentPeriodConflict
	}
	previousIdentity, err := computeAgentManifestIdentitySHA256(latest)
	if err != nil {
		return nil, err
	}
	manifest := AgentPaymentPeriodManifest{
		Source: AgentPaymentEventSource, Kind: AgentPaymentManifestKind, Period: latest.Period,
		ManifestVersion: agentPaymentManifestVersion, Generation: generation,
		SnapshotSemantics:  AgentPaymentFullSnapshotSemantics,
		PreviousSnapshotID: latest.SnapshotID, PreviousManifestIdentitySHA256: previousIdentity,
		CorrectionReason: request.Reason, CorrectionEvidenceSHA256: request.EvidenceSHA256,
		GenerationCreatedAt: utcMicrosecondText(createdAt), GenerationSourceSequence: generationSourceSequence,
		MonthStartAt: latest.MonthStartAt, CutoffAt: latest.CutoffAt,
		InputEventCount: latest.InputEventCount, InputEventsSHA256: latest.InputEventsSHA256,
		CanonicalRowCount: int64(len(rows)), CanonicalRowsSHA256: rowsDigest,
		MaxEventSequence: maximumEvent, MaxOrderSequence: orderBarrier,
		OutboxSequenceKind: latest.OutboxSequenceKind,
		MinOutboxSequence:  latest.MinOutboxSequence, OutboxEventCount: latest.OutboxEventCount,
		MaxOutboxSequence:    latest.MaxOutboxSequence,
		SuccessfulOrderCount: counts.Successful, PartialRefundOrderCount: counts.Partial,
		FullRefundOrderCount: counts.Full, ChargebackOrderCount: counts.Chargeback,
		ExcludedOrderCount: excludedCount, CurrencyTotalsJSON: string(totalsJSON),
		ProviderStatementsSHA256: evidenceDigest,
		FeeReconciliationStatus:  AgentPaymentManifestFeeStatus, PendingFeeReconciliationCount: 0,
		PeriodClosedEventID:        latest.PeriodClosedEventID,
		PeriodClosedOutboxID:       latest.PeriodClosedOutboxID,
		PeriodClosedOutboxSequence: latest.PeriodClosedOutboxSequence,
		PeriodClosedSourceSequence: latest.PeriodClosedSourceSequence,
		FinalizedAt:                latest.FinalizedAt, PublishedAt: utcMicrosecondText(createdAt), CreatedAt: createdAt.Unix(),
	}
	manifest.SnapshotID, err = computeAgentManifestSnapshotIdentity(&manifest)
	if err != nil {
		return nil, err
	}
	for index := range rows {
		rows[index].SnapshotID = manifest.SnapshotID
	}
	return &agentPaymentManifestCandidate{Manifest: manifest, Rows: rows}, nil
}

func PublishClaimedAgentPaymentCorrection(
	id int64,
	workerID string,
	attempts int,
) (*AgentPaymentPeriodManifest, error) {
	return publishClaimedAgentPaymentCorrectionAt(id, workerID, attempts, time.Now().UTC())
}

func publishClaimedAgentPaymentCorrectionAt(
	id int64,
	workerID string,
	attempts int,
	current time.Time,
) (*AgentPaymentPeriodManifest, error) {
	workerID = strings.TrimSpace(workerID)
	if id <= 0 || workerID == "" || len(workerID) > 128 || attempts < 1 {
		return nil, errors.New("agent payment correction lease is invalid")
	}
	current = current.UTC().Truncate(time.Microsecond)
	var published AgentPaymentPeriodManifest
	var blocker error
	err := DB.Transaction(func(tx *gorm.DB) error {
		now := current.Unix()
		var request AgentPaymentCorrectionRequest
		query := tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&request).Error; err != nil {
			return err
		}
		if request.ManifestID > 0 || request.PublishedAt > 0 {
			if request.ManifestID <= 0 || tx.Where("id = ?", request.ManifestID).First(&published).Error != nil {
				return ErrAgentPaymentPeriodConflict
			}
			return nil
		}
		if request.LockedBy != workerID || request.LockedUntil <= now || request.Attempts != attempts {
			return ErrAgentPaymentPeriodLeaseLost
		}
		allDelivered, err := ensureAgentPaymentSignedEffectOutboxesTx(tx, request.Period, now)
		if err != nil {
			return err
		}
		if !allDelivered {
			blocker = ErrAgentPaymentCorrectionNotReady
			return releaseAgentPaymentCorrectionTx(tx, &request, blocker, now)
		}
		var state AgentPaymentPeriodCloseState
		stateQuery := tx.Where("period = ?", request.Period)
		if tx.Dialector.Name() != "sqlite" {
			stateQuery = stateQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		stateLookup := stateQuery.First(&state).Error
		if errors.Is(stateLookup, gorm.ErrRecordNotFound) || state.Status == AgentPaymentPeriodStatusOpen {
			blocker = ErrAgentPaymentCorrectionNotReady
			return releaseAgentPaymentCorrectionTx(tx, &request, blocker, now)
		}
		if stateLookup != nil {
			return stateLookup
		}
		if state.Status != AgentPaymentPeriodStatusClosed || state.ManifestID <= 0 {
			return ErrAgentPaymentPeriodConflict
		}
		var latest AgentPaymentPeriodManifest
		latestQuery := tx.Where("period = ?", request.Period).
			Order("generation desc, manifest_version desc, id desc")
		if tx.Dialector.Name() != "sqlite" {
			latestQuery = latestQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := latestQuery.First(&latest).Error; err != nil {
			return err
		}
		if latest.ID != state.ManifestID {
			return ErrAgentPaymentPeriodConflict
		}
		if _, err := validateAgentPaymentLatestGenerationTx(tx, &latest); err != nil {
			if errors.Is(err, ErrAgentPaymentCorrectionNotReady) {
				blocker = err
				return releaseAgentPaymentCorrectionTx(tx, &request, blocker, now)
			}
			return err
		}
		eventID := agentPaymentCorrectionEventID(request.RequestID)
		generationSequence, err := allocateAgentPaymentSourceSequenceTx(tx, eventID, "period.corrected", now)
		if err != nil {
			return err
		}
		candidate, err := buildAgentPaymentPeriodCorrectionCandidateTx(
			tx, &latest, &request, generationSequence, current,
		)
		if err != nil {
			return err
		}
		manifest := candidate.Manifest
		manifest.GenerationEventID = eventID
		totals := json.RawMessage(manifest.CurrencyTotalsJSON)
		envelope := agentPeriodClosedEnvelope{
			EventID: eventID, EventType: "period.corrected", EventVersion: 1,
			Source: AgentPaymentEventSource, SourceSequence: generationSequence,
			OccurredAt: manifest.GenerationCreatedAt,
			Data: agentPeriodClosedEnvelopeData{
				Period: manifest.Period, ManifestVersion: manifest.ManifestVersion,
				Generation: manifest.Generation, SnapshotSemantics: manifest.SnapshotSemantics,
				PreviousSnapshotID:             manifest.PreviousSnapshotID,
				PreviousManifestIdentitySHA256: manifest.PreviousManifestIdentitySHA256,
				CorrectionReason:               manifest.CorrectionReason,
				CorrectionEvidenceSHA256:       manifest.CorrectionEvidenceSHA256,
				GenerationCreatedAt:            manifest.GenerationCreatedAt,
				GenerationSourceSequence:       manifest.GenerationSourceSequence,
				SnapshotID:                     manifest.SnapshotID, Kind: manifest.Kind,
				MonthStartAt:                  manifest.MonthStartAt,
				PeriodClosedSourceSequence:    manifest.PeriodClosedSourceSequence,
				MaxOrderSequence:              manifest.MaxOrderSequence,
				OutboxSequenceKind:            manifest.OutboxSequenceKind,
				MinOutboxSequence:             manifest.MinOutboxSequence,
				OutboxEventCount:              manifest.OutboxEventCount,
				MaxEventSequence:              manifest.MaxEventSequence,
				MaxOutboxSequence:             manifest.MaxOutboxSequence,
				CanonicalRowCount:             manifest.CanonicalRowCount,
				CanonicalRowsSHA256:           manifest.CanonicalRowsSHA256,
				InputEventCount:               manifest.InputEventCount,
				InputEventsSHA256:             manifest.InputEventsSHA256,
				CutoffAt:                      manifest.CutoffAt,
				SuccessfulOrderCount:          manifest.SuccessfulOrderCount,
				PartialRefundOrderCount:       manifest.PartialRefundOrderCount,
				FullRefundOrderCount:          manifest.FullRefundOrderCount,
				ChargebackOrderCount:          manifest.ChargebackOrderCount,
				ExcludedOrderCount:            manifest.ExcludedOrderCount,
				CurrencyTotals:                totals,
				ProviderStatementsSHA256:      manifest.ProviderStatementsSHA256,
				FeeReconciliationStatus:       manifest.FeeReconciliationStatus,
				PendingFeeReconciliationCount: manifest.PendingFeeReconciliationCount,
			},
		}
		payload, err := common.Marshal(envelope)
		if err != nil {
			return err
		}
		outbox := &AgentEventOutbox{
			SourceSequence: generationSequence, EventID: eventID, EventType: "period.corrected",
			EventVersion: 1, Source: AgentPaymentEventSource,
			SourceOrderID: "period:" + manifest.Period, OrderVersion: int64(manifest.Generation),
			OccurredAt: manifest.GenerationCreatedAt, Payload: string(payload),
			Status: AgentEventOutboxStatusPending, AvailableAt: now, CreatedAt: now,
		}
		if err := tx.Create(outbox).Error; err != nil {
			return err
		}
		manifest.GenerationOutboxID = outbox.ID
		manifest.GenerationOutboxSequence = generationSequence
		manifest.IdentitySHA256, err = computeAgentManifestIdentitySHA256(&manifest)
		if err != nil {
			return err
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
		stateResult := tx.Model(&AgentPaymentPeriodCloseState{}).
			Where("id = ? AND status = ? AND manifest_id = ?", state.ID, AgentPaymentPeriodStatusClosed, latest.ID).
			Update("manifest_id", manifest.ID)
		if stateResult.Error != nil || stateResult.RowsAffected != 1 {
			if stateResult.Error != nil {
				return stateResult.Error
			}
			return ErrAgentPaymentPeriodConflict
		}
		status := AgentPaymentCorrectionStatusPublished
		if request.PolicyStatus == AgentAdjustmentPolicyBlockedNegativeNet {
			status = AgentPaymentCorrectionStatusBlockedPolicy
		}
		requestResult := tx.Model(&AgentPaymentCorrectionRequest{}).
			Where("id = ? AND locked_by = ? AND locked_until > ? AND attempts = ?", request.ID, workerID, now, attempts).
			Updates(map[string]any{
				"status": status, "target_generation": manifest.Generation,
				"manifest_id": manifest.ID, "published_at": now,
				"next_attempt_at": 0, "locked_by": "", "locked_until": 0, "last_error": "",
			})
		if requestResult.Error != nil || requestResult.RowsAffected != 1 {
			if requestResult.Error != nil {
				return requestResult.Error
			}
			return ErrAgentPaymentPeriodLeaseLost
		}
		published = manifest
		return nil
	})
	if err != nil {
		return nil, err
	}
	if blocker != nil {
		return nil, blocker
	}
	return &published, nil
}
