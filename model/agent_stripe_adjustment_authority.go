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

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentStripeAdjustmentProfile = "stripe-api-v81-balance-transactions"

	AgentStripeArtifactCategoryRefund          = "refund"
	AgentStripeArtifactCategoryRefundFailure   = "refund_failure"
	AgentStripeArtifactCategoryDispute         = "dispute"
	AgentStripeArtifactCategoryDisputeReversal = "dispute_reversal"
)

var (
	ErrAgentStripeAdjustmentBlocked  = errors.New("Stripe adjustment evidence is not final")
	ErrAgentStripeAdjustmentConflict = errors.New("Stripe adjustment evidence conflicts with immutable accounting")
)

// AgentStripeAdjustmentEvidenceSet freezes one current Refund or Dispute API
// state together with the complete source-filtered BalanceTransaction set.
// Webhook monetary fields never enter this table.
type AgentStripeAdjustmentEvidenceSet struct {
	ID                         int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	EvidenceSetID              string `json:"evidence_set_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	NoticeID                   int64  `json:"notice_id" gorm:"not null;index"`
	StripeEventID              string `json:"stripe_event_id" gorm:"type:varchar(128);not null;index"`
	ProviderAccountScope       string `json:"provider_account_scope" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_stripe_object_state,priority:1;index:idx_agent_stripe_object,priority:1"`
	StripeAccountID            string `json:"stripe_account_id" gorm:"type:varchar(128);not null"`
	Livemode                   bool   `json:"livemode" gorm:"not null"`
	APIVersion                 string `json:"api_version" gorm:"type:varchar(32);not null"`
	FixtureSHA256              string `json:"fixture_sha256" gorm:"type:char(64);not null"`
	ObjectType                 string `json:"object_type" gorm:"type:varchar(16);not null;uniqueIndex:ux_agent_stripe_object_state,priority:2;index:idx_agent_stripe_object,priority:2"`
	ObjectID                   string `json:"object_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_stripe_object_state,priority:3;index:idx_agent_stripe_object,priority:3"`
	ProviderLifecycle          string `json:"provider_lifecycle" gorm:"type:varchar(64);not null"`
	ChargeID                   string `json:"charge_id" gorm:"type:varchar(128);not null"`
	ChargeBalanceTransactionID string `json:"charge_balance_transaction_id" gorm:"type:varchar(128);not null"`
	PaymentIntentID            string `json:"payment_intent_id" gorm:"type:varchar(128);not null"`
	PaymentReconciliationID    int64  `json:"payment_reconciliation_id" gorm:"not null;index"`
	ArtifactSetSHA256          string `json:"artifact_set_sha256" gorm:"type:char(64);not null"`
	ObjectStateSHA256          string `json:"object_state_sha256" gorm:"type:char(64);not null;uniqueIndex:ux_agent_stripe_object_state,priority:4"`
	CorrectionRequestID        int64  `json:"correction_request_id" gorm:"not null;index"`
	CreatedAt                  int64  `json:"created_at" gorm:"not null;index"`
}

func (AgentStripeAdjustmentEvidenceSet) TableName() string {
	return "agent_stripe_adjustment_evidence_sets"
}

// AgentStripeAdjustmentArtifact is the immutable provider ledger artifact.
// A later lifecycle state references the same row through a membership row;
// it can never rewrite amount, fee, net, source, or availability facts.
type AgentStripeAdjustmentArtifact struct {
	ID                             int64  `json:"id" gorm:"primaryKey;autoIncrement"`
	ProviderAccountScope           string `json:"provider_account_scope" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_stripe_bt,priority:1"`
	StripeAccountID                string `json:"stripe_account_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_stripe_bt,priority:2"`
	BalanceTransactionID           string `json:"balance_transaction_id" gorm:"type:varchar(128);not null;uniqueIndex:ux_agent_stripe_bt,priority:3"`
	PaymentReconciliationID        int64  `json:"payment_reconciliation_id" gorm:"not null;index"`
	ObjectType                     string `json:"object_type" gorm:"type:varchar(16);not null"`
	ObjectID                       string `json:"object_id" gorm:"type:varchar(128);not null;index"`
	TransactionType                string `json:"transaction_type" gorm:"type:varchar(64);not null"`
	ReportingCategory              string `json:"reporting_category" gorm:"type:varchar(64);not null"`
	SourceType                     string `json:"source_type" gorm:"type:varchar(32);not null"`
	SourceID                       string `json:"source_id" gorm:"type:varchar(128);not null"`
	Status                         string `json:"status" gorm:"type:varchar(16);not null"`
	Currency                       string `json:"currency" gorm:"type:varchar(16);not null"`
	AmountMinor                    string `json:"amount_minor" gorm:"type:varchar(32);not null"`
	FeeMinor                       string `json:"fee_minor" gorm:"type:varchar(32);not null"`
	NetMinor                       string `json:"net_minor" gorm:"type:varchar(32);not null"`
	ProviderGrossEffect            string `json:"provider_gross_effect" gorm:"type:decimal(24,6);not null"`
	ProviderFeeEffect              string `json:"provider_fee_effect" gorm:"type:decimal(24,6);not null"`
	ProviderNetEffect              string `json:"provider_net_effect" gorm:"type:decimal(24,6);not null"`
	FeeDetailsSHA256               string `json:"fee_details_sha256" gorm:"type:char(64);not null"`
	Created                        int64  `json:"created" gorm:"not null"`
	AvailableOn                    int64  `json:"available_on" gorm:"not null"`
	ReinstatesBalanceTransactionID string `json:"reinstates_balance_transaction_id" gorm:"type:varchar(128);not null"`
	ArtifactSHA256                 string `json:"artifact_sha256" gorm:"type:char(64);not null;uniqueIndex"`
	CanonicalByteLength            int64  `json:"canonical_byte_length" gorm:"not null"`
	SignedAdjustmentID             string `json:"signed_adjustment_id" gorm:"type:varchar(64);not null;index"`
	CreatedAt                      int64  `json:"created_at" gorm:"not null"`
}

func (AgentStripeAdjustmentArtifact) TableName() string {
	return "agent_stripe_adjustment_artifacts"
}

type AgentStripeAdjustmentEvidenceMember struct {
	ID            int64 `json:"id" gorm:"primaryKey;autoIncrement"`
	EvidenceSetID int64 `json:"evidence_set_id" gorm:"not null;uniqueIndex:ux_agent_stripe_evidence_member,priority:1;uniqueIndex:ux_agent_stripe_evidence_ordinal,priority:1;index"`
	ArtifactID    int64 `json:"artifact_id" gorm:"not null;uniqueIndex:ux_agent_stripe_evidence_member,priority:2;index"`
	Ordinal       int   `json:"ordinal" gorm:"not null;uniqueIndex:ux_agent_stripe_evidence_ordinal,priority:2"`
}

func (AgentStripeAdjustmentEvidenceMember) TableName() string {
	return "agent_stripe_adjustment_evidence_members"
}

type AuthoritativeStripeFeeDetail struct {
	AmountMinor int64
	Currency    string
	Type        string
	Application string
}

type AuthoritativeStripeAdjustmentArtifact struct {
	BalanceTransactionID           string
	TransactionType                string
	ReportingCategory              string
	SourceType                     string
	SourceID                       string
	Status                         string
	Currency                       string
	AmountMinor                    int64
	FeeMinor                       int64
	NetMinor                       int64
	FeeDetails                     []AuthoritativeStripeFeeDetail
	Created                        int64
	AvailableOn                    int64
	ReinstatesBalanceTransactionID string
}

type AuthoritativeStripeAdjustmentState struct {
	NoticeID                   int64
	WorkerID                   string
	NoticeAttempts             int
	StripeEventID              string
	ProviderAccountScope       string
	StripeAccountID            string
	Livemode                   bool
	APIVersion                 string
	FixtureSHA256              string
	ObjectType                 string
	ObjectID                   string
	ProviderLifecycle          string
	ChargeID                   string
	ChargeBalanceTransactionID string
	PaymentIntentID            string
	Artifacts                  []AuthoritativeStripeAdjustmentArtifact
}

type AgentStripeAdjustmentPersistResult struct {
	EvidenceSetID       int64
	CorrectionRequestID int64
	SignedAdjustmentIDs []string
}

type normalizedStripeAdjustmentArtifact struct {
	input       AuthoritativeStripeAdjustmentArtifact
	gross       decimal.Decimal
	fee         decimal.Decimal
	net         decimal.Decimal
	feeSHA      string
	artifactSHA string
	byteLength  int64
}

type stripeFeeDetailCanonical struct {
	AmountMinor string `json:"amount_minor"`
	Currency    string `json:"currency"`
	Type        string `json:"type"`
	Application string `json:"application"`
}

type stripeArtifactCanonical struct {
	BalanceTransactionID           string `json:"balance_transaction_id"`
	TransactionType                string `json:"transaction_type"`
	ReportingCategory              string `json:"reporting_category"`
	SourceType                     string `json:"source_type"`
	SourceID                       string `json:"source_id"`
	Status                         string `json:"status"`
	Currency                       string `json:"currency"`
	AmountMinor                    string `json:"amount_minor"`
	FeeMinor                       string `json:"fee_minor"`
	NetMinor                       string `json:"net_minor"`
	FeeDetailsSHA256               string `json:"fee_details_sha256"`
	Created                        int64  `json:"created"`
	AvailableOn                    int64  `json:"available_on"`
	ReinstatesBalanceTransactionID string `json:"reinstates_balance_transaction_id"`
}

func MigrateAgentStripeAdjustmentAuthority() error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	return DB.AutoMigrate(
		&AgentStripeAdjustmentEvidenceSet{},
		&AgentStripeAdjustmentArtifact{},
		&AgentStripeAdjustmentEvidenceMember{},
	)
}

func PersistAuthoritativeStripeAdjustmentState(input AuthoritativeStripeAdjustmentState) (*AgentStripeAdjustmentPersistResult, error) {
	normalized, artifactSetSHA, objectStateSHA, err := normalizeAuthoritativeStripeAdjustmentState(input)
	if err != nil {
		return nil, err
	}
	result := &AgentStripeAdjustmentPersistResult{}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var notice AgentStripeAdjustmentNotice
		noticeQuery := tx.Where("id = ?", input.NoticeID)
		if tx.Dialector.Name() != "sqlite" {
			noticeQuery = noticeQuery.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := noticeQuery.First(&notice).Error; err != nil {
			return err
		}
		now := common.GetTimestamp()
		if notice.Status != AgentStripeAdjustmentNoticePending || notice.LockedBy != strings.TrimSpace(input.WorkerID) ||
			notice.LockedUntil <= now || notice.Attempts != input.NoticeAttempts ||
			notice.StripeEventID != strings.TrimSpace(input.StripeEventID) || notice.ObjectType != input.ObjectType ||
			notice.ObjectID != input.ObjectID || notice.ProviderAccountScope != AgentStripeAdjustmentPlatformScope ||
			notice.StripeEventAccount != "" || notice.StripeAPIVersion != input.APIVersion ||
			notice.Livemode != input.Livemode {
			return ErrAgentStripeAdjustmentNoticeLeaseLost
		}

		parent, err := lockStripeAdjustmentParentTx(tx, input.ChargeID, input.ChargeBalanceTransactionID, input.PaymentIntentID)
		if err != nil {
			return err
		}
		for _, artifact := range normalized {
			if artifact.input.Currency != parent.Currency {
				return fmt.Errorf("%w: Stripe balance currency does not match the reconciled parent", ErrAgentStripeAdjustmentConflict)
			}
		}
		if input.ObjectType == AgentStripeAdjustmentObjectRefund && input.ProviderLifecycle == "refund.succeeded" {
			var topUp TopUp
			topUpErr := tx.Where("trade_no = ?", parent.SourceOrderID).First(&topUp).Error
			if topUpErr == nil && topUp.PricingVersion == TopUpPricingVersion {
				refundAmount := decimal.Zero
				refundedAt := time.Time{}
				for _, artifact := range normalized {
					if artifact.input.ReportingCategory == AgentStripeArtifactCategoryRefund {
						refundAmount = refundAmount.Add(artifact.gross.Abs())
						candidate := time.Unix(artifact.input.Created, 0).UTC()
						if candidate.After(refundedAt) {
							refundedAt = candidate
						}
					}
				}
				if !refundAmount.IsPositive() {
					return ErrAgentStripeAdjustmentConflict
				}
				if _, err := recordAuthoritativeTopUpRefundTx(
					tx, parent.SourceOrderID, PaymentProviderStripe, input.ObjectID,
					refundAmount.StringFixed(6), parent.Currency, refundedAt,
				); err != nil {
					return fmt.Errorf("%w: Stripe top-up refund allocation: %v", ErrAgentStripeAdjustmentConflict, err)
				}
			} else if topUpErr != nil && !errors.Is(topUpErr, gorm.ErrRecordNotFound) {
				return topUpErr
			}
		}
		paidAt, paidAtErr := time.Parse(time.RFC3339Nano, parent.PaidAt)
		period := agentPaymentPeriodForTime(paidAt)
		if paidAtErr != nil || paidAt.Location() != time.UTC || utcMicrosecondText(paidAt) != parent.PaidAt || period == "" {
			return fmt.Errorf("%w: Stripe parent accounting period is invalid", ErrAgentStripeAdjustmentConflict)
		}

		evidenceSetID := "stripe_set_" + objectStateSHA[:48]
		evidence := &AgentStripeAdjustmentEvidenceSet{
			EvidenceSetID: evidenceSetID, NoticeID: notice.ID, StripeEventID: notice.StripeEventID,
			ProviderAccountScope: input.ProviderAccountScope, StripeAccountID: input.StripeAccountID,
			Livemode:   input.Livemode,
			APIVersion: input.APIVersion, FixtureSHA256: input.FixtureSHA256,
			ObjectType: input.ObjectType, ObjectID: input.ObjectID, ProviderLifecycle: input.ProviderLifecycle,
			ChargeID: input.ChargeID, ChargeBalanceTransactionID: input.ChargeBalanceTransactionID,
			PaymentIntentID:         input.PaymentIntentID,
			PaymentReconciliationID: parent.ID, ArtifactSetSHA256: artifactSetSHA,
			ObjectStateSHA256: objectStateSHA, CreatedAt: now,
		}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(evidence)
		if created.Error != nil {
			return created.Error
		}
		if created.RowsAffected == 0 {
			if err := tx.Where("evidence_set_id = ?", evidenceSetID).First(evidence).Error; err != nil {
				return err
			}
			if evidence.ObjectStateSHA256 != objectStateSHA || evidence.PaymentReconciliationID != parent.ID ||
				evidence.ProviderAccountScope != input.ProviderAccountScope || evidence.ObjectType != input.ObjectType ||
				evidence.StripeAccountID != input.StripeAccountID || evidence.ObjectID != input.ObjectID ||
				evidence.ArtifactSetSHA256 != artifactSetSHA {
				return ErrAgentStripeAdjustmentConflict
			}
		}
		result.EvidenceSetID = evidence.ID

		newArtifacts := make([]*AgentStripeAdjustmentArtifact, 0, len(normalized))
		for ordinal, item := range normalized {
			artifact := &AgentStripeAdjustmentArtifact{
				ProviderAccountScope:    input.ProviderAccountScope,
				StripeAccountID:         input.StripeAccountID,
				BalanceTransactionID:    item.input.BalanceTransactionID,
				PaymentReconciliationID: parent.ID, ObjectType: input.ObjectType, ObjectID: input.ObjectID,
				TransactionType: item.input.TransactionType, ReportingCategory: item.input.ReportingCategory,
				SourceType: item.input.SourceType, SourceID: item.input.SourceID, Status: item.input.Status,
				Currency: item.input.Currency, AmountMinor: strconv.FormatInt(item.input.AmountMinor, 10),
				FeeMinor: strconv.FormatInt(item.input.FeeMinor, 10), NetMinor: strconv.FormatInt(item.input.NetMinor, 10),
				ProviderGrossEffect: item.gross.StringFixed(6), ProviderFeeEffect: item.fee.StringFixed(6),
				ProviderNetEffect: item.net.StringFixed(6), FeeDetailsSHA256: item.feeSHA,
				Created: item.input.Created, AvailableOn: item.input.AvailableOn,
				ReinstatesBalanceTransactionID: item.input.ReinstatesBalanceTransactionID,
				ArtifactSHA256:                 item.artifactSHA, CanonicalByteLength: item.byteLength, CreatedAt: now,
			}
			artifactCreated := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(artifact)
			if artifactCreated.Error != nil {
				return artifactCreated.Error
			}
			isNew := artifactCreated.RowsAffected == 1
			if !isNew {
				if err := tx.Where("provider_account_scope = ? AND stripe_account_id = ? AND balance_transaction_id = ?", input.ProviderAccountScope, input.StripeAccountID, item.input.BalanceTransactionID).
					First(artifact).Error; err != nil {
					return err
				}
				if artifact.ArtifactSHA256 != item.artifactSHA || artifact.PaymentReconciliationID != parent.ID ||
					artifact.StripeAccountID != input.StripeAccountID || artifact.ObjectType != input.ObjectType ||
					artifact.ObjectID != input.ObjectID {
					return ErrAgentStripeAdjustmentConflict
				}
			}
			member := &AgentStripeAdjustmentEvidenceMember{EvidenceSetID: evidence.ID, ArtifactID: artifact.ID, Ordinal: ordinal + 1}
			memberCreated := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(member)
			if memberCreated.Error != nil {
				return memberCreated.Error
			}
			if memberCreated.RowsAffected == 0 {
				var stored AgentStripeAdjustmentEvidenceMember
				if err := tx.Where("evidence_set_id = ? AND artifact_id = ?", evidence.ID, artifact.ID).First(&stored).Error; err != nil {
					return err
				}
				if stored.Ordinal != ordinal+1 {
					return ErrAgentStripeAdjustmentConflict
				}
			}
			if isNew {
				newArtifacts = append(newArtifacts, artifact)
			} else if artifact.SignedAdjustmentID == "" {
				return fmt.Errorf("%w: existing Stripe artifact lacks its signed state", ErrAgentStripeAdjustmentConflict)
			}
		}

		if len(newArtifacts) != 0 {
			states, correction, err := persistStripeNativeSignedAdjustmentsTx(
				tx, input, parent, evidence, newArtifacts, objectStateSHA,
			)
			if err != nil {
				return err
			}
			for _, state := range states {
				result.SignedAdjustmentIDs = append(result.SignedAdjustmentIDs, state.AdjustmentID)
			}
			result.CorrectionRequestID = correction.ID
		} else {
			result.CorrectionRequestID = evidence.CorrectionRequestID
		}

		if err := recordAgentFinancialAuditTx(tx, agentFinancialAuditInput{
			Action: AgentFinancialAuditActionStripeAdjustmentApply, Outcome: AgentFinancialAuditOutcomeSucceeded,
			Actor: "system:stripe-adjustment-worker", ResourceType: "stripe_adjustment_evidence_set",
			ResourceID: evidence.ID, PaymentProvider: PaymentProviderStripe,
			ProviderAccountScope: AgentStripeAdjustmentPlatformScope, Period: period,
			ContentSHA256: objectStateSHA, EvidenceSHA256: artifactSetSHA,
			Maker:   "system:stripe-adjustment-worker",
			Context: AgentFinancialAuditContext{RequestID: notice.StripeEventID, AuthMethod: "stripe_api"},
		}); err != nil {
			return err
		}

		finish := tx.Model(&AgentStripeAdjustmentNotice{}).Where(
			"id = ? AND status = ? AND locked_by = ? AND locked_until > ? AND attempts = ?",
			notice.ID, AgentStripeAdjustmentNoticePending, input.WorkerID, now, input.NoticeAttempts,
		).Updates(map[string]any{
			"status": AgentStripeAdjustmentNoticeResolved, "next_attempt_at": 0,
			"locked_by": "", "locked_until": 0, "last_error": "", "resolved_at": now,
		})
		if finish.Error != nil {
			return finish.Error
		}
		if finish.RowsAffected != 1 {
			return ErrAgentStripeAdjustmentNoticeLeaseLost
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func normalizeAuthoritativeStripeAdjustmentState(input AuthoritativeStripeAdjustmentState) (
	[]normalizedStripeAdjustmentArtifact, string, string, error,
) {
	input.WorkerID = strings.TrimSpace(input.WorkerID)
	input.StripeEventID = strings.TrimSpace(input.StripeEventID)
	input.ProviderAccountScope = strings.TrimSpace(input.ProviderAccountScope)
	input.StripeAccountID = strings.TrimSpace(input.StripeAccountID)
	input.APIVersion = strings.TrimSpace(input.APIVersion)
	input.FixtureSHA256 = strings.ToLower(strings.TrimSpace(input.FixtureSHA256))
	input.ObjectType = strings.TrimSpace(input.ObjectType)
	input.ObjectID = strings.TrimSpace(input.ObjectID)
	input.ProviderLifecycle = strings.TrimSpace(input.ProviderLifecycle)
	input.ChargeID = strings.TrimSpace(input.ChargeID)
	input.ChargeBalanceTransactionID = strings.TrimSpace(input.ChargeBalanceTransactionID)
	input.PaymentIntentID = strings.TrimSpace(input.PaymentIntentID)
	if input.NoticeID <= 0 || input.NoticeAttempts <= 0 || input.WorkerID == "" || len(input.WorkerID) > 128 ||
		!strings.HasPrefix(input.StripeEventID, "evt_") || input.ProviderAccountScope != AgentStripeAdjustmentPlatformScope ||
		!strings.HasPrefix(input.StripeAccountID, "acct_") || !validProviderReference(input.StripeAccountID) ||
		!validProviderReference(input.StripeEventID) ||
		!validProviderReference(input.ObjectID) || !validProviderReference(input.ChargeID) ||
		!strings.HasPrefix(input.ChargeBalanceTransactionID, "txn_") || !validProviderReference(input.ChargeBalanceTransactionID) ||
		(input.PaymentIntentID != "" && (!strings.HasPrefix(input.PaymentIntentID, "pi_") || !validProviderReference(input.PaymentIntentID))) ||
		!strings.HasPrefix(input.ChargeID, "ch_") || input.APIVersion != AgentStripeAdjustmentAPIVersion ||
		!validAgentAdjustmentImportText(input.ProviderLifecycle, 64) || !validStripeLowerHexSHA256(input.FixtureSHA256) ||
		(input.ObjectType != AgentStripeAdjustmentObjectRefund && input.ObjectType != AgentStripeAdjustmentObjectDispute) {
		return nil, "", "", fmt.Errorf("%w: Stripe adjustment state identity is invalid", ErrAgentStripeAdjustmentConflict)
	}
	expectedPrefix := "re_"
	if input.ObjectType == AgentStripeAdjustmentObjectDispute {
		expectedPrefix = "dp_"
	}
	if !strings.HasPrefix(input.ObjectID, expectedPrefix) || len(input.Artifacts) > 10 {
		return nil, "", "", fmt.Errorf("%w: Stripe adjustment object or artifact count is invalid", ErrAgentStripeAdjustmentConflict)
	}

	normalized := make([]normalizedStripeAdjustmentArtifact, 0, len(input.Artifacts))
	seen := make(map[string]struct{}, len(input.Artifacts))
	for _, raw := range input.Artifacts {
		item, err := normalizeStripeAdjustmentArtifact(input.ObjectType, input.ObjectID, raw)
		if err != nil {
			return nil, "", "", err
		}
		if _, duplicate := seen[item.input.BalanceTransactionID]; duplicate {
			return nil, "", "", fmt.Errorf("%w: duplicate Stripe balance transaction", ErrAgentStripeAdjustmentConflict)
		}
		seen[item.input.BalanceTransactionID] = struct{}{}
		normalized = append(normalized, item)
	}
	sort.Slice(normalized, func(i, j int) bool {
		if normalized[i].input.Created == normalized[j].input.Created {
			return normalized[i].input.BalanceTransactionID < normalized[j].input.BalanceTransactionID
		}
		return normalized[i].input.Created < normalized[j].input.Created
	})
	for _, item := range normalized {
		reinstates := item.input.ReinstatesBalanceTransactionID
		if reinstates == "" {
			continue
		}
		targetIndex := -1
		for index := range normalized {
			if normalized[index].input.BalanceTransactionID == reinstates {
				targetIndex = index
				break
			}
		}
		if targetIndex >= 0 {
			target := normalized[targetIndex]
			if target.input.Created > item.input.Created || !target.net.IsNegative() || !item.net.IsPositive() {
				return nil, "", "", fmt.Errorf("%w: Stripe reinstatement does not reference an earlier debit", ErrAgentStripeAdjustmentConflict)
			}
		}
	}
	artifactSHAs := make([]string, len(normalized))
	for index := range normalized {
		artifactSHAs[index] = normalized[index].artifactSHA
	}
	artifactBytes, err := common.Marshal(artifactSHAs)
	if err != nil {
		return nil, "", "", err
	}
	artifactDigest := sha256.Sum256(artifactBytes)
	artifactSetSHA := hex.EncodeToString(artifactDigest[:])
	stateBytes, err := common.Marshal(struct {
		Profile                    string `json:"profile"`
		Account                    string `json:"account"`
		StripeAccountID            string `json:"stripe_account_id"`
		Livemode                   bool   `json:"livemode"`
		APIVersion                 string `json:"api_version"`
		FixtureSHA256              string `json:"fixture_sha256"`
		ObjectType                 string `json:"object_type"`
		ObjectID                   string `json:"object_id"`
		Lifecycle                  string `json:"lifecycle"`
		ChargeID                   string `json:"charge_id"`
		ChargeBalanceTransactionID string `json:"charge_balance_transaction_id"`
		PaymentIntentID            string `json:"payment_intent_id"`
		ArtifactSetSHA256          string `json:"artifact_set_sha256"`
	}{AgentStripeAdjustmentProfile, input.ProviderAccountScope, input.StripeAccountID, input.Livemode, input.APIVersion,
		input.FixtureSHA256, input.ObjectType, input.ObjectID, input.ProviderLifecycle,
		input.ChargeID, input.ChargeBalanceTransactionID, input.PaymentIntentID, artifactSetSHA})
	if err != nil {
		return nil, "", "", err
	}
	stateDigest := sha256.Sum256(stateBytes)
	return normalized, artifactSetSHA, hex.EncodeToString(stateDigest[:]), nil
}

func validStripeLowerHexSHA256(value string) bool {
	if len(value) != 64 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size && value == strings.ToLower(value)
}

func normalizeStripeAdjustmentArtifact(objectType, objectID string, raw AuthoritativeStripeAdjustmentArtifact) (normalizedStripeAdjustmentArtifact, error) {
	raw.BalanceTransactionID = strings.TrimSpace(raw.BalanceTransactionID)
	raw.TransactionType = strings.TrimSpace(raw.TransactionType)
	raw.ReportingCategory = strings.TrimSpace(raw.ReportingCategory)
	raw.SourceType = strings.TrimSpace(raw.SourceType)
	raw.SourceID = strings.TrimSpace(raw.SourceID)
	raw.Status = strings.TrimSpace(raw.Status)
	raw.Currency = strings.ToUpper(strings.TrimSpace(raw.Currency))
	raw.ReinstatesBalanceTransactionID = strings.TrimSpace(raw.ReinstatesBalanceTransactionID)
	if !strings.HasPrefix(raw.BalanceTransactionID, "txn_") || !validProviderReference(raw.BalanceTransactionID) ||
		raw.SourceID != objectID || raw.Status != "available" || raw.Created <= 0 || raw.AvailableOn <= 0 ||
		time.Unix(raw.Created, 0).UTC().After(time.Now().UTC().Add(10*time.Minute)) ||
		!validAgentAdjustmentImportText(raw.TransactionType, 64) || !validAgentAdjustmentImportText(raw.ReportingCategory, 64) ||
		!validAgentAdjustmentImportText(raw.SourceType, 32) || len(raw.Currency) < 3 || len(raw.Currency) > 16 ||
		(raw.ReinstatesBalanceTransactionID != "" && (!strings.HasPrefix(raw.ReinstatesBalanceTransactionID, "txn_") || !validProviderReference(raw.ReinstatesBalanceTransactionID))) {
		return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe balance transaction identity is invalid", ErrAgentStripeAdjustmentConflict)
	}
	expectedSource := "refund"
	if objectType == AgentStripeAdjustmentObjectDispute {
		expectedSource = "dispute"
	}
	if raw.SourceType != expectedSource || raw.AmountMinor-raw.FeeMinor != raw.NetMinor ||
		(raw.AmountMinor == 0 && raw.FeeMinor == 0 && raw.NetMinor == 0) {
		return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe balance transaction equation or source is invalid", ErrAgentStripeAdjustmentConflict)
	}
	if err := validateStripeArtifactCategory(objectType, raw); err != nil {
		return normalizedStripeAdjustmentArtifact{}, err
	}

	details := make([]stripeFeeDetailCanonical, 0, len(raw.FeeDetails))
	var detailTotal int64
	for _, detail := range raw.FeeDetails {
		currency := strings.ToUpper(strings.TrimSpace(detail.Currency))
		typeName := strings.TrimSpace(detail.Type)
		application := strings.TrimSpace(detail.Application)
		if currency != raw.Currency || !validAgentAdjustmentImportText(typeName, 64) ||
			(application != "" && !validProviderReference(application)) {
			return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe fee detail is invalid", ErrAgentStripeAdjustmentConflict)
		}
		if (detail.AmountMinor > 0 && detailTotal > int64(^uint64(0)>>1)-detail.AmountMinor) ||
			(detail.AmountMinor < 0 && detailTotal < -int64(^uint64(0)>>1)-1-detail.AmountMinor) {
			return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe fee detail overflows", ErrAgentStripeAdjustmentConflict)
		}
		detailTotal += detail.AmountMinor
		details = append(details, stripeFeeDetailCanonical{
			AmountMinor: strconv.FormatInt(detail.AmountMinor, 10), Currency: currency,
			Type: typeName, Application: application,
		})
	}
	if detailTotal != raw.FeeMinor {
		return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe fee details do not equal the transaction fee", ErrAgentStripeAdjustmentConflict)
	}
	sort.Slice(details, func(i, j int) bool {
		left := details[i].Type + "\x00" + details[i].Currency + "\x00" + details[i].Application + "\x00" + details[i].AmountMinor
		right := details[j].Type + "\x00" + details[j].Currency + "\x00" + details[j].Application + "\x00" + details[j].AmountMinor
		return left < right
	})
	detailBytes, err := common.Marshal(details)
	if err != nil {
		return normalizedStripeAdjustmentArtifact{}, err
	}
	detailDigest := sha256.Sum256(detailBytes)
	feeSHA := hex.EncodeToString(detailDigest[:])
	scale, scaleErr := TopUpCurrencyScale(raw.Currency)
	if scaleErr != nil {
		return normalizedStripeAdjustmentArtifact{}, fmt.Errorf("%w: Stripe balance currency is invalid", ErrAgentStripeAdjustmentConflict)
	}
	exponent := -scale
	gross := decimal.NewFromInt(raw.AmountMinor).Shift(exponent)
	fee := decimal.NewFromInt(raw.FeeMinor).Shift(exponent)
	net := decimal.NewFromInt(raw.NetMinor).Shift(exponent)
	canonicalBytes, err := common.Marshal(stripeArtifactCanonical{
		BalanceTransactionID: raw.BalanceTransactionID, TransactionType: raw.TransactionType,
		ReportingCategory: raw.ReportingCategory, SourceType: raw.SourceType, SourceID: raw.SourceID,
		Status: raw.Status, Currency: raw.Currency, AmountMinor: strconv.FormatInt(raw.AmountMinor, 10),
		FeeMinor: strconv.FormatInt(raw.FeeMinor, 10), NetMinor: strconv.FormatInt(raw.NetMinor, 10),
		FeeDetailsSHA256: feeSHA, Created: raw.Created, AvailableOn: raw.AvailableOn,
		ReinstatesBalanceTransactionID: raw.ReinstatesBalanceTransactionID,
	})
	if err != nil {
		return normalizedStripeAdjustmentArtifact{}, err
	}
	artifactDigest := sha256.Sum256(canonicalBytes)
	return normalizedStripeAdjustmentArtifact{
		input: raw, gross: gross, fee: fee, net: net, feeSHA: feeSHA,
		artifactSHA: hex.EncodeToString(artifactDigest[:]), byteLength: int64(len(canonicalBytes)),
	}, nil
}

func validateStripeArtifactCategory(objectType string, raw AuthoritativeStripeAdjustmentArtifact) error {
	valid := false
	switch raw.ReportingCategory {
	case AgentStripeArtifactCategoryRefund:
		valid = objectType == AgentStripeAdjustmentObjectRefund &&
			(raw.TransactionType == "refund" || raw.TransactionType == "payment_refund") && raw.AmountMinor < 0 && raw.NetMinor < 0
	case AgentStripeArtifactCategoryRefundFailure:
		valid = objectType == AgentStripeAdjustmentObjectRefund &&
			raw.TransactionType == "refund_failure" &&
			raw.AmountMinor > 0 && raw.NetMinor > 0 && raw.ReinstatesBalanceTransactionID != ""
	case AgentStripeArtifactCategoryDispute:
		valid = objectType == AgentStripeAdjustmentObjectDispute && raw.TransactionType == "adjustment" && raw.AmountMinor < 0 && raw.NetMinor < 0
	case AgentStripeArtifactCategoryDisputeReversal:
		valid = objectType == AgentStripeAdjustmentObjectDispute && raw.TransactionType == "adjustment" && raw.AmountMinor > 0 && raw.NetMinor > 0 &&
			raw.ReinstatesBalanceTransactionID != ""
	}
	if !valid {
		return fmt.Errorf("%w: Stripe transaction type/reporting category/sign is unsupported", ErrAgentStripeAdjustmentConflict)
	}
	return nil
}

func lockStripeAdjustmentParentTx(tx *gorm.DB, chargeID, chargeBalanceTransactionID, paymentIntentID string) (*AgentPaymentReconciliation, error) {
	references := []string{chargeID}
	if paymentIntentID != "" {
		references = append(references, paymentIntentID)
	}
	var parents []AgentPaymentReconciliation
	query := tx.Where("payment_provider = ? AND provider_payment_reference IN ?", PaymentProviderStripe, references)
	if tx.Dialector.Name() != "sqlite" {
		query = query.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := query.Find(&parents).Error; err != nil {
		return nil, err
	}
	if len(parents) != 1 {
		return nil, fmt.Errorf("%w: Stripe adjustment has no unique reconciled parent", ErrAgentStripeAdjustmentConflict)
	}
	parent := &parents[0]
	if parent.Status != AgentPaymentReconciliationStatusOutboxReady || parent.OutboxSequence <= 0 ||
		parent.ChannelFeeAmount == nil || parent.NetAmount == nil || parent.NormalizedNetUAmount == nil ||
		parent.FxRate == nil || parent.FeeEvidenceReference == nil {
		return nil, fmt.Errorf("%w: Stripe parent payment is not fully reconciled", ErrAgentStripeAdjustmentConflict)
	}
	if *parent.FeeEvidenceReference != "stripe:balance_transaction:"+chargeBalanceTransactionID {
		return nil, fmt.Errorf("%w: Stripe Charge balance transaction does not match parent evidence", ErrAgentStripeAdjustmentConflict)
	}
	var outbox AgentEventOutbox
	if err := tx.Where("source_sequence = ? AND event_id = ?", parent.OutboxSequence, parent.EventID).First(&outbox).Error; err != nil {
		return nil, err
	}
	if outbox.Status != AgentEventOutboxStatusSent || outbox.DeliveredAt <= 0 {
		return nil, fmt.Errorf("%w: Stripe parent payment has not been delivered", ErrAgentStripeAdjustmentConflict)
	}
	return parent, nil
}

type stripeProjectedBusinessEffect struct {
	effect  agentPaymentEffectAmounts
	version int
}

func projectStripeTopUpBusinessEffectsTx(
	tx *gorm.DB,
	input AuthoritativeStripeAdjustmentState,
	parent *AgentPaymentReconciliation,
	artifacts []*AgentStripeAdjustmentArtifact,
) (map[string]stripeProjectedBusinessEffect, error) {
	if tx == nil || parent == nil {
		return nil, ErrAgentStripeAdjustmentConflict
	}
	result := make(map[string]stripeProjectedBusinessEffect, len(artifacts))
	for _, artifact := range artifacts {
		gross, grossErr := parseFinancialDecimal(artifact.ProviderGrossEffect, 6)
		fee, feeErr := parseFinancialDecimal(artifact.ProviderFeeEffect, 6)
		if grossErr != nil || feeErr != nil {
			return nil, ErrAgentStripeAdjustmentConflict
		}
		category := AgentProviderEffectFee
		if artifact.ReportingCategory == AgentStripeArtifactCategoryRefund || artifact.ReportingCategory == AgentStripeArtifactCategoryRefundFailure {
			category = AgentProviderEffectRefund
		} else if artifact.ReportingCategory == AgentStripeArtifactCategoryDispute || artifact.ReportingCategory == AgentStripeArtifactCategoryDisputeReversal {
			category = AgentProviderEffectChargeback
		}
		effect, version, err := projectTopUpProviderAdjustmentTx(
			tx, parent, category, input.ObjectID, gross, fee,
			parent.PricingVersion == TopUpPricingVersion && category == AgentProviderEffectRefund && gross.IsNegative(),
		)
		if err != nil {
			return nil, fmt.Errorf("%w: Stripe top-up business effect: %v", ErrAgentStripeAdjustmentConflict, err)
		}
		if version == agentPaymentBusinessEffectVersion && gross.IsPositive() {
			if artifact.ReinstatesBalanceTransactionID == "" {
				return nil, ErrAgentStripeAdjustmentConflict
			}
			var targetEffect agentPaymentEffectAmounts
			if target, exists := result[artifact.ReinstatesBalanceTransactionID]; exists {
				targetEffect = target.effect
			} else {
				var targetArtifact AgentStripeAdjustmentArtifact
				if err := tx.Where(
					"provider_account_scope = ? AND stripe_account_id = ? AND balance_transaction_id = ?",
					input.ProviderAccountScope, input.StripeAccountID, artifact.ReinstatesBalanceTransactionID,
				).First(&targetArtifact).Error; err != nil {
					return nil, err
				}
				if targetArtifact.PaymentReconciliationID != parent.ID || targetArtifact.SignedAdjustmentID == "" {
					return nil, ErrAgentStripeAdjustmentConflict
				}
				var target AgentPaymentSignedAdjustment
				if err := tx.Where("adjustment_id = ?", targetArtifact.SignedAdjustmentID).First(&target).Error; err != nil {
					return nil, err
				}
				var targetErr error
				targetEffect, targetErr = agentPaymentSignedBusinessEffects(&target)
				if targetErr != nil || target.PaymentReconciliationID != parent.ID {
					return nil, ErrAgentStripeAdjustmentConflict
				}
			}
			if !targetEffect.gross.IsNegative() {
				return nil, ErrAgentStripeAdjustmentConflict
			}
			fxRate, fxErr := parseFinancialDecimal(*parent.FxRate, 8)
			if fxErr != nil || !fxRate.IsPositive() {
				return nil, ErrAgentStripeAdjustmentConflict
			}
			effect.gross = targetEffect.gross.Neg()
			effect.net = effect.gross.Sub(effect.fee)
			effect.normalized = effect.net.Div(fxRate).Round(6)
		}
		result[artifact.BalanceTransactionID] = stripeProjectedBusinessEffect{effect: effect, version: version}
	}
	return result, nil
}

func persistStripeNativeSignedAdjustmentsTx(
	tx *gorm.DB,
	input AuthoritativeStripeAdjustmentState,
	parent *AgentPaymentReconciliation,
	evidence *AgentStripeAdjustmentEvidenceSet,
	artifacts []*AgentStripeAdjustmentArtifact,
	objectStateSHA string,
) ([]*AgentPaymentSignedAdjustment, *AgentPaymentCorrectionRequest, error) {
	if tx == nil || parent == nil || evidence == nil || len(artifacts) == 0 {
		return nil, nil, ErrAgentStripeAdjustmentConflict
	}
	paidAt, err := time.Parse(time.RFC3339Nano, parent.PaidAt)
	if err != nil || paidAt.Location() != time.UTC {
		return nil, nil, fmt.Errorf("%w: Stripe parent paid_at is invalid", ErrAgentStripeAdjustmentConflict)
	}
	period := agentPaymentPeriodForTime(paidAt)
	fxRate, err := parseFinancialDecimal(*parent.FxRate, 8)
	if err != nil || !fxRate.IsPositive() || period == "" {
		return nil, nil, fmt.Errorf("%w: Stripe parent FX or business period is invalid", ErrAgentStripeAdjustmentConflict)
	}
	effectiveNet, err := parseFinancialDecimal(*parent.NetAmount, 6)
	if err != nil || !effectiveNet.IsPositive() {
		return nil, nil, fmt.Errorf("%w: Stripe parent net is invalid", ErrAgentStripeAdjustmentConflict)
	}
	maximumOrderVersion := parent.OrderVersion
	maximumStateVersion := int64(0)
	var legacy []AgentPaymentAdjustment
	if err := tx.Where("global_payment_id = ?", parent.GlobalPaymentID).Order("id asc").Find(&legacy).Error; err != nil {
		return nil, nil, err
	}
	for _, prior := range legacy {
		if prior.Status != AgentPaymentAdjustmentStatusOutboxReady || prior.OutboxSequence <= 0 || prior.OrderVersion <= parent.OrderVersion {
			return nil, nil, fmt.Errorf("%w: prior callback adjustment is not final", ErrAgentStripeAdjustmentConflict)
		}
		priorNet, parseErr := parseFinancialDecimal(prior.NetAdjustmentAmount, 6)
		if parseErr != nil || priorNet.IsNegative() {
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		effectiveNet = effectiveNet.Sub(priorNet)
		if prior.OrderVersion > maximumOrderVersion {
			maximumOrderVersion = prior.OrderVersion
		}
	}
	var existing []AgentPaymentSignedAdjustment
	if err := tx.Where("global_payment_id = ?", parent.GlobalPaymentID).Order("id asc").Find(&existing).Error; err != nil {
		return nil, nil, err
	}
	for _, prior := range existing {
		effect, effectErr := agentPaymentSignedBusinessEffects(&prior)
		if effectErr != nil ||
			prior.PaymentProvider != PaymentProviderStripe || prior.Currency != parent.Currency || prior.EvidenceClaimID <= 0 {
			return nil, nil, fmt.Errorf("%w: prior signed adjustment is invalid", ErrAgentStripeAdjustmentConflict)
		}
		if prior.Active {
			effectiveNet = effectiveNet.Add(effect.net)
		}
		if prior.OrderVersion > maximumOrderVersion {
			maximumOrderVersion = prior.OrderVersion
		}
		if prior.AdjustmentStateVersion > maximumStateVersion {
			maximumStateVersion = prior.AdjustmentStateVersion
		}
	}
	projectedEffects, err := projectStripeTopUpBusinessEffectsTx(tx, input, parent, artifacts)
	if err != nil {
		return nil, nil, err
	}
	for _, artifact := range artifacts {
		projected, exists := projectedEffects[artifact.BalanceTransactionID]
		if !exists {
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		effectiveNet = effectiveNet.Add(projected.effect.net)
	}
	policy := AgentAdjustmentPolicyReady
	correctionStatus := AgentPaymentCorrectionStatusPending
	lastError := ""
	if effectiveNet.IsNegative() {
		policy = AgentAdjustmentPolicyBlockedNegativeNet
		correctionStatus = AgentPaymentCorrectionStatusBlockedPolicy
		lastError = "effective provider net is negative; publishing requires an explicit audited policy"
	}

	newByTransaction := make(map[string]*AgentPaymentSignedAdjustment, len(artifacts))
	states := make([]*AgentPaymentSignedAdjustment, 0, len(artifacts))
	now := common.GetTimestamp()
	for _, artifact := range artifacts {
		maximumOrderVersion++
		maximumStateVersion++
		gross, _ := parseFinancialDecimal(artifact.ProviderGrossEffect, 6)
		fee, _ := parseFinancialDecimal(artifact.ProviderFeeEffect, 6)
		net, _ := parseFinancialDecimal(artifact.ProviderNetEffect, 6)
		normalized := net.Div(fxRate).Round(6)
		projected, exists := projectedEffects[artifact.BalanceTransactionID]
		if !exists {
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		category := AgentProviderEffectFee
		if artifact.ReportingCategory == AgentStripeArtifactCategoryRefund || artifact.ReportingCategory == AgentStripeArtifactCategoryRefundFailure {
			category = AgentProviderEffectRefund
		} else if artifact.ReportingCategory == AgentStripeArtifactCategoryDispute || artifact.ReportingCategory == AgentStripeArtifactCategoryDisputeReversal {
			category = AgentProviderEffectChargeback
		}
		reinstatesID := ""
		if artifact.ReinstatesBalanceTransactionID != "" {
			if batchTarget := newByTransaction[artifact.ReinstatesBalanceTransactionID]; batchTarget != nil {
				reinstatesID = batchTarget.AdjustmentID
			} else {
				var target AgentStripeAdjustmentArtifact
				if err := tx.Where("provider_account_scope = ? AND stripe_account_id = ? AND balance_transaction_id = ?", input.ProviderAccountScope, input.StripeAccountID, artifact.ReinstatesBalanceTransactionID).
					First(&target).Error; err != nil {
					return nil, nil, err
				}
				if target.PaymentReconciliationID != parent.ID || target.ObjectType != input.ObjectType ||
					target.ObjectID != input.ObjectID || target.SignedAdjustmentID == "" {
					return nil, nil, ErrAgentStripeAdjustmentConflict
				}
				reinstatesID = target.SignedAdjustmentID
			}
			var restorationCount int64
			if err := tx.Model(&AgentPaymentSignedAdjustment{}).Where("reinstates_adjustment_id = ?", reinstatesID).
				Count(&restorationCount).Error; err != nil {
				return nil, nil, err
			}
			if restorationCount != 0 {
				return nil, nil, ErrAgentStripeAdjustmentConflict
			}
		}
		authorityRecordID := "stripe_adjustment_artifact:" + strconv.FormatInt(artifact.ID, 10)
		adjustmentID := agentSignedAdjustmentID(PaymentProviderStripe, input.ProviderAccountScope, AgentPaymentAdjustmentImportLine{
			ProviderArtifactType: "stripe_balance_transaction", ProviderArtifactID: artifact.BalanceTransactionID,
			ProviderObjectType: input.ObjectType, ProviderObjectID: input.ObjectID,
			AdjustmentStateVersion: maximumStateVersion, RowSHA256: artifact.ArtifactSHA256,
		})
		feeEvidence := "stripe:balance_transaction:" + artifact.BalanceTransactionID
		state := &AgentPaymentSignedAdjustment{
			AdjustmentID: adjustmentID, AuthoritySource: AgentAdjustmentAuthorityProviderAPI,
			AuthorityRecordID: authorityRecordID, ReportID: 0, ImportLineID: 0,
			PaymentReconciliationID: parent.ID, GlobalPaymentID: parent.GlobalPaymentID,
			SourceOrderID: parent.SourceOrderID, OrderVersion: maximumOrderVersion, BusinessPeriod: period,
			PaymentProvider: PaymentProviderStripe, ProviderAccountScope: input.ProviderAccountScope,
			ProviderPaymentReference: parent.ProviderPaymentReference,
			ProviderObjectType:       input.ObjectType, ProviderObjectID: input.ObjectID,
			ProviderArtifactType: "stripe_balance_transaction", ProviderArtifactID: artifact.BalanceTransactionID,
			ArtifactReferenceSHA256:      agentAdjustmentArtifactReferenceSHA(PaymentProviderStripe, input.ProviderAccountScope, artifact.BalanceTransactionID),
			ProviderStateSHA256:          agentAdjustmentProviderStateSHA(PaymentProviderStripe, input.ProviderAccountScope, input.ObjectType, input.ObjectID, maximumStateVersion),
			ProviderLifecycle:            input.ProviderLifecycle + ":" + artifact.ReportingCategory,
			AdjustmentStateVersion:       maximumStateVersion,
			ReinstatesProviderArtifactID: artifact.ReinstatesBalanceTransactionID, ReinstatesAdjustmentID: reinstatesID,
			ProviderEffectCategory: category, ProviderGrossEffect: gross.StringFixed(6),
			ProviderFeeEffect: fee.StringFixed(6), ProviderNetEffect: net.StringFixed(6),
			NormalizedUEffect: normalized.StringFixed(6), Currency: parent.Currency, FxRate: fxRate.StringFixed(8),
			BusinessEffectVersion: projected.version,
			BusinessGrossEffect:   projected.effect.gross.StringFixed(6), BusinessFeeEffect: projected.effect.fee.StringFixed(6),
			BusinessNetEffect: projected.effect.net.StringFixed(6), NormalizedBusinessUEffect: projected.effect.normalized.StringFixed(6),
			FeeEvidenceReference: feeEvidence, EvidenceArtifactSHA256: artifact.ArtifactSHA256,
			EvidenceLocator:    "stripe:balance_transaction:" + artifact.BalanceTransactionID,
			EvidenceByteOffset: 0, EvidenceByteLength: artifact.CanonicalByteLength,
			OriginalFileSHA256: artifact.ArtifactSHA256, RowLocator: "stripe:balance_transaction:" + artifact.BalanceTransactionID,
			RowSHA256: artifact.ArtifactSHA256, AdjustedAt: utcMicrosecondText(time.Unix(artifact.Created, 0).UTC()),
			PolicyStatus: policy, Active: true, CreatedAt: now,
		}
		created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(state)
		if created.Error != nil {
			return nil, nil, created.Error
		}
		if created.RowsAffected != 1 || state.ID <= 0 {
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		if err := claimAgentPaymentEvidenceTx(
			tx, PaymentProviderStripe, feeEvidence, AgentPaymentEvidenceFactStripeAdjustmentState, state.ID,
		); err != nil {
			return nil, nil, fmt.Errorf("%w: %w", ErrAgentStripeAdjustmentConflict, err)
		}
		var claim AgentPaymentEvidenceClaim
		if err := tx.Where("evidence_key_sha256 = ?", agentPaymentEvidenceKey(PaymentProviderStripe, feeEvidence)).First(&claim).Error; err != nil {
			return nil, nil, err
		}
		if claim.FactType != AgentPaymentEvidenceFactStripeAdjustmentState || claim.FactID != state.ID {
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		if update := tx.Model(&AgentPaymentSignedAdjustment{}).Where("id = ? AND evidence_claim_id = 0", state.ID).
			Update("evidence_claim_id", claim.ID); update.Error != nil || update.RowsAffected != 1 {
			if update.Error != nil {
				return nil, nil, update.Error
			}
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		state.EvidenceClaimID = claim.ID
		if update := tx.Model(&AgentStripeAdjustmentArtifact{}).Where("id = ? AND signed_adjustment_id = ''", artifact.ID).
			Update("signed_adjustment_id", state.AdjustmentID); update.Error != nil || update.RowsAffected != 1 {
			if update.Error != nil {
				return nil, nil, update.Error
			}
			return nil, nil, ErrAgentStripeAdjustmentConflict
		}
		artifact.SignedAdjustmentID = state.AdjustmentID
		states = append(states, state)
		newByTransaction[artifact.BalanceTransactionID] = state
	}

	stateIDs := make([]int64, len(states))
	for index := range states {
		stateIDs[index] = states[index].ID
	}
	requestBytes, err := common.Marshal(struct {
		EvidenceSetID string  `json:"evidence_set_id"`
		Period        string  `json:"period"`
		StateIDs      []int64 `json:"state_ids"`
		PolicyStatus  string  `json:"policy_status"`
	}{evidence.EvidenceSetID, period, stateIDs, policy})
	if err != nil {
		return nil, nil, err
	}
	requestDigest := sha256.Sum256(requestBytes)
	requestSHA := hex.EncodeToString(requestDigest[:])
	authorityRequestID := "stripe_evidence_set:" + strconv.FormatInt(evidence.ID, 10)
	correction := &AgentPaymentCorrectionRequest{
		RequestID: "corr_" + requestSHA[:48], Period: period, ImportReportID: 0,
		AuthoritySource: AgentAdjustmentAuthorityProviderAPI, AuthorityRequestID: authorityRequestID,
		TriggeringAdjustmentStateID: states[0].ID, Reason: "stripe_provider_adjustment",
		EvidenceSHA256: objectStateSHA, RequestContentSHA256: requestSHA,
		Status: correctionStatus, PolicyStatus: policy, TargetGeneration: 0, ManifestID: 0,
		NextAttemptAt: now, LastError: lastError, CreatedAt: now,
	}
	createdCorrection := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(correction)
	if createdCorrection.Error != nil {
		return nil, nil, createdCorrection.Error
	}
	if createdCorrection.RowsAffected != 1 || correction.ID <= 0 {
		return nil, nil, ErrAgentStripeAdjustmentConflict
	}
	updateEvidence := tx.Model(&AgentStripeAdjustmentEvidenceSet{}).
		Where("id = ? AND correction_request_id = 0", evidence.ID).
		Update("correction_request_id", correction.ID)
	if updateEvidence.Error != nil {
		return nil, nil, updateEvidence.Error
	}
	if updateEvidence.RowsAffected != 1 {
		return nil, nil, ErrAgentStripeAdjustmentConflict
	}
	evidence.CorrectionRequestID = correction.ID
	return states, correction, nil
}
