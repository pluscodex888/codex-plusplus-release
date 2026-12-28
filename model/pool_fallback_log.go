package model

import (
	"errors"
	"fmt"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// RecordPoolFallbackLogs projects completed refunds into the existing usage
// list. It never moves money, invents usage, or treats an outstanding reserve
// as a refund. The next reserved stage is evidence that fallback actually began.
func RecordPoolFallbackLogs(requestID string) error {
	if LOG_DB == nil {
		return errors.New("pool_fallback_log_database_unavailable")
	}
	return withDatabaseWriteRetry(func() error {
		return timedPoolStageTransaction(requestID, "fallback_log", func(tx *gorm.DB) error {
			request, err := poolRequestForUpdateTx(tx, requestID)
			if err != nil {
				return err
			}
			var stages []PoolBillingStage
			if err = tx.Select("billing_reference", "stage_index", "fallback_log_recorded", "state", "output_committed", "actual_quota", "actual_model", "updated_at", "reserved_quota").
				Where("request_id = ?", requestID).Order("stage_index ASC").Find(&stages).Error; err != nil {
				return err
			}
			pending := false
			for i := 0; i+1 < len(stages); i++ {
				s := stages[i]
				pending = pending || !s.FallbackLogRecorded && s.State == "refunded" && !s.OutputCommitted && s.ActualQuota == 0
			}
			if !pending {
				return nil
			}
			if _, err = advancePoolRequestTx(tx, request); err != nil {
				return err
			}
			logDB := LOG_DB
			if LOG_DB == DB {
				logDB = tx
			}
			// Only metadata identifies an already published fallback. Do not fetch
			// full error Content or repeat that fetch for each failed stage while
			// holding the request lock. Preserve all original log bytes in storage.
			var existing []struct{ Other string }
			if err = logDB.Model(&Log{}).Select("other").Where("request_id = ? AND type = ?", requestID, LogTypeError).Find(&existing).Error; err != nil {
				return err
			}
			published := make(map[string]bool, len(existing))
			for _, row := range existing {
				var meta struct {
					Reference string `json:"pool_fallback_reference"`
				}
				if common.UnmarshalJsonStr(row.Other, &meta) == nil && meta.Reference != "" {
					published[meta.Reference] = true
				}
			}
			var authorization struct {
				ChannelID int    `json:"channel_id"`
				Group     string `json:"owned_using_group"`
				IsStream  bool   `json:"is_stream"`
				TokenName string `json:"token_name"`
			}
			if err = common.UnmarshalJsonStr(request.AuthorizationJSON, &authorization); err != nil {
				return err
			}
			var user User
			if err = tx.Unscoped().Select("id", "username").First(&user, request.UserID).Error; err != nil {
				return err
			}
			if authorization.TokenName == "" {
				var token Token
				if err = tx.Unscoped().Select("id", "name").First(&token, request.TokenID).Error; err == nil {
					authorization.TokenName = token.Name
				} else if !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
			}
			for i := 0; i+1 < len(stages); i++ {
				failed, next := stages[i], stages[i+1]
				if failed.FallbackLogRecorded || failed.State != "refunded" || failed.OutputCommitted || failed.ActualQuota != 0 {
					continue
				}
				// A per-request SQL lock serializes publishers. When logs use a
				// separate DB, recover an insert committed before a process crash
				// by inspecting only this request's (at most 17) attempt records.
				if !published[failed.BillingReference] {
					entry := Log{
						UserId: request.UserID, Username: user.Username, TokenId: request.TokenID, TokenName: authorization.TokenName,
						CreatedAt: failed.UpdatedAt, Type: LogTypeError, ModelName: failed.ActualModel,
						ChannelId: authorization.ChannelID, Group: authorization.Group, IsStream: authorization.IsStream,
						RequestId: requestID, Quota: 0,
						Content: fmt.Sprintf("因为出现错误，已回退至【%s】。", next.ActualModel),
						Other: common.MapToJsonStr(map[string]any{
							"pool_fallback_reference": failed.BillingReference, "pool_stage_index": failed.StageIndex,
							"requested_model": request.RequestedModel, "actual_model": failed.ActualModel,
							"fallback_model": next.ActualModel, "pool_stage_refunded": true,
							"reserved_quota": failed.ReservedQuota, "refunded_quota": failed.ReservedQuota,
						}),
					}
					if err = logDB.Create(&entry).Error; err != nil {
						return err
					}
					published[failed.BillingReference] = true
				}
				if err = tx.Model(&PoolBillingStage{}).Where("billing_reference = ?", failed.BillingReference).Update("fallback_log_recorded", true).Error; err != nil {
					return err
				}
			}
			return nil
		})
	})
}

// ReconcilePoolFallbackLogs also backfills existing ledger entries. Bounded
// batches run off the generation path; completed rows are never recreated after
// log retention removes them. No receipt, balance, or tool execution is changed.
func ReconcilePoolFallbackLogs(limit int) (int, error) {
	if limit <= 0 || limit > 64 {
		limit = 64
	}
	var ids []string
	err := DB.Model(&PoolBillingStage{}).Select("request_id").
		Where("state = ? AND fallback_log_recorded = ? AND output_committed = ? AND actual_quota = ?", "refunded", false, false, 0).
		Where("EXISTS (SELECT 1 FROM pool_billing_stages AS next_stage WHERE next_stage.request_id = pool_billing_stages.request_id AND next_stage.stage_index > pool_billing_stages.stage_index)").
		Limit(limit).Pluck("request_id", &ids).Error
	if err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(ids))
	completed := 0
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err = RecordPoolFallbackLogs(id); err != nil {
			return completed, err
		}
		completed++
	}
	return completed, nil
}
