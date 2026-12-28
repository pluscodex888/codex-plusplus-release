package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentQuotaCreditPaymentProvider  = "agent_points"
	AgentTaskRedPacketProvider       = "agent_task_red_packet"
	AgentQuotaCreditTypePaid         = "PAID_QUOTA"
	AgentQuotaCreditTypeTaskPacket   = "TASK_RED_PACKET"
	agentQuotaCreditMaximumTextBytes = 255
	agentQuotaCreditBizKeyLength     = 32
	agentTaskPacketMinimumTTLSeconds = 60
)

var (
	ErrAgentQuotaCreditNotFound            = errors.New("agent quota credit not found")
	ErrAgentQuotaCreditAccountNotReady     = errors.New("agent quota credit account is not ready")
	ErrAgentQuotaCreditAccountAmbiguous    = errors.New("agent quota credit account mapping is ambiguous")
	ErrAgentQuotaCreditIdempotencyConflict = errors.New("agent quota credit idempotency conflict")
	ErrAgentQuotaCreditQuotaLimit          = errors.New("agent quota credit would exceed the relay quota limit")
	ErrAgentQuotaCreditIntegrity           = errors.New("agent quota credit receipt integrity check failed")
	ErrAgentQuotaCreditNonceReplay         = errors.New("agent quota credit nonce was already used")
)

// AgentQuotaCreditReceipt is the immutable delivery result for one reward
// order. The unique provider/biz key pair is the idempotency boundary; the
// receipt, TopUp row, and user quota mutation are committed in one transaction.
type AgentQuotaCreditReceipt struct {
	ID              int64  `json:"-" gorm:"primaryKey"`
	ReceiptID       string `json:"receipt_id" gorm:"type:varchar(96);not null;uniqueIndex"`
	PaymentProvider string `json:"payment_provider" gorm:"type:varchar(50);not null;uniqueIndex:ux_agent_quota_credit_provider_biz,priority:1"`
	BizKey          string `json:"biz_key" gorm:"type:char(32);not null;uniqueIndex:ux_agent_quota_credit_provider_biz,priority:2"`
	AccountID       string `json:"account_id" gorm:"type:varchar(64);not null;index"`
	UserID          int    `json:"-" gorm:"not null;index"`
	QuotaAmount     string `json:"quota_amount" gorm:"type:varchar(32);not null"`
	QuotaPerUnit    string `json:"quota_per_unit" gorm:"type:varchar(64);not null"`
	CreditedQuota   int    `json:"credited_quota" gorm:"type:bigint;not null"`
	QuotaAfter      int    `json:"quota_after" gorm:"type:bigint;not null"`
	Description     string `json:"description" gorm:"type:varchar(255);not null"`
	CreditType      string `json:"credit_type" gorm:"type:varchar(32);not null;default:PAID_QUOTA"`
	TTLSeconds      int64  `json:"ttl_seconds" gorm:"not null;default:0"`
	ExpiresAt       int64  `json:"expires_at" gorm:"not null;default:0"`
	GiftCreditID    int    `json:"-" gorm:"not null;default:0;index"`
	TopUpTradeNo    string `json:"-" gorm:"type:varchar(255);not null;uniqueIndex"`
	Granted         bool   `json:"granted" gorm:"not null"`
	CreatedAt       int64  `json:"created_at" gorm:"not null"`
	CompletedAt     int64  `json:"completed_at" gorm:"not null;index"`
}

func (AgentQuotaCreditReceipt) TableName() string { return "agent_quota_credit_receipts" }

// AgentQuotaCreditNonce is a durable, cross-instance replay barrier. Raw
// nonces are never persisted.
type AgentQuotaCreditNonce struct {
	ReplayKey  string `json:"-" gorm:"type:char(64);primaryKey"`
	AppID      string `json:"-" gorm:"type:varchar(64);not null;index"`
	KeyVersion string `json:"-" gorm:"type:varchar(32);not null"`
	NonceHash  string `json:"-" gorm:"type:char(64);not null"`
	UsedAt     int64  `json:"-" gorm:"not null"`
	ExpiresAt  int64  `json:"-" gorm:"not null;index"`
}

func (AgentQuotaCreditNonce) TableName() string { return "agent_quota_credit_nonces" }

type AgentQuotaCreditInput struct {
	AccountID   string
	BizKey      string
	QuotaAmount string
	Description string
	CreditType  string
	TTLSeconds  int64
	CallerIP    string
}

type AgentQuotaCreditResult struct {
	userID          int
	ReceiptID       string
	PaymentProvider string
	BizKey          string
	AccountID       string
	QuotaAmount     string
	QuotaPerUnit    string
	CreditedQuota   int
	QuotaAfter      int
	Description     string
	CreditType      string
	TTLSeconds      int64
	ExpiresAt       int64
	Granted         bool
	CompletedAt     int64
}

// AgentQuotaCreditValidationError carries the stable public error code used by
// the internal API. Validation errors occur before any quota mutation.
type AgentQuotaCreditValidationError struct {
	Code    string
	Message string
}

func (err *AgentQuotaCreditValidationError) Error() string {
	if err == nil {
		return "agent quota credit input is invalid"
	}
	return err.Message
}

func NormalizeAgentQuotaCreditInput(input AgentQuotaCreditInput) (AgentQuotaCreditInput, error) {
	if !validAgentQuotaCreditAccountID(input.AccountID) {
		return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
			Code: "account_id_invalid", Message: "account_id is invalid",
		}
	}
	if !validAgentQuotaCreditBizKey(input.BizKey) {
		return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
			Code: "invalid_biz_key", Message: "biz_key must be 32 lowercase hexadecimal characters",
		}
	}
	quotaAmount, err := canonicalAgentQuotaCreditAmount(input.QuotaAmount)
	if err != nil {
		return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
			Code: "invalid_quota_amount", Message: "quota_amount must be a positive fixed-point number with at most 6 decimals",
		}
	}
	description := input.Description
	if strings.TrimSpace(description) != description || !utf8.ValidString(description) ||
		len(description) > agentQuotaCreditMaximumTextBytes {
		return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
			Code: "invalid_request", Message: "description is invalid",
		}
	}
	for _, character := range description {
		if character < 0x20 || character == 0x7f {
			return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
				Code: "invalid_request", Message: "description contains control characters",
			}
		}
	}
	input.QuotaAmount = quotaAmount
	input.Description = description
	input.CreditType = strings.TrimSpace(input.CreditType)
	if input.CreditType == "" {
		input.CreditType = AgentQuotaCreditTypePaid
	}
	switch input.CreditType {
	case AgentQuotaCreditTypePaid:
		if input.TTLSeconds != 0 {
			return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
				Code: "invalid_request", Message: "paid quota must not define ttl_seconds",
			}
		}
	case AgentQuotaCreditTypeTaskPacket:
		if input.TTLSeconds < agentTaskPacketMinimumTTLSeconds ||
			input.TTLSeconds > QuotaRedPacketMaximumTTLSecond {
			return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
				Code: "invalid_request", Message: "task red packet ttl_seconds is outside the allowed range",
			}
		}
	default:
		return AgentQuotaCreditInput{}, &AgentQuotaCreditValidationError{
			Code: "invalid_request", Message: "credit_type is invalid",
		}
	}
	input.CallerIP = strings.TrimSpace(input.CallerIP)
	return input, nil
}

// CreditAgentQuota increases only the Relay user quota. It deliberately does
// not create an authoritative payment reconciliation or payment-event outbox.
func CreditAgentQuota(input AgentQuotaCreditInput) (*AgentQuotaCreditResult, error) {
	input, err := NormalizeAgentQuotaCreditInput(input)
	if err != nil {
		return nil, err
	}
	if DB == nil {
		return nil, errors.New("agent quota credit database is unavailable")
	}

	var result *AgentQuotaCreditResult
	var credited bool
	var creditedUserID int
	paymentProvider := AgentQuotaCreditPaymentProvider
	if input.CreditType == AgentQuotaCreditTypeTaskPacket {
		paymentProvider = AgentTaskRedPacketProvider
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing AgentQuotaCreditReceipt
		lookup := tx.Where("payment_provider = ? AND biz_key = ?", paymentProvider, input.BizKey).First(&existing)
		if lookup.Error == nil {
			if err := validateAgentQuotaCreditReceiptTx(tx, &existing, input); err != nil {
				return err
			}
			result = agentQuotaCreditResult(&existing)
			return nil
		}
		if !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			return lookup.Error
		}

		user, err := resolveAgentQuotaCreditUserTx(tx, input.AccountID)
		if err != nil {
			return err
		}
		quotaPerUnitValue := common.QuotaPerUnit
		if quotaPerUnitValue <= 0 || math.IsNaN(quotaPerUnitValue) || math.IsInf(quotaPerUnitValue, 0) {
			return errors.New("relay QuotaPerUnit must be a finite positive number")
		}
		quotaPerUnit := decimal.NewFromFloat(quotaPerUnitValue)
		amount, err := decimal.NewFromString(input.QuotaAmount)
		if err != nil {
			return err
		}
		internalQuota := amount.Mul(quotaPerUnit)
		if !internalQuota.IsPositive() || !internalQuota.Equal(internalQuota.Truncate(0)) ||
			internalQuota.GreaterThan(decimal.NewFromInt(int64(math.MaxInt))) {
			return &AgentQuotaCreditValidationError{
				Code: "invalid_quota_amount", Message: "quota_amount cannot be represented as a safe Relay quota integer",
			}
		}
		creditedQuota := int(internalQuota.IntPart())
		if creditedQuota <= 0 {
			return &AgentQuotaCreditValidationError{
				Code: "invalid_quota_amount", Message: "quota_amount cannot be represented as a safe Relay quota integer",
			}
		}

		now := GetDBTimestampTx(tx)
		receiptDigest := sha256.Sum256([]byte(paymentProvider + "\n" + input.BizKey))
		topUpTradeNo := paymentProvider + ":" + input.BizKey
		receipt := &AgentQuotaCreditReceipt{
			ReceiptID:       "agent-quota-" + hex.EncodeToString(receiptDigest[:]),
			PaymentProvider: paymentProvider,
			BizKey:          input.BizKey,
			AccountID:       input.AccountID,
			UserID:          user.Id,
			QuotaAmount:     input.QuotaAmount,
			QuotaPerUnit:    quotaPerUnit.String(),
			CreditedQuota:   creditedQuota,
			Description:     input.Description,
			CreditType:      input.CreditType,
			TTLSeconds:      input.TTLSeconds,
			TopUpTradeNo:    topUpTradeNo,
			CreatedAt:       now,
			CompletedAt:     now,
		}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(receipt)
		if insert.Error != nil {
			return insert.Error
		}
		var persisted AgentQuotaCreditReceipt
		if err := tx.Where("payment_provider = ? AND biz_key = ?", paymentProvider, input.BizKey).First(&persisted).Error; err != nil {
			return err
		}
		if persisted.Granted {
			if err := validateAgentQuotaCreditReceiptTx(tx, &persisted, input); err != nil {
				return err
			}
			result = agentQuotaCreditResult(&persisted)
			return nil
		}
		if persisted.ID != receipt.ID || persisted.ReceiptID != receipt.ReceiptID ||
			persisted.AccountID != input.AccountID || persisted.QuotaAmount != input.QuotaAmount ||
			persisted.Description != input.Description || persisted.CreditType != input.CreditType ||
			persisted.TTLSeconds != input.TTLSeconds {
			return ErrAgentQuotaCreditIntegrity
		}
		receipt = &persisted

		if input.CreditType == AgentQuotaCreditTypeTaskPacket {
			gift, giftErr := creditGiftQuotaAtTx(
				tx, user.Id, creditedQuota, AgentTaskRedPacketProvider, input.BizKey,
				now+input.TTLSeconds, now,
			)
			if giftErr != nil {
				if strings.Contains(strings.ToLower(giftErr.Error()), "exceeds limit") {
					return ErrAgentQuotaCreditQuotaLimit
				}
				return giftErr
			}
			receipt.GiftCreditID = gift.Id
			receipt.ExpiresAt = gift.ExpiresAt
		} else {
			var collidingTopUp TopUp
			topUpLookup := tx.Where("trade_no = ?", topUpTradeNo).First(&collidingTopUp)
			if topUpLookup.Error == nil {
				return ErrAgentQuotaCreditIdempotencyConflict
			}
			if !errors.Is(topUpLookup.Error, gorm.ErrRecordNotFound) {
				return topUpLookup.Error
			}
			topUp := &TopUp{
				UserId:                  user.Id,
				Amount:                  int64(creditedQuota),
				Money:                   0,
				TradeNo:                 topUpTradeNo,
				PaymentMethod:           AgentQuotaCreditPaymentProvider,
				PaymentProvider:         AgentQuotaCreditPaymentProvider,
				CreateTime:              now,
				CompleteTime:            now,
				Status:                  common.TopUpStatusSuccess,
				AgentCommissionEligible: false,
			}
			if err := tx.Create(topUp).Error; err != nil {
				return err
			}

			if err := CreditPaidQuotaTx(tx, user.Id, creditedQuota, AgentQuotaCreditPaymentProvider, input.BizKey); err != nil {
				if strings.Contains(err.Error(), "exceeds limit") {
					return ErrAgentQuotaCreditQuotaLimit
				}
				return err
			}
		}
		var quotaAfter int
		if err := tx.Model(&User{}).Select("quota").Where("id = ?", user.Id).Scan(&quotaAfter).Error; err != nil {
			return err
		}
		receipt.QuotaAfter = quotaAfter
		receipt.Granted = true
		if err := tx.Model(receipt).Updates(map[string]any{
			"quota_after":    quotaAfter,
			"gift_credit_id": receipt.GiftCreditID,
			"expires_at":     receipt.ExpiresAt,
			"granted":        true,
		}).Error; err != nil {
			return err
		}
		credited = true
		creditedUserID = user.Id
		result = agentQuotaCreditResult(receipt)
		return nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, ErrAgentQuotaCreditIntegrity
	}
	if credited {
		refreshUserQuotaCache(creditedUserID)
		content := input.Description
		if content == "" {
			content = fmt.Sprintf("Agent points quota credit %s", logger.LogQuota(result.CreditedQuota))
		}
		RecordTopupLog(creditedUserID, content, input.CallerIP, AgentQuotaCreditPaymentProvider, AgentQuotaCreditPaymentProvider)
	} else if err := invalidateUserCache(result.userID); err != nil {
		common.SysLog("failed to invalidate replayed agent quota credit cache: " + err.Error())
	}
	return result, nil
}

func GetAgentQuotaCredit(bizKey string) (*AgentQuotaCreditResult, error) {
	if !validAgentQuotaCreditBizKey(bizKey) {
		return nil, &AgentQuotaCreditValidationError{
			Code: "invalid_biz_key", Message: "biz_key must be 32 lowercase hexadecimal characters",
		}
	}
	if DB == nil {
		return nil, errors.New("agent quota credit database is unavailable")
	}
	var receipts []AgentQuotaCreditReceipt
	if err := DB.Where("biz_key = ?", bizKey).Limit(2).Find(&receipts).Error; err != nil {
		return nil, err
	}
	if len(receipts) == 0 {
		return nil, ErrAgentQuotaCreditNotFound
	}
	if len(receipts) != 1 {
		return nil, ErrAgentQuotaCreditIntegrity
	}
	receipt := receipts[0]
	if receipt.ID == 0 {
		return nil, ErrAgentQuotaCreditIntegrity
	}
	if err := validateAgentQuotaCreditLedgerTx(DB, &receipt); err != nil {
		return nil, err
	}
	if err := invalidateUserCache(receipt.UserID); err != nil {
		common.SysLog("failed to invalidate recovered agent quota credit cache: " + err.Error())
	}
	return agentQuotaCreditResult(&receipt), nil
}

func ConsumeAgentQuotaCreditNonce(appID, keyVersion, nonce string, now time.Time, retention time.Duration) error {
	if DB == nil || strings.TrimSpace(appID) == "" || strings.TrimSpace(keyVersion) == "" ||
		len(nonce) != 48 || retention < time.Minute {
		return errors.New("agent quota credit nonce input is invalid")
	}
	now = now.UTC()
	_ = DB.Where("expires_at <= ?", now.Unix()).Delete(&AgentQuotaCreditNonce{}).Error
	nonceHash := sha256.Sum256([]byte(nonce))
	replayHash := sha256.Sum256([]byte(strings.Join([]string{appID, keyVersion, nonce}, "\n")))
	row := &AgentQuotaCreditNonce{
		ReplayKey:  hex.EncodeToString(replayHash[:]),
		AppID:      appID,
		KeyVersion: keyVersion,
		NonceHash:  hex.EncodeToString(nonceHash[:]),
		UsedAt:     now.Unix(),
		ExpiresAt:  now.Add(retention).Unix(),
	}
	if err := DB.Create(row).Error; err != nil {
		if isAnswerProvisionDuplicate(err) {
			return ErrAgentQuotaCreditNonceReplay
		}
		return err
	}
	return nil
}

func validateAgentQuotaCreditReceiptTx(tx *gorm.DB, receipt *AgentQuotaCreditReceipt, input AgentQuotaCreditInput) error {
	expectedProvider := AgentQuotaCreditPaymentProvider
	if input.CreditType == AgentQuotaCreditTypeTaskPacket {
		expectedProvider = AgentTaskRedPacketProvider
	}
	if receipt == nil || receipt.PaymentProvider != expectedProvider ||
		receipt.BizKey != input.BizKey || receipt.AccountID != input.AccountID ||
		receipt.QuotaAmount != input.QuotaAmount || receipt.Description != input.Description ||
		receipt.CreditType != input.CreditType || receipt.TTLSeconds != input.TTLSeconds {
		return ErrAgentQuotaCreditIdempotencyConflict
	}
	return validateAgentQuotaCreditLedgerTx(tx, receipt)
}

func validateAgentQuotaCreditLedgerTx(tx *gorm.DB, receipt *AgentQuotaCreditReceipt) error {
	if tx == nil || receipt == nil || !receipt.Granted || receipt.CreditedQuota <= 0 ||
		(receipt.PaymentProvider != AgentQuotaCreditPaymentProvider && receipt.PaymentProvider != AgentTaskRedPacketProvider) ||
		!validAgentQuotaCreditBizKey(receipt.BizKey) || !validAgentQuotaCreditAccountID(receipt.AccountID) ||
		receipt.TopUpTradeNo != receipt.PaymentProvider+":"+receipt.BizKey ||
		receipt.CreatedAt <= 0 || receipt.CompletedAt != receipt.CreatedAt {
		return ErrAgentQuotaCreditIntegrity
	}
	receiptDigest := sha256.Sum256([]byte(receipt.PaymentProvider + "\n" + receipt.BizKey))
	if receipt.ReceiptID != "agent-quota-"+hex.EncodeToString(receiptDigest[:]) {
		return ErrAgentQuotaCreditIntegrity
	}
	canonicalAmount, err := canonicalAgentQuotaCreditAmount(receipt.QuotaAmount)
	if err != nil || canonicalAmount != receipt.QuotaAmount {
		return ErrAgentQuotaCreditIntegrity
	}
	amount, amountErr := decimal.NewFromString(receipt.QuotaAmount)
	quotaPerUnit, unitErr := decimal.NewFromString(receipt.QuotaPerUnit)
	if amountErr != nil || unitErr != nil || !quotaPerUnit.IsPositive() ||
		!amount.Mul(quotaPerUnit).Equal(decimal.NewFromInt(int64(receipt.CreditedQuota))) {
		return ErrAgentQuotaCreditIntegrity
	}
	switch receipt.CreditType {
	case AgentQuotaCreditTypePaid:
		if receipt.PaymentProvider != AgentQuotaCreditPaymentProvider || receipt.TTLSeconds != 0 ||
			receipt.ExpiresAt != 0 || receipt.GiftCreditID != 0 {
			return ErrAgentQuotaCreditIntegrity
		}
		var topUp TopUp
		if err := tx.Where("trade_no = ?", receipt.TopUpTradeNo).First(&topUp).Error; err != nil {
			return ErrAgentQuotaCreditIntegrity
		}
		if topUp.UserId != receipt.UserID || topUp.Amount != int64(receipt.CreditedQuota) ||
			topUp.PaymentProvider != AgentQuotaCreditPaymentProvider ||
			topUp.PaymentMethod != AgentQuotaCreditPaymentProvider ||
			topUp.Status != common.TopUpStatusSuccess || topUp.AgentCommissionEligible ||
			topUp.CreateTime != receipt.CreatedAt || topUp.CompleteTime != receipt.CompletedAt ||
			topUp.Money != 0 || topUp.PaymentEventID != "" || topUp.PaidAmount != nil ||
			topUp.PaidCurrency != "" || topUp.NormalizedUAmount != nil || topUp.PaymentFxRate != nil ||
			topUp.PaymentPaidAt != "" {
			return ErrAgentQuotaCreditIntegrity
		}
	case AgentQuotaCreditTypeTaskPacket:
		if receipt.PaymentProvider != AgentTaskRedPacketProvider ||
			receipt.TTLSeconds < agentTaskPacketMinimumTTLSeconds ||
			receipt.TTLSeconds > QuotaRedPacketMaximumTTLSecond || receipt.GiftCreditID <= 0 ||
			receipt.ExpiresAt != receipt.CreatedAt+receipt.TTLSeconds {
			return ErrAgentQuotaCreditIntegrity
		}
		var gift GiftCredit
		if err := tx.First(&gift, "id = ?", receipt.GiftCreditID).Error; err != nil {
			return ErrAgentQuotaCreditIntegrity
		}
		if gift.UserId != receipt.UserID || gift.SourceType != AgentTaskRedPacketProvider ||
			gift.SourceKey != receipt.BizKey || gift.OriginalQuota != receipt.CreditedQuota ||
			gift.CreatedAt != receipt.CreatedAt || gift.ExpiresAt != receipt.ExpiresAt {
			return ErrAgentQuotaCreditIntegrity
		}
	default:
		return ErrAgentQuotaCreditIntegrity
	}
	return nil
}

func resolveAgentQuotaCreditUserTx(tx *gorm.DB, accountID string) (*User, error) {
	if tx == nil {
		return nil, errors.New("agent quota credit database is unavailable")
	}
	candidates := make(map[int]User)
	var externalMatches []User
	if err := tx.Select("id", "identity_provider", "external_user_id").Where("external_user_id = ?", accountID).Find(&externalMatches).Error; err != nil {
		return nil, err
	}
	for _, user := range externalMatches {
		if user.IdentityProvider == nil || user.ExternalUserID == nil ||
			!strings.EqualFold(strings.TrimSpace(*user.IdentityProvider), answerIdentityProvider) ||
			strings.TrimSpace(*user.ExternalUserID) != accountID {
			continue
		}
		if canonicalAgentQuotaCreditAccount(&user) == accountID {
			candidates[user.Id] = user
		}
	}

	if strings.HasPrefix(accountID, "relay-user-") {
		rawID := strings.TrimPrefix(accountID, "relay-user-")
		userID, err := strconv.Atoi(rawID)
		if err == nil && userID > 0 && strconv.Itoa(userID) == rawID {
			var local User
			if err := tx.Select("id", "identity_provider", "external_user_id").Where("id = ?", userID).First(&local).Error; err == nil {
				if canonicalAgentQuotaCreditAccount(&local) == accountID {
					candidates[local.Id] = local
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
	}

	if len(candidates) == 0 {
		return nil, ErrAgentQuotaCreditAccountNotReady
	}
	if len(candidates) != 1 {
		return nil, ErrAgentQuotaCreditAccountAmbiguous
	}
	for _, user := range candidates {
		copy := user
		return &copy, nil
	}
	return nil, ErrAgentQuotaCreditAccountNotReady
}

func canonicalAgentQuotaCreditAccount(user *User) string {
	if user == nil || user.Id <= 0 {
		return ""
	}
	if user.IdentityProvider != nil && user.ExternalUserID != nil &&
		strings.EqualFold(strings.TrimSpace(*user.IdentityProvider), answerIdentityProvider) {
		if externalID := strings.TrimSpace(*user.ExternalUserID); externalID != "" {
			return externalID
		}
	}
	return "relay-user-" + strconv.Itoa(user.Id)
}

func canonicalAgentQuotaCreditAmount(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) != raw || len(raw) > 25 {
		return "", errors.New("quota amount is invalid")
	}
	dot := -1
	for index, character := range raw {
		switch {
		case character == '.' && dot < 0:
			dot = index
		case character >= '0' && character <= '9':
		default:
			return "", errors.New("quota amount is invalid")
		}
	}
	integerDigits := len(raw)
	if dot >= 0 {
		integerDigits = dot
		if dot == 0 || dot == len(raw)-1 || len(raw)-dot-1 > 6 {
			return "", errors.New("quota amount is invalid")
		}
	}
	if integerDigits == 0 || integerDigits > 18 {
		return "", errors.New("quota amount is invalid")
	}
	amount, err := decimal.NewFromString(raw)
	if err != nil || !amount.IsPositive() {
		return "", errors.New("quota amount is invalid")
	}
	return amount.StringFixed(6), nil
}

func validAgentQuotaCreditBizKey(value string) bool {
	if len(value) != agentQuotaCreditBizKeyLength {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}

func validAgentQuotaCreditAccountID(value string) bool {
	if len(value) < 1 || len(value) > 64 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || character == '.' || character == '_' ||
			character == '-' || character == ':' || character == '@' {
			continue
		}
		return false
	}
	return true
}

func agentQuotaCreditResult(receipt *AgentQuotaCreditReceipt) *AgentQuotaCreditResult {
	if receipt == nil {
		return nil
	}
	return &AgentQuotaCreditResult{
		userID:          receipt.UserID,
		ReceiptID:       receipt.ReceiptID,
		PaymentProvider: receipt.PaymentProvider,
		BizKey:          receipt.BizKey,
		AccountID:       receipt.AccountID,
		QuotaAmount:     receipt.QuotaAmount,
		QuotaPerUnit:    receipt.QuotaPerUnit,
		CreditedQuota:   receipt.CreditedQuota,
		QuotaAfter:      receipt.QuotaAfter,
		Description:     receipt.Description,
		CreditType:      receipt.CreditType,
		TTLSeconds:      receipt.TTLSeconds,
		ExpiresAt:       receipt.ExpiresAt,
		Granted:         receipt.Granted,
		CompletedAt:     receipt.CompletedAt,
	}
}
