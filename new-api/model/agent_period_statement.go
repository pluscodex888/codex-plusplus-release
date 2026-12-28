package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

const (
	AgentProviderStatementStatusSubmitted = "submitted"
	AgentProviderStatementStatusApproved  = "approved"
)

type AgentProviderStatementCurrencyTotal struct {
	Currency             string `json:"currency"`
	GrossAmount          string `json:"gross_amount"`
	RefundAmount         string `json:"refund_amount"`
	DisputeAmount        string `json:"dispute_amount"`
	FeeAmount            string `json:"fee_amount"`
	NetAmount            string `json:"net_amount"`
	NormalizedNetUAmount string `json:"normalized_net_u_amount"`
}

// AgentPaymentProviderStatement is immutable maker-checker evidence that a
// provider report covers the complete Beijing-month range, including explicit
// zero-activity reports. Import adapters can be added without changing this core.
type AgentPaymentProviderStatement struct {
	ID                 int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	Period             string `json:"period" gorm:"type:char(7);not null;uniqueIndex:ux_agent_provider_statement,priority:1"`
	PaymentProvider    string `json:"payment_provider" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_provider_statement,priority:2"`
	CutoffAt           string `json:"cutoff_at" gorm:"type:varchar(40);not null"`
	ReportRangeStart   string `json:"report_range_start" gorm:"type:varchar(40);not null"`
	ReportRangeEnd     string `json:"report_range_end" gorm:"type:varchar(40);not null"`
	ProviderReportID   string `json:"provider_report_id" gorm:"type:varchar(128);not null"`
	ProviderReportHash string `json:"provider_report_hash" gorm:"type:char(64);not null"`
	SuccessCount       int64  `json:"success_count" gorm:"not null"`
	RefundCount        int64  `json:"refund_count" gorm:"not null"`
	DisputeCount       int64  `json:"dispute_count" gorm:"not null"`
	CurrencyTotalsJSON string `json:"currency_totals_json" gorm:"type:text;not null"`
	ContentSHA256      string `json:"content_sha256" gorm:"type:char(64);not null"`
	Status             string `json:"status" gorm:"type:varchar(16);not null;index"`
	SubmittedBy        string `json:"submitted_by" gorm:"type:varchar(128);not null"`
	SubmittedAt        string `json:"submitted_at" gorm:"type:varchar(40);not null"`
	ReviewedBy         string `json:"reviewed_by" gorm:"type:varchar(128);not null"`
	ReviewedAt         string `json:"reviewed_at" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentProviderStatement) TableName() string { return "agent_payment_provider_statements" }

type AgentPaymentProviderStatementInput struct {
	Period             string
	PaymentProvider    string
	CutoffAt           time.Time
	ReportRangeStart   time.Time
	ReportRangeEnd     time.Time
	ProviderReportID   string
	ProviderReportHash string
	SuccessCount       int64
	RefundCount        int64
	DisputeCount       int64
	CurrencyTotals     []AgentProviderStatementCurrencyTotal
	SubmittedBy        string
}

type AgentPaymentProviderStatementSubmission struct {
	Period             string
	PaymentProvider    string
	ProviderReportID   string
	ProviderReportHash string
	SuccessCount       int64
	RefundCount        int64
	DisputeCount       int64
	CurrencyTotals     []AgentProviderStatementCurrencyTotal
	SubmittedBy        string
}

// SubmitAgentPaymentProviderStatementForPeriod is the production-facing
// maker entry point. Range boundaries are derived by the model so callers
// cannot submit a partial-month statement while claiming full coverage.
func SubmitAgentPaymentProviderStatementForPeriod(input AgentPaymentProviderStatementSubmission, auditContexts ...AgentFinancialAuditContext) (*AgentPaymentProviderStatement, error) {
	_, start, cutoff, err := agentPaymentPeriodBounds(input.Period)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	return SubmitAgentPaymentProviderStatement(AgentPaymentProviderStatementInput{
		Period: input.Period, PaymentProvider: input.PaymentProvider,
		CutoffAt: cutoff, ReportRangeStart: start, ReportRangeEnd: cutoff,
		ProviderReportID: input.ProviderReportID, ProviderReportHash: input.ProviderReportHash,
		SuccessCount: input.SuccessCount, RefundCount: input.RefundCount, DisputeCount: input.DisputeCount,
		CurrencyTotals: input.CurrencyTotals, SubmittedBy: input.SubmittedBy,
	}, auditContexts...)
}

func ListAgentPaymentProviderStatements(period string) ([]AgentPaymentProviderStatement, error) {
	period, _, _, err := agentPaymentPeriodBounds(period)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	var statements []AgentPaymentProviderStatement
	if err := DB.Where("period = ?", period).Order("payment_provider asc").Find(&statements).Error; err != nil {
		return nil, err
	}
	return statements, nil
}

type agentProviderStatementContent struct {
	Period             string                                `json:"period"`
	PaymentProvider    string                                `json:"payment_provider"`
	CutoffAt           string                                `json:"cutoff_at"`
	ReportRangeStart   string                                `json:"report_range_start"`
	ReportRangeEnd     string                                `json:"report_range_end"`
	ProviderReportID   string                                `json:"provider_report_id"`
	ProviderReportHash string                                `json:"provider_report_hash"`
	SuccessCount       int64                                 `json:"success_count"`
	RefundCount        int64                                 `json:"refund_count"`
	DisputeCount       int64                                 `json:"dispute_count"`
	CurrencyTotals     []AgentProviderStatementCurrencyTotal `json:"currency_totals"`
	SubmittedBy        string                                `json:"submitted_by"`
}

func SubmitAgentPaymentProviderStatement(input AgentPaymentProviderStatementInput, auditContexts ...AgentFinancialAuditContext) (*AgentPaymentProviderStatement, error) {
	auditContext, err := normalizeAgentFinancialAuditContext(auditContexts)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	content, canonical, digest, err := normalizeAgentProviderStatementInput(input)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	statement := &AgentPaymentProviderStatement{
		Period: content.Period, PaymentProvider: content.PaymentProvider, CutoffAt: content.CutoffAt,
		ReportRangeStart: content.ReportRangeStart, ReportRangeEnd: content.ReportRangeEnd,
		ProviderReportID: content.ProviderReportID, ProviderReportHash: content.ProviderReportHash,
		SuccessCount: content.SuccessCount, RefundCount: content.RefundCount, DisputeCount: content.DisputeCount,
		CurrencyTotalsJSON: string(canonical), ContentSHA256: digest,
		Status: AgentProviderStatementStatusSubmitted, SubmittedBy: content.SubmittedBy,
		SubmittedAt: utcMicrosecondText(time.Now()),
	}
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionProviderStatementSubmit, Actor: content.SubmittedBy,
		ResourceType: "provider_statement", PaymentProvider: content.PaymentProvider,
		ProviderAccountScope: "platform", Period: content.Period, ContentSHA256: digest,
		EvidenceSHA256: content.ProviderReportHash, Maker: content.SubmittedBy, Context: auditContext,
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		state, stateErr := ensureAgentPaymentPeriodCloseStateTx(tx, content.Period)
		if stateErr != nil {
			return stateErr
		}
		if state.Status != AgentPaymentPeriodStatusOpen {
			return fmt.Errorf("%w: provider statement period is no longer open", ErrAgentPaymentPeriodConflict)
		}
		var existing AgentPaymentProviderStatement
		lookup := tx.Set("gorm:query_option", "FOR UPDATE").Where(
			"period = ? AND payment_provider = ?", content.Period, content.PaymentProvider,
		).First(&existing).Error
		if lookup == nil {
			auditInput.ResourceID = existing.ID
			if existing.ContentSHA256 == digest && existing.SubmittedBy == content.SubmittedBy {
				auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
				if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
					return err
				}
				*statement = existing
				return nil
			}
			return ErrAgentPaymentPeriodConflict
		}
		if !errors.Is(lookup, gorm.ErrRecordNotFound) {
			return lookup
		}
		if err := tx.Create(statement).Error; err != nil {
			return err
		}
		auditInput.ResourceID = statement.ID
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		return recordAgentFinancialAuditTx(tx, auditInput)
	})
	if err != nil {
		var existing AgentPaymentProviderStatement
		if lookup := DB.Where(
			"period = ? AND payment_provider = ?", content.Period, content.PaymentProvider,
		).First(&existing).Error; lookup == nil {
			if existing.ContentSHA256 == digest && existing.SubmittedBy == content.SubmittedBy {
				if auditErr := DB.Transaction(func(tx *gorm.DB) error {
					auditInput.ResourceID = existing.ID
					auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
					auditInput.ConflictCode = ""
					return recordAgentFinancialAuditTx(tx, auditInput)
				}); auditErr != nil {
					return nil, auditErr
				}
				return &existing, nil
			}
			err = ErrAgentPaymentPeriodConflict
		}
		if errors.Is(err, ErrAgentPaymentPeriodConflict) {
			auditInput.Outcome = AgentFinancialAuditOutcomeConflict
			auditInput.ConflictCode = "immutable_conflict"
			if auditErr := persistAgentFinancialConflictAudit(auditInput); auditErr != nil {
				return nil, fmt.Errorf("provider statement conflict audit persistence failed: %w", auditErr)
			}
		}
		return nil, err
	}
	return statement, nil
}

func ApproveAgentPaymentProviderStatement(id int64, reviewedBy string, auditContexts ...AgentFinancialAuditContext) (*AgentPaymentProviderStatement, error) {
	auditContext, auditErr := normalizeAgentFinancialAuditContext(auditContexts)
	if auditErr != nil {
		return nil, agentAccountingValidationError(auditErr)
	}
	reviewedBy = strings.TrimSpace(reviewedBy)
	if id <= 0 || !validAgentOperatorIdentity(reviewedBy) {
		return nil, agentAccountingValidationError(errors.New("provider statement reviewer is invalid"))
	}
	var statement AgentPaymentProviderStatement
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionProviderStatementApprove, Actor: reviewedBy,
		ResourceType: "provider_statement", ResourceID: id, Reviewer: reviewedBy, Context: auditContext,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Set("gorm:query_option", "FOR UPDATE").Where("id = ?", id).First(&statement).Error; err != nil {
			return err
		}
		auditInput.PaymentProvider = statement.PaymentProvider
		auditInput.ProviderAccountScope = "platform"
		auditInput.Period = statement.Period
		auditInput.ContentSHA256 = statement.ContentSHA256
		auditInput.EvidenceSHA256 = statement.ProviderReportHash
		auditInput.Maker = statement.SubmittedBy
		state, err := ensureAgentPaymentPeriodCloseStateTx(tx, statement.Period)
		if err != nil {
			return err
		}
		if state.Status != AgentPaymentPeriodStatusOpen {
			return fmt.Errorf("%w: provider statement period is no longer open", ErrAgentPaymentPeriodConflict)
		}
		if statement.SubmittedBy == reviewedBy {
			return fmt.Errorf("%w: provider statement maker and reviewer must be different", ErrAgentPaymentPeriodConflict)
		}
		if statement.Status == AgentProviderStatementStatusApproved {
			if statement.ReviewedBy == reviewedBy {
				auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
				return recordAgentFinancialAuditTx(tx, auditInput)
			}
			return ErrAgentPaymentPeriodConflict
		}
		if statement.Status != AgentProviderStatementStatusSubmitted {
			return fmt.Errorf("%w: provider statement status is invalid", ErrAgentPaymentPeriodConflict)
		}
		statement.Status = AgentProviderStatementStatusApproved
		statement.ReviewedBy = reviewedBy
		statement.ReviewedAt = utcMicrosecondText(time.Now())
		result := tx.Model(&AgentPaymentProviderStatement{}).Where("id = ? AND status = ?", statement.ID, AgentProviderStatementStatusSubmitted).
			Updates(map[string]any{"status": statement.Status, "reviewed_by": statement.ReviewedBy, "reviewed_at": statement.ReviewedAt})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrAgentPaymentPeriodConflict
		}
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		return recordAgentFinancialAuditTx(tx, auditInput)
	})
	if err != nil {
		if errors.Is(err, ErrAgentPaymentPeriodConflict) && auditInput.PaymentProvider != "" {
			auditInput.Outcome = AgentFinancialAuditOutcomeConflict
			auditInput.ConflictCode = "immutable_conflict"
			if persistErr := persistAgentFinancialConflictAudit(auditInput); persistErr != nil {
				return nil, fmt.Errorf("provider statement approval conflict audit persistence failed: %w", persistErr)
			}
		}
		return nil, err
	}
	return &statement, nil
}

func normalizeAgentProviderStatementInput(input AgentPaymentProviderStatementInput) (agentProviderStatementContent, []byte, string, error) {
	period, start, cutoff, err := agentPaymentPeriodBounds(input.Period)
	if err != nil {
		return agentProviderStatementContent{}, nil, "", err
	}
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	if !agentCommissionPaymentProvider(provider) {
		return agentProviderStatementContent{}, nil, "", errors.New("provider statement payment provider is not integrated")
	}
	if !input.CutoffAt.UTC().Truncate(time.Microsecond).Equal(cutoff) ||
		!input.ReportRangeStart.UTC().Truncate(time.Microsecond).Equal(start) ||
		!input.ReportRangeEnd.UTC().Truncate(time.Microsecond).Equal(cutoff) {
		return agentProviderStatementContent{}, nil, "", errors.New("provider statement must cover the complete Beijing-month cutoff")
	}
	reportID := strings.TrimSpace(input.ProviderReportID)
	reportHash := strings.ToLower(strings.TrimSpace(input.ProviderReportHash))
	submittedBy := strings.TrimSpace(input.SubmittedBy)
	if !validProviderReference(reportID) || !lowerHexSHA256Pattern.MatchString(reportHash) || !validAgentOperatorIdentity(submittedBy) {
		return agentProviderStatementContent{}, nil, "", errors.New("provider statement report or submitter metadata is invalid")
	}
	if input.SuccessCount < 0 || input.RefundCount < 0 || input.DisputeCount < 0 {
		return agentProviderStatementContent{}, nil, "", errors.New("provider statement counts cannot be negative")
	}
	totals, err := normalizeAgentProviderStatementTotals(input.CurrencyTotals)
	if err != nil {
		return agentProviderStatementContent{}, nil, "", err
	}
	content := agentProviderStatementContent{
		Period: period, PaymentProvider: provider, CutoffAt: utcMicrosecondText(cutoff),
		ReportRangeStart: utcMicrosecondText(start), ReportRangeEnd: utcMicrosecondText(cutoff),
		ProviderReportID: reportID, ProviderReportHash: reportHash,
		SuccessCount: input.SuccessCount, RefundCount: input.RefundCount, DisputeCount: input.DisputeCount,
		CurrencyTotals: totals, SubmittedBy: submittedBy,
	}
	canonical, err := common.Marshal(content)
	if err != nil {
		return agentProviderStatementContent{}, nil, "", err
	}
	digest := sha256.Sum256(canonical)
	return content, canonical, hex.EncodeToString(digest[:]), nil
}

func normalizeAgentProviderStatementTotals(input []AgentProviderStatementCurrencyTotal) ([]AgentProviderStatementCurrencyTotal, error) {
	if len(input) > 64 {
		return nil, errors.New("provider statement contains too many currencies")
	}
	output := append([]AgentProviderStatementCurrencyTotal(nil), input...)
	for index := range output {
		output[index].Currency = strings.ToUpper(strings.TrimSpace(output[index].Currency))
	}
	sort.Slice(output, func(i, j int) bool { return output[i].Currency < output[j].Currency })
	for index := range output {
		row := &output[index]
		if !paymentCurrencyPattern.MatchString(row.Currency) || (index > 0 && output[index-1].Currency == row.Currency) {
			return nil, errors.New("provider statement currencies must be valid and unique")
		}
		gross, grossErr := parseFinancialDecimal(row.GrossAmount, 6)
		refund, refundErr := parseFinancialDecimal(row.RefundAmount, 6)
		dispute, disputeErr := parseFinancialDecimal(row.DisputeAmount, 6)
		fee, feeErr := parseFinancialDecimal(row.FeeAmount, 6)
		net, netErr := parseFinancialDecimal(row.NetAmount, 6)
		normalized, normalizedErr := parseFinancialDecimal(row.NormalizedNetUAmount, 6)
		if grossErr != nil || refundErr != nil || disputeErr != nil || feeErr != nil || netErr != nil || normalizedErr != nil ||
			gross.IsNegative() || refund.IsNegative() || dispute.IsNegative() || !gross.Sub(refund).Sub(dispute).Sub(fee).Equal(net) {
			return nil, fmt.Errorf("provider statement totals for %s do not close", row.Currency)
		}
		row.GrossAmount = gross.StringFixed(6)
		row.RefundAmount = refund.StringFixed(6)
		row.DisputeAmount = dispute.StringFixed(6)
		row.FeeAmount = fee.StringFixed(6)
		row.NetAmount = net.StringFixed(6)
		row.NormalizedNetUAmount = normalized.StringFixed(6)
	}
	return output, nil
}

func approvedAgentProviderStatementDigest(statements []AgentPaymentProviderStatement) (string, error) {
	type digestRow struct {
		Period, PaymentProvider, ProviderReportID, ProviderReportHash   string
		ContentSHA256, SubmittedBy, SubmittedAt, ReviewedBy, ReviewedAt string
	}
	rows := make([]digestRow, 0, len(statements))
	for _, statement := range statements {
		if statement.Status != AgentProviderStatementStatusApproved || statement.SubmittedBy == statement.ReviewedBy || statement.ReviewedBy == "" {
			return "", errors.New("provider statement has not passed maker-checker approval")
		}
		rows = append(rows, digestRow{
			statement.Period, statement.PaymentProvider, statement.ProviderReportID, statement.ProviderReportHash,
			statement.ContentSHA256, statement.SubmittedBy, statement.SubmittedAt, statement.ReviewedBy, statement.ReviewedAt,
		})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].PaymentProvider < rows[j].PaymentProvider })
	canonical, err := common.Marshal(rows)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(canonical)
	return hex.EncodeToString(digest[:]), nil
}

func validAgentOperatorIdentity(value string) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= 128 && providerReferencePattern.MatchString(value)
}

func utcMicrosecondText(value time.Time) string {
	return value.UTC().Truncate(time.Microsecond).Format("2006-01-02T15:04:05.000000Z07:00")
}

var _ = decimal.Zero
