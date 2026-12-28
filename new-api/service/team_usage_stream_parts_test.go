package service

import (
	"context"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamUsageStreamPartsKeepMeasuredFieldsWithoutAddingSnapshots(t *testing.T) {
	o := &TeamPlannerRelay{}
	observe := func(raw string) dto.TeamUsageMeasurement {
		o.observeTeamUsageEnvelope([]byte(raw), "provider_usage_envelope")
		var got dto.TeamUsageMeasurement
		require.NoError(t, common.Unmarshal([]byte(*o.UsageDocument()), &got))
		return got
	}
	observe(`{"usage":{"input_tokens":100,"input_tokens_details":{"cached_tokens":60,"image_tokens":4}}}`)
	for _, raw := range []string{`{"usage":{}}`, `{"usage":{"input_tokens":null,"input_tokens_details":{}}}`, `{"usage":{"input_tokens":-1}}`, `{"id":"no usage"}`} {
		got := observe(raw)
		require.NotNil(t, got.Tokens.Input)
		assert.EqualValues(t, 100, *got.Tokens.Input)
		assert.EqualValues(t, 60, *got.Tokens.CacheRead)
		assert.True(t, teamUsageRawHasNonText(got.RawUsage))
	}
	got := observe(`{"usage":{"output_tokens":20,"input_tokens_details":{"cached_tokens":0}}}`)
	assert.EqualValues(t, 100, *got.Tokens.Input)
	assert.EqualValues(t, 20, *got.Tokens.Output)
	assert.Zero(t, *got.Tokens.CacheRead)
	assert.Nil(t, got.Tokens.CacheWrite)
	assert.True(t, teamUsageRawHasNonText(got.RawUsage))
	assert.Equal(t, TeamBytesDigest(got.RawUsage), got.RawUsageSHA256)
	got = observe(`{"usage":{"input_tokens":120,"output_tokens":21}}`)
	assert.EqualValues(t, 120, *got.Tokens.Input, "cumulative snapshots replace, never sum")
	assert.EqualValues(t, 21, *got.Tokens.Output)
	require.NoError(t, validateTeamUsageMeasurement(got))
	got = observe(`{"usage":{"prompt_tokens":125}}`)
	assert.EqualValues(t, 125, *got.Tokens.Input, "fresh alias must not be overwritten by an older alias")
	got = observe(`{"usage":{"input_tokens_details":{"cached_tokens":126}}}`)
	require.Error(t, validateTeamUsageMeasurement(got), "merge cannot hide an impossible subset")
}

func TestTeamUsageComparisonInvalidModelNamesStayRejected(t *testing.T) {
	for _, names := range [][]string{nil, {""}, {" duplicate"}, {"trailing "}, {"x\ny"}, {"x\x00y"}, {"x\x7fy"}, {strings.Repeat("x", 129)}, {"same/name", "same/name"}, {"a", "b", "c", "d", "e", "f"}, {string([]byte{0xff})}} {
		_, err := (TeamUsageService{}).Compare(context.Background(), 1, 1, TeamUsageFilter{}, names, nil)
		requireTeamContextError(t, err, "team_usage_models_invalid")
	}
}
