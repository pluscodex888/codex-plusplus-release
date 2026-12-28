package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

const modelStatusInterval = 5 * time.Minute
const modelStatusBatch = 1000

// The existing log and signed receipt transactions persist results first.
// This checkpoint is a rebuildable, bounded projection, never a billing ledger.
type modelStatusCheckpoint struct {
	LastAttemptAt int64                          `json:"last_attempt_at"`
	Version       int                            `json:"version"`
	LogID         int64                          `json:"log_id"`
	PoolAt        int64                          `json:"pool_at"`
	PoolID        string                         `json:"pool_id"`
	Ready         bool                           `json:"ready"`
	Requests      map[string]*modelStatusRequest `json:"requests"`
	Reports       map[string]*ModelStatusReport  `json:"reports"`
}

var statusSnapshots = struct {
	sync.RWMutex
	reports map[string]*ModelStatusReport
}{reports: make(map[string]*ModelStatusReport)}
var modelStatusWorkerOnce sync.Once

// CachedModelStatus never reads a file/database or schedules background work.
func CachedModelStatus(window string) *ModelStatusReport {
	statusSnapshots.RLock()
	defer statusSnapshots.RUnlock()
	return statusSnapshots.reports[window]
}

func publishModelStatus(reports map[string]*ModelStatusReport) {
	statusSnapshots.Lock()
	statusSnapshots.reports = reports
	statusSnapshots.Unlock()
}

func loadModelStatusCheckpoint(path string, now int64) (*modelStatusCheckpoint, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return &modelStatusCheckpoint{Version: 1, PoolAt: now - 31*86400, Requests: make(map[string]*modelStatusRequest), Reports: make(map[string]*ModelStatusReport)}, nil
	}
	if err != nil {
		return nil, err
	}
	defer file.Close()
	var state modelStatusCheckpoint
	if err = json.NewDecoder(io.LimitReader(file, 64<<20)).Decode(&state); err != nil {
		return nil, err
	}
	if state.Version != 1 || state.Requests == nil || len(state.Requests) > modelStatusMaxRecords {
		return nil, errors.New("invalid_status_checkpoint")
	}
	return &state, nil
}

func saveModelStatusCheckpoint(path string, state *modelStatusCheckpoint) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path+".tmp", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if err = json.NewEncoder(file).Encode(state); err == nil {
		err = file.Sync()
	}
	closeErr := file.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(path+".tmp", path)
}

type modelStatusPoolResult struct {
	PoolStageRequest `gorm:"embedded"`
	ReceiptJSON      string
}

func reconcileModelStatusPool(state *modelStatusCheckpoint, rows []modelStatusPoolResult) error {
	for _, row := range rows {
		r := state.Requests[row.RequestID]
		if r == nil {
			r = &modelStatusRequest{}
			state.Requests[row.RequestID] = r
		}
		applyModelStatusReceipt(r, row.PoolStageRequest, row.ReceiptJSON)
	}
	if len(state.Requests) > modelStatusMaxRecords {
		return ErrModelStatusWindowTooLarge
	}
	return nil
}

// Each cursor advances only after its bounded batch is incorporated. Overlap
// reconciles late commits; restarts reuse the durable cursor instead of history.
func updateModelStatusCheckpoint(ctx context.Context, state *modelStatusCheckpoint, to int64) (bool, error) {
	cutoff := to - 31*86400 // retain the leading partial six-hour bucket of the 30d view
	for id, r := range state.Requests {
		if r.At < cutoff {
			delete(state.Requests, id)
		}
	}
	logCursor := max(int64(0), state.LogID-modelStatusBatch)
	logsDone, poolDone := false, false
	for batch := 0; batch < 200 && (!logsDone || !poolDone); batch++ {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if !logsDone {
			var logs []Log
			err := LOG_DB.WithContext(ctx).Select("id, request_id, created_at, type, model_name, is_stream, prompt_tokens, other").
				Where("id > ? AND created_at >= ? AND created_at < ? AND type IN ?", logCursor, cutoff, to, []int{LogTypeConsume, LogTypeError}).Order("id ASC").Limit(modelStatusBatch).Find(&logs).Error
			if err != nil {
				return false, err
			}
			ids := make([]string, 0, len(logs))
			for _, entry := range logs {
				mergeModelStatusLog(state.Requests, entry)
				logCursor = max(logCursor, int64(entry.Id))
				if entry.RequestId != "" {
					ids = append(ids, entry.RequestId)
				}
			}
			if len(state.Requests) > modelStatusMaxRecords {
				return false, ErrModelStatusWindowTooLarge
			}
			// A later billing log must not overwrite an already signed late failure.
			if len(ids) > 0 {
				var rows []modelStatusPoolResult
				err = DB.WithContext(ctx).Table("pool_stage_requests AS p").
					Select("p.request_id,p.requested_model,p.state,p.current_stage,p.updated_at,COALESCE(s.receipt_json,'') AS receipt_json").
					Joins("LEFT JOIN pool_billing_stages AS s ON s.request_id=p.request_id AND s.stage_index=p.current_stage").Where("p.request_id IN ?", ids).Find(&rows).Error
				if err != nil {
					return false, err
				}
				if err = reconcileModelStatusPool(state, rows); err != nil {
					return false, err
				}
			}
			state.LogID = max(state.LogID, logCursor)
			logsDone = len(logs) < modelStatusBatch
		}
		if !poolDone {
			var rows []modelStatusPoolResult
			// Materialize the bounded request batch before joining receipts.
			// MySQL otherwise sorts the entire joined history before LIMIT.
			batchQuery := DB.WithContext(ctx).Model(&PoolStageRequest{}).
				Select("request_id,requested_model,state,current_stage,updated_at").
				Where("(updated_at > ? OR (updated_at = ? AND request_id > ?)) AND updated_at >= ? AND updated_at < ?", state.PoolAt, state.PoolAt, state.PoolID, cutoff, to).
				Order("updated_at ASC,request_id ASC").Limit(modelStatusBatch)
			err := DB.WithContext(ctx).Table("(?) AS p", batchQuery).
				Select("p.request_id,p.requested_model,p.state,p.current_stage,p.updated_at,COALESCE(s.receipt_json,'') AS receipt_json").
				Joins("LEFT JOIN pool_billing_stages AS s ON s.request_id=p.request_id AND s.stage_index=p.current_stage").
				Order("p.updated_at ASC,p.request_id ASC").Find(&rows).Error
			if err != nil {
				return false, err
			}
			if err = reconcileModelStatusPool(state, rows); err != nil {
				return false, err
			}
			if len(rows) > 0 {
				last := rows[len(rows)-1]
				state.PoolAt, state.PoolID = last.UpdatedAt, last.RequestID
			}
			poolDone = len(rows) < modelStatusBatch
		}
	}
	if logsDone && poolDone {
		state.PoolAt, state.PoolID = to-300, ""
		return true, nil
	}
	return false, nil
}

func summarizeModelStatusCheckpoint(state *modelStatusCheckpoint, catalog []ModelPoolCatalogEntry, now int64) {
	reports := make(map[string]*ModelStatusReport, 4)
	for _, window := range []struct {
		name           string
		duration, step int64
	}{{"90m", 5400, 300}, {"24h", 86400, 1800}, {"7d", 7 * 86400, 7200}, {"30d", 30 * 86400, 21600}} {
		from := (now - window.duration) / window.step * window.step
		report := aggregateModelStatus(state.Requests, catalog, from, now, window.step)
		report.GeneratedAt = now
		reports[window.name] = report
	}
	state.Ready = true
	state.Reports = reports
}

func RunModelStatusAggregation(ctx context.Context) {
	modelStatusWorkerOnce.Do(func() { runModelStatusAggregation(ctx) })
}

func runModelStatusAggregation(ctx context.Context) {
	path := os.Getenv("MODEL_STATUS_STATE_FILE")
	if path == "" {
		path = "/data/model-status/checkpoint.json"
	}
	state, err := loadModelStatusCheckpoint(path, time.Now().Unix())
	if err != nil {
		common.SysError(fmt.Sprintf("model_status_checkpoint_load_failed type=%T", err))
		return
	}
	publishModelStatus(state.Reports)
	if remaining := time.Until(time.Unix(state.LastAttemptAt+300, 0)); state.Ready && remaining > 0 {
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
	ticker := time.NewTicker(modelStatusInterval)
	defer ticker.Stop()
	for {
		// Slow/backlogged work is bounded and cannot overlap the next cycle.
		budget := 60 * time.Second
		if !state.Ready {
			budget = 180 * time.Second
		} // one bounded, resumable historical backfill
		cycle, cancel := context.WithTimeout(ctx, budget)
		now := time.Now().Unix() - 1
		state.LastAttemptAt = now
		ready, cycleErr := updateModelStatusCheckpoint(cycle, state, now)
		if cycleErr == nil && ready {
			catalog, catalogErr := GetEnabledModelPoolCatalog()
			if catalogErr != nil {
				cycleErr = catalogErr
			} else {
				summarizeModelStatusCheckpoint(state, catalog, now)
			}
		}
		cancel()
		// Save results and cursor before exposing the new aggregates to readers.
		saveErr := saveModelStatusCheckpoint(path, state)
		if saveErr == nil {
			publishModelStatus(state.Reports)
		}
		if cycleErr != nil || saveErr != nil {
			common.SysError(fmt.Sprintf("model_status_aggregation_failed query_type=%T persistence_type=%T", cycleErr, saveErr))
		} else {
			common.SysLog(fmt.Sprintf("model_status_aggregation_saved requests=%d ready=%t interval_seconds=300", len(state.Requests), ready))
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
