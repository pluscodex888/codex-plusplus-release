package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/stretchr/testify/require"
)

// These fixtures exercise persisted service transitions. Provider/model/tool
// responses are synthetic; no paid model, image processor or OS tool is run.
type leadArtDeliveryChain struct {
	s        TeamRunService
	contexts TeamContextService
	owner    TeamOwner
	runID    string
}

func newLeadArtDeliveryChain(t *testing.T) leadArtDeliveryChain {
	t.Helper()
	s, contexts, owner, _, receipt := teamRunFixture(t)
	var previous model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&previous, 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.UnmarshalJsonStr(previous.ConfigJSON, &config))
	config.TemplateKey, config.TemplateRevision, config.ExecutionConfigRevision = model.TeamTemplateHeavy, 2, 2
	for i := range config.Roles {
		if config.Roles[i].RoleKey == model.TeamRoleMainProgram {
			config.Roles[i].EffectiveModel = "gpt-6-sol"
		}
	}
	config.Roles = append(config.Roles,
		model.TeamExecutionRole{RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol", ReasoningEffort: "high", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleArt, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-image-2", ReasoningEffort: "high", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleBusinessArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh", ActivationMode: "on_assignment"},
		model.TeamExecutionRole{RoleKey: model.TeamRoleTechnicalArchitecture, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "gpt-6-astra", ReasoningEffort: "xhigh", ActivationMode: "on_assignment"})
	body, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, s.DB.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: 1, ExecutionConfigRevision: 2, TemplateRevision: 2, Digest: TeamBytesDigest(body), ConfigJSON: string(body)}).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Updates(map[string]any{"execution_config_revision": 2, "template_revision": 2, "template_key": model.TeamTemplateHeavy}).Error)
	base, err := contexts.Read(context.Background(), owner, receipt.SnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = base.ID, base.Digest, "chain-files"
	envelope.ClientTurnID = "chain-turn"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	for _, path := range []string{"platform.md", "references.md", "source.txt", "environment.md"} {
		text := "Synthetic test input for " + path
		envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: path, State: "loaded", Body: text, Digest: TeamBytesDigest([]byte(text))})
	}
	receipt, err = contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	run, err := s.Start(context.Background(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: "chain-turn", IdempotencyKey: "chain-start", Input: json.RawMessage(`"Design, generate, process and integrate the assigned image"`), MaxModelSteps: 32, MaxCostQuota: 10000})
	require.NoError(t, err)
	plan := teamArtAcceptancePlan(true)
	plan.Version, plan.Action, plan.Summary = 1, "create", "Independent staged visual delivery and review"
	plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
	plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + receipt.SnapshotID}
	for i := range plan.Tasks {
		task := &plan.Tasks[i]
		task.Goal, task.AcceptanceIDs, task.AcceptanceCriteria = task.TaskKey, []string{"accept1"}, []string{"The assigned output is independently checked"}
		task.MaxModelSteps, task.AllowedTools = 2, []string{"exec"}
		task.ActivityKind = "implementation"
		switch task.RoleKey {
		case model.TeamRoleLeadArt:
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + receipt.SnapshotID}, {Key: "platform_constraints", Ref: "file:platform.md"}}
			if task.TaskKey == "slices" {
				task.ActivityKind = "verification"
				task.InputBindings = append(task.InputBindings, dto.TeamPlannedInputBinding{Key: "visual_specification", Ref: "task:spec"}, dto.TeamPlannedInputBinding{Key: "candidate_assets", Ref: "task:image"})
			}
		case model.TeamRoleArt:
			task.AllowedTools = nil
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "asset_specification", Ref: "task:spec"}, {Key: "reference_assets", Ref: "file:references.md"}}
		case model.TeamRoleMainProgram:
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "accepted_design", Ref: "task:slices"}, {Key: "source_code", Ref: "file:source.txt"}}
		case model.TeamRoleRegressionTesting:
			task.ActivityKind = "verification"
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "requirements", Ref: "context:" + receipt.SnapshotID}, {Key: "candidate_artifacts", Ref: "task:" + task.Dependencies[0]}, {Key: "self_test_results", Ref: "task:" + task.Dependencies[0]}, {Key: "verification_environment", Ref: "file:environment.md"}}
		case model.TeamRoleAssistant:
			task.MaxModelSteps = 4
			task.InputBindings = []dto.TeamPlannedInputBinding{{Key: "project_state", Ref: "context:" + receipt.SnapshotID}}
			task.ActivityKind = "handoff"
		}
		task.InputRefs = nil
		for _, input := range task.InputBindings {
			if !teamStringContains(task.InputRefs, input.Ref) {
				task.InputRefs = append(task.InputRefs, input.Ref)
			}
		}
	}
	require.NoError(t, ValidateTeamPlanClosure(plan))
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	return leadArtDeliveryChain{s, contexts, owner, run.RunID}
}

func (f leadArtDeliveryChain) task(t *testing.T, key string) model.TeamTask {
	t.Helper()
	var task model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.runID, key).First(&task).Error)
	return task
}

func (f leadArtDeliveryChain) grant(t *testing.T, key string) (*TeamRoleBundle, *dto.TeamExecutionGrant) {
	t.Helper()
	task := f.task(t, key)
	bundle, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.runID, task.ID, "synthetic-chain-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	require.True(t, bundle.Ready, key)
	grant, err := f.s.IssueGrant(context.Background(), f.owner, f.runID, task.ID, "client1")
	require.NoError(t, err)
	return bundle, grant
}

func (f leadArtDeliveryChain) commit(t *testing.T, candidate *model.TeamHandoffCandidate, items []json.RawMessage) {
	t.Helper()
	base, err := f.contexts.Read(context.Background(), f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = base.ID, base.Digest, "chain-commit-"+candidate.ID
	envelope.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: base.ID, Items: items}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, f.s.AcceptHandoff(context.Background(), f.owner, f.runID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
}

func (f leadArtDeliveryChain) report(t *testing.T, bundle *TeamRoleBundle, grant *dto.TeamExecutionGrant, op *model.TeamToolOperation) {
	t.Helper()
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Synthetic tool evidence for the assigned delivery", NextRecipient: bundle.Responsibility.AcceptanceOwner, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, TestResults: []dto.TeamRoleTestResult{{AcceptanceID: "accept1", Status: "pass", EvidenceRef: "operation:" + op.ID}}}
	raw, err := common.Marshal(result)
	require.NoError(t, err)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "report-"+grant.TaskID, raw)
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.runID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	// Include every completed text terminal for this role, including its review
	// decision. Images have their separately authenticated history projection.
	var steps []model.TeamModelStep
	require.NoError(t, f.s.DB.Where("task_id = ? AND state = ?", grant.TaskID, "completed").Order("sequence").Find(&steps).Error)
	items := []json.RawMessage{}
	for _, row := range steps {
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal([]byte(row.ResponseJSON), &response))
		items = append(items, response.Output...)
	}
	f.commit(t, candidate, items)
}

func (f leadArtDeliveryChain) review(t *testing.T, sourceKey string) *model.TeamToolOperation {
	t.Helper()
	bundle, grant := f.grant(t, "review-"+sourceKey)
	require.Len(t, bundle.ReviewTargets, 1)
	op := teamRecordedTestOperation(t, f.s, f.owner, grant, "independent-"+sourceKey)
	reviewTeamRoleFixture(t, f.s, f.owner, grant, f.task(t, sourceKey).ID, op.ID, "accept-"+sourceKey)
	f.report(t, bundle, grant, op)
	return op
}

func prepareLeadArtImageDelivery(t *testing.T) (leadArtDeliveryChain, []*model.TeamToolOperation, model.TeamImageArtifact, dto.TeamImageRoleResultView) {
	t.Helper()
	ctx := context.Background()
	f := newLeadArtDeliveryChain(t)
	spec, specGrant := f.grant(t, "spec")
	require.Equal(t, model.TeamLeadArtContractVersion, spec.Contract.ContractVersion)
	require.Equal(t, "gpt-5.6-sol", specGrant.Model)
	require.Equal(t, "assigned_grant_only", spec.Contract.ToolPolicy)
	f.report(t, spec, specGrant, teamRecordedTestOperation(t, f.s, f.owner, specGrant, "spec-self-check"))
	_, err := f.s.IssueGrant(ctx, f.owner, f.runID, f.task(t, "image").ID, "client1")
	requireTeamContextError(t, err, "team_task_not_ready")
	reviewOps := []*model.TeamToolOperation{f.review(t, "spec")}
	imageBundle, imageGrant := f.grant(t, "image")
	require.Equal(t, model.TeamRoleContractVersion, imageBundle.Contract.ContractVersion)
	require.Equal(t, "image_protocol_only", imageBundle.Contract.ToolPolicy)
	require.Empty(t, imageBundle.AllowedTools)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: f.runID, TaskID: imageGrant.TaskID, GrantID: imageGrant.GrantID, GrantToken: imageGrant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "chain-image", BundleDigest: imageGrant.BundleDigest}
	auth, err := f.s.AuthorizeRoleRelay(ctx, f.owner, meta, []byte(`{"model":"gpt-image-2","prompt":"Synthetic blue icon","n":1}`))
	require.NoError(t, err)
	var request dto.ImageRequest
	require.NoError(t, common.Unmarshal(auth.Request, &request))
	observer := &TeamRoleRelay{Service: f.s, Authorization: auth}
	_, err = observer.Reserve(ctx, &relaycommon.RelayInfo{UserId: f.owner.UserID, AnswerUserID: f.owner.AnswerUserID, OriginModelName: auth.Task.Model, ReasoningEffort: auth.Task.ReasoningEffort, Request: &request, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(ctx, "images", auth.Request))
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jqf8AAAAASUVORK5CYII="
	bytes, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	observer.ObserveImageResponse([]byte(`{"data":[{"b64_json":"` + png + `"}]}`))
	observer.Billing.recordBilling(10, nil)
	require.NoError(t, observer.Finish(ctx))
	var image model.TeamImageArtifact
	require.NoError(t, f.s.DB.Where("step_id = ?", observer.Step.ID).First(&image).Error)
	_, views, err := f.s.ImageDeliveryProjection(ctx, f.owner, f.runID)
	require.NoError(t, err)
	require.Empty(t, views, "an unacknowledged image is not a local delivery")
	for _, key := range []string{"review-image", "slices"} {
		_, err = f.s.IssueGrant(ctx, f.owner, f.runID, f.task(t, key).ID, "client1")
		requireTeamContextError(t, err, "team_task_not_ready")
	}
	_, err = f.s.AcknowledgeImageArtifact(ctx, f.owner, f.runID, TeamImageArtifactACK{ArtifactID: image.ID, GrantID: imageGrant.GrantID, GrantToken: imageGrant.Token, ClientInstanceID: "client1", LocalCommitID: "chain-local-image", LocalPath: "assets/icon.png", SHA256: TeamBytesDigest(bytes), Size: int64(len(bytes)), MimeType: "image/png"})
	require.NoError(t, err)
	_, views, err = f.s.ImageDeliveryProjection(ctx, f.owner, f.runID)
	require.NoError(t, err)
	require.Len(t, views, 1)
	raw, err := common.Marshal(views[0].Result)
	require.NoError(t, err)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.runID, TeamRoleSubmitRequest{GrantID: imageGrant.GrantID, GrantToken: imageGrant.Token, ClientInstanceID: "client1", ModelStepID: observer.Step.ID, Result: raw})
	require.NoError(t, err)
	f.commit(t, candidate, []json.RawMessage{views[0].HistoryItem})
	_, err = f.s.IssueGrant(ctx, f.owner, f.runID, f.task(t, "slices").ID, "client1")
	requireTeamContextError(t, err, "team_task_not_ready")
	reviewOps = append(reviewOps, f.review(t, "image"))
	return f, reviewOps, image, views[0]
}

func TestTeamLeadArtStagedImageDeliveryChain(t *testing.T) {
	ctx := context.Background()
	f, reviewOps, image, view := prepareLeadArtImageDelivery(t)
	slices, slicesGrant := f.grant(t, "slices")
	require.Equal(t, model.TeamLeadArtContractVersion, slices.Contract.ContractVersion)
	var assets TeamRoleInput
	var imageHistory TeamRoleInput
	for _, input := range slices.Inputs {
		if input.Key == "candidate_assets" {
			assets = input
		}
		if input.Key == "image_delivery_image" {
			imageHistory = input
		}
	}
	require.Equal(t, "loaded", assets.State)
	require.Contains(t, assets.Body, "image-artifact:"+image.ID)
	raw, err := common.Marshal(view.Result)
	require.NoError(t, err)
	require.JSONEq(t, string(raw), assets.Body, "the original RoleResult remains an independent input")
	require.Equal(t, "loaded", imageHistory.State)
	require.JSONEq(t, string(view.HistoryItem), imageHistory.Body)
	require.Contains(t, imageHistory.Body, "assets/icon.png", "the processing role needs the authenticated local asset manifest, not just an opaque artifact ID")
	require.NotContains(t, imageHistory.Body, "b64_json")
	require.NotContains(t, imageHistory.Body, "source_url")
	for _, foreign := range []TeamOwner{{UserID: f.owner.UserID + 1, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "foreign-answer"}} {
		_, err = f.s.IssueGrant(ctx, foreign, f.runID, slicesGrant.TaskID, "client1")
		requireTeamContextError(t, err, "team_run_not_found")
	}
	f.report(t, slices, slicesGrant, teamRecordedTestOperation(t, f.s, f.owner, slicesGrant, "synthetic-slice-check"))
	reviewOps = append(reviewOps, f.review(t, "slices"))
	code, codeGrant := f.grant(t, "code")
	require.Equal(t, "gpt-6-sol", codeGrant.Model)
	f.report(t, code, codeGrant, teamRecordedTestOperation(t, f.s, f.owner, codeGrant, "synthetic-integration-check"))
	reviewOps = append(reviewOps, f.review(t, "code"))
	_, finalGrant := f.grant(t, "final")
	var finalStep *model.TeamModelStep
	for i, key := range []string{"spec", "image", "slices", "code"} {
		finalStep = reviewTeamRoleFixture(t, f.s, f.owner, finalGrant, f.task(t, "review-"+key).ID, reviewOps[i].ID, "final-"+key)
	}
	completion, err := f.s.ProposeProjectCompletion(ctx, f.owner, f.runID, finalGrant.TaskID, finalStep.ID)
	require.NoError(t, err)
	var finalSteps []model.TeamModelStep
	require.NoError(t, f.s.DB.Where("task_id = ? AND state = ?", finalGrant.TaskID, "completed").Order("sequence").Find(&finalSteps).Error)
	items := []json.RawMessage{}
	for _, row := range finalSteps {
		var response struct {
			Output []json.RawMessage `json:"output"`
		}
		require.NoError(t, common.Unmarshal([]byte(row.ResponseJSON), &response))
		items = append(items, response.Output...)
	}
	f.commit(t, completion, items)
	run, err := f.s.Read(ctx, f.owner, f.runID)
	require.NoError(t, err)
	require.Equal(t, "completed", run.State)
}

func TestTeamImageDependencyManifestRejectsChangedAuthority(t *testing.T) {
	for _, change := range []struct {
		name, column string
		value        any
	}{
		{"owner", "owner_key", "foreign-owner"},
		{"run", "run_id", "foreign-run"},
		{"grant", "grant_id", "foreign-grant"},
		{"digest", "local_sha256", TeamBytesDigest([]byte("different"))},
		{"path", "local_path", "assets/changed.png"},
		{"unacknowledged", "state", "terminal_pending"},
	} {
		t.Run(change.name, func(t *testing.T) {
			f, _, image, _ := prepareLeadArtImageDelivery(t)
			require.NoError(t, f.s.DB.Model(&model.TeamImageArtifact{}).Where("id = ?", image.ID).Update(change.column, change.value).Error)
			task := f.task(t, "slices")
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.runID, task.ID, "synthetic-chain-quote", time.Now().Unix()+600)
			require.Error(t, err, "changed delivery authority cannot become a downstream input")
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("task_id = ?", task.ID).Count(&count).Error)
			require.Zero(t, count)
			_, err = f.s.IssueGrant(context.Background(), f.owner, f.runID, task.ID, "client1")
			require.Error(t, err)
		})
	}
	t.Run("missing-committed-history", func(t *testing.T) {
		f, _, _, _ := prepareLeadArtImageDelivery(t)
		run, err := f.s.Read(context.Background(), f.owner, f.runID)
		require.NoError(t, err)
		base, err := f.contexts.Read(context.Background(), f.owner, run.InputSnapshotID)
		require.NoError(t, err)
		var envelope dto.TeamContextEnvelope
		require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
		envelope.History.Items = nil
		_, err = f.s.prepareImageDeliveryInput(context.Background(), *run, f.task(t, "image"), envelope)
		requireTeamContextError(t, err, "team_history_incomplete")
	})
	t.Run("foreign-user-bundle", func(t *testing.T) {
		f, _, _, _ := prepareLeadArtImageDelivery(t)
		for _, owner := range []TeamOwner{{UserID: f.owner.UserID + 1, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: "foreign-answer"}} {
			_, err := f.s.PrepareRoleBundleFromPlan(context.Background(), owner, f.runID, f.task(t, "slices").ID, "synthetic-chain-quote", time.Now().Unix()+600)
			requireTeamContextError(t, err, "team_run_not_found")
		}
	})
}
