package model

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/QuantumNous/new-api/pkg/walletpoints"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

var ErrWalletCheckinMember = errors.New("仅会员可参与签到活动")
var ErrWalletCheckinClaimed = errors.New("该日期奖励已领取")
var ErrWalletCheckinDay = errors.New("该日期不可签到或补签")
var ErrWalletCheckinConfirm = errors.New("补签需要确认扣除100积分")
var walletCheckinZone = time.FixedZone("Asia/Shanghai", 8*60*60)

type WalletCheckinDay struct {
	Day          int    `json:"day"`
	Date         string `json:"date"`
	Vouchers     int64  `json:"vouchers"`
	Status       string `json:"status"`
	MakeupPoints int64  `json:"makeup_points"`
}
type WalletCheckinCalendar struct {
	CycleID  int64              `json:"cycle_id"`
	PlanCode string             `json:"plan_code"`
	EndsAt   int64              `json:"ends_at"`
	Days     []WalletCheckinDay `json:"days"`
}

func walletCheckinCalendarTx(tx *gorm.DB, userID int, now time.Time) (*WalletCheckinCalendar, *WalletMembership, error) {
	if !WalletVoucherStoreEnabled() || userID <= 0 {
		return nil, nil, ErrWalletCheckinMember
	}
	var cycle WalletMembership
	err := tx.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now.Unix(), now.Unix()).Order("id DESC").First(&cycle).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, ErrWalletCheckinMember
	}
	if err != nil {
		return nil, nil, err
	}
	start := time.Unix(cycle.StartsAt, 0).In(walletCheckinZone)
	first := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, walletCheckinZone)
	today := walletpoints.CheckinDate(now)
	length := int((cycle.EndsAt - cycle.StartsAt + 86399) / 86400)
	if length > 30 {
		length = 30
	}
	var records []Checkin
	if err := tx.Where("user_id = ? AND checkin_date >= ? AND checkin_date <= ?", userID, first.Format("2006-01-02"), first.AddDate(0, 0, length-1).Format("2006-01-02")).Find(&records).Error; err != nil {
		return nil, nil, err
	}
	claimed := map[string]bool{}
	for _, record := range records {
		claimed[record.CheckinDate] = true
	}
	// Previously delivered weekly rewards count as claimed. Never revoke them or
	// mint a second bonus when moving an existing member to the check-in calendar.
	var delivered []WalletMembershipGrant
	if err := tx.Where("cycle_id = ? AND kind = ? AND delivered_at > ?", cycle.ID, "voucher", 0).Find(&delivered).Error; err != nil {
		return nil, nil, err
	}
	legacyDays := []int{1, 7, 14, 21}
	for _, grant := range delivered {
		if grant.Period >= 0 && grant.Period < len(legacyDays) {
			claimed[first.AddDate(0, 0, legacyDays[grant.Period]-1).Format("2006-01-02")] = true
		}
	}
	calendar := &WalletCheckinCalendar{CycleID: cycle.ID, PlanCode: cycle.PlanCode, EndsAt: cycle.EndsAt, Days: []WalletCheckinDay{}}
	for day := 1; day <= length; day++ {
		date := first.AddDate(0, 0, day-1).Format("2006-01-02")
		units := cycle.CheckinVouchers
		if cycle.VouchersPerGrant > 0 && (day == 1 || day == 7 || day == 14 || day == 21) {
			units = cycle.VouchersPerGrant
		}
		row := WalletCheckinDay{Day: day, Date: date, Vouchers: units, Status: "upcoming"}
		if date == today {
			row.Status = "today"
		} else if date < today {
			row.Status = "missed"
			row.MakeupPoints = 100
		}
		if claimed[date] {
			row.Status = "claimed"
			row.MakeupPoints = 0
		}
		calendar.Days = append(calendar.Days, row)
	}
	return calendar, &cycle, nil
}

func GetWalletMemberCheckinCalendar(userID int, now time.Time) (*WalletCheckinCalendar, error) {
	var result *WalletCheckinCalendar
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := lockWalletMembershipUserTx(tx, userID); err != nil {
			return err
		}
		var err error
		result, _, err = walletCheckinCalendarTx(tx, userID, now)
		return err
	})
	return result, err
}

// Exact point spending retains the paid remainder, without touching vouchers.
// The enclosing claim transaction is the idempotency boundary for this debit.
func spendWalletCheckinPointsTx(tx *gorm.DB, userID int, units int64, key string, now int64) error {
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return err
	}
	var user User
	if err := tx.First(&user, userID).Error; err != nil {
		return err
	}
	carry := WalletPointsCarry{UserID: userID, Remainder: "0"}
	if err := tx.First(&carry, "user_id = ?", userID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	fraction, err := decimal.NewFromString(carry.Remainder)
	if err != nil {
		return err
	}
	if fraction.IsNegative() || !fraction.LessThan(decimal.NewFromInt(1)) || user.PaidQuota < 0 {
		return errors.New("invalid paid balance precision")
	}
	remaining := decimal.NewFromInt(int64(user.PaidQuota)).Add(fraction).Sub(decimal.NewFromInt(units).Mul(rate).Mul(decimal.New(7, -3)))
	if remaining.IsNegative() {
		return errors.New("积分不足，补签需要100积分")
	}
	whole64 := remaining.Floor().IntPart()
	if whole64 < 0 || whole64 > math.MaxInt32 || whole64 > int64(user.PaidQuota) {
		return errors.New("invalid paid balance range")
	}
	whole := int(whole64)
	removed := user.PaidQuota - whole
	user.PaidQuota = whole
	user.Quota -= removed
	if err := tx.Model(&user).Updates(map[string]any{"paid_quota": user.PaidQuota, "quota": user.Quota}).Error; err != nil {
		return err
	}
	carry.Remainder = remaining.Sub(decimal.NewFromInt(int64(whole))).String()
	if err := tx.Save(&carry).Error; err != nil {
		return err
	}
	return appendQuotaTransactionTx(tx, &user, QuotaAccountPaid, QuotaEventDebit, -removed, "checkin_makeup", key, 0, 0, 0, now)
}

func ClaimWalletMemberCheckin(userID, day int, confirmMakeup bool, now time.Time) (*Checkin, error) {
	return claimWalletMemberCheckin(userID, day, 0, confirmMakeup, now)
}
func ClaimWalletMemberCheckinForCycle(userID, day int, cycleID int64, confirmMakeup bool, now time.Time) (*Checkin, error) {
	if cycleID <= 0 {
		return nil, ErrWalletCheckinDay
	}
	return claimWalletMemberCheckin(userID, day, cycleID, confirmMakeup, now)
}
func claimWalletMemberCheckin(userID, day int, expectedCycleID int64, confirmMakeup bool, now time.Time) (*Checkin, error) {
	var result *Checkin
	err := withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockWalletMembershipUserTx(tx, userID); err != nil {
				return err
			}
			calendar, cycle, err := walletCheckinCalendarTx(tx, userID, now)
			if err != nil {
				return err
			}
			if expectedCycleID != 0 && expectedCycleID != cycle.ID {
				return ErrWalletCheckinDay
			}
			var target *WalletCheckinDay
			for i := range calendar.Days {
				row := &calendar.Days[i]
				if row.Day == day || day == 0 && row.Date == walletpoints.CheckinDate(now) {
					target = row
					break
				}
			}
			if target == nil {
				return ErrWalletCheckinDay
			}
			if target.Status == "claimed" {
				return ErrWalletCheckinClaimed
			}
			if target.Status != "today" && target.Status != "missed" {
				return ErrWalletCheckinDay
			}
			if target.Status == "missed" && !confirmMakeup {
				return ErrWalletCheckinConfirm
			}
			// A confirmation for a free daily claim cannot silently become a paid makeup.
			if target.Status == "today" && confirmMakeup {
				return ErrWalletCheckinDay
			}
			key := fmt.Sprintf("member-calendar:%d:%d", cycle.ID, target.Day)
			if target.MakeupPoints > 0 {
				if err := spendWalletCheckinPointsTx(tx, userID, target.MakeupPoints, key, now.Unix()); err != nil {
					return err
				}
			}
			rate, err := decimal.NewFromString(cycle.QuotaPerCNY)
			if err != nil || !rate.IsPositive() {
				return errors.New("invalid membership credit snapshot")
			}
			credit, err := creditWalletUnitsFromSourceTx(tx, userID, "voucher", target.Vouchers, "checkin", key, rate, now.Add(walletpoints.VoucherDuration).Unix(), now.Unix())
			if err != nil {
				return err
			}
			result = &Checkin{UserId: userID, CheckinDate: target.Date, QuotaAwarded: int(credit.Quota), VouchersAwarded: target.Vouchers, CreatedAt: now.Unix(), MembershipCycleID: cycle.ID, MembershipDay: target.Day, PointsSpent: target.MakeupPoints}
			return tx.Create(result).Error
		})
	})
	if err != nil {
		return nil, err
	}
	refreshUserQuotaCache(userID)
	return result, nil
}
