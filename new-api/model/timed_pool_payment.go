package model

import (
	"errors"
	"fmt"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

// Dedicated purchases never credit or debit the user's wallet.
type TimedPoolOrder struct {
	ID                int     `gorm:"primaryKey" json:"id"`
	TradeNo           string  `gorm:"size:64;uniqueIndex" json:"trade_no"`
	Date              string  `gorm:"size:10;index" json:"date"`
	UserID            int     `gorm:"index" json:"user_id"`
	PriceQuota        int     `json:"price_quota"`
	AmountCents       int64   `json:"amount_cents"`
	PaymentMethod     string  `gorm:"size:32" json:"payment_method"`
	Status            string  `gorm:"size:32;index" json:"status"`
	ProviderReference *string `gorm:"size:128;uniqueIndex" json:"-"`
	CreatedAt         int64   `json:"created_at"`
	ExpiresAt         int64   `gorm:"index" json:"expires_at"`
	PaidAt            int64   `json:"paid_at"`
}

func TimedPoolAmountCents(quota int) int64 {
	return decimal.NewFromInt(int64(quota)).Mul(decimal.NewFromInt(730)).Div(decimal.NewFromFloat(common.QuotaPerUnit)).Round(0).IntPart()
}

func expireTimedPoolOrders(tx *gorm.DB, now time.Time) error {
	var orders []TimedPoolOrder
	if err := tx.Where("status = ? AND expires_at <= ?", "pending", now.Unix()).Find(&orders).Error; err != nil {
		return err
	}
	for _, order := range orders {
		if err := tx.Model(&TimedPoolOrder{}).Where("id = ? AND status = ?", order.ID, "pending").Update("status", "expired").Error; err != nil {
			return err
		}
		if err := tx.Model(&TimedPoolDay{}).Where("date = ? AND reserved > 0", order.Date).UpdateColumn("reserved", gorm.Expr("reserved - 1")).Error; err != nil {
			return err
		}
	}
	return nil
}

func CreateTimedPoolOrder(userID int, date string, expectedPrice int, method string, now time.Time) (*TimedPoolOrder, error) {
	if userID <= 0 || date != now.In(timedPoolZone).Format("2006-01-02") {
		return nil, errors.New("仅可购买今日包时资格")
	}
	var order TimedPoolOrder
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			if err := expireTimedPoolOrders(tx, now); err != nil {
				return err
			}
			var pass TimedPoolPass
			if err := tx.Where("date = ? AND user_id = ?", date, userID).First(&pass).Error; err == nil {
				return errors.New("已拥有今日资格，无需重复支付")
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			err := tx.Where("date = ? AND user_id = ? AND status = ?", date, userID, "pending").First(&order).Error
			if err == nil {
				if order.PaymentMethod != method {
					return errors.New("已有待支付订单，请使用原支付方式或取消后重试")
				}
				return nil
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			var day TimedPoolDay
			if err := tx.First(&day, "date = ?", date).Error; err != nil {
				return err
			}
			if !day.SalesEnabled || day.Cancelled || now.Unix() >= day.EndsAt || day.PriceQuota != expectedPrice {
				return errors.New("销售已关闭或价格发生变化，请刷新")
			}
			cents := TimedPoolAmountCents(day.PriceQuota)
			if cents < 1 {
				return errors.New("包时售价必须至少为人民币一分")
			}
			result := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold + COALESCE(reserved, 0) < capacity AND sales_enabled = ?", date, true).UpdateColumn("reserved", gorm.Expr("COALESCE(reserved, 0) + 1"))
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("今日名额已售完或正在支付中")
			}
			order = TimedPoolOrder{TradeNo: "TP" + common.GetRandomString(24), Date: date, UserID: userID, PriceQuota: day.PriceQuota, AmountCents: cents, PaymentMethod: method, Status: "pending", CreatedAt: now.Unix(), ExpiresAt: min(now.Add(15*time.Minute).Unix(), day.EndsAt)}
			return tx.Create(&order).Error
		})
	})
	return &order, err
}

func CancelTimedPoolOrder(userID int, tradeNo string) error {
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			var order TimedPoolOrder
			if err := tx.Where("trade_no = ? AND user_id = ?", tradeNo, userID).First(&order).Error; err != nil {
				return err
			}
			if order.Status != "pending" {
				return errors.New("订单状态已变化，请刷新")
			}
			if err := tx.Model(&order).Update("status", "cancelled").Error; err != nil {
				return err
			}
			return tx.Model(&TimedPoolDay{}).Where("date = ? AND reserved > 0", order.Date).UpdateColumn("reserved", gorm.Expr("reserved - 1")).Error
		})
	})
}

// Called only after the gateway signature and merchant have been verified.
// A late/cancelled payment is durably retained for refund review, never silently
// lost, credited to the wallet, or used to oversell a released seat.
func CompleteTimedPoolOrder(tradeNo, method, amount, reference string, now time.Time) error {
	paid, err := decimal.NewFromString(amount)
	if err != nil || reference == "" || len(reference) > 128 {
		return errors.New("invalid payment evidence")
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			var order TimedPoolOrder
			if err := tx.First(&order, "trade_no = ?", tradeNo).Error; err != nil {
				return err
			}
			if !paid.Equal(decimal.NewFromInt(order.AmountCents).Div(decimal.NewFromInt(100))) || order.PaymentMethod != method {
				return errors.New("payment amount or method mismatch")
			}
			if order.Status == "paid" || order.Status == "refund_required" {
				if order.ProviderReference == nil || *order.ProviderReference != reference {
					return errors.New("payment reference mismatch")
				}
				return nil
			}
			var day TimedPoolDay
			if err := tx.First(&day, "date = ?", order.Date).Error; err != nil {
				return err
			}
			status := "refund_required"
			if order.Status == "pending" {
				if day.Reserved < 1 {
					return errors.New("payment reservation missing")
				}
				if now.Unix() < order.ExpiresAt && now.Unix() < day.EndsAt {
					status = "paid"
					if err := tx.Create(&TimedPoolPass{Date: order.Date, UserID: order.UserID, PriceQuota: order.PriceQuota, PurchasedAt: now.Unix()}).Error; err != nil {
						return err
					}
					if err := tx.Model(&TimedPoolDay{}).Where("date = ?", day.Date).UpdateColumn("sold", gorm.Expr("sold + 1")).Error; err != nil {
						return err
					}
				}
				if err := tx.Model(&TimedPoolDay{}).Where("date = ?", day.Date).UpdateColumn("reserved", gorm.Expr("reserved - 1")).Error; err != nil {
					return err
				}
			}
			return tx.Model(&order).Updates(map[string]interface{}{"status": status, "provider_reference": reference, "paid_at": now.Unix()}).Error
		})
	})
}

func LatestTimedPoolOrder(userID int, date string) (*TimedPoolOrder, error) {
	var order TimedPoolOrder
	err := DB.Where("user_id = ? AND date = ?", userID, date).Order("id DESC").First(&order).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read timed pool payment: %w", err)
	}
	return &order, nil
}
