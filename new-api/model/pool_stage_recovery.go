package model

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// RebindUnstartedPoolStageRequest changes only a stale control-plane revision.
// The same row lock serializes billing grants, cancellation and this operation.
// Neither a completed nor an uncertain stage is eligible for replay.
func RebindUnstartedPoolStageRequest(ctx context.Context, expected PoolStageRequest, revision string, allowSameRevision bool) (PoolStageRequest, error) {
	if revision == "" || revision == expected.PlanRevision && !allowSameRevision || len(revision) > 128 {
		return PoolStageRequest{}, ErrPoolStageConflict
	}
	var result PoolStageRequest
	err := withDatabaseWriteRetry(func() error {
		return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, err := poolRequestTx(tx, expected.RequestID)
			if err != nil {
				return err
			}
			if current.State != "active" || current.CurrentStage != -1 || current.ExpiresAt <= common.GetTimestamp() {
				return ErrPoolStageInactive
			}
			identity := *current
			identity.State, identity.CurrentStage, identity.Version, identity.UpdatedAt = expected.State, expected.CurrentStage, expected.Version, expected.UpdatedAt
			if identity != expected {
				return ErrPoolStageConflict
			}
			var count int64
			if err := tx.Model(&PoolBillingStage{}).Where("request_id = ?", current.RequestID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrPoolStageConflict
			}
			references := make([]string, 0, 34)
			for stage := 0; stage <= 16; stage++ {
				references = append(references, PoolStageBillingReference(current.RequestID, current.PlanRevision, stage), PoolStageBillingReference(current.RequestID, revision, stage))
			}
			if err := tx.Model(&PoolStageAmountOperation{}).Where("billing_reference IN ?", references).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return ErrPoolStageConflict
			}
			if err := tx.Model(current).Update("plan_revision", revision).Error; err != nil {
				return err
			}
			current.PlanRevision = revision
			result = *current
			return nil
		})
	})
	return result, err
}
