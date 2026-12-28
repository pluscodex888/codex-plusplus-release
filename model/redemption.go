package model

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"

	"gorm.io/gorm"
)

type Redemption struct {
	Id             int            `json:"id"`
	UserId         int            `json:"user_id"`
	Key            string         `json:"key" gorm:"type:char(32);uniqueIndex"`
	Status         int            `json:"status" gorm:"default:1"`
	Name           string         `json:"name" gorm:"index"`
	Quota          int            `json:"quota" gorm:"default:100"`
	GiftTTLSeconds int64          `json:"gift_ttl_seconds" gorm:"not null;default:0"`
	CreatedTime    int64          `json:"created_time" gorm:"bigint"`
	RedeemedTime   int64          `json:"redeemed_time" gorm:"bigint"`
	Count          int            `json:"count" gorm:"-:all"` // only for api request
	Keys           []string       `json:"keys" gorm:"-:all"`  // optional externally-issued keys (for example AGC- agent codes)
	UsedUserId     int            `json:"used_user_id"`
	DeletedAt      gorm.DeletedAt `gorm:"index"`
	ExpiredTime    int64          `json:"expired_time" gorm:"bigint"` // 过期时间，0 表示不过期
}

func GetAllRedemptions(startIdx int, num int) (redemptions []*Redemption, total int64, err error) {
	// 开始事务
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	// 获取总数
	err = tx.Model(&Redemption{}).Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 获取分页数据
	err = tx.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// 提交事务
	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func SearchRedemptions(keyword string, status string, startIdx int, num int) (redemptions []*Redemption, total int64, err error) {
	tx := DB.Begin()
	if tx.Error != nil {
		return nil, 0, tx.Error
	}
	defer func() {
		if r := recover(); r != nil {
			tx.Rollback()
		}
	}()

	query := tx.Model(&Redemption{})

	if keyword != "" {
		if id, err := strconv.Atoi(keyword); err == nil {
			query = query.Where("id = ? OR name LIKE ?", id, keyword+"%")
		} else {
			query = query.Where("name LIKE ?", keyword+"%")
		}
	}

	if status != "" {
		now := common.GetTimestamp()
		switch status {
		case "expired":
			query = query.Where(
				"status = ? AND expired_time != 0 AND expired_time < ?",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusEnabled):
			query = query.Where(
				"status = ? AND (expired_time = 0 OR expired_time >= ?)",
				common.RedemptionCodeStatusEnabled,
				now,
			)
		case strconv.Itoa(common.RedemptionCodeStatusDisabled):
			query = query.Where("status = ?", common.RedemptionCodeStatusDisabled)
		case strconv.Itoa(common.RedemptionCodeStatusUsed):
			query = query.Where("status = ?", common.RedemptionCodeStatusUsed)
		}
	}

	// Get total count
	err = query.Count(&total).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	// Get paginated data
	err = query.Order("id desc").Limit(num).Offset(startIdx).Find(&redemptions).Error
	if err != nil {
		tx.Rollback()
		return nil, 0, err
	}

	if err = tx.Commit().Error; err != nil {
		return nil, 0, err
	}

	return redemptions, total, nil
}

func GetRedemptionById(id int) (*Redemption, error) {
	if id == 0 {
		return nil, errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	var err error = nil
	err = DB.First(&redemption, "id = ?", id).Error
	return &redemption, err
}

func Redeem(key string, userId int) (quota int, err error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return 0, errors.New("未提供兑换码")
	}
	if userId == 0 {
		return 0, errors.New("无效的 user id")
	}
	redemption := &Redemption{}
	isAgentCode := IsAgentRedemptionCode(key)

	keyCol := "`key`"
	if common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		keyCol = `"key"`
	}
	common.RandomSleep()
	err = DB.Transaction(func(tx *gorm.DB) error {
		err := tx.Set("gorm:query_option", "FOR UPDATE").Where(keyCol+" = ?", key).First(redemption).Error
		if err != nil {
			return errors.New("无效的兑换码")
		}
		now := common.GetTimestamp()
		// AGC redemption is backed by a durable binding outbox. A client can
		// retry after the HTTP response was lost or while binding is pending.
		// Converge that retry to the original grant instead of reporting the
		// code as disabled/used.
		if isAgentCode && redemption.Status == common.RedemptionCodeStatusUsed && redemption.UsedUserId == userId {
			if err := ensureAgentRedemptionBindingOutboxTx(tx, redemption, userId, redemption.RedeemedTime, now); err != nil {
				return err
			}
			quota = redemption.Quota
			return nil
		}
		if redemption.Status != common.RedemptionCodeStatusEnabled {
			return errors.New("该兑换码已被使用")
		}
		if redemption.ExpiredTime != 0 &&
			((isAgentCode && redemption.ExpiredTime <= now) ||
				(!isAgentCode && redemption.ExpiredTime < now)) {
			return errors.New("该兑换码已过期")
		}
		expiresAt := giftQuotaExpiry(now)
		if isAgentCode && redemption.GiftTTLSeconds > 0 {
			expiresAt = now + redemption.GiftTTLSeconds
		}
		_, err = CreditGiftQuotaTx(tx, userId, redemption.Quota, "redemption", fmt.Sprintf("redemption:%d", redemption.Id), expiresAt)
		if err != nil {
			return err
		}
		if isAgentCode {
			if err := ensureAgentRedemptionBindingOutboxTx(tx, redemption, userId, now, now); err != nil {
				return err
			}
		}
		redemption.RedeemedTime = now
		redemption.Status = common.RedemptionCodeStatusUsed
		redemption.UsedUserId = userId
		err = tx.Save(redemption).Error
		return err
	})
	if err != nil {
		common.SysError("redemption failed: " + err.Error())
		return 0, ErrRedeemFailed
	}
	RecordLog(userId, LogTypeTopup, fmt.Sprintf("通过兑换码充值 %s，兑换码ID %d", logger.LogQuota(redemption.Quota), redemption.Id))
	return redemption.Quota, nil
}

// ensureAgentRedemptionBindingOutboxTx makes the AGC redemption side effect
// idempotent and repairs an outbox row left by a response lost at the commit
// boundary.
func ensureAgentRedemptionBindingOutboxTx(tx *gorm.DB, redemption *Redemption, userId int, redeemedAt, now int64) error {
	if redemption == nil || !IsAgentRedemptionCode(redemption.Key) {
		return errors.New("agent redemption code is invalid")
	}
	if redeemedAt <= 0 {
		redeemedAt = now
	}
	var existing AgentRedemptionBindingOutbox
	lookup := tx.Where("redemption_id = ?", redemption.Id).First(&existing)
	if lookup.Error == nil {
		if existing.UserID != userId || existing.RedemptionCode != redemption.Key {
			return errors.New("agent redemption binding outbox idempotency conflict")
		}
		return nil
	}
	if !errors.Is(lookup.Error, gorm.ErrRecordNotFound) {
		return fmt.Errorf("find agent redemption binding outbox: %w", lookup.Error)
	}
	accountID, err := canonicalPaymentAccountIDTx(tx, userId)
	if err != nil {
		return fmt.Errorf("resolve agent redemption account: %w", err)
	}
	if err := tx.Create(&AgentRedemptionBindingOutbox{
		RedemptionID: redemption.Id, UserID: userId, AccountID: accountID,
		RedemptionCode: redemption.Key, Status: AgentRedemptionBindingStatusPending,
		AvailableAt: now, RedeemedAt: redeemedAt, CreatedAt: now,
	}).Error; err != nil {
		return fmt.Errorf("create agent redemption binding outbox: %w", err)
	}
	return nil
}

func (redemption *Redemption) Insert() error {
	var err error
	err = DB.Create(redemption).Error
	return err
}

func InsertRedemptions(redemptions []*Redemption) error {
	if len(redemptions) == 0 {
		return errors.New("redemptions are required")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		return tx.Create(redemptions).Error
	})
}

func (redemption *Redemption) SelectUpdate() error {
	// This can update zero values
	return DB.Model(redemption).Select("redeemed_time", "status").Updates(redemption).Error
}

// Update Make sure your token's fields is completed, because this will update non-zero values
func (redemption *Redemption) Update() error {
	var err error
	err = DB.Model(redemption).Select("name", "status", "quota", "redeemed_time", "expired_time").Updates(redemption).Error
	return err
}

func (redemption *Redemption) Delete() error {
	var err error
	err = DB.Delete(redemption).Error
	return err
}

func DeleteRedemptionById(id int) (err error) {
	if id == 0 {
		return errors.New("id 为空！")
	}
	redemption := Redemption{Id: id}
	err = DB.Where(redemption).First(&redemption).Error
	if err != nil {
		return err
	}
	return redemption.Delete()
}

func DeleteInvalidRedemptions() (int64, error) {
	now := common.GetTimestamp()
	result := DB.Where("status IN ? OR (status = ? AND expired_time != 0 AND expired_time < ?)", []int{common.RedemptionCodeStatusUsed, common.RedemptionCodeStatusDisabled}, common.RedemptionCodeStatusEnabled, now).Delete(&Redemption{})
	return result.RowsAffected, result.Error
}
