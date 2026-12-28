package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentPaymentEvidenceFactReconciliation        = "payment_reconciliation"
	AgentPaymentEvidenceFactAdjustment            = "payment_adjustment"
	AgentPaymentEvidenceFactAdjustmentState       = "payment_adjustment_state"
	AgentPaymentEvidenceFactStripeAdjustmentState = "stripe_adjustment_state"
	AgentPaymentEvidenceFactExclusion             = "payment_exclusion"

	agentPaymentEvidenceMigrationBatchSize = 200
)

var ErrAgentPaymentEvidenceConflict = errors.New("agent payment evidence is already claimed by another fact")

// AgentPaymentEvidenceClaim is the cross-table authority for provider evidence
// ownership. The provider/reference pair and the owning fact are both unique:
// one provider artifact can prove exactly one accounting fact, and one fact
// cannot be rebound to another artifact. EvidenceKeySHA256 keeps exact,
// case-sensitive uniqueness consistent even on case-insensitive MySQL schemas.
type AgentPaymentEvidenceClaim struct {
	ID                   int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	PaymentProvider      string `json:"payment_provider" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_payment_evidence,priority:1"`
	FeeEvidenceReference string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_payment_evidence,priority:2"`
	EvidenceKeySHA256    string `json:"evidence_key_sha256" gorm:"type:char(64);not null;uniqueIndex"`
	FactType             string `json:"fact_type" gorm:"type:varchar(32);not null;uniqueIndex:ux_agent_payment_evidence_fact,priority:1"`
	FactID               int64  `json:"fact_id" gorm:"not null;uniqueIndex:ux_agent_payment_evidence_fact,priority:2"`
	ClaimedAt            int64  `json:"claimed_at" gorm:"not null"`
}

func (AgentPaymentEvidenceClaim) TableName() string { return "agent_payment_evidence_claims" }

func agentPaymentEvidenceKey(provider, reference string) string {
	digest := sha256.Sum256([]byte(provider + "\x00" + reference))
	return hex.EncodeToString(digest[:])
}

func validAgentPaymentEvidenceFactType(value string) bool {
	switch value {
	case AgentPaymentEvidenceFactReconciliation, AgentPaymentEvidenceFactAdjustment,
		AgentPaymentEvidenceFactAdjustmentState, AgentPaymentEvidenceFactStripeAdjustmentState,
		AgentPaymentEvidenceFactExclusion:
		return true
	default:
		return false
	}
}

// claimAgentPaymentEvidenceTx must run in the same transaction as the owning
// accounting mutation. It is idempotent only for the exact same fact.
func claimAgentPaymentEvidenceTx(tx *gorm.DB, provider, reference, factType string, factID int64) error {
	if tx == nil {
		return errors.New("agent payment evidence transaction is required")
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	reference = strings.TrimSpace(reference)
	factType = strings.TrimSpace(factType)
	if factID <= 0 || !validAgentPaymentEvidenceFactType(factType) || !validFeeEvidenceReference(provider, reference) {
		return fmt.Errorf("%w: evidence claim identity is invalid", ErrAgentPaymentEvidenceConflict)
	}
	claim := &AgentPaymentEvidenceClaim{
		PaymentProvider: provider, FeeEvidenceReference: reference,
		EvidenceKeySHA256: agentPaymentEvidenceKey(provider, reference),
		FactType:          factType, FactID: factID, ClaimedAt: common.GetTimestamp(),
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(claim).Error; err != nil {
		return err
	}

	var stored AgentPaymentEvidenceClaim
	query := tx.Where("evidence_key_sha256 = ?", claim.EvidenceKeySHA256)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.First(&stored).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ErrAgentPaymentEvidenceConflict
		}
		return err
	}
	if stored.PaymentProvider != provider || stored.FeeEvidenceReference != reference ||
		stored.EvidenceKeySHA256 != claim.EvidenceKeySHA256 || stored.FactType != factType || stored.FactID != factID {
		return ErrAgentPaymentEvidenceConflict
	}
	return nil
}

// AfterCreate makes the currently sole exclusion persistence surface fail
// closed. Any future exclusion importer that uses GORM Create receives the same
// transaction and cannot persist an unclaimed exclusion.
func (exclusion *AgentPaymentExclusion) AfterCreate(tx *gorm.DB) error {
	if exclusion == nil {
		return ErrAgentPaymentEvidenceConflict
	}
	return claimAgentPaymentEvidenceTx(
		tx, exclusion.PaymentProvider, exclusion.FeeEvidenceReference,
		AgentPaymentEvidenceFactExclusion, exclusion.ID,
	)
}

// migrateAgentPaymentEvidenceClaims performs a bounded-memory, transactional
// backfill. Any invalid, duplicate, cross-table, rebound, or orphan claim aborts
// startup; existing evidence is never silently overwritten.
func migrateAgentPaymentEvidenceClaims() error {
	if DB == nil || !DB.Migrator().HasTable(&AgentPaymentEvidenceClaim{}) {
		return nil
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var expected int64
		if err := backfillAgentPaymentReconciliationEvidenceTx(tx, &expected); err != nil {
			return err
		}
		if err := backfillAgentPaymentAdjustmentEvidenceTx(tx, &expected); err != nil {
			return err
		}
		if err := backfillAgentPaymentSignedAdjustmentEvidenceTx(tx, &expected); err != nil {
			return err
		}
		if err := backfillAgentPaymentExclusionEvidenceTx(tx, &expected); err != nil {
			return err
		}
		var actual int64
		if err := tx.Model(&AgentPaymentEvidenceClaim{}).Count(&actual).Error; err != nil {
			return err
		}
		if actual != expected {
			return fmt.Errorf("%w: evidence claim backfill expected %d facts but found %d claims", ErrAgentPaymentEvidenceConflict, expected, actual)
		}
		return nil
	})
}

func backfillAgentPaymentSignedAdjustmentEvidenceTx(tx *gorm.DB, expected *int64) error {
	if !tx.Migrator().HasTable(&AgentPaymentSignedAdjustment{}) {
		return nil
	}
	var afterID int64
	for {
		var rows []AgentPaymentSignedAdjustment
		if err := tx.Where("id > ?", afterID).Order("id asc").
			Limit(agentPaymentEvidenceMigrationBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for index := range rows {
			row := &rows[index]
			afterID = row.ID
			if err := validateAgentPaymentSignedAdjustmentForEvidenceBackfill(row); err != nil {
				return err
			}
			factType := AgentPaymentEvidenceFactAdjustmentState
			if row.AuthoritySource == AgentAdjustmentAuthorityProviderAPI {
				factType = AgentPaymentEvidenceFactStripeAdjustmentState
			}
			if err := claimAgentPaymentEvidenceTx(
				tx, row.PaymentProvider, row.FeeEvidenceReference,
				factType, row.ID,
			); err != nil {
				return err
			}
			var claim AgentPaymentEvidenceClaim
			if err := tx.Where("evidence_key_sha256 = ?", agentPaymentEvidenceKey(row.PaymentProvider, row.FeeEvidenceReference)).
				First(&claim).Error; err != nil {
				return err
			}
			if claim.FactType != factType || claim.FactID != row.ID ||
				(row.EvidenceClaimID != 0 && row.EvidenceClaimID != claim.ID) {
				return ErrAgentPaymentEvidenceConflict
			}
			if row.EvidenceClaimID == 0 {
				update := tx.Model(&AgentPaymentSignedAdjustment{}).Where("id = ? AND evidence_claim_id = 0", row.ID).
					Update("evidence_claim_id", claim.ID)
				if update.Error != nil {
					return update.Error
				}
				if update.RowsAffected != 1 {
					return ErrAgentPaymentEvidenceConflict
				}
			}
			(*expected)++
		}
		if len(rows) < agentPaymentEvidenceMigrationBatchSize {
			return nil
		}
	}
}

func validateAgentPaymentSignedAdjustmentForEvidenceBackfill(row *AgentPaymentSignedAdjustment) error {
	if row == nil || row.ID <= 0 ||
		row.PaymentReconciliationID <= 0 || row.OrderVersion <= 1 || row.AdjustmentStateVersion <= 0 ||
		row.PaymentProvider != strings.ToLower(strings.TrimSpace(row.PaymentProvider)) ||
		!validProviderReference(row.ProviderAccountScope) ||
		!validAgentSettlementSourceOrderID(row.SourceOrderID) ||
		!validProviderReference(row.ProviderPaymentReference) ||
		!validProviderReference(row.ProviderObjectType) || !validProviderReference(row.ProviderObjectID) ||
		!validProviderReference(row.ProviderArtifactType) || !validProviderReference(row.ProviderArtifactID) ||
		!validAgentAdjustmentImportText(row.ProviderLifecycle, 64) ||
		!validAgentProviderEffectCategory(row.ProviderEffectCategory) ||
		!paymentCurrencyPattern.MatchString(row.Currency) || row.Currency != strings.ToUpper(strings.TrimSpace(row.Currency)) ||
		!validFeeEvidenceReference(row.PaymentProvider, row.FeeEvidenceReference) ||
		!lowerHexSHA256Pattern.MatchString(row.EvidenceArtifactSHA256) ||
		!validAgentAdjustmentImportText(row.EvidenceLocator, 191) || row.EvidenceByteOffset < 0 || row.EvidenceByteLength <= 0 ||
		!lowerHexSHA256Pattern.MatchString(row.OriginalFileSHA256) || row.OriginalFileSHA256 != row.EvidenceArtifactSHA256 ||
		!lowerHexSHA256Pattern.MatchString(row.RowSHA256) || !row.Active || row.CreatedAt <= 0 {
		return fmt.Errorf("%w: signed adjustment %d has invalid immutable metadata", ErrAgentPaymentEvidenceConflict, signedAdjustmentEvidenceRowID(row))
	}
	switch row.AuthoritySource {
	case AgentAdjustmentAuthorityProviderReport:
		if row.ReportID <= 0 || row.ImportLineID <= 0 || !agentManualSettlementImportProvider(row.PaymentProvider) ||
			row.AuthorityRecordID != fmt.Sprintf("adjustment_import_line:%d", row.ImportLineID) ||
			row.EvidenceLocator != fmt.Sprintf("byte:%d:%d", row.EvidenceByteOffset, row.EvidenceByteLength) {
			return fmt.Errorf("%w: signed adjustment %d has invalid report authority", ErrAgentPaymentEvidenceConflict, row.ID)
		}
	case AgentAdjustmentAuthorityProviderAPI:
		if row.ReportID != 0 || row.ImportLineID != 0 || row.PaymentProvider != PaymentProviderStripe ||
			!validProviderReference(row.AuthorityRecordID) {
			return fmt.Errorf("%w: signed adjustment %d has invalid provider API authority", ErrAgentPaymentEvidenceConflict, row.ID)
		}
	default:
		return fmt.Errorf("%w: signed adjustment %d has an unknown authority", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	if row.PolicyStatus != AgentAdjustmentPolicyReady && row.PolicyStatus != AgentAdjustmentPolicyBlockedNegativeNet {
		return fmt.Errorf("%w: signed adjustment %d has invalid policy state", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	if row.ReinstatesProviderArtifactID == "" {
		if row.ReinstatesAdjustmentID != "" {
			return fmt.Errorf("%w: signed adjustment %d has an incomplete restoration link", ErrAgentPaymentEvidenceConflict, row.ID)
		}
	} else if !validProviderReference(row.ReinstatesProviderArtifactID) || !validProviderReference(row.ReinstatesAdjustmentID) {
		return fmt.Errorf("%w: signed adjustment %d has an invalid restoration link", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	providerGross, grossErr := parseFinancialDecimal(row.ProviderGrossEffect, 6)
	providerNet, netErr := parseFinancialDecimal(row.ProviderNetEffect, 6)
	business, businessErr := agentPaymentSignedBusinessEffects(row)
	if grossErr != nil || netErr != nil || businessErr != nil || validateProviderAndBusinessEffects(row) != nil ||
		(providerGross.IsZero() && business.gross.IsZero() && business.fee.IsZero() && business.net.IsZero()) ||
		((providerGross.IsPositive() || providerNet.IsPositive() || business.gross.IsPositive() || business.net.IsPositive()) && row.ReinstatesProviderArtifactID == "") ||
		(row.ProviderEffectCategory == AgentProviderEffectFee && (!providerGross.IsZero() || !business.gross.IsZero())) {
		return fmt.Errorf("%w: signed adjustment %d has invalid signed effects", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	adjustedAt, adjustedErr := time.Parse(time.RFC3339Nano, row.AdjustedAt)
	_, _, _, periodErr := agentPaymentPeriodBounds(row.BusinessPeriod)
	if adjustedErr != nil || adjustedAt.Location() != time.UTC || utcMicrosecondText(adjustedAt) != row.AdjustedAt || periodErr != nil {
		return fmt.Errorf("%w: signed adjustment %d has an invalid accounting time", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	if row.ArtifactReferenceSHA256 != agentAdjustmentArtifactReferenceSHA(
		row.PaymentProvider, row.ProviderAccountScope, row.ProviderArtifactID,
	) || row.ProviderStateSHA256 != agentAdjustmentProviderStateSHA(
		row.PaymentProvider, row.ProviderAccountScope, row.ProviderObjectType,
		row.ProviderObjectID, row.AdjustmentStateVersion,
	) {
		return fmt.Errorf("%w: signed adjustment %d has invalid provider identity hashes", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	line := AgentPaymentAdjustmentImportLine{
		ProviderArtifactType: row.ProviderArtifactType, ProviderArtifactID: row.ProviderArtifactID,
		ProviderObjectType: row.ProviderObjectType, ProviderObjectID: row.ProviderObjectID,
		AdjustmentStateVersion: row.AdjustmentStateVersion, RowSHA256: row.RowSHA256,
	}
	if row.AdjustmentID != agentSignedAdjustmentID(row.PaymentProvider, row.ProviderAccountScope, line) {
		return fmt.Errorf("%w: signed adjustment %d has an invalid adjustment identity", ErrAgentPaymentEvidenceConflict, row.ID)
	}
	return nil
}

func signedAdjustmentEvidenceRowID(row *AgentPaymentSignedAdjustment) int64 {
	if row == nil {
		return 0
	}
	return row.ID
}

func backfillAgentPaymentReconciliationEvidenceTx(tx *gorm.DB, expected *int64) error {
	if !tx.Migrator().HasTable(&AgentPaymentReconciliation{}) {
		return nil
	}
	var afterID int64
	for {
		var rows []AgentPaymentReconciliation
		if err := tx.Select("id", "payment_provider", "fee_evidence_reference", "status").
			Where("id > ?", afterID).Order("id asc").Limit(agentPaymentEvidenceMigrationBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for index := range rows {
			row := &rows[index]
			afterID = row.ID
			hasEvidence := row.FeeEvidenceReference != nil && strings.TrimSpace(*row.FeeEvidenceReference) != ""
			if row.Status == AgentPaymentReconciliationStatusOutboxReady {
				if !hasEvidence {
					return fmt.Errorf("%w: reconciled payment %d has no evidence", ErrAgentPaymentEvidenceConflict, row.ID)
				}
			} else if hasEvidence {
				return fmt.Errorf("%w: unreconciled payment %d already contains evidence", ErrAgentPaymentEvidenceConflict, row.ID)
			}
			if !hasEvidence {
				continue
			}
			if err := claimAgentPaymentEvidenceTx(tx, row.PaymentProvider, *row.FeeEvidenceReference, AgentPaymentEvidenceFactReconciliation, row.ID); err != nil {
				return err
			}
			(*expected)++
		}
		if len(rows) < agentPaymentEvidenceMigrationBatchSize {
			return nil
		}
	}
}

func backfillAgentPaymentAdjustmentEvidenceTx(tx *gorm.DB, expected *int64) error {
	if !tx.Migrator().HasTable(&AgentPaymentAdjustment{}) {
		return nil
	}
	var afterID int64
	for {
		var rows []AgentPaymentAdjustment
		if err := tx.Select("id", "payment_provider", "fee_evidence_reference").
			Where("id > ?", afterID).Order("id asc").Limit(agentPaymentEvidenceMigrationBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for index := range rows {
			row := &rows[index]
			afterID = row.ID
			if err := claimAgentPaymentEvidenceTx(tx, row.PaymentProvider, row.FeeEvidenceReference, AgentPaymentEvidenceFactAdjustment, row.ID); err != nil {
				return err
			}
			(*expected)++
		}
		if len(rows) < agentPaymentEvidenceMigrationBatchSize {
			return nil
		}
	}
}

func backfillAgentPaymentExclusionEvidenceTx(tx *gorm.DB, expected *int64) error {
	if !tx.Migrator().HasTable(&AgentPaymentExclusion{}) {
		return nil
	}
	var afterID int64
	for {
		var rows []AgentPaymentExclusion
		if err := tx.Select("id", "payment_provider", "fee_evidence_reference").
			Where("id > ?", afterID).Order("id asc").Limit(agentPaymentEvidenceMigrationBatchSize).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		for index := range rows {
			row := &rows[index]
			afterID = row.ID
			if err := claimAgentPaymentEvidenceTx(tx, row.PaymentProvider, row.FeeEvidenceReference, AgentPaymentEvidenceFactExclusion, row.ID); err != nil {
				return err
			}
			(*expected)++
		}
		if len(rows) < agentPaymentEvidenceMigrationBatchSize {
			return nil
		}
	}
}
