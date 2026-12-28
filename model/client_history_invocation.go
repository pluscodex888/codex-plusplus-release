package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	"gorm.io/gorm"
)

var (
	ErrClientHistoryInvocationInvalid  = errors.New("client_history_invocation_invalid")
	ErrClientHistoryInvocationConflict = errors.New("client_history_invocation_conflict")
	ErrClientHistoryInvocationNotFound = errors.New("client_history_invocation_not_found")
	ErrClientHistoryInvocationExpired  = errors.New("client_history_invocation_expired")
	ErrClientHistoryInvocationReceipt  = errors.New("client_history_invocation_receipt_unavailable")
)

const (
	ClientHistoryLaneCommon           = "common"
	ClientHistoryLaneNative           = "native"
	ClientHistoryLaneNativeRebind     = "native_rebind"
	ClientHistoryInvocationReserved   = "reserved"
	ClientHistoryInvocationDispatched = "dispatched"
	ClientHistoryInvocationUnknown    = "unknown"
	ClientHistoryInvocationSucceeded  = "succeeded"
	ClientHistoryInvocationFailed     = "failed"
)

// A cycle/lane has one immutable claim. Changing its source, planned request or
// configured route is a conflict, not a new paid attempt. PlannedRequestSHA is
// the complete frozen request before adapter conversion, NOT an output digest.
// The final outgoing request digest is separately frozen by MarkDispatched.
type ClientHistoryInvocationKey struct {
	Branch            string `gorm:"size:256;not null"`
	Epoch             int64  `gorm:"not null"`
	CycleID           string `gorm:"size:64;not null"`
	Lane              string `gorm:"size:16;not null"`
	SourceSHA         string `gorm:"size:64;not null"`
	PlannedRequestSHA string `gorm:"size:64;not null"`
	RouteIdentitySHA  string `gorm:"size:64;not null"`
}

// Result is an observation, never a funding authorization or a replacement
// history. The caller must obtain it from its actual accepted upstream attempt.
// UsageKnown=false means unknown, not a zero-cost generation. Billing remains
// exclusively owned by the existing preconsume/receipt/settlement pipeline.
type ClientHistoryInvocationResult struct {
	State            string `gorm:"size:16"`
	OutputSHA        string `gorm:"size:64"`
	ErrorCode        string `gorm:"size:64"`
	UsageKnown       bool
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	ReasoningTokens  int64
	BillingReference string `gorm:"size:64"`
	ReceiptSHA       string `gorm:"size:64"`
	UsageSHA         string `gorm:"size:64"`
}

// No input, response, ciphertext, JSON blob, attachment or recovery body may be
// added here. Rows have no TTL: expiry of a lease never permits another send.
// RequestID is the 64-byte invocation identity, for an independent billing child.
type ClientHistoryInvocation struct {
	ID                         string `gorm:"primaryKey;size:64"`
	ScopeKey                   string `gorm:"size:64;not null;index"`
	ClientHistoryInvocationKey `gorm:"embedded"`
	RequestID                  string                        `gorm:"size:64;not null"`
	Fence                      int64                         `gorm:"not null"`
	State                      string                        `gorm:"size:16;not null"`
	DeliverySHA                string                        `gorm:"size:64"`
	Result                     ClientHistoryInvocationResult `gorm:"embedded;embeddedPrefix:result_"`
	ResultSHA                  string                        `gorm:"size:64"`
	LeaseUntil                 int64                         `gorm:"not null"`
	CreatedAt                  int64                         `gorm:"not null;autoCreateTime:false"`
	UpdatedAt                  int64                         `gorm:"not null;autoUpdateTime:false"`
	DispatchedAt               int64
	CompletedAt                int64
}

type ClientHistoryInvocationStore struct {
	db  *gorm.DB
	now func() time.Time
}

func NewClientHistoryInvocationStore(db *gorm.DB, now func() time.Time) *ClientHistoryInvocationStore {
	if now == nil {
		now = time.Now
	}
	return &ClientHistoryInvocationStore{db: db, now: now}
}

func clientHistoryInvocationDigest(value string) bool {
	return validSummaryDigest(value) && strings.ToLower(value) == value
}

func (s *ClientHistoryInvocationStore) identity(scope ContextSummaryScope, key ClientHistoryInvocationKey) (string, string, error) {
	if s == nil || s.db == nil || s.now == nil {
		return "", "", ErrClientHistoryMetadataStore
	}
	scopeID, err := clientHistoryMetadataID(scope)
	if err != nil {
		return "", "", err
	}
	if key.Epoch <= 0 || key.Branch == "" || len(key.Branch) > 256 || !utf8.ValidString(key.Branch) ||
		strings.TrimSpace(key.Branch) != key.Branch || strings.IndexFunc(key.Branch, unicode.IsControl) >= 0 ||
		(key.Lane != ClientHistoryLaneCommon && key.Lane != ClientHistoryLaneNative && key.Lane != ClientHistoryLaneNativeRebind) ||
		!clientHistoryInvocationDigest(key.CycleID) || !clientHistoryInvocationDigest(key.SourceSHA) ||
		!clientHistoryInvocationDigest(key.PlannedRequestSHA) || !clientHistoryInvocationDigest(key.RouteIdentitySHA) {
		return "", "", ErrClientHistoryInvocationInvalid
	}
	raw, err := common.Marshal([]any{"client-history-invocation-v1", scopeID, key.Branch, key.Epoch, key.CycleID, key.Lane})
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), scopeID, nil
}

// UPDATE first acquires a short row write lock on MySQL/PostgreSQL and the write
// reservation on SQLite before any read. It does not renew time or change epoch.
// MySQL may report zero affected rows for this no-op; existence is checked by
// the following SELECT. Reset/Revoke's UPDATE serializes with the same row.
func lockClientHistoryAuthorization(tx *gorm.DB, scope ContextSummaryScope, scopeID string, epoch int64) error {
	if err := tx.Model(&ClientHistoryMetadata{}).Where("id = ? AND owner_user_id = ? AND session_id = ?", scopeID, scope.OwnerUserID, scope.SessionID).
		UpdateColumn("epoch", gorm.Expr("epoch")).Error; err != nil {
		return err
	}
	var authorization ClientHistoryMetadata
	err := tx.Where("id = ? AND owner_user_id = ? AND session_id = ?", scopeID, scope.OwnerUserID, scope.SessionID).Take(&authorization).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return ErrClientHistoryMetadataNotFound
	}
	if err != nil {
		return err
	}
	if err = validateClientHistoryMetadata(&authorization, scope, scopeID); err != nil {
		return err
	}
	if authorization.Revoked {
		return ErrClientHistoryMetadataRevoked
	}
	if authorization.Epoch != epoch {
		return ErrClientHistoryMetadataConflict
	}
	return nil
}

func readClientHistoryInvocation(tx *gorm.DB, id, scopeID string, key ClientHistoryInvocationKey) (*ClientHistoryInvocation, error) {
	var row ClientHistoryInvocation
	err := tx.Where("id = ? AND scope_key = ?", id, scopeID).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, ErrClientHistoryInvocationNotFound
	}
	if err != nil {
		return nil, err
	}
	if row.ClientHistoryInvocationKey != key || row.RequestID != id || row.Fence != 1 || row.CreatedAt <= 0 || row.UpdatedAt < row.CreatedAt {
		return nil, ErrClientHistoryInvocationConflict
	}
	return &row, nil
}

// Reserve grants exactly one claim. Every subsequent observation, including a
// failed/unknown/expired claim, returns owned=false. No body or old summary is
// read, and missing authorization is never initialized by this operation.
func (s *ClientHistoryInvocationStore) Reserve(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, leaseUntil time.Time) (*ClientHistoryInvocation, bool, error) {
	id, scopeID, err := s.identity(scope, key)
	if err != nil {
		return nil, false, err
	}
	var row *ClientHistoryInvocation
	owned := false
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockClientHistoryAuthorization(tx, scope, scopeID, key.Epoch); err != nil {
			return err
		}
		var err error
		row, err = readClientHistoryInvocation(tx, id, scopeID, key)
		if err == nil {
			return nil
		}
		if !errors.Is(err, ErrClientHistoryInvocationNotFound) {
			return err
		}
		now := s.now().UnixMilli()
		deadline := leaseUntil.UnixMilli()
		if now <= 0 || deadline <= now || deadline-now > (5*time.Minute).Milliseconds() {
			return ErrClientHistoryInvocationExpired
		}
		row = &ClientHistoryInvocation{ID: id, ScopeKey: scopeID, ClientHistoryInvocationKey: key, RequestID: id,
			Fence: 1, State: ClientHistoryInvocationReserved, LeaseUntil: deadline, CreatedAt: now, UpdatedAt: now}
		if err = tx.Create(row).Error; err != nil {
			return err
		}
		owned = true
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return row, owned, nil
}

// MarkDispatched must be called by the real BeforeSend boundary, after normal
// funding and adapter preparation. A nil error is a ONE-TIME send permission;
// even an identical repeated callback conflicts. An uncertain return never
// authorizes retry. deliverySHA hashes the final outgoing complete request,
// using the same byte/digest contract as the independent billing request.
func (s *ClientHistoryInvocationStore) MarkDispatched(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, fence int64, deliverySHA string) (*ClientHistoryInvocation, error) {
	id, scopeID, err := s.identity(scope, key)
	if err != nil {
		return nil, err
	}
	if fence != 1 || !clientHistoryInvocationDigest(deliverySHA) {
		return nil, ErrClientHistoryInvocationInvalid
	}
	var row *ClientHistoryInvocation
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockClientHistoryAuthorization(tx, scope, scopeID, key.Epoch); err != nil {
			return err
		}
		var err error
		row, err = readClientHistoryInvocation(tx, id, scopeID, key)
		if err != nil {
			return err
		}
		now := s.now().UnixMilli()
		if row.State != ClientHistoryInvocationReserved || row.DispatchedAt != 0 || now < row.UpdatedAt {
			return ErrClientHistoryInvocationConflict
		}
		if row.LeaseUntil <= now {
			return ErrClientHistoryInvocationExpired
		}
		result := tx.Model(&ClientHistoryInvocation{}).Where("id = ? AND scope_key = ? AND fence = ? AND state = ? AND dispatched_at = 0", id, scopeID, fence, ClientHistoryInvocationReserved).
			Updates(map[string]any{"state": ClientHistoryInvocationDispatched, "delivery_sha": deliverySHA, "dispatched_at": now, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrClientHistoryInvocationConflict
		}
		row.State, row.DeliverySHA, row.DispatchedAt, row.UpdatedAt = ClientHistoryInvocationDispatched, deliverySHA, now, now
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func validateClientHistoryInvocationResult(result ClientHistoryInvocationResult) error {
	if result.State != ClientHistoryInvocationSucceeded && result.State != ClientHistoryInvocationFailed && result.State != ClientHistoryInvocationUnknown {
		return ErrClientHistoryInvocationInvalid
	}
	if len(result.ErrorCode) > 64 || strings.IndexFunc(result.ErrorCode, func(r rune) bool { return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_') }) >= 0 {
		return ErrClientHistoryInvocationInvalid
	}
	for _, digest := range []string{result.OutputSHA, result.ReceiptSHA, result.UsageSHA} {
		if digest != "" && !clientHistoryInvocationDigest(digest) {
			return ErrClientHistoryInvocationInvalid
		}
	}
	if len(result.BillingReference) > 64 || strings.IndexFunc(result.BillingReference, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune(":_-", r))
	}) >= 0 {
		return ErrClientHistoryInvocationInvalid
	}
	if (result.ReceiptSHA == "") != (result.BillingReference == "") || result.UsageSHA != "" && result.ReceiptSHA == "" {
		return ErrClientHistoryInvocationInvalid
	}
	for _, count := range []int64{result.InputTokens, result.OutputTokens, result.CacheReadTokens, result.CacheWriteTokens, result.ReasoningTokens} {
		if count < 0 || !result.UsageKnown && count != 0 {
			return ErrClientHistoryInvocationInvalid
		}
	}
	if result.State == ClientHistoryInvocationSucceeded && result.ErrorCode != "" || result.State == ClientHistoryInvocationUnknown && result.OutputSHA != "" {
		return ErrClientHistoryInvocationInvalid
	}
	return nil
}

// Complete accepts only the live internal attempt's actual observation. Once
// unknown was recorded, this method cannot upgrade it; use ReconcileUnknown.
// Completion intentionally does not require the OLD epoch to remain active:
// revocation denies future sends/publication, not recording costs already made.
func (s *ClientHistoryInvocationStore) Complete(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, fence int64, result ClientHistoryInvocationResult) (*ClientHistoryInvocation, error) {
	return s.complete(ctx, scope, key, fence, result, nil)
}

// This reference is not itself proof. ReconcileUnknown reads the existing pool
// ledger populated by the verified receipt path; it accepts no claimed outcome,
// arbitrary JSON, success boolean, output body or new funding authorization.
type ClientHistoryInvocationReceipt struct {
	StageIndex int
	ReceiptSHA string
}

func (s *ClientHistoryInvocationStore) ReconcileUnknown(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, fence int64, receipt ClientHistoryInvocationReceipt) (*ClientHistoryInvocation, error) {
	if receipt.StageIndex < 0 || receipt.StageIndex > 16 || !clientHistoryInvocationDigest(receipt.ReceiptSHA) {
		return nil, ErrClientHistoryInvocationInvalid
	}
	return s.complete(ctx, scope, key, fence, ClientHistoryInvocationResult{}, &receipt)
}

func (s *ClientHistoryInvocationStore) complete(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey, fence int64, result ClientHistoryInvocationResult, receipt *ClientHistoryInvocationReceipt) (*ClientHistoryInvocation, error) {
	id, scopeID, err := s.identity(scope, key)
	if err != nil {
		return nil, err
	}
	if fence != 1 {
		return nil, ErrClientHistoryInvocationInvalid
	}
	if receipt == nil {
		if err = validateClientHistoryInvocationResult(result); err != nil {
			return nil, err
		}
		if result.State == ClientHistoryInvocationSucceeded && result.OutputSHA == "" {
			return nil, ErrClientHistoryInvocationInvalid
		}
	}
	var row *ClientHistoryInvocation
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock the invocation before reading, independently of current authority.
		if err := tx.Model(&ClientHistoryInvocation{}).Where("id = ? AND scope_key = ? AND fence = ?", id, scopeID, fence).UpdateColumn("fence", gorm.Expr("fence")).Error; err != nil {
			return err
		}
		var err error
		row, err = readClientHistoryInvocation(tx, id, scopeID, key)
		if err != nil {
			return err
		}
		if receipt != nil {
			if row.DispatchedAt <= 0 {
				return ErrClientHistoryInvocationConflict
			}
			result, err = clientHistoryPoolReceiptResult(tx, scope, row, *receipt)
			if err != nil {
				return err
			}
		}
		raw, err := common.Marshal(result)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(raw)
		resultSHA := hex.EncodeToString(sum[:])
		if row.ResultSHA != "" && row.ResultSHA == resultSHA && row.Result == result {
			return nil
		}
		if row.State == ClientHistoryInvocationSucceeded || row.State == ClientHistoryInvocationFailed ||
			row.State == ClientHistoryInvocationUnknown && receipt == nil || receipt != nil && row.State != ClientHistoryInvocationUnknown {
			return ErrClientHistoryInvocationConflict
		}
		if row.State == ClientHistoryInvocationReserved {
			// A proven local preparation failure can close an unsent claim. It may
			// not report usage/output, and never creates a fresh retry claim.
			if result.State != ClientHistoryInvocationFailed || result.UsageKnown || result.OutputSHA != "" || result.ReceiptSHA != "" {
				return ErrClientHistoryInvocationConflict
			}
		} else if row.DispatchedAt <= 0 || !clientHistoryInvocationDigest(row.DeliverySHA) {
			return ErrClientHistoryInvocationConflict
		}
		now := s.now().UnixMilli()
		if now < row.UpdatedAt {
			return ErrClientHistoryInvocationConflict
		}
		previousState, previousSHA := row.State, row.ResultSHA
		row.State, row.Result, row.ResultSHA, row.CompletedAt, row.UpdatedAt = result.State, result, resultSHA, now, now
		write := tx.Model(&ClientHistoryInvocation{}).Where("id = ? AND scope_key = ? AND fence = ? AND state = ? AND result_sha = ?", id, scopeID, fence, previousState, previousSHA).
			Updates(map[string]any{"state": row.State, "result_sha": resultSHA, "completed_at": now, "updated_at": now,
				"result_state": result.State, "result_output_sha": result.OutputSHA, "result_error_code": result.ErrorCode,
				"result_usage_known": result.UsageKnown, "result_input_tokens": result.InputTokens, "result_output_tokens": result.OutputTokens,
				"result_cache_read_tokens": result.CacheReadTokens, "result_cache_write_tokens": result.CacheWriteTokens, "result_reasoning_tokens": result.ReasoningTokens,
				"result_billing_reference": result.BillingReference, "result_receipt_sha": result.ReceiptSHA, "result_usage_sha": result.UsageSHA})
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return ErrClientHistoryInvocationConflict
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

// ReadForPublish checks current authority under the same metadata lock. It
// returns only metadata: even a succeeded row cannot recover a lost result.
// Publishing still requires caller-held bytes with the matching OutputSHA and
// all cycle/content validation; this row is not a durable body cache.
func (s *ClientHistoryInvocationStore) ReadForPublish(ctx context.Context, scope ContextSummaryScope, key ClientHistoryInvocationKey) (*ClientHistoryInvocation, error) {
	id, scopeID, err := s.identity(scope, key)
	if err != nil {
		return nil, err
	}
	var row *ClientHistoryInvocation
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockClientHistoryAuthorization(tx, scope, scopeID, key.Epoch); err != nil {
			return err
		}
		var err error
		row, err = readClientHistoryInvocation(tx, id, scopeID, key)
		return err
	})
	if err != nil {
		return nil, err
	}
	return row, nil
}

func clientHistoryPoolReceiptResult(tx *gorm.DB, scope ContextSummaryScope, row *ClientHistoryInvocation, receipt ClientHistoryInvocationReceipt) (ClientHistoryInvocationResult, error) {
	result := ClientHistoryInvocationResult{}
	var request PoolStageRequest
	if err := tx.Where("request_id = ? AND user_id = ?", row.RequestID, scope.OwnerUserID).Take(&request).Error; err != nil {
		return result, ErrClientHistoryInvocationReceipt
	}
	if request.RequestDigest != row.DeliverySHA || request.CurrentStage != receipt.StageIndex {
		return result, ErrClientHistoryInvocationReceipt
	}
	var stage PoolBillingStage
	if err := tx.Where("request_id = ? AND stage_index = ?", row.RequestID, receipt.StageIndex).Take(&stage).Error; err != nil {
		return result, ErrClientHistoryInvocationReceipt
	}
	if stage.ReceiptDigest != receipt.ReceiptSHA || stage.UsagePending || len(stage.ReceiptJSON) == 0 || len(stage.ReceiptJSON) > 16384 || PoolStageDigest([]byte(stage.ReceiptJSON)) != receipt.ReceiptSHA ||
		stage.BillingReference != PoolStageBillingReference(request.RequestID, request.PlanRevision, receipt.StageIndex) {
		return result, ErrClientHistoryInvocationReceipt
	}
	var claims poolwire.Claims
	if common.DecodeJsonStrict([]byte(stage.ReceiptJSON), &claims) != nil || claims.Kind != "receipt" || claims.RequestID != row.RequestID || claims.RequestDigest != row.DeliverySHA ||
		claims.PlanRevision != request.PlanRevision || claims.StageIndex != stage.StageIndex || claims.Nonce != stage.Nonce || claims.BillingReference != stage.BillingReference ||
		claims.ProviderID != stage.ProviderID || claims.ActualModel != stage.ActualModel || claims.UpstreamModel != stage.UpstreamModel || claims.BillingModel != stage.BillingModel ||
		claims.PriceRevision != stage.PriceRevision || claims.UsageDigest != stage.UsageDigest || claims.OutputCommitted != stage.OutputCommitted {
		return result, ErrClientHistoryInvocationReceipt
	}
	switch claims.Outcome {
	case "success":
		if stage.State != "settled" || request.State != "settled" {
			return result, ErrClientHistoryInvocationReceipt
		}
		result.State = ClientHistoryInvocationSucceeded
	case "failure", "late_failure", "canceled":
		if stage.State != "refunded" && stage.State != "settled" {
			return result, ErrClientHistoryInvocationReceipt
		}
		result.State, result.ErrorCode = ClientHistoryInvocationFailed, "upstream_"+claims.Outcome
	default:
		return result, ErrClientHistoryInvocationReceipt
	}
	result.BillingReference, result.ReceiptSHA, result.UsageSHA = stage.BillingReference, stage.ReceiptDigest, stage.UsageDigest
	if claims.Usage != nil {
		result.UsageKnown = true
		result.InputTokens, result.OutputTokens, result.CacheReadTokens, result.CacheWriteTokens = claims.Usage.Input, claims.Usage.Output, claims.Usage.CacheRead, claims.Usage.CacheWrite
	}
	// Signed pool receipts do not carry output bytes or OutputSHA. Never invent
	// either, or treat fee reconciliation as recovering a publishable result.
	if err := validateClientHistoryInvocationResult(result); err != nil {
		return ClientHistoryInvocationResult{}, err
	}
	return result, nil
}
