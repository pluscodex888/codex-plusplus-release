package model

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The monetary ledger remains authoritative. Conversion records change the
// denomination presented to the customer; they NEVER mint another balance.
// This also preserves in-flight holds, original lot expiry, and refund links.
type WalletPointsMigration struct {
	UserID           int    `gorm:"primaryKey;autoIncrement:false"`
	Version          string `gorm:"type:varchar(32);not null"`
	PaidQuota        int64  `gorm:"not null"`
	GiftQuota        int64  `gorm:"not null"`
	TotalQuota       int64  `gorm:"not null"`
	LegacyDebtQuota  int64  `gorm:"not null"`
	Points           string `gorm:"type:varchar(96);not null"`
	Vouchers         string `gorm:"type:varchar(96);not null"`
	QuotaPerCNY      string `gorm:"type:varchar(64);not null"`
	GiftSnapshotJSON string `gorm:"type:text;not null"`
	SourceDigest     string `gorm:"type:char(64);not null"`
	BackupSHA256     string `gorm:"type:char(64);not null"`
	CreatedAt        int64  `gorm:"not null"`
}

type WalletPointsMigrationReport struct {
	Version         string `json:"version"`
	Users           int    `json:"users"`
	AlreadyMigrated int    `json:"already_migrated"`
	Migrated        int    `json:"migrated"`
	PaidQuota       string `json:"paid_quota"`
	GiftQuota       string `json:"gift_quota"`
	TotalQuota      string `json:"total_quota"`
	LegacyDebtQuota string `json:"legacy_debt_quota"`
	Points          string `json:"points"`
	Vouchers        string `json:"vouchers"`
	Digest          string `json:"digest"`
	BackupSHA256    string `json:"backup_sha256,omitempty"`
}

// RunWalletPointsMigration previews by default. Apply requires the exact
// preview digest and the verified backup identity; all markers commit together.
// User and lot balances are untouched in both modes, including expired lots.
func RunWalletPointsMigration(apply bool, expectedDigest, backupSHA256 string) (*WalletPointsMigrationReport, error) {
	if apply {
		backup, err := hex.DecodeString(backupSHA256)
		if len(expectedDigest) != 64 || err != nil || len(backup) != 32 {
			return nil, errors.New("migration requires preview digest and backup SHA256")
		}
	}
	rate, err := WalletQuotaPerCNY()
	if err != nil {
		return nil, err
	}
	report := &WalletPointsMigrationReport{Version: "legacy-value-v1", BackupSHA256: backupSHA256}
	err = DB.Transaction(func(tx *gorm.DB) error {
		var users []User
		query := tx.Select("id", "paid_quota", "gift_quota", "quota").Order("id")
		if apply {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Find(&users).Error; err != nil {
			return err
		}
		var markers []WalletPointsMigration
		paid, gift, total, debt := decimal.Zero, decimal.Zero, decimal.Zero, decimal.Zero
		hash := sha256.New()
		for _, user := range users {
			// Historical overdraws can predate the paid/gift split. Preserve
			// their negative total without manufacturing or forgiving assets.
			legacyDebt := user.Quota < 0 && user.PaidQuota == 0 && user.GiftQuota == 0
			if (!legacyDebt && int64(user.PaidQuota)+int64(user.GiftQuota) != int64(user.Quota)) || user.PaidQuota < 0 || user.GiftQuota < 0 {
				return fmt.Errorf("wallet invariant failed for user %d", user.Id)
			}
			var credits []GiftCredit
			query := tx.Where("user_id = ?", user.Id).Order("id")
			if apply {
				query = query.Clauses(clause.Locking{Strength: "UPDATE"})
			}
			if err := query.Find(&credits).Error; err != nil {
				return err
			}
			// Only financial identity and expiry; no user names or provider data.
			type lot struct {
				ID                           int
				Original, Remaining, Expired int
				ExpiresAt                    int64
				Status                       string
			}
			lots := make([]lot, 0, len(credits))
			for _, credit := range credits {
				lots = append(lots, lot{credit.Id, credit.OriginalQuota, credit.RemainingQuota, credit.ExpiredUnusedQuota, credit.ExpiresAt, credit.Status})
			}
			encoded, err := common.Marshal(lots)
			if err != nil {
				return err
			}
			quotaPerPoint := rate.Mul(decimal.New(7, -3))
			marker := WalletPointsMigration{UserID: user.Id, Version: report.Version, PaidQuota: int64(user.PaidQuota), GiftQuota: int64(user.GiftQuota), TotalQuota: int64(user.Quota), Points: decimal.NewFromInt(int64(user.PaidQuota)).DivRound(quotaPerPoint, 12).String(), Vouchers: decimal.NewFromInt(int64(user.GiftQuota)).DivRound(quotaPerPoint, 12).String(), QuotaPerCNY: rate.String(), GiftSnapshotJSON: string(encoded)}
			if legacyDebt {
				marker.LegacyDebtQuota = -int64(user.Quota)
				debt = debt.Add(decimal.NewFromInt(marker.LegacyDebtQuota))
			}
			canonical, err := common.Marshal(marker)
			if err != nil {
				return err
			}
			digest := sha256.Sum256(canonical)
			marker.SourceDigest = hex.EncodeToString(digest[:])
			hash.Write([]byte(marker.SourceDigest + "\n"))
			var count int64
			if err := tx.Model(&WalletPointsMigration{}).Where("user_id = ? AND version = ?", user.Id, report.Version).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				report.AlreadyMigrated++
			} else {
				markers = append(markers, marker)
			}
			paid = paid.Add(decimal.NewFromInt(int64(user.PaidQuota)))
			gift = gift.Add(decimal.NewFromInt(int64(user.GiftQuota)))
			total = total.Add(decimal.NewFromInt(int64(user.Quota)))
		}
		report.Users = len(users)
		report.PaidQuota, report.GiftQuota, report.TotalQuota = paid.String(), gift.String(), total.String()
		report.LegacyDebtQuota = debt.String()
		report.Points = paid.DivRound(rate.Mul(decimal.New(7, -3)), 12).String()
		report.Vouchers = gift.DivRound(rate.Mul(decimal.New(7, -3)), 12).String()
		report.Digest = hex.EncodeToString(hash.Sum(nil))
		if !apply || len(markers) == 0 {
			return nil
		}
		if !strings.EqualFold(report.Digest, expectedDigest) {
			return errors.New("balances changed since preview; take a fresh preview before applying")
		}
		for i := range markers {
			markers[i].BackupSHA256 = backupSHA256
			markers[i].CreatedAt = time.Now().Unix()
		}
		if err := tx.CreateInBatches(markers, 100).Error; err != nil {
			return err
		}
		report.Migrated = len(markers)
		return nil
	})
	return report, err
}
