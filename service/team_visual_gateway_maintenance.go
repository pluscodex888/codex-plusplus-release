package service

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const (
	teamVisualNonceCleanupInterval      = time.Minute
	teamVisualNonceCleanupBatch         = 256
	teamVisualNonceCleanupMaxBatches    = 16
	teamVisualNonceCleanupProbeTimeout  = time.Second
	teamVisualNonceCleanupWorkTimeout   = 4 * time.Second
	teamVisualNonceCleanupFinishTimeout = time.Second
)

// RegisterTeamVisualGatewayMaintenance joins the existing master-only system
// task runner and its SQL per-type lease. No independent timer is started.
func RegisterTeamVisualGatewayMaintenance() {
	RegisterSystemTaskHandler(&teamVisualGatewayNonceCleanupHandler{})
}

type teamVisualGatewayNonceCleanupHandler struct{ nextProbe atomic.Int64 }

func (*teamVisualGatewayNonceCleanupHandler) Type() string {
	return model.SystemTaskTypeTeamVisualGatewayNonceCleanup
}
func (*teamVisualGatewayNonceCleanupHandler) Enabled() bool { return true }
func (*teamVisualGatewayNonceCleanupHandler) Interval() time.Duration {
	return teamVisualNonceCleanupInterval
}
func (*teamVisualGatewayNonceCleanupHandler) NewPayload() any { return nil }

// Cleanup remains available after the visual feature/key is disabled. Only
// expired rows cause a durable task; empty installations create no history.
func (h *teamVisualGatewayNonceCleanupHandler) ScheduledPayload(now time.Time, latest *model.SystemTask) (any, bool) {
	if latest != nil && now.Unix()-latest.UpdatedAt < int64(teamVisualNonceCleanupInterval.Seconds()) {
		return nil, false
	}
	// Calendar handlers run on the shared runner's 15-second scheduler pass.
	// Bound empty/error probes too, without creating an empty durable task.
	previous := h.nextProbe.Load()
	if now.UnixNano() < previous || !h.nextProbe.CompareAndSwap(previous, now.Add(teamVisualNonceCleanupInterval).UnixNano()) {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), teamVisualNonceCleanupProbeTimeout)
	defer cancel()
	expired, err := model.HasExpiredTeamVisualGatewayNonce(ctx, model.DB, now)
	if err != nil {
		common.SysLog(fmt.Sprintf("team visual gateway nonce cleanup probe failed: %v", err))
		return nil, false
	}
	return nil, expired
}

type teamVisualNonceCleanupResult struct {
	Cutoff          int64 `json:"cutoff"`
	Deleted         int64 `json:"deleted"`
	Batches         int   `json:"batches"`
	BatchLimit      int   `json:"batch_limit"`
	MaxBatches      int   `json:"max_batches"`
	BacklogPossible bool  `json:"backlog_possible"`
}

func (*teamVisualGatewayNonceCleanupHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	// Removal obeys lease cancellation; the final bounded status write may
	// record cancellation only if the original SQL lease still belongs to us.
	started := time.Now().UTC()
	totalCtx, stopTotal := context.WithDeadline(context.WithoutCancel(ctx), started.Add(teamVisualNonceCleanupWorkTimeout+teamVisualNonceCleanupFinishTimeout))
	defer stopTotal()
	workCtx, stopWork := context.WithTimeout(ctx, teamVisualNonceCleanupWorkTimeout)
	defer stopWork()
	result := teamVisualNonceCleanupResult{Cutoff: started.Unix(), BatchLimit: teamVisualNonceCleanupBatch, MaxBatches: teamVisualNonceCleanupMaxBatches}
	var runErr error
	for result.Batches < teamVisualNonceCleanupMaxBatches {
		if runErr = workCtx.Err(); runErr != nil {
			break
		}
		var deleted int64
		deleted, runErr = model.PruneTeamVisualGatewayNonces(workCtx, model.DB, started, teamVisualNonceCleanupBatch)
		if runErr != nil {
			break
		}
		result.Batches++
		result.Deleted += deleted
		if deleted < teamVisualNonceCleanupBatch {
			break
		}
	}
	result.BacklogPossible = result.Batches == teamVisualNonceCleanupMaxBatches
	status, outwardError := model.SystemTaskStatusSucceeded, ""
	if runErr != nil {
		status, outwardError = model.SystemTaskStatusFailed, "team_visual_gateway_nonce_cleanup_failed"
		common.SysLog(fmt.Sprintf("team visual gateway nonce cleanup task=%s deleted=%d failed: %v", task.TaskID, result.Deleted, runErr))
	}
	finishCtx, stopFinish := context.WithTimeout(totalCtx, teamVisualNonceCleanupFinishTimeout)
	defer stopFinish()
	if err := model.FinishSystemTaskWithContext(finishCtx, task.TaskID, runnerID, status, result, outwardError); err != nil {
		common.SysLog(fmt.Sprintf("team visual gateway nonce cleanup task=%s could not persist bounded result: %v", task.TaskID, err))
	}
}
