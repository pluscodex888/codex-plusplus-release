package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"net/http"
)

// This handler performs no database reads, aggregation, or refresh scheduling.
func GetModelStatus(c *gin.Context) {
	window := c.DefaultQuery("window", "90m")
	if window != "90m" && window != "24h" && window != "7d" && window != "30d" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Invalid status window"})
		return
	}
	report := model.CachedModelStatus(window)
	if report == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Model statistics are being prepared"})
		return
	}
	writeModelStatus(c, report)
}

// Project the immutable cached report per caller. Sensitive fields are absent,
// rather than zeroed, from the public wire contract.
type modelStatusPublicCounts struct {
	HasRequests bool     `json:"has_requests"`
	SuccessRate *float64 `json:"success_rate"`
}
type modelStatusAdminCounts struct {
	Requests        int `json:"requests"`
	Success         int `json:"success"`
	Failure         int `json:"failure"`
	Unknown         int `json:"unknown"`
	Canceled        int `json:"canceled"`
	FallbackSuccess int `json:"fallback_success"`
}
type modelStatusVisibleCounts struct {
	modelStatusPublicCounts
	*modelStatusAdminCounts
}
type modelStatusVisibleBucket struct {
	At int64 `json:"at"`
	modelStatusVisibleCounts
}
type modelStatusAdminPerformance struct {
	FirstTokenP50 *float64 `json:"first_token_p50_ms"`
	FirstTokenP90 *float64 `json:"first_token_p90_ms"`
	CacheRate     *float64 `json:"cache_rate"`
}
type modelStatusVisibleRow struct {
	Model string `json:"model"`
	modelStatusVisibleCounts
	*modelStatusAdminPerformance
	Buckets []modelStatusVisibleBucket `json:"buckets"`
}

func visibleModelStatusCounts(counts model.ModelStatusCounts, admin bool) modelStatusVisibleCounts {
	result := modelStatusVisibleCounts{modelStatusPublicCounts: modelStatusPublicCounts{counts.Requests > 0, counts.SuccessRate}}
	if admin {
		result.modelStatusAdminCounts = &modelStatusAdminCounts{counts.Requests, counts.Success, counts.Failure, counts.Unknown, counts.Canceled, counts.FallbackSuccess}
	}
	return result
}

func writeModelStatus(c *gin.Context, report *model.ModelStatusReport) {
	admin := c.GetInt("role") >= common.RoleAdminUser
	rows := make([]modelStatusVisibleRow, 0, len(report.Rows))
	success, failure := 0, 0
	for _, row := range report.Rows {
		visible := modelStatusVisibleRow{Model: row.Model, modelStatusVisibleCounts: visibleModelStatusCounts(row.ModelStatusCounts, admin), Buckets: make([]modelStatusVisibleBucket, 0, len(row.Buckets))}
		if admin {
			visible.modelStatusAdminPerformance = &modelStatusAdminPerformance{row.FirstTokenP50, row.FirstTokenP90, row.CacheRate}
		}
		for _, bucket := range row.Buckets {
			visible.Buckets = append(visible.Buckets, modelStatusVisibleBucket{bucket.At, visibleModelStatusCounts(bucket.ModelStatusCounts, admin)})
		}
		rows = append(rows, visible)
		success += row.Success
		failure += row.Failure
	}
	var rate *float64
	if success+failure > 0 {
		value := float64(success) / float64(success+failure)
		rate = &value
	}
	c.Header("Cache-Control", "private, no-store")
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"from": report.From, "to": report.To, "bucket_seconds": report.BucketSeconds,
		"generated_at": report.GeneratedAt, "admin_metrics": admin, "success_rate": rate, "rows": rows,
	}})
}
