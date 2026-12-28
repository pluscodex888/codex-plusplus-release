package model

import (
	"context"
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AdjustTokenQuotaSynchronous commits one token adjustment without the batch
// queue. Positive delta refunds quota; negative delta consumes it. Reservation
// checks use the locked database row, not an asynchronously refreshed cache.
func AdjustTokenQuotaSynchronous(tokenID int, key string, delta int, requireAvailable bool) error {
	if tokenID <= 0 || key == "" {
		return errors.New("invalid token billing identity")
	}
	if delta == 0 {
		return nil
	}
	accessedAt := common.GetTimestamp()
	err := DB.Transaction(func(tx *gorm.DB) error {
		var token Token
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ?", tokenID).
			First(&token).Error; err != nil {
			return err
		}
		if token.Key != key {
			return errors.New("token billing identity mismatch")
		}
		if requireAvailable && delta < 0 && !token.UnlimitedQuota && token.RemainQuota < -delta {
			return errors.New("token quota is not enough")
		}
		return tx.Model(&Token{}).Where("id = ?", tokenID).Updates(map[string]any{
			"remain_quota":  gorm.Expr("remain_quota + ?", delta),
			"used_quota":    gorm.Expr("used_quota - ?", delta),
			"accessed_time": accessedAt,
		}).Error
	})
	if err != nil {
		return err
	}
	if common.RedisEnabled {
		// Keep concurrent ordinary requests' cached deltas. Never create a token
		// hash containing only quota fields when the complete cache entry expired.
		const adjustCachedToken = `if redis.call('EXISTS', KEYS[1]) == 0 then return 0 end
redis.call('HINCRBY', KEYS[1], 'RemainQuota', ARGV[1])
redis.call('HINCRBY', KEYS[1], 'UsedQuota', -tonumber(ARGV[1]))
redis.call('HSET', KEYS[1], 'AccessedTime', ARGV[2])
return 1`
		cacheKey := fmt.Sprintf("token:%s", common.GenerateHMAC(key))
		if err := common.RDB.Eval(context.Background(), adjustCachedToken, []string{cacheKey}, delta, accessedAt).Err(); err != nil {
			common.SysLog("failed to update token cache after committed synchronous billing: " + err.Error())
			if invalidateErr := cacheDeleteToken(key); invalidateErr != nil {
				common.SysLog("failed to invalidate token cache after committed synchronous billing: " + invalidateErr.Error())
			}
		}
	}
	// Redis is a projection. Returning a refundable error after the SQL commit
	// would replay the same adjustment and double-charge or double-refund.
	return nil
}
