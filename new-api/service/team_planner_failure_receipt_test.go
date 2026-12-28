package service

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const plannerFailureBody = `{"id":"resp_failed_fixture","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","status":"incomplete","content":[{"type":"output_text","text":"{partial"}]}],"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120,"input_tokens_details":{"cached_tokens":60},"output_tokens_details":{"reasoning_tokens":11}}}`
const plannerChatFailureBody = `{"id":"chat_failed_fixture","model":"glm-5.3-flash","choices":[{"index":0,"finish_reason":"length","message":{"role":"assistant","content":"{partial"}}],"usage":{"prompt_tokens":100,"completion_tokens":20,"total_tokens":120,"prompt_cache_hit_tokens":60,"completion_tokens_details":{"reasoning_tokens":11}}}`

func TestTeamPlannerTokenQuotaBoundIgnoresInactivePerRequestSentinel(t *testing.T) {
	info := &relaycommon.RelayInfo{PriceData: types.PriceData{UsePrice: false, ModelPrice: -1, ModelRatio: 1, CompletionRatio: 2, CacheRatio: 0.1, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	bound, err := TeamPlannerQuotaBound(info, 100)
	require.NoError(t, err)
	assert.Equal(t, 100+1024+TeamPlannerMaxOutputTokens*2, bound)
	info.PriceData.UsePrice = true
	_, err = TeamPlannerQuotaBound(info, 100)
	require.Error(t, err)
	info.PriceData.UsePrice = false
	for _, bad := range []float64{-1, math.NaN(), math.Inf(1)} {
		info.PriceData.CompletionRatio = bad
		_, err = TeamPlannerQuotaBound(info, 100)
		require.Error(t, err)
	}
}

func TestTeamPlannerFailureReceiptCacheCategoriesRespectInput(t *testing.T) {
	for _, chat := range []bool{false, true} {
		for _, write := range []int{40, 41} {
			raw, protocol := plannerFailureBody, "responses"
			if chat {
				raw, protocol = plannerChatFailureBody, "glm_chat"
			}
			var body map[string]any
			require.NoError(t, common.Unmarshal([]byte(raw), &body))
			usage := body["usage"].(map[string]any)
			detailKey := "input_tokens_details"
			if chat {
				detailKey = "prompt_tokens_details"
			}
			usage[detailKey] = map[string]any{"cached_tokens": 60, "cached_creation_tokens": write}
			encoded, err := common.Marshal(body)
			require.NoError(t, err)
			o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{ID: "attempt"}, wireProtocol: protocol, wireDigest: "wire"}
			if write == 40 {
				require.NotNil(t, o.ObserveProviderFailure(encoded, chat))
			} else {
				require.Nil(t, o.ObserveProviderFailure(encoded, chat))
			}
		}
	}
}

func TestTeamPlannerFailureReceiptUsageAndWireProof(t *testing.T) {
	for _, chat := range []bool{false, true} {
		t.Run(map[bool]string{false: "responses", true: "glm_chat"}[chat], func(t *testing.T) {
			raw, protocol := plannerFailureBody, "responses"
			if chat {
				raw, protocol = plannerChatFailureBody, "glm_chat"
			}
			o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{ID: "attempt", Model: "glm-5.3-flash"}, wireProtocol: protocol, wireDigest: "wire"}
			usage := o.ObserveProviderFailure([]byte(raw), chat)
			require.NotNil(t, usage)
			assert.Equal(t, 100, usage.PromptTokens)
			assert.Equal(t, 20, usage.CompletionTokens)
			assert.Equal(t, 60, usage.PromptTokensDetails.CachedTokens)
			assert.Equal(t, 11, usage.CompletionTokenDetails.ReasoningTokens)
			assert.False(t, o.ProviderCompleted())
			assert.Equal(t, raw, string(o.providerFailure.raw))
			assert.False(t, o.providerFailure.settled)
		})
	}
	for name, change := range map[string]func(string) string{
		"missing_usage":      func(s string) string { return strings.Replace(s, `"usage":`, `"untrusted_usage":`, 1) },
		"missing_counter":    func(s string) string { return strings.Replace(s, `"output_tokens":20,`, ``, 1) },
		"null_counter":       func(s string) string { return strings.Replace(s, `"output_tokens":20`, `"output_tokens":null`, 1) },
		"negative_counter":   func(s string) string { return strings.Replace(s, `"output_tokens":20`, `"output_tokens":-1`, 1) },
		"fractional_counter": func(s string) string { return strings.Replace(s, `"output_tokens":20`, `"output_tokens":1.5`, 1) },
		"overflow_counter": func(s string) string {
			return strings.Replace(s, `"output_tokens":20`, `"output_tokens":9007199254740993`, 1)
		},
		"wrong_total":              func(s string) string { return strings.Replace(s, `"total_tokens":120`, `"total_tokens":121`, 1) },
		"zero_input":               func(s string) string { return strings.Replace(s, `"input_tokens":100`, `"input_tokens":0`, 1) },
		"missing_id":               func(s string) string { return strings.Replace(s, `"id":"resp_failed_fixture",`, ``, 1) },
		"missing_reason":           func(s string) string { return strings.Replace(s, `"reason":"max_output_tokens"`, ``, 1) },
		"malformed_details":        func(s string) string { return strings.Replace(s, `{"cached_tokens":60}`, `[]`, 1) },
		"cache_exceeds_input":      func(s string) string { return strings.Replace(s, `"cached_tokens":60`, `"cached_tokens":101`, 1) },
		"negative_cache":           func(s string) string { return strings.Replace(s, `"cached_tokens":60`, `"cached_tokens":-1`, 1) },
		"null_cache":               func(s string) string { return strings.Replace(s, `"cached_tokens":60`, `"cached_tokens":null`, 1) },
		"reasoning_exceeds_output": func(s string) string { return strings.Replace(s, `"reasoning_tokens":11`, `"reasoning_tokens":21`, 1) },
		"duplicate_status": func(s string) string {
			return strings.Replace(s, `"status":"incomplete",`, `"status":"incomplete","status":"incomplete",`, 1)
		},
		"duplicate_usage": func(s string) string {
			return strings.Replace(s, `"total_tokens":120`, `"total_tokens":120,"total_tokens":120`, 1)
		},
		"partial_json":   func(s string) string { return s[:len(s)-1] },
		"success_status": func(s string) string { return strings.Replace(s, `"status":"incomplete"`, `"status":"completed"`, 1) },
		"in_progress":    func(s string) string { return strings.Replace(s, `"status":"incomplete"`, `"status":"in_progress"`, 1) },
		"oversize":       func(s string) string { return s + strings.Repeat(" ", dto.TeamContextByteBudget) },
	} {
		t.Run(name, func(t *testing.T) {
			o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{ID: "attempt"}, wireProtocol: "responses", wireDigest: "wire"}
			require.Nil(t, o.ObserveProviderFailure([]byte(change(plannerFailureBody)), false))
			require.Nil(t, o.providerFailure)
		})
	}
	for _, protocol := range []string{"", "glm_chat", "unknown"} {
		o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{ID: "attempt"}, wireProtocol: protocol, wireDigest: "wire"}
		require.Nil(t, o.ObserveProviderFailure([]byte(plannerFailureBody), false))
	}
	o := &TeamPlannerRelay{Attempt: model.TeamPlannerAttempt{ID: "attempt"}, wireProtocol: "responses"}
	require.Nil(t, o.ObserveProviderFailure([]byte(plannerFailureBody), false))
}

type plannerFailureSettler struct {
	err   error
	calls int
}

func (s *plannerFailureSettler) Settle(int) error       { s.calls++; return s.err }
func (*plannerFailureSettler) Refund(*gin.Context)      {}
func (*plannerFailureSettler) NeedsRefund() bool        { return false }
func (*plannerFailureSettler) GetPreConsumedQuota() int { return 500 }
func (*plannerFailureSettler) Reserve(int) error        { return nil }

func TestTeamPlannerFailureReceiptRequiresActualSettlement(t *testing.T) {
	for _, mode := range []string{"settled", "settlement_error", "refund_only", "panic", "wire_drift"} {
		t.Run(mode, func(t *testing.T) {
			s, runs, owner, attempt := plannerFixture(t)
			ctx := context.Background()
			claimed, err := s.Claim(ctx, attempt)
			require.NoError(t, err)
			require.True(t, claimed)
			require.NoError(t, s.Reserve(ctx, *attempt, 500))
			o := &TeamPlannerRelay{Service: s, Attempt: *attempt, Owner: owner}
			require.NoError(t, o.BeginWireSend(ctx, "responses", []byte(attempt.RequestJSON)))
			require.NotNil(t, o.ObserveProviderFailure([]byte(plannerFailureBody), false))
			settler := &plannerFailureSettler{}
			if mode == "settlement_error" {
				settler.err = errors.New("test settlement unavailable")
			}
			info := &relaycommon.RelayInfo{Billing: settler}
			o.ObserveBilling(info)
			if mode == "refund_only" {
				o.recordBilling(0, nil)
			} else {
				err = info.Billing.Settle(120)
				if mode == "settlement_error" {
					require.Error(t, err)
					o.recordBilling(0, nil)
				} else {
					require.NoError(t, err)
				}
			}
			if mode == "wire_drift" {
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", attempt.ID).Update("wire_digest", "another-wire").Error)
			}
			err = o.FinishObserved(ctx, nil, false, mode == "panic")
			if mode == "wire_drift" {
				requireTeamContextError(t, err, "team_planner_completion_conflict")
				return
			}
			require.NoError(t, err)
			var step model.TeamModelStep
			require.NoError(t, s.DB.First(&step, "id = ?", attempt.ID).Error)
			require.NotNil(t, step.RelayDurationMS)
			assert.GreaterOrEqual(t, *step.RelayDurationMS, int64(0))
			run, err := runs.Read(ctx, owner, attempt.RunID)
			require.NoError(t, err)
			assert.Equal(t, "paused", run.State)
			assert.Equal(t, plannerFailureBody, string(step.ResponseJSON))
			digest, err := TeamJSONDigest([]byte(plannerFailureBody))
			require.NoError(t, err)
			assert.Equal(t, digest, step.ResponseDigest)
			if mode == "settled" {
				assert.Equal(t, "failed", step.State)
				require.NotNil(t, step.BillingConfirmed)
				assert.True(t, *step.BillingConfirmed)
				assert.Zero(t, step.ReservedQuota)
				assert.Zero(t, run.ReservedQuota)
				assert.EqualValues(t, 120, run.SettledQuota)
				require.NoError(t, o.FinishObserved(ctx, nil, false, false))
			} else {
				assert.Equal(t, "unknown", step.State)
				require.NotNil(t, step.BillingConfirmed)
				assert.False(t, *step.BillingConfirmed)
				assert.Positive(t, run.ReservedQuota)
			}
			require.Error(t, s.ProposeStored(ctx, owner, *attempt))
			_, _, err = s.PrepareRepair(ctx, owner, *attempt)
			require.Error(t, err)
			var event model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", run.ID, "planner.finished").First(&event).Error)
			var payload map[string]any
			require.NoError(t, common.Unmarshal([]byte(event.Payload), &payload))
			assert.Equal(t, TeamBytesDigest([]byte(plannerFailureBody)), payload["provider_response_sha256"])
		})
	}
}
