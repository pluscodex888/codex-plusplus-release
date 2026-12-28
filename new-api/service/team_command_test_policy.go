package service

import (
	"context"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Only a trusted server registration reader can supply this identity. There
// is intentionally no production provider, HTTP setter or environment bypass.
// Tests inject a scoped registration; that does not establish native readiness.
type teamCommandTestRuntimeScope struct {
	// Selected by the authenticated, immutable context descriptor. Renewing a
	// runtime creates another registration; it must never move this lookup.
	RegistrationID     string `json:"registration_id,omitempty"`
	OwnerKey           string `json:"owner_key"`
	TeamID             string `json:"team_id"`
	ProjectID          string `json:"project_id"`
	BindingID          string `json:"binding_id"`
	SessionID          string `json:"session_id"`
	RunID              string `json:"run_id"`
	TaskID             string `json:"task_id"`
	ClientInstanceID   string `json:"client_instance_id"`
	WorkspaceID        string `json:"workspace_id"`
	WorkspaceEpoch     string `json:"workspace_epoch"`
	PlanVersion        int64  `json:"plan_version"`
	WorkerEpoch        int64  `json:"worker_epoch"`
	CapabilitiesDigest string `json:"capabilities_digest"`
}

type teamCommandTestRuntimeRegistration struct {
	Scope        teamCommandTestRuntimeScope
	Runtime      dto.TeamCommandTestRuntime
	ValidUntilMS int64
}

// Trusted composition-root dependency, never decoded from request JSON. These
// public aliases allow an explicitly constructed handler in controlled tests;
// default production handlers do not install a provider.
type TeamCommandTestRuntimeScope = teamCommandTestRuntimeScope
type TeamCommandTestRuntimeRegistration = teamCommandTestRuntimeRegistration

func NewTeamRunServiceWithCommandTestRuntime(db *gorm.DB, resolve func(context.Context, TeamCommandTestRuntimeScope) (*TeamCommandTestRuntimeRegistration, error)) TeamRunService {
	return TeamRunService{DB: db, commandTestRuntime: resolve}
}

type teamCommandTestCapability struct {
	Schema         string                     `json:"schema"`
	RegistrationID string                     `json:"registration_id,omitempty"`
	RunnerProfile  string                     `json:"runner_profile"`
	Runtime        dto.TeamCommandTestRuntime `json:"runtime"`
	Budget         dto.TeamCommandTestBudget  `json:"budget"`
}

type teamCommandTestPolicy struct {
	Schema              string                       `json:"schema"`
	Authority           string                       `json:"authority"`
	RunnerProfile       string                       `json:"runner_profile"`
	Scope               teamCommandTestRuntimeScope  `json:"scope"`
	InputSnapshotID     string                       `json:"input_snapshot_id"`
	ReviewerRoleKey     string                       `json:"reviewer_role_key"`
	Source              dto.TeamCommandTestSource    `json:"source"`
	Spec                dto.TeamCommandTestSpecInput `json:"spec"`
	Runtime             dto.TeamCommandTestRuntime   `json:"runtime"`
	RuntimeValidUntilMS int64                        `json:"runtime_valid_until_ms"`
	Budget              dto.TeamCommandTestBudget    `json:"budget"`
}

func teamCommandTestUnavailable() error {
	return teamProtocolError("team_command_test_unavailable", 409, "fixed command execution requires its registered native admission capability")
}

func teamCommandTestScope(run model.TeamRun, task model.TeamTask) teamCommandTestRuntimeScope {
	return teamCommandTestRuntimeScope{OwnerKey: run.OwnerKey, TeamID: strconv.FormatInt(run.TeamID, 10), ProjectID: run.ProjectID, BindingID: run.BindingID,
		SessionID: run.SessionID, RunID: run.ID, TaskID: task.ID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID,
		WorkspaceEpoch: run.WorkspaceEpoch, PlanVersion: task.PlanVersion, WorkerEpoch: task.WorkerEpoch, CapabilitiesDigest: run.CapabilitiesDigest}
}

func (s TeamRunService) registeredTeamCommandTestRuntime(ctx context.Context, run model.TeamRun, task model.TeamTask, envelope dto.TeamContextEnvelope) (*teamCommandTestRuntimeRegistration, error) {
	if s.commandTestRuntime == nil {
		return nil, teamCommandTestUnavailable()
	}
	// Resolve an exact frozen registration, not a mutable "latest runtime" for
	// this client. The descriptor is a selector only; it cannot grant authority.
	var fields map[string]json.RawMessage
	var capability teamCommandTestCapability
	var tools []string
	digest, err := TeamJSONDigest(envelope.ToolsCapabilities)
	if err != nil || digest != run.CapabilitiesDigest || envelope.CapabilitiesDigest != digest || common.DecodeJsonStrict(envelope.ToolsCapabilities, &fields) != nil ||
		common.DecodeJsonStrict(fields["tools"], &tools) != nil || !teamStringContains(tools, TeamCommandTestTool) ||
		decodeTeamCommandTestJSON(fields["command_test"], &capability, 8192) != nil || capability.Schema != "team-command-test-capability/v1" ||
		capability.RunnerProfile != dto.TeamCommandTestProfile || capability.Budget != TeamCommandTestBudgetV1() ||
		capability.RegistrationID != "" && !teamDocumentRegistryControlID(capability.RegistrationID) {
		return nil, teamCommandTestUnavailable()
	}
	scope := teamCommandTestScope(run, task)
	scope.RegistrationID = capability.RegistrationID
	registered, err := s.commandTestRuntime(ctx, scope)
	if err != nil || registered == nil || registered.Scope != scope || registered.ValidUntilMS <= time.Now().UnixMilli() || registered.ValidUntilMS > 9007199254740991 {
		return nil, teamCommandTestUnavailable()
	}
	runtime := registered.Runtime
	if runtime.Platform != "windows" && runtime.Platform != "linux" || !validTeamIdentifier(runtime.CandidateID) || len(runtime.NodeVersion) > 128 ||
		!regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(?:-[A-Za-z0-9.-]+)?$`).MatchString(runtime.NodeVersion) {
		return nil, teamCommandTestUnavailable()
	}
	for _, digest := range []string{runtime.NodeSHA256, runtime.RunnerSHA256, runtime.WorkerSHA256, runtime.IsolationEvidenceDigest} {
		if !teamSHA256Digest(digest) {
			return nil, teamCommandTestUnavailable()
		}
	}
	// A client descriptor is a necessary compatibility claim, never authority.
	// It must match the separately trusted registration byte-for-byte.
	if capability.Runtime != runtime {
		return nil, teamCommandTestUnavailable()
	}
	copy := *registered
	return &copy, nil
}

// Derive the one-entry fixed profile from accepted input bindings and an
// acknowledged independent source, never from model arguments or a filename
// guess. Multi-source tests need separate explicit reviewer tasks in v1.
func buildTeamCommandTestPolicy(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, registration teamCommandTestRuntimeRegistration) (*teamCommandTestPolicy, error) {
	plan, err := teamTaskFileTaskAuthority(tx, run, task, bundle)
	if err != nil {
		return nil, err
	}
	if len(bundle.ReviewTargets) == 0 {
		return nil, teamCommandTestUnavailable()
	}
	expectedScope := teamCommandTestScope(run, task)
	expectedScope.RegistrationID = registration.Scope.RegistrationID
	if task.RoleKey != plan.RoleKey || bundle.RoleSnapshot.RoleKey != task.RoleKey || !sameTeamImageCheckSet(plan.AllowedTools, bundle.AllowedTools) ||
		!teamStringContains(plan.AllowedTools, TeamCommandTestTool) || len(bundle.ReviewTargets) != 1 || registration.Scope != expectedScope ||
		registration.Scope.RegistrationID != "" && !teamDocumentRegistryControlID(registration.Scope.RegistrationID) {
		return nil, teamCommandTestInvalid()
	}
	receipt, envelope, err := readTeamCommandTestContext(tx, run, bundle.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	if receipt.Digest != bundle.InputDigest {
		return nil, teamCommandTestInvalid()
	}
	refs := map[string]string{}
	for _, item := range plan.InputBindings {
		if strings.HasPrefix(item.Key, "command_test_policy_") {
			return nil, teamCommandTestInvalid()
		}
		if item.Key != "command_test_spec" && item.Key != "command_test_entry" {
			continue
		}
		if refs[item.Key] != "" || !strings.HasPrefix(item.Ref, "file:") || !teamStringContains(plan.InputRefs, item.Ref) {
			return nil, teamCommandTestInvalid()
		}
		refs[item.Key] = item.Ref
	}
	if refs["command_test_spec"] == "" || refs["command_test_entry"] == "" {
		return nil, teamCommandTestUnavailable()
	}
	specPath, entryPath := strings.TrimPrefix(refs["command_test_spec"], "file:"), strings.TrimPrefix(refs["command_test_entry"], "file:")
	if !validTeamVerificationPath(specPath) || !strings.HasSuffix(specPath, ".json") || !validTeamVerificationPath(entryPath) || !strings.HasSuffix(entryPath, ".cjs") {
		return nil, teamCommandTestInvalid()
	}
	loaded := map[string]dto.TeamContextFile{}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.Path != specPath && file.Path != entryPath {
			continue
		}
		if _, exists := loaded[file.Path]; exists {
			return nil, teamCommandTestInvalid()
		}
		if file.State != "loaded" {
			return nil, teamCommandTestUnavailable()
		}
		if TeamBytesDigest([]byte(file.Body)) != file.Digest {
			return nil, teamCommandTestInvalid()
		}
		loaded[file.Path] = file
	}
	if len(loaded) != 2 {
		return nil, teamCommandTestUnavailable()
	}
	if len([]byte(loaded[entryPath].Body)) > 262144 {
		return nil, teamCommandTestInvalid()
	}
	for key, ref := range refs {
		found := 0
		file := loaded[strings.TrimPrefix(ref, "file:")]
		for _, input := range bundle.Inputs {
			if input.Key != key {
				continue
			}
			found++
			if input.Source != ref || input.State != "loaded" || input.Version != receipt.Digest || input.Digest != file.Digest || input.Body != file.Body {
				return nil, teamCommandTestInvalid()
			}
		}
		if found != 1 {
			return nil, teamCommandTestInvalid()
		}
	}
	spec, err := ParseTeamCommandTestSpec([]byte(loaded[specPath].Body))
	if err != nil {
		return nil, err
	}
	target := bundle.ReviewTargets[0]
	var source model.TeamTask
	var submission model.TeamRoleSubmission
	var candidate model.TeamHandoffCandidate
	if tx.Where("id = ? AND run_id = ?", target.TaskID, run.ID).First(&source).Error != nil || source.ID == task.ID || source.RoleKey == task.RoleKey || source.AcceptanceOwner != task.RoleKey ||
		tx.Where("id = ? AND run_id = ? AND task_id = ? AND state IN ?", target.SubmissionID, run.ID, source.ID, []string{"locally_committed", "accepted"}).First(&submission).Error != nil {
		return nil, teamCommandTestInvalid()
	}
	var edges int64
	if tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, task.ID, source.ID).Count(&edges).Error != nil || edges != 1 {
		return nil, teamCommandTestInvalid()
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || digest != target.ResultDigest || digest != source.ResultDigest ||
		tx.Where("id = ? AND run_id = ? AND task_id = ? AND kind = ? AND state = ?", submission.CandidateID, run.ID, source.ID, "role_result", "accepted").First(&candidate).Error != nil {
		return nil, teamCommandTestInvalid()
	}
	_, committed, err := readTeamCommandTestContext(tx, run, candidate.CommittedReceiptID)
	if err != nil {
		return nil, err
	}
	if committed.Handoff.Content != string(candidate.Content) || committed.Handoff.FileDigest != candidate.FileDigest || committed.Handoff.PayloadDigest != candidate.PayloadDigest || TeamBytesDigest([]byte(candidate.Content)) != candidate.FileDigest {
		return nil, teamCommandTestInvalid()
	}
	historical := run
	historical.Version, historical.WorkerEpoch = task.PlanVersion, task.WorkerEpoch
	sourceBundle, sourceRow, err := readTeamReviewSourceBundle(tx, historical, task, source)
	if err != nil {
		return nil, err
	}
	original, _, err := readTeamCommandTestContext(tx, run, sourceRow.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	if sourceBundle.RoleSnapshot.RoleKey != source.RoleKey || original.Digest != sourceBundle.InputDigest || sourceRow.ID != submission.BundleID {
		return nil, teamCommandTestInvalid()
	}
	coverage := []string{}
	for _, item := range spec.Coverage {
		coverage = append(coverage, item.AcceptanceID)
	}
	if !sameTeamImageCheckSet(coverage, sourceBundle.AcceptanceIDs) {
		return nil, teamCommandTestInvalid()
	}
	var result dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil || result.TaskID != source.ID || result.RoleKey != source.RoleKey {
		return nil, teamCommandTestInvalid()
	}
	facts, err := teamRoleFacts(tx, source, *sourceBundle)
	if err != nil {
		return nil, err
	}
	var resolved *dto.TeamCommandTestSource
	for _, delivery := range result.Deliverables {
		for _, fact := range facts {
			if delivery.ArtifactRef != fact.Ref || delivery.Digest != fact.Digest || fact.TaskID != source.ID || fact.Kind != "artifact" || fact.Source != "tool_journal" || fact.State != "completed" || fact.Digest != loaded[entryPath].Digest {
				continue
			}
			parts := strings.SplitN(fact.Ref, ":", 3)
			if len(parts) != 3 || parts[0] != "artifact" || parts[2] != entryPath {
				continue
			}
			var op model.TeamToolOperation
			var grant model.TeamGrant
			if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, source.ID, "completed").First(&op).Error != nil || op.ToolName == TeamCommandTestTool || op.VerificationBindingJSON != nil || op.VerificationBindingDigest != "" ||
				tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, source.ID).First(&grant).Error != nil || grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
				return nil, teamCommandTestInvalid()
			}
			next := dto.TeamCommandTestSource{TaskID: source.ID, RoleKey: source.RoleKey, SubmissionID: submission.ID, ReceiptID: candidate.CommittedReceiptID, ResultDigest: digest, BundleDigest: sourceBundle.Digest,
				FileID: spec.EntryFileID, Path: entryPath, ArtifactRef: fact.Ref, OperationID: op.ID, SHA256: fact.Digest}
			if resolved != nil && *resolved != next {
				return nil, teamCommandTestInvalid()
			}
			resolved = &next
		}
	}
	if resolved == nil {
		return nil, teamCommandTestInvalid()
	}
	return &teamCommandTestPolicy{Schema: "team-command-test-policy/v1", Authority: "accepted_plan", RunnerProfile: dto.TeamCommandTestProfile,
		Scope: registration.Scope, InputSnapshotID: bundle.InputSnapshotID, ReviewerRoleKey: task.RoleKey, Source: *resolved,
		Spec:    dto.TeamCommandTestSpecInput{ContextReceiptID: bundle.InputSnapshotID, InputKey: "command_test_spec", InputRef: refs["command_test_spec"], Path: specPath, SHA256: loaded[specPath].Digest, Body: loaded[specPath].Body},
		Runtime: registration.Runtime, RuntimeValidUntilMS: registration.ValidUntilMS, Budget: TeamCommandTestBudgetV1()}, nil
}

func (s TeamRunService) prepareCommandTestInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, inputs []TeamRoleInput, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, TeamCommandTestTool) {
		return nil, nil
	}
	receipt, envelope, err := readTeamCommandTestContext(s.DB.WithContext(ctx), run, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	registration, err := s.registeredTeamCommandTestRuntime(ctx, run, task, *envelope)
	if err != nil {
		// Keep a durable assistant-owned gap instead of silently dropping this
		// task or treating an unavailable native capability as an ordinary read.
		gapErr := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, e := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
			if e != nil {
				return e
			}
			if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch {
				return teamCommandTestInvalid()
			}
			return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "command_test_runtime", Kind: "verification_evidence", MissingItem: "registered fixed Node runtime and native isolation proof", Impact: "project command tests cannot execute", ResolutionOwner: model.TeamRoleAssistant, NextAction: "coordinate a registered client runtime and independent fixed specification", ResumeCondition: "matching trusted runtime registration and native capability are available"}, time.Now().Unix())
		})
		if gapErr != nil {
			return nil, gapErr
		}
		return nil, err
	}
	bundle := TeamRoleBundle{RunID: run.ID, TaskID: task.ID, ProjectID: run.ProjectID, InputSnapshotID: run.InputSnapshotID, InputDigest: receipt.Digest,
		WorkspaceEpoch: run.WorkspaceEpoch, Inputs: inputs, AllowedTools: plan.AllowedTools, ReviewTargets: reviews, RoleSnapshot: model.TeamExecutionRole{RoleKey: task.RoleKey}}
	policy, err := buildTeamCommandTestPolicy(s.DB.WithContext(ctx), run, task, bundle, *registration)
	if err != nil {
		return nil, err
	}
	raw, err := common.Marshal(policy)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(raw)
	return []TeamRoleInput{{Key: "command_test_policy_" + digest, Source: policy.Spec.InputRef, Version: digest, State: "loaded", Digest: digest, Body: string(raw)}}, nil
}

func selectTeamCommandTestPolicy(bundle TeamRoleBundle, args dto.TeamCommandTestArgs) (*teamCommandTestPolicy, error) {
	var selected *teamCommandTestPolicy
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(input.Key, "command_test_policy_") {
			continue
		}
		if selected != nil || input.Key != "command_test_policy_"+args.PolicyDigest || input.State != "loaded" || input.Digest != args.PolicyDigest || input.Version != args.PolicyDigest || TeamBytesDigest([]byte(input.Body)) != args.PolicyDigest {
			return nil, teamCommandTestInvalid()
		}
		var policy teamCommandTestPolicy
		if decodeTeamCommandTestJSON([]byte(input.Body), &policy, 131072) != nil || policy.Schema != "team-command-test-policy/v1" || policy.Authority != "accepted_plan" || policy.RunnerProfile != dto.TeamCommandTestProfile ||
			policy.InputSnapshotID != bundle.InputSnapshotID || policy.Scope.RunID != bundle.RunID || policy.Scope.TaskID != bundle.TaskID || policy.Scope.ProjectID != bundle.ProjectID || policy.Scope.WorkspaceEpoch != bundle.WorkspaceEpoch ||
			input.Source != policy.Spec.InputRef || policy.Spec.Path != args.SpecPath || policy.Spec.SHA256 != args.SpecSHA256 || policy.Source.SubmissionID != args.SubmissionID {
			return nil, teamCommandTestInvalid()
		}
		selected = &policy
	}
	if selected == nil {
		return nil, teamCommandTestInvalid()
	}
	return selected, nil
}
