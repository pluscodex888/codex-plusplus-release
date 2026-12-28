package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentAdjustmentImportStatusSubmitted = "submitted"
	AgentAdjustmentImportStatusApproved  = "approved"

	AgentProviderEffectRefund     = "refund"
	AgentProviderEffectChargeback = "chargeback"
	AgentProviderEffectFee        = "fee"

	AgentAdjustmentAuthorityProviderReport = "provider_report"
	AgentAdjustmentAuthorityProviderAPI    = "provider_api"

	AgentAdjustmentPolicyReady              = "ready"
	AgentAdjustmentPolicyBlockedNegativeNet = "blocked_negative_net"

	AgentPaymentCorrectionStatusPending       = "pending"
	AgentPaymentCorrectionStatusPublishing    = "publishing"
	AgentPaymentCorrectionStatusPublished     = "published"
	AgentPaymentCorrectionStatusFailed        = "failed"
	AgentPaymentCorrectionStatusBlockedPolicy = "blocked_policy"

	AgentAdjustmentImportMaximumLines   = 500
	agentAdjustmentImportContentVersion = 1
	agentAdjustmentImportProfileEnv     = "AGENT_NON_STRIPE_ADJUSTMENT_IMPORT_PROFILES"
)

var ErrAgentAdjustmentImportConflict = errors.New("agent adjustment import has conflicting immutable content")

// AgentPaymentAdjustmentImportReport is the immutable maker/checker session.
// Exact original provider bytes are stored encrypted and every normalized row
// is bound to a server-verified byte range in that artifact.
type AgentPaymentAdjustmentImportReport struct {
	ID                   int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ContentVersion       int    `json:"content_version" gorm:"not null"`
	PaymentProvider      string `json:"payment_provider" gorm:"type:varchar(64);not null;index:idx_agent_adj_import_list,priority:1"`
	ProviderAccountScope string `json:"provider_account_scope" gorm:"type:varchar(128);not null"`
	ProviderProfile      string `json:"provider_profile" gorm:"type:varchar(64);not null"`
	ProviderReportID     string `json:"provider_report_id" gorm:"type:varchar(128);not null"`
	OriginalFileSHA256   string `json:"original_file_sha256" gorm:"type:char(64);not null"`
	ArtifactID           int64  `json:"-" gorm:"not null;index"`
	ArtifactContentType  string `json:"artifact_content_type" gorm:"type:varchar(64);not null"`
	ArtifactSize         int64  `json:"artifact_size" gorm:"not null"`
	DeclaredLineCount    int    `json:"declared_line_count" gorm:"not null"`
	CurrencyTotalCount   int    `json:"currency_total_count" gorm:"not null"`
	ContentSHA256        string `json:"content_sha256" gorm:"type:char(64);not null"`
	Status               string `json:"status" gorm:"type:varchar(16);not null;index:idx_agent_adj_import_list,priority:2"`
	SubmittedBy          string `json:"submitted_by" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_adj_import_retry,priority:1"`
	IdempotencyKey       string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_adj_import_retry,priority:2"`
	SubmittedAt          string `json:"submitted_at" gorm:"type:varchar(40);not null"`
	ReviewedBy           string `json:"reviewed_by" gorm:"type:varchar(128);not null"`
	ReviewedAt           string `json:"reviewed_at" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentAdjustmentImportReport) TableName() string {
	return "agent_payment_adjustment_import_reports"
}

// AgentPaymentAdjustmentReportBinding provides bidirectional, account-scoped
// report-id/original-file-hash immutability even under concurrent submissions.
type AgentPaymentAdjustmentReportBinding struct {
	ID                   int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	PaymentProvider      string `json:"-" gorm:"type:varchar(64);not null;uniqueIndex:ux_agent_adj_report_id,priority:1;uniqueIndex:ux_agent_adj_report_sha,priority:1"`
	ProviderAccountScope string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_adj_report_id,priority:2;uniqueIndex:ux_agent_adj_report_sha,priority:2"`
	ProviderReportID     string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_adj_report_id,priority:3"`
	OriginalFileSHA256   string `json:"-" gorm:"type:char(64);not null;uniqueIndex:ux_agent_adj_report_sha,priority:3"`
	BoundBy              string `json:"-" gorm:"type:varchar(128);not null"`
	BoundAt              string `json:"-" gorm:"type:varchar(40);not null"`
}

func (AgentPaymentAdjustmentReportBinding) TableName() string {
	return "agent_payment_adjustment_report_bindings"
}

type AgentPaymentAdjustmentImportTotal struct {
	ID                  int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ReportID            int64  `json:"-" gorm:"not null;uniqueIndex:ux_agent_adj_import_total,priority:1;index"`
	Currency            string `json:"currency" gorm:"type:varchar(16);not null;uniqueIndex:ux_agent_adj_import_total,priority:2"`
	LineCount           int    `json:"line_count" gorm:"not null"`
	ProviderGrossEffect string `json:"provider_gross_effect" gorm:"type:decimal(24,6);not null"`
	ProviderFeeEffect   string `json:"provider_fee_effect" gorm:"type:decimal(24,6);not null"`
	ProviderNetEffect   string `json:"provider_net_effect" gorm:"type:decimal(24,6);not null"`
}

func (AgentPaymentAdjustmentImportTotal) TableName() string {
	return "agent_payment_adjustment_import_totals"
}

type AgentPaymentAdjustmentImportLine struct {
	ID                           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ReportID                     int64  `json:"-" gorm:"not null;uniqueIndex:ux_agent_adj_import_line,priority:1;index"`
	Ordinal                      int    `json:"ordinal" gorm:"not null;uniqueIndex:ux_agent_adj_import_line,priority:2"`
	RowLocator                   string `json:"row_locator" gorm:"type:varchar(191);not null"`
	ArtifactOffset               int64  `json:"artifact_offset" gorm:"not null"`
	ArtifactLength               int64  `json:"artifact_length" gorm:"not null"`
	RowSHA256                    string `json:"row_sha256" gorm:"type:char(64);not null"`
	SourceOrderID                string `json:"source_order_id" gorm:"type:varchar(128);not null"`
	ProviderPaymentReference     string `json:"provider_payment_reference" gorm:"type:varchar(128);not null;index"`
	ProviderObjectType           string `json:"provider_object_type" gorm:"type:varchar(64);not null"`
	ProviderObjectID             string `json:"provider_object_id" gorm:"type:varchar(128);not null"`
	ProviderArtifactType         string `json:"provider_artifact_type" gorm:"type:varchar(64);not null"`
	ProviderArtifactID           string `json:"provider_artifact_id" gorm:"type:varchar(128);not null"`
	ProviderLifecycle            string `json:"provider_lifecycle" gorm:"type:varchar(64);not null"`
	AdjustmentStateVersion       int64  `json:"adjustment_state_version" gorm:"not null"`
	ReinstatesProviderArtifactID string `json:"reinstates_provider_artifact_id" gorm:"type:varchar(128);not null"`
	ProviderEffectCategory       string `json:"provider_effect_category" gorm:"type:varchar(16);not null"`
	ProviderGrossEffect          string `json:"provider_gross_effect" gorm:"type:decimal(24,6);not null"`
	ProviderFeeEffect            string `json:"provider_fee_effect" gorm:"type:decimal(24,6);not null"`
	ProviderNetEffect            string `json:"provider_net_effect" gorm:"type:decimal(24,6);not null"`
	Currency                     string `json:"currency" gorm:"type:varchar(16);not null"`
	AdjustedAt                   string `json:"adjusted_at" gorm:"type:varchar(40);not null"`
	FeeEvidenceReference         string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null"`
}

func (AgentPaymentAdjustmentImportLine) TableName() string {
	return "agent_payment_adjustment_import_lines"
}

// AgentPaymentSignedAdjustment is an immutable signed provider ledger fact.
// Signed effects obey gross - fee = net; restoration is represented by a new
// positive (or fee-only) fact linked to the reinstated provider artifact.
type AgentPaymentSignedAdjustment struct {
	ID                           int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	AdjustmentID                 string `json:"adjustment_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	AuthoritySource              string `json:"authority_source" gorm:"type:varchar(32);not null;uniqueIndex:ux_agent_signed_adj_authority,priority:1"`
	AuthorityRecordID            string `json:"authority_record_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_signed_adj_authority,priority:2"`
	ReportID                     int64  `json:"report_id" gorm:"not null;index"`
	ImportLineID                 int64  `json:"import_line_id" gorm:"not null;index"`
	PaymentReconciliationID      int64  `json:"payment_reconciliation_id" gorm:"not null;index"`
	GlobalPaymentID              string `json:"global_payment_id" gorm:"type:varchar(128);not null;index:idx_agent_signed_adj_payment_version,priority:1"`
	SourceOrderID                string `json:"source_order_id" gorm:"type:varchar(128);not null"`
	OrderVersion                 int64  `json:"order_version" gorm:"not null;index:idx_agent_signed_adj_payment_version,priority:2"`
	BusinessPeriod               string `json:"business_period" gorm:"type:char(7);not null;index"`
	PaymentProvider              string `json:"payment_provider" gorm:"type:varchar(64);not null;index"`
	ProviderAccountScope         string `json:"provider_account_scope" gorm:"type:varchar(128);not null"`
	ProviderPaymentReference     string `json:"provider_payment_reference" gorm:"type:varchar(128);not null"`
	ProviderObjectType           string `json:"provider_object_type" gorm:"type:varchar(64);not null"`
	ProviderObjectID             string `json:"provider_object_id" gorm:"type:varchar(128);not null"`
	ProviderArtifactType         string `json:"provider_artifact_type" gorm:"type:varchar(64);not null"`
	ProviderArtifactID           string `json:"provider_artifact_id" gorm:"type:varchar(128);not null"`
	ArtifactReferenceSHA256      string `json:"artifact_reference_sha256" gorm:"type:char(64);not null;uniqueIndex"`
	ProviderStateSHA256          string `json:"provider_state_sha256" gorm:"type:char(64);not null;uniqueIndex"`
	ProviderLifecycle            string `json:"provider_lifecycle" gorm:"type:varchar(64);not null"`
	AdjustmentStateVersion       int64  `json:"adjustment_state_version" gorm:"not null"`
	ReinstatesProviderArtifactID string `json:"reinstates_provider_artifact_id" gorm:"type:varchar(128);not null"`
	ReinstatesAdjustmentID       string `json:"reinstates_adjustment_id" gorm:"type:varchar(64);not null;index"`
	ProviderEffectCategory       string `json:"provider_effect_category" gorm:"type:varchar(16);not null"`
	ProviderGrossEffect          string `json:"provider_gross_effect" gorm:"type:decimal(24,6);not null"`
	ProviderFeeEffect            string `json:"provider_fee_effect" gorm:"type:decimal(24,6);not null"`
	ProviderNetEffect            string `json:"provider_net_effect" gorm:"type:decimal(24,6);not null"`
	NormalizedUEffect            string `json:"normalized_u_effect" gorm:"type:decimal(24,6);not null"`
	// Business*Effect is the rank/commission ledger projection. Version zero
	// rows predate split top-up pricing and intentionally fall back to the
	// provider effects above. Version one removes only the immutable platform
	// handling-fee share from gross; the actual provider fee remains unchanged.
	BusinessEffectVersion     int    `json:"business_effect_version" gorm:"not null;default:0"`
	BusinessGrossEffect       string `json:"business_gross_effect" gorm:"type:decimal(24,6);not null;default:0"`
	BusinessFeeEffect         string `json:"business_fee_effect" gorm:"type:decimal(24,6);not null;default:0"`
	BusinessNetEffect         string `json:"business_net_effect" gorm:"type:decimal(24,6);not null;default:0"`
	NormalizedBusinessUEffect string `json:"normalized_business_u_effect" gorm:"type:decimal(24,6);not null;default:0"`
	Currency                  string `json:"currency" gorm:"type:varchar(16);not null"`
	FxRate                    string `json:"fx_rate" gorm:"type:decimal(24,8);not null"`
	FeeEvidenceReference      string `json:"fee_evidence_reference" gorm:"type:varchar(128);not null"`
	EvidenceClaimID           int64  `json:"evidence_claim_id" gorm:"not null;index"`
	EvidenceArtifactSHA256    string `json:"evidence_artifact_sha256" gorm:"type:char(64);not null"`
	EvidenceLocator           string `json:"evidence_locator" gorm:"type:varchar(191);not null"`
	EvidenceByteOffset        int64  `json:"evidence_byte_offset" gorm:"not null"`
	EvidenceByteLength        int64  `json:"evidence_byte_length" gorm:"not null"`
	OriginalFileSHA256        string `json:"original_file_sha256" gorm:"type:char(64);not null"`
	RowLocator                string `json:"row_locator" gorm:"type:varchar(191);not null"`
	RowSHA256                 string `json:"row_sha256" gorm:"type:char(64);not null"`
	AdjustedAt                string `json:"adjusted_at" gorm:"type:varchar(40);not null"`
	PolicyStatus              string `json:"policy_status" gorm:"type:varchar(32);not null"`
	Active                    bool   `json:"active" gorm:"not null;index"`
	CreatedAt                 int64  `json:"created_at" gorm:"not null"`
}

func (AgentPaymentSignedAdjustment) TableName() string {
	return "agent_payment_signed_adjustments"
}

// AgentPaymentCorrectionRequest is a durable request for the asynchronous
// full-snapshot correction path. Approval only inserts it; it never performs
// ranking or commission work synchronously.
type AgentPaymentCorrectionRequest struct {
	ID                          int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	RequestID                   string `json:"request_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	AuthoritySource             string `json:"authority_source" gorm:"type:varchar(32);not null;uniqueIndex:ux_agent_correction_authority_period,priority:1"`
	AuthorityRequestID          string `json:"authority_request_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_correction_authority_period,priority:2"`
	Period                      string `json:"period" gorm:"type:char(7);not null;index:idx_agent_correction_ready,priority:2;uniqueIndex:ux_agent_correction_authority_period,priority:3"`
	ImportReportID              int64  `json:"import_report_id" gorm:"not null;index"`
	TriggeringAdjustmentStateID int64  `json:"triggering_adjustment_state_id" gorm:"not null"`
	Reason                      string `json:"reason" gorm:"type:varchar(64);not null"`
	EvidenceSHA256              string `json:"evidence_sha256" gorm:"type:char(64);not null"`
	RequestContentSHA256        string `json:"request_content_sha256" gorm:"type:char(64);not null"`
	Status                      string `json:"status" gorm:"type:varchar(24);not null;index:idx_agent_correction_ready,priority:1"`
	PolicyStatus                string `json:"policy_status" gorm:"type:varchar(32);not null"`
	TargetGeneration            int64  `json:"target_generation" gorm:"not null"`
	ManifestID                  int64  `json:"manifest_id" gorm:"not null"`
	Attempts                    int    `json:"attempts" gorm:"not null"`
	NextAttemptAt               int64  `json:"next_attempt_at" gorm:"not null;index:idx_agent_correction_ready,priority:3"`
	LockedBy                    string `json:"locked_by" gorm:"type:varchar(128);not null"`
	LockedUntil                 int64  `json:"locked_until" gorm:"not null;index"`
	LastError                   string `json:"last_error" gorm:"type:varchar(512);not null"`
	CreatedAt                   int64  `json:"created_at" gorm:"not null"`
	PublishedAt                 int64  `json:"published_at" gorm:"not null"`
}

func (AgentPaymentCorrectionRequest) TableName() string {
	return "agent_payment_correction_requests"
}

type AgentPaymentAdjustmentImportTotalInput struct {
	Currency            string `json:"currency"`
	LineCount           int    `json:"line_count"`
	ProviderGrossEffect string `json:"provider_gross_effect"`
	ProviderFeeEffect   string `json:"provider_fee_effect"`
	ProviderNetEffect   string `json:"provider_net_effect"`
}

type AgentPaymentAdjustmentImportLineInput struct {
	RowLocator                   string `json:"row_locator"`
	ArtifactOffset               int64  `json:"artifact_offset"`
	ArtifactLength               int64  `json:"artifact_length"`
	RowSHA256                    string `json:"row_sha256,omitempty"`
	SourceOrderID                string `json:"source_order_id"`
	ProviderPaymentReference     string `json:"provider_payment_reference"`
	ProviderObjectType           string `json:"provider_object_type"`
	ProviderObjectID             string `json:"provider_object_id"`
	ProviderArtifactType         string `json:"provider_artifact_type"`
	ProviderArtifactID           string `json:"provider_artifact_id"`
	ProviderLifecycle            string `json:"provider_lifecycle"`
	AdjustmentStateVersion       int64  `json:"adjustment_state_version"`
	ReinstatesProviderArtifactID string `json:"reinstates_provider_artifact_id"`
	ProviderEffectCategory       string `json:"provider_effect_category"`
	ProviderGrossEffect          string `json:"provider_gross_effect"`
	ProviderFeeEffect            string `json:"provider_fee_effect"`
	ProviderNetEffect            string `json:"provider_net_effect"`
	Currency                     string `json:"currency"`
	AdjustedAt                   string `json:"adjusted_at"`
	FeeEvidenceReference         string `json:"fee_evidence_reference"`
}

type AgentPaymentAdjustmentImportSubmission struct {
	PaymentProvider      string
	ProviderAccountScope string
	ProviderProfile      string
	ProviderReportID     string
	OriginalFileSHA256   string
	ArtifactContentType  string
	ArtifactSize         int64
	Artifact             AgentPaymentReportArtifactInput
	DeclaredLineCount    int
	CurrencyTotals       []AgentPaymentAdjustmentImportTotalInput
	Lines                []AgentPaymentAdjustmentImportLineInput
	SubmittedBy          string
	IdempotencyKey       string
	Audit                AgentFinancialAuditContext
}

type AgentPaymentAdjustmentImportDetail struct {
	Report         AgentPaymentAdjustmentImportReport  `json:"report"`
	CurrencyTotals []AgentPaymentAdjustmentImportTotal `json:"currency_totals"`
	Lines          []AgentPaymentAdjustmentImportLine  `json:"lines"`
}

type agentPaymentAdjustmentImportCanonicalContent struct {
	ContentVersion       int                                      `json:"content_version"`
	PaymentProvider      string                                   `json:"payment_provider"`
	ProviderAccountScope string                                   `json:"provider_account_scope"`
	ProviderProfile      string                                   `json:"provider_profile"`
	ProviderReportID     string                                   `json:"provider_report_id"`
	OriginalFileSHA256   string                                   `json:"original_file_sha256"`
	ArtifactContentType  string                                   `json:"artifact_content_type"`
	ArtifactSize         int64                                    `json:"artifact_size"`
	DeclaredLineCount    int                                      `json:"declared_line_count"`
	CurrencyTotals       []AgentPaymentAdjustmentImportTotalInput `json:"currency_totals"`
	Lines                []AgentPaymentAdjustmentImportLineInput  `json:"lines"`
	SubmittedBy          string                                   `json:"submitted_by"`
	IdempotencyKey       string                                   `json:"idempotency_key"`
}

func configuredAgentAdjustmentImportProfile(provider, accountScope, profile string) bool {
	return configuredAgentImportProfile(agentAdjustmentImportProfileEnv, provider, accountScope, profile)
}

func validAgentAdjustmentImportText(value string, maximum int) bool {
	value = strings.TrimSpace(value)
	return value != "" && len(value) <= maximum && strings.IndexFunc(value, unicode.IsControl) < 0
}

func validAgentProviderEffectCategory(value string) bool {
	switch value {
	case AgentProviderEffectRefund, AgentProviderEffectChargeback, AgentProviderEffectFee:
		return true
	default:
		return false
	}
}

func agentAdjustmentArtifactReferenceSHA(provider, scope, artifactID string) string {
	digest := sha256.Sum256([]byte(provider + "\x00" + scope + "\x00" + artifactID))
	return hex.EncodeToString(digest[:])
}

func agentAdjustmentProviderStateSHA(provider, scope, objectType, objectID string, stateVersion int64) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", provider, scope, objectType, objectID, stateVersion)))
	return hex.EncodeToString(digest[:])
}

func agentSignedAdjustmentID(provider, scope string, line AgentPaymentAdjustmentImportLine) string {
	digest := sha256.Sum256([]byte(strings.Join([]string{
		provider, scope, line.ProviderArtifactType, line.ProviderArtifactID,
		line.ProviderObjectType, line.ProviderObjectID, fmt.Sprintf("%d", line.AdjustmentStateVersion), line.RowSHA256,
	}, "\x00")))
	return "adj2_" + hex.EncodeToString(digest[:])[:48]
}

func normalizeAgentPaymentAdjustmentImport(
	input AgentPaymentAdjustmentImportSubmission,
	enforceConfiguredProfile bool,
) (*AgentPaymentAdjustmentImportReport, []AgentPaymentAdjustmentImportTotal, []AgentPaymentAdjustmentImportLine, string, error) {
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	scope := strings.TrimSpace(input.ProviderAccountScope)
	profile := strings.TrimSpace(input.ProviderProfile)
	reportID := strings.TrimSpace(input.ProviderReportID)
	fileSHA := strings.ToLower(strings.TrimSpace(input.OriginalFileSHA256))
	artifactContentType := strings.ToLower(strings.TrimSpace(input.ArtifactContentType))
	submittedBy := strings.TrimSpace(input.SubmittedBy)
	idempotencyKey := strings.TrimSpace(input.IdempotencyKey)
	if provider == PaymentProviderStripe {
		return nil, nil, nil, "", errors.New("Stripe adjustments must be obtained from the Stripe API")
	}
	if !agentManualSettlementImportProvider(provider) {
		return nil, nil, nil, "", errors.New("adjustment import provider is invalid")
	}
	if !validProviderReference(scope) || !validProviderReference(profile) {
		return nil, nil, nil, "", errors.New("adjustment import provider scope or profile is invalid")
	}
	if enforceConfiguredProfile && !configuredAgentAdjustmentImportProfile(provider, scope, profile) {
		return nil, nil, nil, "", errors.New("adjustment import provider scope/profile is disabled")
	}
	if !validProviderReference(reportID) || !lowerHexSHA256Pattern.MatchString(fileSHA) ||
		input.ArtifactSize <= 0 || input.ArtifactSize > AgentAccountingArtifactMaximumDecodedBytes {
		return nil, nil, nil, "", errors.New("adjustment import report identity is invalid")
	}
	if _, ok := allowedAgentAccountingArtifactContentTypes[artifactContentType]; !ok {
		return nil, nil, nil, "", errors.New("adjustment import artifact content type is invalid")
	}
	if !validAgentSettlementRootIdentity(submittedBy) || !validProviderReference(idempotencyKey) {
		return nil, nil, nil, "", errors.New("adjustment import maker or idempotency key is invalid")
	}
	if input.DeclaredLineCount < 1 || input.DeclaredLineCount > AgentAdjustmentImportMaximumLines ||
		len(input.Lines) != input.DeclaredLineCount || len(input.CurrencyTotals) < 1 || len(input.CurrencyTotals) > 64 {
		return nil, nil, nil, "", errors.New("adjustment import declared line count is invalid")
	}

	totals := make([]AgentPaymentAdjustmentImportTotal, len(input.CurrencyTotals))
	seenCurrencies := make(map[string]struct{}, len(totals))
	for index, raw := range input.CurrencyTotals {
		currency := strings.ToUpper(strings.TrimSpace(raw.Currency))
		gross, grossErr := parseFinancialDecimal(raw.ProviderGrossEffect, 6)
		fee, feeErr := parseFinancialDecimal(raw.ProviderFeeEffect, 6)
		net, netErr := parseFinancialDecimal(raw.ProviderNetEffect, 6)
		if !paymentCurrencyPattern.MatchString(currency) || raw.LineCount < 1 ||
			grossErr != nil || feeErr != nil || netErr != nil || !gross.Sub(fee).Equal(net) {
			return nil, nil, nil, "", errors.New("adjustment import currency total is invalid")
		}
		if _, duplicate := seenCurrencies[currency]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains a duplicate currency total")
		}
		seenCurrencies[currency] = struct{}{}
		totals[index] = AgentPaymentAdjustmentImportTotal{
			Currency: currency, LineCount: raw.LineCount,
			ProviderGrossEffect: gross.StringFixed(6), ProviderFeeEffect: fee.StringFixed(6), ProviderNetEffect: net.StringFixed(6),
		}
	}
	sort.Slice(totals, func(i, j int) bool { return totals[i].Currency < totals[j].Currency })

	lines := make([]AgentPaymentAdjustmentImportLine, len(input.Lines))
	seenLocators := make(map[string]struct{}, len(lines))
	seenRanges := make(map[string]struct{}, len(lines))
	seenArtifacts := make(map[string]struct{}, len(lines))
	seenStates := make(map[string]struct{}, len(lines))
	seenEvidence := make(map[string]struct{}, len(lines))
	nowLimit := time.Now().UTC().Add(10 * time.Minute)
	for index, raw := range input.Lines {
		rowLocator := strings.TrimSpace(raw.RowLocator)
		rowSHA := strings.ToLower(strings.TrimSpace(raw.RowSHA256))
		sourceOrderID := strings.TrimSpace(raw.SourceOrderID)
		paymentReference := strings.TrimSpace(raw.ProviderPaymentReference)
		objectType := strings.TrimSpace(raw.ProviderObjectType)
		objectID := strings.TrimSpace(raw.ProviderObjectID)
		artifactType := strings.TrimSpace(raw.ProviderArtifactType)
		artifactID := strings.TrimSpace(raw.ProviderArtifactID)
		lifecycle := strings.TrimSpace(raw.ProviderLifecycle)
		reinstatesID := strings.TrimSpace(raw.ReinstatesProviderArtifactID)
		category := strings.ToLower(strings.TrimSpace(raw.ProviderEffectCategory))
		currency := strings.ToUpper(strings.TrimSpace(raw.Currency))
		evidence := strings.TrimSpace(raw.FeeEvidenceReference)
		adjustedAtText := strings.TrimSpace(raw.AdjustedAt)
		adjustedAt, adjustedErr := time.Parse(time.RFC3339Nano, adjustedAtText)
		gross, grossErr := parseFinancialDecimal(raw.ProviderGrossEffect, 6)
		fee, feeErr := parseFinancialDecimal(raw.ProviderFeeEffect, 6)
		net, netErr := parseFinancialDecimal(raw.ProviderNetEffect, 6)
		if !validAgentAdjustmentImportText(rowLocator, 191) || raw.ArtifactOffset < 0 || raw.ArtifactLength <= 0 ||
			raw.ArtifactOffset > input.ArtifactSize || raw.ArtifactLength > input.ArtifactSize-raw.ArtifactOffset ||
			!lowerHexSHA256Pattern.MatchString(rowSHA) ||
			!validAgentSettlementSourceOrderID(sourceOrderID) || !validProviderReference(paymentReference) ||
			!validProviderReference(objectType) || !validProviderReference(objectID) ||
			!validProviderReference(artifactType) || !validProviderReference(artifactID) ||
			!validAgentAdjustmentImportText(lifecycle, 64) || raw.AdjustmentStateVersion < 1 ||
			(reinstatesID != "" && !validProviderReference(reinstatesID)) || !validAgentProviderEffectCategory(category) ||
			grossErr != nil || feeErr != nil || netErr != nil || !gross.Sub(fee).Equal(net) ||
			(gross.IsZero() && fee.IsZero() && net.IsZero()) ||
			((gross.IsPositive() || net.IsPositive()) && reinstatesID == "") ||
			(category == AgentProviderEffectFee && !gross.IsZero()) ||
			!paymentCurrencyPattern.MatchString(currency) || !validFeeEvidenceReference(provider, evidence) ||
			adjustedErr != nil || adjustedAt.Location() != time.UTC || utcMicrosecondText(adjustedAt) != adjustedAtText || adjustedAt.After(nowLimit) {
			return nil, nil, nil, "", fmt.Errorf("adjustment import row %q is invalid", rowLocator)
		}
		artifactKey := artifactID
		rangeKey := fmt.Sprintf("%d:%d", raw.ArtifactOffset, raw.ArtifactLength)
		stateKey := objectType + "\x00" + objectID + "\x00" + fmt.Sprintf("%d", raw.AdjustmentStateVersion)
		if _, duplicate := seenLocators[rowLocator]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains a duplicate row locator")
		}
		if _, duplicate := seenRanges[rangeKey]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains a duplicate artifact byte range")
		}
		if _, duplicate := seenArtifacts[artifactKey]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains a duplicate provider artifact")
		}
		if _, duplicate := seenStates[stateKey]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains a duplicate provider object state")
		}
		if _, duplicate := seenEvidence[evidence]; duplicate {
			return nil, nil, nil, "", errors.New("adjustment import contains reused provider evidence")
		}
		seenLocators[rowLocator] = struct{}{}
		seenRanges[rangeKey] = struct{}{}
		seenArtifacts[artifactKey] = struct{}{}
		seenStates[stateKey] = struct{}{}
		seenEvidence[evidence] = struct{}{}
		lines[index] = AgentPaymentAdjustmentImportLine{
			RowLocator: rowLocator, ArtifactOffset: raw.ArtifactOffset,
			ArtifactLength: raw.ArtifactLength, RowSHA256: rowSHA, SourceOrderID: sourceOrderID,
			ProviderPaymentReference: paymentReference, ProviderObjectType: objectType, ProviderObjectID: objectID,
			ProviderArtifactType: artifactType, ProviderArtifactID: artifactID, ProviderLifecycle: lifecycle,
			AdjustmentStateVersion: raw.AdjustmentStateVersion, ReinstatesProviderArtifactID: reinstatesID,
			ProviderEffectCategory: category, ProviderGrossEffect: gross.StringFixed(6),
			ProviderFeeEffect: fee.StringFixed(6), ProviderNetEffect: net.StringFixed(6), Currency: currency,
			AdjustedAt: adjustedAtText, FeeEvidenceReference: evidence,
		}
	}
	sort.Slice(lines, func(i, j int) bool {
		if lines[i].RowLocator == lines[j].RowLocator {
			return lines[i].ProviderArtifactID < lines[j].ProviderArtifactID
		}
		return lines[i].RowLocator < lines[j].RowLocator
	})
	for index := range lines {
		lines[index].Ordinal = index + 1
	}

	type aggregate struct {
		count int
		gross decimal.Decimal
		fee   decimal.Decimal
		net   decimal.Decimal
	}
	aggregates := make(map[string]aggregate, len(totals))
	for _, line := range lines {
		item := aggregates[line.Currency]
		item.count++
		item.gross = item.gross.Add(decimal.RequireFromString(line.ProviderGrossEffect))
		item.fee = item.fee.Add(decimal.RequireFromString(line.ProviderFeeEffect))
		item.net = item.net.Add(decimal.RequireFromString(line.ProviderNetEffect))
		aggregates[line.Currency] = item
	}
	if len(aggregates) != len(totals) {
		return nil, nil, nil, "", errors.New("adjustment import declared currency totals do not cover all lines")
	}
	for _, total := range totals {
		actual, ok := aggregates[total.Currency]
		if !ok || actual.count != total.LineCount || actual.count < 1 ||
			!actual.gross.Equal(decimal.RequireFromString(total.ProviderGrossEffect)) ||
			!actual.fee.Equal(decimal.RequireFromString(total.ProviderFeeEffect)) ||
			!actual.net.Equal(decimal.RequireFromString(total.ProviderNetEffect)) {
			return nil, nil, nil, "", errors.New("adjustment import declared currency totals do not close")
		}
	}

	canonicalTotals := make([]AgentPaymentAdjustmentImportTotalInput, len(totals))
	for index, total := range totals {
		canonicalTotals[index] = AgentPaymentAdjustmentImportTotalInput{
			Currency: total.Currency, LineCount: total.LineCount, ProviderGrossEffect: total.ProviderGrossEffect,
			ProviderFeeEffect: total.ProviderFeeEffect, ProviderNetEffect: total.ProviderNetEffect,
		}
	}
	canonicalLines := make([]AgentPaymentAdjustmentImportLineInput, len(lines))
	for index, line := range lines {
		canonicalLines[index] = adjustmentImportLineInput(line)
	}
	content := agentPaymentAdjustmentImportCanonicalContent{
		ContentVersion: agentAdjustmentImportContentVersion, PaymentProvider: provider,
		ProviderAccountScope: scope, ProviderProfile: profile, ProviderReportID: reportID,
		OriginalFileSHA256: fileSHA, ArtifactContentType: artifactContentType,
		ArtifactSize: input.ArtifactSize, DeclaredLineCount: input.DeclaredLineCount,
		CurrencyTotals: canonicalTotals, Lines: canonicalLines, SubmittedBy: submittedBy, IdempotencyKey: idempotencyKey,
	}
	canonical, err := common.Marshal(content)
	if err != nil {
		return nil, nil, nil, "", err
	}
	digest := sha256.Sum256(canonical)
	report := &AgentPaymentAdjustmentImportReport{
		ContentVersion: agentAdjustmentImportContentVersion, PaymentProvider: provider,
		ProviderAccountScope: scope, ProviderProfile: profile, ProviderReportID: reportID,
		OriginalFileSHA256: fileSHA, ArtifactContentType: artifactContentType,
		ArtifactSize: input.ArtifactSize, DeclaredLineCount: len(lines), CurrencyTotalCount: len(totals),
		SubmittedBy: submittedBy, IdempotencyKey: idempotencyKey,
	}
	return report, totals, lines, hex.EncodeToString(digest[:]), nil
}

func adjustmentImportLineInput(line AgentPaymentAdjustmentImportLine) AgentPaymentAdjustmentImportLineInput {
	return AgentPaymentAdjustmentImportLineInput{
		RowLocator: line.RowLocator, ArtifactOffset: line.ArtifactOffset,
		ArtifactLength: line.ArtifactLength, RowSHA256: line.RowSHA256, SourceOrderID: line.SourceOrderID,
		ProviderPaymentReference: line.ProviderPaymentReference, ProviderObjectType: line.ProviderObjectType,
		ProviderObjectID: line.ProviderObjectID, ProviderArtifactType: line.ProviderArtifactType,
		ProviderArtifactID: line.ProviderArtifactID, ProviderLifecycle: line.ProviderLifecycle,
		AdjustmentStateVersion:       line.AdjustmentStateVersion,
		ReinstatesProviderArtifactID: line.ReinstatesProviderArtifactID,
		ProviderEffectCategory:       line.ProviderEffectCategory, ProviderGrossEffect: line.ProviderGrossEffect,
		ProviderFeeEffect: line.ProviderFeeEffect, ProviderNetEffect: line.ProviderNetEffect,
		Currency: line.Currency, AdjustedAt: line.AdjustedAt, FeeEvidenceReference: line.FeeEvidenceReference,
	}
}

func SubmitAgentPaymentAdjustmentImport(input AgentPaymentAdjustmentImportSubmission) (*AgentPaymentAdjustmentImportReport, error) {
	provider := strings.ToLower(strings.TrimSpace(input.PaymentProvider))
	if provider == PaymentProviderStripe {
		return nil, agentAccountingValidationError(errors.New("Stripe adjustments must be obtained from the Stripe API"))
	}
	if !agentManualSettlementImportProvider(provider) {
		return nil, agentAccountingValidationError(errors.New("adjustment import provider is invalid"))
	}
	if !configuredAgentAdjustmentImportProfile(provider, input.ProviderAccountScope, input.ProviderProfile) {
		return nil, agentAccountingValidationError(errors.New("adjustment import provider scope/profile is disabled"))
	}
	preparedArtifact, err := prepareAgentPaymentReportArtifact(
		AgentAccountingArtifactKindAdjustment,
		input.PaymentProvider,
		input.ProviderAccountScope,
		input.ProviderReportID,
		input.SubmittedBy,
		input.Artifact,
	)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	input.OriginalFileSHA256 = preparedArtifact.record.OriginalSHA256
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
	report, totals, lines, digest, err := normalizeAgentPaymentAdjustmentImport(input, true)
	if err != nil {
		return nil, agentAccountingValidationError(err)
	}
	report.ContentSHA256 = digest
	report.Status = AgentAdjustmentImportStatusSubmitted
	report.SubmittedAt = utcMicrosecondText(time.Now())
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionAdjustmentImportSubmit, Actor: report.SubmittedBy,
		ResourceType: "adjustment_import", PaymentProvider: report.PaymentProvider,
		ProviderAccountScope: report.ProviderAccountScope, ContentSHA256: digest,
		EvidenceSHA256: report.OriginalFileSHA256, Maker: report.SubmittedBy,
		Context: input.Audit,
	}

	var result AgentPaymentAdjustmentImportReport
	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing AgentPaymentAdjustmentImportReport
		query := tx.Where("submitted_by = ? AND idempotency_key = ?", report.SubmittedBy, report.IdempotencyKey)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		lookup := query.First(&existing).Error
		if lookup == nil {
			if existing.ContentSHA256 != digest {
				return ErrAgentAdjustmentImportConflict
			}
			if _, _, verifyErr := loadAndVerifyAgentPaymentAdjustmentImportTx(tx, &existing, false); verifyErr != nil {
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

		binding := &AgentPaymentAdjustmentReportBinding{
			PaymentProvider: report.PaymentProvider, ProviderAccountScope: report.ProviderAccountScope,
			ProviderReportID: report.ProviderReportID, OriginalFileSHA256: report.OriginalFileSHA256,
			BoundBy: report.SubmittedBy, BoundAt: report.SubmittedAt,
		}
		bindingCreate := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(binding)
		if bindingCreate.Error != nil {
			return bindingCreate.Error
		}
		var byID AgentPaymentAdjustmentReportBinding
		bindingQuery := tx.Where(
			"payment_provider = ? AND provider_account_scope = ? AND provider_report_id = ?",
			report.PaymentProvider, report.ProviderAccountScope, report.ProviderReportID,
		)
		if tx.Dialector.Name() != "sqlite" {
			bindingQuery = bindingQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		byIDErr := bindingQuery.First(&byID).Error
		if byIDErr != nil && !errors.Is(byIDErr, gorm.ErrRecordNotFound) {
			return byIDErr
		}
		var bySHA AgentPaymentAdjustmentReportBinding
		bindingQuery = tx.Where(
			"payment_provider = ? AND provider_account_scope = ? AND original_file_sha256 = ?",
			report.PaymentProvider, report.ProviderAccountScope, report.OriginalFileSHA256,
		)
		if tx.Dialector.Name() != "sqlite" {
			bindingQuery = bindingQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		bySHAErr := bindingQuery.First(&bySHA).Error
		if bySHAErr != nil && !errors.Is(bySHAErr, gorm.ErrRecordNotFound) {
			return bySHAErr
		}
		if byIDErr != nil || bySHAErr != nil || byID.OriginalFileSHA256 != report.OriginalFileSHA256 || bySHA.ProviderReportID != report.ProviderReportID {
			return ErrAgentAdjustmentImportConflict
		}
		if bindingCreate.RowsAffected != 1 {
			return fmt.Errorf("%w: provider report was already submitted", ErrAgentAdjustmentImportConflict)
		}
		artifact, artifactErr := storeAgentPaymentReportArtifactTx(tx, preparedArtifact)
		if artifactErr != nil {
			return artifactErr
		}
		report.ArtifactID = artifact.ID

		if err := tx.Create(report).Error; err != nil {
			return err
		}
		for index := range totals {
			totals[index].ReportID = report.ID
		}
		for index := range lines {
			lines[index].ReportID = report.ID
		}
		if err := tx.CreateInBatches(&totals, 64).Error; err != nil {
			return err
		}
		if err := tx.CreateInBatches(&lines, 100).Error; err != nil {
			return err
		}
		auditInput.ResourceID = report.ID
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
			return err
		}
		result = *report
		return nil
	})
	if err == nil {
		return &result, nil
	}

	// A concurrent identical retry can commit between the initial lookup and
	// our insert. It is accepted only after full immutable-content verification.
	var existing AgentPaymentAdjustmentImportReport
	if lookup := DB.Where("submitted_by = ? AND idempotency_key = ?", report.SubmittedBy, report.IdempotencyKey).
		First(&existing).Error; lookup == nil {
		if existing.ContentSHA256 == digest {
			verifyErr := DB.Transaction(func(tx *gorm.DB) error {
				var locked AgentPaymentAdjustmentImportReport
				query := tx.Where("id = ?", existing.ID)
				if tx.Dialector.Name() != "sqlite" {
					query = query.Clauses(clause.Locking{Strength: "UPDATE"})
				}
				if err := query.First(&locked).Error; err != nil {
					return err
				}
				if locked.ContentSHA256 != digest {
					return ErrAgentAdjustmentImportConflict
				}
				if _, _, err := loadAndVerifyAgentPaymentAdjustmentImportTx(tx, &locked, false); err != nil {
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
		return nil, ErrAgentAdjustmentImportConflict
	}
	if errors.Is(err, ErrAgentAdjustmentImportConflict) || errors.Is(err, ErrAgentPaymentEvidenceConflict) ||
		errors.Is(err, ErrAgentPaymentPeriodConflict) {
		auditInput.Outcome = AgentFinancialAuditOutcomeConflict
		auditInput.ConflictCode = "immutable_conflict"
		if auditErr := persistAgentFinancialConflictAudit(auditInput); auditErr != nil {
			return nil, fmt.Errorf("adjustment import conflict audit persistence failed: %w", auditErr)
		}
	}
	return nil, err
}

func ListAgentPaymentAdjustmentImports(provider string, beforeID int64, limit int) ([]AgentPaymentAdjustmentImportReport, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider != "" && !agentManualSettlementImportProvider(provider) {
		return nil, agentAccountingValidationError(errors.New("adjustment import provider is invalid"))
	}
	if beforeID < 0 {
		return nil, agentAccountingValidationError(errors.New("adjustment import cursor is invalid"))
	}
	if limit <= 0 {
		limit = 50
	}
	if limit > 100 {
		return nil, agentAccountingValidationError(errors.New("adjustment import list limit is too large"))
	}
	query := DB.Model(&AgentPaymentAdjustmentImportReport{})
	if provider != "" {
		query = query.Where("payment_provider = ?", provider)
	}
	if beforeID > 0 {
		query = query.Where("id < ?", beforeID)
	}
	var reports []AgentPaymentAdjustmentImportReport
	if err := query.Order("id desc").Limit(limit).Find(&reports).Error; err != nil {
		return nil, err
	}
	return reports, nil
}

func GetAgentPaymentAdjustmentImport(id int64) (*AgentPaymentAdjustmentImportDetail, error) {
	if id <= 0 {
		return nil, agentAccountingValidationError(errors.New("adjustment import id is invalid"))
	}
	var detail AgentPaymentAdjustmentImportDetail
	err := DB.Transaction(func(tx *gorm.DB) error {
		var report AgentPaymentAdjustmentImportReport
		if err := tx.Where("id = ?", id).First(&report).Error; err != nil {
			return err
		}
		totals, lines, err := loadAndVerifyAgentPaymentAdjustmentImportTx(tx, &report, false)
		if err != nil {
			return err
		}
		detail = AgentPaymentAdjustmentImportDetail{Report: report, CurrencyTotals: totals, Lines: lines}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &detail, nil
}

func loadAndVerifyAgentPaymentAdjustmentImportTx(
	tx *gorm.DB,
	report *AgentPaymentAdjustmentImportReport,
	lock bool,
) ([]AgentPaymentAdjustmentImportTotal, []AgentPaymentAdjustmentImportLine, error) {
	if tx == nil || report == nil || report.ID <= 0 || report.ContentVersion != agentAdjustmentImportContentVersion ||
		report.DeclaredLineCount < 1 || report.DeclaredLineCount > AgentAdjustmentImportMaximumLines ||
		report.CurrencyTotalCount < 1 || report.CurrencyTotalCount > 64 || report.ArtifactID <= 0 ||
		report.ArtifactSize <= 0 || report.ArtifactSize > AgentAccountingArtifactMaximumDecodedBytes ||
		!lowerHexSHA256Pattern.MatchString(report.ContentSHA256) {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	submittedAt, submittedErr := time.Parse(time.RFC3339Nano, report.SubmittedAt)
	if submittedErr != nil || submittedAt.Location() != time.UTC || utcMicrosecondText(submittedAt) != report.SubmittedAt {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	switch report.Status {
	case AgentAdjustmentImportStatusSubmitted:
		if report.ReviewedBy != "" || report.ReviewedAt != "" {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
	case AgentAdjustmentImportStatusApproved:
		reviewedAt, reviewedErr := time.Parse(time.RFC3339Nano, report.ReviewedAt)
		if !validAgentSettlementRootIdentity(report.ReviewedBy) || report.ReviewedBy == report.SubmittedBy ||
			reviewedErr != nil || reviewedAt.Location() != time.UTC || utcMicrosecondText(reviewedAt) != report.ReviewedAt ||
			reviewedAt.Before(submittedAt) {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
	default:
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	var binding AgentPaymentAdjustmentReportBinding
	if err := tx.Where(
		"payment_provider = ? AND provider_account_scope = ? AND provider_report_id = ? AND original_file_sha256 = ?",
		report.PaymentProvider, report.ProviderAccountScope, report.ProviderReportID, report.OriginalFileSHA256,
	).First(&binding).Error; err != nil {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	_, artifactBytes, artifactErr := loadAndVerifyAgentPaymentReportArtifactTx(
		tx, report.ArtifactID, AgentAccountingArtifactKindAdjustment,
		report.PaymentProvider, report.ProviderAccountScope, report.ProviderReportID,
		report.OriginalFileSHA256, report.ArtifactContentType, report.ArtifactSize, lock,
	)
	if artifactErr != nil {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}

	var totals []AgentPaymentAdjustmentImportTotal
	totalQuery := tx.Where("report_id = ?", report.ID).Order("currency asc")
	if lock && tx.Dialector.Name() != "sqlite" {
		totalQuery = totalQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := totalQuery.Find(&totals).Error; err != nil {
		return nil, nil, err
	}
	var lines []AgentPaymentAdjustmentImportLine
	lineQuery := tx.Where("report_id = ?", report.ID).Order("ordinal asc")
	if lock && tx.Dialector.Name() != "sqlite" {
		lineQuery = lineQuery.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := lineQuery.Find(&lines).Error; err != nil {
		return nil, nil, err
	}
	if len(totals) != report.CurrencyTotalCount || len(lines) != report.DeclaredLineCount {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	inputTotals := make([]AgentPaymentAdjustmentImportTotalInput, len(totals))
	for index := range totals {
		if totals[index].ReportID != report.ID {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
		inputTotals[index] = AgentPaymentAdjustmentImportTotalInput{
			Currency: totals[index].Currency, LineCount: totals[index].LineCount,
			ProviderGrossEffect: totals[index].ProviderGrossEffect,
			ProviderFeeEffect:   totals[index].ProviderFeeEffect,
			ProviderNetEffect:   totals[index].ProviderNetEffect,
		}
	}
	inputLines := make([]AgentPaymentAdjustmentImportLineInput, len(lines))
	for index := range lines {
		if lines[index].ReportID != report.ID || lines[index].Ordinal != index+1 {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
		inputLines[index] = adjustmentImportLineInput(lines[index])
	}
	normalizedReport, normalizedTotals, normalizedLines, digest, err := normalizeAgentPaymentAdjustmentImport(
		AgentPaymentAdjustmentImportSubmission{
			PaymentProvider: report.PaymentProvider, ProviderAccountScope: report.ProviderAccountScope,
			ProviderProfile: report.ProviderProfile, ProviderReportID: report.ProviderReportID,
			OriginalFileSHA256: report.OriginalFileSHA256, ArtifactContentType: report.ArtifactContentType,
			ArtifactSize: report.ArtifactSize, DeclaredLineCount: report.DeclaredLineCount,
			CurrencyTotals: inputTotals, Lines: inputLines, SubmittedBy: report.SubmittedBy,
			IdempotencyKey: report.IdempotencyKey,
		}, false,
	)
	if err != nil || digest != report.ContentSHA256 || normalizedReport.CurrencyTotalCount != report.CurrencyTotalCount {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	for index := range totals {
		totals[index].ProviderGrossEffect = normalizedTotals[index].ProviderGrossEffect
		totals[index].ProviderFeeEffect = normalizedTotals[index].ProviderFeeEffect
		totals[index].ProviderNetEffect = normalizedTotals[index].ProviderNetEffect
		if totals[index].Currency != normalizedTotals[index].Currency || totals[index].LineCount != normalizedTotals[index].LineCount {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
	}
	for index := range lines {
		expected := normalizedLines[index]
		actual := lines[index]
		actualInput := adjustmentImportLineInput(actual)
		expectedInput := adjustmentImportLineInput(expected)
		actualInput.ProviderGrossEffect = expectedInput.ProviderGrossEffect
		actualInput.ProviderFeeEffect = expectedInput.ProviderFeeEffect
		actualInput.ProviderNetEffect = expectedInput.ProviderNetEffect
		if actual.Ordinal != expected.Ordinal || actualInput != expectedInput {
			return nil, nil, ErrAgentAdjustmentImportConflict
		}
		lines[index].ProviderGrossEffect = expected.ProviderGrossEffect
		lines[index].ProviderFeeEffect = expected.ProviderFeeEffect
		lines[index].ProviderNetEffect = expected.ProviderNetEffect
	}
	bindings := make([]agentPaymentArtifactRowBinding, len(lines))
	for index := range lines {
		bindings[index] = agentPaymentArtifactRowBinding{
			Locator: lines[index].RowLocator, Offset: lines[index].ArtifactOffset,
			Length: lines[index].ArtifactLength, SHA256: lines[index].RowSHA256,
		}
	}
	if err := verifyAgentPaymentArtifactRowBindings(artifactBytes, bindings); err != nil {
		return nil, nil, ErrAgentAdjustmentImportConflict
	}
	return totals, lines, nil
}

type resolvedAgentAdjustmentImportLine struct {
	line                  AgentPaymentAdjustmentImportLine
	parent                *AgentPaymentReconciliation
	period                string
	adjustedAt            time.Time
	gross                 decimal.Decimal
	fee                   decimal.Decimal
	net                   decimal.Decimal
	fxRate                decimal.Decimal
	normalized            decimal.Decimal
	businessEffectVersion int
	businessGross         decimal.Decimal
	businessFee           decimal.Decimal
	businessNet           decimal.Decimal
	businessNormalized    decimal.Decimal
	adjustmentID          string
	artifactSHA           string
	stateSHA              string
	reinstatesID          string
	orderVersion          int64
	policyStatus          string
	persistedState        *AgentPaymentSignedAdjustment
}

func ApproveAgentPaymentAdjustmentImport(id int64, reviewedBy string) (*AgentPaymentAdjustmentImportDetail, error) {
	return ApproveAgentPaymentAdjustmentImportWithAudit(id, reviewedBy, AgentFinancialAuditContext{})
}

func ApproveAgentPaymentAdjustmentImportWithAudit(
	id int64,
	reviewedBy string,
	auditContext AgentFinancialAuditContext,
) (*AgentPaymentAdjustmentImportDetail, error) {
	reviewedBy = strings.TrimSpace(reviewedBy)
	if id <= 0 || !validAgentSettlementRootIdentity(reviewedBy) {
		return nil, agentAccountingValidationError(errors.New("adjustment import reviewer is invalid"))
	}
	var detail AgentPaymentAdjustmentImportDetail
	auditInput := agentFinancialAuditInput{
		Action: AgentFinancialAuditActionAdjustmentImportApprove, Actor: reviewedBy,
		ResourceType: "adjustment_import", ResourceID: id, Reviewer: reviewedBy, Context: auditContext,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		var report AgentPaymentAdjustmentImportReport
		reportQuery := tx.Where("id = ?", id)
		if tx.Dialector.Name() != "sqlite" {
			reportQuery = reportQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := reportQuery.First(&report).Error; err != nil {
			return err
		}
		auditInput.PaymentProvider = report.PaymentProvider
		auditInput.ProviderAccountScope = report.ProviderAccountScope
		auditInput.ContentSHA256 = report.ContentSHA256
		auditInput.EvidenceSHA256 = report.OriginalFileSHA256
		auditInput.Maker = report.SubmittedBy
		if report.Status == AgentAdjustmentImportStatusApproved {
			if report.ReviewedBy != reviewedBy {
				return ErrAgentAdjustmentImportConflict
			}
			totals, lines, err := loadAndVerifyAgentPaymentAdjustmentImportTx(tx, &report, true)
			if err != nil {
				return err
			}
			detail = AgentPaymentAdjustmentImportDetail{Report: report, CurrencyTotals: totals, Lines: lines}
			auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
			if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
				return err
			}
			return nil
		}
		if report.Status != AgentAdjustmentImportStatusSubmitted || report.SubmittedBy == reviewedBy {
			if report.SubmittedBy == reviewedBy {
				return fmt.Errorf("%w: adjustment import maker and reviewer must be different", ErrAgentAdjustmentImportConflict)
			}
			return ErrAgentAdjustmentImportConflict
		}
		if !configuredAgentAdjustmentImportProfile(report.PaymentProvider, report.ProviderAccountScope, report.ProviderProfile) {
			return fmt.Errorf("%w: adjustment import provider scope/profile is disabled", ErrAgentAdjustmentImportConflict)
		}
		totals, lines, err := loadAndVerifyAgentPaymentAdjustmentImportTx(tx, &report, true)
		if err != nil {
			return err
		}

		resolved, err := resolveAgentPaymentAdjustmentImportLinesTx(tx, &report, lines)
		if err != nil {
			return err
		}
		if err := resolveAgentPaymentAdjustmentRestorationsTx(tx, &report, resolved); err != nil {
			return err
		}
		if err := projectAgentPaymentAdjustmentBusinessEffectsTx(tx, resolved); err != nil {
			return err
		}
		if err := assignAgentPaymentAdjustmentImportStateTx(tx, resolved); err != nil {
			return err
		}
		if err := persistAgentPaymentSignedAdjustmentsTx(tx, &report, resolved); err != nil {
			return err
		}
		if err := enqueueAgentPaymentCorrectionsTx(tx, &report, resolved); err != nil {
			return err
		}

		report.Status = AgentAdjustmentImportStatusApproved
		report.ReviewedBy = reviewedBy
		report.ReviewedAt = utcMicrosecondText(time.Now())
		update := tx.Model(&AgentPaymentAdjustmentImportReport{}).
			Where("id = ? AND status = ?", report.ID, AgentAdjustmentImportStatusSubmitted).
			Updates(map[string]any{"status": report.Status, "reviewed_by": report.ReviewedBy, "reviewed_at": report.ReviewedAt})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrAgentAdjustmentImportConflict
		}
		detail = AgentPaymentAdjustmentImportDetail{Report: report, CurrencyTotals: totals, Lines: lines}
		auditInput.Outcome = AgentFinancialAuditOutcomeSucceeded
		if err := recordAgentFinancialAuditTx(tx, auditInput); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		if (errors.Is(err, ErrAgentAdjustmentImportConflict) || errors.Is(err, ErrAgentPaymentEvidenceConflict) ||
			errors.Is(err, ErrAgentPaymentPeriodConflict)) && auditInput.PaymentProvider != "" &&
			lowerHexSHA256Pattern.MatchString(auditInput.ContentSHA256) {
			auditInput.Outcome = AgentFinancialAuditOutcomeConflict
			auditInput.ConflictCode = "immutable_conflict"
			if auditErr := persistAgentFinancialConflictAudit(auditInput); auditErr != nil {
				return nil, fmt.Errorf("adjustment import approval conflict audit persistence failed: %w", auditErr)
			}
		}
		return nil, err
	}
	return &detail, nil
}

func resolveAgentPaymentAdjustmentImportLinesTx(
	tx *gorm.DB,
	report *AgentPaymentAdjustmentImportReport,
	lines []AgentPaymentAdjustmentImportLine,
) ([]*resolvedAgentAdjustmentImportLine, error) {
	references := make([]string, 0, len(lines))
	seen := make(map[string]struct{}, len(lines))
	for _, line := range lines {
		if _, ok := seen[line.ProviderPaymentReference]; !ok {
			seen[line.ProviderPaymentReference] = struct{}{}
			references = append(references, line.ProviderPaymentReference)
		}
	}
	sort.Strings(references)
	var parents []AgentPaymentReconciliation
	query := tx.Where("payment_provider = ? AND provider_payment_reference IN ?", report.PaymentProvider, references).Order("id asc")
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Find(&parents).Error; err != nil {
		return nil, err
	}
	if len(parents) != len(references) {
		return nil, fmt.Errorf("%w: an adjustment row has no reconciled parent payment", ErrAgentAdjustmentImportConflict)
	}
	byReference := make(map[string]*AgentPaymentReconciliation, len(parents))
	for index := range parents {
		byReference[parents[index].ProviderPaymentReference] = &parents[index]
	}
	resolved := make([]*resolvedAgentAdjustmentImportLine, 0, len(lines))
	for _, line := range lines {
		parent := byReference[line.ProviderPaymentReference]
		if parent == nil || parent.Status != AgentPaymentReconciliationStatusOutboxReady || parent.OutboxSequence <= 0 ||
			parent.PaymentProvider != report.PaymentProvider || parent.SourceOrderID != line.SourceOrderID ||
			parent.ProviderPaymentReference != line.ProviderPaymentReference || parent.Currency != line.Currency ||
			parent.ChannelFeeAmount == nil || parent.NetAmount == nil || parent.NormalizedNetUAmount == nil ||
			parent.FxRate == nil || parent.FeeEvidenceReference == nil {
			return nil, fmt.Errorf("%w: adjustment row does not exactly match a fully reconciled parent payment", ErrAgentAdjustmentImportConflict)
		}
		var outbox AgentEventOutbox
		if err := tx.Where("source_sequence = ? AND event_id = ?", parent.OutboxSequence, parent.EventID).First(&outbox).Error; err != nil {
			return nil, err
		}
		if outbox.Status != AgentEventOutboxStatusSent || outbox.DeliveredAt <= 0 {
			return nil, fmt.Errorf("%w: adjustment parent payment has not been delivered", ErrAgentAdjustmentImportConflict)
		}
		paidAt, paidErr := time.Parse(time.RFC3339Nano, parent.PaidAt)
		adjustedAt, adjustedErr := time.Parse(time.RFC3339Nano, line.AdjustedAt)
		parentGross, parentGrossErr := parseFinancialDecimal(parent.GrossAmount, 6)
		parentFee, parentFeeErr := parseFinancialDecimal(*parent.ChannelFeeAmount, 6)
		parentNet, parentNetErr := parseFinancialDecimal(*parent.NetAmount, 6)
		parentNormalized, parentNormalizedErr := parseFinancialDecimal(*parent.NormalizedNetUAmount, 6)
		fxRate, fxErr := parseFinancialDecimal(*parent.FxRate, 8)
		gross, grossErr := parseFinancialDecimal(line.ProviderGrossEffect, 6)
		fee, feeErr := parseFinancialDecimal(line.ProviderFeeEffect, 6)
		net, netErr := parseFinancialDecimal(line.ProviderNetEffect, 6)
		period := agentPaymentPeriodForTime(paidAt)
		if paidErr != nil || paidAt.Location() != time.UTC || utcMicrosecondText(paidAt) != parent.PaidAt ||
			adjustedErr != nil || adjustedAt.Location() != time.UTC || adjustedAt.Before(paidAt) || period == "" ||
			parentGrossErr != nil || parentFeeErr != nil || parentNetErr != nil || parentNormalizedErr != nil || fxErr != nil ||
			grossErr != nil || feeErr != nil || netErr != nil || !parentGross.IsPositive() || parentFee.IsNegative() ||
			!parentGross.Sub(parentFee).Equal(parentNet) || !parentNet.IsPositive() || !parentNormalized.IsPositive() ||
			!fxRate.IsPositive() || !parentNormalized.Equal(parentNet.Div(fxRate).Round(6)) ||
			!gross.Sub(fee).Equal(net) || !validFeeEvidenceReference(parent.PaymentProvider, *parent.FeeEvidenceReference) {
			return nil, fmt.Errorf("%w: adjustment parent payment or signed effect is invalid", ErrAgentAdjustmentImportConflict)
		}
		var parentClaim AgentPaymentEvidenceClaim
		if err := tx.Where("evidence_key_sha256 = ?", agentPaymentEvidenceKey(parent.PaymentProvider, *parent.FeeEvidenceReference)).
			First(&parentClaim).Error; err != nil {
			return nil, err
		}
		if parentClaim.FactType != AgentPaymentEvidenceFactReconciliation || parentClaim.FactID != parent.ID {
			return nil, fmt.Errorf("%w: parent payment evidence claim is invalid", ErrAgentAdjustmentImportConflict)
		}
		normalized := net.Div(fxRate).Round(6)
		resolved = append(resolved, &resolvedAgentAdjustmentImportLine{
			line: line, parent: parent, period: period, adjustedAt: adjustedAt,
			gross: gross, fee: fee, net: net, fxRate: fxRate, normalized: normalized,
			adjustmentID: agentSignedAdjustmentID(report.PaymentProvider, report.ProviderAccountScope, line),
			artifactSHA:  agentAdjustmentArtifactReferenceSHA(report.PaymentProvider, report.ProviderAccountScope, line.ProviderArtifactID),
			stateSHA:     agentAdjustmentProviderStateSHA(report.PaymentProvider, report.ProviderAccountScope, line.ProviderObjectType, line.ProviderObjectID, line.AdjustmentStateVersion),
		})
	}
	return resolved, nil
}

func projectAgentPaymentAdjustmentBusinessEffectsTx(tx *gorm.DB, resolved []*resolvedAgentAdjustmentImportLine) error {
	if tx == nil {
		return ErrAgentAdjustmentImportConflict
	}
	ordered := append([]*resolvedAgentAdjustmentImportLine(nil), resolved...)
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].adjustedAt.Equal(ordered[j].adjustedAt) {
			if ordered[i].line.AdjustmentStateVersion == ordered[j].line.AdjustmentStateVersion {
				return ordered[i].line.ProviderArtifactID < ordered[j].line.ProviderArtifactID
			}
			return ordered[i].line.AdjustmentStateVersion < ordered[j].line.AdjustmentStateVersion
		}
		return ordered[i].adjustedAt.Before(ordered[j].adjustedAt)
	})
	batchByAdjustmentID := make(map[string]*resolvedAgentAdjustmentImportLine, len(ordered))
	for _, item := range ordered {
		batchByAdjustmentID[item.adjustmentID] = item
	}
	// Manual provider reports do not always have a preceding TopUpRefund row.
	// Allocate those refund/chargeback principal effects cumulatively so that
	// splitting one provider debit into multiple rows cannot gain or lose a
	// currency unit through independent HALF_UP rounding.
	providerGrossByParentCategory := make(map[string]decimal.Decimal)
	businessGrossByParentCategory := make(map[string]decimal.Decimal)
	seenParents := make(map[int64]*AgentPaymentReconciliation)
	for _, item := range ordered {
		seenParents[item.parent.ID] = item.parent
	}
	for parentID, parent := range seenParents {
		if parent.PricingVersion != TopUpPricingVersion {
			continue
		}
		var existing []AgentPaymentSignedAdjustment
		if err := tx.Where("payment_reconciliation_id = ? AND active = ?", parentID, true).
			Order("order_version asc, id asc").Find(&existing).Error; err != nil {
			return err
		}
		for index := range existing {
			prior := &existing[index]
			if prior.BusinessEffectVersion != agentPaymentBusinessEffectVersion ||
				(prior.ProviderEffectCategory != AgentProviderEffectRefund && prior.ProviderEffectCategory != AgentProviderEffectChargeback) {
				if prior.ProviderEffectCategory == AgentProviderEffectFee {
					continue
				}
				return ErrAgentAdjustmentImportConflict
			}
			providerGross, err := parseFinancialDecimal(prior.ProviderGrossEffect, 6)
			if err != nil {
				return ErrAgentAdjustmentImportConflict
			}
			business, err := agentPaymentSignedBusinessEffects(prior)
			if err != nil || validateProviderAndBusinessEffects(prior) != nil {
				return ErrAgentAdjustmentImportConflict
			}
			key := fmt.Sprintf("%d\x00%s", parentID, prior.ProviderEffectCategory)
			providerGrossByParentCategory[key] = providerGrossByParentCategory[key].Add(providerGross)
			businessGrossByParentCategory[key] = businessGrossByParentCategory[key].Add(business.gross)
		}
		_, snapshot, err := lockVersionedTopUpForAdjustmentTx(tx, parent)
		if err != nil {
			return fmt.Errorf("%w: existing top-up adjustment projection: %v", ErrAgentAdjustmentImportConflict, err)
		}
		for _, category := range []string{AgentProviderEffectRefund, AgentProviderEffectChargeback} {
			key := fmt.Sprintf("%d\x00%s", parentID, category)
			providerCumulative := providerGrossByParentCategory[key]
			businessCumulative := businessGrossByParentCategory[key]
			if providerCumulative.IsPositive() || businessCumulative.IsPositive() {
				return ErrAgentAdjustmentImportConflict
			}
			expectedBusiness, projectionErr := topUpProviderGrossToBusinessGross(snapshot, providerCumulative)
			if projectionErr != nil || !expectedBusiness.Equal(businessCumulative) {
				return ErrAgentAdjustmentImportConflict
			}
		}
	}
	for _, item := range ordered {
		if item.parent.PricingVersion == TopUpPricingVersion &&
			item.line.ProviderEffectCategory == AgentProviderEffectRefund && item.gross.IsNegative() {
			if _, err := recordAuthoritativeTopUpRefundTx(
				tx, item.parent.SourceOrderID, item.parent.PaymentProvider, item.line.ProviderObjectID,
				item.gross.Abs().StringFixed(6), item.parent.Currency, item.adjustedAt,
			); err != nil {
				return fmt.Errorf("%w: persist top-up refund allocation: %v", ErrAgentAdjustmentImportConflict, err)
			}
		}
		effect, version, err := projectTopUpProviderAdjustmentTx(
			tx, item.parent, item.line.ProviderEffectCategory, item.line.ProviderObjectID,
			item.gross, item.fee, false,
		)
		if err != nil {
			return fmt.Errorf("%w: top-up business adjustment projection: %v", ErrAgentAdjustmentImportConflict, err)
		}
		if version == agentPaymentBusinessEffectVersion && item.gross.IsPositive() {
			if item.reinstatesID == "" {
				return fmt.Errorf("%w: positive top-up effect has no restoration target", ErrAgentAdjustmentImportConflict)
			}
			var targetEffect agentPaymentEffectAmounts
			if target := batchByAdjustmentID[item.reinstatesID]; target != nil {
				if target == item || target.businessEffectVersion != agentPaymentBusinessEffectVersion {
					return ErrAgentAdjustmentImportConflict
				}
				targetEffect = agentPaymentEffectAmounts{
					gross: target.businessGross, fee: target.businessFee,
					net: target.businessNet, normalized: target.businessNormalized,
				}
			} else {
				var target AgentPaymentSignedAdjustment
				if err := tx.Where("adjustment_id = ?", item.reinstatesID).First(&target).Error; err != nil {
					return err
				}
				var targetErr error
				targetEffect, targetErr = agentPaymentSignedBusinessEffects(&target)
				if targetErr != nil || target.PaymentReconciliationID != item.parent.ID {
					return ErrAgentAdjustmentImportConflict
				}
			}
			if !targetEffect.gross.IsNegative() {
				return ErrAgentAdjustmentImportConflict
			}
			effect.gross = targetEffect.gross.Neg()
			effect.net = effect.gross.Sub(effect.fee)
			effect.normalized = effect.net.Div(item.fxRate).Round(6)
		}
		if version == agentPaymentBusinessEffectVersion && !item.gross.IsZero() &&
			(item.line.ProviderEffectCategory == AgentProviderEffectRefund || item.line.ProviderEffectCategory == AgentProviderEffectChargeback) {
			key := fmt.Sprintf("%d\x00%s", item.parent.ID, item.line.ProviderEffectCategory)
			if item.gross.IsNegative() {
				requiresCumulativeAllocation := item.line.ProviderEffectCategory == AgentProviderEffectChargeback
				topUp, snapshot, lockErr := lockVersionedTopUpForAdjustmentTx(tx, item.parent)
				if lockErr != nil {
					return fmt.Errorf("%w: top-up business adjustment allocation: %v", ErrAgentAdjustmentImportConflict, lockErr)
				}
				if item.line.ProviderEffectCategory == AgentProviderEffectRefund {
					var refund TopUpRefund
					lookup := tx.Where(
						"top_up_id = ? AND payment_provider = ? AND provider_refund_reference = ?",
						topUp.Id, item.parent.PaymentProvider, item.line.ProviderObjectID,
					).First(&refund).Error
					if errors.Is(lookup, gorm.ErrRecordNotFound) {
						requiresCumulativeAllocation = true
					} else if lookup != nil {
						return lookup
					}
				}
				if requiresCumulativeAllocation {
					providerCumulative := providerGrossByParentCategory[key].Add(item.gross)
					businessCumulative, allocationErr := topUpProviderGrossToBusinessGross(snapshot, providerCumulative)
					if allocationErr != nil {
						return fmt.Errorf("%w: cumulative top-up business adjustment allocation: %v", ErrAgentAdjustmentImportConflict, allocationErr)
					}
					effect.gross = businessCumulative.Sub(businessGrossByParentCategory[key])
					effect.net = effect.gross.Sub(effect.fee)
					effect.normalized = effect.net.Div(item.fxRate).Round(6)
				}
			}
			providerGrossByParentCategory[key] = providerGrossByParentCategory[key].Add(item.gross)
			businessGrossByParentCategory[key] = businessGrossByParentCategory[key].Add(effect.gross)
			if providerGrossByParentCategory[key].IsPositive() || businessGrossByParentCategory[key].IsPositive() {
				return ErrAgentAdjustmentImportConflict
			}
		}
		item.businessEffectVersion = version
		item.businessGross = effect.gross
		item.businessFee = effect.fee
		item.businessNet = effect.net
		item.businessNormalized = effect.normalized
	}
	return nil
}

func assignAgentPaymentAdjustmentImportStateTx(tx *gorm.DB, resolved []*resolvedAgentAdjustmentImportLine) error {
	byParent := make(map[int64][]*resolvedAgentAdjustmentImportLine)
	for _, item := range resolved {
		byParent[item.parent.ID] = append(byParent[item.parent.ID], item)
	}
	parentIDs := make([]int64, 0, len(byParent))
	for parentID := range byParent {
		parentIDs = append(parentIDs, parentID)
	}
	sort.Slice(parentIDs, func(i, j int) bool { return parentIDs[i] < parentIDs[j] })
	for _, parentID := range parentIDs {
		items := byParent[parentID]
		parent := items[0].parent
		effectiveNet, err := parseFinancialDecimal(*parent.NetAmount, 6)
		if err != nil {
			return ErrAgentAdjustmentImportConflict
		}
		maximumVersion := parent.OrderVersion
		var legacy []AgentPaymentAdjustment
		if err := tx.Where("global_payment_id = ?", parent.GlobalPaymentID).Order("id asc").Find(&legacy).Error; err != nil {
			return err
		}
		for _, prior := range legacy {
			if prior.Status != AgentPaymentAdjustmentStatusOutboxReady || prior.OrderVersion <= parent.OrderVersion || prior.OutboxSequence <= 0 {
				return fmt.Errorf("%w: a prior callback adjustment is not final", ErrAgentAdjustmentImportConflict)
			}
			var priorOutbox AgentEventOutbox
			if err := tx.Select("status", "delivered_at").Where("source_sequence = ?", prior.OutboxSequence).First(&priorOutbox).Error; err != nil {
				return err
			}
			if priorOutbox.Status != AgentEventOutboxStatusSent || priorOutbox.DeliveredAt <= 0 {
				return fmt.Errorf("%w: a prior callback adjustment has not been delivered", ErrAgentAdjustmentImportConflict)
			}
			priorNet, parseErr := parseFinancialDecimal(prior.NetAdjustmentAmount, 6)
			if parseErr != nil || priorNet.IsNegative() {
				return fmt.Errorf("%w: a prior callback adjustment is invalid", ErrAgentAdjustmentImportConflict)
			}
			effectiveNet = effectiveNet.Sub(priorNet)
			if prior.OrderVersion > maximumVersion {
				maximumVersion = prior.OrderVersion
			}
		}
		var existing []AgentPaymentSignedAdjustment
		if err := tx.Where("global_payment_id = ?", parent.GlobalPaymentID).Order("id asc").Find(&existing).Error; err != nil {
			return err
		}
		for _, prior := range existing {
			effect, effectErr := agentPaymentSignedBusinessEffects(&prior)
			if effectErr != nil ||
				prior.PaymentProvider != parent.PaymentProvider || prior.Currency != parent.Currency || prior.EvidenceClaimID <= 0 {
				return fmt.Errorf("%w: an earlier signed adjustment is invalid", ErrAgentAdjustmentImportConflict)
			}
			var priorClaim AgentPaymentEvidenceClaim
			if err := tx.Where("id = ?", prior.EvidenceClaimID).First(&priorClaim).Error; err != nil {
				return err
			}
			if priorClaim.FactType != AgentPaymentEvidenceFactAdjustmentState || priorClaim.FactID != prior.ID ||
				priorClaim.EvidenceKeySHA256 != agentPaymentEvidenceKey(prior.PaymentProvider, prior.FeeEvidenceReference) {
				return fmt.Errorf("%w: an earlier signed adjustment evidence claim is invalid", ErrAgentAdjustmentImportConflict)
			}
			if prior.Active {
				effectiveNet = effectiveNet.Add(effect.net)
			}
			if prior.OrderVersion > maximumVersion {
				maximumVersion = prior.OrderVersion
			}
		}
		sort.Slice(items, func(i, j int) bool {
			if items[i].adjustedAt.Equal(items[j].adjustedAt) {
				if items[i].line.AdjustmentStateVersion == items[j].line.AdjustmentStateVersion {
					return items[i].line.ProviderArtifactID < items[j].line.ProviderArtifactID
				}
				return items[i].line.AdjustmentStateVersion < items[j].line.AdjustmentStateVersion
			}
			return items[i].adjustedAt.Before(items[j].adjustedAt)
		})
		for _, item := range items {
			maximumVersion++
			item.orderVersion = maximumVersion
			effectiveNet = effectiveNet.Add(item.businessNet)
		}
		policy := AgentAdjustmentPolicyReady
		if effectiveNet.IsNegative() {
			policy = AgentAdjustmentPolicyBlockedNegativeNet
		}
		for _, item := range items {
			item.policyStatus = policy
		}
	}
	return nil
}

func resolveAgentPaymentAdjustmentRestorationsTx(
	tx *gorm.DB,
	report *AgentPaymentAdjustmentImportReport,
	resolved []*resolvedAgentAdjustmentImportLine,
) error {
	batchArtifacts := make(map[string]*resolvedAgentAdjustmentImportLine, len(resolved))
	for _, item := range resolved {
		batchArtifacts[item.line.ProviderArtifactID] = item
	}
	for _, item := range resolved {
		reinstatesArtifactID := item.line.ReinstatesProviderArtifactID
		if reinstatesArtifactID == "" {
			continue
		}
		if target := batchArtifacts[reinstatesArtifactID]; target != nil {
			if target == item || target.parent.ID != item.parent.ID || target.line.ProviderObjectType != item.line.ProviderObjectType ||
				target.line.ProviderObjectID != item.line.ProviderObjectID ||
				target.line.AdjustmentStateVersion >= item.line.AdjustmentStateVersion || target.adjustedAt.After(item.adjustedAt) {
				return fmt.Errorf("%w: reinstated provider artifact does not identify an earlier state of the same object", ErrAgentAdjustmentImportConflict)
			}
			item.reinstatesID = target.adjustmentID
			continue
		}
		var target AgentPaymentSignedAdjustment
		query := tx.Where("artifact_reference_sha256 = ?", agentAdjustmentArtifactReferenceSHA(
			report.PaymentProvider, report.ProviderAccountScope, reinstatesArtifactID,
		))
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&target).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return fmt.Errorf("%w: reinstated provider artifact is unknown", ErrAgentAdjustmentImportConflict)
			}
			return err
		}
		if !target.Active || target.PaymentReconciliationID != item.parent.ID ||
			target.ProviderObjectType != item.line.ProviderObjectType || target.ProviderObjectID != item.line.ProviderObjectID ||
			target.AdjustmentStateVersion >= item.line.AdjustmentStateVersion || target.AdjustedAt > item.line.AdjustedAt {
			return fmt.Errorf("%w: reinstated provider artifact does not identify an earlier state of the same object", ErrAgentAdjustmentImportConflict)
		}
		item.reinstatesID = target.AdjustmentID
	}
	seenTargets := make(map[string]struct{})
	for _, item := range resolved {
		if item.reinstatesID == "" {
			continue
		}
		if _, duplicate := seenTargets[item.reinstatesID]; duplicate {
			return fmt.Errorf("%w: a provider artifact is reinstated more than once", ErrAgentAdjustmentImportConflict)
		}
		var existingRestorations int64
		if err := tx.Model(&AgentPaymentSignedAdjustment{}).
			Where("reinstates_adjustment_id = ?", item.reinstatesID).Count(&existingRestorations).Error; err != nil {
			return err
		}
		if existingRestorations != 0 {
			return fmt.Errorf("%w: a provider artifact was already reinstated", ErrAgentAdjustmentImportConflict)
		}
		seenTargets[item.reinstatesID] = struct{}{}
	}
	return nil
}

func persistAgentPaymentSignedAdjustmentsTx(
	tx *gorm.DB,
	report *AgentPaymentAdjustmentImportReport,
	resolved []*resolvedAgentAdjustmentImportLine,
) error {
	now := common.GetTimestamp()
	for _, item := range resolved {
		state := &AgentPaymentSignedAdjustment{
			AdjustmentID:      item.adjustmentID,
			AuthoritySource:   AgentAdjustmentAuthorityProviderReport,
			AuthorityRecordID: fmt.Sprintf("adjustment_import_line:%d", item.line.ID),
			ReportID:          report.ID, ImportLineID: item.line.ID,
			PaymentReconciliationID: item.parent.ID, GlobalPaymentID: item.parent.GlobalPaymentID,
			SourceOrderID: item.parent.SourceOrderID, OrderVersion: item.orderVersion, BusinessPeriod: item.period,
			PaymentProvider: report.PaymentProvider, ProviderAccountScope: report.ProviderAccountScope,
			ProviderPaymentReference: item.parent.ProviderPaymentReference,
			ProviderObjectType:       item.line.ProviderObjectType, ProviderObjectID: item.line.ProviderObjectID,
			ProviderArtifactType: item.line.ProviderArtifactType, ProviderArtifactID: item.line.ProviderArtifactID,
			ArtifactReferenceSHA256: item.artifactSHA, ProviderStateSHA256: item.stateSHA,
			ProviderLifecycle: item.line.ProviderLifecycle, AdjustmentStateVersion: item.line.AdjustmentStateVersion,
			ReinstatesProviderArtifactID: item.line.ReinstatesProviderArtifactID, ReinstatesAdjustmentID: item.reinstatesID,
			ProviderEffectCategory: item.line.ProviderEffectCategory,
			ProviderGrossEffect:    item.gross.StringFixed(6), ProviderFeeEffect: item.fee.StringFixed(6),
			ProviderNetEffect: item.net.StringFixed(6), NormalizedUEffect: item.normalized.StringFixed(6),
			BusinessEffectVersion: item.businessEffectVersion,
			BusinessGrossEffect:   item.businessGross.StringFixed(6), BusinessFeeEffect: item.businessFee.StringFixed(6),
			BusinessNetEffect: item.businessNet.StringFixed(6), NormalizedBusinessUEffect: item.businessNormalized.StringFixed(6),
			Currency: item.line.Currency, FxRate: item.fxRate.StringFixed(8),
			FeeEvidenceReference:   item.line.FeeEvidenceReference,
			EvidenceArtifactSHA256: report.OriginalFileSHA256,
			EvidenceLocator:        fmt.Sprintf("byte:%d:%d", item.line.ArtifactOffset, item.line.ArtifactLength),
			EvidenceByteOffset:     item.line.ArtifactOffset, EvidenceByteLength: item.line.ArtifactLength,
			OriginalFileSHA256: report.OriginalFileSHA256, RowLocator: item.line.RowLocator, RowSHA256: item.line.RowSHA256,
			AdjustedAt: item.line.AdjustedAt, PolicyStatus: item.policyStatus, Active: true, CreatedAt: now,
		}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(state)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected != 1 || state.ID <= 0 {
			return ErrAgentAdjustmentImportConflict
		}
		if err := claimAgentPaymentEvidenceTx(
			tx, state.PaymentProvider, state.FeeEvidenceReference,
			AgentPaymentEvidenceFactAdjustmentState, state.ID,
		); err != nil {
			return fmt.Errorf("%w: %w", ErrAgentAdjustmentImportConflict, err)
		}
		var claim AgentPaymentEvidenceClaim
		if err := tx.Where("evidence_key_sha256 = ?", agentPaymentEvidenceKey(state.PaymentProvider, state.FeeEvidenceReference)).First(&claim).Error; err != nil {
			return err
		}
		if claim.FactType != AgentPaymentEvidenceFactAdjustmentState || claim.FactID != state.ID {
			return ErrAgentAdjustmentImportConflict
		}
		update := tx.Model(&AgentPaymentSignedAdjustment{}).Where("id = ? AND evidence_claim_id = 0", state.ID).
			Update("evidence_claim_id", claim.ID)
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return ErrAgentAdjustmentImportConflict
		}
		state.EvidenceClaimID = claim.ID
		item.persistedState = state
	}
	return nil
}

func enqueueAgentPaymentCorrectionsTx(
	tx *gorm.DB,
	report *AgentPaymentAdjustmentImportReport,
	resolved []*resolvedAgentAdjustmentImportLine,
) error {
	byPeriod := make(map[string][]*resolvedAgentAdjustmentImportLine)
	for _, item := range resolved {
		if item.persistedState == nil || item.persistedState.ID <= 0 {
			return ErrAgentAdjustmentImportConflict
		}
		byPeriod[item.period] = append(byPeriod[item.period], item)
	}
	periods := make([]string, 0, len(byPeriod))
	for period := range byPeriod {
		periods = append(periods, period)
	}
	sort.Strings(periods)
	for _, period := range periods {
		items := byPeriod[period]
		sort.Slice(items, func(i, j int) bool { return items[i].persistedState.ID < items[j].persistedState.ID })
		policy := AgentAdjustmentPolicyReady
		status := AgentPaymentCorrectionStatusPending
		lastError := ""
		stateIDs := make([]int64, len(items))
		for index, item := range items {
			stateIDs[index] = item.persistedState.ID
			if item.policyStatus == AgentAdjustmentPolicyBlockedNegativeNet {
				policy = AgentAdjustmentPolicyBlockedNegativeNet
				status = AgentPaymentCorrectionStatusBlockedPolicy
				lastError = "effective provider net is negative; publishing requires an explicit audited policy"
			}
		}
		canonical, err := common.Marshal(struct {
			ReportContentSHA256 string  `json:"report_content_sha256"`
			Period              string  `json:"period"`
			StateIDs            []int64 `json:"state_ids"`
			PolicyStatus        string  `json:"policy_status"`
		}{report.ContentSHA256, period, stateIDs, policy})
		if err != nil {
			return err
		}
		digest := sha256.Sum256(canonical)
		contentSHA := hex.EncodeToString(digest[:])
		request := &AgentPaymentCorrectionRequest{
			RequestID:          "corr_" + contentSHA[:48],
			AuthoritySource:    AgentAdjustmentAuthorityProviderReport,
			AuthorityRequestID: fmt.Sprintf("adjustment_import_report:%d", report.ID),
			Period:             period, ImportReportID: report.ID,
			TriggeringAdjustmentStateID: stateIDs[0], Reason: "provider_adjustment_import",
			EvidenceSHA256: report.OriginalFileSHA256, RequestContentSHA256: contentSHA,
			Status: status, PolicyStatus: policy, TargetGeneration: 0, ManifestID: 0,
			NextAttemptAt: common.GetTimestamp(), LastError: lastError, CreatedAt: common.GetTimestamp(),
		}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(request)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected != 1 || request.ID <= 0 {
			return ErrAgentAdjustmentImportConflict
		}
	}
	return nil
}
