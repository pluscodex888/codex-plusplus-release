package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentSettlementImportStatusSubmitted = "submitted"
	AgentSettlementImportStatusApproved  = "approved"
	AgentSettlementImportMaximumLines    = 500
	agentSettlementImportContentVersion  = 1
	agentSettlementImportProfileEnv      = "AGENT_NON_STRIPE_SETTLEMENT_IMPORT_PROFILES"
)

var ErrAgentSettlementImportConflict = errors.New("agent settlement import has conflicting immutable content")

// AgentPaymentSettlementImportBatch is the immutable maker-checker envelope
// for line-level evidence copied from an original provider settlement export.
// Only the provider's report identifier and SHA-256 are retained; raw exports
// and payment-provider credentials are deliberately not stored here.
type AgentPaymentSettlementImportBatch struct {
	ID                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ContentVersion       int    `json:"content_version" gorm:"not null"`
	Period               string `json:"period" gorm:"type:char(7);not null;index:idx_agent_settlement_import_list,priority:1"`
	PaymentProvider      string `json:"payment_provider" gorm:"type:varchar(64);not null;index:idx_agent_settlement_import_list,priority:2;index:idx_agent_settlement_report_id,priority:1;index:idx_agent_settlement_report_hash,priority:1"`
	ProviderAccountScope string `json:"provider_account_scope" gorm:"type:varchar(128);not null;index:idx_agent_settlement_report_id,priority:2;index:idx_agent_settlement_report_hash,priority:2"`
	ProviderProfile      string `json:"provider_profile" gorm:"type:varchar(64);not null"`
	ProviderReportID     string `json:"provider_report_id" gorm:"type:varchar(128);not null;index:idx_agent_settlement_report_id,priority:3"`
	ProviderReportHash   string `json:"provider_report_hash" gorm:"type:char(64);not null;index:idx_agent_settlement_report_hash,priority:3"`
	ArtifactID           int64  `json:"-" gorm:"not null;index"`
	ArtifactContentType  string `json:"artifact_content_type" gorm:"type:varchar(64);not null"`
	ArtifactSize         int64  `json:"artifact_size" gorm:"not null"`
	LineCount            int    `json:"line_count" gorm:"not null"`
	ContentSHA256        string `json:"content_sha256" gorm:"type:char(64);not null"`
	Status               string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_settlement_import_list,priority:3"`
	SubmittedBy          string `json:"submitted_by" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_settlement_import_idempotency,priority:1"`
	IdempotencyKey       string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_settlement_import_idempotency,priority:2"`
	SubmittedAt          string `json:"submitted_at" gorm:"type:varchar(40);not null"`
	ReviewedBy           string `json:"reviewed_by" gorm:"type:varchar(128);not null"`
	ReviewedAt           string `json:"reviewed_at" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentSettlementImportBatch) TableName() string {
	return "agent_payment_settlement_import_batches"
}

// AgentPaymentSettlementReportBinding prevents a provider report identifier
// and its original-byte hash from being rebound under concurrent submissions.
// Multiple bounded line batches may legitimately reference the same report.
type AgentPaymentSettlementReportBinding struct {
	ID                   int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	PaymentProvider      string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_settlement_report_id,priority:1;uniqueIndex:ux_agent_settlement_report_hash,priority:1"`
	ProviderAccountScope string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_settlement_report_id,priority:2;uniqueIndex:ux_agent_settlement_report_hash,priority:2"`
	ProviderReportID     string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_settlement_report_id,priority:3"`
	ProviderReportHash   string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_agent_settlement_report_hash,priority:3"`
	BoundBy              string `json:"-" gorm:"type:varchar(128);not null"`
	BoundAt              string `json:"-" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentSettlementReportBinding) TableName() string {
	return "agent_payment_settlement_report_bindings"
}

// AgentPaymentSettlementImportLine contains only exact provider facts. Amounts
// are fixed-point decimal strings and must close as gross - fee = net.
type AgentPaymentSettlementImportLine struct {
	ID                       int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	BatchID                  int64  `json:"-" gorm:"not null;uniqueIndex:ux_agent_settlement_import_line,priority:1;index"`
	Ordinal                  int    `json:"ordinal" gorm:"not null;uniqueIndex:ux_agent_settlement_import_line,priority:2"`
	RowLocator               string `json:"row_locator" gorm:"type:varchar(191);not null"`
	ArtifactOffset           int64  `json:"artifact_offset" gorm:"not null"`
	ArtifactLength           int64  `json:"artifact_length" gorm:"not null"`
	RowSHA256                string `json:"row_sha256" gorm:"type:char(64);not null"`
	SourceOrderID            string `json:"source_order_id" gorm:"type:varchar(128);not null"`
	ProviderPaymentReference string `json:"provider_payment_reference" gorm:"type:varchar(128);not null;index"`
	GrossAmount              string `json:"gross_amount" gorm:"type:decimal(24,6);not null"`
	ChannelFeeAmount         string `json:"channel_fee_amount" gorm:"type:decimal(24,6);not null"`
	NetAmount                string `json:"net_amount" gorm:"type:decimal(24,6);not null"`
	Currency                 string `json:"currency" gorm:"type:varchar(16);not null"`
	FeeEvidenceReference     string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null;index"`
}

func (AgentPaymentSettlementImportLine) TableName() string {
	return "agent_payment_settlement_import_lines"
}

type AgentPaymentSettlementImportLineInput struct {
	RowLocator               string `json:"row_locator"`
	ArtifactOffset           int64  `json:"artifact_offset"`
	ArtifactLength           int64  `json:"artifact_length"`
	RowSHA256                string `json:"row_sha256,omitempty"`
	SourceOrderID            string `json:"source_order_id"`
	ProviderPaymentReference string `json:"provider_payment_reference"`
	GrossAmount              string `json:"gross_amount"`
	ChannelFeeAmount         string `json:"channel_fee_amount"`
	NetAmount                string `json:"net_amount"`
	Currency                 string `json:"currency"`
	FeeEvidenceReference     string `json:"fee_evidence_reference"`
}

type AgentPaymentSettlementImportSubmission struct {
	Period               string
	PaymentProvider      string
	ProviderAccountScope string
	ProviderProfile      string
	ProviderReportID     string
	ProviderReportHash   string
	ArtifactContentType  string
	ArtifactSize         int64
	Artifact             AgentPaymentReportArtifactInput
	Lines                []AgentPaymentSettlementImportLineInput
	SubmittedBy          string
	IdempotencyKey       string
	Audit                AgentFinancialAuditContext
}

type AgentPaymentSettlementImportDetail struct {
	Batch AgentPaymentSettlementImportBatch  `json:"batch"`
	Lines []AgentPaymentSettlementImportLine `json:"lines"`
}

type agentPaymentSettlementImportCanonicalContent struct {
	ContentVersion       int                                     `json:"content_version"`
	Period               string                                  `json:"period"`
	PaymentProvider      string                                  `json:"payment_provider"`
	ProviderAccountScope string                                  `json:"provider_account_scope"`
	ProviderProfile      string                                  `json:"provider_profile"`
	ProviderReportID     string                                  `json:"provider_report_id"`
	ProviderReportHash   string                                  `json:"provider_report_hash"`
	ArtifactContentType  string                                  `json:"artifact_content_type"`
	ArtifactSize         int64                                   `json:"artifact_size"`
	SubmittedBy          string                                  `json:"submitted_by"`
	IdempotencyKey       string                                  `json:"idempotency_key"`
	Lines                []AgentPaymentSettlementImportLineInput `json:"lines"`
}

func SubmitAgentPaymentSettlementImport(input AgentPaymentSettlementImportSubmission) (*AgentPaymentSettlementImportBatch, error) {
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	if provider == PaymentProviderStripe {
		return nil, agentAccountingValidationError(errors.New("Stripe settlement evidence must be imported from the Stripe API"))
	}
	if !agentManualSettlementImportProvider(provider) {
		return nil, agentAccountingValidationError(errors.New("settlement import payment provider is not supported"))
	}
	if !configuredAgentImportProfile(
		agentSettlementImportProfileEnv, provider, input.ProviderAccountScope, input.ProviderProfile,
	) {
		return nil, agentAccountingValidationError(errors.New("settlement import provider scope/profile is disabled"))
	}
	preparedArtifact, err := prepareAgentPaymentReportArtifact(
		AgentAccountingArtifactKindSettlement,
		input.PaymentProvider,
		input.ProviderAccountScope,
		input.ProviderReportID,
		input.SubmittedBy,
		input.Artifact,
	)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	input.ProviderReportHash = preparedArtifact.record.OriginalSHA256
	input.ArtifactContentType = preparedArtifact.record.ContentType
	input.ArtifactSize = preparedArtifact.record.PlaintextSize
	for index := range input.Lines {
		rowSHA, rowErr := agentPaymentArtifactRowSHA(
			preparedArtifact.plaintext,
			input.Lines[index].RowLocator,
			input.Lines[index].ArtifactOffset,
			input.Lines[index].ArtifactLength,
		)
		if rowErr != nil {
			return nil, agentAccountingValidationError(rowErr)
		}
		input.Lines[index].RowSHA256 = rowSHA
	}
	rowBindings := make([]agentPaymentArtifactRowBinding, len(input.Lines))
	for index := range input.Lines {
		rowBindings[index] = agentPaymentArtifactRowBinding{
			Locator: input.Lines[index].RowLocator, Offset: input.Lines[index].ArtifactOffset,
			Length: input.Lines[index].ArtifactLength, SHA256: input.Lines[index].RowSHA256,
		}
	}
	if err := verifyAgentPaymentArtifactRowBindings(preparedArtifact.plaintext, rowBindings); err != nil {
		return nil, agentAccountingValidationError(err)
	}
	batch, lines, digest, err := normalizeAgentPaymentSettlementImport(input)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	batch.ContentSHA256 = digest
	batch.Status = AgentSettlementImportStatusSubmitted
	batch.SubmittedAt = utcMicrosecondText(time.Now())
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionSettlementImportSubmit, Actor: batch.SubmittedBy,
		ResourceType: "settlement_import", PaymentProvider: batch.PaymentProvider,
		ProviderAccountScope: batch.ProviderAccountScope, Period: batch.Period,
		ContentSHA256: digest, EvidenceSHA256: batch.ProviderReportHash,
		Maker: batch.SubmittedBy, Context: input.Audit,
	}

	var result AgentPaymentSettlementImportBatch
	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing AgentPaymentSettlementImportBatch
		query := tx.Where("submitted_by = ? AND idempotency_key = ?", batch.SubmittedBy, batch.IdempotencyKey)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		lookup := query.First(&existing).Error
		if lookup == nil {
			if existing.ContentSHA256 != digest {
				return ErrAgentSettlementImportConflict
			}
			if _, verifyErr := loadAndVerifyAgentPaymentSettlementImportTx(tx, &existing, false); verifyErr != nil {
				return verifyErr
			}
			result = existing
			auditInput.ResourceID = existing.ID
			auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
			if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
				return err
			}
			return nil
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}

		state, stateErr := ensureAgentPaymentPeriodCloseStateTx(tx, batch.Period)
		if stateErr != nil {
			return stateErr
		}
		if state.Status != AgentPaymentPeriodStatusOpen {
			return fmt.Errorf("%w: settlement import period is no longer open", ErrAgentPaymentPeriodConflict)
		}

		binding := &AgentPaymentSettlementReportBinding{
			PaymentProvider: batch.PaymentProvider, ProviderAccountScope: batch.ProviderAccountScope,
			ProviderReportID:   batch.ProviderReportID,
			ProviderReportHash: batch.ProviderReportHash, BoundBy: batch.SubmittedBy,
			BoundAt: batch.SubmittedAt,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(binding).Error; err != nil {
			return err
		}
		var byReportID AgentPaymentSettlementReportBinding
		bindingQuery := tx.Where(
			"payment_provider = ? AND provider_account_scope = ? AND provider_report_id = ?",
			batch.PaymentProvider, batch.ProviderAccountScope, batch.ProviderReportID,
		)
		if tx.Dialector.Name() != "sqlite" {
			bindingQuery = bindingQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		reportIDLookup := bindingQuery.First(&byReportID).Error
		if reportIDLookup != nil && !errors.Is(reportIDLookup, gorm.ErrRecordNotFound) {
			return reportIDLookup
		}
		if reportIDLookup == nil && byReportID.ProviderReportHash != batch.ProviderReportHash {
			return fmt.Errorf("%w: provider report id was already bound to another hash", ErrAgentSettlementImportConflict)
		}
		var byReportHash AgentPaymentSettlementReportBinding
		bindingQuery = tx.Where(
			"payment_provider = ? AND provider_account_scope = ? AND provider_report_hash = ?",
			batch.PaymentProvider, batch.ProviderAccountScope, batch.ProviderReportHash,
		)
		if tx.Dialector.Name() != "sqlite" {
			bindingQuery = bindingQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		reportHashLookup := bindingQuery.First(&byReportHash).Error
		if reportHashLookup != nil && !errors.Is(reportHashLookup, gorm.ErrRecordNotFound) {
			return reportHashLookup
		}
		if reportHashLookup == nil && byReportHash.ProviderReportID != batch.ProviderReportID {
			return fmt.Errorf("%w: provider report hash was already bound to another id", ErrAgentSettlementImportConflict)
		}
		if reportIDLookup != nil || reportHashLookup != nil {
			return ErrAgentSettlementImportConflict
		}
		artifact, artifactErr := storeAgentPaymentReportArtifactTx(tx, preparedArtifact)
		if artifactErr != nil {
			return artifactErr
		}
		batch.ArtifactID = artifact.ID

		if err := tx.Create(batch).Error; err != nil {
			return err
		}
		for index := range lines {
			lines[index].BatchID = batch.ID
		}
		if err := tx.CreateInBatches(&lines, 100).Error; err != nil {
			return err
		}
		auditInput.ResourceID = batch.ID
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
			return err
		}
		result = *batch
		return nil
	})
	if err == nil {
		return &result, nil
	}

	// A concurrent retry may have committed the same key after our initial
	// lookup. Re-read once and accept it only when its immutable digest matches.
	var existing AgentPaymentSettlementImportBatch
	if lookup := DB.Where("submitted_by = ? AND idempotency_key = ?", batch.SubmittedBy, batch.IdempotencyKey).First(&existing).Error; lookup == nil {
		if existing.ContentSHA256 == digest {
			verifyErr := DB.Transaction(func(tx *gorm.DB) error {
				var locked AgentPaymentSettlementImportBatch
				query := tx.Where("id = ?", existing.ID)
				if tx.Dialector.Name() != "sqlite" {
					query = query.Clauses(clause.Locking{Strength: "UPDATE"})
				}
				if err := query.First(&locked).Error; err != nil {
					return err
				}
				if locked.ContentSHA256 != digest {
					return ErrAgentSettlementImportConflict
				}
				if _, err := loadAndVerifyAgentPaymentSettlementImportTx(tx, &locked, false); err != nil {
					return err
				}
				auditInput.ResourceID = locked.ID
				auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
				return recordAgentFinancialAuditTx(tx, auditInput)
			})
			if verifyErr == nil {
				return &existing, nil
			}
		}
		return nil, ErrAgentSettlementImportConflict
	}
	if errors.Is(err, ErrAgentSettlementImportConflict) || errors.Is(err, ErrAgentPaymentPeriodConflict) ||
		errors.Is(err, ErrAgentPaymentEvidenceConflict) || errors.Is(err, ErrPaymentCompletionConflict) {
		auditInput.Outcome = AgentFinancialAuditOutcomeConflict
		auditInput.ConflictCode = "immutable_conflict"
		if auditErr := persistAgentFinancialConflictAudit(auditInput); auditErr != nil {
			return nil, fmt.Errorf("settlement import conflict audit persistence failed: %w", auditErr)
		}
	}
	return nil, err
}

func ListAgentPaymentSettlementImports(period, provider string, beforeID int64, limit int) ([]AgentPaymentSettlementImportBatch, error) {
	period, _, _, err := agentPaymentPeriodBounds(period)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider != "" && !agentManualSettlementImportProvider(provider) {
		return nil, agentAccountingValidationError(errors.New("settlement import provider is invalid"))
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		return nil, agentAccountingValidationError(errors.New("settlement import list limit is too large"))
	}
	if beforeID < 0 {
		return nil, agentAccountingValidationError(errors.New("settlement import list cursor is invalid"))
	}
	query := DB.Where("period = ?", period)
	if provider != "" {
		query = query.Where("payment_provider = ?", provider)
	}
	if beforeID > 0 {
		query = query.Where("id < ?", beforeID)
	}
	var batches []AgentPaymentSettlementImportBatch
	if err := query.Order("id desc").Limit(limit).Find(&batches).Error; err != nil {
		return nil, err
	}
	return batches, nil
}

func GetAgentPaymentSettlementImport(id int64) (*AgentPaymentSettlementImportDetail, error) {
	if id <= 0 {
		return nil, agentAccountingValidationError(errors.New("settlement import id is invalid"))
	}
	var detail *AgentPaymentSettlementImportDetail
	err := DB.Transaction(func(tx *gorm.DB) error {
		var batch AgentPaymentSettlementImportBatch
		if err := tx.Where("id = ?", id).First(&batch).Error; err != nil {
			return err
		}
		lines, err := loadAndVerifyAgentPaymentSettlementImportTx(tx, &batch, false)
		if err != nil {
			return err
		}
		detail = &AgentPaymentSettlementImportDetail{Batch: batch, Lines: lines}
		return nil
	})
	return detail, err
}

func ApproveAgentPaymentSettlementImport(id int64, reviewedBy string) (*AgentPaymentSettlementImportDetail, error) {
	return ApproveAgentPaymentSettlementImportWithAudit(id, reviewedBy, AgentFinancialAuditContext{})
}

func ApproveAgentPaymentSettlementImportWithAudit(
	id int64,
	reviewedBy string,
	auditContext AgentFinancialAuditContext,
) (*AgentPaymentSettlementImportDetail, error) {
	reviewedBy = strings.TrimSpace(reviewedBy)
	if id <= 0 || !validAgentSettlementRootIdentity(reviewedBy) {
		return nil, agentAccountingValidationError(errors.New("settlement import reviewer is invalid"))
	}

	var detail AgentPaymentSettlementImportDetail
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionSettlementImportApprove, Actor: reviewedBy,
		ResourceType: "settlement_import", ResourceID: id, Reviewer: reviewedBy, Context: auditContext,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var initial AgentPaymentSettlementImportBatch
		if err := tx.Where("id = ?", id).First(&initial).Error; err != nil {
			return err
		}
		auditInput.PaymentProvider = initial.PaymentProvider
		auditInput.ProviderAccountScope = initial.ProviderAccountScope
		auditInput.Period = initial.Period
		auditInput.ContentSHA256 = initial.ContentSHA256
		auditInput.EvidenceSHA256 = initial.ProviderReportHash
		auditInput.Maker = initial.SubmittedBy
		if initial.Status == AgentSettlementImportStatusApproved {
			lines, err := loadAndVerifyAgentPaymentSettlementImportTx(tx, &initial, false)
			if err != nil {
				return err
			}
			if initial.ReviewedBy != reviewedBy {
				return ErrAgentSettlementImportConflict
			}
			detail = AgentPaymentSettlementImportDetail{Batch: initial, Lines: lines}
			auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
			if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
				return err
			}
			return nil
		}
		if initial.Status != AgentSettlementImportStatusSubmitted {
			return ErrAgentSettlementImportConflict
		}

		state, err := ensureAgentPaymentPeriodCloseStateTx(tx, initial.Period)
		if err != nil {
			return err
		}
		if state.Status != AgentPaymentPeriodStatusOpen {
			return fmt.Errorf("%w: settlement import period is no longer open", ErrAgentPaymentPeriodConflict)
		}

		var batch AgentPaymentSettlementImportBatch
		query := tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&batch).Error; err != nil {
			return err
		}
		auditInput.PaymentProvider = batch.PaymentProvider
		auditInput.ProviderAccountScope = batch.ProviderAccountScope
		auditInput.Period = batch.Period
		auditInput.ContentSHA256 = batch.ContentSHA256
		auditInput.EvidenceSHA256 = batch.ProviderReportHash
		auditInput.Maker = batch.SubmittedBy
		if batch.Status == AgentSettlementImportStatusApproved {
			if batch.ReviewedBy != reviewedBy {
				return ErrAgentSettlementImportConflict
			}
			lines, err := loadAndVerifyAgentPaymentSettlementImportTx(tx, &batch, true)
			if err != nil {
				return err
			}
			detail = AgentPaymentSettlementImportDetail{Batch: batch, Lines: lines}
			auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
			if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
				return err
			}
			return nil
		}
		if batch.Status != AgentSettlementImportStatusSubmitted || batch.SubmittedBy == reviewedBy {
			if batch.SubmittedBy == reviewedBy {
				return fmt.Errorf("%w: settlement import maker and reviewer must be different", ErrAgentSettlementImportConflict)
			}
			return ErrAgentSettlementImportConflict
		}
		lines, err := loadAndVerifyAgentPaymentSettlementImportTx(tx, &batch, true)
		if err != nil {
			return err
		}
		_, periodStart, periodCutoff, err := agentPaymentPeriodBounds(batch.Period)
		if err != nil {
			return err
		}

		for _, line := range lines {
			var pending AgentPaymentReconciliation
			pendingQuery := tx.Where(
				"payment_provider = ? AND provider_payment_reference = ?",
				batch.PaymentProvider,
				line.ProviderPaymentReference,
			)
			if tx.Dialector.Name() != "sqlite" {
				pendingQuery = pendingQuery.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := pendingQuery.First(&pending).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return fmt.Errorf("%w: settlement line does not match a pending payment", ErrAgentSettlementImportConflict)
				}
				return err
			}
			paidAt, parseErr := time.Parse(time.RFC3339Nano, pending.PaidAt)
			stagedGross, grossErr := parseFinancialDecimal(pending.ExpectedProviderGrossAmount(), 6)
			lineGross, lineGrossErr := parseFinancialDecimal(line.GrossAmount, 6)
			if pending.Status != AgentPaymentReconciliationStatusPendingFee ||
				pending.PaymentProvider != batch.PaymentProvider ||
				pending.SourceOrderID != line.SourceOrderID ||
				pending.ProviderPaymentReference != line.ProviderPaymentReference ||
				pending.Currency != line.Currency || parseErr != nil || paidAt.Location() != time.UTC ||
				paidAt.Before(periodStart) || paidAt.After(periodCutoff) ||
				grossErr != nil || lineGrossErr != nil || !stagedGross.Equal(lineGross) {
				return fmt.Errorf("%w: settlement line does not exactly match its pending payment", ErrAgentSettlementImportConflict)
			}
			if pending.FxRate == nil {
				return fmt.Errorf("%w: pending payment has no audited FX mapping", ErrAgentSettlementImportConflict)
			}
			fxRate, fxErr := parseFinancialDecimal(*pending.FxRate, 8)
			if fxErr != nil || !fxRate.IsPositive() {
				return fmt.Errorf("%w: pending payment FX mapping is invalid", ErrAgentSettlementImportConflict)
			}

			if err := reconcileAgentPaymentFeeTx(tx, nil, AuthoritativePaymentFeeReconciliation{
				Provider: batch.PaymentProvider, SourceOrderID: line.SourceOrderID,
				ProviderPaymentReference: line.ProviderPaymentReference,
				GrossAmount:              line.GrossAmount, ChannelFeeAmount: line.ChannelFeeAmount,
				NetAmount: line.NetAmount, Currency: line.Currency,
				FeeEvidenceReference: line.FeeEvidenceReference,
			}); err != nil {
				if errors.Is(err, ErrAgentPaymentEvidenceConflict) {
					return fmt.Errorf("%w: %w", ErrAgentSettlementImportConflict, err)
				}
				return err
			}
		}

		batch.Status = AgentSettlementImportStatusApproved
		batch.ReviewedBy = reviewedBy
		batch.ReviewedAt = utcMicrosecondText(time.Now())
		update := tx.Model(&AgentPaymentSettlementImportBatch{}).
			Where("id = ? AND status = ?", batch.ID, AgentSettlementImportStatusSubmitted).
			Updates(map[string]any{
				"status": batch.Status, "reviewed_by": batch.ReviewedBy, "reviewed_at": batch.ReviewedAt,
			})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrAgentSettlementImportConflict
		}
		detail = AgentPaymentSettlementImportDetail{Batch: batch, Lines: lines}
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if (errors.Is(err, ErrAgentSettlementImportConflict) || errors.Is(err, ErrAgentPaymentPeriodConflict) ||
			errors.Is(err, ErrAgentPaymentEvidenceConflict) || errors.Is(err, ErrPaymentCompletionConflict)) &&
			auditInput.PaymentProvider != "" && lowerHexSHA256Pattern.MatchString(auditInput.ContentSHA256) {
			auditInput.Outcome = AgentFinancialAuditOutcomeConflict
			auditInput.ConflictCode = "immutable_conflict"
			if auditErr := persistAgentFinancialConflictAudit(auditInput); auditErr != nil {
				return nil, fmt.Errorf("settlement import approval conflict audit persistence failed: %w", auditErr)
			}
		}
		return nil, err
	}
	return &detail, nil
}

func normalizeAgentPaymentSettlementImport(input AgentPaymentSettlementImportSubmission) (*AgentPaymentSettlementImportBatch, []AgentPaymentSettlementImportLine, string, error) {
	period, _, _, err := agentPaymentPeriodBounds(input.Period)
	if err != nil {
		return nil, nil, "", err
	}
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	if !agentManualSettlementImportProvider(provider) {
		if provider == PaymentProviderStripe {
			return nil, nil, "", errors.New("Stripe settlement evidence must be imported from the Stripe API")
		}
		return nil, nil, "", errors.New("settlement import payment provider is not supported")
	}
	accountScope := strings.TrimSpace(input.ProviderAccountScope)
	profile := strings.TrimSpace(input.ProviderProfile)
	if !validProviderReference(accountScope) || !validProviderReference(profile) ||
		!configuredAgentImportProfile(agentSettlementImportProfileEnv, provider, accountScope, profile) {
		return nil, nil, "", errors.New("settlement import provider scope/profile is disabled")
	}
	reportID := strings.TrimSpace(input.ProviderReportID)
	reportHash := strings.ToLower(strings.TrimSpace(input.ProviderReportHash))
	artifactContentType := strings.ToLower(strings.TrimSpace(input.ArtifactContentType))
	submittedBy := strings.TrimSpace(input.SubmittedBy)
	idempotencyKey := strings.TrimSpace(input.IdempotencyKey)
	if !validProviderReference(reportID) || !lowerHexSHA256Pattern.MatchString(reportHash) ||
		input.ArtifactSize <= 0 || input.ArtifactSize > AgentAccountingArtifactMaximumDecodedBytes {
		return nil, nil, "", errors.New("settlement import provider report metadata is invalid")
	}
	if _, ok := allowedAgentAccountingArtifactContentTypes[artifactContentType]; !ok {
		return nil, nil, "", errors.New("settlement import artifact content type is invalid")
	}
	if !validAgentSettlementRootIdentity(submittedBy) || !validProviderReference(idempotencyKey) {
		return nil, nil, "", errors.New("settlement import submitter or idempotency key is invalid")
	}
	if len(input.Lines) == 0 || len(input.Lines) > AgentSettlementImportMaximumLines {
		return nil, nil, "", errors.New("settlement import must contain a bounded non-empty line set")
	}

	lines := make([]AgentPaymentSettlementImportLine, 0, len(input.Lines))
	for _, inputLine := range input.Lines {
		rowLocator := strings.TrimSpace(inputLine.RowLocator)
		rowSHA := strings.ToLower(strings.TrimSpace(inputLine.RowSHA256))
		if !validAgentAdjustmentImportText(rowLocator, 191) || inputLine.ArtifactOffset < 0 ||
			inputLine.ArtifactLength <= 0 || inputLine.ArtifactOffset > input.ArtifactSize ||
			inputLine.ArtifactLength > input.ArtifactSize-inputLine.ArtifactOffset ||
			!lowerHexSHA256Pattern.MatchString(rowSHA) {
			return nil, nil, "", errors.New("settlement import artifact row binding is invalid")
		}
		sourceOrderID := strings.TrimSpace(inputLine.SourceOrderID)
		if !validAgentSettlementSourceOrderID(sourceOrderID) {
			return nil, nil, "", errors.New("settlement import source order id is invalid")
		}
		facts, err := NewAuthoritativePaymentFeeReconciliation(
			provider, sourceOrderID, inputLine.ProviderPaymentReference,
			inputLine.GrossAmount, inputLine.ChannelFeeAmount, inputLine.NetAmount,
			inputLine.Currency, inputLine.FeeEvidenceReference,
		)
		if err != nil {
			return nil, nil, "", err
		}
		lines = append(lines, AgentPaymentSettlementImportLine{
			RowLocator: rowLocator, ArtifactOffset: inputLine.ArtifactOffset,
			ArtifactLength: inputLine.ArtifactLength, RowSHA256: rowSHA,
			SourceOrderID: facts.SourceOrderID, ProviderPaymentReference: facts.ProviderPaymentReference,
			GrossAmount: facts.GrossAmount, ChannelFeeAmount: facts.ChannelFeeAmount,
			NetAmount: facts.NetAmount, Currency: facts.Currency,
			FeeEvidenceReference: facts.FeeEvidenceReference,
		})
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].ProviderPaymentReference == lines[j].ProviderPaymentReference {
			return lines[i].SourceOrderID < lines[j].SourceOrderID
		}
		return lines[i].ProviderPaymentReference < lines[j].ProviderPaymentReference
	})
	seenOrders := make(map[string]struct{}, len(lines))
	seenProviderReferences := make(map[string]struct{}, len(lines))
	seenEvidence := make(map[string]struct{}, len(lines))
	seenLocators := make(map[string]struct{}, len(lines))
	seenRanges := make(map[string]struct{}, len(lines))
	for index := range lines {
		line := &lines[index]
		rangeKey := fmt.Sprintf("%d:%d", line.ArtifactOffset, line.ArtifactLength)
		if _, duplicate := seenLocators[line.RowLocator]; duplicate {
			return nil, nil, "", errors.New("settlement import contains a duplicate row locator")
		}
		if _, duplicate := seenRanges[rangeKey]; duplicate {
			return nil, nil, "", errors.New("settlement import contains a duplicate artifact byte range")
		}
		if _, duplicate := seenOrders[line.SourceOrderID]; duplicate {
			return nil, nil, "", errors.New("settlement import contains a duplicate source order")
		}
		if _, duplicate := seenProviderReferences[line.ProviderPaymentReference]; duplicate {
			return nil, nil, "", errors.New("settlement import contains a duplicate provider payment reference")
		}
		if _, duplicate := seenEvidence[line.FeeEvidenceReference]; duplicate {
			return nil, nil, "", errors.New("settlement import contains reused provider evidence")
		}
		seenOrders[line.SourceOrderID] = struct{}{}
		seenProviderReferences[line.ProviderPaymentReference] = struct{}{}
		seenEvidence[line.FeeEvidenceReference] = struct{}{}
		seenLocators[line.RowLocator] = struct{}{}
		seenRanges[rangeKey] = struct{}{}
		line.Ordinal = index + 1
	}

	canonicalLines := make([]AgentPaymentSettlementImportLineInput, len(lines))
	for index, line := range lines {
		canonicalLines[index] = AgentPaymentSettlementImportLineInput{
			RowLocator: line.RowLocator, ArtifactOffset: line.ArtifactOffset,
			ArtifactLength: line.ArtifactLength, RowSHA256: line.RowSHA256,
			SourceOrderID: line.SourceOrderID, ProviderPaymentReference: line.ProviderPaymentReference,
			GrossAmount: line.GrossAmount, ChannelFeeAmount: line.ChannelFeeAmount,
			NetAmount: line.NetAmount, Currency: line.Currency,
			FeeEvidenceReference: line.FeeEvidenceReference,
		}
	}
	content := agentPaymentSettlementImportCanonicalContent{
		ContentVersion: agentSettlementImportContentVersion,
		Period:         period, PaymentProvider: provider, ProviderAccountScope: accountScope,
		ProviderProfile: profile, ProviderReportID: reportID,
		ProviderReportHash: reportHash, SubmittedBy: submittedBy,
		ArtifactContentType: artifactContentType, ArtifactSize: input.ArtifactSize,
		IdempotencyKey: idempotencyKey, Lines: canonicalLines,
	}
	canonical, err := common.Marshal(content)
	if err != nil {
		return nil, nil, "", err
	}
	digest := sha256.Sum256(canonical)
	batch := &AgentPaymentSettlementImportBatch{
		ContentVersion: agentSettlementImportContentVersion,
		Period:         period, PaymentProvider: provider, ProviderAccountScope: accountScope,
		ProviderProfile: profile, ProviderReportID: reportID,
		ProviderReportHash: reportHash, LineCount: len(lines),
		ArtifactContentType: artifactContentType, ArtifactSize: input.ArtifactSize,
		SubmittedBy: submittedBy, IdempotencyKey: idempotencyKey,
	}
	return batch, lines, hex.EncodeToString(digest[:]), nil
}

func loadAndVerifyAgentPaymentSettlementImportTx(tx *gorm.DB, batch *AgentPaymentSettlementImportBatch, lock bool) ([]AgentPaymentSettlementImportLine, error) {
	if tx == nil || batch == nil || batch.ID <= 0 || batch.ContentVersion != agentSettlementImportContentVersion ||
		batch.LineCount <= 0 || batch.LineCount > AgentSettlementImportMaximumLines ||
		batch.ArtifactID <= 0 || batch.ArtifactSize <= 0 ||
		batch.ArtifactSize > AgentAccountingArtifactMaximumDecodedBytes ||
		!lowerHexSHA256Pattern.MatchString(batch.ContentSHA256) {
		return nil, ErrAgentSettlementImportConflict
	}
	submittedAt, submittedAtErr := time.Parse(time.RFC3339Nano, batch.SubmittedAt)
	if submittedAtErr != nil || submittedAt.Location() != time.UTC || utcMicrosecondText(submittedAt) != batch.SubmittedAt {
		return nil, ErrAgentSettlementImportConflict
	}
	switch batch.Status {
	case AgentSettlementImportStatusSubmitted:
		if batch.ReviewedBy != "" || batch.ReviewedAt != "" {
			return nil, ErrAgentSettlementImportConflict
		}
	case AgentSettlementImportStatusApproved:
		reviewedAt, reviewedAtErr := time.Parse(time.RFC3339Nano, batch.ReviewedAt)
		if !validAgentSettlementRootIdentity(batch.ReviewedBy) || batch.ReviewedBy == batch.SubmittedBy ||
			reviewedAtErr != nil || reviewedAt.Location() != time.UTC ||
			utcMicrosecondText(reviewedAt) != batch.ReviewedAt || reviewedAt.Before(submittedAt) {
			return nil, ErrAgentSettlementImportConflict
		}
	default:
		return nil, ErrAgentSettlementImportConflict
	}
	var binding AgentPaymentSettlementReportBinding
	if err := tx.Where(
		"payment_provider = ? AND provider_account_scope = ? AND provider_report_id = ? AND provider_report_hash = ?",
		batch.PaymentProvider, batch.ProviderAccountScope, batch.ProviderReportID, batch.ProviderReportHash,
	).First(&binding).Error; err != nil {
		return nil, ErrAgentSettlementImportConflict
	}
	_, artifactBytes, artifactErr := loadAndVerifyAgentPaymentReportArtifactTx(
		tx, batch.ArtifactID, AgentAccountingArtifactKindSettlement,
		batch.PaymentProvider, batch.ProviderAccountScope, batch.ProviderReportID,
		batch.ProviderReportHash, batch.ArtifactContentType, batch.ArtifactSize, lock,
	)
	if artifactErr != nil {
		return nil, ErrAgentSettlementImportConflict
	}
	var lines []AgentPaymentSettlementImportLine
	query := tx.Where("batch_id = ?", batch.ID).Order("ordinal asc")
	if lock && tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Find(&lines).Error; err != nil {
		return nil, err
	}
	if len(lines) != batch.LineCount {
		return nil, ErrAgentSettlementImportConflict
	}
	inputLines := make([]AgentPaymentSettlementImportLineInput, len(lines))
	for index, line := range lines {
		if line.BatchID != batch.ID || line.Ordinal != index+1 {
			return nil, ErrAgentSettlementImportConflict
		}
		inputLines[index] = AgentPaymentSettlementImportLineInput{
			RowLocator: line.RowLocator, ArtifactOffset: line.ArtifactOffset,
			ArtifactLength: line.ArtifactLength, RowSHA256: line.RowSHA256,
			SourceOrderID: line.SourceOrderID, ProviderPaymentReference: line.ProviderPaymentReference,
			GrossAmount: line.GrossAmount, ChannelFeeAmount: line.ChannelFeeAmount,
			NetAmount: line.NetAmount, Currency: line.Currency,
			FeeEvidenceReference: line.FeeEvidenceReference,
		}
	}
	normalizedBatch, normalizedLines, digest, err := normalizeAgentPaymentSettlementImport(AgentPaymentSettlementImportSubmission{
		Period: batch.Period, PaymentProvider: batch.PaymentProvider,
		ProviderAccountScope: batch.ProviderAccountScope, ProviderProfile: batch.ProviderProfile,
		ProviderReportID: batch.ProviderReportID, ProviderReportHash: batch.ProviderReportHash,
		ArtifactContentType: batch.ArtifactContentType, ArtifactSize: batch.ArtifactSize,
		Lines: inputLines, SubmittedBy: batch.SubmittedBy, IdempotencyKey: batch.IdempotencyKey,
	})
	if err != nil || digest != batch.ContentSHA256 || normalizedBatch.LineCount != batch.LineCount {
		return nil, ErrAgentSettlementImportConflict
	}
	for index := range lines {
		expected := normalizedLines[index]
		actual := lines[index]
		if actual.Ordinal != expected.Ordinal || actual.RowLocator != expected.RowLocator ||
			actual.ArtifactOffset != expected.ArtifactOffset || actual.ArtifactLength != expected.ArtifactLength ||
			actual.RowSHA256 != expected.RowSHA256 || actual.SourceOrderID != expected.SourceOrderID ||
			actual.ProviderPaymentReference != expected.ProviderPaymentReference ||
			actual.Currency != expected.Currency ||
			actual.FeeEvidenceReference != expected.FeeEvidenceReference {
			return nil, ErrAgentSettlementImportConflict
		}
		// Decimal columns may be returned as "10", "10.0", or "10.000000"
		// depending on the database driver. The digest is computed from the
		// normalized fixed-point value, and API responses use that same form.
		lines[index].GrossAmount = expected.GrossAmount
		lines[index].ChannelFeeAmount = expected.ChannelFeeAmount
		lines[index].NetAmount = expected.NetAmount
	}
	bindings := make([]agentPaymentArtifactRowBinding, len(lines))
	for index := range lines {
		bindings[index] = agentPaymentArtifactRowBinding{
			Locator: lines[index].RowLocator, Offset: lines[index].ArtifactOffset,
			Length: lines[index].ArtifactLength, SHA256: lines[index].RowSHA256,
		}
	}
	if err := verifyAgentPaymentArtifactRowBindings(artifactBytes, bindings); err != nil {
		return nil, ErrAgentSettlementImportConflict
	}
	return lines, nil
}

func agentManualSettlementImportProvider(provider string) bool {
	switch strings.ToLower(strings.TrimSpace(provider)) {
	case PaymentProviderCreem, PaymentProviderWaffo, PaymentProviderWaffoPancake, PaymentProviderEpay:
		return true
	default:
		return false
	}
}

func validAgentSettlementSourceOrderID(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 128 && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validAgentSettlementRootIdentity(value string) bool {
	value = strings.TrimSpace(value)
	const prefix = "relay-root:"
	if !strings.HasPrefix(value, prefix) {
		return false
	}
	idText := strings.TrimPrefix(value, prefix)
	id, err := strconv.ParseInt(idText, 10, 32)
	return err == nil && id > 0 && strconv.FormatInt(id, 10) == idText
}
