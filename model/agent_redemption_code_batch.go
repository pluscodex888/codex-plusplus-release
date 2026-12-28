package model

import (
	"errors"
	"math"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	AgentRedemptionCodeBatchSourceType = "agent_redemption_code"
	AgentRedemptionCodeBatchMaxCodes   = 100
	AgentRedemptionActivationMaxTTL    = 365 * 24 * 60 * 60
)

var (
	ErrAgentRedemptionCodeBatchNotFound            = errors.New("agent redemption code batch not found")
	ErrAgentRedemptionCodeBatchIdempotencyConflict = errors.New("agent redemption code batch idempotency conflict")
	ErrAgentRedemptionCodeCollision                = errors.New("agent redemption code already exists")
)

// AgentRedemptionCodeBatch is the durable import boundary for a batch issued
// by AgentSystem. It records the exact signed request identity without storing
// another copy of the individual code list.
type AgentRedemptionCodeBatch struct {
	ID                  int64  `json:"-" gorm:"primaryKey"`
	BizKey              string `json:"biz_key" gorm:"type:varchar(128);not null;uniqueIndex"`
	PayloadHash         string `json:"-" gorm:"type:char(64);not null"`
	Name                string `json:"name" gorm:"type:varchar(128);not null"`
	CodeCount           int    `json:"code_count" gorm:"not null"`
	QuotaAmount         string `json:"quota_amount" gorm:"type:varchar(32);not null"`
	QuotaPerUnit        string `json:"quota_per_unit" gorm:"type:varchar(64);not null"`
	QuotaPerCode        int    `json:"quota_per_code" gorm:"type:bigint;not null"`
	ActivationExpiresAt int64  `json:"activation_expires_at" gorm:"not null;index"`
	CreditTTLSeconds    int64  `json:"credit_ttl_seconds" gorm:"not null"`
	ImportedAt          int64  `json:"imported_at" gorm:"not null;index"`
}

func (AgentRedemptionCodeBatch) TableName() string { return "agent_redemption_code_batches" }

type AgentRedemptionCodeBatchImportInput struct {
	BizKey              string
	Name                string
	Keys                []string
	QuotaAmount         string
	ActivationExpiresAt int64
	CreditTTLSeconds    int64
	PayloadHash         string
}

type AgentRedemptionCodeBatchResult struct {
	BizKey              string
	Name                string
	CodeCount           int
	QuotaAmount         string
	QuotaPerUnit        string
	QuotaPerCode        int
	ActivationExpiresAt int64
	CreditTTLSeconds    int64
	ImportedAt          int64
	Idempotent          bool
}

func ImportAgentRedemptionCodeBatch(input AgentRedemptionCodeBatchImportInput) (*AgentRedemptionCodeBatchResult, error) {
	now := common.GetTimestamp()
	if DB == nil {
		return nil, errors.New("agent redemption code batch database is unavailable")
	}

	var result *AgentRedemptionCodeBatchResult
	err := DB.Transaction(func(tx *gorm.DB) error {
		var existing AgentRedemptionCodeBatch
		lookup := tx.Where("biz_key = ?", input.BizKey).First(&existing)
		if lookup.Error == nil {
			if existing.PayloadHash != input.PayloadHash {
				return ErrAgentRedemptionCodeBatchIdempotencyConflict
			}
			result = agentRedemptionCodeBatchResult(&existing, true)
			return nil
		}
		if !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
			return lookup.Error
		}
		quotaPerUnit, quotaPerCode, err := validateAgentRedemptionCodeBatchInput(&input, now)
		if err != nil {
			return err
		}

		batch := &AgentRedemptionCodeBatch{
			BizKey: input.BizKey, PayloadHash: input.PayloadHash, Name: input.Name,
			CodeCount: len(input.Keys), QuotaAmount: input.QuotaAmount,
			QuotaPerUnit: quotaPerUnit, QuotaPerCode: quotaPerCode,
			ActivationExpiresAt: input.ActivationExpiresAt,
			CreditTTLSeconds:    input.CreditTTLSeconds, ImportedAt: now,
		}
		insert := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(batch)
		if insert.Error != nil {
			return insert.Error
		}
		if err := tx.Where("biz_key = ?", input.BizKey).First(&existing).Error; err != nil {
			return err
		}
		if !sameAgentRedemptionCodeBatch(&existing, input, quotaPerUnit, quotaPerCode) {
			return ErrAgentRedemptionCodeBatchIdempotencyConflict
		}
		if insert.RowsAffected == 0 {
			result = agentRedemptionCodeBatchResult(&existing, true)
			return nil
		}

		var collisionCount int64
		if err := tx.Model(&Redemption{}).Where(map[string]interface{}{"key": input.Keys}).Count(&collisionCount).Error; err != nil {
			return err
		}
		if collisionCount != 0 {
			return ErrAgentRedemptionCodeCollision
		}
		rows := make([]*Redemption, 0, len(input.Keys))
		for _, key := range input.Keys {
			rows = append(rows, &Redemption{
				Name: input.Name, Key: key, Status: common.RedemptionCodeStatusEnabled,
				Quota: quotaPerCode, ExpiredTime: input.ActivationExpiresAt,
				GiftTTLSeconds: input.CreditTTLSeconds, CreatedTime: now,
			})
		}
		if err := tx.Create(&rows).Error; err != nil {
			return err
		}
		result = agentRedemptionCodeBatchResult(&existing, false)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func GetAgentRedemptionCodeBatch(bizKey string) (*AgentRedemptionCodeBatchResult, error) {
	bizKey = strings.TrimSpace(bizKey)
	if !validAgentRedemptionCodeBatchBizKey(bizKey) {
		return nil, ErrAgentRedemptionCodeBatchNotFound
	}
	if DB == nil {
		return nil, errors.New("agent redemption code batch database is unavailable")
	}
	var batch AgentRedemptionCodeBatch
	if err := DB.Where("biz_key = ?", bizKey).First(&batch).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrAgentRedemptionCodeBatchNotFound
		}
		return nil, err
	}
	return agentRedemptionCodeBatchResult(&batch, true), nil
}

func validateAgentRedemptionCodeBatchInput(input *AgentRedemptionCodeBatchImportInput, now int64) (string, int, error) {
	if input == nil || !validAgentRedemptionCodeBatchBizKey(input.BizKey) ||
		input.Name == "" || strings.TrimSpace(input.Name) != input.Name ||
		utf8.RuneCountInString(input.Name) > 128 || !utf8.ValidString(input.Name) ||
		len(input.Keys) == 0 || len(input.Keys) > AgentRedemptionCodeBatchMaxCodes ||
		input.ActivationExpiresAt <= now || input.ActivationExpiresAt > now+AgentRedemptionActivationMaxTTL ||
		input.CreditTTLSeconds < agentTaskPacketMinimumTTLSeconds ||
		input.CreditTTLSeconds > QuotaRedPacketMaximumTTLSecond ||
		len(input.PayloadHash) != 64 {
		return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_request", Message: "agent redemption code batch fields are invalid"}
	}
	seen := make(map[string]struct{}, len(input.Keys))
	for _, key := range input.Keys {
		if !IsAgentRedemptionCode(key) || strings.TrimSpace(key) != key {
			return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_request", Message: "keys must contain unique AGC redemption codes"}
		}
		if _, exists := seen[key]; exists {
			return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_request", Message: "keys must be unique"}
		}
		seen[key] = struct{}{}
	}
	quotaAmount, err := canonicalAgentQuotaCreditAmount(input.QuotaAmount)
	if err != nil {
		return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_quota_amount", Message: "quota_amount is invalid"}
	}
	if common.QuotaPerUnit <= 0 || math.IsNaN(common.QuotaPerUnit) || math.IsInf(common.QuotaPerUnit, 0) {
		return "", 0, errors.New("relay QuotaPerUnit must be a finite positive number")
	}
	amount, err := decimal.NewFromString(quotaAmount)
	if err != nil {
		return "", 0, err
	}
	internalQuota := amount.Mul(decimal.NewFromFloat(common.QuotaPerUnit))
	if !internalQuota.IsPositive() || !internalQuota.Equal(internalQuota.Truncate(0)) ||
		internalQuota.GreaterThan(decimal.NewFromInt(math.MaxInt32)) {
		return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_quota_amount", Message: "quota_amount cannot be represented as a safe Relay quota integer"}
	}
	quotaPerCode := int(internalQuota.IntPart())
	if quotaPerCode <= 0 {
		return "", 0, &AgentQuotaCreditValidationError{Code: "invalid_quota_amount", Message: "quota_amount cannot be represented as a safe Relay quota integer"}
	}
	input.QuotaAmount = quotaAmount
	return decimal.NewFromFloat(common.QuotaPerUnit).String(), quotaPerCode, nil
}

func sameAgentRedemptionCodeBatch(batch *AgentRedemptionCodeBatch, input AgentRedemptionCodeBatchImportInput, quotaPerUnit string, quotaPerCode int) bool {
	return batch != nil && batch.BizKey == input.BizKey && batch.PayloadHash == input.PayloadHash &&
		batch.Name == input.Name && batch.CodeCount == len(input.Keys) &&
		batch.QuotaAmount == input.QuotaAmount && batch.QuotaPerUnit == quotaPerUnit &&
		batch.QuotaPerCode == quotaPerCode && batch.ActivationExpiresAt == input.ActivationExpiresAt &&
		batch.CreditTTLSeconds == input.CreditTTLSeconds
}

func agentRedemptionCodeBatchResult(batch *AgentRedemptionCodeBatch, idempotent bool) *AgentRedemptionCodeBatchResult {
	return &AgentRedemptionCodeBatchResult{
		BizKey: batch.BizKey, Name: batch.Name, CodeCount: batch.CodeCount,
		QuotaAmount: batch.QuotaAmount, QuotaPerUnit: batch.QuotaPerUnit,
		QuotaPerCode: batch.QuotaPerCode, ActivationExpiresAt: batch.ActivationExpiresAt,
		CreditTTLSeconds: batch.CreditTTLSeconds, ImportedAt: batch.ImportedAt,
		Idempotent: idempotent,
	}
}

func validAgentRedemptionCodeBatchBizKey(value string) bool {
	if len(value) == 0 || len(value) > 128 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range value {
		if (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') ||
			(character >= '0' && character <= '9') || strings.ContainsRune("._:-", character) {
			continue
		}
		return false
	}
	return true
}
