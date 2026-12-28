package controller

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const retentionSnapshotWindowDays = 30

func retentionDate(value string) (time.Time, error) {
	location, err := time.LoadLocation(model.RetentionBusinessTimezone)
	if err != nil {
		location = time.FixedZone(model.RetentionBusinessTimezone, 8*60*60)
	}
	return time.ParseInLocation("2006-01-02", strings.TrimSpace(value), location)
}

func setRetentionAnalysisHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, max-age=0")
}

func latestCompleteRetentionSnapshotAsOf(db *gorm.DB, tableModel any, requestedAsOf, metricVersion string) (string, error) {
	type snapshotCandidate struct {
		AsOfDate string `gorm:"column:as_of_date"`
	}
	candidate := snapshotCandidate{}
	err := db.Model(tableModel).
		Select("as_of_date").
		Where("as_of_date <= ? AND timezone = ? AND metric_version = ?", requestedAsOf, model.RetentionBusinessTimezone, metricVersion).
		Group("as_of_date").
		Having("COUNT(*) >= ?", retentionSnapshotWindowDays).
		Order("as_of_date DESC").
		Limit(1).
		Scan(&candidate).Error
	return candidate.AsOfDate, err
}

func retentionSnapshotRange(from, to time.Time, snapshotAsOf string) (string, string) {
	if strings.TrimSpace(snapshotAsOf) == "" {
		return from.Format("2006-01-02"), to.Format("2006-01-02")
	}
	snapshotDay, err := retentionDate(snapshotAsOf)
	if err != nil || !snapshotDay.Before(to) {
		return from.Format("2006-01-02"), to.Format("2006-01-02")
	}
	windowDays := int(to.Sub(from).Hours() / 24)
	return snapshotDay.AddDate(0, 0, -windowDays).Format("2006-01-02"), snapshotDay.Format("2006-01-02")
}

func retentionActivityMetricVersion(value string) (string, string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "", "legacy", "terminal":
		return "legacy", model.RetentionMetricVersion, nil
	case "api", "api_usage":
		return "api", model.RetentionAPIActivityMetricVersion, nil
	default:
		return "", "", strconv.ErrSyntax
	}
}

func GetRetentionAnalysis(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	location, _ := time.LoadLocation(model.RetentionBusinessTimezone)
	if location == nil {
		location = time.FixedZone(model.RetentionBusinessTimezone, 8*60*60)
	}
	defaultAsOf := time.Now().In(location).AddDate(0, 0, -1)
	asOfValue := strings.TrimSpace(c.Query("as_of_date"))
	if asOfValue == "" {
		asOfValue = defaultAsOf.Format("2006-01-02")
	}
	asOf, err := retentionDate(asOfValue)
	latestFullDay := time.Date(defaultAsOf.Year(), defaultAsOf.Month(), defaultAsOf.Day(), 0, 0, 0, 0, location)
	if err != nil || asOf.After(latestFullDay) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid as_of_date"})
		return
	}
	fromValue, toValue := strings.TrimSpace(c.Query("date_from")), strings.TrimSpace(c.Query("date_to"))
	if toValue == "" {
		toValue = asOf.Format("2006-01-02")
	}
	to, err := retentionDate(toValue)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid date_to"})
		return
	}
	if fromValue == "" {
		fromValue = to.AddDate(0, 0, -29).Format("2006-01-02")
	}
	from, err := retentionDate(fromValue)
	if err != nil || to.Before(from) || to.After(asOf) || to.Sub(from) > 29*24*time.Hour {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "date range must contain at most 30 days"})
		return
	}
	activityMode, cohortMetricVersion, metricErr := retentionActivityMetricVersion(c.Query("activity_mode"))
	if metricErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid activity_mode"})
		return
	}
	cohortAsOf, err := latestCompleteRetentionSnapshotAsOf(model.DB, new(model.RetentionCohortDailySnapshot), asOfValue, cohortMetricVersion)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if cohortAsOf == "" {
		cohortAsOf = asOfValue
	}
	paymentAsOf, err := latestCompleteRetentionSnapshotAsOf(model.DB, new(model.RetentionPaymentCohortDailySnapshot), asOfValue, model.RetentionPaymentMetricVersion)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if paymentAsOf == "" {
		paymentAsOf = asOfValue
	}
	cohortFrom, cohortTo := retentionSnapshotRange(from, to, cohortAsOf)
	paymentFrom, paymentTo := retentionSnapshotRange(from, to, paymentAsOf)

	rows := make([]model.RetentionCohortDailySnapshot, 0)
	if err = model.DB.Where("as_of_date = ? AND cohort_date >= ? AND cohort_date <= ? AND timezone = ? AND metric_version = ?",
		cohortAsOf, cohortFrom, cohortTo, model.RetentionBusinessTimezone, cohortMetricVersion).
		Order("cohort_date DESC").Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	paymentRows := make([]model.RetentionPaymentCohortDailySnapshot, 0)
	if err = model.DB.Where("as_of_date = ? AND payment_date >= ? AND payment_date <= ? AND timezone = ? AND metric_version = ?",
		paymentAsOf, paymentFrom, paymentTo, model.RetentionBusinessTimezone, model.RetentionPaymentMetricVersion).
		Order("payment_date DESC").Find(&paymentRows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "as_of_date": cohortAsOf, "requested_as_of_date": asOfValue,
		"date_from": cohortFrom, "date_to": cohortTo, "payment_as_of_date": paymentAsOf,
		"payment_date_from": paymentFrom, "payment_date_to": paymentTo, "payment_items": paymentRows,
		"timezone":       model.RetentionBusinessTimezone,
		"activity_mode":  activityMode,
		"metric_version": cohortMetricVersion, "payment_metric_version": model.RetentionPaymentMetricVersion})
}

func retentionOptionalBool(value string) (*bool, error) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "all") {
		return nil, nil
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return nil, err
	}
	return &parsed, nil
}

func GetRetentionCohortUsers(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	cohortValue := strings.TrimSpace(c.Query("cohort_date"))
	asOfValue := strings.TrimSpace(c.Query("as_of_date"))
	cohort, cohortErr := retentionDate(cohortValue)
	asOf, asOfErr := retentionDate(asOfValue)
	if cohortErr != nil || asOfErr != nil || cohort.After(asOf) || asOf.Sub(cohort) > 29*24*time.Hour {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid cohort date range"})
		return
	}
	pcOpened, pcErr := retentionOptionalBool(c.Query("pc_opened"))
	tokenTask, tokenErr := retentionOptionalBool(c.Query("token_task"))
	spent45, spentErr := retentionOptionalBool(c.Query("spent_45_cny"))
	paid, paidErr := retentionOptionalBool(c.Query("paid"))
	if pcErr != nil || tokenErr != nil || spentErr != nil || paidErr != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid boolean filter"})
		return
	}
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	result, err := service.QueryRetentionCohortUsers(c, service.RetentionCohortUserQuery{
		CohortDate: cohortValue, AsOfDate: asOfValue, Keyword: c.Query("keyword"), RiskGrade: c.Query("risk_grade"),
		PCOpened: pcOpened, TokenTask: tokenTask, Spent45CNY: spent45, Paid: paid,
		SortBy: c.Query("sort_by"), SortOrder: c.Query("sort_order"), Page: page, PageSize: pageSize,
	})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": result.Items, "total": result.Total, "page": result.Page,
		"page_size": result.PageSize, "cohort_date": cohortValue, "as_of_date": asOfValue,
		"payment_total_source": "authoritative_successful_topups"})
}

func GetRetentionAnalysisJob(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	task, err := model.GetLatestSystemTask(model.SystemTaskTypeUserRetention)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if task == nil {
		common.ApiSuccess(c, nil)
		return
	}
	common.ApiSuccess(c, task.ToResponse())
}

type retentionRebuildRequest struct {
	AsOfDate string `json:"as_of_date"`
}

func RebuildRetentionAnalysis(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	var req retentionRebuildRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request"})
		return
	}
	asOf, err := retentionDate(req.AsOfDate)
	location := asOf.Location()
	latestFullDay := time.Now().In(location).AddDate(0, 0, -1)
	latestFullDay = time.Date(latestFullDay.Year(), latestFullDay.Month(), latestFullDay.Day(), 0, 0, 0, 0, location)
	if err != nil || asOf.After(latestFullDay) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid as_of_date"})
		return
	}
	task, created, err := service.EnqueueSystemTask(model.SystemTaskTypeUserRetention, req)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !created {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "a retention statistics task is already active", "data": gin.H{"task": task.ToResponse()}})
		return
	}
	common.ApiSuccess(c, gin.H{"task": task.ToResponse(), "created": true})
}

func nsisAnalyticsAsOf(c *gin.Context) (time.Time, bool) {
	location, _ := time.LoadLocation(model.RetentionBusinessTimezone)
	if location == nil {
		location = time.FixedZone(model.RetentionBusinessTimezone, 8*60*60)
	}
	latest := time.Now().In(location).AddDate(0, 0, -1)
	latest = time.Date(latest.Year(), latest.Month(), latest.Day(), 0, 0, 0, 0, location)
	value := strings.TrimSpace(c.Query("as_of_date"))
	if value == "" {
		return latest, true
	}
	parsed, err := retentionDate(value)
	if err != nil || parsed.After(latest) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid as_of_date"})
		return time.Time{}, false
	}
	return parsed, true
}

func GetNSISInstallDaily(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	asOf, ok := nsisAnalyticsAsOf(c)
	if !ok {
		return
	}
	rows, err := service.QueryNSISInstallDaily(c.Request.Context(), asOf)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "as_of_date": asOf.Format("2006-01-02"),
		"date_from": asOf.AddDate(0, 0, -29).Format("2006-01-02"), "timezone": model.RetentionBusinessTimezone})
}

func GetNSISInstallDay(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	dayValue := strings.TrimSpace(c.Param("date"))
	day, err := retentionDate(dayValue)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid date"})
		return
	}
	asOf, ok := nsisAnalyticsAsOf(c)
	if !ok {
		return
	}
	if day.After(asOf) || day.Before(asOf.AddDate(0, 0, -29)) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "date is outside the latest 30 complete days"})
		return
	}
	result, err := service.QueryNSISInstallDay(c.Request.Context(), dayValue)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}

func GetNSISInstallWeekly(c *gin.Context) {
	setRetentionAnalysisHeaders(c)
	asOf, ok := nsisAnalyticsAsOf(c)
	if !ok {
		return
	}
	rows, err := service.QueryNSISInstallWeekly(c.Request.Context(), asOf)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "as_of_date": asOf.Format("2006-01-02"),
		"date_from": asOf.AddDate(0, 0, -29).Format("2006-01-02"), "timezone": model.RetentionBusinessTimezone})
}
