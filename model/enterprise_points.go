package model

import (
	"errors"
	"fmt"
	"math"
	"os"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const EnterprisePointsVersion = "enterprise-points-v1"

// SQL dialects may scan DECIMAL as "100" or "100.00". The signed API uses
// the same canonical two-decimal cash representation on every database.
func EnterpriseMoneyString(value string) string {
	cents, err := enterpriseMoneyCents(value)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

func EnterprisePointsEnabled() bool {
	return WalletPointsEnabled() && os.Getenv("ENTERPRISE_POINTS_ENABLED") == "true"
}

func enterpriseRechargePricingVersion() string {
	if EnterprisePointsEnabled() {
		return EnterprisePointsVersion
	}
	return EnterprisePricingVersion
}

// Points are permanent. These balances are distinct from legacy integer-CNY
// enterprise balances; a transfer atomically debits this wallet and credits the
// member's existing paid-quota ledger through CreditWalletUnitsTx.
type EnterprisePointsWallet struct {
	EnterpriseID string `gorm:"type:varchar(64);primaryKey" json:"enterprise_id"`
	Available    int64  `gorm:"not null" json:"available_points,string"`
	Pending      int64  `gorm:"not null" json:"pending_points,string"`
	Revision     int64  `gorm:"not null" json:"revision"`
	UpdatedAt    int64  `gorm:"not null" json:"updated_at"`
}

type EnterprisePointsTransaction struct {
	ID              string `gorm:"type:varchar(64);primaryKey" json:"transaction_id"`
	EnterpriseID    string `gorm:"type:varchar(64);not null;index" json:"enterprise_id"`
	AnswerAccountID string `gorm:"type:varchar(64);not null" json:"answer_account_id"`
	ActorAccountID  string `gorm:"type:varchar(64);not null" json:"actor_account_id"`
	SourceKey       string `gorm:"type:varchar(128);not null;uniqueIndex" json:"source_key"`
	RequestDigest   string `gorm:"type:char(64);not null" json:"-"`
	EventType       string `gorm:"type:varchar(32);not null" json:"event_type"`
	PointsDelta     int64  `gorm:"not null" json:"points_delta,string"`
	AvailableAfter  int64  `gorm:"not null" json:"available_points_after,string"`
	ConvertedQuota  int64  `gorm:"not null" json:"converted_quota,string"`
	QuotaPerCNY     string `gorm:"type:varchar(64);not null" json:"-"`
	CreatedAt       int64  `gorm:"not null;index" json:"created_at"`
}

// Immutable payment entitlement. No expiry field exists on the spendable
// enterprise wallet. Both purchased and promotional units become paid points.
type EnterprisePointsPurchase struct {
	PointsVersion   string `gorm:"type:varchar(32);not null;default:''" json:"points_version,omitempty"`
	PurchasedPoints int64  `gorm:"not null;default:0" json:"purchased_points,string"`
	BonusPoints     int64  `gorm:"not null;default:0" json:"bonus_points,string"`
	TotalPoints     int64  `gorm:"not null;default:0" json:"total_points,string"`
}

func EnterprisePointsEntitlement(price int64) (EnterprisePointsPurchase, error) {
	if price <= 0 || price > math.MaxInt64/1375 {
		return EnterprisePointsPurchase{}, errors.New("invalid enterprise points price")
	}
	principal := price * 125
	if principal%10 != 0 {
		return EnterprisePointsPurchase{}, errors.New("fractional bonus is not supported")
	}
	return EnterprisePointsPurchase{EnterprisePointsVersion, principal, principal / 10, principal + principal/10}, nil
}

func ensureEnterprisePointsWalletTx(tx *gorm.DB, enterpriseID string) error {
	// Require the existing provisioned enterprise identity before creating its
	// points wallet; arbitrary signed caller input cannot create an enterprise.
	var parent EnterpriseWallet
	if err := tx.Where("enterprise_id = ?", enterpriseID).First(&parent).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&EnterprisePointsWallet{EnterpriseID: enterpriseID, Revision: 1, UpdatedAt: common.GetTimestamp()}).Error
}

func GetEnterprisePointsWallet(enterpriseID string) (*EnterprisePointsWallet, error) {
	var wallet EnterprisePointsWallet
	err := DB.Where("enterprise_id = ?", enterpriseID).First(&wallet).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if _, err = GetEnterpriseWallet(enterpriseID); err != nil {
			return nil, err
		}
		return &EnterprisePointsWallet{EnterpriseID: enterpriseID, Revision: 1}, nil
	}
	return &wallet, err
}

func ListEnterprisePointsTransactions(enterpriseID string) ([]EnterprisePointsTransaction, error) {
	rows := []EnterprisePointsTransaction{}
	err := DB.Where("enterprise_id = ?", enterpriseID).Order("created_at DESC, id DESC").Limit(100).Find(&rows).Error
	return rows, err
}

func reserveEnterprisePointsTx(tx *gorm.DB, order *EnterpriseRechargeOrder) error {
	cents, err := enterpriseMoneyCents(order.BaseAmount)
	if err != nil || cents%100 != 0 {
		return ErrEnterpriseInvariant
	}
	price := cents / 100
	expected, err := EnterprisePointsEntitlement(price)
	if err != nil || order.EnterprisePointsPurchase != expected || order.PricingVersion != EnterprisePointsVersion || order.CreditUnits != price || order.PackageCode != fmt.Sprintf("ENT_POINTS_%d", price) {
		return ErrEnterpriseInvariant
	}
	if err := ensureEnterprisePointsWalletTx(tx, order.EnterpriseID); err != nil {
		return err
	}
	var wallet EnterprisePointsWallet
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "enterprise_id = ?", order.EnterpriseID).Error; err != nil {
		return err
	}
	if wallet.Available < 0 || wallet.Pending < 0 || wallet.Available > math.MaxInt64-wallet.Pending || wallet.Available+wallet.Pending > math.MaxInt64-order.TotalPoints {
		return ErrEnterpriseInvariant
	}
	wallet.Pending += order.TotalPoints
	wallet.Revision++
	wallet.UpdatedAt = common.GetTimestamp()
	return tx.Save(&wallet).Error
}

// The original payment/commission event continues to describe the cash
// funding. In the SAME payment transaction the funded lot is fully exchanged
// for the snapshotted points, so it cannot also be allocated as legacy CNY.
func exchangeEnterprisePurchasePointsTx(tx *gorm.DB, order *EnterpriseRechargeOrder, wallet *EnterpriseWallet, lotID string, now int64) error {
	if order.PointsVersion == "" {
		return nil
	}
	if order.PointsVersion != EnterprisePointsVersion || wallet.AvailableCreditUnits < order.CreditUnits {
		return ErrEnterpriseInvariant
	}
	if _, err := creditEnterprisePointsPurchaseTx(tx, order, now); err != nil {
		return err
	}
	wallet.AvailableCreditUnits -= order.CreditUnits
	wallet.Revision++
	if err := tx.Save(wallet).Error; err != nil {
		return err
	}
	lotUpdate := tx.Model(&EnterpriseCreditLot{}).Where("id = ? AND remaining_credit_units = ?", lotID, order.CreditUnits).Updates(map[string]any{"remaining_credit_units": 0, "non_conversion_debited_cny": order.CreditUnits, "revision": 2})
	if lotUpdate.Error != nil {
		return lotUpdate.Error
	}
	if lotUpdate.RowsAffected != 1 {
		return ErrEnterpriseInvariant
	}
	return tx.Create(&EnterpriseWalletTransaction{ID: newEnterpriseID("ewt_"), EnterpriseID: order.EnterpriseID, EventType: "POINTS_PURCHASE", CreditUnitsDelta: -order.CreditUnits, AvailableAfter: wallet.AvailableCreditUnits, PendingOrdersAfter: wallet.PendingOrderCreditUnits, SourceType: "POINTS_PURCHASE", SourceID: order.ID, WalletRevision: wallet.Revision, CreatedAt: now}).Error
}

func creditEnterprisePointsPurchaseTx(tx *gorm.DB, order *EnterpriseRechargeOrder, now int64) (string, error) {
	var wallet EnterprisePointsWallet
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "enterprise_id = ?", order.EnterpriseID).Error; err != nil {
		return "", err
	}
	if order.TotalPoints <= 0 || wallet.Pending < order.TotalPoints || wallet.Available > math.MaxInt64-order.TotalPoints {
		return "", ErrEnterpriseInvariant
	}
	wallet.Pending -= order.TotalPoints
	wallet.Available += order.TotalPoints
	wallet.Revision++
	wallet.UpdatedAt = now
	if err := tx.Save(&wallet).Error; err != nil {
		return "", err
	}
	row := EnterprisePointsTransaction{ID: newEnterpriseID("ept_"), EnterpriseID: order.EnterpriseID, ActorAccountID: order.AcceptedBy, SourceKey: "purchase:" + order.ID, EventType: "PURCHASE", PointsDelta: order.TotalPoints, AvailableAfter: wallet.Available, CreatedAt: now}
	return row.ID, tx.Create(&row).Error
}

type EnterprisePointsTransferCommand struct {
	EnterpriseID    string
	AnswerAccountID string
	ActorAccountID  string
	Points          int64
	SourceKey       string
	RequestDigest   string
}

func TransferEnterprisePoints(cmd EnterprisePointsTransferCommand) (*EnterprisePointsTransaction, error) {
	if cmd.EnterpriseID == "" || len(cmd.EnterpriseID) > 64 || cmd.AnswerAccountID == "" || len(cmd.AnswerAccountID) > 64 || cmd.ActorAccountID == "" || len(cmd.ActorAccountID) > 64 || cmd.Points <= 0 || len(cmd.SourceKey) > 128 || cmd.SourceKey == "" || len(cmd.RequestDigest) != 64 {
		return nil, ErrEnterpriseInvariant
	}
	var result EnterprisePointsTransaction
	userID := 0
	err := DB.Transaction(func(tx *gorm.DB) error {
		var wallet EnterprisePointsWallet
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&wallet, "enterprise_id = ?", cmd.EnterpriseID).Error; err != nil {
			return err
		}
		err := tx.First(&result, "source_key = ?", cmd.SourceKey).Error
		if err == nil {
			if result.EnterpriseID != cmd.EnterpriseID || result.AnswerAccountID != cmd.AnswerAccountID || result.ActorAccountID != cmd.ActorAccountID || result.PointsDelta != -cmd.Points || result.RequestDigest != cmd.RequestDigest {
				return ErrEnterpriseConflict
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if wallet.Available < cmd.Points {
			return ErrEnterpriseInsufficient
		}
		// Membership is rechecked under the transaction lock. Only linked,
		// active child accounts can receive an enterprise allocation.
		var member EnterpriseMemberProjection
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("answer_account_id = ? AND enterprise_id = ? AND membership_status = ?", cmd.AnswerAccountID, cmd.EnterpriseID, "ACTIVE").First(&member).Error; err != nil {
			return ErrEnterpriseEmployeeAbsent
		}
		var user User
		if err := tx.Where("identity_provider = ? AND external_user_id = ? AND status = ?", "answer", cmd.AnswerAccountID, common.UserStatusEnabled).First(&user).Error; err != nil {
			return ErrEnterpriseEmployeeAbsent
		}
		rate, err := WalletQuotaPerCNY()
		if err != nil {
			return err
		}
		result = EnterprisePointsTransaction{ID: newEnterpriseID("ept_"), EnterpriseID: cmd.EnterpriseID, AnswerAccountID: cmd.AnswerAccountID, ActorAccountID: cmd.ActorAccountID, SourceKey: cmd.SourceKey, RequestDigest: cmd.RequestDigest, EventType: "ALLOCATION", PointsDelta: -cmd.Points, CreatedAt: time.Now().Unix()}
		credit, err := CreditWalletUnitsTx(tx, user.Id, "points", cmd.Points, "enterprise:"+result.ID, rate, 0, result.CreatedAt)
		if err != nil {
			return err
		}
		wallet.Available -= cmd.Points
		wallet.Revision++
		wallet.UpdatedAt = result.CreatedAt
		if err := tx.Save(&wallet).Error; err != nil {
			return err
		}
		result.AvailableAfter = wallet.Available
		result.ConvertedQuota = credit.Quota
		result.QuotaPerCNY = rate.String()
		userID = user.Id
		return tx.Create(&result).Error
	})
	if err == nil && userID > 0 {
		refreshUserQuotaCache(userID)
	}
	if err != nil {
		return nil, fmt.Errorf("enterprise points transfer: %w", err)
	}
	return &result, nil
}
