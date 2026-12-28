package model

import (
	"errors"
	"strconv"
	"time"

	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type UserGiftCreditDetail struct {
	OriginalVouchers        string `json:"original_vouchers,omitempty"`
	RemainingVouchers       string `json:"remaining_vouchers,omitempty"`
	ConsumedVouchers        string `json:"consumed_vouchers,omitempty"`
	ExpiredVouchers         string `json:"expired_vouchers,omitempty"`
	ID                      string `json:"id"`
	SourceType              string `json:"source_type"`
	OriginalQuota           string `json:"original_quota"`
	RemainingQuota          string `json:"remaining_quota"`
	ConsumedQuota           string `json:"consumed_quota"`
	ExpiredUnusedQuota      string `json:"expired_unused_quota"`
	ExpiresAt               int64  `json:"expires_at"`
	Status                  string `json:"status"`
	AllocationPolicyVersion string `json:"allocation_policy_version"`
	CreatedAt               int64  `json:"created_at"`
}

type UserWalletDetails struct {
	VoucherStoreOnly bool                   `json:"voucher_store_only"`
	PointsEnabled    bool                   `json:"points_enabled"`
	PointsBalance    string                 `json:"points_balance,omitempty"`
	VoucherBalance   string                 `json:"voucher_balance,omitempty"`
	PaidQuota        string                 `json:"paid_quota"`
	GiftQuota        string                 `json:"gift_quota"`
	TotalQuota       string                 `json:"total_quota"`
	NextGiftExpiry   int64                  `json:"next_gift_expiry"`
	GiftCredits      []UserGiftCreditDetail `json:"gift_credits"`
	Page             int                    `json:"page"`
	PageSize         int                    `json:"page_size"`
	Total            int64                  `json:"total"`
}

// GetUserWalletDetails returns the permanent paid balance and each expiring
// promotional batch for the authenticated account. Quota values are decimal
// strings so a 64-bit balance is never rounded by JavaScript.
func GetUserWalletDetails(userID, page, pageSize int) (*UserWalletDetails, error) {
	if page < 1 {
		page = 1
	}
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	if _, err := ExpireGiftQuotaForUser(userID); err != nil {
		return nil, err
	}

	var user User
	if err := DB.Select("paid_quota", "gift_quota", "gift_quota_expires_at", "quota").First(&user, userID).Error; err != nil {
		return nil, err
	}

	query := DB.Model(&GiftCredit{}).Where("user_id = ?", userID)
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}

	credits := make([]GiftCredit, 0, pageSize)
	if err := query.Order("status ASC, expires_at ASC, id ASC").
		Offset((page - 1) * pageSize).Limit(pageSize).Find(&credits).Error; err != nil {
		return nil, err
	}

	details := make([]UserGiftCreditDetail, 0, len(credits))
	for i := range credits {
		consumed := credits[i].OriginalQuota - credits[i].RemainingQuota - credits[i].ExpiredUnusedQuota
		if consumed < 0 {
			consumed = 0
		}
		details = append(details, UserGiftCreditDetail{
			ID:                      strconv.Itoa(credits[i].Id),
			SourceType:              credits[i].SourceType,
			OriginalQuota:           strconv.FormatInt(int64(credits[i].OriginalQuota), 10),
			RemainingQuota:          strconv.FormatInt(int64(credits[i].RemainingQuota), 10),
			ConsumedQuota:           strconv.FormatInt(int64(consumed), 10),
			ExpiredUnusedQuota:      strconv.FormatInt(int64(credits[i].ExpiredUnusedQuota), 10),
			ExpiresAt:               credits[i].ExpiresAt,
			Status:                  credits[i].Status,
			AllocationPolicyVersion: credits[i].AllocationPolicyVersion,
			CreatedAt:               credits[i].CreatedAt,
		})
	}

	result := &UserWalletDetails{
		PaidQuota:      strconv.FormatInt(int64(user.PaidQuota), 10),
		GiftQuota:      strconv.FormatInt(int64(user.GiftQuota), 10),
		TotalQuota:     strconv.FormatInt(int64(user.Quota), 10),
		NextGiftExpiry: user.GiftQuotaExpiresAt,
		GiftCredits:    details,
		Page:           page,
		PageSize:       pageSize,
		Total:          total,
	}
	if WalletVoucherStoreEnabled() {
		result.VoucherStoreOnly = true
		result.TotalQuota = result.PaidQuota
	}
	if WalletPointsEnabled() {
		rate, err := WalletQuotaPerCNY()
		if err != nil {
			return nil, err
		}
		quotaPerPoint := rate.Mul(decimal.New(7, -3))
		result.PointsEnabled = true
		paidExact := decimal.NewFromInt(int64(user.PaidQuota))
		var carry WalletPointsCarry
		if err := DB.First(&carry, "user_id = ?", userID).Error; err == nil {
			remainder, err := decimal.NewFromString(carry.Remainder)
			if err != nil {
				return nil, err
			}
			paidExact = paidExact.Add(remainder)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		result.PointsBalance = paidExact.DivRound(quotaPerPoint, 6).String()
		giftExact := decimal.NewFromInt(int64(user.GiftQuota))
		var receipts []WalletPointsCredit
		if err := DB.Where("user_id = ? AND kind = ?", userID, "voucher").Find(&receipts).Error; err != nil {
			return nil, err
		}
		remainders := map[int]decimal.Decimal{}
		for _, receipt := range receipts {
			remainder, err := decimal.NewFromString(receipt.QuotaRemainder)
			if err != nil {
				return nil, err
			}
			remainders[receipt.GiftCreditID] = remainder
		}
		currentFractions := map[int]decimal.Decimal{}
		for id, fraction := range remainders {
			currentFractions[id] = fraction
		}
		if WalletVoucherStoreEnabled() {
			var states []WalletVoucherLotState
			if err := DB.Where("gift_credit_id IN (?)", DB.Model(&GiftCredit{}).Select("id").Where("user_id = ?", userID)).Find(&states).Error; err != nil {
				return nil, err
			}
			for _, state := range states {
				fraction, err := decimal.NewFromString(state.RemainingFraction)
				if err != nil {
					return nil, err
				}
				currentFractions[state.GiftCreditID] = fraction
			}
		}
		var unexpired []GiftCredit
		if err := DB.Select("id").Where("user_id = ? AND expires_at > ?", userID, time.Now().Unix()).Find(&unexpired).Error; err != nil {
			return nil, err
		}
		for _, lot := range unexpired {
			giftExact = giftExact.Add(currentFractions[lot.Id])
		}
		result.VoucherBalance = giftExact.DivRound(quotaPerPoint, 6).String()
		for i := range credits {
			remainder := remainders[credits[i].Id]
			details[i].OriginalVouchers = decimal.NewFromInt(int64(credits[i].OriginalQuota)).Add(remainder).DivRound(quotaPerPoint, 6).String()
			remaining := decimal.NewFromInt(int64(credits[i].RemainingQuota))
			expired := decimal.NewFromInt(int64(credits[i].ExpiredUnusedQuota))
			if credits[i].ExpiresAt > time.Now().Unix() {
				remaining = remaining.Add(currentFractions[credits[i].Id])
			} else {
				expired = expired.Add(currentFractions[credits[i].Id])
			}
			details[i].RemainingVouchers = remaining.DivRound(quotaPerPoint, 6).String()
			details[i].ExpiredVouchers = expired.DivRound(quotaPerPoint, 6).String()
			consumed := decimal.NewFromInt(int64(credits[i].OriginalQuota)).Add(remainder).Sub(remaining).Sub(expired)
			consumed = decimal.Max(consumed, decimal.Zero)
			details[i].ConsumedVouchers = consumed.DivRound(quotaPerPoint, 6).String()
		}
	}
	return result, nil
}
