package model

import (
	"encoding/hex"
	"errors"
	"strings"

	"gorm.io/gorm"
)

const (
	EpayReconciliationStatusQuerying           = "querying"
	EpayReconciliationStatusPaid               = "paid"
	EpayReconciliationStatusNotPaid            = "not_paid"
	EpayReconciliationStatusAlreadyCompleted   = "already_completed"
	EpayReconciliationStatusQueryWindowExpired = "query_window_expired"
	EpayReconciliationStatusOrderMismatch      = "order_mismatch"
	EpayReconciliationStatusTransportError     = "transport_error"
	EpayReconciliationStatusProviderHTTPError  = "provider_http_error"
	EpayReconciliationStatusProtocolError      = "protocol_error"
	EpayReconciliationStatusInvariantError     = "invariant_error"
)

// EpayOrderReconciliation is the durable, redacted record of one administrator
// order-query attempt. It deliberately excludes credentials, signatures,
// configured URLs and raw provider bodies.
type EpayOrderReconciliation struct {
	ID                         int64  `json:"-" gorm:"primaryKey;autoIncrement"`
	ReconciliationID           string `json:"reconciliation_id" gorm:"type:varchar(64);not null;uniqueIndex"`
	TradeNo                    string `json:"trade_no" gorm:"type:varchar(128);not null;index"`
	AdminUserID                int    `json:"-" gorm:"not null;index"`
	ResultStatus               string `json:"result_status" gorm:"type:varchar(32);not null;index"`
	ProviderStatus             int    `json:"provider_status" gorm:"not null"`
	OrderStatus                string `json:"order_status" gorm:"type:varchar(16);not null"`
	Credited                   bool   `json:"credited" gorm:"not null"`
	AlreadyCompleted           bool   `json:"already_completed" gorm:"not null"`
	ProviderTradeNo            string `json:"provider_trade_no,omitempty" gorm:"type:varchar(128);not null"`
	PaidAmount                 string `json:"paid_amount,omitempty" gorm:"type:varchar(32);not null"`
	ProviderMessage            string `json:"provider_message" gorm:"type:varchar(255);not null"`
	ProviderAddTime            string `json:"provider_add_time,omitempty" gorm:"type:varchar(40);not null"`
	ProviderPaidAt             string `json:"provider_paid_at,omitempty" gorm:"type:varchar(40);not null"`
	RequestDigest              string `json:"-" gorm:"type:char(64);not null;default:'';index"`
	ResponseDigest             string `json:"-" gorm:"type:char(64);not null;default:'';index"`
	ProviderRequestFingerprint string `json:"-" gorm:"type:char(64);not null;default:'';index"`
	FailureReasonCode          string `json:"-" gorm:"type:varchar(64);not null;default:'';index"`
	QueriedAt                  string `json:"queried_at" gorm:"type:varchar(40);not null;index"`
	CreatedAt                  int64  `json:"-" gorm:"not null;index"`
	UpdatedAt                  int64  `json:"-" gorm:"not null"`
}

func (EpayOrderReconciliation) TableName() string {
	return "epay_order_reconciliations"
}

type EpayOrderReconciliationResult struct {
	ResultStatus               string
	ProviderStatus             int
	OrderStatus                string
	Credited                   bool
	AlreadyCompleted           bool
	ProviderTradeNo            string
	PaidAmount                 string
	ProviderMessage            string
	ProviderAddTime            string
	ProviderPaidAt             string
	RequestDigest              string
	ResponseDigest             string
	ProviderRequestFingerprint string
	FailureReasonCode          string
	UpdatedAt                  int64
}

func CreateEpayOrderReconciliation(row *EpayOrderReconciliation) error {
	if row == nil || strings.TrimSpace(row.ReconciliationID) == "" ||
		strings.TrimSpace(row.TradeNo) == "" || row.AdminUserID <= 0 ||
		row.ResultStatus != EpayReconciliationStatusQuerying || row.CreatedAt <= 0 ||
		row.UpdatedAt != row.CreatedAt || strings.TrimSpace(row.QueriedAt) == "" {
		return errors.New("epay reconciliation attempt is invalid")
	}
	return DB.Create(row).Error
}

func SetEpayOrderReconciliationRequest(reconciliationID, requestDigest, providerRequestFingerprint string) error {
	reconciliationID = strings.TrimSpace(reconciliationID)
	if reconciliationID == "" || !validEpayReconciliationDigest(requestDigest) ||
		!validEpayReconciliationDigest(providerRequestFingerprint) {
		return errors.New("epay reconciliation request audit is invalid")
	}
	updated := DB.Model(&EpayOrderReconciliation{}).
		Where("reconciliation_id = ? AND result_status = ? AND request_digest = '' AND provider_request_fingerprint = ''",
			reconciliationID, EpayReconciliationStatusQuerying).
		Updates(map[string]any{
			"request_digest":               requestDigest,
			"provider_request_fingerprint": providerRequestFingerprint,
		})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return errors.New("epay reconciliation request audit is no longer pending")
	}
	return nil
}

func CompleteEpayOrderReconciliation(reconciliationID string, result EpayOrderReconciliationResult) error {
	return completeEpayOrderReconciliationTx(DB, reconciliationID, result)
}

func completeEpayOrderReconciliationTx(tx *gorm.DB, reconciliationID string, result EpayOrderReconciliationResult) error {
	if tx == nil {
		return errors.New("epay reconciliation transaction is required")
	}
	reconciliationID = strings.TrimSpace(reconciliationID)
	if reconciliationID == "" || result.ResultStatus == "" ||
		!validTerminalEpayReconciliationStatus(result.ResultStatus) || result.UpdatedAt <= 0 {
		return errors.New("epay reconciliation result is invalid")
	}
	for _, digest := range []string{result.RequestDigest, result.ResponseDigest, result.ProviderRequestFingerprint} {
		if digest != "" && !validEpayReconciliationDigest(digest) {
			return errors.New("epay reconciliation digest is invalid")
		}
	}
	if !validEpayReconciliationFailureReason(result.ResultStatus, result.FailureReasonCode) {
		return errors.New("epay reconciliation failure reason is invalid")
	}
	query := tx.Model(&EpayOrderReconciliation{}).
		Where("reconciliation_id = ? AND result_status = ?", reconciliationID, EpayReconciliationStatusQuerying)
	if result.RequestDigest != "" || result.ProviderRequestFingerprint != "" {
		if !validEpayReconciliationDigest(result.RequestDigest) ||
			!validEpayReconciliationDigest(result.ProviderRequestFingerprint) {
			return errors.New("epay reconciliation request evidence is invalid")
		}
		query = query.Where("request_digest = ? AND provider_request_fingerprint = ?",
			result.RequestDigest, result.ProviderRequestFingerprint)
	} else {
		query = query.Where("request_digest = '' AND provider_request_fingerprint = ''")
	}
	updated := query.Updates(map[string]any{
		"result_status":                result.ResultStatus,
		"provider_status":              result.ProviderStatus,
		"order_status":                 result.OrderStatus,
		"credited":                     result.Credited,
		"already_completed":            result.AlreadyCompleted,
		"provider_trade_no":            result.ProviderTradeNo,
		"paid_amount":                  result.PaidAmount,
		"provider_message":             result.ProviderMessage,
		"provider_add_time":            result.ProviderAddTime,
		"provider_paid_at":             result.ProviderPaidAt,
		"request_digest":               result.RequestDigest,
		"response_digest":              result.ResponseDigest,
		"provider_request_fingerprint": result.ProviderRequestFingerprint,
		"failure_reason_code":          result.FailureReasonCode,
		"updated_at":                   result.UpdatedAt,
	})
	if updated.Error != nil {
		return updated.Error
	}
	if updated.RowsAffected != 1 {
		return errors.New("epay reconciliation attempt is no longer pending")
	}
	return nil
}

func validTerminalEpayReconciliationStatus(value string) bool {
	switch value {
	case EpayReconciliationStatusPaid, EpayReconciliationStatusNotPaid,
		EpayReconciliationStatusAlreadyCompleted, EpayReconciliationStatusQueryWindowExpired,
		EpayReconciliationStatusOrderMismatch, EpayReconciliationStatusTransportError,
		EpayReconciliationStatusProviderHTTPError, EpayReconciliationStatusProtocolError,
		EpayReconciliationStatusInvariantError:
		return true
	default:
		return false
	}
}

func validEpayReconciliationFailureReason(resultStatus, value string) bool {
	if resultStatus == EpayReconciliationStatusPaid || resultStatus == EpayReconciliationStatusAlreadyCompleted {
		return value == ""
	}
	if value == "" || len(value) > 64 || value[0] < 'a' || value[0] > 'z' {
		return false
	}
	for index := 1; index < len(value); index++ {
		character := value[index]
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '_' {
			return false
		}
	}
	return true
}

func validEpayReconciliationDigest(value string) bool {
	if len(value) != 64 || value != strings.ToLower(value) {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == 32
}

func GetEpayOrderReconciliation(reconciliationID string) (*EpayOrderReconciliation, error) {
	var row EpayOrderReconciliation
	if err := DB.Where("reconciliation_id = ?", strings.TrimSpace(reconciliationID)).First(&row).Error; err != nil {
		return nil, err
	}
	return &row, nil
}

func LatestEpayOrderReconciliations(tradeNos []string) (map[string]EpayOrderReconciliation, error) {
	result := make(map[string]EpayOrderReconciliation)
	if len(tradeNos) == 0 {
		return result, nil
	}
	latestIDs := DB.Model(&EpayOrderReconciliation{}).
		Select("MAX(id)").
		Where("trade_no IN ?", tradeNos).
		Group("trade_no")
	var rows []EpayOrderReconciliation
	if err := DB.Where("id IN (?)", latestIDs).Find(&rows).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, nil
		}
		return nil, err
	}
	for _, row := range rows {
		result[row.TradeNo] = row
	}
	return result, nil
}
