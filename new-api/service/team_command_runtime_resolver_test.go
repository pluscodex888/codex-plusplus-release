package service

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func commandRuntimeResolvedScope(t *testing.T, s TeamCommandRuntimeRegistry, owner TeamOwner, request dto.TeamCommandRuntimeRegistrationRequest, id string) TeamCommandTestRuntimeScope {
	t.Helper()
	require.NoError(t, s.DB.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamProject{}, &model.TeamWorkspaceBinding{}))
	teamID, err := strconv.ParseInt(request.Scope.TeamID, 10, 64)
	require.NoError(t, err)
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	project := model.TeamProject{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectKey: request.Scope.ProjectKey, SourceKey: teamScopeKey(ownerKey, teamID, request.Scope.ClientInstanceID, request.Scope.WorkspaceID, request.Scope.ProjectKey)}
	binding := model.TeamWorkspaceBinding{ID: teamScopeKey(ownerKey, teamID, request.Scope.ClientInstanceID, request.Scope.WorkspaceID, project.ID, request.Scope.SessionID, request.Scope.BranchID), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectID: project.ID, ClientInstanceID: request.Scope.ClientInstanceID, WorkspaceID: request.Scope.WorkspaceID, WorkspaceEpoch: request.Scope.WorkspaceEpoch, SessionID: request.Scope.SessionID, BranchID: request.Scope.BranchID}
	run := model.TeamRun{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectID: project.ID, BindingID: binding.ID, SessionID: binding.SessionID, ClientInstanceID: binding.ClientInstanceID, WorkspaceID: binding.WorkspaceID, WorkspaceEpoch: binding.WorkspaceEpoch, Version: 1, WorkerEpoch: 1, CapabilitiesDigest: TeamBytesDigest([]byte("frozen capabilities"))}
	task := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "review", PlanVersion: 1, WorkerEpoch: 1}
	for _, row := range []any{&project, &binding, &run, &task} {
		require.NoError(t, s.DB.Create(row).Error)
	}
	scope := teamCommandTestScope(run, task)
	scope.RegistrationID = id
	return scope
}

func TestTeamCommandRuntimeResolverLiveScopeAndCatalogue(t *testing.T) {
	s, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	registered, err := s.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	scope := commandRuntimeResolvedScope(t, s, owner, request, registered.RegistrationID)
	ctx := WithTeamCommandGatewaySource(t.Context(), source)
	got, err := s.Resolve(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, scope, got.Scope)
	require.Equal(t, registered.ValidUntilMS, got.ValidUntilMS)
	_, err = s.Resolve(t.Context(), scope)
	requireTeamContextError(t, err, "team_command_runtime_proof_required")
	wrong := scope
	wrong.WorkspaceEpoch = "other"
	_, err = s.Resolve(ctx, wrong)
	requireTeamContextError(t, err, "team_command_runtime_scope_mismatch")
	wrong = scope
	wrong.RegistrationID = common.GetUUID()
	_, err = s.Resolve(ctx, wrong)
	requireTeamContextError(t, err, "team_command_runtime_registration_unavailable")
	changed := source
	changed.Device.CredentialVersion = "999"
	_, err = s.Resolve(WithTeamCommandGatewaySource(t.Context(), changed), scope)
	requireTeamContextError(t, err, "team_command_runtime_proof_required")
	// A later observation of the same principal must work; it is not an exact
	// comparison against the registration's original observation timestamps.
	fresh := source
	fresh.Gateway.VerifiedAt++
	fresh.Device.ObservedAtMS += 1000
	fresh.Device.ValidUntilMS += 1000
	_, err = s.Resolve(WithTeamCommandGatewaySource(t.Context(), fresh), scope)
	require.NoError(t, err)
	extra := request.Runtime
	extra.CandidateID = "unrelated-candidate"
	writeTeamCommandRuntimeCandidatesFixture(t, commandTestContractJSON(t, teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{{Runtime: request.Runtime, RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: s.now().Add(time.Hour).UnixMilli()}, {Runtime: extra, RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: s.now().Add(time.Hour).UnixMilli()}}}))
	got, err = s.Resolve(ctx, scope)
	require.NoError(t, err)
	require.Equal(t, registered.ValidUntilMS, got.ValidUntilMS)
	require.NoError(t, s.DB.Delete(&model.TeamProject{}, "id = ?", scope.ProjectID).Error)
	_, err = s.Resolve(ctx, scope)
	requireTeamContextError(t, err, "team_command_runtime_scope_unavailable")
	require.Contains(t, err.Error(), "project metadata")
}

func TestTeamCommandRuntimeResolverExpiryAndTransaction(t *testing.T) {
	s, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	registered, err := s.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	scope := commandRuntimeResolvedScope(t, s, owner, request, registered.RegistrationID)
	ctx, cancel := context.WithTimeout(WithTeamCommandGatewaySource(t.Context(), source), 2*time.Second)
	defer cancel()
	pool, err := s.DB.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error { _, err := s.Resolve(WithTeamCommandRuntimeDB(ctx, tx), scope); return err }))
	now := s.now()
	s.Now = func() time.Time { return now.Add(31 * time.Second) }
	_, err = s.Resolve(WithTeamCommandGatewaySource(t.Context(), source), scope)
	requireTeamContextError(t, err, "team_command_runtime_proof_required")
	s.Now = func() time.Time { return time.UnixMilli(registered.ValidUntilMS) }
	fresh := source
	fresh.Gateway.VerifiedAt = s.now().Unix()
	fresh.Device.ObservedAtMS = s.now().UnixMilli()
	fresh.Device.ValidUntilMS = s.now().Add(30 * time.Second).UnixMilli()
	_, err = s.Resolve(WithTeamCommandGatewaySource(t.Context(), fresh), scope)
	requireTeamContextError(t, err, "team_command_runtime_registration_unavailable")
}

func TestTeamCommandRuntimeRegisteredAdmitBeginSingleConnection(t *testing.T) {
	registry, _, source, request, key := newCommandRuntimeRegistryFixture(t)
	f := newCommandAdmissionFixture(t)
	registry.DB = f.s.DB
	require.NoError(t, registry.DB.AutoMigrate(&model.TeamCommandRuntimeRegistration{}))
	pool, err := registry.DB.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	var project model.TeamProject
	var workspace model.TeamWorkspaceBinding
	require.NoError(t, registry.DB.First(&project, "id = ?", f.run.ProjectID).Error)
	require.NoError(t, registry.DB.First(&workspace, "id = ?", f.run.BindingID).Error)
	source.Gateway.UserID = f.owner.UserID
	source.Gateway.AnswerUserID = f.owner.AnswerUserID
	request.Scope = dto.TeamCommandRuntimeScope{TeamID: strconv.FormatInt(f.run.TeamID, 10), ClientInstanceID: f.run.ClientInstanceID, WorkspaceID: f.run.WorkspaceID, WorkspaceEpoch: f.run.WorkspaceEpoch, ProjectKey: project.ProjectKey, SessionID: f.run.SessionID, BranchID: workspace.BranchID}
	request.Runtime = f.binding.Runtime
	commandRuntimeSign(t, &request, key)
	writeTeamCommandRuntimeCandidatesFixture(t, commandTestContractJSON(t, teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{{Runtime: request.Runtime, RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: registry.now().Add(time.Hour).UnixMilli()}}}))
	registered, err := registry.Register(t.Context(), f.owner, source, request)
	require.NoError(t, err)
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	require.NoError(t, registry.DB.First(&receipt, "id = ?", f.run.InputSnapshotID).Error)
	require.NoError(t, common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope))
	envelope.ToolsCapabilities = commandTestContractJSON(t, map[string]any{"tools": []string{TeamCommandTestTool}, "command_test": teamCommandTestCapability{Schema: "team-command-test-capability/v1", RegistrationID: registered.RegistrationID, RunnerProfile: dto.TeamCommandTestProfile, Runtime: request.Runtime, Budget: TeamCommandTestBudgetV1()}})
	envelope.CapabilitiesDigest, err = TeamJSONDigest(envelope.ToolsCapabilities)
	require.NoError(t, err)
	raw := commandTestContractJSON(t, envelope)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	require.NoError(t, registry.DB.Model(&receipt).Updates(map[string]any{"envelope_json": model.TeamDocument(raw), "digest": digest}).Error)
	f.run.CapabilitiesDigest = envelope.CapabilitiesDigest
	require.NoError(t, registry.DB.Save(&f.run).Error)
	f.s = NewTeamRunServiceWithCommandTestRuntime(registry.DB, registry.Resolve)
	ctx, cancel := context.WithTimeout(WithTeamCommandGatewaySource(t.Context(), source), 5*time.Second)
	defer cancel()
	bundle, err := f.s.PrepareRoleBundleFromPlan(ctx, f.owner, f.run.ID, f.op.TaskID, "synthetic-quote", f.deadline)
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	require.NoError(t, registry.DB.Model(&model.TeamTask{}).Where("id = ?", f.op.TaskID).Update("state", "running").Error)
	var args []byte
	for _, input := range bundle.Inputs {
		if input.Key == "command_test_policy_"+input.Digest {
			args = commandTestContractJSON(t, dto.TeamCommandTestArgs{PolicyDigest: input.Digest, SpecPath: f.binding.Spec.Path, SpecSHA256: f.binding.Spec.SHA256, SubmissionID: f.submission.ID})
		}
	}
	require.NotEmpty(t, args)
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.op.GrantID, "review-fixture", f.run.ClientInstanceID, TeamBytesDigest([]byte("registered-flow")), TeamCommandTestTool, args)
	require.NoError(t, err)
	start, err := f.s.BeginToolOperation(ctx, f.owner, f.run.ID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: "review-fixture", ClientInstanceID: f.run.ClientInstanceID, RequestDigest: op.RequestDigest, BindingDigest: op.VerificationBindingDigest})
	require.NoError(t, err)
	require.True(t, start.MayExecute)
	_, err = f.s.BeginToolOperation(ctx, f.owner, f.run.ID, dto.TeamToolOperationBeginRequest{OperationID: op.ID, GrantID: op.GrantID, GrantToken: "review-fixture", ClientInstanceID: f.run.ClientInstanceID, RequestDigest: op.RequestDigest, BindingDigest: op.VerificationBindingDigest})
	requireTeamContextError(t, err, "team_operation_already_begun")
}
