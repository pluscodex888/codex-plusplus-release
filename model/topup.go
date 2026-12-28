package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TopUp struct {
	WalletDoubleCardID int64  `json:"wallet_double_card_id,omitempty" gorm:"not null;default:0"`
	WalletDoubleUntil  int64  `json:"wallet_double_until,omitempty" gorm:"not null;default:0"`
	WalletVersion      string `json:"wallet_version,omitempty" gorm:"type:varchar(32);not null;default:''"`
	WalletProduct      string `json:"wallet_product,omitempty" gorm:"type:varchar(16);not null;default:''"`
	WalletPlan         string `json:"wallet_plan,omitempty" gorm:"type:varchar(32);not null;default:''"`
	WalletPoints       int64  `json:"wallet_points" gorm:"not null;default:0"`
	WalletVouchers     int64  `json:"wallet_vouchers" gorm:"not null;default:0"`
	WalletQuotaPerCNY  string `json:"-" gorm:"type:varchar(64);not null;default:''"`
	Id                 int    `json:"id"`
	UserId             int    `json:"user_id" gorm:"index"`
	Amount             int64  `json:"amount"`
	// Money remains a float64 compatibility projection for existing API/UI
	// callers, but the database column is DECIMAL and is never used as the
	// financial source for agent commission events.
	Money float64 `json:"money" gorm:"type:decimal(24,6)"`
	// PricingVersion freezes the user-visible top-up price contract. Version 1
	// separates the business base from the platform handling fee and the
	// provider charge. Money is only a legacy float64 projection of
	// ChargedAmount for v1 orders.
	PricingVersion          int     `json:"pricing_version" gorm:"not null;default:0;index"`
	BaseAmount              string  `json:"base_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	HandlingFeeAmount       string  `json:"handling_fee_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	ChargedAmount           string  `json:"charged_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	PricingCurrency         string  `json:"pricing_currency,omitempty" gorm:"type:varchar(16);not null;default:''"`
	HandlingFeeBasisPoints  int     `json:"handling_fee_basis_points" gorm:"not null;default:0"`
	HandlingFeeRole         string  `json:"handling_fee_role,omitempty" gorm:"type:varchar(32);not null;default:''"`
	PricingDigest           string  `json:"pricing_digest,omitempty" gorm:"type:char(64);not null;default:'';index"`
	RefundedBaseAmount      string  `json:"refunded_base_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	RefundedHandlingAmount  string  `json:"refunded_handling_fee_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	RefundedChargedAmount   string  `json:"refunded_charged_amount,omitempty" gorm:"type:decimal(24,6);not null;default:0"`
	TradeNo                 string  `json:"trade_no" gorm:"unique;type:varchar(255);index"`
	PaymentMethod           string  `json:"payment_method" gorm:"type:varchar(50)"`
	PaymentProvider         string  `json:"payment_provider" gorm:"type:varchar(50);default:'';index:idx_topups_retention_complete,priority:1;index:idx_topups_retention_create,priority:1"`
	CreateTime              int64   `json:"create_time" gorm:"index:idx_topups_retention_create,priority:2"`
	CompleteTime            int64   `json:"complete_time" gorm:"index:idx_topups_retention_complete,priority:2"`
	Status                  string  `json:"status"`
	PaidCNYAmount           *string `json:"paid_cny_amount,omitempty" gorm:"type:decimal(24,2)"`
	PaidAmount              *string `json:"paid_amount,omitempty" gorm:"type:decimal(24,6)"`
	PaidCurrency            string  `json:"paid_currency,omitempty" gorm:"type:varchar(16)"`
	NormalizedUAmount       *string `json:"normalized_u_amount,omitempty" gorm:"type:decimal(24,6)"`
	PaymentFxRate           *string `json:"payment_fx_rate,omitempty" gorm:"type:decimal(24,8)"`
	PaymentEventID          string  `json:"-" gorm:"type:varchar(64);index"`
	PaymentPaidAt           string  `json:"payment_paid_at,omitempty" gorm:"type:varchar(40);index"`
	PaymentPaidAtSource     string  `json:"payment_paid_at_source,omitempty" gorm:"type:varchar(32);not null;default:'';index"`
	AgentCommissionEligible bool    `json:"agent_commission_eligible" gorm:"not null"`
	MemberDayBonusAmount    int64   `json:"member_day_bonus_amount" gorm:"not null;default:0"`
	RechargePromotionKind   string  `json:"recharge_promotion_kind" gorm:"type:varchar(32);not null;default:''"`
	MemberDayBonusQuota     int     `json:"member_day_bonus_quota" gorm:"not null;default:0"`
	MemberDayBonusExpiresAt int64   `json:"member_day_bonus_expires_at" gorm:"not null;default:0;index"`
	// Keep a database default because a rollback binary does not know about
	// this column and therefore cannot include it in INSERT statements. Without
	// the default, rolling back an application release leaves order creation
	// broken even though the older container itself is healthy.
	MemberDayBonusGranted bool `json:"member_day_bonus_granted" gorm:"not null;default:false"`
}

const (
	PaymentMethodStripe       = "stripe"
	PaymentMethodCreem        = "creem"
	PaymentMethodWaffo        = "waffo"
	PaymentMethodWaffoPancake = "waffo_pancake"
	PaymentMethodBalance      = "balance"
)

var cashTopUpPaymentProviders = []string{
	PaymentProviderEpay,
	PaymentProviderStripe,
	PaymentProviderCreem,
	PaymentProviderWaffo,
	PaymentProviderWaffoPancake,
}

const (
	PaymentProviderEpay         = "epay"
	PaymentProviderStripe       = "stripe"
	PaymentProviderCreem        = "creem"
	PaymentProviderWaffo        = "waffo"
	PaymentProviderWaffoPancake = "waffo_pancake"
	PaymentProviderBalance      = "balance"
)

var (
	ErrPaymentMethodMismatch     = errors.New("payment method mismatch")
	ErrPaymentCompletionConflict = errors.New("payment completion conflicts with the recorded authoritative payment")
	ErrTopUpNotFound             = errors.New("topup not found")
	ErrTopUpStatusInvalid        = errors.New("topup status invalid")
)

func topUpForUpdateTx(tx *gorm.DB) *gorm.DB {
	if tx == nil || tx.Dialector.Name() == "sqlite" {
		return tx
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"})
}

func (topUp *TopUp) Insert() error {
	if topUp != nil && topUp.WalletProduct != "" {
		return insertWalletTopUp(topUp, time.Now())
	}
	if topUp != nil && WalletPointsEnabled() && agentCommissionPaymentProvider(topUp.PaymentProvider) {
		return errors.New("use a supported points or membership product")
	}
	if err := PrepareTopUpRechargePromotion(topUp, time.Now()); err != nil {
		return err
	}
	if topUp != nil && agentCommissionPaymentProvider(topUp.PaymentProvider) {
		if _, err := validatedTopUpPricingSnapshot(topUp); err != nil {
			return err
		}
	}
	var err error
	err = DB.Create(topUp).Error
	return err
}

func (topUp *TopUp) Update() error {
	var err error
	err = DB.Save(topUp).Error
	return err
}

func GetTopUpById(id int) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("id = ?", id).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func GetTopUpByTradeNo(tradeNo string) *TopUp {
	var topUp *TopUp
	var err error
	err = DB.Where("trade_no = ?", tradeNo).First(&topUp).Error
	if err != nil {
		return nil
	}
	return topUp
}

func UpdatePendingTopUpStatus(tradeNo string, expectedPaymentProvider string, targetStatus string) error {
	if tradeNo == "" {
		return errors.New("未提供支付单号")
	}
	if targetStatus == common.TopUpStatusSuccess {
		return errors.New("successful payments must use an authoritative completion function")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	return DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		if err := topUpForUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return ErrTopUpNotFound
		}
		if expectedPaymentProvider != "" && topUp.PaymentProvider != expectedPaymentProvider {
			return ErrPaymentMethodMismatch
		}
		if topUp.Status != common.TopUpStatusPending {
			return ErrTopUpStatusInvalid
		}

		topUp.Status = targetStatus
		if err := ReleaseWalletDoubleCardTx(tx, topUp); err != nil {
			return err
		}
		if topUp.WalletProduct == "membership" {
			if err := CancelWalletMembershipReservationTx(tx, topUp.UserId, topUp.TradeNo); err != nil {
				return err
			}
		}
		return tx.Save(topUp).Error
	})
}

// ExpirePendingTopUps marks old unpaid orders as expired without touching user
// quota. A provider-signed completion may still revive an expired order because
// some payment gateways deliver callbacks after the local expiry window.
func ExpirePendingTopUps(ctx context.Context, paymentProvider string, cutoff int64, batchSize int) (int64, error) {
	paymentProvider = strings.TrimSpace(paymentProvider)
	if paymentProvider == "" {
		return 0, errors.New("payment provider is required")
	}
	if cutoff <= 0 {
		return 0, errors.New("expiry cutoff is required")
	}
	if batchSize <= 0 || batchSize > 5000 {
		batchSize = 1000
	}

	ids := make([]int, 0, batchSize)
	query := DB.WithContext(ctx).Model(&TopUp{}).
		Select("id").
		Where("payment_provider = ? AND status = ? AND create_time > 0 AND create_time <= ?",
			paymentProvider, common.TopUpStatusPending, cutoff).
		Order("id ASC").
		Limit(batchSize)
	if err := query.Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}

	result := DB.WithContext(ctx).Model(&TopUp{}).
		Where("id IN ? AND payment_provider = ? AND status = ?",
			ids, paymentProvider, common.TopUpStatusPending).
		Update("status", common.TopUpStatusExpired)
	return result.RowsAffected, result.Error
}

func Recharge(referenceId string, customerId string, callerIp string, completions ...AuthoritativePaymentCompletion) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}

	var quota float64
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := topUpForUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentProvider != PaymentProviderStripe {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderStripe)
			if err != nil {
				return err
			}
			return validateCompletedTopUpRetry(tx, topUp, completion)
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}

		completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderStripe)
		if err != nil {
			return err
		}
		topUp.CompleteTime = GetDBTimestampTx(tx)
		snapshot, err := appendTopUpPaymentPendingFeeTx(tx, topUp, completion, topUp.CompleteTime)
		if err != nil {
			return err
		}
		applyTopUpPaymentSnapshot(topUp, snapshot)
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		// The platform handling fee and provider charge never buy quota. Amount is
		// the user-selected credit base frozen at checkout.
		quota = float64(topUp.Amount) * common.QuotaPerUnit
		if err = tx.Model(&User{}).Where("id = ?", topUp.UserId).Update("stripe_customer", customerId).Error; err != nil {
			return err
		}
		if err = CreditPaidQuotaTx(tx, topUp.UserId, common.QuotaFromFloat(quota), "topup", topUp.TradeNo); err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}
	refreshUserQuotaCache(topUp.UserId)

	RecordTopupLog(topUp.UserId, fmt.Sprintf("使用在线充值成功，充值金额: %v，支付金额：%d", logger.FormatQuota(int(quota)), topUp.Amount), callerIp, topUp.PaymentMethod, PaymentMethodStripe)

	return nil
}

// topUpQueryWindowSeconds 限制充值记录查询的时间窗口（秒）。
const topUpQueryWindowSeconds int64 = 30 * 24 * 60 * 60

// topUpQueryCutoff 返回允许查询的最早 create_time（秒级 Unix 时间戳）。
func topUpQueryCutoff() int64 {
	return common.GetTimestamp() - topUpQueryWindowSeconds
}

func GetUserTopUps(userId int, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	// Start transaction
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	cutoff := topUpQueryCutoff()

	// Get total count within transaction
	err = tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, cutoff).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated topups within same transaction
	err = tx.Where("user_id = ? AND create_time >= ?", userId, cutoff).Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Commit transaction
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// GetAllTopUps 获取全平台的充值记录（管理员使用，不限制时间窗口）
func GetAllTopUps(pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	if err = tx.Model(&TopUp{}).Count(&total).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return topups, total, nil
}

// searchTopUpCountHardLimit 搜索充值记录时 COUNT 的安全上限，
// 防止对超大表执行无界 COUNT 触发 DoS。
const searchTopUpCountHardLimit = 10000

// SearchUserTopUps 按订单号搜索某用户的充值记录
func SearchUserTopUps(userId int, keyword string, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{}).Where("user_id = ? AND create_time >= ?", userId, topUpQueryCutoff())
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError("failed to count search topups: " + err.Error())
		return nil, 0, errors.New("搜索充值记录失败")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError("failed to search topups: " + err.Error())
		return nil, 0, errors.New("搜索充值记录失败")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// SearchAllTopUps 按订单号搜索全平台充值记录（管理员使用，不限制时间窗口）
func SearchAllTopUps(keyword string, pageInfo *common.PageInfo) (topups []*TopUp, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&TopUp{})
	if keyword != "" {
		pattern, perr := sanitizeLikePattern(keyword)
		if perr != nil {
			tx.Rollback()
			return nil, 0, perr
		}
		query = query.Where("trade_no LIKE ? ESCAPE '!'", pattern)
	}

	if err = query.Limit(searchTopUpCountHardLimit).Count(&total).Error; err != nil {
		tx.Rollback()
		common.SysError("failed to count search topups: " + err.Error())
		return nil, 0, errors.New("搜索充值记录失败")
	}

	if err = query.Order("id desc").Limit(pageInfo.GetPageSize()).Offset(pageInfo.GetStartIdx()).Find(&topups).Error; err != nil {
		tx.Rollback()
		common.SysError("failed to search topups: " + err.Error())
		return nil, 0, errors.New("搜索充值记录失败")
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}
	return topups, total, nil
}

// ManualCompleteTopUp 管理员手动完成订单并给用户充值
func ManualCompleteTopUp(tradeNo string, callerIp string) error {
	if tradeNo == "" {
		return errors.New("未提供订单号")
	}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	var userId int
	var quotaToAdd int
	var payMoney float64
	var paymentMethod string

	err := DB.Transaction(func(tx *gorm.DB) error {
		topUp := &TopUp{}
		// 行级锁，避免并发补单
		if err := topUpForUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error; err != nil {
			return errors.New("充值订单不存在")
		}

		// 幂等处理：已成功直接返回
		if topUp.Status == common.TopUpStatusSuccess {
			return nil
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("订单状态不是待支付，无法补单")
		}

		// 计算应充值额度：
		// - Stripe 订单：Money 代表经分组倍率换算后的美元数量，直接 * QuotaPerUnit
		// - 其他订单（如易支付）：Amount 为美元数量，* QuotaPerUnit
		if agentCommissionPaymentProvider(topUp.PaymentProvider) {
			return errors.New("external top-up orders require provider-signed completion and cannot be completed manually")
		}

		if topUp.PaymentProvider == PaymentProviderStripe {
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd = int(decimal.NewFromFloat(topUp.Money).Mul(dQuotaPerUnit).IntPart())
		} else {
			dAmount := decimal.NewFromInt(topUp.Amount)
			dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
			quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		}
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		// 标记完成
		topUp.CompleteTime = common.GetTimestamp()
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		// 增加用户额度（立即写库，保持一致性）
		if err := CreditPaidQuotaTx(tx, topUp.UserId, quotaToAdd, "topup", topUp.TradeNo); err != nil {
			return err
		}

		userId = topUp.UserId
		payMoney = topUp.Money
		paymentMethod = topUp.PaymentMethod
		return nil
	})

	if err != nil {
		return err
	}
	refreshUserQuotaCache(userId)

	// 事务外记录日志，避免阻塞
	RecordTopupLog(userId, fmt.Sprintf("管理员补单成功，充值金额: %v，支付金额：%f", logger.FormatQuota(quotaToAdd), payMoney), callerIp, paymentMethod, "admin")
	return nil
}
func RechargeCreem(referenceId string, customerEmail string, customerName string, callerIp string, completions ...AuthoritativePaymentCompletion) (err error) {
	if referenceId == "" {
		return errors.New("未提供支付单号")
	}

	var quota int64
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := topUpForUpdateTx(tx).Where(refCol+" = ?", referenceId).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentProvider != PaymentProviderCreem {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderCreem)
			if err != nil {
				return err
			}
			return validateCompletedTopUpRetry(tx, topUp, completion)
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}

		completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderCreem)
		if err != nil {
			return err
		}
		topUp.CompleteTime = GetDBTimestampTx(tx)
		snapshot, err := appendTopUpPaymentPendingFeeTx(tx, topUp, completion, topUp.CompleteTime)
		if err != nil {
			return err
		}
		applyTopUpPaymentSnapshot(topUp, snapshot)
		topUp.Status = common.TopUpStatusSuccess
		err = tx.Save(topUp).Error
		if err != nil {
			return err
		}

		// Creem 直接使用 Amount 作为充值额度（整数）
		quota = topUp.Amount

		// 构建更新字段，优先使用邮箱，如果邮箱为空则使用用户名
		updateFields := map[string]interface{}{}

		// 如果有客户邮箱，尝试更新用户邮箱（仅当用户邮箱为空时）
		if customerEmail != "" {
			// 先检查用户当前邮箱是否为空
			var user User
			err = tx.Where("id = ?", topUp.UserId).First(&user).Error
			if err != nil {
				return err
			}

			// 如果用户邮箱为空，则更新为支付时使用的邮箱
			if user.Email == "" {
				updateFields["email"] = customerEmail
			}
		}

		if len(updateFields) > 0 {
			err = tx.Model(&User{}).Where("id = ?", topUp.UserId).Updates(updateFields).Error
			if err != nil {
				return err
			}
		}
		if err = CreditPaidQuotaTx(tx, topUp.UserId, int(quota), "topup", topUp.TradeNo); err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("creem topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}
	refreshUserQuotaCache(topUp.UserId)

	RecordTopupLog(topUp.UserId, fmt.Sprintf("使用Creem充值成功，充值额度: %v，支付金额：%.2f", quota, topUp.Money), callerIp, topUp.PaymentMethod, PaymentMethodCreem)

	return nil
}

func RechargeWaffo(tradeNo string, callerIp string, completions ...AuthoritativePaymentCompletion) (err error) {
	if tradeNo == "" {
		return errors.New("未提供支付单号")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := topUpForUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentProvider != PaymentProviderWaffo {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderWaffo)
			if err != nil {
				return err
			}
			return validateCompletedTopUpRetry(tx, topUp, completion)
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}

		dAmount := decimal.NewFromInt(topUp.Amount)
		dQuotaPerUnit := decimal.NewFromFloat(common.QuotaPerUnit)
		quotaToAdd = int(dAmount.Mul(dQuotaPerUnit).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderWaffo)
		if err != nil {
			return err
		}
		topUp.CompleteTime = GetDBTimestampTx(tx)
		snapshot, err := appendTopUpPaymentPendingFeeTx(tx, topUp, completion, topUp.CompleteTime)
		if err != nil {
			return err
		}
		applyTopUpPaymentSnapshot(topUp, snapshot)
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := CreditPaidQuotaTx(tx, topUp.UserId, quotaToAdd, "topup", topUp.TradeNo); err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("waffo topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}
	refreshUserQuotaCache(topUp.UserId)

	if quotaToAdd > 0 {
		RecordTopupLog(topUp.UserId, fmt.Sprintf("Waffo充值成功，充值额度: %v，支付金额: %.2f", logger.FormatQuota(quotaToAdd), topUp.Money), callerIp, topUp.PaymentMethod, PaymentMethodWaffo)
	}

	return nil
}

func RechargeEpay(tradeNo string, callbackPaymentMethod string, callbackMoney string, callerIp string, providerPaymentReferences ...string) error {
	_, err := rechargeEpayAuthoritative(
		tradeNo, callbackPaymentMethod, callbackMoney, callerIp, time.Time{}, nil, providerPaymentReferences...,
	)
	return err
}

// RechargeEpayAuthoritative applies an authenticated EPay/Xigua completion and
// reports whether this invocation performed the quota credit. Provider order
// queries pass their documented paid timestamp; callbacks may use the atomic
// local completion time by passing a zero value.
func RechargeEpayAuthoritative(tradeNo string, callbackPaymentMethod string, callbackMoney string, callerIp string, paidAt time.Time, providerPaymentReferences ...string) (credited bool, err error) {
	return rechargeEpayAuthoritative(
		tradeNo, callbackPaymentMethod, callbackMoney, callerIp, paidAt, nil, providerPaymentReferences...,
	)
}

// EpayAuthoritativeReconciliationEvidence contains the already-validated,
// redacted provider facts written to the administrator query attempt in the
// same transaction as a paid top-up. It never contains credentials, a
// signature, a configured URL or a raw provider body.
type EpayAuthoritativeReconciliationEvidence struct {
	ReconciliationID           string
	ProviderStatus             int
	ProviderTradeNo            string
	PaidAmount                 string
	ProviderAddTime            string
	ProviderPaidAt             string
	RequestDigest              string
	ResponseDigest             string
	ProviderRequestFingerprint string
	UpdatedAt                  int64
}

// RechargeEpayAuthoritativeReconciled makes the paid/already-completed attempt
// result and the financial completion one atomic database commit. If the
// attempt cannot move out of querying, the quota credit and payment evidence
// are rolled back with it.
func RechargeEpayAuthoritativeReconciled(
	tradeNo string,
	callbackPaymentMethod string,
	callbackMoney string,
	callerIp string,
	paidAt time.Time,
	reconciliation EpayAuthoritativeReconciliationEvidence,
	providerPaymentReferences ...string,
) (credited bool, err error) {
	return rechargeEpayAuthoritative(
		tradeNo, callbackPaymentMethod, callbackMoney, callerIp, paidAt, &reconciliation, providerPaymentReferences...,
	)
}

func rechargeEpayAuthoritative(
	tradeNo string,
	callbackPaymentMethod string,
	callbackMoney string,
	callerIp string,
	paidAt time.Time,
	reconciliation *EpayAuthoritativeReconciliationEvidence,
	providerPaymentReferences ...string,
) (credited bool, err error) {
	if tradeNo == "" {
		return false, errors.New("未提供支付单号")
	}

	var quotaToAdd int
	var userId int
	var payMoney float64
	var paymentMethod string
	completed := false
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := topUpForUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentProvider != PaymentProviderEpay {
			return ErrPaymentMethodMismatch
		}

		callbackPayMoney, err := decimal.NewFromString(strings.TrimSpace(callbackMoney))
		if err != nil {
			return errors.New("支付金额无效")
		}
		if len(providerPaymentReferences) < 1 || len(providerPaymentReferences) > 2 {
			return errors.New("epay provider payment reference is required")
		}
		completion, err := NewAuthoritativePaymentCompletion(PaymentProviderEpay, callbackPayMoney.String(), "CNY", paidAt, providerPaymentReferences[0])
		if err != nil {
			return err
		}
		if reconciliation != nil {
			completion.PaidAtSource = PaymentPaidAtSourceProviderQuery
		}
		if topUp.PricingVersion == TopUpPricingVersion {
			if len(providerPaymentReferences) != 2 {
				return errors.New("epay pricing binding is required")
			}
			completion, err = BindTopUpPricingCompletion(completion, providerPaymentReferences[1])
			if err != nil {
				return err
			}
		} else if len(providerPaymentReferences) == 2 && strings.TrimSpace(providerPaymentReferences[1]) != "" {
			return ErrTopUpPricingConflict
		}
		finishReconciliation := func(credited bool) error {
			if reconciliation == nil {
				return nil
			}
			providerAddTime, providerAddTimeErr := time.Parse(time.RFC3339Nano, reconciliation.ProviderAddTime)
			providerPaidAt, providerPaidAtErr := time.Parse(time.RFC3339Nano, reconciliation.ProviderPaidAt)
			if strings.TrimSpace(reconciliation.ReconciliationID) == "" || reconciliation.ProviderStatus != 1 ||
				reconciliation.ProviderTradeNo != completion.ProviderPaymentReference ||
				reconciliation.PaidAmount != callbackPayMoney.StringFixed(2) ||
				!validEpayReconciliationDigest(reconciliation.RequestDigest) ||
				!validEpayReconciliationDigest(reconciliation.ResponseDigest) ||
				!validEpayReconciliationDigest(reconciliation.ProviderRequestFingerprint) ||
				providerAddTimeErr != nil || providerPaidAtErr != nil || providerPaidAt.Before(providerAddTime) ||
				!providerPaidAt.Equal(completion.PaidAt.UTC()) || reconciliation.UpdatedAt <= 0 {
				return errors.New("epay reconciliation evidence is invalid")
			}
			resultStatus := EpayReconciliationStatusAlreadyCompleted
			message := "payment was already completed with matching evidence"
			if credited {
				resultStatus = EpayReconciliationStatusPaid
				message = "provider confirmed payment"
			}
			return completeEpayOrderReconciliationTx(tx, reconciliation.ReconciliationID, EpayOrderReconciliationResult{
				ResultStatus: resultStatus, ProviderStatus: reconciliation.ProviderStatus,
				OrderStatus: common.TopUpStatusSuccess, Credited: credited, AlreadyCompleted: !credited,
				ProviderTradeNo: reconciliation.ProviderTradeNo, PaidAmount: reconciliation.PaidAmount,
				ProviderMessage: message, ProviderAddTime: reconciliation.ProviderAddTime,
				ProviderPaidAt: reconciliation.ProviderPaidAt,
				RequestDigest:  reconciliation.RequestDigest, ResponseDigest: reconciliation.ResponseDigest,
				ProviderRequestFingerprint: reconciliation.ProviderRequestFingerprint,
				UpdatedAt:                  reconciliation.UpdatedAt,
			})
		}
		if topUp.Status == common.TopUpStatusSuccess {
			if err := validateCompletedTopUpRetry(tx, topUp, completion); err != nil {
				return err
			}
			return finishReconciliation(false)
		}

		if topUp.Status != common.TopUpStatusPending && topUp.Status != common.TopUpStatusExpired {
			return errors.New("充值订单状态错误")
		}

		expectedPayMoney, err := decimal.NewFromString(strconv.FormatFloat(topUp.Money, 'f', 2, 64))
		if err != nil {
			return errors.New("stored payment amount is invalid")
		}
		if topUp.PricingVersion == TopUpPricingVersion {
			pricing, pricingErr := validatedTopUpPricingSnapshot(topUp)
			if pricingErr != nil {
				return pricingErr
			}
			expectedPayMoney, err = decimal.NewFromString(pricing.ChargedAmount)
			if err != nil {
				return ErrTopUpPricingConflict
			}
		}
		if !callbackPayMoney.Round(2).Equal(expectedPayMoney.Round(2)) {
			return errors.New("支付金额不匹配")
		}

		callbackPaymentMethod = strings.TrimSpace(callbackPaymentMethod)
		if callbackPaymentMethod != "" && topUp.PaymentMethod != callbackPaymentMethod {
			topUp.PaymentMethod = callbackPaymentMethod
		}

		quotaAmount := decimal.NewFromInt(topUp.Amount)
		if operation_setting.GetQuotaDisplayType() == operation_setting.QuotaDisplayTypeCNY {
			if operation_setting.USDExchangeRate <= 0 {
				return errors.New("invalid USD exchange rate")
			}
			quotaAmount = quotaAmount.Div(decimal.NewFromFloat(operation_setting.USDExchangeRate))
		}
		quotaToAdd = int(quotaAmount.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		topUp.CompleteTime = GetDBTimestampTx(tx)
		var snapshot *authoritativePaymentSnapshot
		if topUp.PricingVersion == TopUpPricingVersion {
			snapshot, err = appendTopUpPaymentPendingFeeTx(tx, topUp, completion, topUp.CompleteTime)
		} else {
			snapshot, err = appendAgentPaymentPendingFeeTx(
				tx, topUp.UserId, topUp.TradeNo, topUp.PaymentProvider, completion, topUp.CompleteTime,
			)
		}
		if err != nil {
			return err
		}
		applyTopUpPaymentSnapshot(topUp, snapshot)
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := CreditPaidQuotaTx(tx, topUp.UserId, quotaToAdd, "topup", topUp.TradeNo); err != nil {
			return err
		}

		userId = topUp.UserId
		payMoney = topUp.Money
		paymentMethod = topUp.PaymentMethod
		completed = true
		return finishReconciliation(true)
	})

	if err != nil {
		common.SysError("epay topup failed: " + err.Error())
		return false, errors.New("充值失败，请稍后重试")
	}
	if completed {
		refreshUserQuotaCache(userId)
	}

	if completed {
		message := fmt.Sprintf("易支付充值成功，充值额度: %v，支付金额: %.2f", logger.FormatQuota(quotaToAdd), payMoney)
		if topUp.WalletVersion != "" {
			message = fmt.Sprintf("积分购买成功，获得 %d 积分，支付金额: %.2f", topUp.WalletPoints, payMoney)
			if topUp.WalletProduct == "membership" {
				message = fmt.Sprintf("会员开通成功，套餐: %s，获得 %d 积分，支付金额: %.2f", topUp.WalletPlan, topUp.WalletPoints, payMoney)
			}
		}
		RecordTopupLog(userId, message, callerIp, paymentMethod, PaymentProviderEpay)
	}

	return completed, nil
}

func RechargeWaffoPancake(tradeNo string, completions ...AuthoritativePaymentCompletion) (err error) {
	if tradeNo == "" {
		return errors.New("未提供支付单号")
	}

	var quotaToAdd int
	topUp := &TopUp{}

	refCol := "`trade_no`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		refCol = `"trade_no"`
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		err := topUpForUpdateTx(tx).Where(refCol+" = ?", tradeNo).First(topUp).Error
		if err != nil {
			return errors.New("充值订单不存在")
		}

		if topUp.PaymentProvider != PaymentProviderWaffoPancake {
			return ErrPaymentMethodMismatch
		}

		if topUp.Status == common.TopUpStatusSuccess {
			completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderWaffoPancake)
			if err != nil {
				return err
			}
			return validateCompletedTopUpRetry(tx, topUp, completion)
		}

		if topUp.Status != common.TopUpStatusPending {
			return errors.New("充值订单状态错误")
		}

		quotaToAdd = int(decimal.NewFromInt(topUp.Amount).Mul(decimal.NewFromFloat(common.QuotaPerUnit)).IntPart())
		if quotaToAdd <= 0 {
			return errors.New("无效的充值额度")
		}

		completion, err := requiredAuthoritativePaymentCompletion(completions, PaymentProviderWaffoPancake)
		if err != nil {
			return err
		}
		topUp.CompleteTime = GetDBTimestampTx(tx)
		snapshot, err := appendTopUpPaymentPendingFeeTx(tx, topUp, completion, topUp.CompleteTime)
		if err != nil {
			return err
		}
		applyTopUpPaymentSnapshot(topUp, snapshot)
		topUp.Status = common.TopUpStatusSuccess
		if err := tx.Save(topUp).Error; err != nil {
			return err
		}

		if err := CreditPaidQuotaTx(tx, topUp.UserId, quotaToAdd, "topup", topUp.TradeNo); err != nil {
			return err
		}

		return nil
	})

	if err != nil {
		common.SysError("waffo pancake topup failed: " + err.Error())
		return errors.New("充值失败，请稍后重试")
	}
	refreshUserQuotaCache(topUp.UserId)

	if quotaToAdd > 0 {
		RecordLog(topUp.UserId, LogTypeTopup, fmt.Sprintf("Waffo Pancake充值成功，充值额度: %v，支付金额: %.2f", logger.FormatQuota(quotaToAdd), topUp.Money))
	}

	return nil
}

func requiredAuthoritativePaymentCompletion(completions []AuthoritativePaymentCompletion, provider string) (AuthoritativePaymentCompletion, error) {
	if len(completions) != 1 {
		return AuthoritativePaymentCompletion{}, fmt.Errorf("exactly one authoritative %s payment completion is required", provider)
	}
	if completions[0].Provider != provider {
		return AuthoritativePaymentCompletion{}, ErrPaymentMethodMismatch
	}
	return completions[0], nil
}

func appendTopUpPaymentPendingFeeTx(tx *gorm.DB, topUp *TopUp, completion AuthoritativePaymentCompletion, atomicCompletedAt int64) (*authoritativePaymentSnapshot, error) {
	pricing, err := validateTopUpPricingCompletion(topUp, completion)
	if err != nil {
		return nil, err
	}
	return appendAgentPaymentPendingFeeTx(
		tx, topUp.UserId, topUp.TradeNo, topUp.PaymentProvider, completion, atomicCompletedAt, pricing,
	)
}

func applyTopUpPaymentSnapshot(topUp *TopUp, snapshot *authoritativePaymentSnapshot) {
	if topUp == nil || snapshot == nil {
		return
	}
	grossAmount := snapshot.GrossAmount
	topUp.PaidAmount = &grossAmount
	topUp.PaidCurrency = snapshot.Currency
	topUp.PaidCNYAmount = snapshot.PaidCNYAmount
	// The normalized commission basis is the reconciled net amount, so it must
	// remain empty while only the provider gross charge is known.
	topUp.NormalizedUAmount = nil
	topUp.PaymentFxRate = snapshot.FxRate
	topUp.PaymentEventID = snapshot.PaymentEventID
	topUp.PaymentPaidAt = snapshot.PaidAt.UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	topUp.PaymentPaidAtSource = snapshot.PaidAtSource
	topUp.AgentCommissionEligible = snapshot.CommissionEligible
}

func validateCompletedTopUpRetry(tx *gorm.DB, topUp *TopUp, completion AuthoritativePaymentCompletion) error {
	if tx == nil || topUp == nil {
		return ErrPaymentCompletionConflict
	}
	if topUp.PricingVersion == 0 && topUp.PaymentEventID == "" {
		// A signed retry for a pre-pricing successful order performs no write.
		// Preserve its historical idempotence instead of making the provider
		// retry an already-settled payment forever.
		return nil
	}
	if topUp.PricingVersion != 0 && topUp.PricingVersion != TopUpPricingVersion {
		return ErrTopUpPricingConflict
	}
	if topUp.PaymentEventID == "" {
		return ErrTopUpPricingRequired
	}
	if topUp.PricingVersion == TopUpPricingVersion {
		if _, err := validateTopUpPricingCompletion(topUp, completion); err != nil {
			return err
		}
	}
	if topUp.PaidAmount == nil {
		return ErrPaymentCompletionConflict
	}
	var reconciliation AgentPaymentReconciliation
	if err := topUpForUpdateTx(tx).Where("event_id = ? AND source_order_id = ? AND payment_provider = ?",
		topUp.PaymentEventID, topUp.TradeNo, topUp.PaymentProvider).First(&reconciliation).Error; err != nil {
		return ErrPaymentCompletionConflict
	}
	recordedAmount, recordedErr := parseFinancialDecimal(*topUp.PaidAmount, 6)
	incomingAmount, incomingErr := parseFinancialDecimal(completion.GrossAmount, 6)
	recordedPaidAt, recordedPaidAtErr := time.Parse(time.RFC3339Nano, topUp.PaymentPaidAt)
	evidencePaidAt, evidencePaidAtErr := time.Parse(time.RFC3339Nano, reconciliation.PaidAt)
	if recordedErr != nil || incomingErr != nil ||
		recordedPaidAtErr != nil || evidencePaidAtErr != nil ||
		topUp.PaymentProvider != completion.Provider ||
		!recordedAmount.Equal(incomingAmount) ||
		topUp.PaidCurrency != completion.Currency ||
		reconciliation.ProviderPaymentReference != completion.ProviderPaymentReference ||
		!recordedPaidAt.Equal(evidencePaidAt) {
		return ErrPaymentCompletionConflict
	}
	existingSource := strings.TrimSpace(topUp.PaymentPaidAtSource)
	evidenceSource := strings.TrimSpace(reconciliation.PaidAtSource)
	if existingSource != evidenceSource {
		return ErrPaymentCompletionConflict
	}
	if completion.PaidAt.IsZero() {
		return nil
	}
	incomingPaidAt := completion.PaidAt.UTC().Truncate(time.Microsecond)
	if completion.PaidAtSource != PaymentPaidAtSourceProviderQuery {
		if !recordedPaidAt.Equal(incomingPaidAt) {
			return ErrPaymentCompletionConflict
		}
		if existingSource == completion.PaidAtSource {
			return nil
		}
		if existingSource != "" {
			return ErrPaymentCompletionConflict
		}
		if err := updateCompletedTopUpPaidAtEvidenceTx(
			tx, topUp, &reconciliation, topUp.PaymentPaidAt, completion.PaidAtSource,
		); err != nil {
			return err
		}
		return nil
	}

	if existingSource == PaymentPaidAtSourceProviderQuery || existingSource == PaymentPaidAtSourceProviderAuthoritative {
		if !recordedPaidAt.Equal(incomingPaidAt) {
			return ErrPaymentCompletionConflict
		}
		return nil
	}
	if existingSource == "" {
		// Historical rows predate the explicit source column. They are eligible
		// for one compatibility upgrade only when both durable timestamps equal
		// the atomic local completion second and all other evidence matched above.
		atomicFallback := time.Unix(topUp.CompleteTime, 0).UTC()
		if !recordedPaidAt.Equal(atomicFallback) || !evidencePaidAt.Equal(atomicFallback) {
			return ErrPaymentCompletionConflict
		}
	} else if existingSource != PaymentPaidAtSourceCallbackLocalFallback {
		return ErrPaymentCompletionConflict
	}
	if err := ensureAgentPaymentPaidAtUpgradeableTx(tx, &reconciliation); err != nil {
		return err
	}
	if err := lockAgentPaymentPeriodMutationTx(tx, incomingPaidAt, reconciliation.EventID); err != nil {
		return ErrPaymentCompletionConflict
	}
	return updateCompletedTopUpPaidAtEvidenceTx(
		tx, topUp, &reconciliation, utcMicrosecondText(incomingPaidAt), PaymentPaidAtSourceProviderQuery,
	)
}

func ensureAgentPaymentPaidAtUpgradeableTx(tx *gorm.DB, reconciliation *AgentPaymentReconciliation) error {
	if tx == nil || reconciliation == nil ||
		reconciliation.Status != AgentPaymentReconciliationStatusPendingFee ||
		reconciliation.SourceSequence != 0 || reconciliation.OutboxSequence != 0 ||
		reconciliation.ReconciledAt != 0 || reconciliation.FeeEvidenceReference != nil ||
		reconciliation.ChannelFeeAmount != nil || reconciliation.ProviderNetAmount != nil ||
		reconciliation.NetAmount != nil || reconciliation.NormalizedNetUAmount != nil ||
		(reconciliation.LockedBy != "" && reconciliation.LockedUntil > common.GetTimestamp()) {
		return ErrPaymentCompletionConflict
	}
	if !tx.Migrator().HasTable(&AgentEventOutbox{}) {
		return ErrPaymentCompletionConflict
	}
	var outboxCount int64
	if err := tx.Model(&AgentEventOutbox{}).
		Where("event_id = ? OR (source_order_id = ? AND order_version = ?)",
			reconciliation.EventID, reconciliation.SourceOrderID, reconciliation.OrderVersion).
		Count(&outboxCount).Error; err != nil || outboxCount != 0 {
		return ErrPaymentCompletionConflict
	}
	return nil
}

func updateCompletedTopUpPaidAtEvidenceTx(
	tx *gorm.DB,
	topUp *TopUp,
	reconciliation *AgentPaymentReconciliation,
	paidAtText string,
	paidAtSource string,
) error {
	if tx == nil || topUp == nil || reconciliation == nil || paidAtText == "" || paidAtSource == "" {
		return ErrPaymentCompletionConflict
	}
	topUpUpdate := tx.Model(&TopUp{}).
		Where("id = ? AND payment_paid_at = ? AND payment_paid_at_source = ?", topUp.Id, topUp.PaymentPaidAt, topUp.PaymentPaidAtSource).
		Updates(map[string]any{"payment_paid_at": paidAtText, "payment_paid_at_source": paidAtSource})
	if topUpUpdate.Error != nil || topUpUpdate.RowsAffected != 1 {
		return ErrPaymentCompletionConflict
	}
	evidenceUpdate := tx.Model(&AgentPaymentReconciliation{}).
		Where("id = ? AND paid_at = ? AND paid_at_source = ?", reconciliation.ID, reconciliation.PaidAt, reconciliation.PaidAtSource).
		Updates(map[string]any{"paid_at": paidAtText, "paid_at_source": paidAtSource})
	if evidenceUpdate.Error != nil || evidenceUpdate.RowsAffected != 1 {
		return ErrPaymentCompletionConflict
	}
	topUp.PaymentPaidAt = paidAtText
	topUp.PaymentPaidAtSource = paidAtSource
	reconciliation.PaidAt = paidAtText
	reconciliation.PaidAtSource = paidAtSource
	return nil
}
