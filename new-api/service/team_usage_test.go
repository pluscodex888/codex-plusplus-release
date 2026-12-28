package service

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func usageInt(v int64) *int64 { return &v }
func teamUsageFixture(t *testing.T) (TeamUsageService, *model.TeamRun, TeamOwner, TeamUsageFilter) {
	t.Helper()
	s, _, owner, _, receipt := teamRunFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamPlannerAttempt{}, &model.TeamRoleRelayAttempt{}))
	r, _ := startTeamRun(t, s, owner, receipt)
	run, err := s.Read(context.Background(), owner, r.RunID)
	require.NoError(t, err)
	return TeamUsageService{DB: s.DB}, run, owner, TeamUsageFilter{Start: 100, End: 200, TimezoneOffsetMinutes: 480}
}
func seedUsageStep(t *testing.T, s TeamUsageService, run *model.TeamRun, id, state string, stamp, quota int64) model.TeamModelStep {
	t.Helper()
	taskID := "task-" + id
	require.NoError(t, s.DB.Create(&model.TeamTask{ID: taskID, RunID: run.ID, TaskKey: taskID, PlanVersion: 1, RoleKey: model.TeamRoleMainProgram, Model: "source-model", ReasoningEffort: "high"}).Error)
	step := model.TeamModelStep{ID: id, RunID: run.ID, TaskID: taskID, IdempotencyKey: id, State: state, CreatedAt: stamp, UpdatedAt: stamp, ActualQuota: quota}
	require.NoError(t, s.DB.Create(&step).Error)
	return step
}
func TestTeamUsageOwnerTimeWindowLedgerAndAttemptDenominators(t *testing.T) {
	s, run, owner, f := teamUsageFixture(t)
	seedUsageStep(t, s, run, "before", "completed", 99, 9000)
	seedUsageStep(t, s, run, "at-end", "completed", 200, 9000)
	a := seedUsageStep(t, s, run, "one", "completed", 100, 10)
	b := seedUsageStep(t, s, run, "two", "discarded", 120, 20)
	c := seedUsageStep(t, s, run, "three", "unknown", 140, 7)
	known := true
	unknown := false
	require.NoError(t, s.DB.Model(&a).Updates(map[string]any{"billing_confirmed": known, "sent_at": 100}).Error)
	require.NoError(t, s.DB.Model(&b).Updates(map[string]any{"billing_confirmed": known, "sent_at": 120, "task_id": a.TaskID}).Error)
	require.NoError(t, s.DB.Model(&c).Updates(map[string]any{"billing_confirmed": unknown, "sent_at": 140, "reserved_quota": 13}).Error)
	seedUsageStep(t, s, run, "old-failed", "failed", 160, 3)
	result, err := s.Summary(context.Background(), owner.UserID, run.TeamID, f)
	require.NoError(t, err)
	assert.EqualValues(t, 40, result.Totals.RecordedQuota)
	assert.EqualValues(t, 13, result.Totals.ReservedQuota)
	assert.Equal(t, 4, result.Totals.Steps)
	assert.Equal(t, 3, result.Totals.ModelAttempts)
	assert.Equal(t, 1, result.Totals.UnknownAttemptSteps)
	assert.Equal(t, 3, result.Totals.LogicalTasks)
	assert.Equal(t, 2, result.Totals.SettledSteps)
	assert.Equal(t, 1, result.Totals.UnsettledSteps)
	assert.Equal(t, 1, result.Totals.HistoricalUnknownSteps)
	assert.Equal(t, "主程序·小明", result.Roles[0].DisplayName)
	_, err = s.Summary(context.Background(), owner.UserID+1, run.TeamID, f)
	assert.ErrorIs(t, err, model.ErrTeamNotFound)
	foreign := *run
	foreign.ID = "foreign-user"
	foreign.UserID = owner.UserID + 1
	foreign.OwnerKey = teamScopeKey(foreign.UserID, "foreign")
	require.NoError(t, s.DB.Create(&foreign).Error)
	seedUsageStep(t, s, &foreign, "foreign-step", "completed", 150, 100000)
	result, err = s.Summary(context.Background(), owner.UserID, run.TeamID, f)
	require.NoError(t, err)
	assert.EqualValues(t, 40, result.Totals.RecordedQuota)
	page, err := s.Page(context.Background(), owner.UserID, run.TeamID, f, "")
	require.NoError(t, err)
	require.Len(t, page.Steps, 4)
	assert.Equal(t, "old-failed", page.Steps[0].ID)
	assert.Equal(t, "historical_unknown", page.Steps[0].Settlement)
	assert.Nil(t, page.Steps[0].Usage)
}
func TestTeamUsagePagingBoundariesAndQueryBudget(t *testing.T) {
	s, run, owner, f := teamUsageFixture(t)
	for i := 0; i < 55; i++ {
		seedUsageStep(t, s, run, common.GetUUID(), "reserved", 150, 0)
	}
	page, err := s.Page(context.Background(), owner.UserID, run.TeamID, f, "")
	require.NoError(t, err)
	require.Len(t, page.Steps, 50)
	require.NotEmpty(t, page.NextCursor)
	next, err := s.Page(context.Background(), owner.UserID, run.TeamID, f, page.NextCursor)
	require.NoError(t, err)
	require.Len(t, next.Steps, 5)
	assert.Empty(t, next.NextCursor)
	seen := map[string]bool{}
	for _, d := range append(page.Steps, next.Steps...) {
		assert.False(t, seen[d.ID])
		seen[d.ID] = true
	}
	for _, cursor := range []string{"not base64", "MTo6", "MjAwOm91dHNpZGU"} {
		_, err = s.Page(context.Background(), owner.UserID, run.TeamID, f, cursor)
		require.Error(t, err)
	}
	for _, bad := range []TeamUsageFilter{{Start: 200, End: 100}, {Start: 0, End: 32 * 86400}, {Start: 100, End: 200, TimezoneOffsetMinutes: 841}} {
		_, err = s.Summary(context.Background(), owner.UserID, run.TeamID, bad)
		requireTeamContextError(t, err, "team_usage_range_invalid")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.Summary(ctx, owner.UserID, run.TeamID, f)
	require.Error(t, err)
	assert.True(t, s.DB.Migrator().HasIndex(&model.TeamModelStep{}, "idx_team_usage_time"))
	assert.True(t, s.DB.Migrator().HasIndex(&model.TeamRun{}, "idx_team_usage_owner"))
}
func TestTeamUsagePartialUnknownAndCacheSemantics(t *testing.T) {
	a := &usageAccumulator{}
	known := dto.TeamUsageStep{State: "failed", Usage: &dto.TeamUsageMeasurement{Actual: true, InputIncludesCache: true, Tokens: dto.TeamUsageTokens{Input: usageInt(100), CacheRead: usageInt(40), CacheWrite: usageInt(0)}}}
	require.NoError(t, a.add(known))
	assert.EqualValues(t, 100, a.total.Tokens.Input.Value)
	assert.Equal(t, 1, a.total.Tokens.Input.KnownSteps)
	assert.Zero(t, a.total.Tokens.Output.KnownSteps)
	assert.Equal(t, 1, a.total.Tokens.CacheWrite.KnownSteps)
	known.Usage.InputIncludesCache = false
	known.Usage.Tokens = dto.TeamUsageTokens{Input: usageInt(100), Output: usageInt(20), CacheRead: usageInt(30), CacheWrite: usageInt(10), Reasoning: usageInt(5)}
	require.NoError(t, a.add(known))
	assert.EqualValues(t, 240, a.total.Tokens.Input.Value)
	assert.EqualValues(t, 20, a.total.Tokens.Output.Value, "reasoning already belongs to output")
	assert.EqualValues(t, 5, a.total.Tokens.Reasoning.Value)
	known.Usage.Tokens.CacheWrite = nil
	require.NoError(t, a.add(known))
	assert.Equal(t, 2, a.total.Tokens.Input.KnownSteps, "cannot invent missing Anthropic cache input")
	known.Usage.Tokens = dto.TeamUsageTokens{Input: usageInt(teamUsageMaxInteger), CacheRead: usageInt(1), CacheWrite: usageInt(0)}
	require.Error(t, a.add(known))
}

func TestTeamUsageOversizedWindowNeverReturnsPartialTotals(t *testing.T) {
	s, run, owner, f := teamUsageFixture(t)
	steps := make([]model.TeamModelStep, teamUsageMaxSteps+1)
	for i := range steps {
		id := common.GetUUID()
		steps[i] = model.TeamModelStep{ID: id, IdempotencyKey: id, RunID: run.ID, CreatedAt: 150, State: "completed", ActualQuota: 1}
	}
	require.NoError(t, s.DB.CreateInBatches(steps, 100).Error)
	result, err := s.Summary(context.Background(), owner.UserID, run.TeamID, f)
	require.Nil(t, result)
	requireTeamContextError(t, err, "team_usage_range_too_large")
}
func TestTeamUsageObserverPreservesReportedZeroAndEstimatedOrder(t *testing.T) {
	for _, before := range []bool{false, true} {
		t.Run(map[bool]string{false: "estimated_then_terminal", true: "terminal_then_estimated"}[before], func(t *testing.T) {
			o := &TeamPlannerRelay{}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(WithTeamPlannerRelay(context.Background(), o))
			raw := []byte(`{"usage":{"input_tokens":10,"output_tokens":0,"input_tokens_details":{"cached_tokens":0},"private":"never store"}}`)
			if before {
				ObserveTeamProviderUsage(c, raw)
			}
			observeTeamBillingUsage(c, &relaycommon.RelayInfo{}, &dto.Usage{PromptTokens: 10, UsageSource: "estimated"})
			if !before {
				ObserveTeamProviderUsage(c, raw)
			}
			var got dto.TeamUsageMeasurement
			require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &got))
			assert.True(t, got.Actual, "provider measurements remain real even when billing estimates another field")
			assert.EqualValues(t, 10, *got.Tokens.Input)
			assert.EqualValues(t, 0, *got.Tokens.Output)
			assert.NotContains(t, string(got.RawUsage), "private")
		})
	}
	o := &TeamPlannerRelay{}
	o.observeTeamUsageEnvelope([]byte(`{"response":{"usage":{"input_tokens":10,"output_tokens":0,"input_tokens_details":{"cached_tokens":0}}}}`), "provider_usage_envelope")
	var got dto.TeamUsageMeasurement
	require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &got))
	assert.True(t, got.Actual)
	require.NotNil(t, got.Tokens.Output)
	assert.Zero(t, *got.Tokens.Output)
	require.NotNil(t, got.Tokens.CacheRead)
	assert.Nil(t, got.Tokens.CacheWrite)
	require.NoError(t, validateTeamUsageMeasurement(got))
	got.RawUsageSHA256 = "bad"
	require.Error(t, validateTeamUsageMeasurement(got))
	plain, _ := gin.CreateTestContext(httptest.NewRecorder())
	plain.Request = httptest.NewRequest("POST", "/v1/responses", nil)
	ObserveTeamProviderUsage(plain, []byte(`{"usage":{"input_tokens":10}}`))
	observeTeamBillingUsage(plain, &relaycommon.RelayInfo{}, &dto.Usage{PromptTokens: 10})
}
func TestTeamUsageRealPlannerReleasedReservation(t *testing.T) {
	s, runs, owner, attempt := plannerFixture(t)
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRoleRelayAttempt{}))
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "actual-wire-digest"))
	require.NoError(t, s.Finish(ctx, *attempt, []byte(`{"status":"completed","output":[]}`), true, true, 120))
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.Zero(t, run.ReservedQuota)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
	assert.EqualValues(t, 500, step.ReservedQuota, "historical quotation remains untouched")
	result, err := (TeamUsageService{DB: s.DB}).Summary(ctx, owner.UserID, run.TeamID, TeamUsageFilter{Start: time.Now().Unix() - 60, End: time.Now().Unix() + 60})
	require.NoError(t, err)
	assert.Zero(t, result.Totals.ReservedQuota, "released planner quotation is not a pending hold")
	assert.EqualValues(t, 120, result.Totals.RecordedQuota)
	assert.Equal(t, 1, result.Totals.ModelAttempts)
}

func TestTeamUsageMissingNullAndSyntheticBillingStayUnknown(t *testing.T) {
	for _, raw := range []string{`{"usage":{"input_tokens":100,"output_tokens":null,"input_tokens_details":{"cached_tokens":null,"cached_creation_tokens":0}}}`, `{"usage":{"input_tokens":100,"input_tokens_details":{"cached_creation_tokens":0}}}`} {
		o := &TeamPlannerRelay{}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(WithTeamPlannerRelay(context.Background(), o))
		ObserveTeamProviderUsage(c, []byte(raw))
		// This matches the real Responses stream fallback: positive local
		// estimate with no UsageSource marker. Billing must not create evidence.
		observeTeamBillingUsage(c, &relaycommon.RelayInfo{}, &dto.Usage{PromptTokens: 100, CompletionTokens: 17, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 31}})
		var got dto.TeamUsageMeasurement
		require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &got))
		require.True(t, got.Actual)
		assert.EqualValues(t, 100, *got.Tokens.Input)
		assert.Nil(t, got.Tokens.Output)
		assert.Nil(t, got.Tokens.CacheRead)
		require.NotNil(t, got.Tokens.CacheWrite)
		assert.Zero(t, *got.Tokens.CacheWrite)
	}
	o := &TeamPlannerRelay{}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(WithTeamPlannerRelay(context.Background(), o))
	observeTeamBillingUsage(c, &relaycommon.RelayInfo{}, &dto.Usage{PromptTokens: 10, CompletionTokens: 11})
	var got dto.TeamUsageMeasurement
	require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &got))
	assert.False(t, got.Actual)
	assert.Nil(t, got.Tokens.Input)
}

func TestTeamUsageImageLargeEnvelopeAndInvalidSubsets(t *testing.T) {
	o := &TeamRoleRelay{}
	o.ObserveImageResponse([]byte(`{"data":[{"b64_json":"` + strings.Repeat("A", dto.TeamContextByteBudget+1) + `"}],"usage":{"input_tokens":100,"output_tokens":20,"input_tokens_details":{"cached_tokens":0}}}`))
	var got dto.TeamUsageMeasurement
	require.NoError(t, common.Unmarshal([]byte(*o.Billing.UsageDocument()), &got))
	assert.True(t, got.Actual)
	assert.Equal(t, "provider_image_usage_envelope", got.Source)
	assert.EqualValues(t, 100, *got.Tokens.Input)
	assert.NotContains(t, string(got.RawUsage), "b64_json")
	require.NoError(t, validateTeamUsageMeasurement(got))
	got.Tokens.CacheRead = usageInt(200)
	require.Error(t, validateTeamUsageMeasurement(got), "ratio=1 cannot hide an impossible cache subset")
	got.Tokens.CacheRead = usageInt(80)
	got.Tokens.CacheWrite = usageInt(80)
	require.Error(t, validateTeamUsageMeasurement(got), "ratio=1 also cannot hide overlapping read and write subsets")
	got.Tokens.CacheRead = usageInt(0)
	got.Tokens.CacheWrite = usageInt(0)
	got.Tokens.Reasoning = usageInt(21)
	require.Error(t, validateTeamUsageMeasurement(got))
}

func TestTeamUsageRealRoleLedgerRoundTripAndWhatIf(t *testing.T) {
	o, info := roleRelayFixture(t)
	require.NoError(t, o.Service.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
	_, err := o.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, o.BeginWireSend(context.Background(), "responses", o.Authorization.Request))
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/v1/responses", nil).WithContext(WithTeamRoleRelay(context.Background(), o))
	raw := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":40,"cached_creation_tokens":0},"output_tokens_details":{"reasoning_tokens":5}}}`)
	ObserveTeamProviderUsage(c, raw)
	o.ObserveResponse(raw)
	usage := &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 40}}
	observeTeamBillingUsage(c, info, usage)
	o.Billing.recordBilling(500, nil)
	require.NoError(t, o.Finish(context.Background()))
	require.NoError(t, o.Finish(context.Background()))
	s := TeamUsageService{DB: o.Service.DB}
	f := TeamUsageFilter{Start: time.Now().Unix() - 60, End: time.Now().Unix() + 60}
	result, err := s.Summary(context.Background(), o.Authorization.Owner.UserID, o.Authorization.Run.TeamID, f)
	require.NoError(t, err)
	assert.EqualValues(t, 500, result.Totals.RecordedQuota)
	assert.Equal(t, 1, result.Totals.ModelAttempts)
	assert.EqualValues(t, 100, result.Totals.Tokens.Input.Value)
	page, err := s.Page(context.Background(), o.Authorization.Owner.UserID, o.Authorization.Run.TeamID, f, "")
	require.NoError(t, err)
	require.Len(t, page.Steps, 1)
	require.NotNil(t, page.Steps[0].Snapshot)
	require.NotNil(t, page.Steps[0].RelayDurationMS)
	assert.GreaterOrEqual(t, *page.Steps[0].RelayDurationMS, int64(0))
	assert.Equal(t, "主程序·小明", page.Steps[0].Snapshot.RoleName)
	compare, err := s.Compare(context.Background(), o.Authorization.Owner.UserID, o.Authorization.Run.TeamID, f, []string{"openai/gpt-oss-120b"}, func(name, group, effort string) (types.PriceData, string, error) {
		assert.Equal(t, "openai/gpt-oss-120b", name)
		assert.Equal(t, "high", effort)
		return types.PriceData{UsePrice: true, ModelPrice: 0.002, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}, "target-billing-group", nil
	})
	require.NoError(t, err)
	require.Len(t, compare.Comparisons, 1)
	item := compare.Comparisons[0]
	require.Equal(t, 1, item.MatchedSteps)
	assert.EqualValues(t, 1000, *item.EstimatedQuota)
	assert.EqualValues(t, 500, *item.SourceQuota)
	assert.EqualValues(t, 500, *item.DifferenceQuota)
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", o.Step.ID).Error)
	assert.EqualValues(t, 500, step.ActualQuota, "comparison cannot write to actual charges")
}

func TestTeamUsageWhatIfRejectsRawModalityLostByCanonicalAdaptor(t *testing.T) {
	for _, field := range []string{"input_tokens_details", "prompt_tokens_details", "output_tokens_details", "completion_tokens_details"} {
		for _, modality := range []string{"image_tokens", "audio_tokens"} {
			t.Run(field+"/"+modality, func(t *testing.T) {
				o := &TeamPlannerRelay{}
				o.observeTeamUsageEnvelope([]byte(`{"usage":{"input_tokens":100,"output_tokens":20,"`+field+`":{"`+modality+`":10}}}`), "provider_usage_envelope")
				var measurement dto.TeamUsageMeasurement
				require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &measurement))
				// The actual Responses adaptor only copies selected canonical fields.
				measurement.BillingUsage = []byte(`{"prompt_tokens":100,"completion_tokens":20}`)
				yes := true
				reason, _ := teamUsageComparable(dto.TeamUsageStep{RoleKey: "main_program", ModelAttempt: &yes, Settlement: "settled", Snapshot: &dto.TeamUsageSnapshot{}, Usage: &measurement})
				assert.Equal(t, "modality_not_comparable", reason)
			})
		}
	}
}
