package service

import (
	"context"
	"encoding/base64"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamUsageMaxSteps = 10000
const teamUsageMaxInteger = int64(1<<53 - 1)

type TeamUsageFilter struct {
	Start, End            int64
	TimezoneOffsetMinutes int
	// Server-only evaluation scope; ordinary usage requests never populate it.
	RunID string
}
type TeamUsageService struct{ DB *gorm.DB }

func (f TeamUsageFilter) Validate() error {
	// Public time-range queries stay bounded to 31 days. A server-selected
	// exact run is already isolated and row-bounded; its evidence must not
	// become unreadable merely because the task is more than a month old.
	if f.Start < 0 || f.End <= f.Start || (f.RunID == "" && f.End-f.Start > 31*86400) || f.End > 253402300799 || f.TimezoneOffsetMinutes < -840 || f.TimezoneOffsetMinutes > 840 {
		return teamProtocolError("team_usage_range_invalid", 400, "select a valid half-open time range of at most 31 days")
	}
	return nil
}

type teamUsageRow struct {
	model.TeamModelStep `gorm:"embedded"`
	OwnerKey            string
	AnswerUserID        string
	RoleKey             string
	Purpose             string
	Model               string
	ReasoningEffort     string
	PlannerModel        string
	PlannerEffort       string
	PlannerWire         string
	RoleWire            string
}

func (s TeamUsageService) query(ctx context.Context, userID int, teamID int64, f TeamUsageFilter) (*gorm.DB, map[string]string, error) {
	if err := f.Validate(); err != nil {
		return nil, nil, err
	}
	if userID <= 0 || teamID <= 0 {
		return nil, nil, model.ErrTeamNotFound
	}
	var team model.Team
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", teamID, userID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, model.ErrTeamNotFound
		}
		return nil, nil, err
	}
	var roles []model.TeamRole
	if err := s.DB.WithContext(ctx).Where("team_id = ?", teamID).Find(&roles).Error; err != nil {
		return nil, nil, err
	}
	names := map[string]string{}
	for _, role := range roles {
		names[role.RoleKey] = role.DisplayName()
	}
	q := s.DB.WithContext(ctx).Table("team_model_steps AS step").Joins("JOIN team_runs AS run ON run.id = step.run_id").Joins("LEFT JOIN team_tasks AS task ON task.id = step.task_id AND task.run_id = step.run_id").Joins("LEFT JOIN team_planner_attempts AS planner ON planner.id = step.id AND planner.run_id = step.run_id").Joins("LEFT JOIN team_role_relay_attempts AS role_attempt ON role_attempt.id = step.id AND role_attempt.run_id = step.run_id").Where("run.user_id = ? AND run.team_id = ? AND step.created_at >= ? AND step.created_at < ?", userID, teamID, f.Start, f.End).Select("step.id,step.sequence,step.run_id,step.task_id,step.state,step.actual_quota,step.reserved_quota,step.created_at,step.updated_at,step.sent_at,step.relay_duration_ms,step.billing_confirmed,step.usage_snapshot_json,step.usage_json,run.owner_key,run.answer_user_id,task.role_key,task.purpose,task.model,task.reasoning_effort,planner.model AS planner_model,planner.reasoning_effort AS planner_effort,planner.wire_digest AS planner_wire,role_attempt.wire_digest AS role_wire")
	if f.RunID != "" {
		q = q.Where("run.id = ?", f.RunID)
	}
	return q, names, nil
}
func usagePurpose(role, purpose string) string {
	if purpose == teamGoalPatrolTask {
		return "goal_patrol"
	}
	if purpose == teamAssistantSideTask {
		return "assistant_side"
	}
	if role == model.TeamRoleTechnicalExpert {
		return "expert_help"
	}
	if purpose == "planner" {
		return purpose
	}
	return "role_work"
}
func renderTeamUsageRow(row teamUsageRow, userID int, names map[string]string) (dto.TeamUsageStep, error) {
	if row.OwnerKey != teamScopeKey(userID, row.AnswerUserID) || row.ActualQuota < 0 || row.ReservedQuota < 0 || row.ActualQuota > teamUsageMaxInteger || row.ReservedQuota > teamUsageMaxInteger {
		return dto.TeamUsageStep{}, teamProtocolError("team_usage_ledger_invalid", 409, "team usage ledger requires reconciliation")
	}
	d := dto.TeamUsageStep{ID: row.ID, RunID: row.RunID, TaskID: row.TaskID, RoleKey: row.RoleKey, Model: row.Model, ReasoningEffort: row.ReasoningEffort, State: row.State, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt, SentAt: row.SentAt, RecordedQuota: row.ActualQuota, ReservedQuota: row.ReservedQuota, Settlement: "historical_unknown"}
	// Invalid ancillary timing must not hide the authoritative usage ledger.
	if row.RelayDurationMS != nil && *row.RelayDurationMS >= 0 && *row.RelayDurationMS <= teamUsageMaxInteger {
		v := *row.RelayDurationMS
		d.RelayDurationMS = &v
	}
	// Planner terminal rows historically retain their original quotation even
	// after Finish released the run reservation. Do not present that as a hold.
	switch row.State {
	case "completed", "failed", "discarded", "canceled":
		d.ReservedQuota = 0
	}
	if row.PlannerModel != "" {
		d.RoleKey = model.TeamRoleAssistant
		d.Model = row.PlannerModel
		d.ReasoningEffort = row.PlannerEffort
		row.Purpose = "planner"
	}
	if row.UsageSnapshotJSON != nil {
		var snap dto.TeamUsageSnapshot
		if common.DecodeJsonStrict([]byte(*row.UsageSnapshotJSON), &snap) != nil || snap.Schema != "team-usage-price/v1" || TeamBytesDigest(snap.Price) != snap.PriceDigest {
			return d, teamProtocolError("team_usage_snapshot_invalid", 409, "recorded usage price snapshot is invalid")
		}
		d.Snapshot = &snap
		d.RoleKey = snap.RoleKey
		d.Model = snap.Model
		d.ReasoningEffort = snap.ReasoningEffort
		row.Purpose = snap.Purpose
	}
	if d.RoleKey == "" {
		d.RoleKey = "unknown"
	}
	d.DisplayName = names[d.RoleKey]
	if d.DisplayName == "" {
		d.DisplayName = d.RoleKey
	}
	d.Purpose = usagePurpose(d.RoleKey, row.Purpose)
	if row.UsageJSON != nil {
		var usage dto.TeamUsageMeasurement
		if common.DecodeJsonStrict([]byte(*row.UsageJSON), &usage) != nil {
			return d, teamProtocolError("team_usage_measurement_invalid", 409, "recorded usage measurement is invalid")
		}
		if err := validateTeamUsageMeasurement(usage); err != nil {
			return d, err
		}
		d.Usage = &usage
	}
	if row.BillingConfirmed != nil {
		d.Settlement = "unsettled"
		if *row.BillingConfirmed {
			d.Settlement = "settled"
		}
	} else if row.UsageSnapshotJSON != nil {
		d.Settlement = "pending"
	}
	if row.SentAt > 0 || row.PlannerWire != "" || row.RoleWire != "" {
		yes := true
		d.ModelAttempt = &yes
	} else if row.UsageSnapshotJSON != nil || row.State == "prepared" || row.State == "reserved" {
		no := false
		d.ModelAttempt = &no
	}
	return d, nil
}
func (s TeamUsageService) rows(ctx context.Context, userID int, teamID int64, f TeamUsageFilter) ([]dto.TeamUsageStep, error) {
	q, names, err := s.query(ctx, userID, teamID, f)
	if err != nil {
		return nil, err
	}
	var rows []teamUsageRow
	if err = q.Order("step.created_at,step.id").Limit(teamUsageMaxSteps + 1).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) > teamUsageMaxSteps {
		return nil, teamProtocolError("team_usage_range_too_large", 422, "more than 10000 steps; narrow the time range; no partial total is returned")
	}
	result := make([]dto.TeamUsageStep, 0, len(rows))
	for _, row := range rows {
		item, e := renderTeamUsageRow(row, userID, names)
		if e != nil {
			return nil, e
		}
		result = append(result, item)
	}
	return result, nil
}

type usageAccumulator struct {
	total dto.TeamUsageTotals
	tasks map[string]bool
}

func (a *usageAccumulator) add(d dto.TeamUsageStep) error {
	if a.total.States == nil {
		a.total.States = map[string]int{}
		a.tasks = map[string]bool{}
	}
	if a.total.RecordedQuota > teamUsageMaxInteger-d.RecordedQuota || a.total.ReservedQuota > teamUsageMaxInteger-d.ReservedQuota {
		return teamProtocolError("team_usage_sum_too_large", 422, "usage exceeds exact display bounds; narrow the time range")
	}
	a.total.RecordedQuota += d.RecordedQuota
	a.total.ReservedQuota += d.ReservedQuota
	a.total.Steps++
	a.total.States[d.State]++
	if d.ModelAttempt == nil {
		a.total.UnknownAttemptSteps++
	} else if *d.ModelAttempt {
		a.total.ModelAttempts++
	}
	if d.TaskID != "" && !a.tasks[d.TaskID] {
		a.tasks[d.TaskID] = true
		a.total.LogicalTasks++
	}
	switch d.Settlement {
	case "settled":
		a.total.SettledSteps++
	case "historical_unknown":
		a.total.HistoricalUnknownSteps++
	default:
		a.total.UnsettledSteps++
	}
	if d.Usage != nil && d.Usage.Actual {
		u := d.Usage.Tokens
		// Aggregate input is total input including caches for every provider.
		if !d.Usage.InputIncludesCache {
			if u.Input != nil && u.CacheRead != nil && u.CacheWrite != nil {
				if *u.Input > teamUsageMaxInteger-*u.CacheRead || *u.Input+*u.CacheRead > teamUsageMaxInteger-*u.CacheWrite {
					return teamProtocolError("team_usage_sum_too_large", 422, "usage exceeds exact display bounds")
				}
				n := *u.Input + *u.CacheRead + *u.CacheWrite
				u.Input = &n
			} else {
				u.Input = nil
			}
		}
		for _, p := range []struct {
			n *int64
			c *dto.TeamUsageCounter
		}{{u.Input, &a.total.Tokens.Input}, {u.Output, &a.total.Tokens.Output}, {u.CacheRead, &a.total.Tokens.CacheRead}, {u.CacheWrite, &a.total.Tokens.CacheWrite}, {u.Reasoning, &a.total.Tokens.Reasoning}} {
			if p.n != nil {
				if *p.n < 0 || *p.n > teamUsageMaxInteger-p.c.Value {
					return teamProtocolError("team_usage_sum_too_large", 422, "usage exceeds exact display bounds")
				}
				p.c.Value += *p.n
				p.c.KnownSteps++
			}
		}
	}
	return nil
}
func (s TeamUsageService) Summary(ctx context.Context, userID int, teamID int64, f TeamUsageFilter) (*dto.TeamUsageSummary, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	items, err := s.rows(ctx, userID, teamID, f)
	if err != nil {
		return nil, err
	}
	result := &dto.TeamUsageSummary{TeamID: teamID, Start: f.Start, End: f.End, TimezoneOffsetMinutes: f.TimezoneOffsetMinutes, BucketSeconds: 3600, AsOf: time.Now().Unix(), TimeBasis: "step_created_at:[start,end)", Roles: []dto.TeamUsageRole{}, Purposes: []dto.TeamUsagePurpose{}, Trend: []dto.TeamUsageBucket{}}
	if f.End-f.Start > 72*3600 {
		result.BucketSeconds = 86400
	}
	total := &usageAccumulator{}
	roles := map[string]*usageAccumulator{}
	purposes := map[string]*usageAccumulator{}
	buckets := map[int64]*usageAccumulator{}
	names := map[string]string{}
	for _, d := range items {
		if roles[d.RoleKey] == nil {
			roles[d.RoleKey] = &usageAccumulator{}
		}
		if purposes[d.Purpose] == nil {
			purposes[d.Purpose] = &usageAccumulator{}
		}
		offset := int64(f.TimezoneOffsetMinutes) * 60
		key := ((d.CreatedAt+offset)/result.BucketSeconds)*result.BucketSeconds - offset
		if buckets[key] == nil {
			buckets[key] = &usageAccumulator{}
		}
		for _, a := range []*usageAccumulator{total, roles[d.RoleKey], purposes[d.Purpose], buckets[key]} {
			if err = a.add(d); err != nil {
				return nil, err
			}
		}
		names[d.RoleKey] = d.DisplayName
	}
	result.Totals = total.total
	result.Totals.States = total.total.States
	if result.Totals.States == nil {
		result.Totals.States = map[string]int{}
	}
	for role, a := range roles {
		result.Roles = append(result.Roles, dto.TeamUsageRole{RoleKey: role, DisplayName: names[role], TeamUsageTotals: a.total})
	}
	sort.Slice(result.Roles, func(i, j int) bool { return result.Roles[i].RoleKey < result.Roles[j].RoleKey })
	for p, a := range purposes {
		result.Purposes = append(result.Purposes, dto.TeamUsagePurpose{Purpose: p, TeamUsageTotals: a.total})
	}
	sort.Slice(result.Purposes, func(i, j int) bool { return result.Purposes[i].Purpose < result.Purposes[j].Purpose })
	for key, a := range buckets {
		result.Trend = append(result.Trend, dto.TeamUsageBucket{Start: key, TeamUsageTotals: a.total})
	}
	sort.Slice(result.Trend, func(i, j int) bool { return result.Trend[i].Start < result.Trend[j].Start })
	return result, nil
}
func (s TeamUsageService) Page(ctx context.Context, userID int, teamID int64, f TeamUsageFilter, cursor string) (*dto.TeamUsagePage, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	q, names, err := s.query(ctx, userID, teamID, f)
	if err != nil {
		return nil, err
	}
	if cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(cursor)
		parts := strings.Split(string(raw), ":")
		if e != nil || len(raw) > 128 || len(parts) != 2 || !validTeamIdentifier(parts[1]) {
			return nil, teamProtocolError("team_usage_cursor_invalid", 400, "invalid usage cursor")
		}
		stamp, e := strconv.ParseInt(parts[0], 10, 64)
		if e != nil || stamp < f.Start || stamp >= f.End {
			return nil, teamProtocolError("team_usage_cursor_invalid", 400, "cursor is outside the selected window")
		}
		q = q.Where("(step.created_at < ? OR (step.created_at = ? AND step.id < ?))", stamp, stamp, parts[1])
	}
	var rows []teamUsageRow
	if err = q.Order("step.created_at DESC,step.id DESC").Limit(51).Scan(&rows).Error; err != nil {
		return nil, err
	}
	page := &dto.TeamUsagePage{Steps: []dto.TeamUsageStep{}}
	if len(rows) > 50 {
		last := rows[49]
		page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(last.CreatedAt, 10) + ":" + last.ID))
		rows = rows[:50]
	}
	for _, row := range rows {
		item, e := renderTeamUsageRow(row, userID, names)
		if e != nil {
			return nil, e
		}
		page.Steps = append(page.Steps, item)
	}
	return page, nil
}
