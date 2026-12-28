package controller

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

const enterpriseEmployeeQuotaBodyLimit = 4 * 1024

type enterpriseEmployeeQuotaCreateRequest struct {
	CNYAmount       string `json:"cny_amount"`
	Reason          string `json:"reason"`
	ClientRequestID string `json:"client_request_id"`
}

type enterpriseEmployeeQuotaConversionPreview struct {
	Currency                        string `json:"currency"`
	CNYAmount                       string `json:"cny_amount"`
	ConvertedRawQuota               string `json:"converted_raw_quota"`
	RawQuotaRateNumeratorSnapshot   string `json:"raw_quota_rate_numerator_snapshot"`
	RawQuotaRateDenominatorSnapshot string `json:"raw_quota_rate_denominator_snapshot"`
	ConversionRoundingMode          string `json:"conversion_rounding_mode"`
	QuotaConversionPolicyVersion    int64  `json:"quota_conversion_policy_version"`
}

func GetEnterpriseEmployeeQuotaRequests(c *gin.Context) {
	identity, ok := activeEnterpriseEmployeeQuotaIdentity(c)
	if !ok {
		return
	}
	items, err := service.ListEnterpriseEmployeeQuotaRequests(c.Request.Context(), identity.AccountID)
	if err != nil {
		writeEnterpriseEmployeeQuotaServiceError(c, err)
		return
	}
	result := make([]gin.H, 0, len(items))
	for index := range items {
		preview, previewErr := enterpriseEmployeeQuotaPreview(items[index].CNYAmount)
		if previewErr != nil {
			enterpriseEmployeeQuotaError(c, http.StatusServiceUnavailable, "DEPENDENCY_UNAVAILABLE")
			return
		}
		result = append(result, gin.H{"quota_request": items[index], "conversion_preview": preview})
	}
	enterpriseEmployeeQuotaSuccess(c, http.StatusOK, gin.H{"items": result})
}

func CreateEnterpriseEmployeeQuotaRequest(c *gin.Context) {
	if !validEnterpriseEmployeeQuotaBrowserRequest(c) {
		enterpriseEmployeeQuotaError(c, http.StatusForbidden, "CSRF_VALIDATION_FAILED")
		return
	}
	identity, ok := activeEnterpriseEmployeeQuotaIdentity(c)
	if !ok {
		return
	}
	var input enterpriseEmployeeQuotaCreateRequest
	if !decodeEnterpriseEmployeeQuotaBody(c, &input) || !validEnterpriseEmployeeQuotaCreate(input) {
		enterpriseEmployeeQuotaError(c, http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	idempotencyValues := c.Request.Header.Values("Idempotency-Key")
	if len(idempotencyValues) != 1 || idempotencyValues[0] != input.ClientRequestID {
		enterpriseEmployeeQuotaError(c, http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	preview, err := enterpriseEmployeeQuotaPreview(input.CNYAmount)
	if err != nil {
		enterpriseEmployeeQuotaError(c, http.StatusBadRequest, "INVALID_ARGUMENT")
		return
	}
	result, err := service.CreateEnterpriseEmployeeQuotaRequest(c.Request.Context(), identity.AccountID,
		input.ClientRequestID, input.CNYAmount, input.Reason)
	if err != nil {
		writeEnterpriseEmployeeQuotaServiceError(c, err)
		return
	}
	data := gin.H{
		"currency": result.Currency, "requested_cny_amount": result.RequestedCNYAmount,
		"quota_request": result.QuotaRequest, "approval_mode": result.ApprovalMode, "conversion_preview": preview,
	}
	if result.DailyRemainingCNYAmount != nil {
		data["daily_remaining_cny_amount"] = *result.DailyRemainingCNYAmount
	}
	if result.WeeklyRemainingCNYAmount != nil {
		data["weekly_remaining_cny_amount"] = *result.WeeklyRemainingCNYAmount
	}
	enterpriseEmployeeQuotaSuccess(c, http.StatusCreated, data)
}

func activeEnterpriseEmployeeQuotaIdentity(c *gin.Context) (model.AnswerEnterpriseIdentityContext, bool) {
	identity, err := model.GetAnswerEnterpriseIdentityContext(c.GetInt("id"))
	if err != nil {
		enterpriseEmployeeQuotaError(c, http.StatusForbidden, "ANSWER_ACCOUNT_REQUIRED")
		return model.AnswerEnterpriseIdentityContext{}, false
	}
	projection, state, err := model.GetEnterpriseMemberProjection(identity.AccountID)
	staleSeconds, parseErr := strconv.ParseInt(common.GetEnvOrDefaultString("RELAY_ENTERPRISE_PROJECTION_STALE_SECONDS", "300"), 10, 64)
	if parseErr != nil || staleSeconds <= 0 {
		staleSeconds = 300
	}
	if err != nil || projection == nil || state == nil || state.Status != "ACTIVE" || state.ActiveGeneration == "" ||
		projection.Generation != state.ActiveGeneration || projection.MembershipStatus != "ACTIVE" ||
		projection.UpdatedAt <= 0 || time.Now().Unix()-projection.UpdatedAt > staleSeconds {
		enterpriseEmployeeQuotaError(c, http.StatusForbidden, "ENTERPRISE_MEMBERSHIP_REQUIRED")
		return model.AnswerEnterpriseIdentityContext{}, false
	}
	return identity, true
}

func decodeEnterpriseEmployeeQuotaBody(c *gin.Context, target any) bool {
	if c.ContentType() != "application/json" || c.Request.Body == nil {
		return false
	}
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, enterpriseEmployeeQuotaBodyLimit+1))
	return err == nil && len(body) > 0 && len(body) <= enterpriseEmployeeQuotaBodyLimit && common.DecodeJsonStrict(body, target) == nil
}

func validEnterpriseEmployeeQuotaCreate(input enterpriseEmployeeQuotaCreateRequest) bool {
	if !validEnterpriseEmployeeQuotaPrintableID(input.ClientRequestID) || strings.TrimSpace(input.Reason) != input.Reason ||
		!utf8.ValidString(input.Reason) || utf8.RuneCountInString(input.Reason) < 1 || utf8.RuneCountInString(input.Reason) > 500 {
		return false
	}
	amount, err := strconv.ParseInt(input.CNYAmount, 10, 64)
	return err == nil && amount > 0 && strconv.FormatInt(amount, 10) == input.CNYAmount
}

func validEnterpriseEmployeeQuotaPrintableID(value string) bool {
	if len(value) < 8 || len(value) > 128 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range []byte(value) {
		if character < 0x21 || character > 0x7e {
			return false
		}
	}
	return true
}

func enterpriseEmployeeQuotaPreview(cnyAmount string) (enterpriseEmployeeQuotaConversionPreview, error) {
	amount, err := strconv.ParseInt(cnyAmount, 10, 64)
	if err != nil || amount <= 0 || strconv.FormatInt(amount, 10) != cnyAmount {
		return enterpriseEmployeeQuotaConversionPreview{}, errors.New("invalid CNY amount")
	}
	rawQuota, err := model.PreviewEnterpriseRawQuota(amount)
	if err != nil {
		return enterpriseEmployeeQuotaConversionPreview{}, err
	}
	return enterpriseEmployeeQuotaConversionPreview{
		Currency: model.EnterpriseCurrency, CNYAmount: cnyAmount, ConvertedRawQuota: strconv.FormatInt(rawQuota, 10),
		RawQuotaRateNumeratorSnapshot:   strconv.FormatInt(model.EnterpriseRawQuotaRateNumeratorSnapshot, 10),
		RawQuotaRateDenominatorSnapshot: strconv.FormatInt(model.EnterpriseRawQuotaRateDenominatorSnapshot, 10),
		ConversionRoundingMode:          model.EnterpriseConversionRoundingMode,
		QuotaConversionPolicyVersion:    model.EnterpriseConversionPolicyVersion,
	}, nil
}

func validEnterpriseEmployeeQuotaBrowserRequest(c *gin.Context) bool {
	originValues := c.Request.Header.Values("Origin")
	fetchSiteValues := c.Request.Header.Values("Sec-Fetch-Site")
	if len(originValues) != 1 || len(fetchSiteValues) != 1 || fetchSiteValues[0] != "same-origin" {
		return false
	}
	origin, err := url.Parse(originValues[0])
	if err != nil || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" || (origin.Path != "" && origin.Path != "/") ||
		!strings.EqualFold(origin.Host, c.Request.Host) {
		return false
	}
	return origin.Scheme == "https" || (common.DebugEnabled && origin.Scheme == "http")
}

func writeEnterpriseEmployeeQuotaServiceError(c *gin.Context, err error) {
	var upstream *service.EnterpriseEmployeeQuotaUpstreamError
	if errors.As(err, &upstream) {
		enterpriseEmployeeQuotaError(c, upstream.Status, upstream.Code)
		return
	}
	enterpriseEmployeeQuotaError(c, http.StatusServiceUnavailable, "DEPENDENCY_UNAVAILABLE")
}

func enterpriseEmployeeQuotaSuccess(c *gin.Context, status int, data any) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"success": true, "message": "", "data": data})
}

func enterpriseEmployeeQuotaError(c *gin.Context, status int, code string) {
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"success": false, "message": code, "data": nil})
}
