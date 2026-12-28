package model

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	EnterpriseQuotaSchemaVersion                    = 3
	EnterpriseRawQuotaRateNumeratorSnapshot   int64 = 5000000
	EnterpriseRawQuotaRateDenominatorSnapshot int64 = 73
	EnterpriseQuotaPerCreditUnit              int64 = 500000 // legacy v2 snapshot only
	EnterpriseCurrency                              = "CNY"
	EnterpriseConversionRoundingMode                = "HALF_UP"
	EnterpriseHandlingFeeBPS                        = 500
	EnterpriseCommissionRateBPS                     = 3000
	EnterprisePricingVersion                        = "enterprise-cny-v2"
	EnterpriseConversionPolicyVersion               = int64(2)
	EnterpriseConversionDigestVersion               = "sha256-canonical-json-v2"
	EnterpriseTermsVersion                          = int64(1)
)

var (
	ErrEnterpriseNotFound       = errors.New("enterprise account not found")
	ErrEnterpriseConflict       = errors.New("enterprise request conflicts with a previous request")
	ErrEnterpriseInsufficient   = errors.New("enterprise credit units are insufficient")
	ErrEnterpriseEmployeeAbsent = errors.New("answer employee account not found")
	ErrEnterpriseConversionNone = errors.New("enterprise conversion details are unavailable")
	ErrEnterpriseInvariant      = errors.New("enterprise accounting invariant mismatch")
)

// Enterprise wallet stores purchased face-value units, not converted raw
// quota. Every quota-bearing column is BIGINT and every internal API encodes it
// as a decimal string.
type EnterpriseWallet struct {
	EnterpriseID            string `gorm:"type:varchar(64);primaryKey"`
	AvailableCreditUnits    int64  `gorm:"type:bigint;not null;default:0"`
	PendingOrderCreditUnits int64  `gorm:"type:bigint;not null;default:0"`
	FrozenCreditUnits       int64  `gorm:"type:bigint;not null;default:0"`
	Revision                int64  `gorm:"type:bigint;not null;default:1"`
	CreatedAt               int64  `gorm:"not null"`
	UpdatedAt               int64  `gorm:"not null"`
}

type EnterpriseWalletTransaction struct {
	ID                   string  `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID         string  `gorm:"type:varchar(64);not null;index"`
	EnterpriseTransferID *string `gorm:"type:varchar(64);uniqueIndex:ux_enterprise_wallet_transfer"`
	EventType            string  `gorm:"type:varchar(32);not null;index"`
	CreditUnitsDelta     int64   `gorm:"type:bigint;not null"`
	AvailableAfter       int64   `gorm:"type:bigint;not null"`
	PendingOrdersAfter   int64   `gorm:"type:bigint;not null"`
	SourceType           string  `gorm:"type:varchar(32);not null;index;uniqueIndex:ux_enterprise_wallet_source,priority:1"`
	SourceID             string  `gorm:"type:varchar(64);not null;index;uniqueIndex:ux_enterprise_wallet_source,priority:2"`
	WalletRevision       int64   `gorm:"type:bigint;not null"`
	CreatedAt            int64   `gorm:"not null;index"`
}

type EnterpriseCreditLot struct {
	ID                              string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID                    string `gorm:"type:varchar(64);not null;index:idx_enterprise_lot_fifo,priority:1"`
	SourceOrderID                   string `gorm:"type:varchar(64);not null;uniqueIndex"`
	OriginalCreditUnits             int64  `gorm:"type:bigint;not null"`
	RemainingCreditUnits            int64  `gorm:"type:bigint;not null"`
	QuotaPerCreditUnitSnapshot      int64  `gorm:"type:bigint;not null"`
	QuotaConversionPolicyVersion    int64  `gorm:"type:bigint;not null"`
	Currency                        string `gorm:"type:char(3);not null;default:''"`
	RawQuotaRateNumeratorSnapshot   int64  `gorm:"type:bigint;not null;default:0"`
	RawQuotaRateDenominatorSnapshot int64  `gorm:"type:bigint;not null;default:0"`
	ConversionRoundingMode          string `gorm:"type:varchar(16);not null;default:''"`
	CumulativeConsumedCNY           int64  `gorm:"type:bigint;not null;default:0"`
	NonConversionDebitedCNY         int64  `gorm:"type:bigint;not null;default:0"`
	RawConvertedTotal               int64  `gorm:"type:bigint;not null;default:0"`
	CreditedAt                      int64  `gorm:"not null;index:idx_enterprise_lot_fifo,priority:2"`
	Revision                        int64  `gorm:"type:bigint;not null;default:1"`
}

type EnterpriseCapacityReservation struct {
	ID           string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID string `gorm:"type:varchar(64);not null;index"`
	OrderID      string `gorm:"type:varchar(64);not null;uniqueIndex"`
	CreditUnits  int64  `gorm:"type:bigint;not null"`
	Status       string `gorm:"type:varchar(24);not null;index"`
	CreatedAt    int64  `gorm:"not null"`
	UpdatedAt    int64  `gorm:"not null"`
}

type EnterpriseRechargeOrder struct {
	EnterprisePointsPurchase
	ID                              string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID                    string `gorm:"type:varchar(64);not null;index"`
	PackageCode                     string `gorm:"type:varchar(32);not null"`
	PaymentProvider                 string `gorm:"type:varchar(32);not null"`
	PricingVersion                  string `gorm:"type:varchar(32);not null"`
	PricingDigest                   string `gorm:"type:char(64);not null"`
	OrderVersion                    int64  `gorm:"type:bigint;not null;default:1"`
	Status                          string `gorm:"type:varchar(32);not null;index"`
	PaymentStatus                   string `gorm:"type:varchar(32);not null"`
	WalletCreditStatus              string `gorm:"type:varchar(32);not null"`
	CommissionStatus                string `gorm:"type:varchar(32);not null"`
	CreditUnits                     int64  `gorm:"type:bigint;not null"`
	BaseAmount                      string `gorm:"type:decimal(18,2);not null"`
	HandlingFeeBasisPoints          int    `gorm:"not null"`
	HandlingFeeAmount               string `gorm:"type:decimal(18,2);not null"`
	ChargedAmount                   string `gorm:"type:decimal(18,2);not null"`
	Currency                        string `gorm:"type:char(3);not null"`
	QuotaConversionPolicyVersion    int64  `gorm:"type:bigint;not null"`
	QuotaPerCreditUnitSnapshot      int64  `gorm:"type:bigint;not null"`
	RawQuotaRateNumeratorSnapshot   int64  `gorm:"type:bigint;not null;default:0"`
	RawQuotaRateDenominatorSnapshot int64  `gorm:"type:bigint;not null;default:0"`
	ConversionRoundingMode          string `gorm:"type:varchar(16);not null;default:''"`
	CapacityReservationID           string `gorm:"type:varchar(64);not null;uniqueIndex"`
	PaymentTradeNo                  string `gorm:"type:varchar(64);not null;uniqueIndex"`
	PaymentRedirectURL              string `gorm:"type:text;not null"`
	SuccessReturnID                 string `gorm:"type:varchar(128);not null"`
	CommissionScope                 string `gorm:"type:varchar(16);not null"`
	CommissionPolicy                string `gorm:"type:varchar(32);not null"`
	ServiceProviderID               string `gorm:"type:varchar(64);not null;index"`
	BindingVersion                  int64  `gorm:"type:bigint;not null"`
	QualificationVersion            int64  `gorm:"type:bigint;not null"`
	CommissionRateBPS               int64  `gorm:"not null"`
	RefundPolicy                    string `gorm:"type:varchar(24);not null"`
	InvoicePolicy                   string `gorm:"type:varchar(24);not null"`
	TermsVersion                    int64  `gorm:"type:bigint;not null"`
	AcceptedAt                      int64  `gorm:"not null"`
	AcceptedBy                      string `gorm:"type:varchar(64);not null"`
	IdempotencyScope                string `gorm:"type:varchar(320);not null;uniqueIndex"`
	RequestDigest                   string `gorm:"type:char(64);not null"`
	// An unpaid order has no provider receipt. NULL keeps the unique index
	// available for real payment IDs while allowing multiple pending orders.
	GlobalPaymentID          string `gorm:"type:varchar(128);default:null;uniqueIndex"`
	PaymentEvidenceReference string `gorm:"type:varchar(256)"`
	PaidAt                   int64  `gorm:"not null;default:0"`
	CreatedAt                int64  `gorm:"not null;index"`
	UpdatedAt                int64  `gorm:"not null"`
}

type EnterpriseRechargeQuote struct {
	PricingDigest   string `gorm:"type:char(64);primaryKey"`
	PackageCode     string `gorm:"type:varchar(32);not null;index"`
	PaymentProvider string `gorm:"type:varchar(32);not null"`
	PricingVersion  string `gorm:"type:varchar(32);not null;default:'';index"`
	ExpiresAt       int64  `gorm:"not null;index"`
	CreatedAt       int64  `gorm:"not null"`
}

type EnterpriseQuotaTransfer struct {
	ID                              string  `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID                    string  `gorm:"type:varchar(64);not null;index"`
	AnswerAccountID                 string  `gorm:"type:varchar(64);not null;index"`
	QuotaSchemaVersion              int     `gorm:"not null;default:0"`
	SourceType                      string  `gorm:"type:varchar(32);not null;default:'';uniqueIndex:ux_enterprise_transfer_source,priority:1"`
	SourceRequestID                 string  `gorm:"type:varchar(64);not null;uniqueIndex:ux_enterprise_transfer_source,priority:2"`
	PolicyRevision                  int64   `gorm:"type:bigint;not null;default:0"`
	OccurredBy                      string  `gorm:"type:varchar(64);not null;default:''"`
	CreditUnits                     int64   `gorm:"type:bigint;not null"`
	Currency                        string  `gorm:"type:char(3);not null;default:''"`
	RawQuotaRateNumeratorSnapshot   int64   `gorm:"type:bigint;not null;default:0"`
	RawQuotaRateDenominatorSnapshot int64   `gorm:"type:bigint;not null;default:0"`
	ConversionRoundingMode          string  `gorm:"type:varchar(16);not null;default:''"`
	Status                          string  `gorm:"type:varchar(24);not null;index"`
	ReasonCode                      string  `gorm:"type:varchar(64);not null"`
	Retryable                       bool    `gorm:"not null"`
	ConvertedQuota                  int64   `gorm:"type:bigint;not null"`
	ConversionReceiptID             string  `gorm:"type:varchar(64);not null"`
	ConversionReceiptKey            *string `gorm:"type:varchar(64);uniqueIndex:ux_enterprise_conversion_receipt"`
	ConversionLotCount              int64   `gorm:"type:bigint;not null"`
	ConversionDigest                string  `gorm:"type:char(64);not null"`
	ConversionDigestVersion         string  `gorm:"type:varchar(32);not null;default:''"`
	EnterpriseTransactionID         string  `gorm:"type:varchar(64);not null"`
	EmployeeQuotaTransactionID      string  `gorm:"type:varchar(64);not null"`
	EnterpriseCreditUnitsAfter      int64   `gorm:"type:bigint;not null"`
	EmployeePaidQuotaAfter          int64   `gorm:"type:bigint;not null"`
	EmployeeTotalQuotaAfter         int64   `gorm:"type:bigint;not null"`
	WalletRevision                  int64   `gorm:"type:bigint;not null"`
	IdempotencyScope                string  `gorm:"type:varchar(320);not null;uniqueIndex"`
	RequestDigest                   string  `gorm:"type:char(64);not null"`
	CommittedAt                     int64   `gorm:"not null"`
	CreatedAt                       int64   `gorm:"not null;index"`
}

type EnterpriseWalletAdjustment struct {
	ID                              string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID                    string `gorm:"type:varchar(64);not null;index"`
	DecisionID                      string `gorm:"type:varchar(64);not null;uniqueIndex:ux_enterprise_wallet_adjustment_decision"`
	DecisionVersion                 int64  `gorm:"type:bigint;not null"`
	DecisionStateVersion            int64  `gorm:"type:bigint;not null;default:0"`
	OperationType                   string `gorm:"type:varchar(64);not null;default:''"`
	OperationDigest                 string `gorm:"type:char(64);not null"`
	MakerAccountReference           string `gorm:"type:varchar(71);not null;default:''"`
	CheckerAccountReference         string `gorm:"type:varchar(71);not null;default:''"`
	CreditUnitsDelta                int64  `gorm:"type:bigint;not null"`
	AdjustmentType                  string `gorm:"type:varchar(32);not null"`
	RequestReasonCode               string `gorm:"column:reason_code;type:varchar(64);not null"`
	ResultReasonCode                string `gorm:"type:varchar(64);not null;default:''"`
	CaseID                          string `gorm:"type:varchar(64);not null"`
	SourceReference                 string `gorm:"type:varchar(256);not null;default:''"`
	EvidenceID                      string `gorm:"type:varchar(128);not null;default:''"`
	ExpectedWalletRevision          int64  `gorm:"type:bigint;not null"`
	QuotaPerCreditUnitSnapshot      int64  `gorm:"type:bigint;not null;default:0"`
	QuotaConversionPolicyVersion    int64  `gorm:"type:bigint;not null;default:0"`
	Currency                        string `gorm:"type:char(3);not null;default:''"`
	RawQuotaRateNumeratorSnapshot   int64  `gorm:"type:bigint;not null;default:0"`
	RawQuotaRateDenominatorSnapshot int64  `gorm:"type:bigint;not null;default:0"`
	ConversionRoundingMode          string `gorm:"type:varchar(16);not null;default:''"`
	Status                          string `gorm:"type:varchar(24);not null"`
	ResultHTTPStatus                int    `gorm:"not null;default:0"`
	WalletTransactionID             string `gorm:"type:varchar(64);not null"`
	CreditLotID                     string `gorm:"type:varchar(64);not null"`
	AvailableAfter                  int64  `gorm:"type:bigint;not null"`
	WalletRevision                  int64  `gorm:"type:bigint;not null"`
	IdempotencyScope                string `gorm:"type:varchar(320);not null;uniqueIndex:ux_enterprise_wallet_adjustment_http"`
	RequestDigest                   string `gorm:"type:char(64);not null"`
	CallerAppID                     string `gorm:"type:varchar(128);not null;default:''"`
	RequestID                       string `gorm:"type:varchar(128);not null;default:''"`
	CommittedAt                     int64  `gorm:"not null"`
	DecidedAt                       int64  `gorm:"not null;default:0"`
	CreatedAt                       int64  `gorm:"not null;default:0"`
}

// EnterpriseWalletAdjustmentHTTPClaim permanently binds every observed
// canonical HTTP idempotency scope to the original adjustment receipt. A
// receipt can accumulate aliases when the same body is retried with a new key;
// each alias must remain conflict-detecting thereafter.
type EnterpriseWalletAdjustmentHTTPClaim struct {
	IdempotencyScope string `gorm:"type:char(64);primaryKey"`
	AdjustmentID     string `gorm:"type:varchar(64);not null;index"`
	DecisionID       string `gorm:"type:varchar(64);not null;index"`
	RequestDigest    string `gorm:"type:char(64);not null"`
	CreatedAt        int64  `gorm:"not null"`
}

type EnterpriseWalletAdjustmentLotAllocation struct {
	ID                            uint64 `gorm:"primaryKey"`
	AdjustmentID                  string `gorm:"type:varchar(64);not null;uniqueIndex:ux_enterprise_adjustment_lot,priority:1;uniqueIndex:ux_enterprise_adjustment_sequence,priority:1"`
	CreditLotID                   string `gorm:"type:varchar(64);not null;uniqueIndex:ux_enterprise_adjustment_lot,priority:2"`
	Sequence                      int    `gorm:"not null;uniqueIndex:ux_enterprise_adjustment_sequence,priority:2"`
	TakenCreditUnits              int64  `gorm:"type:bigint;not null"`
	RemainingUnitsBefore          int64  `gorm:"type:bigint;not null"`
	RemainingUnitsAfter           int64  `gorm:"type:bigint;not null"`
	NonConversionDebitedCNYBefore int64  `gorm:"type:bigint;not null;default:0"`
	NonConversionDebitedCNYAfter  int64  `gorm:"type:bigint;not null;default:0"`
}

type EnterpriseWalletAdjustmentAudit struct {
	ID                   string `gorm:"type:varchar(64);primaryKey"`
	AdjustmentID         string `gorm:"type:varchar(64);not null;uniqueIndex"`
	DecisionID           string `gorm:"type:varchar(64);not null;index"`
	CallerAppID          string `gorm:"type:varchar(128);not null"`
	RequestID            string `gorm:"type:varchar(128);not null"`
	Action               string `gorm:"type:varchar(64);not null"`
	Result               string `gorm:"type:varchar(24);not null"`
	ResultReasonCode     string `gorm:"type:varchar(64);not null"`
	BeforeWalletRevision int64  `gorm:"type:bigint;not null"`
	AfterWalletRevision  int64  `gorm:"type:bigint;not null"`
	CreatedAt            int64  `gorm:"not null;index"`
}

type EnterpriseLotAllocation struct {
	ID                              uint64 `gorm:"primaryKey"`
	TransferID                      string `gorm:"type:varchar(64);not null;uniqueIndex:idx_enterprise_transfer_lot,priority:1;uniqueIndex:ux_enterprise_transfer_sequence,priority:1"`
	CreditLotID                     string `gorm:"type:varchar(64);not null;uniqueIndex:idx_enterprise_transfer_lot,priority:2"`
	Sequence                        int    `gorm:"not null;uniqueIndex:ux_enterprise_transfer_sequence,priority:2"`
	TakenCreditUnits                int64  `gorm:"type:bigint;not null"`
	QuotaPerUnit                    int64  `gorm:"type:bigint;not null"`
	QuotaConversionPolicyVersion    int64  `gorm:"type:bigint;not null;default:0"`
	QuotaContribution               int64  `gorm:"type:bigint;not null"`
	Currency                        string `gorm:"type:char(3);not null;default:''"`
	RawQuotaRateNumeratorSnapshot   int64  `gorm:"type:bigint;not null;default:0"`
	RawQuotaRateDenominatorSnapshot int64  `gorm:"type:bigint;not null;default:0"`
	ConversionRoundingMode          string `gorm:"type:varchar(16);not null;default:''"`
	ConsumedCNYBefore               int64  `gorm:"type:bigint;not null;default:0"`
	ConsumedCNYAfter                int64  `gorm:"type:bigint;not null;default:0"`
	RawConvertedBefore              int64  `gorm:"type:bigint;not null;default:0"`
	RawConvertedAfter               int64  `gorm:"type:bigint;not null;default:0"`
}

// EnterpriseCreditLotConversionOverlay carries the v3 cumulative conversion
// state for a legacy v2 lot without rewriting its historical conversion
// snapshots or allocations.
type EnterpriseCreditLotConversionOverlay struct {
	CreditLotID                      string `gorm:"type:varchar(64);primaryKey"`
	SourceConversionPolicyVersion    int64  `gorm:"type:bigint;not null"`
	EffectiveConversionPolicyVersion int64  `gorm:"type:bigint;not null"`
	Currency                         string `gorm:"type:char(3);not null"`
	RawQuotaRateNumeratorSnapshot    int64  `gorm:"type:bigint;not null"`
	RawQuotaRateDenominatorSnapshot  int64  `gorm:"type:bigint;not null"`
	ConversionRoundingMode           string `gorm:"type:varchar(16);not null"`
	CumulativeConsumedCNY            int64  `gorm:"type:bigint;not null"`
	NonConversionDebitedCNY          int64  `gorm:"type:bigint;not null;default:0"`
	RawConvertedTotal                int64  `gorm:"type:bigint;not null"`
	Revision                         int64  `gorm:"type:bigint;not null;default:1"`
	CreatedAt                        int64  `gorm:"not null"`
	UpdatedAt                        int64  `gorm:"not null"`
}

// EnterpriseFXCorrection is an append-only receipt. The legacy transfer and
// its immutable ledgers remain byte-for-byte historical facts; this row links
// the compensating paid-quota debit to the corrected v3 value.
type EnterpriseFXCorrection struct {
	ID                               string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseTransferID             string `gorm:"type:varchar(64);not null;uniqueIndex"`
	EnterpriseID                     string `gorm:"type:varchar(64);not null;index"`
	AnswerAccountID                  string `gorm:"type:varchar(64);not null;index"`
	LegacyQuotaSchemaVersion         int    `gorm:"not null"`
	LegacyConversionPolicyVersion    int64  `gorm:"type:bigint;not null"`
	CorrectedQuotaSchemaVersion      int    `gorm:"not null"`
	CorrectedConversionPolicyVersion int64  `gorm:"type:bigint;not null"`
	DebitedCNYAmount                 int64  `gorm:"type:bigint;not null"`
	LegacyConvertedRawQuota          int64  `gorm:"type:bigint;not null"`
	CorrectedConvertedRawQuota       int64  `gorm:"type:bigint;not null"`
	ExcessRawQuota                   int64  `gorm:"type:bigint;not null"`
	EmployeeQuotaTransactionID       string `gorm:"type:varchar(64);not null;uniqueIndex"`
	Status                           string `gorm:"type:varchar(24);not null"`
	CreatedAt                        int64  `gorm:"not null;index"`
}

type EnterpriseEventSequence struct {
	Stream       string `gorm:"type:varchar(64);primaryKey"`
	NextSequence int64  `gorm:"type:bigint;not null"`
}

type EnterpriseEventOutbox struct {
	ID            uint64 `gorm:"primaryKey"`
	EventID       string `gorm:"type:varchar(64);not null;uniqueIndex:idx_enterprise_event_destination"`
	Destination   string `gorm:"type:varchar(32);not null;uniqueIndex:idx_enterprise_event_destination;index"`
	Payload       string `gorm:"type:text;not null"`
	Status        string `gorm:"type:varchar(16);not null;index"`
	Attempts      int    `gorm:"not null;default:0"`
	NextAttemptAt int64  `gorm:"not null;index"`
	LastError     string `gorm:"type:varchar(512);not null"`
	CreatedAt     int64  `gorm:"not null"`
	DeliveredAt   int64  `gorm:"not null;default:0"`
}

type EnterpriseInternalNonce struct {
	ReplayKey string `gorm:"type:char(64);primaryKey"`
	ExpiresAt int64  `gorm:"not null;index"`
	CreatedAt int64  `gorm:"not null"`
}

type EnterpriseMemberProjection struct {
	AnswerAccountID     string `gorm:"type:varchar(64);primaryKey"`
	EnterpriseID        string `gorm:"type:varchar(64);not null;index"`
	MembershipStatus    string `gorm:"type:varchar(16);not null;index"`
	AffiliationRevision int64  `gorm:"type:bigint;not null"`
	Generation          string `gorm:"type:varchar(64);not null"`
	UpdatedAt           int64  `gorm:"not null"`
}

type EnterpriseMemberProjectionInbox struct {
	EventID           string `gorm:"type:varchar(64);primaryKey"`
	Stream            string `gorm:"type:varchar(64);not null;uniqueIndex:idx_enterprise_member_stream_sequence"`
	SourceSequence    int64  `gorm:"type:bigint;not null;uniqueIndex:idx_enterprise_member_stream_sequence"`
	PayloadDigest     string `gorm:"type:char(64);not null"`
	AnswerAccountID   string `gorm:"type:varchar(64);not null"`
	EnterpriseID      string `gorm:"type:varchar(64);not null"`
	MembershipStatus  string `gorm:"type:varchar(16);not null"`
	AggregateRevision int64  `gorm:"type:bigint;not null"`
	Status            string `gorm:"type:varchar(16);not null"`
	CreatedAt         int64  `gorm:"not null"`
}

type EnterpriseMemberProjectionState struct {
	ID                    int    `gorm:"primaryKey"`
	ActiveGeneration      string `gorm:"type:varchar(64);not null"`
	AppliedSourceSequence int64  `gorm:"type:bigint;not null"`
	Status                string `gorm:"type:varchar(16);not null"`
	UpdatedAt             int64  `gorm:"not null"`
}

type EnterpriseMemberProjectionSnapshot struct {
	SnapshotID          string `gorm:"type:varchar(64);primaryKey"`
	GenerationID        string `gorm:"type:varchar(64);not null;uniqueIndex"`
	SnapshotCutSequence int64  `gorm:"type:bigint;not null"`
	CompleteCutSequence int64  `gorm:"type:bigint;not null"`
	ExpectedMemberCount int64  `gorm:"type:bigint;not null"`
	ActualMemberCount   int64  `gorm:"type:bigint;not null"`
	ChunkCount          int    `gorm:"not null"`
	FullDigest          string `gorm:"type:char(64);not null"`
	Status              string `gorm:"type:varchar(16);not null;index"`
	CreatedAt           int64  `gorm:"not null"`
	ActivatedAt         int64  `gorm:"not null"`
}

type EnterpriseMemberProjectionSnapshotItem struct {
	ID                uint64 `gorm:"primaryKey"`
	SnapshotID        string `gorm:"type:varchar(64);not null;uniqueIndex:idx_member_snapshot_account"`
	AnswerAccountID   string `gorm:"type:varchar(64);not null;uniqueIndex:idx_member_snapshot_account"`
	EnterpriseID      string `gorm:"type:varchar(64);not null"`
	AggregateRevision int64  `gorm:"type:bigint;not null"`
	ChunkNo           int    `gorm:"not null;index"`
}

type EnterpriseMemberProjectionSnapshotChunk struct {
	ID         uint64 `gorm:"primaryKey"`
	SnapshotID string `gorm:"type:varchar(64);not null;uniqueIndex:idx_member_snapshot_chunk"`
	ChunkNo    int    `gorm:"not null;uniqueIndex:idx_member_snapshot_chunk"`
	ItemCount  int    `gorm:"not null"`
	Digest     string `gorm:"type:char(64);not null"`
	CreatedAt  int64  `gorm:"not null"`
}

// EnterpriseMemberProvisionResolver is wired by the service layer at startup
// to resolve a newly provisioned Answer identity against Enterprise Service.
// It is nil when enterprise integration is disabled.
var EnterpriseMemberProvisionResolver func(answerAccountID string) error

func ApplyEnterpriseProvisionMemberContext(answerAccountID, observedGeneration, enterpriseID, membershipStatus string, aggregateRevision, committedSequence int64) (bool, error) {
	if answerAccountID == "" || observedGeneration == "" || aggregateRevision < 0 || committedSequence < 0 ||
		(membershipStatus != "ACTIVE" && membershipStatus != "NONE") || (membershipStatus == "ACTIVE") != (enterpriseID != "") {
		return false, fmt.Errorf("invalid provision member context")
	}
	applied := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var state EnterpriseMemberProjectionState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", 1).First(&state).Error; err != nil {
			return err
		}
		if state.Status != "ACTIVE" || state.ActiveGeneration != observedGeneration {
			return ErrEnterpriseConflict
		}
		var current EnterpriseMemberProjection
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("answer_account_id = ?", answerAccountID).First(&current).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			current = EnterpriseMemberProjection{AnswerAccountID: answerAccountID}
		} else if err != nil {
			return err
		}
		if current.Generation == observedGeneration && current.AffiliationRevision > aggregateRevision {
			return nil
		}
		current.EnterpriseID = enterpriseID
		current.MembershipStatus = membershipStatus
		current.AffiliationRevision = aggregateRevision
		current.Generation = observedGeneration
		current.UpdatedAt = common.GetTimestamp()
		if current.AnswerAccountID == "" {
			current.AnswerAccountID = answerAccountID
		}
		if err := tx.Save(&current).Error; err != nil {
			return err
		}
		if committedSequence > state.AppliedSourceSequence {
			// The point query is not an incremental stream receipt and must not
			// skip the gap-free consumer watermark. Preserve the observed head
			// only on the projection row through its fresh timestamp.
		}
		applied = true
		return nil
	})
	return applied, err
}

type EnterpriseRechargePackage struct {
	EnterprisePointsPurchase
	PackageCode                     string `json:"package_code"`
	CNYAmount                       string `json:"cny_amount"`
	BaseAmount                      string `json:"base_amount"`
	HandlingFeeBasisPoints          int    `json:"handling_fee_basis_points"`
	HandlingFeeAmount               string `json:"handling_fee_amount"`
	ChargedAmount                   string `json:"charged_amount"`
	Currency                        string `json:"currency"`
	QuotaConversionPolicyVersion    int64  `json:"quota_conversion_policy_version"`
	RawQuotaRateNumeratorSnapshot   string `json:"raw_quota_rate_numerator_snapshot"`
	RawQuotaRateDenominatorSnapshot string `json:"raw_quota_rate_denominator_snapshot"`
	ConversionRoundingMode          string `json:"conversion_rounding_mode"`
	RefundPolicy                    string `json:"refund_policy"`
	InvoicePolicy                   string `json:"invoice_policy"`
	TermsVersion                    int64  `json:"terms_version"`
	PricingVersion                  string `json:"pricing_version"`
	PricingDigest                   string `json:"pricing_digest"`
	ExpiresAt                       string `json:"expires_at"`
}

func EnterpriseRechargePackages(now time.Time) []EnterpriseRechargePackage {
	items := make([]EnterpriseRechargePackage, 0, 4)
	for _, units := range []int64{100, 500, 1000, 5000} {
		base := fmt.Sprintf("%d.00", units)
		fee := fmt.Sprintf("%d.00", units*EnterpriseHandlingFeeBPS/10000)
		charged := fmt.Sprintf("%d.00", units+units*EnterpriseHandlingFeeBPS/10000)
		code := fmt.Sprintf("ENT_CNY_%d", units)
		canonical := strings.Join([]string{code, strconv.FormatInt(units, 10), base, strconv.Itoa(EnterpriseHandlingFeeBPS), fee,
			charged, EnterpriseCurrency, strconv.FormatInt(EnterpriseConversionPolicyVersion, 10), strconv.FormatInt(EnterpriseRawQuotaRateNumeratorSnapshot, 10),
			strconv.FormatInt(EnterpriseRawQuotaRateDenominatorSnapshot, 10), EnterpriseConversionRoundingMode,
			"NON_REFUNDABLE", "NOT_PROVIDED", strconv.FormatInt(EnterpriseTermsVersion, 10), EnterprisePricingVersion}, "\n")
		digest := sha256.Sum256([]byte(canonical))
		items = append(items, EnterpriseRechargePackage{PackageCode: code, CNYAmount: strconv.FormatInt(units, 10), BaseAmount: base,
			HandlingFeeBasisPoints: EnterpriseHandlingFeeBPS, HandlingFeeAmount: fee, ChargedAmount: charged, Currency: EnterpriseCurrency,
			QuotaConversionPolicyVersion:    EnterpriseConversionPolicyVersion,
			RawQuotaRateNumeratorSnapshot:   strconv.FormatInt(EnterpriseRawQuotaRateNumeratorSnapshot, 10),
			RawQuotaRateDenominatorSnapshot: strconv.FormatInt(EnterpriseRawQuotaRateDenominatorSnapshot, 10),
			ConversionRoundingMode:          EnterpriseConversionRoundingMode,
			RefundPolicy:                    "NON_REFUNDABLE", InvoicePolicy: "NOT_PROVIDED", TermsVersion: EnterpriseTermsVersion,
			PricingVersion: EnterprisePricingVersion, PricingDigest: hex.EncodeToString(digest[:]), ExpiresAt: now.UTC().Add(5 * time.Minute).Format(time.RFC3339Nano)})
	}
	if EnterprisePointsEnabled() {
		for i := range items {
			price, _ := strconv.ParseInt(items[i].CNYAmount, 10, 64)
			items[i].EnterprisePointsPurchase, _ = EnterprisePointsEntitlement(price)
			items[i].PackageCode = fmt.Sprintf("ENT_POINTS_%d", price)
			items[i].PricingVersion = EnterprisePointsVersion
			digest := sha256.Sum256([]byte(items[i].PricingDigest + "\n" + EnterprisePointsVersion + "\n" + strconv.FormatInt(items[i].TotalPoints, 10)))
			items[i].PricingDigest = hex.EncodeToString(digest[:])
		}
	}
	return items
}

func FindEnterpriseRechargePackage(code, digest string, now time.Time) (EnterpriseRechargePackage, bool) {
	for _, item := range EnterpriseRechargePackages(now) {
		if item.PackageCode == code && item.PricingDigest == digest {
			return item, true
		}
	}
	return EnterpriseRechargePackage{}, false
}

func CreateEnterpriseRechargeQuote(code, paymentProvider string, now time.Time) (EnterpriseRechargePackage, error) {
	paymentProvider = strings.TrimSpace(paymentProvider)
	if paymentProvider == "" {
		return EnterpriseRechargePackage{}, fmt.Errorf("payment provider is required")
	}
	var selected EnterpriseRechargePackage
	found := false
	for _, item := range EnterpriseRechargePackages(now) {
		if item.PackageCode == code {
			selected = item
			found = true
			break
		}
	}
	if !found {
		return EnterpriseRechargePackage{}, fmt.Errorf("package not found")
	}
	expires := now.UTC().Add(5 * time.Minute).Truncate(time.Second)
	canonical := strings.Join([]string{selected.PackageCode, selected.CNYAmount, selected.BaseAmount, strconv.Itoa(selected.HandlingFeeBasisPoints),
		selected.HandlingFeeAmount, selected.ChargedAmount, selected.Currency, strconv.FormatInt(selected.QuotaConversionPolicyVersion, 10),
		selected.RawQuotaRateNumeratorSnapshot, selected.RawQuotaRateDenominatorSnapshot, selected.ConversionRoundingMode,
		selected.RefundPolicy, selected.InvoicePolicy, strconv.FormatInt(selected.TermsVersion, 10),
		selected.PricingVersion, selected.PointsVersion, strconv.FormatInt(selected.PurchasedPoints, 10), strconv.FormatInt(selected.BonusPoints, 10), strconv.FormatInt(selected.TotalPoints, 10), paymentProvider, expires.Format(time.RFC3339)}, "\n")
	hash := sha256.Sum256([]byte(canonical))
	selected.PricingDigest = hex.EncodeToString(hash[:])
	selected.ExpiresAt = expires.Format(time.RFC3339)
	row := EnterpriseRechargeQuote{PricingDigest: selected.PricingDigest, PackageCode: code, PaymentProvider: paymentProvider,
		PricingVersion: selected.PricingVersion, ExpiresAt: expires.Unix(), CreatedAt: now.Unix()}
	if err := DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return EnterpriseRechargePackage{}, err
	}
	return selected, nil
}

func GetEnterpriseRechargeQuote(code, paymentProvider, digest string, now time.Time) (EnterpriseRechargePackage, bool) {
	var quote EnterpriseRechargeQuote
	if err := DB.Where("pricing_digest = ? AND package_code = ? AND payment_provider = ? AND pricing_version = ? AND expires_at >= ?",
		digest, code, paymentProvider, enterpriseRechargePricingVersion(), now.Unix()).First(&quote).Error; err != nil {
		return EnterpriseRechargePackage{}, false
	}
	for _, item := range EnterpriseRechargePackages(now) {
		if item.PackageCode == code {
			item.PricingDigest = digest
			item.ExpiresAt = time.Unix(quote.ExpiresAt, 0).UTC().Format(time.RFC3339)
			return item, true
		}
	}
	return EnterpriseRechargePackage{}, false
}

func newEnterpriseID(prefix string) string {
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		panic(err)
	}
	return prefix + hex.EncodeToString(raw)
}

func EnsureEnterpriseWallet(enterpriseID string) error {
	enterpriseID = strings.TrimSpace(enterpriseID)
	if enterpriseID == "" || len(enterpriseID) > 64 {
		return fmt.Errorf("invalid enterprise id")
	}
	now := common.GetTimestamp()
	return DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&EnterpriseWallet{EnterpriseID: enterpriseID, Revision: 1, CreatedAt: now, UpdatedAt: now}).Error
}

func GetEnterpriseWallet(enterpriseID string) (*EnterpriseWallet, error) {
	var wallet EnterpriseWallet
	if err := DB.Where("enterprise_id = ?", enterpriseID).First(&wallet).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrEnterpriseNotFound
		}
		return nil, err
	}
	return &wallet, nil
}

func ListEnterpriseWalletTransactions(enterpriseID string, limit int) ([]EnterpriseWalletTransaction, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows []EnterpriseWalletTransaction
	err := DB.Where("enterprise_id = ?", enterpriseID).Order("created_at DESC, id DESC").Limit(limit).Find(&rows).Error
	return rows, err
}

func CreateEnterpriseRechargeOrder(order *EnterpriseRechargeOrder) (*EnterpriseRechargeOrder, error) {
	var result EnterpriseRechargeOrder
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("idempotency_scope = ?", order.IdempotencyScope).First(&result).Error; err == nil {
			if result.RequestDigest != order.RequestDigest {
				return ErrEnterpriseConflict
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var wallet EnterpriseWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ?", order.EnterpriseID).First(&wallet).Error; err != nil {
			return err
		}
		if order.CreditUnits <= 0 || wallet.AvailableCreditUnits > math.MaxInt64-wallet.PendingOrderCreditUnits ||
			wallet.AvailableCreditUnits+wallet.PendingOrderCreditUnits > math.MaxInt64-order.CreditUnits {
			return fmt.Errorf("enterprise wallet capacity exceeded")
		}
		now := common.GetTimestamp()
		order.ID = newEnterpriseID("ero_")
		order.CapacityReservationID = newEnterpriseID("ecr_")
		if order.PaymentTradeNo == "" {
			order.PaymentTradeNo = newEnterpriseID("ENT")
		}
		order.OrderVersion = 1
		order.Status, order.PaymentStatus = "PENDING_PAYMENT", "PENDING"
		order.WalletCreditStatus, order.CommissionStatus = "PENDING", "PENDING"
		if order.CommissionScope == "NONE" {
			order.CommissionStatus = "NOT_APPLICABLE"
		}
		order.CreatedAt, order.UpdatedAt = now, now
		wallet.PendingOrderCreditUnits += order.CreditUnits
		wallet.Revision++
		wallet.UpdatedAt = now
		if err := tx.Save(&wallet).Error; err != nil {
			return err
		}
		if err := tx.Create(&EnterpriseCapacityReservation{ID: order.CapacityReservationID, EnterpriseID: order.EnterpriseID,
			OrderID: order.ID, CreditUnits: order.CreditUnits, Status: "HELD", CreatedAt: now, UpdatedAt: now}).Error; err != nil {
			return err
		}
		if err := tx.Create(order).Error; err != nil {
			return err
		}
		if order.PointsVersion != "" {
			if err := reserveEnterprisePointsTx(tx, order); err != nil {
				return err
			}
		}
		result = *order
		return nil
	})
	return &result, err
}

func GetEnterpriseRechargeOrder(id string) (*EnterpriseRechargeOrder, error) {
	var order EnterpriseRechargeOrder
	if err := DB.Where("id = ?", id).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

func GetEnterpriseRechargeOrderByTradeNo(tradeNo string) (*EnterpriseRechargeOrder, error) {
	var order EnterpriseRechargeOrder
	if err := DB.Where("payment_trade_no = ?", tradeNo).First(&order).Error; err != nil {
		return nil, err
	}
	return &order, nil
}

func FindEnterpriseRechargeOrderReplay(scope, digest string) (*EnterpriseRechargeOrder, error) {
	var order EnterpriseRechargeOrder
	err := DB.Where("idempotency_scope = ?", scope).First(&order).Error
	if err != nil {
		return nil, err
	}
	if order.RequestDigest != digest {
		return nil, ErrEnterpriseConflict
	}
	return &order, nil
}

func ListEnterpriseRechargeOrders(enterpriseID, status string, limit int) ([]EnterpriseRechargeOrder, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	query := DB.Where("enterprise_id = ?", enterpriseID)
	if status != "" {
		query = query.Where("status = ?", status)
	}
	var orders []EnterpriseRechargeOrder
	err := query.Order("created_at DESC, id DESC").Limit(limit).Find(&orders).Error
	return orders, err
}

type enterpriseEventEnvelope struct {
	EventID        string `json:"event_id"`
	EventType      string `json:"event_type"`
	EventVersion   int    `json:"event_version"`
	Source         string `json:"source"`
	EventStream    string `json:"event_stream"`
	SourceSequence int64  `json:"source_sequence"`
	OrderingKey    string `json:"ordering_key"`
	OccurredAt     string `json:"occurred_at"`
	Data           any    `json:"data"`
}

func enqueueEnterpriseEventTx(tx *gorm.DB, eventType, stream, orderingKey string, data any, destinations ...string) error {
	var sequence EnterpriseEventSequence
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("stream = ?", stream).First(&sequence).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		sequence = EnterpriseEventSequence{Stream: stream, NextSequence: 1}
		if err := tx.Create(&sequence).Error; err != nil {
			return err
		}
	}
	value := sequence.NextSequence
	sequence.NextSequence++
	if err := tx.Save(&sequence).Error; err != nil {
		return err
	}
	eventID := newEnterpriseID("evt_")
	now := time.Now().UTC().Truncate(time.Second)
	eventVersion := 1
	if strings.HasSuffix(eventType, ".v2") {
		eventVersion = 2
	}
	payload, err := common.Marshal(enterpriseEventEnvelope{EventID: eventID, EventType: eventType, EventVersion: eventVersion, Source: "relay",
		EventStream: stream, SourceSequence: value, OrderingKey: orderingKey, OccurredAt: now.Format(time.RFC3339), Data: data})
	if err != nil {
		return err
	}
	for _, destination := range destinations {
		if err := tx.Create(&EnterpriseEventOutbox{EventID: eventID, Destination: destination, Payload: string(payload), Status: "PENDING",
			NextAttemptAt: now.Unix(), CreatedAt: now.Unix()}).Error; err != nil {
			return err
		}
	}
	return nil
}

func CompleteEnterpriseRecharge(tradeNo, providerPaymentID, paidAmount string, paidAt time.Time) (*EnterpriseRechargeOrder, error) {
	var result EnterpriseRechargeOrder
	err := DB.Transaction(func(tx *gorm.DB) error {
		var order EnterpriseRechargeOrder
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("payment_trade_no = ?", tradeNo).First(&order).Error; err != nil {
			return err
		}
		if order.Status == "PAID_WALLET_CREDITED" {
			result = order
			return nil
		}
		paidCents, paidErr := enterpriseMoneyCents(paidAmount)
		order.BaseAmount = EnterpriseMoneyString(order.BaseAmount)
		order.HandlingFeeAmount = EnterpriseMoneyString(order.HandlingFeeAmount)
		order.ChargedAmount = EnterpriseMoneyString(order.ChargedAmount)
		chargedCents, chargedErr := enterpriseMoneyCents(order.ChargedAmount)
		if order.Status != "PENDING_PAYMENT" || paidErr != nil || chargedErr != nil || paidCents != chargedCents {
			return ErrEnterpriseConflict
		}
		var wallet EnterpriseWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ?", order.EnterpriseID).First(&wallet).Error; err != nil {
			return err
		}
		if wallet.PendingOrderCreditUnits < order.CreditUnits || wallet.AvailableCreditUnits > math.MaxInt64-order.CreditUnits {
			return ErrEnterpriseConflict
		}
		now := paidAt.UTC().Truncate(time.Second)
		wallet.PendingOrderCreditUnits -= order.CreditUnits
		wallet.AvailableCreditUnits += order.CreditUnits
		wallet.Revision++
		wallet.UpdatedAt = now.Unix()
		if err := tx.Save(&wallet).Error; err != nil {
			return err
		}
		if err := tx.Model(&EnterpriseCapacityReservation{}).Where("id = ? AND status = ?", order.CapacityReservationID, "HELD").
			Updates(map[string]any{"status": "CONSUMED", "updated_at": now.Unix()}).Error; err != nil {
			return err
		}
		transactionID, lotID := newEnterpriseID("ewt_"), newEnterpriseID("lot_")
		if err := tx.Create(&EnterpriseWalletTransaction{ID: transactionID, EnterpriseID: order.EnterpriseID, EventType: "CREDIT_RECHARGE",
			CreditUnitsDelta: order.CreditUnits, AvailableAfter: wallet.AvailableCreditUnits, PendingOrdersAfter: wallet.PendingOrderCreditUnits,
			SourceType: "RECHARGE", SourceID: order.ID, WalletRevision: wallet.Revision, CreatedAt: now.Unix()}).Error; err != nil {
			return err
		}
		if err := tx.Create(&EnterpriseCreditLot{ID: lotID, EnterpriseID: order.EnterpriseID, SourceOrderID: order.ID,
			OriginalCreditUnits: order.CreditUnits, RemainingCreditUnits: order.CreditUnits,
			QuotaPerCreditUnitSnapshot: 0, QuotaConversionPolicyVersion: order.QuotaConversionPolicyVersion,
			Currency:                        EnterpriseCurrency,
			RawQuotaRateNumeratorSnapshot:   order.RawQuotaRateNumeratorSnapshot,
			RawQuotaRateDenominatorSnapshot: order.RawQuotaRateDenominatorSnapshot,
			ConversionRoundingMode:          order.ConversionRoundingMode,
			CreditedAt:                      now.Unix(), Revision: 1}).Error; err != nil {
			return err
		}
		if err := exchangeEnterprisePurchasePointsTx(tx, &order, &wallet, lotID, now.Unix()); err != nil {
			return err
		}
		order.Status, order.PaymentStatus, order.WalletCreditStatus = "PAID_WALLET_CREDITED", "PAID", "CREDITED"
		order.CommissionStatus = "NOT_APPLICABLE"
		if order.CommissionScope == "B_DIRECT" {
			order.CommissionStatus = "DELIVERED"
		}
		order.OrderVersion++
		order.GlobalPaymentID = "epay:" + strings.TrimSpace(providerPaymentID)
		order.PaymentEvidenceReference = order.GlobalPaymentID
		order.PaidAt, order.UpdatedAt = now.Unix(), now.Unix()
		if err := tx.Save(&order).Error; err != nil {
			return err
		}
		data := map[string]any{
			"enterprise_id": order.EnterpriseID, "source_order_id": order.ID, "global_payment_id": order.GlobalPaymentID,
			"order_version": order.OrderVersion, "quota_schema_version": EnterpriseQuotaSchemaVersion, "commission_scope": order.CommissionScope,
			"base_amount": order.BaseAmount, "handling_fee_basis_points": order.HandlingFeeBasisPoints,
			"handling_fee_amount": order.HandlingFeeAmount, "charged_amount": order.ChargedAmount, "paid_amount": order.ChargedAmount,
			"currency": EnterpriseCurrency, "credited_cny_amount": strconv.FormatInt(order.CreditUnits, 10),
			"raw_quota_rate_numerator_snapshot":   strconv.FormatInt(order.RawQuotaRateNumeratorSnapshot, 10),
			"raw_quota_rate_denominator_snapshot": strconv.FormatInt(order.RawQuotaRateDenominatorSnapshot, 10),
			"conversion_rounding_mode":            order.ConversionRoundingMode,
			"quota_conversion_policy_version":     order.QuotaConversionPolicyVersion, "capacity_reservation_id": order.CapacityReservationID,
			"wallet_transaction_id": transactionID, "credit_lot_id": lotID, "enterprise_cny_amount_after": strconv.FormatInt(wallet.AvailableCreditUnits, 10),
			"funding_type": "external_cash", "business_context": "ENTERPRISE_RECHARGE", "rank_eligible": false,
			"refund_policy": order.RefundPolicy, "invoice_policy": order.InvoicePolicy, "terms_version": order.TermsVersion,
			"payment_evidence_reference": order.PaymentEvidenceReference, "paid_at": now.Format(time.RFC3339),
		}
		destinations := []string{"enterprise_service"}
		if order.CommissionScope == "B_DIRECT" {
			data["service_provider_id"], data["binding_version"], data["qualification_version"] = order.ServiceProviderID, order.BindingVersion, order.QualificationVersion
			data["commission_policy"], data["commission_rate_bps"] = order.CommissionPolicy, order.CommissionRateBPS
			data["commission_basis_amount"] = order.BaseAmount
			commissionAmount, commissionErr := enterpriseCommissionAmount(order.BaseAmount, order.CommissionRateBPS)
			if commissionErr != nil {
				return commissionErr
			}
			data["commission_amount"], data["commission_eligible"] = commissionAmount, true
			destinations = append(destinations, "agent_service")
		} else {
			data["commission_eligible"] = false
		}
		if err := enqueueEnterpriseEventTx(tx, "enterprise.recharge.paid.v2", "relay-enterprise-recharge-v2", "enterprise:"+order.EnterpriseID, data, destinations...); err != nil {
			return err
		}
		result = order
		return nil
	})
	return &result, err
}

func enterpriseMoneyCents(value string) (int64, error) {
	value = strings.TrimSpace(value)
	parts := strings.Split(value, ".")
	if len(parts) == 1 {
		parts = append(parts, "00")
	}
	if len(parts) != 2 || parts[0] == "" || len(parts[1]) > 2 {
		return 0, fmt.Errorf("invalid money")
	}
	if len(parts[1]) == 1 {
		parts[1] += "0"
	}
	for _, character := range parts[0] + parts[1] {
		if character < '0' || character > '9' {
			return 0, fmt.Errorf("invalid money")
		}
	}
	return strconv.ParseInt(parts[0]+parts[1], 10, 64)
}

func enterpriseCommissionAmount(baseAmount string, rateBPS int64) (string, error) {
	baseCents, err := enterpriseMoneyCents(baseAmount)
	if err != nil || baseCents < 0 || rateBPS < 0 || rateBPS > 10000 {
		return "", fmt.Errorf("invalid enterprise commission basis")
	}
	numerator := new(big.Int).Mul(big.NewInt(baseCents), big.NewInt(rateBPS))
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, big.NewInt(10000), remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(big.NewInt(10000)) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return "", fmt.Errorf("enterprise commission amount overflows")
	}
	cents := quotient.Int64()
	return fmt.Sprintf("%d.%02d", cents/100, cents%100), nil
}

// enterpriseCumulativeRawQuota applies the frozen v3 conversion with exact
// integers and ROUND_HALF_UP. The cumulative input is what makes a sequence of
// partial transfers from one CNY lot equal a single transfer of the same total.
func enterpriseCumulativeRawQuota(cumulativeCNY, rateNumerator, rateDenominator int64) (int64, error) {
	if cumulativeCNY < 0 || rateNumerator <= 0 || rateDenominator <= 0 {
		return 0, fmt.Errorf("invalid enterprise conversion operands")
	}
	numerator := new(big.Int).SetInt64(cumulativeCNY)
	numerator.Mul(numerator, new(big.Int).SetInt64(rateNumerator))
	denominator := new(big.Int).SetInt64(rateDenominator)
	quotient, remainder := new(big.Int), new(big.Int)
	quotient.QuoRem(numerator, denominator, remainder)
	if new(big.Int).Lsh(remainder, 1).Cmp(denominator) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, fmt.Errorf("conversion overflow")
	}
	return quotient.Int64(), nil
}

// PreviewEnterpriseRawQuota returns the authoritative v3 raw-quota preview for
// a standalone integer-CNY amount. It uses the same exact neutral ratio and
// HALF_UP implementation as committed enterprise lot allocations.
func PreviewEnterpriseRawQuota(cnyAmount int64) (int64, error) {
	return enterpriseCumulativeRawQuota(cnyAmount, EnterpriseRawQuotaRateNumeratorSnapshot, EnterpriseRawQuotaRateDenominatorSnapshot)
}

type EnterpriseQuotaTransferCommand struct {
	TransferID         string
	EnterpriseID       string
	AnswerAccountID    string
	QuotaSchemaVersion int
	CreditUnits        int64
	SourceRequestID    string
	SourceType         string
	PolicyRevision     int64
	OccurredBy         string
	IdempotencyScope   string
	RequestDigest      string
}

type EnterpriseQuotaConversionDetails struct {
	Transfer    EnterpriseQuotaTransfer
	Allocations []EnterpriseLotAllocation
}

type enterpriseLotConversionState struct {
	Currency                string
	RateNumerator           int64
	RateDenominator         int64
	RoundingMode            string
	PolicyVersion           int64
	ConsumedCNY             int64
	NonConversionDebitedCNY int64
	RawConvertedTotal       int64
	Overlay                 *EnterpriseCreditLotConversionOverlay
}

func loadEnterpriseLotConversionStateTx(tx *gorm.DB, lot *EnterpriseCreditLot) (*enterpriseLotConversionState, error) {
	if lot == nil || lot.OriginalCreditUnits < 0 || lot.RemainingCreditUnits < 0 ||
		lot.RemainingCreditUnits > lot.OriginalCreditUnits {
		return nil, fmt.Errorf("%w: invalid enterprise credit lot", ErrEnterpriseInvariant)
	}
	if lot.QuotaConversionPolicyVersion == EnterpriseConversionPolicyVersion {
		state := &enterpriseLotConversionState{Currency: lot.Currency,
			RateNumerator: lot.RawQuotaRateNumeratorSnapshot, RateDenominator: lot.RawQuotaRateDenominatorSnapshot,
			RoundingMode:  lot.ConversionRoundingMode,
			PolicyVersion: lot.QuotaConversionPolicyVersion, ConsumedCNY: lot.CumulativeConsumedCNY,
			NonConversionDebitedCNY: lot.NonConversionDebitedCNY, RawConvertedTotal: lot.RawConvertedTotal}
		if err := validateEnterpriseLotConversionState(lot, state); err != nil {
			return nil, err
		}
		return state, nil
	}
	var overlay EnterpriseCreditLotConversionOverlay
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("credit_lot_id = ?", lot.ID).First(&overlay).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && lot.OriginalCreditUnits == lot.RemainingCreditUnits {
		now := common.GetTimestamp()
		overlay = EnterpriseCreditLotConversionOverlay{CreditLotID: lot.ID,
			SourceConversionPolicyVersion:    lot.QuotaConversionPolicyVersion,
			EffectiveConversionPolicyVersion: EnterpriseConversionPolicyVersion, Currency: EnterpriseCurrency,
			RawQuotaRateNumeratorSnapshot:   EnterpriseRawQuotaRateNumeratorSnapshot,
			RawQuotaRateDenominatorSnapshot: EnterpriseRawQuotaRateDenominatorSnapshot,
			ConversionRoundingMode:          EnterpriseConversionRoundingMode, Revision: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.Create(&overlay).Error; err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("%w: legacy lot conversion overlay is unavailable", ErrEnterpriseInvariant)
	}
	state := &enterpriseLotConversionState{Currency: overlay.Currency,
		RateNumerator: overlay.RawQuotaRateNumeratorSnapshot, RateDenominator: overlay.RawQuotaRateDenominatorSnapshot,
		RoundingMode:  overlay.ConversionRoundingMode,
		PolicyVersion: overlay.EffectiveConversionPolicyVersion, ConsumedCNY: overlay.CumulativeConsumedCNY,
		NonConversionDebitedCNY: overlay.NonConversionDebitedCNY, RawConvertedTotal: overlay.RawConvertedTotal,
		Overlay: &overlay}
	if err := validateEnterpriseLotConversionState(lot, state); err != nil {
		return nil, err
	}
	return state, nil
}

func validateEnterpriseLotConversionState(lot *EnterpriseCreditLot, state *enterpriseLotConversionState) error {
	if state == nil || state.Currency != EnterpriseCurrency || state.RateNumerator != EnterpriseRawQuotaRateNumeratorSnapshot ||
		state.RateDenominator != EnterpriseRawQuotaRateDenominatorSnapshot || state.RoundingMode != EnterpriseConversionRoundingMode ||
		state.PolicyVersion != EnterpriseConversionPolicyVersion || state.ConsumedCNY < 0 || state.NonConversionDebitedCNY < 0 ||
		state.ConsumedCNY > math.MaxInt64-state.NonConversionDebitedCNY ||
		state.ConsumedCNY+state.NonConversionDebitedCNY > math.MaxInt64-lot.RemainingCreditUnits ||
		state.ConsumedCNY+state.NonConversionDebitedCNY+lot.RemainingCreditUnits != lot.OriginalCreditUnits {
		return fmt.Errorf("%w: enterprise lot CNY position mismatch", ErrEnterpriseInvariant)
	}
	target, err := enterpriseCumulativeRawQuota(state.ConsumedCNY, state.RateNumerator, state.RateDenominator)
	if err != nil || target != state.RawConvertedTotal {
		return fmt.Errorf("%w: enterprise lot raw conversion mismatch", ErrEnterpriseInvariant)
	}
	return nil
}

func persistEnterpriseLotConversionStateTx(tx *gorm.DB, lot *EnterpriseCreditLot, state *enterpriseLotConversionState) error {
	if state.Overlay != nil {
		state.Overlay.CumulativeConsumedCNY = state.ConsumedCNY
		state.Overlay.NonConversionDebitedCNY = state.NonConversionDebitedCNY
		state.Overlay.RawConvertedTotal = state.RawConvertedTotal
		state.Overlay.Revision++
		state.Overlay.UpdatedAt = common.GetTimestamp()
		return tx.Save(state.Overlay).Error
	}
	lot.CumulativeConsumedCNY = state.ConsumedCNY
	lot.NonConversionDebitedCNY = state.NonConversionDebitedCNY
	lot.RawConvertedTotal = state.RawConvertedTotal
	return nil
}

// enterpriseConversionDigest hashes the versioned canonical JSON object
// {"quota_schema_version":3,"allocations":[...]}. Each allocation is an
// ordered thirteen-string tuple freezing CNY and raw before/after state.
// common.Marshal emits compact
// UTF-8 with neither a BOM nor a trailing newline; the constrained identifiers
// and canonical base-10 strings avoid alternate encodings.
func enterpriseConversionDigest(allocations []EnterpriseLotAllocation) (string, error) {
	tuples := make([][13]string, 0, len(allocations))
	for index, item := range allocations {
		if item.Sequence != index+1 || item.CreditLotID == "" || item.TakenCreditUnits <= 0 ||
			item.Currency != EnterpriseCurrency || item.RawQuotaRateNumeratorSnapshot <= 0 || item.RawQuotaRateDenominatorSnapshot <= 0 ||
			item.ConversionRoundingMode != EnterpriseConversionRoundingMode || item.QuotaConversionPolicyVersion <= 0 ||
			item.ConsumedCNYBefore < 0 || item.ConsumedCNYAfter <= item.ConsumedCNYBefore ||
			item.RawConvertedBefore < 0 || item.RawConvertedAfter <= item.RawConvertedBefore || item.QuotaContribution <= 0 {
			return "", fmt.Errorf("%w: invalid conversion allocation", ErrEnterpriseInvariant)
		}
		tuples = append(tuples, [13]string{item.CreditLotID, EnterpriseCurrency,
			strconv.FormatInt(item.TakenCreditUnits, 10), strconv.FormatInt(item.RawQuotaRateNumeratorSnapshot, 10),
			strconv.FormatInt(item.RawQuotaRateDenominatorSnapshot, 10), item.ConversionRoundingMode,
			strconv.FormatInt(item.QuotaConversionPolicyVersion, 10), strconv.FormatInt(item.ConsumedCNYBefore, 10),
			strconv.FormatInt(item.ConsumedCNYAfter, 10), strconv.FormatInt(item.RawConvertedBefore, 10),
			strconv.FormatInt(item.RawConvertedAfter, 10), strconv.FormatInt(item.QuotaContribution, 10),
			strconv.Itoa(item.Sequence)})
	}
	payload := struct {
		QuotaSchemaVersion int          `json:"quota_schema_version"`
		Allocations        [][13]string `json:"allocations"`
	}{QuotaSchemaVersion: EnterpriseQuotaSchemaVersion, Allocations: tuples}
	encoded, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func findEnterpriseQuotaTransferTx(tx *gorm.DB, command EnterpriseQuotaTransferCommand) (*EnterpriseQuotaTransfer, bool, error) {
	var existing EnterpriseQuotaTransfer
	err := tx.Where("idempotency_scope = ? OR id = ? OR (source_request_id = ? AND (source_type = ? OR source_type = ?))",
		command.IdempotencyScope, command.TransferID, command.SourceRequestID, command.SourceType, "").First(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if existing.RequestDigest != command.RequestDigest || existing.ID != command.TransferID ||
		existing.SourceRequestID != command.SourceRequestID || existing.EnterpriseID != command.EnterpriseID ||
		existing.AnswerAccountID != command.AnswerAccountID || existing.CreditUnits != command.CreditUnits {
		return nil, true, ErrEnterpriseConflict
	}
	// A schema-zero row is an already-published legacy v2 receipt whose new
	// traceability columns did not exist at commit time. Never upgrade those
	// immutable business facts to the current CNY contract during a retry.
	// Historical currency repair is append-only through the explicit v3
	// reconciliation path.
	if existing.SourceType != command.SourceType || existing.QuotaSchemaVersion != command.QuotaSchemaVersion ||
		existing.PolicyRevision != command.PolicyRevision || existing.OccurredBy != command.OccurredBy {
		return nil, true, ErrEnterpriseConflict
	}
	return &existing, true, nil
}

// recoverEnterpriseQuotaTransfer resolves a unique-key race after the losing
// transaction rolls back. Identical requests converge on the committed result;
// a reused transfer, source request, or idempotency key with different content
// is a deterministic conflict.
func recoverEnterpriseQuotaTransfer(command EnterpriseQuotaTransferCommand) (*EnterpriseQuotaTransfer, bool, error) {
	return findEnterpriseQuotaTransferTx(DB, command)
}

func CreateEnterpriseQuotaTransfer(command EnterpriseQuotaTransferCommand) (*EnterpriseQuotaTransfer, error) {
	if command.TransferID == "" || command.EnterpriseID == "" || command.AnswerAccountID == "" ||
		command.QuotaSchemaVersion != EnterpriseQuotaSchemaVersion || command.SourceRequestID == "" || command.SourceType != "EMPLOYEE_REQUEST" ||
		command.PolicyRevision <= 0 || command.OccurredBy == "" || command.CreditUnits <= 0 ||
		command.IdempotencyScope == "" || command.RequestDigest == "" {
		return nil, fmt.Errorf("invalid enterprise quota transfer identity")
	}
	var result EnterpriseQuotaTransfer
	refreshUserID := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := findEnterpriseQuotaTransferTx(tx, command)
		if err != nil {
			return err
		}
		if found {
			result = *existing
			return nil
		}
		var wallet EnterpriseWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ?", command.EnterpriseID).First(&wallet).Error; err != nil {
			return err
		}
		if wallet.AvailableCreditUnits < command.CreditUnits {
			return ErrEnterpriseInsufficient
		}
		var user User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("identity_provider = ? AND external_user_id = ?", "answer", command.AnswerAccountID).First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrEnterpriseEmployeeAbsent
			}
			return err
		}
		if strconv.IntSize < 64 {
			return fmt.Errorf("employee quota requires a 64-bit runtime")
		}
		var lots []EnterpriseCreditLot
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("enterprise_id = ? AND remaining_credit_units > 0", command.EnterpriseID).
			Order("credited_at ASC, id ASC").Find(&lots).Error; err != nil {
			return err
		}
		remaining, totalQuota := command.CreditUnits, int64(0)
		type allocation struct {
			LotID                                                                         string
			Units, Version, RateNumerator, RateDenominator, ConsumedBefore, ConsumedAfter int64
			RawBefore, RawAfter, Quota                                                    int64
			RoundingMode                                                                  string
		}
		allocations := make([]allocation, 0)
		for index := range lots {
			if remaining == 0 {
				break
			}
			take := lots[index].RemainingCreditUnits
			if take > remaining {
				take = remaining
			}
			if take <= 0 {
				return fmt.Errorf("%w: invalid enterprise credit lot", ErrEnterpriseInvariant)
			}
			state, err := loadEnterpriseLotConversionStateTx(tx, &lots[index])
			if err != nil {
				return err
			}
			if state.ConsumedCNY > math.MaxInt64-take {
				return fmt.Errorf("conversion overflow")
			}
			consumedAfter := state.ConsumedCNY + take
			rawAfter, err := enterpriseCumulativeRawQuota(consumedAfter, state.RateNumerator, state.RateDenominator)
			if err != nil || rawAfter <= state.RawConvertedTotal {
				return fmt.Errorf("conversion overflow")
			}
			contribution := rawAfter - state.RawConvertedTotal
			if totalQuota > math.MaxInt64-contribution {
				return fmt.Errorf("conversion overflow")
			}
			totalQuota += contribution
			allocations = append(allocations, allocation{LotID: lots[index].ID, Units: take,
				Version: state.PolicyVersion, RateNumerator: state.RateNumerator, RateDenominator: state.RateDenominator,
				ConsumedBefore: state.ConsumedCNY, ConsumedAfter: consumedAfter,
				RawBefore: state.RawConvertedTotal, RawAfter: rawAfter, Quota: contribution,
				RoundingMode: state.RoundingMode})
			lots[index].RemainingCreditUnits -= take
			lots[index].Revision++
			state.ConsumedCNY = consumedAfter
			state.RawConvertedTotal = rawAfter
			if err := persistEnterpriseLotConversionStateTx(tx, &lots[index], state); err != nil {
				return err
			}
			remaining -= take
		}
		if remaining != 0 {
			return ErrEnterpriseInsufficient
		}
		if totalQuota > int64(math.MaxInt) || int64(user.PaidQuota) > int64(math.MaxInt)-totalQuota || int64(user.Quota) > int64(math.MaxInt)-totalQuota {
			return fmt.Errorf("employee quota capacity exceeded")
		}
		for index := 0; index < len(allocations); index++ {
			if err := tx.Save(&lots[index]).Error; err != nil {
				return err
			}
		}
		wallet.AvailableCreditUnits -= command.CreditUnits
		wallet.Revision++
		wallet.UpdatedAt = common.GetTimestamp()
		if err := tx.Save(&wallet).Error; err != nil {
			return err
		}
		user.PaidQuota += int(totalQuota)
		user.Quota += int(totalQuota)
		if err := tx.Model(&User{}).Where("id = ?", user.Id).Updates(map[string]any{"paid_quota": user.PaidQuota, "quota": user.Quota}).Error; err != nil {
			return err
		}
		transferID := command.TransferID
		walletTxID, employeeTxID, receiptID := newEnterpriseID("ewt_"), newEnterpriseID("uqt_"), newEnterpriseID("ecrpt_")
		now := common.GetTimestamp()
		if err := tx.Create(&EnterpriseWalletTransaction{ID: walletTxID, EnterpriseID: command.EnterpriseID, EnterpriseTransferID: &transferID, EventType: "DEBIT_TRANSFER",
			CreditUnitsDelta: -command.CreditUnits, AvailableAfter: wallet.AvailableCreditUnits, PendingOrdersAfter: wallet.PendingOrderCreditUnits,
			SourceType: "QUOTA_TRANSFER", SourceID: transferID, WalletRevision: wallet.Revision, CreatedAt: now}).Error; err != nil {
			return err
		}
		quotaTransaction, err := appendQuotaTransactionWithIDTx(tx, &user, &employeeTxID, QuotaAccountPaid, QuotaEventCredit,
			int(totalQuota), "enterprise_transfer", transferID, 0, 0, 0, now)
		if err != nil {
			return err
		}
		if quotaTransaction.TransactionID == nil || *quotaTransaction.TransactionID != employeeTxID ||
			quotaTransaction.EnterpriseTransferID == nil || *quotaTransaction.EnterpriseTransferID != transferID {
			return fmt.Errorf("%w: employee quota transaction identity mismatch", ErrEnterpriseInvariant)
		}
		persistedAllocations := make([]EnterpriseLotAllocation, 0, len(allocations))
		for index, item := range allocations {
			persistedAllocations = append(persistedAllocations, EnterpriseLotAllocation{TransferID: transferID, CreditLotID: item.LotID,
				Sequence: index + 1, TakenCreditUnits: item.Units, QuotaPerUnit: 0,
				QuotaConversionPolicyVersion: item.Version, QuotaContribution: item.Quota, Currency: EnterpriseCurrency,
				RawQuotaRateNumeratorSnapshot: item.RateNumerator, RawQuotaRateDenominatorSnapshot: item.RateDenominator,
				ConversionRoundingMode: item.RoundingMode, ConsumedCNYBefore: item.ConsumedBefore,
				ConsumedCNYAfter: item.ConsumedAfter, RawConvertedBefore: item.RawBefore, RawConvertedAfter: item.RawAfter})
		}
		digest, err := enterpriseConversionDigest(persistedAllocations)
		if err != nil {
			return err
		}
		if err := tx.Create(&persistedAllocations).Error; err != nil {
			return err
		}
		result = EnterpriseQuotaTransfer{ID: transferID, EnterpriseID: command.EnterpriseID, AnswerAccountID: command.AnswerAccountID,
			QuotaSchemaVersion: command.QuotaSchemaVersion, SourceType: command.SourceType, SourceRequestID: command.SourceRequestID,
			PolicyRevision: command.PolicyRevision, OccurredBy: command.OccurredBy, CreditUnits: command.CreditUnits,
			Currency: EnterpriseCurrency, RawQuotaRateNumeratorSnapshot: EnterpriseRawQuotaRateNumeratorSnapshot,
			RawQuotaRateDenominatorSnapshot: EnterpriseRawQuotaRateDenominatorSnapshot, ConversionRoundingMode: EnterpriseConversionRoundingMode,
			Status: "SUCCEEDED", ConvertedQuota: totalQuota, ConversionReceiptID: receiptID,
			ConversionReceiptKey: &receiptID,
			ConversionLotCount:   int64(len(allocations)), ConversionDigest: digest, ConversionDigestVersion: EnterpriseConversionDigestVersion,
			EnterpriseTransactionID: walletTxID, EmployeeQuotaTransactionID: employeeTxID, EnterpriseCreditUnitsAfter: wallet.AvailableCreditUnits,
			EmployeePaidQuotaAfter: int64(user.PaidQuota), EmployeeTotalQuotaAfter: int64(user.Quota), WalletRevision: wallet.Revision,
			IdempotencyScope: command.IdempotencyScope, RequestDigest: command.RequestDigest, CommittedAt: now, CreatedAt: now}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		data := map[string]any{"transfer_id": result.ID, "quota_schema_version": EnterpriseQuotaSchemaVersion, "source_request_id": result.SourceRequestID,
			"enterprise_id": result.EnterpriseID, "answer_account_id": result.AnswerAccountID, "status": "SUCCEEDED", "commission_eligible": false,
			"currency": EnterpriseCurrency, "debited_cny_amount": strconv.FormatInt(result.CreditUnits, 10),
			"converted_raw_quota":                 strconv.FormatInt(result.ConvertedQuota, 10),
			"raw_quota_rate_numerator_snapshot":   strconv.FormatInt(result.RawQuotaRateNumeratorSnapshot, 10),
			"raw_quota_rate_denominator_snapshot": strconv.FormatInt(result.RawQuotaRateDenominatorSnapshot, 10),
			"conversion_rounding_mode":            result.ConversionRoundingMode,
			"quota_conversion_policy_version":     EnterpriseConversionPolicyVersion,
			"conversion_receipt_id":               result.ConversionReceiptID, "conversion_lot_count": strconv.FormatInt(result.ConversionLotCount, 10),
			"conversion_digest": result.ConversionDigest, "conversion_digest_version": result.ConversionDigestVersion,
			"enterprise_transaction_id":     result.EnterpriseTransactionID,
			"employee_quota_transaction_id": result.EmployeeQuotaTransactionID, "enterprise_cny_amount_after": strconv.FormatInt(result.EnterpriseCreditUnitsAfter, 10),
			"employee_paid_quota_after": strconv.FormatInt(result.EmployeePaidQuotaAfter, 10), "employee_total_quota_after": strconv.FormatInt(result.EmployeeTotalQuotaAfter, 10),
			"wallet_revision": result.WalletRevision, "committed_at": time.Unix(result.CommittedAt, 0).UTC().Format(time.RFC3339)}
		if err := enqueueEnterpriseEventTx(tx, "enterprise.quota-transfer.completed.v2", "relay-enterprise-quota-transfer-v2", "transfer:"+result.ID, data, "enterprise_service"); err != nil {
			return err
		}
		refreshUserID = user.Id
		return nil
	})
	if err != nil {
		recovered, found, recoveryErr := recoverEnterpriseQuotaTransfer(command)
		if recoveryErr != nil {
			if errors.Is(recoveryErr, ErrEnterpriseConflict) {
				return nil, recoveryErr
			}
			return nil, err
		}
		if found {
			return recovered, nil
		}
		return nil, err
	}
	if refreshUserID != 0 {
		refreshUserQuotaCache(refreshUserID)
	}
	return &result, nil
}

func RejectEnterpriseQuotaTransfer(command EnterpriseQuotaTransferCommand, reasonCode string) (*EnterpriseQuotaTransfer, error) {
	if command.TransferID == "" || command.EnterpriseID == "" || command.AnswerAccountID == "" ||
		command.QuotaSchemaVersion != EnterpriseQuotaSchemaVersion || command.SourceRequestID == "" || command.SourceType != "EMPLOYEE_REQUEST" ||
		command.PolicyRevision <= 0 || command.OccurredBy == "" || command.IdempotencyScope == "" ||
		command.RequestDigest == "" || command.CreditUnits <= 0 || reasonCode == "" {
		return nil, fmt.Errorf("invalid enterprise quota transfer rejection")
	}
	var result EnterpriseQuotaTransfer
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := findEnterpriseQuotaTransferTx(tx, command)
		if err != nil {
			return err
		}
		if found {
			result = *existing
			return nil
		}
		now := common.GetTimestamp()
		result = EnterpriseQuotaTransfer{ID: command.TransferID, EnterpriseID: command.EnterpriseID,
			AnswerAccountID: command.AnswerAccountID, QuotaSchemaVersion: command.QuotaSchemaVersion,
			SourceType: command.SourceType, SourceRequestID: command.SourceRequestID, PolicyRevision: command.PolicyRevision,
			OccurredBy: command.OccurredBy, CreditUnits: command.CreditUnits, Status: "REJECTED", ReasonCode: reasonCode,
			Retryable: false, IdempotencyScope: command.IdempotencyScope, RequestDigest: command.RequestDigest,
			CommittedAt: now, CreatedAt: now}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		data := map[string]any{"transfer_id": result.ID, "quota_schema_version": EnterpriseQuotaSchemaVersion, "source_request_id": result.SourceRequestID, "enterprise_id": result.EnterpriseID, "answer_account_id": result.AnswerAccountID, "status": "REJECTED", "commission_eligible": false, "reason_code": reasonCode, "retryable": false, "decided_at": time.Unix(now, 0).UTC().Format(time.RFC3339)}
		return enqueueEnterpriseEventTx(tx, "enterprise.quota-transfer.rejected.v2", "relay-enterprise-quota-transfer-v2", "transfer:"+result.ID, data, "enterprise_service")
	})
	if err != nil {
		recovered, found, recoveryErr := recoverEnterpriseQuotaTransfer(command)
		if recoveryErr != nil {
			if errors.Is(recoveryErr, ErrEnterpriseConflict) {
				return nil, recoveryErr
			}
			return nil, err
		}
		if found {
			return recovered, nil
		}
		return nil, err
	}
	return &result, nil
}

func GetEnterpriseQuotaTransfer(id string) (*EnterpriseQuotaTransfer, error) {
	var transfer EnterpriseQuotaTransfer
	if err := DB.Where("id = ?", id).First(&transfer).Error; err != nil {
		return nil, err
	}
	return &transfer, nil
}

// GetEnterpriseQuotaConversionDetails returns the long, authorized breakdown
// without widening the frozen generic transfer result or its completion event.
// It fails closed unless every persisted cross-ledger fact can reproduce the
// stored receipt and conversion digest.
func GetEnterpriseQuotaConversionDetails(id string) (*EnterpriseQuotaConversionDetails, error) {
	if id == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var details EnterpriseQuotaConversionDetails
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ?", id).First(&details.Transfer).Error; err != nil {
			return err
		}
		transfer := &details.Transfer
		if transfer.Status != "SUCCEEDED" {
			return ErrEnterpriseConversionNone
		}
		if transfer.QuotaSchemaVersion != EnterpriseQuotaSchemaVersion || transfer.ConversionDigestVersion == "" {
			return ErrEnterpriseConversionNone
		}
		if transfer.ConversionDigestVersion != EnterpriseConversionDigestVersion || transfer.SourceType == "" ||
			transfer.SourceRequestID == "" || transfer.PolicyRevision <= 0 || transfer.OccurredBy == "" ||
			transfer.ConversionReceiptID == "" || transfer.ConversionReceiptKey == nil ||
			*transfer.ConversionReceiptKey != transfer.ConversionReceiptID || transfer.EnterpriseTransactionID == "" ||
			transfer.EmployeeQuotaTransactionID == "" || transfer.CreditUnits <= 0 || transfer.ConvertedQuota <= 0 ||
			transfer.Currency != EnterpriseCurrency || transfer.RawQuotaRateNumeratorSnapshot != EnterpriseRawQuotaRateNumeratorSnapshot ||
			transfer.RawQuotaRateDenominatorSnapshot != EnterpriseRawQuotaRateDenominatorSnapshot || transfer.ConversionRoundingMode != EnterpriseConversionRoundingMode ||
			transfer.ConversionLotCount <= 0 {
			return fmt.Errorf("%w: incomplete transfer receipt", ErrEnterpriseInvariant)
		}
		if err := tx.Where("transfer_id = ?", id).Order("sequence ASC").Find(&details.Allocations).Error; err != nil {
			return err
		}
		if int64(len(details.Allocations)) != transfer.ConversionLotCount {
			return fmt.Errorf("%w: conversion lot count mismatch", ErrEnterpriseInvariant)
		}
		var takenTotal, quotaTotal int64
		for index, item := range details.Allocations {
			if item.TransferID != id || item.Sequence != index+1 || item.TakenCreditUnits <= 0 ||
				item.Currency != EnterpriseCurrency || item.RawQuotaRateNumeratorSnapshot != EnterpriseRawQuotaRateNumeratorSnapshot ||
				item.RawQuotaRateDenominatorSnapshot != EnterpriseRawQuotaRateDenominatorSnapshot || item.ConversionRoundingMode != EnterpriseConversionRoundingMode ||
				item.QuotaConversionPolicyVersion != EnterpriseConversionPolicyVersion ||
				item.ConsumedCNYBefore < 0 || item.ConsumedCNYAfter-item.ConsumedCNYBefore != item.TakenCreditUnits ||
				item.RawConvertedBefore < 0 || item.RawConvertedAfter <= item.RawConvertedBefore ||
				item.QuotaContribution != item.RawConvertedAfter-item.RawConvertedBefore ||
				takenTotal > math.MaxInt64-item.TakenCreditUnits || quotaTotal > math.MaxInt64-item.QuotaContribution {
				return fmt.Errorf("%w: conversion allocation arithmetic mismatch", ErrEnterpriseInvariant)
			}
			beforeTarget, beforeErr := enterpriseCumulativeRawQuota(item.ConsumedCNYBefore, item.RawQuotaRateNumeratorSnapshot, item.RawQuotaRateDenominatorSnapshot)
			afterTarget, afterErr := enterpriseCumulativeRawQuota(item.ConsumedCNYAfter, item.RawQuotaRateNumeratorSnapshot, item.RawQuotaRateDenominatorSnapshot)
			if beforeErr != nil || afterErr != nil || beforeTarget != item.RawConvertedBefore || afterTarget != item.RawConvertedAfter {
				return fmt.Errorf("%w: conversion allocation cumulative target mismatch", ErrEnterpriseInvariant)
			}
			takenTotal += item.TakenCreditUnits
			quotaTotal += item.QuotaContribution
		}
		if takenTotal != transfer.CreditUnits || quotaTotal != transfer.ConvertedQuota {
			return fmt.Errorf("%w: conversion allocation totals mismatch", ErrEnterpriseInvariant)
		}
		digest, err := enterpriseConversionDigest(details.Allocations)
		if err != nil {
			return err
		}
		if digest != transfer.ConversionDigest {
			return fmt.Errorf("%w: conversion digest mismatch", ErrEnterpriseInvariant)
		}

		var walletTransaction EnterpriseWalletTransaction
		if err := tx.Where("id = ?", transfer.EnterpriseTransactionID).First(&walletTransaction).Error; err != nil {
			return fmt.Errorf("%w: enterprise wallet transaction is missing", ErrEnterpriseInvariant)
		}
		var walletSourceRows int64
		if err := tx.Model(&EnterpriseWalletTransaction{}).Where("source_type = ? AND source_id = ?", "QUOTA_TRANSFER", transfer.ID).
			Count(&walletSourceRows).Error; err != nil {
			return err
		}
		if walletSourceRows != 1 || walletTransaction.EnterpriseTransferID == nil ||
			*walletTransaction.EnterpriseTransferID != transfer.ID || walletTransaction.EnterpriseID != transfer.EnterpriseID ||
			walletTransaction.EventType != "DEBIT_TRANSFER" ||
			walletTransaction.SourceType != "QUOTA_TRANSFER" || walletTransaction.SourceID != transfer.ID ||
			walletTransaction.CreditUnitsDelta != -transfer.CreditUnits ||
			walletTransaction.AvailableAfter != transfer.EnterpriseCreditUnitsAfter ||
			walletTransaction.WalletRevision != transfer.WalletRevision {
			return fmt.Errorf("%w: enterprise wallet transaction mismatch", ErrEnterpriseInvariant)
		}

		var quotaTransaction QuotaTransaction
		if err := tx.Where("transaction_id = ?", transfer.EmployeeQuotaTransactionID).First(&quotaTransaction).Error; err != nil {
			return fmt.Errorf("%w: employee quota transaction is missing", ErrEnterpriseInvariant)
		}
		var sourceRows int64
		if err := tx.Model(&QuotaTransaction{}).Where("source_type = ? AND source_key = ?", "enterprise_transfer", transfer.ID).
			Count(&sourceRows).Error; err != nil {
			return err
		}
		if sourceRows != 1 || quotaTransaction.TransactionID == nil ||
			*quotaTransaction.TransactionID != transfer.EmployeeQuotaTransactionID || quotaTransaction.EnterpriseTransferID == nil ||
			*quotaTransaction.EnterpriseTransferID != transfer.ID || quotaTransaction.SourceType != "enterprise_transfer" ||
			quotaTransaction.SourceKey != transfer.ID || quotaTransaction.AccountType != QuotaAccountPaid ||
			quotaTransaction.EventType != QuotaEventCredit || int64(quotaTransaction.QuotaDelta) != transfer.ConvertedQuota ||
			int64(quotaTransaction.PaidQuotaAfter) != transfer.EmployeePaidQuotaAfter ||
			int64(quotaTransaction.TotalQuotaAfter) != transfer.EmployeeTotalQuotaAfter {
			return fmt.Errorf("%w: employee quota transaction mismatch", ErrEnterpriseInvariant)
		}

		var user User
		if err := tx.Where("id = ?", quotaTransaction.UserId).First(&user).Error; err != nil {
			return fmt.Errorf("%w: employee account is missing", ErrEnterpriseInvariant)
		}
		if user.IdentityProvider == nil || *user.IdentityProvider != "answer" || user.ExternalUserID == nil ||
			*user.ExternalUserID != transfer.AnswerAccountID {
			return fmt.Errorf("%w: employee identity mapping mismatch", ErrEnterpriseInvariant)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &details, nil
}

func ConsumeEnterpriseInternalNonce(appID, keyVersion, nonce string, expiresAt time.Time) (bool, error) {
	hash := sha256.Sum256([]byte(appID + "\x00" + keyVersion + "\x00" + nonce))
	now := common.GetTimestamp()
	_ = DB.Where("expires_at <= ?", now).Delete(&EnterpriseInternalNonce{}).Error
	err := DB.Create(&EnterpriseInternalNonce{ReplayKey: hex.EncodeToString(hash[:]), ExpiresAt: expiresAt.Unix(), CreatedAt: now}).Error
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "duplicate") {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

func ApplyEnterpriseMemberProjection(eventID string, sourceSequence int64, payloadDigest, answerAccountID, enterpriseID, membershipStatus string, revision int64) (bool, error) {
	duplicate := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing EnterpriseMemberProjectionInbox
		if err := tx.Where("event_id = ?", eventID).First(&existing).Error; err == nil {
			if existing.PayloadDigest != payloadDigest {
				return ErrEnterpriseConflict
			}
			duplicate = true
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var state EnterpriseMemberProjectionState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", 1).First(&state).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			state = EnterpriseMemberProjectionState{ID: 1, ActiveGeneration: "gen_initial", Status: "ACTIVE", UpdatedAt: common.GetTimestamp()}
			if err := tx.Create(&state).Error; err != nil {
				return err
			}
		}
		if sourceSequence != state.AppliedSourceSequence+1 {
			return fmt.Errorf("member projection sequence gap")
		}
		var current EnterpriseMemberProjection
		err := tx.Where("answer_account_id = ?", answerAccountID).First(&current).Error
		if err == nil && revision <= current.AffiliationRevision {
			if revision == current.AffiliationRevision && current.EnterpriseID == enterpriseID && current.MembershipStatus == membershipStatus {
				duplicate = true
			} else {
				return ErrEnterpriseConflict
			}
		} else if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		} else {
			current = EnterpriseMemberProjection{AnswerAccountID: answerAccountID, EnterpriseID: enterpriseID, MembershipStatus: membershipStatus,
				AffiliationRevision: revision, Generation: state.ActiveGeneration, UpdatedAt: common.GetTimestamp()}
			if err := tx.Save(&current).Error; err != nil {
				return err
			}
		}
		state.AppliedSourceSequence = sourceSequence
		state.UpdatedAt = common.GetTimestamp()
		if err := tx.Save(&state).Error; err != nil {
			return err
		}
		return tx.Create(&EnterpriseMemberProjectionInbox{EventID: eventID, Stream: "relay-member-projection-v1", SourceSequence: sourceSequence,
			PayloadDigest: payloadDigest, AnswerAccountID: answerAccountID, EnterpriseID: enterpriseID, MembershipStatus: membershipStatus,
			AggregateRevision: revision, Status: "APPLIED", CreatedAt: common.GetTimestamp()}).Error
	})
	return duplicate, err
}

func GetEnterpriseMemberProjection(answerAccountID string) (*EnterpriseMemberProjection, *EnterpriseMemberProjectionState, error) {
	var state EnterpriseMemberProjectionState
	if err := DB.Where("id = ?", 1).First(&state).Error; err != nil {
		return nil, nil, err
	}
	var projection EnterpriseMemberProjection
	if err := DB.Where("answer_account_id = ?", answerAccountID).First(&projection).Error; err != nil {
		return nil, &state, err
	}
	return &projection, &state, nil
}

type EnterpriseMemberSnapshotItemInput struct {
	AnswerAccountID   string `json:"answer_account_id"`
	EnterpriseID      string `json:"enterprise_id"`
	AggregateRevision int64  `json:"aggregate_revision"`
}

func StartEnterpriseMemberSnapshot(snapshotID, generationID string, cut, expectedCount int64) (*EnterpriseMemberProjectionSnapshot, error) {
	if snapshotID == "" || generationID == "" || cut < 0 || expectedCount < 0 {
		return nil, fmt.Errorf("invalid member snapshot start")
	}
	now := common.GetTimestamp()
	row := EnterpriseMemberProjectionSnapshot{SnapshotID: snapshotID, GenerationID: generationID, SnapshotCutSequence: cut,
		ExpectedMemberCount: expectedCount, Status: "BUILDING", CreatedAt: now}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		var state EnterpriseMemberProjectionState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", 1).First(&state).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			state = EnterpriseMemberProjectionState{ID: 1, ActiveGeneration: "", AppliedSourceSequence: cut, Status: "BUILDING", UpdatedAt: now}
			return tx.Create(&state).Error
		}
		if state.AppliedSourceSequence < cut {
			state.AppliedSourceSequence = cut
			state.UpdatedAt = now
			return tx.Save(&state).Error
		}
		return nil
	})
	if err != nil {
		var existing EnterpriseMemberProjectionSnapshot
		if queryErr := DB.Where("snapshot_id = ?", snapshotID).First(&existing).Error; queryErr != nil {
			return nil, err
		}
		if existing.GenerationID != generationID || existing.SnapshotCutSequence != cut || existing.ExpectedMemberCount != expectedCount {
			return nil, ErrEnterpriseConflict
		}
		return &existing, nil
	}
	return &row, nil
}

func enterpriseSnapshotItemsDigest(items []EnterpriseMemberSnapshotItemInput) string {
	copyItems := append([]EnterpriseMemberSnapshotItemInput(nil), items...)
	sort.Slice(copyItems, func(i, j int) bool { return copyItems[i].AnswerAccountID < copyItems[j].AnswerAccountID })
	var canonical strings.Builder
	for _, item := range copyItems {
		fmt.Fprintf(&canonical, "%s\n%s\n%d\n", item.AnswerAccountID, item.EnterpriseID, item.AggregateRevision)
	}
	hash := sha256.Sum256([]byte(canonical.String()))
	return hex.EncodeToString(hash[:])
}

func PutEnterpriseMemberSnapshotChunk(snapshotID string, chunkNo int, items []EnterpriseMemberSnapshotItemInput, digest string) error {
	if chunkNo < 0 || len(items) > 1000 || digest != enterpriseSnapshotItemsDigest(items) {
		return fmt.Errorf("member snapshot chunk digest mismatch")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		var snapshot EnterpriseMemberProjectionSnapshot
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("snapshot_id = ?", snapshotID).First(&snapshot).Error; err != nil {
			return err
		}
		if snapshot.Status != "BUILDING" {
			return ErrEnterpriseConflict
		}
		var existing EnterpriseMemberProjectionSnapshotChunk
		if err := tx.Where("snapshot_id = ? AND chunk_no = ?", snapshotID, chunkNo).First(&existing).Error; err == nil {
			if existing.Digest != digest || existing.ItemCount != len(items) {
				return ErrEnterpriseConflict
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		previous := ""
		for _, item := range items {
			if item.AnswerAccountID == "" || item.EnterpriseID == "" || item.AggregateRevision <= 0 || (previous != "" && item.AnswerAccountID <= previous) {
				return fmt.Errorf("snapshot members must be sorted and unique")
			}
			previous = item.AnswerAccountID
			if err := tx.Create(&EnterpriseMemberProjectionSnapshotItem{SnapshotID: snapshotID, AnswerAccountID: item.AnswerAccountID,
				EnterpriseID: item.EnterpriseID, AggregateRevision: item.AggregateRevision, ChunkNo: chunkNo}).Error; err != nil {
				return err
			}
		}
		return tx.Create(&EnterpriseMemberProjectionSnapshotChunk{SnapshotID: snapshotID, ChunkNo: chunkNo, ItemCount: len(items), Digest: digest, CreatedAt: common.GetTimestamp()}).Error
	})
}

func CompleteEnterpriseMemberSnapshot(snapshotID, generationID string, chunkCount int, activeCount int64, fullDigest string, completeCut int64) (*EnterpriseMemberProjectionSnapshot, error) {
	var result EnterpriseMemberProjectionSnapshot
	err := DB.Transaction(func(tx *gorm.DB) error {
		var snapshot EnterpriseMemberProjectionSnapshot
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("snapshot_id = ?", snapshotID).First(&snapshot).Error; err != nil {
			return err
		}
		if snapshot.Status == "ACTIVE" {
			result = snapshot
			if snapshot.GenerationID != generationID || snapshot.FullDigest != fullDigest || snapshot.CompleteCutSequence != completeCut {
				return ErrEnterpriseConflict
			}
			return nil
		}
		if snapshot.Status != "BUILDING" || snapshot.GenerationID != generationID || completeCut < snapshot.SnapshotCutSequence || chunkCount < 0 || activeCount != snapshot.ExpectedMemberCount {
			return ErrEnterpriseConflict
		}
		var chunks []EnterpriseMemberProjectionSnapshotChunk
		if err := tx.Where("snapshot_id = ?", snapshotID).Order("chunk_no ASC").Find(&chunks).Error; err != nil {
			return err
		}
		if len(chunks) != chunkCount {
			return fmt.Errorf("snapshot chunks are incomplete")
		}
		if len(chunks) > 0 {
			start := chunks[0].ChunkNo
			if start != 0 && start != 1 {
				return fmt.Errorf("snapshot chunk numbering is invalid")
			}
			for index := range chunks {
				if chunks[index].ChunkNo != start+index {
					return fmt.Errorf("snapshot chunk sequence has a gap")
				}
			}
		}
		var items []EnterpriseMemberProjectionSnapshotItem
		if err := tx.Where("snapshot_id = ?", snapshotID).Order("answer_account_id ASC").Find(&items).Error; err != nil {
			return err
		}
		if int64(len(items)) != activeCount {
			return fmt.Errorf("snapshot member count mismatch")
		}
		inputs := make([]EnterpriseMemberSnapshotItemInput, len(items))
		for index, item := range items {
			inputs[index] = EnterpriseMemberSnapshotItemInput{item.AnswerAccountID, item.EnterpriseID, item.AggregateRevision}
		}
		if enterpriseSnapshotItemsDigest(inputs) != fullDigest {
			return fmt.Errorf("snapshot full digest mismatch")
		}
		var state EnterpriseMemberProjectionState
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", 1).First(&state).Error; err != nil {
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			state = EnterpriseMemberProjectionState{ID: 1, Status: "ACTIVATING"}
			if err := tx.Create(&state).Error; err != nil {
				return err
			}
		}
		if state.AppliedSourceSequence < completeCut {
			return fmt.Errorf("member projection replay window is incomplete")
		}
		var replay []EnterpriseMemberProjectionInbox
		replayHead := state.AppliedSourceSequence
		if replayHead > snapshot.SnapshotCutSequence {
			if err := tx.Where("stream = ? AND source_sequence > ? AND source_sequence <= ?", "relay-member-projection-v1", snapshot.SnapshotCutSequence, replayHead).Order("source_sequence ASC").Find(&replay).Error; err != nil {
				return err
			}
			if int64(len(replay)) != replayHead-snapshot.SnapshotCutSequence {
				return fmt.Errorf("member projection replay window has a gap")
			}
		}
		var answerUsers []User
		if err := tx.Where("identity_provider = ? AND external_user_id IS NOT NULL", "answer").Find(&answerUsers).Error; err != nil {
			return err
		}
		for _, user := range answerUsers {
			if user.ExternalUserID == nil || *user.ExternalUserID == "" {
				continue
			}
			projection := EnterpriseMemberProjection{AnswerAccountID: *user.ExternalUserID, MembershipStatus: "NONE", Generation: generationID, UpdatedAt: common.GetTimestamp()}
			if err := tx.Save(&projection).Error; err != nil {
				return err
			}
		}
		for _, item := range items {
			projection := EnterpriseMemberProjection{AnswerAccountID: item.AnswerAccountID, EnterpriseID: item.EnterpriseID, MembershipStatus: "ACTIVE", AffiliationRevision: item.AggregateRevision, Generation: generationID, UpdatedAt: common.GetTimestamp()}
			if err := tx.Save(&projection).Error; err != nil {
				return err
			}
		}
		for _, event := range replay {
			var projection EnterpriseMemberProjection
			if err := tx.Where("answer_account_id = ?", event.AnswerAccountID).First(&projection).Error; err != nil {
				return err
			}
			if event.AggregateRevision > projection.AffiliationRevision {
				projection.EnterpriseID = event.EnterpriseID
				projection.MembershipStatus = event.MembershipStatus
				projection.AffiliationRevision = event.AggregateRevision
				projection.Generation = generationID
				projection.UpdatedAt = common.GetTimestamp()
				if err := tx.Save(&projection).Error; err != nil {
					return err
				}
			}
		}
		state.ActiveGeneration = generationID
		state.Status = "ACTIVE"
		state.UpdatedAt = common.GetTimestamp()
		if err := tx.Save(&state).Error; err != nil {
			return err
		}
		snapshot.Status = "ACTIVE"
		snapshot.CompleteCutSequence = completeCut
		snapshot.ActualMemberCount = activeCount
		snapshot.ChunkCount = chunkCount
		snapshot.FullDigest = fullDigest
		snapshot.ActivatedAt = common.GetTimestamp()
		if err := tx.Save(&snapshot).Error; err != nil {
			return err
		}
		result = snapshot
		return nil
	})
	return &result, err
}

func ListPendingEnterpriseEventOutbox(limit int) ([]EnterpriseEventOutbox, error) {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var rows []EnterpriseEventOutbox
	err := DB.Where("status = ? AND next_attempt_at <= ?", "PENDING", common.GetTimestamp()).Order("id ASC").Limit(limit).Find(&rows).Error
	return rows, err
}

func CompleteEnterpriseEventOutbox(id uint64) error {
	return DB.Model(&EnterpriseEventOutbox{}).Where("id = ?", id).Updates(map[string]any{"status": "DELIVERED", "delivered_at": common.GetTimestamp(), "last_error": ""}).Error
}

func RetryEnterpriseEventOutbox(id uint64, attempts int, message string) error {
	if len(message) > 512 {
		message = message[:512]
	}
	delay := int64(1 << min(attempts, 8))
	return DB.Model(&EnterpriseEventOutbox{}).Where("id = ?", id).Updates(map[string]any{"attempts": attempts, "next_attempt_at": common.GetTimestamp() + delay, "last_error": message}).Error
}

func sortEnterpriseLots(items []EnterpriseCreditLot) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].CreditedAt == items[j].CreditedAt {
			return items[i].ID < items[j].ID
		}
		return items[i].CreditedAt < items[j].CreditedAt
	})
}
