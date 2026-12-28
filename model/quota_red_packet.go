package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	QuotaRedPacketSourceType       = "answer_quota_red_packet"
	QuotaBucketAllocationPolicyV1  = "quota-bucket-v1"
	QuotaRedPacketMaximumTTLSecond = 30 * 24 * 60 * 60
	QuotaRedPacketConversionV2     = "new-api-cny-usd-quota-ceil-v2"
)

var (
	ErrQuotaRedPacketInvalid             = errors.New("invalid quota red packet credit")
	ErrQuotaRedPacketIdempotencyConflict = errors.New("quota red packet idempotency conflict")
)

type AnswerQuotaRedPacketCreditInput struct {
	ExternalUserID string
	RelayUserID    int
	SourceKey      string
	Quota          int
	TTLSeconds     int64
}

type AnswerQuotaRedPacketBalance struct {
	ExternalUserID          string  `json:"external_user_id"`
	UserID                  int     `json:"user_id"`
	Found                   bool    `json:"found"`
	Quota                   int     `json:"quota"`
	QuotaPerUnit            float64 `json:"quota_per_unit"`
	ConversionVersion       string  `json:"conversion_version"`
	QuotaPerUnitSnapshot    string  `json:"quota_per_unit_snapshot"`
	USDExchangeRateSnapshot string  `json:"usd_exchange_rate_snapshot"`
	UpdatedAt               int64   `json:"updated_at"`
}

type answerQuotaRedPacketConversion struct {
	Version                 string
	QuotaPerUnit            float64
	QuotaPerUnitSnapshot    string
	USDExchangeRateSnapshot string
}

type AnswerQuotaRedPacketLedger struct {
	SourceType              string `json:"source_type"`
	SourceKey               string `json:"source_key"`
	TransactionID           string `json:"transaction_id"`
	UserID                  int    `json:"user_id"`
	ExternalUserID          string `json:"external_user_id"`
	InitialQuota            int    `json:"initial_quota"`
	GrossDebitQuota         int    `json:"gross_debit_quota"`
	RefundedQuota           int    `json:"refunded_quota"`
	NetUsedQuota            int    `json:"net_used_quota"`
	RemainingQuota          int    `json:"remaining_quota"`
	ExpiredUnusedQuota      int    `json:"expired_unused_quota"`
	CreditedAt              int64  `json:"credited_at"`
	ExpiresAt               int64  `json:"expires_at"`
	Status                  string `json:"status"`
	Revision                int64  `json:"revision"`
	AllocationPolicyVersion string `json:"allocation_policy_version"`
}

func GetAnswerQuotaRedPacketBalances(externalUserIDs []string) ([]AnswerQuotaRedPacketBalance, error) {
	now := common.GetTimestamp()
	conversion, err := answerQuotaRedPacketConversionSnapshot()
	if err != nil {
		return nil, err
	}
	normalized := make([]string, 0, len(externalUserIDs))
	seen := make(map[string]struct{}, len(externalUserIDs))
	for _, raw := range externalUserIDs {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	result := make([]AnswerQuotaRedPacketBalance, 0, len(normalized))
	if len(normalized) == 0 {
		return result, nil
	}
	users := make([]User, 0, len(normalized))
	if err := DB.Where("identity_provider = ? AND external_user_id IN ?", answerIdentityProvider, normalized).
		Find(&users).Error; err != nil {
		return nil, err
	}
	byExternalID := make(map[string]User, len(users))
	for index := range users {
		if users[index].ExternalUserID != nil {
			byExternalID[*users[index].ExternalUserID] = users[index]
		}
	}
	for _, externalID := range normalized {
		item := AnswerQuotaRedPacketBalance{
			ExternalUserID: externalID, QuotaPerUnit: conversion.QuotaPerUnit,
			ConversionVersion:       conversion.Version,
			QuotaPerUnitSnapshot:    conversion.QuotaPerUnitSnapshot,
			USDExchangeRateSnapshot: conversion.USDExchangeRateSnapshot,
			UpdatedAt:               now,
		}
		if user, exists := byExternalID[externalID]; exists {
			item.Found = true
			item.UserID = user.Id
			item.Quota = user.Quota
		}
		result = append(result, item)
	}
	return result, nil
}

func answerQuotaRedPacketConversionSnapshot() (answerQuotaRedPacketConversion, error) {
	common.OptionMapRWMutex.RLock()
	quotaPerUnitRaw, quotaPerUnitFound := common.OptionMap["QuotaPerUnit"]
	usdExchangeRateRaw, usdExchangeRateFound := common.OptionMap["USDExchangeRate"]
	quotaPerUnit := common.QuotaPerUnit
	usdExchangeRate := operation_setting.USDExchangeRate
	common.OptionMapRWMutex.RUnlock()

	invalid := func() (answerQuotaRedPacketConversion, error) {
		return answerQuotaRedPacketConversion{},
			fmt.Errorf("quota red packet conversion settings are invalid")
	}
	if !quotaPerUnitFound || !usdExchangeRateFound ||
		quotaPerUnit <= 0 || math.IsNaN(quotaPerUnit) || math.IsInf(quotaPerUnit, 0) ||
		usdExchangeRate <= 0 || math.IsNaN(usdExchangeRate) || math.IsInf(usdExchangeRate, 0) {
		return invalid()
	}
	quotaPerUnitDecimal, err := parseFinancialDecimal(quotaPerUnitRaw, 8)
	if err != nil || !quotaPerUnitDecimal.IsPositive() {
		return invalid()
	}
	usdExchangeRateDecimal, err := parseFinancialDecimal(usdExchangeRateRaw, 8)
	if err != nil || !usdExchangeRateDecimal.IsPositive() {
		return invalid()
	}
	parsedQuotaPerUnit, err := strconv.ParseFloat(strings.TrimSpace(quotaPerUnitRaw), 64)
	if err != nil || parsedQuotaPerUnit != quotaPerUnit {
		return invalid()
	}
	parsedUSDExchangeRate, err := strconv.ParseFloat(strings.TrimSpace(usdExchangeRateRaw), 64)
	if err != nil || parsedUSDExchangeRate != usdExchangeRate {
		return invalid()
	}
	return answerQuotaRedPacketConversion{
		Version:                 QuotaRedPacketConversionV2,
		QuotaPerUnit:            quotaPerUnit,
		QuotaPerUnitSnapshot:    quotaPerUnitDecimal.String(),
		USDExchangeRateSnapshot: usdExchangeRateDecimal.String(),
	}, nil
}

func CreditAnswerQuotaRedPacket(input AnswerQuotaRedPacketCreditInput) (*AnswerQuotaRedPacketLedger, error) {
	input.ExternalUserID = strings.TrimSpace(input.ExternalUserID)
	input.SourceKey = strings.TrimSpace(input.SourceKey)
	if input.ExternalUserID == "" || input.SourceKey == "" || input.RelayUserID <= 0 ||
		input.Quota <= 0 || input.TTLSeconds <= 0 ||
		input.TTLSeconds > QuotaRedPacketMaximumTTLSecond {
		return nil, ErrQuotaRedPacketInvalid
	}
	var user User
	var bucketID int
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND identity_provider = ? AND external_user_id = ?",
				input.RelayUserID, answerIdentityProvider, input.ExternalUserID).
			First(&user).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrQuotaRedPacketIdempotencyConflict
			}
			return err
		}
		existing := &GiftCredit{}
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("source_type = ? AND source_key = ?", QuotaRedPacketSourceType, input.SourceKey).
			First(existing).Error
		if err == nil {
			if existing.UserId != user.Id || existing.OriginalQuota != input.Quota ||
				existing.ExpiresAt-existing.CreatedAt != input.TTLSeconds {
				return ErrQuotaRedPacketIdempotencyConflict
			}
			bucketID = existing.Id
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		now := common.GetTimestamp()
		credit, creditErr := creditGiftQuotaAtTx(
			tx, user.Id, input.Quota, QuotaRedPacketSourceType, input.SourceKey,
			now+input.TTLSeconds, now,
		)
		if creditErr != nil {
			if strings.Contains(strings.ToLower(creditErr.Error()), "idempotency conflict") {
				return ErrQuotaRedPacketIdempotencyConflict
			}
			return creditErr
		}
		bucketID = credit.Id
		return nil
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(user.Id)
	return GetAnswerQuotaRedPacketLedgerByBucketID(bucketID)
}

func GetAnswerQuotaRedPacketLedger(sourceKey string) (*AnswerQuotaRedPacketLedger, error) {
	sourceKey = strings.TrimSpace(sourceKey)
	if sourceKey == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var bucket GiftCredit
	if err := DB.Where("source_type = ? AND source_key = ?",
		QuotaRedPacketSourceType, sourceKey).First(&bucket).Error; err != nil {
		return nil, err
	}
	return answerQuotaRedPacketLedger(&bucket)
}

func GetAnswerQuotaRedPacketLedgerByBucketID(bucketID int) (*AnswerQuotaRedPacketLedger, error) {
	var bucket GiftCredit
	if err := DB.First(&bucket, "id = ?", bucketID).Error; err != nil {
		return nil, err
	}
	return answerQuotaRedPacketLedger(&bucket)
}

func answerQuotaRedPacketLedger(bucket *GiftCredit) (*AnswerQuotaRedPacketLedger, error) {
	if bucket == nil || bucket.SourceType != QuotaRedPacketSourceType {
		return nil, gorm.ErrRecordNotFound
	}
	var user User
	if err := DB.First(&user, "id = ?", bucket.UserId).Error; err != nil {
		return nil, err
	}
	type totals struct {
		GrossDebit int `gorm:"column:gross_debit"`
		Refunded   int `gorm:"column:refunded"`
	}
	var value totals
	if err := DB.Model(&QuotaUsageAllocation{}).
		Where("gift_credit_id = ?", bucket.Id).
		Select("COALESCE(SUM(debit_quota), 0) AS gross_debit, COALESCE(SUM(refunded_quota), 0) AS refunded").
		Scan(&value).Error; err != nil {
		return nil, err
	}
	netUsed := value.GrossDebit - value.Refunded
	if netUsed < 0 ||
		bucket.OriginalQuota != bucket.RemainingQuota+netUsed+bucket.ExpiredUnusedQuota {
		return nil, fmt.Errorf("quota red packet bucket invariant mismatch")
	}
	externalID := ""
	if user.ExternalUserID != nil {
		externalID = *user.ExternalUserID
	}
	return &AnswerQuotaRedPacketLedger{
		SourceType: QuotaRedPacketSourceType, SourceKey: bucket.SourceKey,
		TransactionID: "gift-credit:" + strconv.Itoa(bucket.Id),
		UserID:        user.Id, ExternalUserID: externalID,
		InitialQuota: bucket.OriginalQuota, GrossDebitQuota: value.GrossDebit,
		RefundedQuota: value.Refunded, NetUsedQuota: netUsed,
		RemainingQuota: bucket.RemainingQuota, ExpiredUnusedQuota: bucket.ExpiredUnusedQuota,
		CreditedAt: bucket.CreatedAt, ExpiresAt: bucket.ExpiresAt, Status: bucket.Status,
		Revision: bucket.Revision, AllocationPolicyVersion: bucket.AllocationPolicyVersion,
	}, nil
}
