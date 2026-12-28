package model

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var ErrWalletMemberRateLimit = errors.New("membership_free_rate_limit")

func WalletMembershipFreeLimit(plan string) int {
	switch plan {
	case "platinum":
		return 15
	case "diamond":
		return 20
	default:
		return 10
	}
}

// One bounded sliding window per account, shared by tokens, models and replicas.
// The user row serializes admission even when this window has not been created.
type WalletMembershipFreeWindow struct {
	UserID   int    `gorm:"primaryKey;autoIncrement:false"`
	Requests string `gorm:"type:text;not null"`
}

type walletFreeAdmission struct {
	Request string `json:"request"`
	At      int64  `json:"at"`
}

func AdmitWalletMembershipFree(userID int, requestID string, now time.Time) error {
	if userID <= 0 || requestID == "" || len(requestID) > 256 {
		return errors.New("invalid membership request identity")
	}
	return DB.Transaction(func(tx *gorm.DB) error {
		if err := lockWalletMembershipUserTx(tx, userID); err != nil {
			return err
		}
		var membership WalletMembership
		memberErr := tx.Where("user_id = ? AND status = ? AND starts_at <= ? AND ends_at > ?", userID, "active", now.Unix(), now.Unix()).Order("id DESC").First(&membership).Error
		if memberErr != nil && !errors.Is(memberErr, gorm.ErrRecordNotFound) {
			return memberErr
		}
		limit := WalletMembershipFreeLimit(membership.PlanCode)
		window := WalletMembershipFreeWindow{UserID: userID}
		err := tx.First(&window, "user_id = ?", userID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var previous []walletFreeAdmission
		if window.Requests != "" {
			if err := common.UnmarshalJsonStr(window.Requests, &previous); err != nil {
				return err
			}
		}
		active := make([]walletFreeAdmission, 0, limit)
		for _, item := range previous {
			if item.At > now.Add(-time.Minute).UnixMilli() {
				if item.Request == requestID {
					return nil
				} // same request's internal retry
				active = append(active, item)
			}
		}
		if len(active) >= limit {
			return ErrWalletMemberRateLimit
		}
		active = append(active, walletFreeAdmission{Request: requestID, At: now.UnixMilli()})
		raw, err := common.Marshal(active)
		if err != nil {
			return err
		}
		window.Requests = string(raw)
		return tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "user_id"}}, DoUpdates: clause.AssignmentColumns([]string{"requests"})}).Create(&window).Error
	})
}
