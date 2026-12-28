/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.
*/
package service

import (
	"context"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type RetentionCohortUserQuery struct {
	CohortDate string
	AsOfDate   string
	Keyword    string
	RiskGrade  string
	PCOpened   *bool
	TokenTask  *bool
	Spent45CNY *bool
	Paid       *bool
	SortBy     string
	SortOrder  string
	Page       int
	PageSize   int
}

type RetentionCohortUserDetail struct {
	AnswerUserID            string `json:"user_id"`
	RelayUserID             int    `json:"relay_user_id"`
	Email                   string `json:"email"`
	DisplayName             string `json:"display_name"`
	RegisteredAt            int64  `json:"registered_at"`
	PCOpened                bool   `json:"pc_opened"`
	TokenTask               bool   `json:"token_task"`
	Spent45CNY              bool   `json:"spent_45_cny"`
	Paid                    bool   `json:"paid"`
	CurrentPaymentCNYMicros int64  `json:"current_payment_cny_micros"`
	RiskGrade               string `json:"risk_grade"`
}

type RetentionCohortUserPage struct {
	Items    []RetentionCohortUserDetail `json:"items"`
	Total    int                         `json:"total"`
	Page     int                         `json:"page"`
	PageSize int                         `json:"page_size"`
}

func QueryRetentionCohortUsers(ctx context.Context, query RetentionCohortUserQuery) (*RetentionCohortUserPage, error) {
	profiles := make([]model.RetentionUserProfile, 0)
	if err := model.DB.WithContext(ctx).Where("cohort_date = ?", query.CohortDate).Find(&profiles).Error; err != nil {
		return nil, err
	}

	answerIDs := make([]string, 0, len(profiles))
	relayIDs := make([]int, 0, len(profiles))
	for i := range profiles {
		answerIDs = append(answerIDs, profiles[i].AnswerUserID)
		if profiles[i].RelayUserID > 0 {
			relayIDs = append(relayIDs, profiles[i].RelayUserID)
		}
	}

	activities := make([]model.RetentionUserActivityDaily, 0)
	if len(answerIDs) > 0 {
		if err := model.DB.WithContext(ctx).
			Where("answer_user_id IN ? AND business_date >= ? AND business_date <= ?", answerIDs, query.CohortDate, query.AsOfDate).
			Find(&activities).Error; err != nil {
			return nil, err
		}
	}
	usage := make([]model.RetentionUsageDaily, 0)
	if len(relayIDs) > 0 {
		if err := model.DB.WithContext(ctx).
			Where("user_id IN ? AND business_date >= ? AND business_date <= ?", relayIDs, query.CohortDate, query.AsOfDate).
			Find(&usage).Error; err != nil {
			return nil, err
		}
	}
	topups := make([]model.TopUp, 0)
	if len(relayIDs) > 0 {
		if err := model.DB.WithContext(ctx).
			Where("user_id IN ? AND payment_provider IN ? AND status = ?", relayIDs, retentionCashPaymentProviders(), common.TopUpStatusSuccess).
			Find(&topups).Error; err != nil {
			return nil, err
		}
	}

	pcByAnswerUser := make(map[string]bool, len(answerIDs))
	for i := range activities {
		pcByAnswerUser[activities[i].AnswerUserID] = pcByAnswerUser[activities[i].AnswerUserID] || activities[i].HadPCHeartbeat
	}
	tokenByRelayUser := make(map[int]bool, len(relayIDs))
	spentByRelayUser := make(map[int]int64, len(relayIDs))
	for i := range usage {
		item := &usage[i]
		tokenByRelayUser[item.UserID] = tokenByRelayUser[item.UserID] || item.NetQuota > 0 || item.PromptTokens+item.CompletionTokens > 0
		spentByRelayUser[item.UserID] += item.NetCNYMicros
	}
	paidByRelayUser := make(map[int]bool, len(relayIDs))
	paymentByRelayUser := make(map[int]int64, len(relayIDs))
	registeredByRelayUser := make(map[int]int64, len(relayIDs))
	for i := range profiles {
		if profiles[i].RelayUserID > 0 {
			registeredByRelayUser[profiles[i].RelayUserID] = profiles[i].RegisteredAt
		}
	}
	for i := range topups {
		item := &topups[i]
		if retentionPaymentCompletedAt(item) < registeredByRelayUser[item.UserId] {
			continue
		}
		paidByRelayUser[item.UserId] = true
		if micros, ok := paymentCNYMicros(item); ok {
			paymentByRelayUser[item.UserId] += micros
		}
	}

	keyword := strings.ToLower(strings.TrimSpace(query.Keyword))
	riskGrade := strings.ToUpper(strings.TrimSpace(query.RiskGrade))
	items := make([]RetentionCohortUserDetail, 0, len(profiles))
	for i := range profiles {
		profile := &profiles[i]
		item := RetentionCohortUserDetail{
			AnswerUserID: profile.AnswerUserID, RelayUserID: profile.RelayUserID,
			Email: profile.Email, DisplayName: profile.DisplayName, RegisteredAt: profile.RegisteredAt,
			PCOpened: pcByAnswerUser[profile.AnswerUserID] || tokenByRelayUser[profile.RelayUserID], TokenTask: tokenByRelayUser[profile.RelayUserID],
			Spent45CNY: spentByRelayUser[profile.RelayUserID] >= 4_500_000, Paid: paidByRelayUser[profile.RelayUserID],
			CurrentPaymentCNYMicros: paymentByRelayUser[profile.RelayUserID], RiskGrade: normalizedRetentionRiskGrade(profile.RiskGrade),
		}
		if keyword != "" && !strings.Contains(strings.ToLower(item.AnswerUserID), keyword) &&
			!strings.Contains(strings.ToLower(item.Email), keyword) && !strings.Contains(strings.ToLower(item.DisplayName), keyword) {
			continue
		}
		if riskGrade != "" && riskGrade != "ALL" && item.RiskGrade != riskGrade {
			continue
		}
		if !matchesRetentionBool(query.PCOpened, item.PCOpened) || !matchesRetentionBool(query.TokenTask, item.TokenTask) ||
			!matchesRetentionBool(query.Spent45CNY, item.Spent45CNY) || !matchesRetentionBool(query.Paid, item.Paid) {
			continue
		}
		items = append(items, item)
	}

	sortRetentionCohortUsers(items, query.SortBy, query.SortOrder)
	page, pageSize := query.Page, query.PageSize
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 100 {
		pageSize = 50
	}
	total := len(items)
	start := (page - 1) * pageSize
	if start >= total {
		items = []RetentionCohortUserDetail{}
	} else {
		end := start + pageSize
		if end > total {
			end = total
		}
		items = items[start:end]
	}
	return &RetentionCohortUserPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func normalizedRetentionRiskGrade(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "A" || value == "B" || value == "C" || value == "D" {
		return value
	}
	return model.RetentionRiskGradeUnknown
}

func matchesRetentionBool(filter *bool, value bool) bool {
	return filter == nil || *filter == value
}

func sortRetentionCohortUsers(items []RetentionCohortUserDetail, sortBy, sortOrder string) {
	descending := strings.EqualFold(strings.TrimSpace(sortOrder), "desc")
	sort.SliceStable(items, func(i, j int) bool {
		left, right := items[i], items[j]
		var less bool
		switch strings.TrimSpace(sortBy) {
		case "email":
			less = strings.ToLower(left.Email) < strings.ToLower(right.Email)
		case "display_name":
			less = strings.ToLower(left.DisplayName) < strings.ToLower(right.DisplayName)
		case "pc_opened":
			less = !left.PCOpened && right.PCOpened
		case "token_task":
			less = !left.TokenTask && right.TokenTask
		case "spent_45_cny":
			less = !left.Spent45CNY && right.Spent45CNY
		case "paid":
			less = !left.Paid && right.Paid
		case "current_payment_cny_micros":
			less = left.CurrentPaymentCNYMicros < right.CurrentPaymentCNYMicros
		case "risk_grade":
			less = left.RiskGrade < right.RiskGrade
		case "user_id":
			less = left.AnswerUserID < right.AnswerUserID
		default:
			less = left.RegisteredAt < right.RegisteredAt
		}
		if descending {
			return !less && !retentionCohortUserSortEqual(left, right, sortBy)
		}
		return less
	})
}

func retentionCohortUserSortEqual(left, right RetentionCohortUserDetail, sortBy string) bool {
	switch strings.TrimSpace(sortBy) {
	case "email":
		return strings.EqualFold(left.Email, right.Email)
	case "display_name":
		return strings.EqualFold(left.DisplayName, right.DisplayName)
	case "pc_opened":
		return left.PCOpened == right.PCOpened
	case "token_task":
		return left.TokenTask == right.TokenTask
	case "spent_45_cny":
		return left.Spent45CNY == right.Spent45CNY
	case "paid":
		return left.Paid == right.Paid
	case "current_payment_cny_micros":
		return left.CurrentPaymentCNYMicros == right.CurrentPaymentCNYMicros
	case "risk_grade":
		return left.RiskGrade == right.RiskGrade
	case "user_id":
		return left.AnswerUserID == right.AnswerUserID
	default:
		return left.RegisteredAt == right.RegisteredAt
	}
}
