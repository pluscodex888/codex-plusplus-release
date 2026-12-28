package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Model status is request-level availability, never per-attempt channel health.
// Only aggregates leave the model layer; request IDs, receipts and identities do not.
type ModelStatusCounts struct {
	Requests        int      `json:"requests"`
	Success         int      `json:"success"`
	Failure         int      `json:"failure"`
	Unknown         int      `json:"unknown"`
	Canceled        int      `json:"canceled"`
	FallbackSuccess int      `json:"fallback_success"`
	SuccessRate     *float64 `json:"success_rate"`
}
type ModelStatusBucket struct {
	At int64 `json:"at"`
	ModelStatusCounts
}
type ModelStatusRow struct {
	Model string `json:"model"`
	ModelStatusCounts
	FirstTokenP50 *float64            `json:"first_token_p50_ms"`
	FirstTokenP90 *float64            `json:"first_token_p90_ms"`
	CacheRate     *float64            `json:"cache_rate"`
	Buckets       []ModelStatusBucket `json:"buckets"`
}
type ModelStatusReport struct {
	From          int64            `json:"from"`
	To            int64            `json:"to"`
	BucketSeconds int64            `json:"bucket_seconds"`
	GeneratedAt   int64            `json:"generated_at"`
	Rows          []ModelStatusRow `json:"rows"`
}
type modelStatusRequest struct {
	Model      string   `json:"model"`
	At         int64    `json:"at"`
	Success    bool     `json:"success,omitempty"`
	Failure    bool     `json:"failure,omitempty"`
	Canceled   bool     `json:"canceled,omitempty"`
	Fallback   bool     `json:"fallback,omitempty"`
	FirstToken *float64 `json:"first_token,omitempty"`
	Prompt     int64    `json:"prompt,omitempty"`
	Cached     int64    `json:"cached,omitempty"`
}
type modelStatusLogMeta struct {
	Requested         string   `json:"requested_model"`
	PoolRequested     string   `json:"pool_requested_model"`
	FallbackReference string   `json:"pool_fallback_reference"`
	PoolRouting       bool     `json:"pool_routing"`
	Stage             int      `json:"pool_stage_index"`
	FirstToken        *float64 `json:"frt"`
	Cache             *int64   `json:"cache_tokens"`
	CacheUnknown      bool     `json:"cache_tokens_unknown"`
	Stream            struct {
		Status string `json:"status"`
	} `json:"stream_status"`
}

var ErrModelStatusWindowTooLarge = errors.New("model_status_window_too_large")

// Explicitly refuse an oversized window rather than silently truncating and
// painting omitted traffic gray. No raw history/content/user identifiers read.
const modelStatusMaxRecords = 100000

func ReadModelStatus(ctx context.Context, from, to, step int64, catalog []ModelPoolCatalogEntry) (*ModelStatusReport, error) {
	if step <= 0 || to <= from || to-from > 31*86400 || (to-from)/step > 1440 {
		return nil, errors.New("invalid_model_status_window")
	}
	requests := make(map[string]*modelStatusRequest)
	// One indexed, streaming read: repeated ORDER BY id batches otherwise scan
	// and sort the same time window again. Release the cursor before pool reads.
	err := func() error {
		rows, err := LOG_DB.WithContext(ctx).Model(&Log{}).
			Select("id, COALESCE(request_id, ''), created_at, type, COALESCE(model_name, ''), COALESCE(is_stream, 0), COALESCE(prompt_tokens, 0), COALESCE(other, '')").
			Where("created_at >= ? AND created_at < ? AND type IN ?", from, to, []int{LogTypeConsume, LogTypeError}).
			Order("created_at ASC, id ASC").Limit(modelStatusMaxRecords + 1).Rows()
		if err != nil {
			return err
		}
		defer rows.Close()
		count := 0
		for rows.Next() {
			count++
			if count > modelStatusMaxRecords {
				return ErrModelStatusWindowTooLarge
			}
			var entry Log
			if err := rows.Scan(&entry.Id, &entry.RequestId, &entry.CreatedAt, &entry.Type, &entry.ModelName, &entry.IsStream, &entry.PromptTokens, &entry.Other); err != nil {
				return err
			}
			mergeModelStatusLog(requests, entry)
		}
		return rows.Err()
	}()
	if err != nil {
		return nil, err
	}

	// Include current requests without a usage log and reconcile terminal outcome
	// with the existing signed receipt. Settled money is NOT proof of success:
	// partial-output failures can also be billed/settlement_pending.
	// Fetch only the current receipt in the same indexed query, not every stage
	// in hundreds of round trips. Receipt JSON remains inside this model layer.
	type poolRow struct {
		PoolStageRequest `gorm:"embedded"`
		ReceiptJSON      string
	}
	query := func() *gorm.DB {
		return DB.WithContext(ctx).Table("pool_stage_requests AS p").
			Select("p.request_id, p.requested_model, p.state, p.current_stage, p.updated_at, COALESCE(s.receipt_json, '') AS receipt_json").
			Joins("LEFT JOIN pool_billing_stages AS s ON s.request_id = p.request_id AND s.stage_index = p.current_stage")
	}
	var poolRequests []poolRow
	err = query().Where("p.updated_at >= ? AND p.updated_at < ?", from, to).
		Limit(modelStatusMaxRecords + 1).Find(&poolRequests).Error
	if err != nil {
		return nil, err
	}
	if len(poolRequests) > modelStatusMaxRecords {
		return nil, ErrModelStatusWindowTooLarge
	}
	known := make(map[string]bool, len(poolRequests))
	for _, p := range poolRequests {
		known[p.RequestID] = true
	}
	missing := make([]string, 0)
	for id := range requests {
		if !known[id] {
			missing = append(missing, id)
		}
	}
	// Requests started before the window still need signed outcome reconciliation.
	for start := 0; start < len(missing); start += 1000 {
		var older []poolRow
		err = query().Where("p.request_id IN ?", missing[start:min(start+1000, len(missing))]).Find(&older).Error
		if err != nil {
			return nil, err
		}
		poolRequests = append(poolRequests, older...)
	}
	for _, p := range poolRequests {
		r := requests[p.RequestID]
		if r == nil {
			r = &modelStatusRequest{}
			requests[p.RequestID] = r
		}
		applyModelStatusReceipt(r, p.PoolStageRequest, p.ReceiptJSON)
	}
	return aggregateModelStatus(requests, catalog, from, to, step), nil
}

func mergeModelStatusLog(requests map[string]*modelStatusRequest, entry Log) {
	id := entry.RequestId
	if id == "" {
		id = fmt.Sprintf("legacy-log:%d", entry.Id)
	}
	r := requests[id]
	if r == nil {
		r = &modelStatusRequest{Model: entry.ModelName}
		requests[id] = r
	}
	if entry.CreatedAt > r.At {
		r.At = entry.CreatedAt
	}
	var meta modelStatusLogMeta
	if common.UnmarshalJsonStr(entry.Other, &meta) != nil {
		return
	}
	if meta.Requested != "" {
		r.Model = meta.Requested
	}
	if meta.PoolRequested != "" {
		r.Model = meta.PoolRequested
	}
	r.Fallback = r.Fallback || meta.Stage > 0 || meta.FallbackReference != ""
	if meta.FallbackReference != "" {
		return
	} // intermediate failure, not request failure
	if entry.Type == LogTypeError {
		r.Failure = true
		return
	}
	if meta.Stream.Status == "error" {
		r.Failure = true
		return
	}
	if entry.IsStream && meta.Stream.Status != "ok" {
		return
	} // missing terminal evidence
	r.Success = true
	if meta.FirstToken != nil && *meta.FirstToken >= 0 {
		r.FirstToken = meta.FirstToken
	}
	if meta.Cache != nil && !meta.CacheUnknown && entry.PromptTokens > 0 && *meta.Cache >= 0 && *meta.Cache <= int64(entry.PromptTokens) {
		r.Prompt = int64(entry.PromptTokens)
		r.Cached = *meta.Cache
	}
}

func applyModelStatusReceipt(r *modelStatusRequest, p PoolStageRequest, raw string) {
	r.Model = p.RequestedModel
	if p.UpdatedAt > r.At {
		r.At = p.UpdatedAt
	}
	r.Fallback = r.Fallback || p.CurrentStage > 0
	r.Success, r.Failure, r.Canceled = false, false, false
	var receipt struct {
		Outcome string `json:"outcome"`
	}
	if raw != "" && common.UnmarshalJsonStr(raw, &receipt) == nil {
		switch receipt.Outcome {
		case "success":
			r.Success = true
		case "late_failure":
			r.Failure = true
		case "failure":
			r.Failure = p.State != "active"
		case "canceled":
			r.Canceled = p.State != "active"
		}
	}
	// A canceled ledger is also used for terminal admission rejection/refund.
	// It must not be confused with explicit user cancellation in the receipt.
	if p.State == "canceled" && !r.Success && !r.Canceled {
		r.Failure = true
	}
}

func (c *ModelStatusCounts) add(r *modelStatusRequest) {
	c.Requests++
	switch {
	case r.Success:
		c.Success++
		if r.Fallback {
			c.FallbackSuccess++
		}
	case r.Canceled:
		c.Canceled++
	case r.Failure:
		c.Failure++
	default:
		c.Unknown++
	}
}
func (c *ModelStatusCounts) finish() {
	if c.Success+c.Failure > 0 {
		value := float64(c.Success) / float64(c.Success+c.Failure)
		c.SuccessRate = &value
	}
}

func aggregateModelStatus(requests map[string]*modelStatusRequest, catalog []ModelPoolCatalogEntry, from, to, step int64) *ModelStatusReport {
	report := &ModelStatusReport{From: from, To: to, BucketSeconds: step, GeneratedAt: time.Now().Unix(), Rows: []ModelStatusRow{}}
	byModel := make(map[string]int)
	for _, entry := range catalog {
		if !entry.PubliclyAvailable() {
			continue
		}
		if _, exists := byModel[entry.Model]; exists {
			continue
		}
		byModel[entry.Model] = len(report.Rows)
		row := ModelStatusRow{Model: entry.Model, Buckets: []ModelStatusBucket{}}
		for at := from; at < to; at += step {
			row.Buckets = append(row.Buckets, ModelStatusBucket{At: at})
		}
		report.Rows = append(report.Rows, row)
	}
	latencies := make(map[string][]float64)
	prompt, cached := make(map[string]int64), make(map[string]int64)
	for _, r := range requests {
		index, exists := byModel[r.Model]
		if !exists || r.At < from || r.At >= to {
			continue
		}
		row := &report.Rows[index]
		row.ModelStatusCounts.add(r)
		row.Buckets[(r.At-from)/step].ModelStatusCounts.add(r)
		if r.Success {
			if r.FirstToken != nil {
				latencies[r.Model] = append(latencies[r.Model], *r.FirstToken)
			}
			prompt[r.Model] += r.Prompt
			cached[r.Model] += r.Cached
		}
	}
	for i := range report.Rows {
		row := &report.Rows[i]
		row.finish()
		for j := range row.Buckets {
			row.Buckets[j].finish()
		}
		values := latencies[row.Model]
		sort.Float64s(values)
		if len(values) > 0 {
			p50, p90 := values[(len(values)-1)/2], values[(len(values)*9+9)/10-1]
			row.FirstTokenP50, row.FirstTokenP90 = &p50, &p90
		}
		if prompt[row.Model] > 0 {
			value := float64(cached[row.Model]) / float64(prompt[row.Model])
			row.CacheRate = &value
		}
	}
	sort.Slice(report.Rows, func(i, j int) bool { return report.Rows[i].Model < report.Rows[j].Model })
	return report
}
