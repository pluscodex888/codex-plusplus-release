package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	checkpointImportCleanupInterval = time.Minute
	checkpointImportCleanupTimeout  = 5 * time.Second
	checkpointImportCleanupBatch    = 64
)

var checkpointImportCleanupOnce sync.Once

// StartContextSummaryCheckpointCleanup must follow successful master database
// initialization. It never runs the broader source/history sweeper. Concurrent
// masters are safe: the store locks the session, rechecks expiry/epoch, and only
// clears a payload whose has_payload flag is still set.
func StartContextSummaryCheckpointCleanup(ctx context.Context) {
	if ctx == nil || !common.IsMasterNode || model.DB == nil {
		return
	}
	checkpointImportCleanupOnce.Do(func() {
		store := model.NewContextSummaryStore(model.DB, nil)
		go func() {
			ticker := time.NewTicker(checkpointImportCleanupInterval)
			defer ticker.Stop()
			for {
				if ctx.Err() != nil {
					return
				}
				count, err := runCheckpointImportCleanupOnce(ctx, store)
				if err != nil {
					// Never log SQL text, ciphertext, session IDs or raw errors.
					code := "store_unavailable"
					if errors.Is(err, context.DeadlineExceeded) {
						code = "deadline_exceeded"
					} else if errors.Is(err, context.Canceled) {
						code = "canceled"
					}
					logger.LogError(ctx, fmt.Sprintf("checkpoint_import_cleanup count=%d code=%s", count, code))
				} else if count > 0 {
					logger.LogInfo(ctx, fmt.Sprintf("checkpoint_import_cleanup count=%d code=cleared", count))
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	})
}

func runCheckpointImportCleanupOnce(parent context.Context, store *model.ContextSummaryStore) (int64, error) {
	if parent == nil || store == nil {
		return 0, model.ErrContextSummaryInvalid
	}
	ctx, cancel := context.WithTimeout(parent, checkpointImportCleanupTimeout)
	defer cancel()
	return store.ExpireCheckpointImportsBatch(ctx, checkpointImportCleanupBatch)
}
