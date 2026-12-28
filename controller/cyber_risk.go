package controller

import (
	"errors"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

func GetCyberRiskEvents(c *gin.Context) {
	page, pageSize, err := cyberRiskPagination(c)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	rows, total, err := model.ListCyberRiskEvents(page, pageSize, strings.TrimSpace(c.Query("event_type")), strings.TrimSpace(c.Query("email")))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"items": rows, "total": total, "page": page, "page_size": pageSize})
}

func ReviewCyberRiskEvent(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid risk event id")
		return
	}
	if err := model.ReviewCyberRiskEvent(id, c.GetInt("id")); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func GetCyberRiskKeywords(c *gin.Context) {
	keywords, err := model.ListCyberRiskKeywords()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, keywords)
}

type cyberRiskKeywordRequest struct {
	Keyword string `json:"keyword"`
	Enabled *bool  `json:"enabled"`
}

func CreateCyberRiskKeyword(c *gin.Context) {
	var request cyberRiskKeywordRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	keyword, err := model.CreateCyberRiskKeyword(request.Keyword, "admin", enabled)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, keyword)
}

func UpdateCyberRiskKeyword(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid keyword id")
		return
	}
	var request cyberRiskKeywordRequest
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	enabled := true
	if request.Enabled != nil {
		enabled = *request.Enabled
	}
	keyword, err := model.UpdateCyberRiskKeyword(id, request.Keyword, enabled)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, keyword)
}

func DeleteCyberRiskKeyword(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorMsg(c, "invalid keyword id")
		return
	}
	if err := model.DeleteCyberRiskKeyword(id); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, nil)
}

func cyberRiskPagination(c *gin.Context) (int, int, error) {
	page, err := parseOptionalPositiveInt(c.Query("page"), 1)
	if err != nil {
		return 0, 0, err
	}
	pageSize, err := parseOptionalPositiveInt(c.Query("page_size"), 50)
	if err != nil {
		return 0, 0, err
	}
	if pageSize > 200 {
		pageSize = 200
	}
	return page, pageSize, nil
}

func parseOptionalPositiveInt(value string, fallback int) (int, error) {
	if strings.TrimSpace(value) == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil {
		return 0, err
	}
	if parsed < 1 {
		return 0, errors.New("pagination value must be positive")
	}
	return parsed, nil
}
