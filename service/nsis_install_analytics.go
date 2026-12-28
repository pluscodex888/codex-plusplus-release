package service

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
)

var nsisProgressMilestones = []string{"start", "8", "60", "90", "100"}

type answerNSISInstallEventFact struct {
	ID             int64     `json:"id"`
	TerminalID     int64     `json:"terminal_id"`
	ComputerName   string    `json:"computer_name"`
	ComputerKey    string    `json:"computer_key"`
	RunID          string    `json:"run_id"`
	Milestone      string    `json:"milestone"`
	MilestoneOrder int       `json:"milestone_order"`
	Percent        int       `json:"percent"`
	PackageVersion string    `json:"package_version"`
	PackageBuildID string    `json:"package_build_id"`
	InstallMode    string    `json:"install_mode"`
	Stage          string    `json:"stage"`
	FailureStage   string    `json:"failure_stage"`
	FailureDetail  string    `json:"failure_detail"`
	ExitCode       int       `json:"exit_code"`
	OccurredAt     time.Time `json:"occurred_at"`
	BusinessDate   string    `json:"business_date"`
}

type NSISInstallDailySummary struct {
	BusinessDate     string  `json:"business_date"`
	InstallComputers int     `json:"install_computers"`
	RegisteredUsers  int     `json:"registered_users"`
	InstallRuns      int     `json:"install_runs"`
	SuccessComputers int     `json:"success_computers"`
	FailureComputers int     `json:"failure_computers"`
	CompletionRate   float64 `json:"completion_rate"`
}

type NSISInstallComputerSummary struct {
	ComputerName      string `json:"computer_name"`
	TerminalID        int64  `json:"terminal_id"`
	FarthestMilestone string `json:"farthest_milestone"`
	FarthestPercent   int    `json:"farthest_percent"`
	Succeeded         bool   `json:"succeeded"`
	FailureReported   bool   `json:"failure_reported"`
	FirstOccurredAt   int64  `json:"first_occurred_at"`
	LastOccurredAt    int64  `json:"last_occurred_at"`
	InstallRuns       int    `json:"install_runs"`
	EventCount        int    `json:"event_count"`
	PackageVersion    string `json:"package_version"`
	PackageBuildID    string `json:"package_build_id"`
	InstallMode       string `json:"install_mode"`
	LastStage         string `json:"last_stage"`
	LastFailureStage  string `json:"last_failure_stage"`
	LastFailureDetail string `json:"last_failure_detail"`
	LastExitCode      int    `json:"last_exit_code"`
}

type NSISInstallDropoff struct {
	Milestone string  `json:"milestone"`
	Label     string  `json:"label"`
	Computers int     `json:"computers"`
	Total     int     `json:"total"`
	Rate      float64 `json:"rate"`
	Status    bool    `json:"status"`
}

type NSISInstallDayDetail struct {
	BusinessDate     string                       `json:"business_date"`
	InstallComputers int                          `json:"install_computers"`
	InstallRuns      int                          `json:"install_runs"`
	SuccessComputers int                          `json:"success_computers"`
	FailureComputers int                          `json:"failure_computers"`
	Computers        []NSISInstallComputerSummary `json:"computers"`
	Dropoff          []NSISInstallDropoff         `json:"dropoff"`
}

type NSISInstallWeeklySummary struct {
	WeekStart        string               `json:"week_start"`
	WeekEnd          string               `json:"week_end"`
	ObservedDays     int                  `json:"observed_days"`
	InstallComputers int                  `json:"install_computers"`
	InstallRuns      int                  `json:"install_runs"`
	MeanDropoff      []NSISInstallDropoff `json:"mean_dropoff"`
}

type nsisComputerAccumulator struct {
	name, key                  string
	terminalID                 int64
	firstAt, lastAt            time.Time
	farthestMilestone          string
	farthestOrder, farthestPct int
	succeeded, failureReported bool
	runs                       map[string]bool
	eventCount                 int
	packageVersion             string
	packageBuildID             string
	installMode                string
	lastStage                  string
	lastFailureStage           string
	lastFailureDetail          string
	lastExitCode               int
}

func fetchNSISInstallFacts(ctx context.Context, fromDate, toDate string) ([]answerNSISInstallEventFact, error) {
	items := make([]answerNSISInstallEventFact, 0)
	_, err := fetchRetentionFacts(ctx, "nsis_install_events", fromDate, toDate, &items)
	return items, err
}

func nsisRate(value, total int) float64 {
	if total <= 0 {
		return 0
	}
	return float64(value) / float64(total)
}

func nsisMilestoneLabel(value string) string {
	switch value {
	case "start":
		return "安装程序启动"
	case "8", "60", "90", "100":
		return value + "%"
	case "failure":
		return "安装失败"
	default:
		return value
	}
}

func aggregateNSISComputerFacts(facts []answerNSISInstallEventFact) map[string]*nsisComputerAccumulator {
	result := make(map[string]*nsisComputerAccumulator)
	for i := range facts {
		fact := &facts[i]
		key := strings.TrimSpace(fact.ComputerKey)
		if key == "" {
			continue
		}
		item := result[key]
		if item == nil {
			item = &nsisComputerAccumulator{key: key, name: strings.TrimSpace(fact.ComputerName), terminalID: fact.TerminalID,
				runs: make(map[string]bool), farthestPct: -1}
			result[key] = item
		}
		item.eventCount++
		if fact.RunID != "" {
			item.runs[fact.RunID] = true
		}
		if item.firstAt.IsZero() || fact.OccurredAt.Before(item.firstAt) {
			item.firstAt = fact.OccurredAt
		}
		if item.lastAt.IsZero() || fact.OccurredAt.After(item.lastAt) || (fact.OccurredAt.Equal(item.lastAt) && fact.ID > 0) {
			item.lastAt = fact.OccurredAt
			item.name, item.terminalID = strings.TrimSpace(fact.ComputerName), fact.TerminalID
			item.packageVersion, item.packageBuildID = fact.PackageVersion, fact.PackageBuildID
			item.installMode, item.lastStage, item.lastExitCode = fact.InstallMode, fact.Stage, fact.ExitCode
			item.lastFailureStage, item.lastFailureDetail = fact.FailureStage, fact.FailureDetail
		}
		if fact.Milestone == "failure" {
			item.failureReported = true
		} else if fact.MilestoneOrder > item.farthestOrder {
			item.farthestOrder, item.farthestMilestone, item.farthestPct = fact.MilestoneOrder, fact.Milestone, fact.Percent
		}
		if fact.Milestone == "100" {
			item.succeeded = true
		}
	}
	return result
}

func nsisComputerSummaries(values map[string]*nsisComputerAccumulator) []NSISInstallComputerSummary {
	rows := make([]NSISInstallComputerSummary, 0, len(values))
	for _, item := range values {
		farthest := nsisFarthestProgressMilestone(item)
		rows = append(rows, NSISInstallComputerSummary{
			ComputerName: item.name, TerminalID: item.terminalID, FarthestMilestone: farthest, FarthestPercent: item.farthestPct,
			Succeeded: item.succeeded, FailureReported: item.failureReported, FirstOccurredAt: item.firstAt.Unix(),
			LastOccurredAt: item.lastAt.Unix(), InstallRuns: len(item.runs), EventCount: item.eventCount,
			PackageVersion: item.packageVersion, PackageBuildID: item.packageBuildID, InstallMode: item.installMode,
			LastStage: item.lastStage, LastFailureStage: item.lastFailureStage,
			LastFailureDetail: item.lastFailureDetail, LastExitCode: item.lastExitCode,
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].LastOccurredAt == rows[j].LastOccurredAt {
			return strings.ToLower(rows[i].ComputerName) < strings.ToLower(rows[j].ComputerName)
		}
		return rows[i].LastOccurredAt > rows[j].LastOccurredAt
	})
	return rows
}

// nsisFarthestProgressMilestone returns only an installer progress node.
// A failure is an outcome, not a page in the installation funnel. Historical
// failure-only records are attributed to start because receiving the failure
// report proves that the installer process ran, even when its start event is
// missing.
func nsisFarthestProgressMilestone(item *nsisComputerAccumulator) string {
	if item == nil {
		return ""
	}
	if item.farthestMilestone != "" {
		return item.farthestMilestone
	}
	if item.failureReported {
		return "start"
	}
	return ""
}

func nsisDropoff(values map[string]*nsisComputerAccumulator) []NSISInstallDropoff {
	total := len(values)
	counts := make(map[string]int)
	for _, item := range values {
		milestone := nsisFarthestProgressMilestone(item)
		if milestone != "" {
			counts[milestone]++
		}
	}
	rows := make([]NSISInstallDropoff, 0, len(nsisProgressMilestones))
	for _, milestone := range nsisProgressMilestones {
		rows = append(rows, NSISInstallDropoff{Milestone: milestone, Label: nsisMilestoneLabel(milestone),
			Computers: counts[milestone], Total: total, Rate: nsisRate(counts[milestone], total)})
	}
	return rows
}

func buildNSISInstallDayDetail(day string, facts []answerNSISInstallEventFact) NSISInstallDayDetail {
	values := aggregateNSISComputerFacts(facts)
	runs, successes, failures := 0, 0, 0
	for _, item := range values {
		runs += len(item.runs)
		if item.succeeded {
			successes++
		}
		if item.failureReported && !item.succeeded {
			failures++
		}
	}
	return NSISInstallDayDetail{BusinessDate: day, InstallComputers: len(values), InstallRuns: runs,
		SuccessComputers: successes, FailureComputers: failures, Computers: nsisComputerSummaries(values), Dropoff: nsisDropoff(values)}
}

func QueryNSISInstallDay(ctx context.Context, day string) (*NSISInstallDayDetail, error) {
	facts, err := fetchNSISInstallFacts(ctx, day, day)
	if err != nil {
		return nil, err
	}
	result := buildNSISInstallDayDetail(day, facts)
	return &result, nil
}

func registrationCountsByDate(ctx context.Context, fromDate, toDate string) (map[string]int, error) {
	type row struct {
		CohortDate string
		Count      int
	}
	rows := make([]row, 0)
	err := model.DB.WithContext(ctx).Model(&model.RetentionUserProfile{}).Select("cohort_date, COUNT(*) AS count").
		Where("cohort_date >= ? AND cohort_date <= ?", fromDate, toDate).Group("cohort_date").Scan(&rows).Error
	result := make(map[string]int, len(rows))
	for _, item := range rows {
		result[item.CohortDate] = item.Count
	}
	return result, err
}

func QueryNSISInstallDaily(ctx context.Context, asOf time.Time) ([]NSISInstallDailySummary, error) {
	location := retentionServiceLocation()
	asOf = asOf.In(location)
	from := asOf.AddDate(0, 0, -29)
	fromDate, toDate := from.Format("2006-01-02"), asOf.Format("2006-01-02")
	facts, err := fetchNSISInstallFacts(ctx, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	registrations, err := registrationCountsByDate(ctx, fromDate, toDate)
	if err != nil {
		return nil, err
	}
	byDay := make(map[string][]answerNSISInstallEventFact)
	for _, item := range facts {
		byDay[item.BusinessDate] = append(byDay[item.BusinessDate], item)
	}
	rows := make([]NSISInstallDailySummary, 0, 30)
	for offset := 0; offset < 30; offset++ {
		day := asOf.AddDate(0, 0, -offset).Format("2006-01-02")
		detail := buildNSISInstallDayDetail(day, byDay[day])
		rows = append(rows, NSISInstallDailySummary{BusinessDate: day, InstallComputers: detail.InstallComputers,
			RegisteredUsers: registrations[day], InstallRuns: detail.InstallRuns, SuccessComputers: detail.SuccessComputers,
			FailureComputers: detail.FailureComputers, CompletionRate: nsisRate(detail.SuccessComputers, detail.InstallComputers)})
	}
	return rows, nil
}

func mondayOf(value time.Time) time.Time {
	weekday := (int(value.Weekday()) + 6) % 7
	return value.AddDate(0, 0, -weekday)
}

func QueryNSISInstallWeekly(ctx context.Context, asOf time.Time) ([]NSISInstallWeeklySummary, error) {
	location := retentionServiceLocation()
	asOf = asOf.In(location)
	from := asOf.AddDate(0, 0, -29)
	facts, err := fetchNSISInstallFacts(ctx, from.Format("2006-01-02"), asOf.Format("2006-01-02"))
	if err != nil {
		return nil, err
	}
	byDay := make(map[string][]answerNSISInstallEventFact)
	for _, item := range facts {
		byDay[item.BusinessDate] = append(byDay[item.BusinessDate], item)
	}
	type weekAccumulator struct {
		start, end   time.Time
		computers    map[string]bool
		runs         map[string]bool
		observedDays int
		rateSums     map[string]float64
	}
	weeks := make(map[string]*weekAccumulator)
	for cursor := from; !cursor.After(asOf); cursor = cursor.AddDate(0, 0, 1) {
		day := cursor.Format("2006-01-02")
		weekStart := mondayOf(cursor)
		key := weekStart.Format("2006-01-02")
		week := weeks[key]
		if week == nil {
			week = &weekAccumulator{start: weekStart, end: weekStart.AddDate(0, 0, 6), computers: make(map[string]bool),
				runs: make(map[string]bool), rateSums: make(map[string]float64)}
			weeks[key] = week
		}
		if week.start.Before(from) {
			week.start = from
		}
		if week.end.After(asOf) {
			week.end = asOf
		}
		values := aggregateNSISComputerFacts(byDay[day])
		if len(values) == 0 {
			continue
		}
		week.observedDays++
		for computerKey, item := range values {
			week.computers[computerKey] = true
			for runID := range item.runs {
				week.runs[computerKey+"\x00"+runID] = true
			}
		}
		for _, metric := range nsisDropoff(values) {
			week.rateSums[metric.Milestone] += metric.Rate
		}
	}
	keys := make([]string, 0, len(weeks))
	for key := range weeks {
		keys = append(keys, key)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(keys)))
	rows := make([]NSISInstallWeeklySummary, 0, len(keys))
	for _, key := range keys {
		week := weeks[key]
		metrics := make([]NSISInstallDropoff, 0, len(nsisProgressMilestones))
		for _, milestone := range nsisProgressMilestones {
			value := 0.0
			if week.observedDays > 0 {
				value = week.rateSums[milestone] / float64(week.observedDays)
			}
			metrics = append(metrics, NSISInstallDropoff{Milestone: milestone, Label: nsisMilestoneLabel(milestone),
				Total: len(week.computers), Rate: value})
		}
		rows = append(rows, NSISInstallWeeklySummary{WeekStart: week.start.Format("2006-01-02"), WeekEnd: week.end.Format("2006-01-02"),
			ObservedDays: week.observedDays, InstallComputers: len(week.computers), InstallRuns: len(week.runs), MeanDropoff: metrics})
	}
	return rows, nil
}
