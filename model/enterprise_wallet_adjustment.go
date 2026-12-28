package model

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const EnterpriseWalletAdjustmentOperationType = "ENTERPRISE_WALLET_LEDGER_ADJUSTMENT"

type EnterpriseFinancialAdjustmentDecisionFact struct {
	DecisionID, AdjustmentID, State, OperationType, OperationDigest, EnterpriseID, EnterpriseStatus string
	CreditUnitsDelta                                                                                int64
	AdjustmentType, ReasonCode, CaseID, SourceReference, EvidenceID                                 string
	DecisionVersion, StateVersion, ExpectedWalletRevision                                           int64
	RawQuotaRateNumeratorSnapshot, RawQuotaRateDenominatorSnapshot, QuotaConversionPolicyVersion    int64
	Currency, ConversionRoundingMode                                                                string
	MakerAccountReference, CheckerAccountReference, ExecutionStatus                                 string
}

type EnterpriseWalletAdjustmentCommand struct {
	ID, EnterpriseID, DecisionID, OperationDigest, AdjustmentType, RequestReasonCode, CaseID string
	MakerAccountReference, CheckerAccountReference, SourceReference, EvidenceID              string
	DecisionVersion, CreditUnitsDelta, ExpectedWalletRevision                                int64
	RawQuotaRateNumerator, RawQuotaRateDenominator, ConversionPolicyVersion                  int64
	Currency, ConversionRoundingMode                                                         string
	IdempotencyScope, RequestDigest, CallerAppID, RequestID                                  string
	Decision                                                                                 EnterpriseFinancialAdjustmentDecisionFact
}

type enterpriseAdjustmentTerminal struct {
	Status, Code string
	HTTPStatus   int
}

func ReplayEnterpriseWalletAdjustment(id, decisionID, idempotencyScope, requestDigest string) (*EnterpriseWalletAdjustment, bool, error) {
	if !validEnterpriseAdjustmentReference(id, 64) || !validEnterpriseAdjustmentReference(decisionID, 64) ||
		len(idempotencyScope) != 64 || len(requestDigest) != 64 {
		return nil, false, fmt.Errorf("invalid enterprise wallet adjustment replay lookup")
	}
	var result EnterpriseWalletAdjustment
	found := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, exists, err := findEnterpriseWalletAdjustmentByCoordinatesTx(tx, id, decisionID, idempotencyScope)
		if err != nil || !exists {
			return err
		}
		if existing.ID != id || existing.DecisionID != decisionID || existing.RequestDigest != requestDigest {
			return ErrEnterpriseConflict
		}
		if err := bindEnterpriseWalletAdjustmentHTTPClaimTx(tx, existing, idempotencyScope, requestDigest, common.GetTimestamp()); err != nil {
			return err
		}
		result, found = *existing, true
		return nil
	})
	return &result, found, err
}

func ApplyEnterpriseWalletAdjustment(command EnterpriseWalletAdjustmentCommand) (*EnterpriseWalletAdjustment, error) {
	if err := validateEnterpriseWalletAdjustmentCommand(command); err != nil {
		return nil, err
	}
	var result EnterpriseWalletAdjustment
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := findEnterpriseWalletAdjustmentTx(tx, command)
		if err != nil {
			return err
		}
		if found {
			if existing.ID != command.ID || existing.DecisionID != command.DecisionID || existing.RequestDigest != command.RequestDigest {
				return ErrEnterpriseConflict
			}
			if err := bindEnterpriseWalletAdjustmentHTTPClaimTx(tx, existing, command.IdempotencyScope, command.RequestDigest, common.GetTimestamp()); err != nil {
				return err
			}
			result = *existing
			return nil
		}

		now := common.GetTimestamp()
		result = newEnterpriseWalletAdjustmentReceipt(command, now)
		if terminal := validateEnterpriseAdjustmentDecision(command); terminal != nil {
			return persistEnterpriseAdjustmentTerminalTx(tx, &result, *terminal, 0, 0, now)
		}

		var wallet EnterpriseWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ?", command.EnterpriseID).First(&wallet).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				terminal := enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "ENTERPRISE_WALLET_NOT_FOUND", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, 0, 0, now)
			}
			return err
		}
		beforeRevision := wallet.Revision
		if !validEnterpriseWalletBuckets(wallet) {
			terminal := enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "LEDGER_INVARIANT_VIOLATION", HTTPStatus: http.StatusUnprocessableEntity}
			return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
		}
		if wallet.Revision != command.ExpectedWalletRevision {
			terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "WALLET_REVISION_CONFLICT", HTTPStatus: http.StatusConflict}
			return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
		}
		if wallet.Revision == math.MaxInt64 {
			terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "QUOTA_INT64_OVERFLOW", HTTPStatus: http.StatusUnprocessableEntity}
			return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
		}

		lotID := ""
		if command.CreditUnitsDelta > 0 {
			if command.AdjustmentType != "CREDIT_UNITS_GRANT" || command.Currency != EnterpriseCurrency ||
				command.RawQuotaRateNumerator != EnterpriseRawQuotaRateNumeratorSnapshot ||
				command.RawQuotaRateDenominator != EnterpriseRawQuotaRateDenominatorSnapshot ||
				command.ConversionRoundingMode != EnterpriseConversionRoundingMode || command.ConversionPolicyVersion != EnterpriseConversionPolicyVersion {
				terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "ADJUSTMENT_AMOUNT_INVALID", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
			}
			if _, err := enterpriseCumulativeRawQuota(command.CreditUnitsDelta, command.RawQuotaRateNumerator, command.RawQuotaRateDenominator); err != nil ||
				wallet.AvailableCreditUnits > math.MaxInt64-command.CreditUnitsDelta ||
				enterpriseWalletPositionWouldOverflow(wallet, command.CreditUnitsDelta) {
				terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "QUOTA_INT64_OVERFLOW", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
			}
			wallet.AvailableCreditUnits += command.CreditUnitsDelta
			lotID = newEnterpriseID("lot_")
			if err := tx.Create(&EnterpriseCreditLot{ID: lotID, EnterpriseID: command.EnterpriseID,
				SourceOrderID: "adjustment:" + command.ID, OriginalCreditUnits: command.CreditUnitsDelta,
				RemainingCreditUnits: command.CreditUnitsDelta, QuotaPerCreditUnitSnapshot: 0,
				QuotaConversionPolicyVersion: command.ConversionPolicyVersion, Currency: command.Currency,
				RawQuotaRateNumeratorSnapshot:   command.RawQuotaRateNumerator,
				RawQuotaRateDenominatorSnapshot: command.RawQuotaRateDenominator,
				ConversionRoundingMode:          command.ConversionRoundingMode, CreditedAt: now, Revision: 1}).Error; err != nil {
				return err
			}
		} else {
			if command.CreditUnitsDelta == math.MinInt64 || command.AdjustmentType != "CREDIT_UNITS_DEBIT" ||
				command.RawQuotaRateNumerator != 0 || command.RawQuotaRateDenominator != 0 || command.ConversionPolicyVersion != 0 ||
				command.Currency != "" || command.ConversionRoundingMode != "" {
				terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "ADJUSTMENT_AMOUNT_INVALID", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
			}
			debit := -command.CreditUnitsDelta
			if wallet.AvailableCreditUnits < debit {
				terminal := enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "ENTERPRISE_CREDIT_UNITS_INSUFFICIENT", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
			}
			var lots []EnterpriseCreditLot
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ? AND remaining_credit_units > 0", command.EnterpriseID).
				Order("credited_at ASC, id ASC").Find(&lots).Error; err != nil {
				return err
			}
			lotUnits := int64(0)
			for _, lot := range lots {
				if lot.RemainingCreditUnits < 0 || lot.RemainingCreditUnits > lot.OriginalCreditUnits ||
					lotUnits > math.MaxInt64-lot.RemainingCreditUnits {
					terminal := enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "LEDGER_INVARIANT_VIOLATION", HTTPStatus: http.StatusUnprocessableEntity}
					return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
				}
				lotUnits += lot.RemainingCreditUnits
			}
			if lotUnits < debit {
				terminal := enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "LEDGER_INVARIANT_VIOLATION", HTTPStatus: http.StatusUnprocessableEntity}
				return persistEnterpriseAdjustmentTerminalTx(tx, &result, terminal, beforeRevision, beforeRevision, now)
			}
			remaining := debit
			sequence := 0
			for index := range lots {
				if remaining == 0 {
					break
				}
				take := lots[index].RemainingCreditUnits
				if take > remaining {
					take = remaining
				}
				before := lots[index].RemainingCreditUnits
				state, stateErr := loadEnterpriseLotConversionStateTx(tx, &lots[index])
				if stateErr != nil {
					return stateErr
				}
				if state.NonConversionDebitedCNY > math.MaxInt64-take {
					return ErrEnterpriseInvariant
				}
				lots[index].RemainingCreditUnits -= take
				lots[index].Revision++
				state.NonConversionDebitedCNY += take
				if err := persistEnterpriseLotConversionStateTx(tx, &lots[index], state); err != nil {
					return err
				}
				remaining -= take
				if err := tx.Save(&lots[index]).Error; err != nil {
					return err
				}
				sequence++
				if err := tx.Create(&EnterpriseWalletAdjustmentLotAllocation{AdjustmentID: command.ID,
					CreditLotID: lots[index].ID, Sequence: sequence, TakenCreditUnits: take,
					RemainingUnitsBefore: before, RemainingUnitsAfter: lots[index].RemainingCreditUnits,
					NonConversionDebitedCNYBefore: state.NonConversionDebitedCNY - take,
					NonConversionDebitedCNYAfter:  state.NonConversionDebitedCNY}).Error; err != nil {
					return err
				}
			}
			if remaining != 0 {
				return ErrEnterpriseInvariant
			}
			wallet.AvailableCreditUnits -= debit
		}

		if !validEnterpriseWalletBuckets(wallet) {
			return ErrEnterpriseInvariant
		}
		wallet.Revision++
		wallet.UpdatedAt = now
		if err := tx.Save(&wallet).Error; err != nil {
			return err
		}
		transactionID := newEnterpriseID("ewt_")
		if err := tx.Create(&EnterpriseWalletTransaction{ID: transactionID, EnterpriseID: command.EnterpriseID,
			EventType: "MANUAL_ADJUSTMENT", CreditUnitsDelta: command.CreditUnitsDelta,
			AvailableAfter: wallet.AvailableCreditUnits, PendingOrdersAfter: wallet.PendingOrderCreditUnits,
			SourceType: "PLATFORM_ADJUSTMENT", SourceID: command.ID, WalletRevision: wallet.Revision, CreatedAt: now}).Error; err != nil {
			return err
		}
		result.Status = "SUCCEEDED"
		result.ResultHTTPStatus = http.StatusOK
		result.ResultReasonCode = ""
		result.WalletTransactionID = transactionID
		result.CreditLotID = lotID
		result.AvailableAfter = wallet.AvailableCreditUnits
		result.WalletRevision = wallet.Revision
		result.CommittedAt = now
		result.DecidedAt = 0
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := bindEnterpriseWalletAdjustmentHTTPClaimTx(tx, &result, command.IdempotencyScope, command.RequestDigest, now); err != nil {
			return err
		}
		if err := createEnterpriseAdjustmentAuditTx(tx, result, beforeRevision, wallet.Revision, now); err != nil {
			return err
		}
		data := map[string]any{
			"adjustment_id": result.ID, "decision_id": result.DecisionID, "decision_version": result.DecisionVersion,
			"operation_type": result.OperationType, "operation_digest": result.OperationDigest,
			"enterprise_id": result.EnterpriseID, "status": result.Status, "quota_schema_version": EnterpriseQuotaSchemaVersion,
			"currency": EnterpriseCurrency, "cny_amount_delta": fmt.Sprintf("%d", result.CreditUnitsDelta),
			"available_cny_amount_after": fmt.Sprintf("%d", result.AvailableAfter),
			"wallet_transaction_id":      result.WalletTransactionID, "wallet_revision": result.WalletRevision,
			"credit_lot_id": result.CreditLotID, "committed_at": time.Unix(now, 0).UTC().Format(time.RFC3339Nano),
		}
		return enqueueEnterpriseEventTx(tx, "enterprise.wallet-adjustment.completed.v2", "relay-wallet-adjustment-v2",
			"enterprise:"+result.EnterpriseID, data, "enterprise_service")
	})
	if err == nil {
		return &result, nil
	}
	if recovered, recoveryErr := recoverEnterpriseWalletAdjustment(command); recoveryErr == nil && recovered != nil {
		return recovered, nil
	} else if errors.Is(recoveryErr, ErrEnterpriseConflict) {
		return nil, ErrEnterpriseConflict
	}
	return nil, err
}

func validateEnterpriseWalletAdjustmentCommand(command EnterpriseWalletAdjustmentCommand) error {
	if !validEnterpriseAdjustmentReference(command.ID, 64) || !validEnterpriseAdjustmentReference(command.DecisionID, 64) ||
		!validEnterpriseAdjustmentReference(command.EnterpriseID, 64) || !validEnterpriseAdjustmentReference(command.CaseID, 64) ||
		!validEnterpriseAdjustmentReference(command.SourceReference, 256) || !validEnterpriseAdjustmentReference(command.EvidenceID, 128) ||
		!validEnterpriseAdjustmentReference(command.CallerAppID, 128) || !validEnterpriseAdjustmentReference(command.RequestID, 128) ||
		command.DecisionVersion <= 0 || command.ExpectedWalletRevision <= 0 || len(command.OperationDigest) != 64 ||
		len(command.IdempotencyScope) != 64 || len(command.RequestDigest) != 64 {
		return fmt.Errorf("invalid enterprise wallet adjustment command")
	}
	return nil
}

func validEnterpriseAdjustmentReference(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && strings.TrimSpace(value) == value && !strings.ContainsAny(value, "\r\n\x00")
}

func validateEnterpriseAdjustmentDecision(command EnterpriseWalletAdjustmentCommand) *enterpriseAdjustmentTerminal {
	fact := command.Decision
	immutableMatch := fact.DecisionID == command.DecisionID && fact.AdjustmentID == command.ID &&
		fact.DecisionVersion == command.DecisionVersion && fact.OperationType == EnterpriseWalletAdjustmentOperationType &&
		fact.OperationDigest == command.OperationDigest && fact.EnterpriseID == command.EnterpriseID &&
		fact.CreditUnitsDelta == command.CreditUnitsDelta && fact.AdjustmentType == command.AdjustmentType &&
		fact.ReasonCode == command.RequestReasonCode && fact.CaseID == command.CaseID &&
		fact.SourceReference == command.SourceReference && fact.EvidenceID == command.EvidenceID &&
		fact.ExpectedWalletRevision == command.ExpectedWalletRevision &&
		fact.Currency == command.Currency && fact.RawQuotaRateNumeratorSnapshot == command.RawQuotaRateNumerator &&
		fact.RawQuotaRateDenominatorSnapshot == command.RawQuotaRateDenominator && fact.ConversionRoundingMode == command.ConversionRoundingMode &&
		fact.QuotaConversionPolicyVersion == command.ConversionPolicyVersion &&
		fact.MakerAccountReference == command.MakerAccountReference &&
		fact.CheckerAccountReference == command.CheckerAccountReference &&
		fact.MakerAccountReference != fact.CheckerAccountReference
	if !immutableMatch || fact.StateVersion <= 0 {
		return &enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "DECISION_CONTRACT_MISMATCH", HTTPStatus: http.StatusConflict}
	}
	if fact.State != "EXECUTING" {
		return &enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "DECISION_NOT_EXECUTABLE", HTTPStatus: http.StatusConflict}
	}
	if fact.ExecutionStatus != "PROCESSING" {
		return &enterpriseAdjustmentTerminal{Status: "FAILED_FINAL", Code: "DECISION_CONTRACT_MISMATCH", HTTPStatus: http.StatusConflict}
	}
	if fact.EnterpriseStatus != "ACTIVE" {
		return &enterpriseAdjustmentTerminal{Status: "REJECTED", Code: "ENTERPRISE_NOT_ACTIVE", HTTPStatus: http.StatusConflict}
	}
	return nil
}

func newEnterpriseWalletAdjustmentReceipt(command EnterpriseWalletAdjustmentCommand, now int64) EnterpriseWalletAdjustment {
	return EnterpriseWalletAdjustment{
		ID: command.ID, EnterpriseID: command.EnterpriseID, DecisionID: command.DecisionID,
		DecisionVersion: command.DecisionVersion, DecisionStateVersion: command.Decision.StateVersion,
		OperationType: command.Decision.OperationType, OperationDigest: command.OperationDigest,
		MakerAccountReference: command.MakerAccountReference, CheckerAccountReference: command.CheckerAccountReference,
		CreditUnitsDelta: command.CreditUnitsDelta, AdjustmentType: command.AdjustmentType,
		RequestReasonCode: command.RequestReasonCode, CaseID: command.CaseID, SourceReference: command.SourceReference,
		EvidenceID: command.EvidenceID, ExpectedWalletRevision: command.ExpectedWalletRevision,
		Currency: command.Currency, RawQuotaRateNumeratorSnapshot: command.RawQuotaRateNumerator,
		RawQuotaRateDenominatorSnapshot: command.RawQuotaRateDenominator, ConversionRoundingMode: command.ConversionRoundingMode,
		QuotaPerCreditUnitSnapshot: 0, QuotaConversionPolicyVersion: command.ConversionPolicyVersion,
		IdempotencyScope: command.IdempotencyScope, RequestDigest: command.RequestDigest,
		CallerAppID: command.CallerAppID, RequestID: command.RequestID, CreatedAt: now,
	}
}

func persistEnterpriseAdjustmentTerminalTx(tx *gorm.DB, result *EnterpriseWalletAdjustment, terminal enterpriseAdjustmentTerminal,
	beforeRevision, afterRevision, now int64) error {
	result.Status = terminal.Status
	result.ResultReasonCode = terminal.Code
	result.ResultHTTPStatus = terminal.HTTPStatus
	result.WalletRevision = afterRevision
	result.DecidedAt = now
	if err := tx.Create(result).Error; err != nil {
		return err
	}
	if err := bindEnterpriseWalletAdjustmentHTTPClaimTx(tx, result, result.IdempotencyScope, result.RequestDigest, now); err != nil {
		return err
	}
	if err := createEnterpriseAdjustmentAuditTx(tx, *result, beforeRevision, afterRevision, now); err != nil {
		return err
	}
	data := map[string]any{
		"adjustment_id": result.ID, "decision_id": result.DecisionID, "decision_version": result.DecisionVersion,
		"operation_type": result.OperationType, "operation_digest": result.OperationDigest,
		"enterprise_id": result.EnterpriseID, "status": result.Status,
		"result_reason_code": result.ResultReasonCode, "wallet_revision": result.WalletRevision,
		"decided_at": time.Unix(now, 0).UTC().Format(time.RFC3339Nano),
	}
	return enqueueEnterpriseEventTx(tx, "enterprise.wallet-adjustment.result.v1", "relay-wallet-adjustment-v1",
		"enterprise:"+result.EnterpriseID, data, "enterprise_service")
}

func createEnterpriseAdjustmentAuditTx(tx *gorm.DB, result EnterpriseWalletAdjustment, beforeRevision, afterRevision, now int64) error {
	return tx.Create(&EnterpriseWalletAdjustmentAudit{ID: newEnterpriseID("ewa_"), AdjustmentID: result.ID,
		DecisionID: result.DecisionID, CallerAppID: result.CallerAppID, RequestID: result.RequestID,
		Action: "enterprise.wallet-adjustment.execute", Result: result.Status, ResultReasonCode: result.ResultReasonCode,
		BeforeWalletRevision: beforeRevision, AfterWalletRevision: afterRevision, CreatedAt: now}).Error
}

func findEnterpriseWalletAdjustmentTx(tx *gorm.DB, command EnterpriseWalletAdjustmentCommand) (*EnterpriseWalletAdjustment, bool, error) {
	return findEnterpriseWalletAdjustmentByCoordinatesTx(tx, command.ID, command.DecisionID, command.IdempotencyScope)
}

func findEnterpriseWalletAdjustmentByCoordinatesTx(tx *gorm.DB, id, decisionID, idempotencyScope string) (*EnterpriseWalletAdjustment, bool, error) {
	var rows []EnterpriseWalletAdjustment
	if err := tx.Where("id = ? OR decision_id = ? OR idempotency_scope = ?", id, decisionID, idempotencyScope).
		Limit(2).Find(&rows).Error; err != nil {
		return nil, false, err
	}
	unique := make(map[string]EnterpriseWalletAdjustment, len(rows)+1)
	for _, row := range rows {
		unique[row.ID] = row
	}
	var claim EnterpriseWalletAdjustmentHTTPClaim
	if err := tx.Where("idempotency_scope = ?", idempotencyScope).First(&claim).Error; err == nil {
		var claimed EnterpriseWalletAdjustment
		if err := tx.Where("id = ?", claim.AdjustmentID).First(&claimed).Error; err != nil {
			return nil, false, fmt.Errorf("%w: wallet adjustment HTTP claim has no receipt", ErrEnterpriseInvariant)
		}
		if claim.DecisionID != claimed.DecisionID || claim.RequestDigest != claimed.RequestDigest {
			return nil, false, fmt.Errorf("%w: wallet adjustment HTTP claim conflicts with its receipt", ErrEnterpriseInvariant)
		}
		unique[claimed.ID] = claimed
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}
	if len(unique) == 0 {
		return nil, false, nil
	}
	if len(unique) != 1 {
		return nil, false, ErrEnterpriseConflict
	}
	for _, row := range unique {
		result := row
		return &result, true, nil
	}
	return nil, false, nil
}

func bindEnterpriseWalletAdjustmentHTTPClaimTx(tx *gorm.DB, receipt *EnterpriseWalletAdjustment,
	idempotencyScope, requestDigest string, now int64) error {
	claim := EnterpriseWalletAdjustmentHTTPClaim{IdempotencyScope: idempotencyScope, AdjustmentID: receipt.ID,
		DecisionID: receipt.DecisionID, RequestDigest: requestDigest, CreatedAt: now}
	created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim)
	if created.Error != nil {
		return created.Error
	}
	var existing EnterpriseWalletAdjustmentHTTPClaim
	if err := tx.Where("idempotency_scope = ?", idempotencyScope).First(&existing).Error; err != nil {
		return err
	}
	if existing.AdjustmentID != receipt.ID || existing.DecisionID != receipt.DecisionID ||
		existing.RequestDigest != requestDigest {
		return ErrEnterpriseConflict
	}
	return nil
}

func recoverEnterpriseWalletAdjustment(command EnterpriseWalletAdjustmentCommand) (*EnterpriseWalletAdjustment, error) {
	for attempt := 0; attempt < 20; attempt++ {
		result, found, err := ReplayEnterpriseWalletAdjustment(command.ID, command.DecisionID, command.IdempotencyScope, command.RequestDigest)
		if err == nil && found {
			return result, nil
		}
		if errors.Is(err, ErrEnterpriseConflict) {
			return nil, err
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil, gorm.ErrRecordNotFound
}

func GetEnterpriseWalletAdjustment(id string) (*EnterpriseWalletAdjustment, error) {
	var result EnterpriseWalletAdjustment
	err := DB.Where("id = ?", id).First(&result).Error
	return &result, err
}

func validEnterpriseWalletBuckets(wallet EnterpriseWallet) bool {
	if wallet.AvailableCreditUnits < 0 || wallet.PendingOrderCreditUnits < 0 || wallet.FrozenCreditUnits < 0 || wallet.Revision <= 0 {
		return false
	}
	if wallet.AvailableCreditUnits > math.MaxInt64-wallet.PendingOrderCreditUnits {
		return false
	}
	partial := wallet.AvailableCreditUnits + wallet.PendingOrderCreditUnits
	return partial <= math.MaxInt64-wallet.FrozenCreditUnits
}

func enterpriseWalletPositionWouldOverflow(wallet EnterpriseWallet, delta int64) bool {
	if delta < 0 || !validEnterpriseWalletBuckets(wallet) || wallet.AvailableCreditUnits > math.MaxInt64-delta {
		return true
	}
	available := wallet.AvailableCreditUnits + delta
	if available > math.MaxInt64-wallet.PendingOrderCreditUnits {
		return true
	}
	return available+wallet.PendingOrderCreditUnits > math.MaxInt64-wallet.FrozenCreditUnits
}

func migrateEnterpriseWalletAdjustmentReceipts() error {
	if DB == nil || !DB.Migrator().HasTable(&EnterpriseWalletAdjustment{}) {
		return nil
	}
	for _, column := range []string{"DecisionStateVersion", "OperationType", "MakerAccountReference",
		"CheckerAccountReference", "ResultReasonCode", "SourceReference", "EvidenceID",
		"QuotaPerCreditUnitSnapshot", "QuotaConversionPolicyVersion", "ResultHTTPStatus",
		"CallerAppID", "RequestID", "DecidedAt", "CreatedAt"} {
		if !DB.Migrator().HasColumn(&EnterpriseWalletAdjustment{}, column) {
			return fmt.Errorf("enterprise wallet adjustment migration is missing column %s", column)
		}
	}
	for _, index := range []string{"ux_enterprise_wallet_adjustment_decision", "ux_enterprise_wallet_adjustment_http"} {
		if !DB.Migrator().HasIndex(&EnterpriseWalletAdjustment{}, index) {
			return fmt.Errorf("enterprise wallet adjustment migration is missing unique index %s", index)
		}
	}
	if !DB.Migrator().HasTable(&EnterpriseWalletAdjustmentHTTPClaim{}) ||
		!DB.Migrator().HasTable(&EnterpriseWalletAdjustmentLotAllocation{}) ||
		!DB.Migrator().HasTable(&EnterpriseWalletAdjustmentAudit{}) {
		return fmt.Errorf("enterprise wallet adjustment migration is missing HTTP claim, allocation, or audit tables")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("status = ? AND result_http_status = 0", "SUCCEEDED").
			Update("result_http_status", http.StatusOK).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("operation_type = '' OR operation_type IS NULL").
			Update("operation_type", EnterpriseWalletAdjustmentOperationType).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("decision_state_version = 0").
			Update("decision_state_version", gorm.Expr("decision_version")).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("created_at = 0 AND committed_at > 0").
			Update("created_at", gorm.Expr("committed_at")).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("status <> ? AND decided_at = 0 AND committed_at > 0", "SUCCEEDED").
			Update("decided_at", gorm.Expr("committed_at")).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseWalletAdjustment{}).Where("status <> ? AND committed_at <> 0", "SUCCEEDED").
			Update("committed_at", 0).Error; err != nil {
			return err
		}
		var receipts []EnterpriseWalletAdjustment
		if err := tx.Find(&receipts).Error; err != nil {
			return err
		}
		for index := range receipts {
			if err := bindEnterpriseWalletAdjustmentHTTPClaimTx(tx, &receipts[index], receipts[index].IdempotencyScope,
				receipts[index].RequestDigest, receipts[index].CreatedAt); err != nil {
				return fmt.Errorf("backfill wallet adjustment HTTP claim %s: %w", receipts[index].ID, err)
			}
		}
		var claims []EnterpriseWalletAdjustmentHTTPClaim
		if err := tx.Find(&claims).Error; err != nil {
			return err
		}
		for _, claim := range claims {
			var receipt EnterpriseWalletAdjustment
			if err := tx.Where("id = ?", claim.AdjustmentID).First(&receipt).Error; err != nil {
				return fmt.Errorf("wallet adjustment HTTP claim %s has no receipt", claim.IdempotencyScope)
			}
			if claim.DecisionID != receipt.DecisionID || claim.RequestDigest != receipt.RequestDigest {
				return fmt.Errorf("wallet adjustment HTTP claim %s conflicts with its receipt", claim.IdempotencyScope)
			}
		}
		var invalid int64
		if err := tx.Model(&EnterpriseWalletAdjustment{}).
			Where(`status NOT IN ? OR result_http_status = 0 OR
(status = ? AND (result_reason_code <> '' OR committed_at <= 0 OR decided_at <> 0 OR result_http_status <> ?)) OR
(status IN ? AND (result_reason_code = '' OR committed_at <> 0 OR decided_at <= 0 OR result_http_status NOT IN ?))`,
				[]string{"SUCCEEDED", "REJECTED", "FAILED_FINAL"}, "SUCCEEDED", http.StatusOK,
				[]string{"REJECTED", "FAILED_FINAL"}, []int{http.StatusConflict, http.StatusUnprocessableEntity}).Count(&invalid).Error; err != nil {
			return err
		}
		if invalid != 0 {
			return fmt.Errorf("enterprise wallet adjustment migration found %d invalid terminal receipts", invalid)
		}
		return nil
	})
}
