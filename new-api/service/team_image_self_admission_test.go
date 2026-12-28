package service

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamImageSelfAdmissionFreezesOriginalClaimBeforeCollectingAgain(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	ctx := context.Background()
	assert.Equal(t, f.request, []byte(*f.op.RequestJSON))
	assert.NotEqual(t, string(*f.op.RequestJSON), string(*f.op.VerificationBindingJSON))
	assert.Equal(t, TeamBytesDigest([]byte(*f.op.VerificationBindingJSON)), f.op.VerificationBindingDigest)
	assert.Equal(t, f.bundle.Digest, f.binding.BundleDigest)
	assert.Equal(t, f.sourceCrop.ID, f.binding.Artifacts[0].Producer.OperationID)
	var unchanged model.TeamRoleBundleRecord
	require.NoError(t, f.s.DB.Where("task_id = ?", f.task.ID).First(&unchanged).Error)
	assert.Equal(t, f.bundle.Digest, unchanged.Digest, "admission never rewrites the granted bundle")
	// A second completed crop claims the same path. Replaying the original key
	// must not collect this newer result or choose whichever is more convenient.
	copy := *f.sourceCrop
	copy.ID, copy.OperationKey = common.GetUUID(), TeamBytesDigest([]byte("second-crop"))
	require.NoError(t, f.s.DB.Create(&copy).Error)
	replay, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	require.NoError(t, err)
	assert.Equal(t, f.op.ID, replay.ID)
	assert.Equal(t, f.op.VerificationBindingJSON, replay.VerificationBindingJSON)
	assert.Equal(t, f.op.VerificationBindingDigest, replay.VerificationBindingDigest)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("new-ambiguous-claim")), teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_image_self_assets_not_ready")
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("task_id = ? AND tool_name = ?", f.task.ID, teamImageVerificationTool).Count(&count).Error)
	assert.EqualValues(t, 1, count, "failed collection cannot create a partial binding")
}

func TestTeamImageSelfAdmissionHistoricalRecoveryCannotCreateOrCrossIdentity(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	ctx := context.Background()
	require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Updates(map[string]any{"state": "revoked", "expires_at": time.Now().Unix() - 1}).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "completed", "version": f.run.Version + 1, "worker_epoch": f.run.WorkerEpoch + 1}).Error)
	// Even malformed later source storage is irrelevant to exact claim recovery.
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("result_digest", strings.Repeat("a", 64)).Error)
	replay, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	require.NoError(t, err)
	assert.Equal(t, f.op.VerificationBindingJSON, replay.VerificationBindingJSON)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("expired-new-key")), teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_grant_denied")
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, "wrong-token", "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_grant_denied")
	_, err = f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "another-client", f.op.OperationKey, teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_grant_denied")
	other := f.owner
	other.AnswerUserID += "-other"
	_, err = f.s.AdmitToolOperation(ctx, other, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	require.Error(t, err)
	other = f.owner
	other.UserID++
	_, err = f.s.AdmitToolOperation(ctx, other, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	require.Error(t, err)
}

func TestTeamImageSelfAdmissionRejectsIncompleteOrUnrelatedSources(t *testing.T) {
	for _, change := range []string{"missing_crop", "result_digest", "facts_digest", "source_grant_version", "source_grant_epoch", "same_run_other_task", "expired_new", "non_digest_key"} {
		t.Run(change, func(t *testing.T) {
			f := prepareTeamImageSelfResultFixture(t)
			key := TeamBytesDigest([]byte("self-admission-negative"))
			switch change {
			case "missing_crop":
				require.NoError(t, f.s.DB.Delete(&model.TeamToolOperation{}, "id = ?", f.sourceCrop.ID).Error)
			case "result_digest":
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("result_digest", strings.Repeat("a", 64)).Error)
			case "facts_digest":
				var body map[string]any
				require.NoError(t, common.Unmarshal([]byte(f.sourceCrop.ResultJSON), &body))
				body["facts"].(map[string]any)["output"].(map[string]any)["sha256"] = strings.Repeat("b", 64)
				raw := mustImageEvidenceJSON(t, body)
				digest, err := TeamJSONDigest(raw)
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Updates(map[string]any{"result_json": string(raw), "result_digest": digest}).Error)
			case "source_grant_version", "source_grant_epoch":
				// Corrupt a separate historical producer grant, preserving the
				// consumer's real active grant so the provenance check is reached.
				var grant model.TeamGrant
				require.NoError(t, f.s.DB.First(&grant, "id = ?", f.grant.GrantID).Error)
				grant.ID, grant.TokenHash = common.GetUUID(), TeamBytesDigest([]byte("unrelated-producer-token"))
				if change == "source_grant_version" {
					grant.RunVersion++
				} else {
					grant.WorkerEpoch++
				}
				require.NoError(t, f.s.DB.Create(&grant).Error)
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("grant_id", grant.ID).Error)
			case "same_run_other_task":
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("task_id", common.GetUUID()).Error)
			case "expired_new":
				require.NoError(t, f.s.DB.Model(&model.TeamGrant{}).Where("id = ?", f.grant.GrantID).Update("expires_at", time.Now().Unix()-1).Error)
			case "non_digest_key":
				key = "legacy-readable-key"
			}
			_, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", key, teamImageVerificationTool, f.request)
			require.Error(t, err)
			var count int64
			require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND tool_name = ?", f.run.ID, teamImageVerificationTool).Count(&count).Error)
			assert.Zero(t, count, "failure is atomic and cannot leave an admitted self row")
		})
	}
}

func TestTeamImageSelfAdmissionBlocksOwnUnknownWritesButNotOtherTasks(t *testing.T) {
	for _, kind := range []string{"own_exec", "own_crop", "other_task", "own_inspect", "own_read"} {
		t.Run(kind, func(t *testing.T) {
			f := prepareTeamImageSelfResultFixture(t)
			pending := model.TeamToolOperation{ID: common.GetUUID(), RunID: f.run.ID, TaskID: f.task.ID, GrantID: f.grant.GrantID, OperationKey: TeamBytesDigest([]byte("pending")), ToolName: "exec", State: "unknown"}
			switch kind {
			case "own_crop":
				pending.ToolName = "crop_image"
			case "other_task":
				pending.TaskID = common.GetUUID()
			case "own_inspect":
				pending.ToolName = "inspect_image"
			case "own_read":
				pending.ToolName = "read_file"
			}
			require.NoError(t, f.s.DB.Create(&pending).Error)
			_, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("next")), teamImageVerificationTool, f.request)
			if kind == "own_exec" || kind == "own_crop" {
				requireTeamContextError(t, err, "team_image_self_reconcile_required")
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestTeamImageSelfAdmissionUnknownMeasurementRequiresOriginalClaim(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.op.ID).Update("state", "unknown").Error)
	replay, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
	require.NoError(t, err)
	assert.Equal(t, "unknown", replay.State)
	assert.Equal(t, f.op.VerificationBindingJSON, replay.VerificationBindingJSON)
	_, err = f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("cannot-hide-unknown")), teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_image_self_reconcile_required")
}

func TestTeamImageSelfAdmissionOwnCropCannotCrossGrant(t *testing.T) {
	f := newTeamImageSelfResultFixture(t)
	var oldGrant model.TeamGrant
	require.NoError(t, f.s.DB.First(&oldGrant, "id = ?", f.grant.GrantID).Error)
	oldGrant.ID, oldGrant.TokenHash, oldGrant.State = common.GetUUID(), TeamBytesDigest([]byte("other-grant-same-version-and-epoch")), "revoked"
	require.NoError(t, f.s.DB.Create(&oldGrant).Error)
	require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceCrop.ID).Update("grant_id", oldGrant.ID).Error)
	_, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", TeamBytesDigest([]byte("same-task-other-grant")), teamImageVerificationTool, f.request)
	requireTeamContextError(t, err, "team_image_self_assets_not_ready")
	// Even a internally consistent producer tuple cannot turn an older grant
	// into this claim's own producer when terminal facts are reported.
	otherBinding := *f.binding
	otherBinding.Artifacts = append([]teamImageSelfArtifact(nil), f.binding.Artifacts...)
	otherBinding.Artifacts[0].Producer.GrantID = oldGrant.ID
	requireTeamContextError(t, validateTeamImageSelfBindingSources(f.s.DB, f.run, f.task, *f.bundle, otherBinding), "team_image_self_assets_not_ready")
}

func TestTeamImageSelfAdmissionMissingAssetsOwnGapAndRecover(t *testing.T) {
	for _, assignedRepair := range []bool{false, true} {
		name := "technical-gap"
		if assignedRepair {
			name = "independent-repair-remains-owned"
		}
		t.Run(name, func(t *testing.T) {
			f := newTeamImageSelfResultFixture(t)
			ctx := context.Background()
			require.NoError(t, f.s.DB.Delete(&model.TeamToolOperation{}, "id IN ?", []string{f.op.ID, f.sourceCrop.ID}).Error)
			for _, wrong := range []string{"token", "client", "user", "answer-user"} {
				owner, token, client := f.owner, f.grant.Token, "client1"
				switch wrong {
				case "token":
					token = "wrong"
				case "client":
					client = "wrong"
				case "user":
					owner.UserID++
				case "answer-user":
					owner.AnswerUserID += "-other"
				}
				_, err := f.s.AdmitToolOperation(ctx, owner, f.grant.GrantID, token, client, f.op.OperationKey, teamImageVerificationTool, f.request)
				require.Error(t, err)
			}
			var gaps int64
			require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("task_id = ? AND kind = ?", f.task.ID, "asset_self_check").Count(&gaps).Error)
			require.Zero(t, gaps, "unauthenticated failures cannot manufacture owned work")
			for _, key := range []string{f.op.OperationKey, f.op.OperationKey, TeamBytesDigest([]byte("missing-again"))} {
				_, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", key, teamImageVerificationTool, f.request)
				requireTeamContextError(t, err, "team_image_self_assets_not_ready")
			}
			var gap model.TeamGap
			require.NoError(t, f.s.DB.First(&gap, "task_id = ? AND kind = ?", f.task.ID, "asset_self_check").Error)
			require.Equal(t, model.TeamRoleMainProgram, gap.ResolutionOwner, "small template resolves the actual fallback for lead art")
			require.Equal(t, model.TeamRoleAssistant, gap.CoordinatorRole)
			require.Equal(t, "open", gap.State)
			require.NotEmpty(t, gap.NextAction)
			require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("task_id = ? AND kind = ?", f.task.ID, "asset_self_check").Count(&gaps).Error)
			require.EqualValues(t, 1, gaps, "same policy retries preserve one repair identity")
			if assignedRepair {
				require.NoError(t, f.s.DB.Model(&gap).Update("resolution_task_id", common.GetUUID()).Error)
			}
			// Restore the real missing producer through the service journal,
			// then retry the exact failed self claim.
			crop, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.sourceCrop.OperationKey, "crop_image", []byte(*f.sourceCrop.RequestJSON))
			require.NoError(t, err)
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, crop.ID, "client1", []byte(f.sourceCrop.ResultJSON), "completed"))
			op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", f.op.OperationKey, teamImageVerificationTool, f.request)
			require.NoError(t, err)
			var result map[string]any
			require.NoError(t, common.Unmarshal(f.result, &result))
			facts := result["facts"].(map[string]any)
			facts["operation_id"], facts["binding_digest"] = op.ID, op.VerificationBindingDigest
			require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", mustImageEvidenceJSON(t, result), "completed"))
			require.NoError(t, f.s.DB.First(&gap, "id = ?", gap.ID).Error)
			if assignedRepair {
				require.Equal(t, "open", gap.State, "a coordinator-assigned repair still needs independent acceptance")
			} else {
				require.Equal(t, "resolved", gap.State)
				require.Contains(t, string(gap.EvidenceJSON), "operation:"+op.ID)
				require.Positive(t, gap.ResolvedAt)
			}
			require.Empty(t, gap.ResolutionAcceptanceID, "source readiness never fabricates semantic acceptance")
			var semanticCount int64
			require.NoError(t, f.s.DB.Model(&model.TeamSemanticAcceptance{}).Where("run_id = ?", f.run.ID).Count(&semanticCount).Error)
			require.Zero(t, semanticCount)
			require.NoError(t, f.s.DB.First(&f.task, "id = ?", f.task.ID).Error)
			require.NotEqual(t, "succeeded", f.task.State)
		})
	}
}

func TestTeamImageSelfAdmissionUsesExactFrozenDependencyCrop(t *testing.T) {
	ctx := context.Background()
	f := prepareTeamImageSelfResultFixture(t, func(plan *dto.TeamPlan) {
		consumer := &plan.Tasks[1]
		consumer.ActivityKind = "discovery"
		consumer.AllowedTools = []string{teamImageVerificationTool}
		consumer.AcceptanceIDs = []string{"accept1"}
		consumer.ImageAcceptanceRules = append([]dto.TeamImageAcceptanceRule(nil), plan.Tasks[0].ImageAcceptanceRules...)
		consumer.InputRefs = append(consumer.InputRefs, "file:docs/image-checks.json")
		consumer.InputBindings = []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:code"}, {Key: "asset_specification", Ref: "file:docs/image-checks.json"}}
	})
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Completed crop ready for an independent consumer", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + f.sourceCrop.ID + ":assets/crop.png", Digest: TeamBytesDigest([]byte("fixture crop")), Status: "draft", AcceptanceIDs: []string{"accept1"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: f.sourceCrop.ResultDigest, ActualResultRef: "operation:" + f.sourceCrop.ID}}}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "dependency-crop-result", raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.run.ID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	var consumer model.TeamTask
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ?", f.run.ID, "test").First(&consumer).Error)
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, consumer.ID, "dependency-self-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, consumer.ID, "client1")
	require.NoError(t, err)
	request := teamImageSelfRequestForBundle(t, *bundle)
	// A later same-path record on the source is not part of the dependency's
	// immutable input and therefore must not replace or make it ambiguous.
	copy := *f.sourceCrop
	copy.ID, copy.OperationKey = common.GetUUID(), TeamBytesDigest([]byte("late-dependency-crop"))
	require.NoError(t, f.s.DB.Create(&copy).Error)
	op, err := f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("frozen-dependency-crop")), teamImageVerificationTool, request)
	require.NoError(t, err)
	binding, err := parseTeamImageSelfBinding([]byte(*op.VerificationBindingJSON))
	require.NoError(t, err)
	require.Len(t, binding.Artifacts, 1)
	assert.Equal(t, f.sourceCrop.ID, binding.Artifacts[0].Producer.OperationID)
	assert.Equal(t, f.task.ID, binding.Artifacts[0].Producer.TaskID)
	require.NoError(t, f.s.DB.First(&f.run, "id = ?", f.run.ID).Error)
	require.NoError(t, f.s.DB.First(&consumer, "id = ?", consumer.ID).Error)
	require.NoError(t, validateTeamImageSelfBindingSources(f.s.DB, f.run, consumer, *bundle, *binding))
	require.NoError(t, f.s.DB.Where("run_id = ? AND task_id = ? AND depends_on_id = ?", f.run.ID, consumer.ID, f.task.ID).Delete(&model.TeamTaskDependency{}).Error)
	_, err = f.s.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("removed-edge")), teamImageVerificationTool, request)
	requireTeamContextError(t, err, "team_image_self_assets_not_ready")
}

func teamImageSelfRequestForBundle(t *testing.T, bundle TeamRoleBundle) []byte {
	t.Helper()
	for _, input := range bundle.Inputs {
		if strings.HasPrefix(input.Key, "image_self_policy_") {
			policy, _, err := parseTeamImageSelfPolicy([]byte(input.Body))
			require.NoError(t, err)
			return mustImageEvidenceJSON(t, teamImageSelfArgs{Mode: "self", SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, PolicyDigest: input.Digest})
		}
	}
	t.Fatal("expected a real frozen self policy")
	return nil
}

func TestTeamImageSelfAdmissionConcurrentConnectionsFreezeOneClaim(t *testing.T) {
	f := prepareTeamImageSelfResultFixture(t)
	path := filepath.Join(t.TempDir(), "self-admission.db")
	require.NoError(t, f.s.DB.Exec("VACUUM INTO ?", path).Error)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	databases := make([]*gorm.DB, 0, 2)
	for i := 0; i < 2; i++ {
		db, err := gorm.Open(sqlite.Open(path+"?_pragma=busy_timeout(5000)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		sqlDB, err := db.DB()
		require.NoError(t, err)
		sqlDB.SetMaxOpenConns(1)
		t.Cleanup(func() { _ = sqlDB.Close() })
		first := new(atomic.Bool)
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_self_identity_barrier", func(tx *gorm.DB) {
			if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "TeamGrant" || !first.CompareAndSwap(false, true) {
				return
			}
			arrived <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				tx.AddError(ctx.Err())
			}
		}))
		databases = append(databases, db)
	}
	type result struct {
		op  *model.TeamToolOperation
		err error
	}
	results := make(chan result, 2)
	key := TeamBytesDigest([]byte("concurrent-self-claim"))
	for _, db := range databases {
		go func(db *gorm.DB) {
			op, err := (TeamRunService{DB: db}).AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", key, teamImageVerificationTool, f.request)
			results <- result{op, err}
		}(db)
	}
	for i := 0; i < 2; i++ {
		select {
		case <-arrived:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(release)
	first, second := <-results, <-results
	require.NoError(t, first.err, "SQLite busy is not accepted as a concurrency success")
	require.NoError(t, second.err, "both authentic requests must resolve to the same committed claim")
	assert.Equal(t, first.op.ID, second.op.ID)
	assert.Equal(t, first.op.VerificationBindingJSON, second.op.VerificationBindingJSON)
	assert.Equal(t, first.op.VerificationBindingDigest, second.op.VerificationBindingDigest)
	var count int64
	require.NoError(t, databases[0].Model(&model.TeamToolOperation{}).Where("run_id = ? AND operation_key = ?", f.run.ID, key).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

// This branch exercises accepted plan, Images reserve/terminal/manifest/ACK,
// local role handoff, frozen dependency and real consumer grant. Provider bytes
// are the existing deterministic PNG fixture; no paid provider is contacted.
func TestTeamImageSelfAdmissionUsesOnlyAcknowledgedFrozenImages(t *testing.T) {
	ctx := context.Background()
	s, contexts, owner, e, receipt := teamRunFixture(t)
	var snapshot model.TeamExecutionSnapshot
	require.NoError(t, s.DB.First(&snapshot, "id = ?", 1).Error)
	var config model.TeamExecutionConfig
	require.NoError(t, common.Unmarshal([]byte(snapshot.ConfigJSON), &config))
	config.Roles = append(config.Roles, model.TeamExecutionRole{RoleKey: model.TeamRoleArt, DefaultName: "Art", EffectiveModel: "gpt-image-1.5", ReasoningEffort: "high", ActivationMode: "on_assignment", ContractVersion: model.TeamRoleContractVersion})
	config.ExecutionConfigRevision = 2
	rawConfig := mustImageEvidenceJSON(t, config)
	snapshot.ID, snapshot.ExecutionConfigRevision, snapshot.ConfigJSON, snapshot.Digest = 2, 2, string(rawConfig), TeamBytesDigest(rawConfig)
	require.NoError(t, s.DB.Create(&snapshot).Error)
	require.NoError(t, s.DB.Model(&model.Team{}).Where("id = ?", 11).Update("execution_config_revision", 2).Error)
	var spec teamImageVerificationSpec
	require.NoError(t, common.Unmarshal(verificationGolden(t, "spec"), &spec))
	spec.AssetList[0].Path = "assets/icon.png"
	spec.Coverage[0].AcceptanceID = "accept1"
	specRaw := mustImageEvidenceJSON(t, spec)
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/image-checks.json", State: "loaded", Body: string(specRaw), Digest: TeamBytesDigest(specRaw)})
	e.ToolsCapabilities = json.RawMessage(`{"tools":["verify_image_assets"],"cancel":true,"image_self_verification":{"schema":"team-image-self-verification/v1","admission":"team-image-self-admission/v1","read_only":true,"max_spec_bytes":65536,"max_result_bytes":262144}}`)
	e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
	e.BaseContextReceiptID, e.BaseDigest, e.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "image-self-dependency-context"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	var err error
	receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	accepted, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0] = dto.TeamPlannedTask{TaskKey: "image", RoleKey: model.TeamRoleArt, ActivityKind: "implementation", Goal: "Produce the requested icon", InputRefs: []string{"file:docs/image-checks.json"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "asset_specification", Ref: "file:docs/image-checks.json"}, {Key: "reference_assets", Ref: "file:docs/image-checks.json"}}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"The icon follows the specification"}, MaxModelSteps: 2}
	plan.Tasks[1] = dto.TeamPlannedTask{TaskKey: "test", RoleKey: model.TeamRoleRegressionTesting, ActivityKind: "discovery", Goal: "Measure the exact handed-off image", Dependencies: []string{"image"}, InputRefs: []string{"task:image", "file:docs/image-checks.json"}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "candidate_assets", Ref: "task:image"}, {Key: "asset_specification", Ref: "file:docs/image-checks.json"}}, AllowedTools: []string{teamImageVerificationTool}, AcceptanceIDs: []string{"accept1"}, AcceptanceCriteria: []string{"All authorized machine checks are measured"}, ImageAcceptanceRules: []dto.TeamImageAcceptanceRule{{AcceptanceID: "accept1", Kind: "machine_image_v1", SpecRef: "file:docs/image-checks.json", SpecSHA256: TeamBytesDigest(specRaw), CheckIDs: spec.Coverage[0].CheckIDs}}, MaxModelSteps: 2}
	candidate, err := s.ProposePlan(ctx, owner, accepted.RunID, accepted.Version, plan)
	require.NoError(t, err)
	commitTeamRoleCandidate(t, s, contexts, owner, candidate)
	var source, consumer model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "image").First(&source).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", accepted.RunID, "test").First(&consumer).Error)
	bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, accepted.RunID, source.ID, "source-image-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := s.IssueGrant(ctx, owner, accepted.RunID, source.ID, "client1")
	require.NoError(t, err)
	meta := TeamRoleRelayMetadata{Protocol: "team-context/v1", RunID: accepted.RunID, TaskID: source.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepIdempotencyKey: "self-dependency-image", BundleDigest: bundle.Digest}
	auth, err := s.AuthorizeRoleRelay(ctx, owner, meta, []byte(`{"model":"gpt-image-1.5","prompt":"A blue icon","n":1}`))
	require.NoError(t, err)
	var imageRequest dto.ImageRequest
	require.NoError(t, common.Unmarshal(auth.Request, &imageRequest))
	observer := &TeamRoleRelay{Service: s, Authorization: auth}
	_, err = observer.Reserve(ctx, &relaycommon.RelayInfo{UserId: owner.UserID, AnswerUserID: owner.AnswerUserID, OriginModelName: auth.Task.Model, ReasoningEffort: auth.Task.ReasoningEffort, Request: &imageRequest, PriceData: types.PriceData{UsePrice: true, ModelPrice: 0.001, GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1}}})
	require.NoError(t, err)
	require.NoError(t, observer.BeginWireSend(ctx, "images", auth.Request))
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mP8/x8AAwMCAO+jqf8AAAAASUVORK5CYII="
	imageBytes, err := base64.StdEncoding.DecodeString(png)
	require.NoError(t, err)
	observer.ObserveResponse([]byte(`{"data":[{"b64_json":"` + png + `"}]}`))
	observer.Billing.recordBilling(10, nil)
	require.NoError(t, observer.Finish(ctx))
	var image model.TeamImageArtifact
	require.NoError(t, s.DB.Where("step_id = ?", observer.Step.ID).First(&image).Error)
	_, err = s.AcknowledgeImageArtifact(ctx, owner, accepted.RunID, TeamImageArtifactACK{ArtifactID: image.ID, GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", LocalCommitID: "self-dependency-image-commit", LocalPath: "assets/icon.png", SHA256: TeamBytesDigest(imageBytes), Size: int64(len(imageBytes)), MimeType: "image/png"})
	require.NoError(t, err)
	_, views, err := s.ImageDeliveryProjection(ctx, owner, accepted.RunID)
	require.NoError(t, err)
	require.Len(t, views, 1)
	candidate, err = s.SubmitRoleResult(ctx, owner, accepted.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: observer.Step.ID, Result: mustImageEvidenceJSON(t, views[0].Result)})
	require.NoError(t, err)
	chain := leadArtDeliveryChain{s: s, contexts: contexts, owner: owner, runID: accepted.RunID}
	chain.commit(t, candidate, []json.RawMessage{views[0].HistoryItem})
	bundle, err = s.PrepareRoleBundleFromPlan(ctx, owner, accepted.RunID, consumer.ID, "consumer-image-self-quote", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err = s.IssueGrant(ctx, owner, accepted.RunID, consumer.ID, "client1")
	require.NoError(t, err)
	request := teamImageSelfRequestForBundle(t, *bundle)
	op, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("image-dependency-self")), teamImageVerificationTool, request)
	require.NoError(t, err)
	binding, err := parseTeamImageSelfBinding([]byte(*op.VerificationBindingJSON))
	require.NoError(t, err)
	require.Len(t, binding.Artifacts, 1)
	assert.Equal(t, "image_artifact", binding.Artifacts[0].Producer.Kind)
	assert.Equal(t, image.ID, binding.Artifacts[0].Producer.ArtifactID)
	assert.Equal(t, observer.Step.ID, binding.Artifacts[0].Producer.ModelStepID)
	assert.Equal(t, "self-dependency-image-commit", binding.Artifacts[0].Producer.LocalCommitID)
	assert.Equal(t, TeamBytesDigest(imageBytes), binding.Artifacts[0].SHA256)
	for _, change := range []string{"unacknowledged", "manifest_count", "completed_step"} {
		t.Run(change, func(t *testing.T) {
			switch change {
			case "unacknowledged":
				require.NoError(t, s.DB.Model(&model.TeamImageArtifact{}).Where("id = ?", image.ID).Update("state", "terminal_pending").Error)
			case "manifest_count":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", observer.Step.ID).Update("response_json", `{"data":[]}`).Error)
			case "completed_step":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", observer.Step.ID).Update("state", "unknown").Error)
			}
			_, err := s.AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", TeamBytesDigest([]byte("bad-image-"+change)), teamImageVerificationTool, request)
			require.Error(t, err)
			// Restore only the exact fixture rows for the next independent case.
			require.NoError(t, s.DB.Model(&model.TeamImageArtifact{}).Where("id = ?", image.ID).Update("state", "staged").Error)
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", observer.Step.ID).Updates(map[string]any{"state": "completed", "response_json": string(observer.Step.ResponseJSON)}).Error)
		})
	}
}
