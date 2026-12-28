package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWalletMembershipActive = errors.New("membership is active; purchase after expiry")
var ErrWalletMembershipPending = errors.New("a membership payment is pending")
var ErrWalletMembershipOrder = errors.New("membership order is expired or conflicts with recorded payment")

// One purchase slot per user serializes all tiers, including unpaid orders.
// Financial callbacks must claim the slot inside the payment transaction.
type WalletMembershipSlot struct {
	UserID        int    `gorm:"primaryKey;autoIncrement:false"`
	OrderKey      string `gorm:"type:varchar(128);not null"`
	PlanCode      string `gorm:"type:varchar(32);not null"`
	ReservedUntil int64  `gorm:"not null"`
	CycleID       int64  `gorm:"not null"`
	QuotaPerCNY   string `gorm:"type:varchar(64);not null"`
	PlanSnapshot  string `gorm:"type:text;not null"`
}

// Every paid period is immutable; renewal creates a new period after expiry.
type WalletMembership struct {
	ID               int64  `json:"id" gorm:"primaryKey"`
	UserID           int    `json:"user_id" gorm:"not null;index:idx_wallet_member_active,priority:1"`
	OrderKey         string `json:"-" gorm:"type:varchar(128);not null;uniqueIndex"`
	PlanCode         string `json:"plan_code" gorm:"type:varchar(32);not null"`
	PolicyVersion    string `json:"-" gorm:"type:varchar(32);not null"`
	StartsAt         int64  `json:"starts_at" gorm:"not null"`
	EndsAt           int64  `json:"ends_at" gorm:"not null;index:idx_wallet_member_active,priority:3"`
	Status           string `json:"status" gorm:"type:varchar(16);not null;index:idx_wallet_member_active,priority:2"`
	Points           int64  `json:"points" gorm:"not null"`
	VouchersPerGrant int64  `json:"vouchers_per_grant" gorm:"not null"`
	CheckinVouchers  int64  `json:"checkin_vouchers" gorm:"not null"`
	QuotaPerCNY      string `json:"-" gorm:"type:varchar(64);not null"`
	LotteryPerPeriod int    `json:"lottery_per_period" gorm:"not null"`
}

// Grant rows are durable outbox entries created with the membership payment.
// Credits and DeliveredAt must commit together in the eventual grant worker.
type WalletMembershipGrant struct {
	ID          int64  `gorm:"primaryKey"`
	CycleID     int64  `gorm:"not null;uniqueIndex:idx_wallet_member_grant"`
	Kind        string `gorm:"type:varchar(16);not null;uniqueIndex:idx_wallet_member_grant"`
	Period      int    `gorm:"not null;uniqueIndex:idx_wallet_member_grant"`
	UserID      int    `gorm:"not null;index"`
	Units       int64  `gorm:"not null"`
	DueAt       int64  `gorm:"not null;index"`
	DeliveredAt int64  `gorm:"not null"`
	ExpiresAt   int64  `gorm:"not null"`
}

// Model bindings are explicit permissions, independent of global model prices.
// No prefix or model-family matching is permitted.
type WalletMembershipModelPermission struct {
	ID         int64  `json:"id" gorm:"primaryKey"`
	PlanCode   string `json:"plan_code" gorm:"type:varchar(32);not null;uniqueIndex:idx_wallet_member_model"`
	ModelID    string `json:"model_id" gorm:"type:varchar(128);not null;uniqueIndex:idx_wallet_member_model"`
	Capability string `json:"capability" gorm:"type:varchar(32);not null"`
	Enabled    bool   `json:"enabled" gorm:"not null"`
	StartsAt   int64  `json:"starts_at" gorm:"not null"`
	EndsAt     int64  `json:"ends_at" gorm:"not null"`
}

// WalletMembershipModelFree never infers membership from a user group or an
// older quota subscription. Both the paid cycle and exact permission must live.
func WalletMembershipModelFree(userID int, modelID string, now time.Time) (bool, error) {
	if userID <= 0 || modelID == "" {
		return false, nil
	}
	var cycle WalletMembership
	err := DB.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now.Unix(), now.Unix()).Order("id DESC").First(&cycle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	plan, err := walletpoints.PlanByCode(cycle.PlanCode)
	if err != nil {
		return false, err
	}
	var permission WalletMembershipModelPermission
	err = DB.Where("plan_code = ? AND model_id = ? AND enabled = ? AND starts_at <= ? AND (ends_at = 0 OR ends_at > ?)", cycle.PlanCode, modelID, true, now.Unix(), now.Unix()).First(&permission).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return walletpoints.AllowsCapability(plan, permission.Capability), nil
}

func SaveWalletMembershipModelPermission(permission *WalletMembershipModelPermission) error {
	if permission == nil || permission.ModelID == "" || len(permission.ModelID) > 128 || permission.StartsAt <= 0 || (permission.EndsAt != 0 && permission.EndsAt <= permission.StartsAt) {
		return ErrWalletMembershipOrder
	}
	plan, err := walletpoints.PlanByCode(permission.PlanCode)
	if err != nil {
		return err
	}
	if !walletpoints.AllowsCapability(plan, permission.Capability) {
		return walletpoints.ErrInvalidProduct
	}
	return DB.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "plan_code"}, {Name: "model_id"}}, DoUpdates: clause.AssignmentColumns([]string{"capability", "enabled", "starts_at", "ends_at"})}).Create(permission).Error
}

// Cancel only the matching unpaid order; an old callback cannot clear a new slot.
func CancelWalletMembershipReservationTx(tx *gorm.DB, userID int, orderKey string) error {
	if userID <= 0 || orderKey == "" {
		return ErrWalletMembershipOrder
	}
	if err := lockWalletMembershipUserTx(tx, userID); err != nil {
		return err
	}
	return tx.Model(&WalletMembershipSlot{}).Where("user_id = ? AND order_key = ? AND cycle_id = ?", userID, orderKey, 0).Update("reserved_until", 0).Error
}

func hasActiveWalletMembershipTx(tx *gorm.DB, userID int, now int64) (bool, error) {
	if userID <= 0 {
		return false, nil
	}
	var count int64
	err := tx.Model(&WalletMembership{}).Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now, now).Count(&count).Error
	return count > 0, err
}

func HasActiveWalletMembership(userID int, now time.Time) (bool, error) {
	return hasActiveWalletMembershipTx(DB, userID, now.Unix())
}

func lockWalletMembershipUserTx(tx *gorm.DB, userID int) error {
	var user User
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&user, userID).Error
}

// ReserveWalletMembershipTx must run in the same transaction as order creation.
func ReserveWalletMembershipTx(tx *gorm.DB, userID int, code, orderKey string, now, expiresAt time.Time) error {
	if userID <= 0 || orderKey == "" || len(orderKey) > 128 || !expiresAt.After(now) {
		return ErrWalletMembershipOrder
	}
	plan, err := walletpoints.PlanByCode(code)
	if err != nil {
		return err
	}
	planSnapshot, err := common.Marshal(plan)
	if err != nil {
		return err
	}
	if err := lockWalletMembershipUserTx(tx, userID); err != nil {
		return err
	}
	active, err := hasActiveWalletMembershipTx(tx, userID, now.Unix())
	if err != nil {
		return err
	}
	if active {
		return ErrWalletMembershipActive
	}
	var slot WalletMembershipSlot
	err = tx.First(&slot, "user_id = ?", userID).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil && slot.ReservedUntil > now.Unix() {
		if slot.OrderKey == orderKey && slot.PlanCode == code {
			return nil
		}
		return ErrWalletMembershipPending
	}
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return err
	}
	slot = WalletMembershipSlot{UserID: userID, OrderKey: orderKey, PlanCode: code, ReservedUntil: expiresAt.Unix(), QuotaPerCNY: rate.String(), PlanSnapshot: string(planSnapshot)}
	return tx.Save(&slot).Error
}

// ActivateWalletMembershipTx is only called after authoritative payment
// verification. A late payment is returned for reconciliation, never stacked.
func ActivateWalletMembershipTx(tx *gorm.DB, userID int, orderKey string, now time.Time) (*WalletMembership, error) {
	return activateWalletMembershipPaidAtTx(tx, userID, orderKey, now, now)
}

// A delayed verified callback may finish the same reserved order when paid on
// time. It must never replace a newer reservation or overlap an active cycle.
func activateWalletMembershipPaidAtTx(tx *gorm.DB, userID int, orderKey string, now, paidAt time.Time) (*WalletMembership, error) {
	if userID <= 0 || orderKey == "" {
		return nil, ErrWalletMembershipOrder
	}
	if err := lockWalletMembershipUserTx(tx, userID); err != nil {
		return nil, err
	}
	var previous WalletMembership
	err := tx.Where("order_key = ?", orderKey).First(&previous).Error
	if err == nil {
		if previous.UserID != userID {
			return nil, ErrWalletMembershipOrder
		}
		return &previous, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var slot WalletMembershipSlot
	if err = tx.First(&slot, "user_id = ?", userID).Error; err != nil {
		return nil, err
	}
	if slot.OrderKey != orderKey || slot.ReservedUntil <= paidAt.Unix() || paidAt.Unix() > now.Unix() {
		return nil, ErrWalletMembershipOrder
	}
	active, err := hasActiveWalletMembershipTx(tx, userID, now.Unix())
	if err != nil {
		return nil, err
	}
	if active {
		return nil, ErrWalletMembershipActive
	}
	var plan walletpoints.Plan
	if err := common.UnmarshalJsonStr(slot.PlanSnapshot, &plan); err != nil || plan.Code != slot.PlanCode || plan.Points <= 0 || plan.VouchersPerGrant <= 0 || plan.CheckinVouchers <= 0 {
		return nil, ErrWalletMembershipOrder
	}
	cycle := WalletMembership{UserID: userID, OrderKey: orderKey, PlanCode: plan.Code, PolicyVersion: walletpoints.Version, StartsAt: now.Unix(), EndsAt: now.Add(walletpoints.MembershipDuration).Unix(), Status: "active", Points: plan.Points, VouchersPerGrant: plan.VouchersPerGrant, CheckinVouchers: plan.CheckinVouchers}
	cycle.QuotaPerCNY = slot.QuotaPerCNY
	cycle.LotteryPerPeriod = plan.LotteryPerPeriod
	if err = tx.Create(&cycle).Error; err != nil {
		return nil, err
	}
	grants := []WalletMembershipGrant{{CycleID: cycle.ID, UserID: userID, Kind: "points", Units: plan.Points, DueAt: now.Unix()}}
	for period, due := range walletpoints.GrantTimes(now) {
		if WalletVoucherStoreEnabled() {
			break
		} // Vouchers are claimed through the member calendar.
		grants = append(grants, WalletMembershipGrant{CycleID: cycle.ID, UserID: userID, Kind: "voucher", Period: period, Units: plan.VouchersPerGrant, DueAt: due.Unix()})
	}
	if err = tx.Create(&grants).Error; err != nil {
		return nil, err
	}
	if err = tx.Model(&slot).Updates(map[string]any{"cycle_id": cycle.ID, "reserved_until": 0}).Error; err != nil {
		return nil, err
	}
	return &cycle, nil
}
