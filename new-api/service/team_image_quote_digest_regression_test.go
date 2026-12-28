package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func imageQuoteDigestGrantFixture(t *testing.T, options ...dispatchGrantReplayOptions) (TeamRunService, TeamOwner, TeamRoleRelayMetadata) {
	t.Helper()
	var configure []func(*dto.TeamContextEnvelope)
	deadline := time.Now().Unix() + 600
	if len(options) > 0 {
		if options[0].Context != nil {
			configure = append(configure, options[0].Context)
		}
		if options[0].Deadline > 0 {
			deadline = options[0].Deadline
		}
	}
	s, _, owner, _, receipt := teamRunFixture(t, configure...)
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, "id = ?", 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleArt, DefaultName: "美术", EffectiveModel: "gpt-image-1.5", ReasoningEffort: "high", ActivationMode: "on_assignment", ContractVersion: model.TeamRoleContractVersion})
	config.ExecutionConfigRevision = 2
	rawConfig, err := common.Marshal(config)
	require.NoError(t, err)
	snapshot.ID, snapshot.ExecutionConfigRevision = 2, 2
	snapshot.ConfigJSON, snapshot.Digest = string(rawConfig), TeamBytesDigest(rawConfig)
	require.NoError(t, s.DB.Create(&snapshot).Error) // Create a new immutable fixture revision before the run starts.
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", accepted.RunID).Update("state", "running").Error)
	run, err := s.Read(context.Background(), owner, accepted.RunID)
	require.NoError(t, err)
	spec, err := common.Marshal(dto.TeamPlannedTask{TaskKey: "image", RoleKey: model.TeamRoleArt, Goal: "Generate the assigned asset", ActivityKind: "implementation", AcceptanceCriteria: []string{"correct dimensions and count"}, MaxModelSteps: 2})
	require.NoError(t, err)
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "image", PlanVersion: run.Version, RoleKey: model.TeamRoleArt, Model: "gpt-image-1.5", ReasoningEffort: "high", Specification: model.TeamDocument(spec), State: "ready", Version: 1, WorkerEpoch: run.WorkerEpoch, MaxModelSteps: 2}
	require.NoError(t, s.DB.Create(&task).Error)
	inputs := []TeamRoleInput{}
	for _, key := range []string{"asset_specification", "reference_assets"} {
		body := "fixture supplied " + key
		inputs = append(inputs, TeamRoleInput{Key: key, State: "loaded", Source: "fixture:" + key, Version: "v1", Body: body, Digest: TeamBytesDigest([]byte(body))})
	}
	bundle, err := s.FreezeRoleBundle(context.Background(), owner, TeamRoleBundleInput{Run: *run, Task: task, ActivityKind: "implementation", AcceptanceIDs: []string{"asset-count-size"}, Inputs: inputs, NextAction: "generate_asset", QuoteRef: "fixture-image-price", Deadline: deadline})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	grant, err := s.IssueGrant(context.Background(), owner, run.ID, task.ID, "client1")
	require.NoError(t, err)
	return s, owner, TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: run.ID, TaskID: task.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "image-digest-step", BundleDigest: grant.BundleDigest}
}

func TestTeamImageQuoteDigestActualAuthorizationAndReservation(t *testing.T) {
	s, owner, meta := imageQuoteDigestGrantFixture(t)
	raw := []byte(`{"model":"gpt-image-1.5","prompt":"Generate two blue icons","n":2,"size":"1024x1024","quality":"standard"}`)
	auth, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, raw)
	require.NoError(t, err, "a valid image request must pass authenticated role authorization")
	var image dto.ImageRequest
	require.NoError(t, common.Unmarshal(auth.Request, &image))
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: auth.Task.Model, ReasoningEffort: auth.Task.ReasoningEffort, Request: &image, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	observer := &TeamRoleRelay{Service: s, Authorization: auth}
	quota, err := observer.Reserve(context.Background(), info)
	require.NoError(t, err)
	assert.Equal(t, 1000, quota, "two images are priced exactly once")
	assert.NotEmpty(t, observer.Step.ID)
	assert.NotContains(t, string(auth.Request), "instructions")
	assert.NotContains(t, string(auth.Request), "reasoning")
	assert.NotContains(t, string(auth.Request), meta.GrantToken)
	require.NoError(t, observer.ValidateOutbound(auth.Request))
	require.NoError(t, observer.BeginWireSend(context.Background(), "images", auth.Request))
	terminal := []byte(`{"data":[{"b64_json":"aW1hZ2UtYnl0ZXM="},{"b64_json":"c2Vjb25kLWltYWdl"}]}`)
	observer.ObserveImageResponse(terminal)
	observer.Billing.recordBilling(quota, nil)
	require.NoError(t, observer.Finish(context.Background()))
	require.NoError(t, observer.Finish(context.Background()), "same terminal remains idempotent")
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", observer.Step.ID).Error)
	assert.Equal(t, "completed", step.State)
	providerDigest, err := TeamJSONDigest(terminal)
	require.NoError(t, err)
	storedDigest, err := TeamJSONDigest([]byte(step.ResponseJSON))
	require.NoError(t, err)
	assert.Equal(t, providerDigest, step.ResponseDigest)
	assert.Equal(t, storedDigest, step.StoredResponseDigest)
	assert.NotEqual(t, step.ResponseDigest, step.StoredResponseDigest)
	assert.NotContains(t, string(step.ResponseJSON), "aW1hZ2UtYnl0ZXM=")
	var artifacts []model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", step.ID).Order("ordinal").Find(&artifacts).Error)
	require.Len(t, artifacts, 2)
	for _, artifact := range artifacts {
		assert.Equal(t, providerDigest, artifact.ResponseDigest)
		assert.Equal(t, "terminal_pending", artifact.State)
	}
}

func TestTeamImageQuoteDigestDefaultsAndFieldIsolation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		change   func(*dto.ImageRequest)
		conflict bool
	}{
		{"same_defaults", func(*dto.ImageRequest) {}, false},
		{"explicit_one_standard", func(i *dto.ImageRequest) { n := uint(1); i.N = &n; i.Quality = "standard" }, false},
		{"normalized_strings", func(i *dto.ImageRequest) { i.Size = " 1024x1024 "; i.Quality = " standard " }, false},
		{"count", func(i *dto.ImageRequest) { n := uint(2); i.N = &n }, true},
		{"zero_count", func(i *dto.ImageRequest) { n := uint(0); i.N = &n }, true},
		{"oversize_count", func(i *dto.ImageRequest) { n := uint(dto.MaxImageN + 1); i.N = &n }, true},
		{"dimensions", func(i *dto.ImageRequest) { i.Size = "1536x1024" }, true},
		{"quality", func(i *dto.ImageRequest) { i.Quality = "high" }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, owner, meta := imageQuoteDigestGrantFixture(t)
			auth, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"Blue icon","size":"1024x1024"}`))
			require.NoError(t, err)
			image := &dto.ImageRequest{Model: auth.Task.Model, Prompt: "Blue icon", Size: "1024x1024"}
			tc.change(image)
			info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: auth.Task.Model, ReasoningEffort: auth.Task.ReasoningEffort, Request: image, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
			observer := &TeamRoleRelay{Service: s, Authorization: auth}
			quota, err := observer.Reserve(context.Background(), info)
			if tc.conflict {
				requireTeamContextError(t, err, "team_image_quote_conflict")
				var count int64
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", meta.RunID).Count(&count).Error)
				assert.Zero(t, count, "a price mismatch must not reserve a model step")
			} else {
				require.NoError(t, err)
				assert.Equal(t, 500, quota)
			}
		})
	}
}

func TestTeamImageQuoteDigestOutboundConversionCannotChangeFrozenWork(t *testing.T) {
	s, owner, meta := imageQuoteDigestGrantFixture(t)
	a, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"Blue icon","n":1,"size":"1024x1024","quality":"standard"}`))
	require.NoError(t, err)
	o := &TeamRoleRelay{Service: s, Authorization: a}
	require.NoError(t, o.ValidateOutbound(a.Request))
	for _, tc := range []struct {
		key   string
		value any
	}{{"n", 2}, {"n", 0}, {"size", "1536x1024"}, {"quality", "high"}, {"stream", true}, {"prompt", "A different task"}, {"model", "another-model"}} {
		t.Run(tc.key+"_"+string(mustTeamImageQuoteTestJSON(t, tc.value)), func(t *testing.T) {
			var body map[string]any
			require.NoError(t, common.Unmarshal(a.Request, &body))
			body[tc.key] = tc.value
			raw, err := common.Marshal(body)
			require.NoError(t, err)
			require.Error(t, o.ValidateOutbound(raw))
		})
	}
}

func mustTeamImageQuoteTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func TestTeamImageQuoteDigestTupleSeparatesEmbeddedDelimiters(t *testing.T) {
	left, err := teamImageQuoteDigest(1, "size\x00quality", "tail")
	require.NoError(t, err)
	right, err := teamImageQuoteDigest(1, "size", "quality\x00tail")
	require.NoError(t, err)
	assert.NotEqual(t, left, right, "NUL-delimited fields would collide but structured fields must remain distinct")
	_, err = TeamJSONDigest([]byte("1\x00size\x00standard"))
	require.Error(t, err, "strict JSON hashing must not be weakened to make binary tuples pass")
}

func TestTeamImageQuoteDigestAuthorizationStillBindsOwnerAndModel(t *testing.T) {
	s, owner, meta := imageQuoteDigestGrantFixture(t)
	raw := []byte(`{"model":"gpt-image-1.5","prompt":"Blue icon"}`)
	for _, foreign := range []TeamOwner{{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, {UserID: owner.UserID, AnswerUserID: "foreign-answer"}} {
		_, err := s.AuthorizeRoleRelay(context.Background(), foreign, meta, raw)
		require.Error(t, err)
	}
	changed := meta
	changed.ClientInstanceID = "foreign-client"
	_, err := s.AuthorizeRoleRelay(context.Background(), owner, changed, raw)
	require.Error(t, err)
	_, err = s.AuthorizeRoleRelay(context.Background(), owner, meta, []byte(`{"model":"other-image","prompt":"Blue icon"}`))
	requireTeamContextError(t, err, "team_model_mismatch")
	_, err = s.AuthorizeRoleRelay(context.Background(), owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"Blue icon","n":0}`))
	requireTeamContextError(t, err, "team_step_invalid")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Count(&count).Error)
	assert.Zero(t, count)
}

func TestTeamImageQuoteDigestLeavesOrdinaryResponseDigestContract(t *testing.T) {
	assert.Nil(t, TeamModelRelayFromContext(context.Background()))
	observer, info := roleRelayFixture(t)
	quota, err := observer.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(context.Background(), "responses", observer.Authorization.Request))
	observer.Billing.recordBilling(quota, nil)
	terminal := []byte(`{"status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":0,"total_tokens":1}}`)
	observer.ObserveResponse(terminal)
	require.NoError(t, observer.Finish(context.Background()))
	var step model.TeamModelStep
	require.NoError(t, observer.Service.DB.First(&step, "id = ?", observer.Step.ID).Error)
	digest, err := TeamJSONDigest([]byte(step.ResponseJSON))
	require.NoError(t, err)
	assert.Equal(t, digest, step.ResponseDigest)
	assert.Empty(t, step.StoredResponseDigest, "ordinary Responses still use their existing complete-body digest")
}

func TestTeamImageQuoteDigestPartialTerminalCannotCommitMetadata(t *testing.T) {
	s, owner, meta := imageQuoteDigestGrantFixture(t)
	auth, err := s.AuthorizeRoleRelay(context.Background(), owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"Blue icon"}`))
	require.NoError(t, err)
	image := &dto.ImageRequest{Model: auth.Task.Model, Prompt: "Blue icon"}
	info := &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: auth.Task.Model, ReasoningEffort: auth.Task.ReasoningEffort, Request: image, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}}
	observer := &TeamRoleRelay{Service: s, Authorization: auth}
	_, err = observer.Reserve(context.Background(), info)
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(context.Background(), "images", auth.Request))
	observer.ObserveImageResponse([]byte(`{"type":"image_generation.partial_image","partial_image_b64":"aW1hZ2UtYnl0ZXM="}`))
	observer.Billing.recordBilling(0, nil)
	require.NoError(t, observer.Finish(context.Background()))
	var step model.TeamModelStep
	require.NoError(t, s.DB.First(&step, "id = ?", observer.Step.ID).Error)
	assert.Equal(t, "unknown", step.State)
	assert.Empty(t, step.ResponseJSON)
	assert.Empty(t, step.ResponseDigest)
	assert.Empty(t, step.StoredResponseDigest)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamImageArtifact{}).Where("step_id = ?", step.ID).Count(&count).Error)
	assert.Zero(t, count)
}
