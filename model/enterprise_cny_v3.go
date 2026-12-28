package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	EnterpriseCNYV3ReconciliationReady        = "READY"
	EnterpriseCNYV3ReconciliationApplied      = "APPLIED"
	EnterpriseCNYV3ReconciliationNoCorrection = "NO_CORRECTION"
	EnterpriseCNYV3ReconciliationManualReview = "MANUAL_REVIEW"
)

type EnterpriseCNYV3ReconciliationItem struct {
	CorrectionID      string `json:"correction_id"`
	TransferID        string `json:"transfer_id"`
	EnterpriseID      string `json:"enterprise_id"`
	AnswerAccountID   string `json:"answer_account_id"`
	UserID            int    `json:"user_id"`
	DebitedCNYAmount  int64  `json:"debited_cny_amount"`
	LegacyRawQuota    int64  `json:"legacy_raw_quota"`
	CorrectedRawQuota int64  `json:"corrected_raw_quota"`
	CorrectionRaw     int64  `json:"correction_raw"`
	Status            string `json:"status"`
	ReasonCode        string `json:"reason_code,omitempty"`
}

type EnterpriseCNYV3ReconciliationReport struct {
	Mode                string                              `json:"mode"`
	BatchStatus         string                              `json:"batch_status"`
	ApplyAllowed        bool                                `json:"apply_allowed"`
	GeneratedAt         int64                               `json:"generated_at"`
	LegacyLotCount      int                                 `json:"legacy_lot_count"`
	OverlayPendingCount int                                 `json:"overlay_pending_count"`
	Items               []EnterpriseCNYV3ReconciliationItem `json:"items"`
}

type enterpriseFXCorrectionPlan struct {
	Transfer      EnterpriseQuotaTransfer
	UserID        int
	CorrectedRaw  int64
	ExcessRaw     int64
	CorrectionID  string
	TransactionID string
	Status        string
	ReasonCode    string
	LotIDs        []string
}

type enterpriseLegacyLotReplay struct {
	Lot                     EnterpriseCreditLot
	ConsumedCNY             int64
	NonConversionDebitedCNY int64
	RawConverted            int64
	Blocked                 bool
	ExistingOverlay         *EnterpriseCreditLotConversionOverlay
}

func deterministicEnterpriseCorrectionID(prefix, transferID string) string {
	digest := sha256.Sum256([]byte("enterprise-cny-v3\x00" + prefix + "\x00" + transferID))
	return prefix + hex.EncodeToString(digest[:16])
}

// ReconcileEnterpriseCNYV3 is the only historical correction trigger. It is
// deliberately absent from startup migrations. A dry run is read-only. Apply
// rebuilds and validates the complete plan inside one transaction; any manual
// review or balance race causes zero writes for the whole batch.
func ReconcileEnterpriseCNYV3(apply bool) (*EnterpriseCNYV3ReconciliationReport, error) {
	if DB == nil || !DB.Migrator().HasTable(&EnterpriseQuotaTransfer{}) {
		return &EnterpriseCNYV3ReconciliationReport{Mode: reconciliationMode(apply), BatchStatus: "NOOP", ApplyAllowed: true,
			GeneratedAt: common.GetTimestamp(), Items: []EnterpriseCNYV3ReconciliationItem{}}, nil
	}
	report, _, _, err := buildEnterpriseCNYV3ReconciliationPlan(DB, false)
	if err != nil {
		return nil, err
	}
	report.Mode = reconciliationMode(apply)
	if !apply || !report.ApplyAllowed || report.BatchStatus == "NOOP" {
		return report, nil
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		transactionReport, plans, lots, err := buildEnterpriseCNYV3ReconciliationPlan(tx, true)
		if err != nil {
			return err
		}
		if !transactionReport.ApplyAllowed {
			return fmt.Errorf("enterprise CNY v3 reconciliation requires manual review")
		}
		return applyEnterpriseCNYV3ReconciliationTx(tx, plans, lots)
	}); err != nil {
		return report, err
	}
	appliedReport, _, _, err := buildEnterpriseCNYV3ReconciliationPlan(DB, false)
	if err != nil {
		return nil, err
	}
	appliedReport.Mode = reconciliationMode(true)
	appliedReport.BatchStatus = EnterpriseCNYV3ReconciliationApplied
	return appliedReport, nil
}

func reconciliationMode(apply bool) string {
	if apply {
		return "apply"
	}
	return "dry_run"
}

func buildEnterpriseCNYV3ReconciliationPlan(tx *gorm.DB, lockLegacyLots bool) (*EnterpriseCNYV3ReconciliationReport,
	[]enterpriseFXCorrectionPlan, map[string]*enterpriseLegacyLotReplay, error) {
	report := &EnterpriseCNYV3ReconciliationReport{Mode: "dry_run", BatchStatus: EnterpriseCNYV3ReconciliationReady,
		ApplyAllowed: true, GeneratedAt: common.GetTimestamp(), Items: []EnterpriseCNYV3ReconciliationItem{}}

	var legacyLots []EnterpriseCreditLot
	legacyLotsQuery := tx.Where("quota_conversion_policy_version < ?", EnterpriseConversionPolicyVersion).
		Order("credited_at ASC, id ASC")
	if lockLegacyLots {
		legacyLotsQuery = legacyLotsQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := legacyLotsQuery.Find(&legacyLots).Error; err != nil {
		return nil, nil, nil, err
	}
	lotReplay := make(map[string]*enterpriseLegacyLotReplay, len(legacyLots))
	for _, lot := range legacyLots {
		copy := lot
		lotReplay[lot.ID] = &enterpriseLegacyLotReplay{Lot: copy}
	}
	report.LegacyLotCount = len(legacyLots)

	var transfers []EnterpriseQuotaTransfer
	if err := tx.Where("status = ?", "SUCCEEDED").Order("committed_at ASC, id ASC").Find(&transfers).Error; err != nil {
		return nil, nil, nil, err
	}
	plans := make([]enterpriseFXCorrectionPlan, 0)
	for _, transfer := range transfers {
		var allocations []EnterpriseLotAllocation
		if err := tx.Where("transfer_id = ?", transfer.ID).Order("sequence ASC").Find(&allocations).Error; err != nil {
			return nil, nil, nil, err
		}
		if len(allocations) == 0 || int64(len(allocations)) != transfer.ConversionLotCount {
			return nil, nil, nil, fmt.Errorf("enterprise transfer %s has an incomplete allocation receipt", transfer.ID)
		}
		correctedRaw := int64(0)
		allocatedCNY := int64(0)
		lotIDs := make([]string, 0, len(allocations))
		for index, allocation := range allocations {
			if allocation.Sequence != index+1 || allocation.TakenCreditUnits <= 0 {
				return nil, nil, nil, fmt.Errorf("enterprise transfer %s has an invalid allocation sequence", transfer.ID)
			}
			if allocatedCNY > math.MaxInt64-allocation.TakenCreditUnits {
				return nil, nil, nil, fmt.Errorf("enterprise transfer %s allocation total overflows", transfer.ID)
			}
			allocatedCNY += allocation.TakenCreditUnits
			state := lotReplay[allocation.CreditLotID]
			if state == nil {
				var lot EnterpriseCreditLot
				if err := tx.Where("id = ?", allocation.CreditLotID).First(&lot).Error; err != nil {
					return nil, nil, nil, fmt.Errorf("enterprise transfer %s references a missing lot: %w", transfer.ID, err)
				}
				state = &enterpriseLegacyLotReplay{Lot: lot}
				lotReplay[lot.ID] = state
			}
			if state.ConsumedCNY > math.MaxInt64-allocation.TakenCreditUnits {
				return nil, nil, nil, fmt.Errorf("enterprise transfer %s CNY replay overflows", transfer.ID)
			}
			afterCNY := state.ConsumedCNY + allocation.TakenCreditUnits
			afterRaw, conversionErr := enterpriseCumulativeRawQuota(afterCNY,
				EnterpriseRawQuotaRateNumeratorSnapshot, EnterpriseRawQuotaRateDenominatorSnapshot)
			if conversionErr != nil || afterRaw < state.RawConverted {
				return nil, nil, nil, fmt.Errorf("enterprise transfer %s raw replay overflows", transfer.ID)
			}
			contribution := afterRaw - state.RawConverted
			if correctedRaw > math.MaxInt64-contribution {
				return nil, nil, nil, fmt.Errorf("enterprise transfer %s corrected total overflows", transfer.ID)
			}
			if transfer.QuotaSchemaVersion >= EnterpriseQuotaSchemaVersion {
				if allocation.Currency != EnterpriseCurrency ||
					allocation.RawQuotaRateNumeratorSnapshot != EnterpriseRawQuotaRateNumeratorSnapshot ||
					allocation.RawQuotaRateDenominatorSnapshot != EnterpriseRawQuotaRateDenominatorSnapshot ||
					allocation.ConsumedCNYBefore != state.ConsumedCNY || allocation.ConsumedCNYAfter != afterCNY ||
					allocation.RawConvertedBefore != state.RawConverted || allocation.RawConvertedAfter != afterRaw ||
					allocation.QuotaContribution != contribution {
					return nil, nil, nil, fmt.Errorf("v3 enterprise transfer %s does not match cumulative conversion state", transfer.ID)
				}
			}
			correctedRaw += contribution
			state.ConsumedCNY, state.RawConverted = afterCNY, afterRaw
			lotIDs = append(lotIDs, allocation.CreditLotID)
		}
		if allocatedCNY != transfer.CreditUnits {
			return nil, nil, nil, fmt.Errorf("enterprise transfer %s CNY allocation total mismatch", transfer.ID)
		}
		if transfer.QuotaSchemaVersion >= EnterpriseQuotaSchemaVersion {
			if transfer.Currency != EnterpriseCurrency ||
				transfer.RawQuotaRateNumeratorSnapshot != EnterpriseRawQuotaRateNumeratorSnapshot ||
				transfer.RawQuotaRateDenominatorSnapshot != EnterpriseRawQuotaRateDenominatorSnapshot ||
				transfer.ConversionRoundingMode != EnterpriseConversionRoundingMode ||
				transfer.ConvertedQuota != correctedRaw {
				return nil, nil, nil, fmt.Errorf("v3 enterprise transfer %s corrected total mismatch", transfer.ID)
			}
			continue
		}
		plan := enterpriseFXCorrectionPlan{Transfer: transfer, CorrectedRaw: correctedRaw,
			CorrectionID:  deterministicEnterpriseCorrectionID("efxc_", transfer.ID),
			TransactionID: deterministicEnterpriseCorrectionID("uqt_fxc_", transfer.ID), LotIDs: lotIDs}
		if transfer.ConvertedQuota < correctedRaw {
			plan.Status, plan.ReasonCode = EnterpriseCNYV3ReconciliationManualReview, "LEGACY_TRANSFER_UNDER_CREDITED"
			plans = append(plans, plan)
			continue
		}
		plan.ExcessRaw = transfer.ConvertedQuota - correctedRaw
		originalQuotaRow, originalQuotaRowValid, quotaRowErr := enterpriseLegacyTransferQuotaRow(tx, transfer)
		if quotaRowErr != nil {
			return nil, nil, nil, quotaRowErr
		}
		if !originalQuotaRowValid {
			plan.Status, plan.ReasonCode = EnterpriseCNYV3ReconciliationManualReview, "EMPLOYEE_QUOTA_ROW_AMBIGUOUS"
			plans = append(plans, plan)
			continue
		}
		plan.UserID = originalQuotaRow.UserId
		var existing EnterpriseFXCorrection
		existingErr := tx.Where("enterprise_transfer_id = ?", transfer.ID).First(&existing).Error
		if existingErr == nil {
			if existing.ID != plan.CorrectionID || existing.CorrectedConvertedRawQuota != correctedRaw ||
				existing.ExcessRawQuota != plan.ExcessRaw || existing.Status != EnterpriseCNYV3ReconciliationApplied {
				return nil, nil, nil, fmt.Errorf("enterprise FX correction for %s conflicts with replay", transfer.ID)
			}
			correctionRow, correctionRowValid, correctionRowErr := enterpriseAppliedCorrectionQuotaRow(tx, existing, plan.ExcessRaw)
			if correctionRowErr != nil {
				return nil, nil, nil, correctionRowErr
			}
			if !correctionRowValid || correctionRow.UserId != plan.UserID {
				return nil, nil, nil, fmt.Errorf("enterprise FX correction for %s has an invalid quota receipt", transfer.ID)
			}
			plan.Status = EnterpriseCNYV3ReconciliationApplied
			plans = append(plans, plan)
			continue
		}
		if !errors.Is(existingErr, gorm.ErrRecordNotFound) {
			return nil, nil, nil, existingErr
		}
		if plan.ExcessRaw == 0 {
			plan.Status = EnterpriseCNYV3ReconciliationNoCorrection
			plans = append(plans, plan)
			continue
		}
		if plan.ExcessRaw > int64(math.MaxInt) {
			plan.Status, plan.ReasonCode = EnterpriseCNYV3ReconciliationManualReview, "CORRECTION_EXCEEDS_RUNTIME_LIMIT"
			plans = append(plans, plan)
			continue
		}
		plan.Status = EnterpriseCNYV3ReconciliationReady
		plans = append(plans, plan)
	}

	if err := loadEnterpriseLegacyLotNonConversionDebits(tx, lotReplay); err != nil {
		return nil, nil, nil, err
	}
	if err := validateEnterpriseLegacyLotReplays(tx, lotReplay); err != nil {
		return nil, nil, nil, err
	}
	for _, replay := range lotReplay {
		if replay.Lot.QuotaConversionPolicyVersion < EnterpriseConversionPolicyVersion && replay.ExistingOverlay == nil {
			report.OverlayPendingCount++
		}
	}
	if err := markEnterpriseCorrectionBalanceReadiness(tx, plans); err != nil {
		return nil, nil, nil, err
	}
	for index := range plans {
		if plans[index].Status == EnterpriseCNYV3ReconciliationManualReview {
			report.ApplyAllowed = false
			for _, lotID := range plans[index].LotIDs {
				if lotReplay[lotID] != nil {
					lotReplay[lotID].Blocked = true
				}
			}
		}
		report.Items = append(report.Items, EnterpriseCNYV3ReconciliationItem{
			CorrectionID: plans[index].CorrectionID, TransferID: plans[index].Transfer.ID,
			EnterpriseID: plans[index].Transfer.EnterpriseID, AnswerAccountID: plans[index].Transfer.AnswerAccountID,
			UserID: plans[index].UserID, DebitedCNYAmount: plans[index].Transfer.CreditUnits,
			LegacyRawQuota: plans[index].Transfer.ConvertedQuota, CorrectedRawQuota: plans[index].CorrectedRaw,
			CorrectionRaw: -plans[index].ExcessRaw, Status: plans[index].Status, ReasonCode: plans[index].ReasonCode,
		})
	}
	if len(plans) == 0 && report.OverlayPendingCount == 0 {
		report.BatchStatus = "NOOP"
	} else if !report.ApplyAllowed {
		report.BatchStatus = EnterpriseCNYV3ReconciliationManualReview
	} else {
		allSettled := true
		for _, plan := range plans {
			if plan.Status == EnterpriseCNYV3ReconciliationReady {
				allSettled = false
				break
			}
		}
		if allSettled && report.OverlayPendingCount == 0 {
			report.BatchStatus = EnterpriseCNYV3ReconciliationApplied
		}
	}
	return report, plans, lotReplay, nil
}

func enterpriseLegacyTransferQuotaRow(tx *gorm.DB, transfer EnterpriseQuotaTransfer) (QuotaTransaction, bool, error) {
	var rows []QuotaTransaction
	if err := tx.Where("source_type = ? AND source_key = ?", "enterprise_transfer", transfer.ID).Limit(2).Find(&rows).Error; err != nil {
		return QuotaTransaction{}, false, err
	}
	if len(rows) != 1 || rows[0].UserId <= 0 || rows[0].AccountType != QuotaAccountPaid ||
		rows[0].EventType != QuotaEventCredit || int64(rows[0].QuotaDelta) != transfer.ConvertedQuota ||
		rows[0].EnterpriseTransferID == nil || *rows[0].EnterpriseTransferID != transfer.ID {
		return QuotaTransaction{}, false, nil
	}
	return rows[0], true, nil
}

func enterpriseAppliedCorrectionQuotaRow(tx *gorm.DB, correction EnterpriseFXCorrection, excessRaw int64) (QuotaTransaction, bool, error) {
	var rows []QuotaTransaction
	if err := tx.Where("transaction_id = ?", correction.EmployeeQuotaTransactionID).Limit(2).Find(&rows).Error; err != nil {
		return QuotaTransaction{}, false, err
	}
	if len(rows) != 1 || rows[0].UserId <= 0 || rows[0].AccountType != QuotaAccountPaid ||
		rows[0].EventType != QuotaEventDebit || int64(rows[0].QuotaDelta) != -excessRaw ||
		rows[0].EnterpriseFXCorrectionID == nil || *rows[0].EnterpriseFXCorrectionID != correction.ID {
		return QuotaTransaction{}, false, nil
	}
	return rows[0], true, nil
}

func loadEnterpriseLegacyLotNonConversionDebits(tx *gorm.DB, lotReplay map[string]*enterpriseLegacyLotReplay) error {
	for lotID, replay := range lotReplay {
		if replay.Lot.QuotaConversionPolicyVersion >= EnterpriseConversionPolicyVersion {
			continue
		}
		var allocations []EnterpriseWalletAdjustmentLotAllocation
		if err := tx.Table("enterprise_wallet_adjustment_lot_allocations AS allocation").
			Select("allocation.*").
			Joins("JOIN enterprise_wallet_adjustments AS adjustment ON adjustment.id = allocation.adjustment_id").
			Where("allocation.credit_lot_id = ?", lotID).
			Order("adjustment.committed_at ASC, allocation.sequence ASC, allocation.id ASC").
			Scan(&allocations).Error; err != nil {
			return err
		}
		seenAdjustments := make(map[string]EnterpriseWalletAdjustment)
		for _, allocation := range allocations {
			if allocation.TakenCreditUnits <= 0 || replay.NonConversionDebitedCNY > math.MaxInt64-allocation.TakenCreditUnits {
				return fmt.Errorf("legacy enterprise lot %s has an invalid financial-debit allocation", lotID)
			}
			adjustment, ok := seenAdjustments[allocation.AdjustmentID]
			if !ok {
				if err := tx.Where("id = ?", allocation.AdjustmentID).First(&adjustment).Error; err != nil {
					return err
				}
				seenAdjustments[allocation.AdjustmentID] = adjustment
			}
			if adjustment.Status != "SUCCEEDED" || adjustment.AdjustmentType != "CREDIT_UNITS_DEBIT" ||
				adjustment.CreditUnitsDelta >= 0 || allocation.RemainingUnitsBefore < allocation.TakenCreditUnits ||
				allocation.RemainingUnitsAfter != allocation.RemainingUnitsBefore-allocation.TakenCreditUnits {
				return fmt.Errorf("legacy enterprise lot %s has an invalid financial-debit receipt", lotID)
			}
			// The before/after audit columns were introduced with v3. A legacy row
			// has both values at zero; a populated pair must form an exact running
			// CNY delta and must agree with the reconstructed lot total.
			if allocation.NonConversionDebitedCNYBefore != 0 || allocation.NonConversionDebitedCNYAfter != 0 {
				if allocation.NonConversionDebitedCNYBefore != replay.NonConversionDebitedCNY ||
					allocation.NonConversionDebitedCNYAfter-allocation.NonConversionDebitedCNYBefore != allocation.TakenCreditUnits {
					return fmt.Errorf("legacy enterprise lot %s financial-debit CNY audit mismatch", lotID)
				}
			}
			replay.NonConversionDebitedCNY += allocation.TakenCreditUnits
		}
	}
	return nil
}

func validateEnterpriseLegacyLotReplays(tx *gorm.DB, lotReplay map[string]*enterpriseLegacyLotReplay) error {
	for lotID, replay := range lotReplay {
		if replay.Lot.QuotaConversionPolicyVersion >= EnterpriseConversionPolicyVersion {
			continue
		}
		if replay.ConsumedCNY > math.MaxInt64-replay.NonConversionDebitedCNY ||
			replay.ConsumedCNY+replay.NonConversionDebitedCNY > math.MaxInt64-replay.Lot.RemainingCreditUnits ||
			replay.ConsumedCNY+replay.NonConversionDebitedCNY+replay.Lot.RemainingCreditUnits != replay.Lot.OriginalCreditUnits {
			return fmt.Errorf("legacy enterprise lot %s CNY position cannot be reconciled", lotID)
		}
		var existing EnterpriseCreditLotConversionOverlay
		err := tx.Where("credit_lot_id = ?", lotID).First(&existing).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if existing.Currency != EnterpriseCurrency ||
			existing.SourceConversionPolicyVersion != replay.Lot.QuotaConversionPolicyVersion ||
			existing.EffectiveConversionPolicyVersion != EnterpriseConversionPolicyVersion ||
			existing.RawQuotaRateNumeratorSnapshot != EnterpriseRawQuotaRateNumeratorSnapshot ||
			existing.RawQuotaRateDenominatorSnapshot != EnterpriseRawQuotaRateDenominatorSnapshot ||
			existing.ConversionRoundingMode != EnterpriseConversionRoundingMode ||
			existing.CumulativeConsumedCNY != replay.ConsumedCNY ||
			existing.NonConversionDebitedCNY != replay.NonConversionDebitedCNY || existing.RawConvertedTotal != replay.RawConverted ||
			existing.Revision <= 0 {
			return fmt.Errorf("legacy enterprise lot %s overlay conflicts with replay", lotID)
		}
		copy := existing
		replay.ExistingOverlay = &copy
	}
	return nil
}

func markEnterpriseCorrectionBalanceReadiness(tx *gorm.DB, plans []enterpriseFXCorrectionPlan) error {
	type balance struct{ paid, total int64 }
	balances := make(map[int]*balance)
	userIDs := make([]int, 0)
	seen := make(map[int]struct{})
	for _, plan := range plans {
		if plan.Status == EnterpriseCNYV3ReconciliationReady {
			if _, ok := seen[plan.UserID]; !ok {
				seen[plan.UserID] = struct{}{}
				userIDs = append(userIDs, plan.UserID)
			}
		}
	}
	sort.Ints(userIDs)
	for _, userID := range userIDs {
		var user User
		if err := tx.Select("id", "paid_quota", "quota").Where("id = ?", userID).First(&user).Error; err == nil {
			balances[userID] = &balance{paid: int64(user.PaidQuota), total: int64(user.Quota)}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
	}
	for index := range plans {
		if plans[index].Status != EnterpriseCNYV3ReconciliationReady {
			continue
		}
		current := balances[plans[index].UserID]
		if current == nil {
			plans[index].Status, plans[index].ReasonCode = EnterpriseCNYV3ReconciliationManualReview, "EMPLOYEE_NOT_FOUND"
			continue
		}
		if current.paid < plans[index].ExcessRaw || current.total < plans[index].ExcessRaw {
			plans[index].Status, plans[index].ReasonCode = EnterpriseCNYV3ReconciliationManualReview, "EMPLOYEE_BALANCE_INSUFFICIENT"
			continue
		}
		current.paid -= plans[index].ExcessRaw
		current.total -= plans[index].ExcessRaw
	}
	return nil
}

func applyEnterpriseCNYV3ReconciliationTx(tx *gorm.DB, plans []enterpriseFXCorrectionPlan,
	lots map[string]*enterpriseLegacyLotReplay) error {
	now := common.GetTimestamp()
	for _, plan := range plans {
		if plan.Status != EnterpriseCNYV3ReconciliationReady {
			continue
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", plan.UserID).First(&user).Error; err != nil {
			return err
		}
		if int64(user.PaidQuota) < plan.ExcessRaw || int64(user.Quota) < plan.ExcessRaw {
			return fmt.Errorf("enterprise FX correction %s balance changed after dry run", plan.CorrectionID)
		}
		user.PaidQuota -= int(plan.ExcessRaw)
		user.Quota -= int(plan.ExcessRaw)
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]any{
			"paid_quota": user.PaidQuota, "quota": user.Quota,
		}).Error; err != nil {
			return err
		}
		quotaRow, err := appendQuotaTransactionWithIDTx(tx, &user, &plan.TransactionID, QuotaAccountPaid, QuotaEventDebit,
			-int(plan.ExcessRaw), "enterprise_fx_correction", plan.CorrectionID, 0, 0, 0, now)
		if err != nil {
			return err
		}
		if quotaRow.EnterpriseFXCorrectionID == nil || *quotaRow.EnterpriseFXCorrectionID != plan.CorrectionID {
			return fmt.Errorf("enterprise FX correction %s quota link mismatch", plan.CorrectionID)
		}
		row := EnterpriseFXCorrection{ID: plan.CorrectionID, EnterpriseTransferID: plan.Transfer.ID,
			EnterpriseID: plan.Transfer.EnterpriseID, AnswerAccountID: plan.Transfer.AnswerAccountID,
			LegacyQuotaSchemaVersion: plan.Transfer.QuotaSchemaVersion, LegacyConversionPolicyVersion: 1,
			CorrectedQuotaSchemaVersion:      EnterpriseQuotaSchemaVersion,
			CorrectedConversionPolicyVersion: EnterpriseConversionPolicyVersion,
			DebitedCNYAmount:                 plan.Transfer.CreditUnits, LegacyConvertedRawQuota: plan.Transfer.ConvertedQuota,
			CorrectedConvertedRawQuota: plan.CorrectedRaw, ExcessRawQuota: plan.ExcessRaw,
			EmployeeQuotaTransactionID: plan.TransactionID, Status: EnterpriseCNYV3ReconciliationApplied, CreatedAt: now}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		data := map[string]any{"correction_id": plan.CorrectionID, "original_transfer_id": plan.Transfer.ID,
			"quota_schema_version": EnterpriseQuotaSchemaVersion, "currency": EnterpriseCurrency,
			"debited_cny_amount":                  strconv.FormatInt(plan.Transfer.CreditUnits, 10),
			"legacy_converted_raw_quota":          strconv.FormatInt(plan.Transfer.ConvertedQuota, 10),
			"corrected_converted_raw_quota":       strconv.FormatInt(plan.CorrectedRaw, 10),
			"raw_quota_correction_delta":          strconv.FormatInt(-plan.ExcessRaw, 10),
			"raw_quota_rate_numerator_snapshot":   strconv.FormatInt(EnterpriseRawQuotaRateNumeratorSnapshot, 10),
			"raw_quota_rate_denominator_snapshot": strconv.FormatInt(EnterpriseRawQuotaRateDenominatorSnapshot, 10),
			"quota_conversion_policy_version":     EnterpriseConversionPolicyVersion,
			"employee_quota_transaction_id":       plan.TransactionID,
			"corrected_at":                        time.Unix(now, 0).UTC().Format(time.RFC3339)}
		if err := enqueueEnterpriseEventTx(tx, "enterprise.quota-transfer.fx-corrected.v1",
			"relay-enterprise-fx-correction-v1", "transfer:"+plan.Transfer.ID, data, "enterprise_service"); err != nil {
			return err
		}
	}
	lotIDs := make([]string, 0, len(lots))
	for lotID := range lots {
		lotIDs = append(lotIDs, lotID)
	}
	sort.Strings(lotIDs)
	for _, lotID := range lotIDs {
		replay := lots[lotID]
		if replay.Lot.QuotaConversionPolicyVersion >= EnterpriseConversionPolicyVersion || replay.Blocked || replay.ExistingOverlay != nil {
			continue
		}
		overlay := EnterpriseCreditLotConversionOverlay{CreditLotID: lotID,
			SourceConversionPolicyVersion:    replay.Lot.QuotaConversionPolicyVersion,
			EffectiveConversionPolicyVersion: EnterpriseConversionPolicyVersion, Currency: EnterpriseCurrency,
			RawQuotaRateNumeratorSnapshot:   EnterpriseRawQuotaRateNumeratorSnapshot,
			RawQuotaRateDenominatorSnapshot: EnterpriseRawQuotaRateDenominatorSnapshot,
			ConversionRoundingMode:          EnterpriseConversionRoundingMode, CumulativeConsumedCNY: replay.ConsumedCNY,
			NonConversionDebitedCNY: replay.NonConversionDebitedCNY, RawConvertedTotal: replay.RawConverted,
			Revision: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&overlay).Error; err != nil {
			return err
		}
	}
	return nil
}
