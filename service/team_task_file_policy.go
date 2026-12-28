package service

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func validateTeamTaskFilePlan(task dto.TeamPlannedTask, envelope dto.TeamContextEnvelope) error {
	if len(task.FileAcceptanceRules) == 0 {
		return nil
	}
	if len(task.FileAcceptanceRules) > 32 {
		return teamTaskFileInvalid()
	}
	seen := map[string]bool{}
	files := append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...)
	for _, rule := range task.FileAcceptanceRules {
		if rule.Kind != "fixed_file_v1" || seen[rule.AcceptanceID] || !teamStringContains(task.AcceptanceIDs, rule.AcceptanceID) || !strings.HasPrefix(rule.SpecRef, "file:") || !teamStringContains(task.InputRefs, rule.SpecRef) || !teamSHA256Digest(rule.SpecSHA256) {
			return teamTaskFileInvalid()
		}
		seen[rule.AcceptanceID] = true
		path := strings.TrimPrefix(rule.SpecRef, "file:")
		if !validTeamVerificationPath(path) || !strings.HasSuffix(path, ".json") {
			return teamTaskFileInvalid()
		}
		bound := false
		for _, input := range task.InputBindings {
			if input.Ref == rule.SpecRef && input.Key == "file_verification_spec" {
				bound = true
			}
		}
		if !bound {
			return teamTaskFileInvalid()
		}
		var loaded *dto.TeamContextFile
		for i := range files {
			if files[i].Path == path {
				if loaded != nil {
					return teamTaskFileInvalid()
				}
				loaded = &files[i]
			}
		}
		if loaded == nil || loaded.State != "loaded" || loaded.Digest != rule.SpecSHA256 || TeamBytesDigest([]byte(loaded.Body)) != rule.SpecSHA256 {
			return teamTaskFileInvalid()
		}
		spec, err := parseTeamTaskFileSpec([]byte(loaded.Body))
		if err != nil {
			return err
		}
		matched := false
		for _, coverage := range spec.Coverage {
			if coverage.CoverageID == rule.CoverageID && sameTeamImageCheckSet(rule.CheckIDs, coverage.CheckIDs) {
				matched = true
			}
		}
		if !matched {
			return teamTaskFileInvalid()
		}
	}
	return nil
}

// Verify accepted task inputs against their original authenticated receipt,
// not the current mutable project. This also supports historical result ACK.
func teamTaskFileTaskAuthority(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle) (*dto.TeamPlannedTask, error) {
	var plan dto.TeamPlannedTask
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	if bundle.TaskID != task.ID || bundle.RunID != run.ID || bundle.ProjectID != run.ProjectID || bundle.WorkspaceEpoch != run.WorkspaceEpoch || task.RunID != run.ID || common.DecodeJsonStrict([]byte(task.Specification), &plan) != nil {
		return nil, teamTaskFileInvalid()
	}
	if tx.Where("id = ? AND owner_key = ? AND project_id = ? AND workspace_epoch = ?", bundle.InputSnapshotID, run.OwnerKey, run.ProjectID, run.WorkspaceEpoch).First(&receipt).Error != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || bundle.InputDigest != receipt.Digest || validateTeamTaskFilePlan(plan, envelope) != nil {
		return nil, teamTaskFileInvalid()
	}
	for _, rule := range plan.FileAcceptanceRules {
		var found *TeamRoleInput
		for i := range bundle.Inputs {
			input := &bundle.Inputs[i]
			if input.Key == "file_verification_spec" && input.Source == rule.SpecRef {
				if found != nil {
					return nil, teamTaskFileInvalid()
				}
				found = input
			}
		}
		if found == nil || found.State != "loaded" || found.Digest != rule.SpecSHA256 || found.Version != receipt.Digest || TeamBytesDigest([]byte(found.Body)) != rule.SpecSHA256 {
			return nil, teamTaskFileInvalid()
		}
	}
	return &plan, nil
}

func teamTaskFileCoverageFor(taskID string, plan dto.TeamPlannedTask, ref, sha string) []teamTaskFileAuthority {
	coverage := []teamTaskFileAuthority{}
	for _, rule := range plan.FileAcceptanceRules {
		if rule.SpecRef == ref && rule.SpecSHA256 == sha {
			coverage = append(coverage, teamTaskFileAuthority{TaskID: taskID, AcceptanceID: rule.AcceptanceID, CoverageID: rule.CoverageID, CheckIDs: append([]string(nil), rule.CheckIDs...)})
		}
	}
	return coverage
}

func buildTeamTaskFilePolicy(tx *gorm.DB, run model.TeamRun, reviewer model.TeamTask, reviewBundle TeamRoleBundle, target TeamRoleReviewTarget, ref string) (*teamTaskFilePolicy, error) {
	var source model.TeamTask
	var submission model.TeamRoleSubmission
	if tx.Where("id = ? AND run_id = ?", target.TaskID, run.ID).First(&source).Error != nil || source.ID == reviewer.ID || source.RoleKey == reviewer.RoleKey || source.AcceptanceOwner != reviewer.RoleKey {
		return nil, teamTaskFileInvalid()
	}
	var edges int64
	if tx.Model(&model.TeamTaskDependency{}).Where("run_id = ? AND task_id = ? AND depends_on_id = ?", run.ID, reviewer.ID, source.ID).Count(&edges).Error != nil || edges != 1 {
		return nil, teamTaskFileInvalid()
	}
	if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state IN ?", target.SubmissionID, run.ID, source.ID, []string{"locally_committed", "accepted"}).First(&submission).Error != nil {
		return nil, teamTaskFileInvalid()
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || digest != target.ResultDigest || digest != source.ResultDigest {
		return nil, teamTaskFileInvalid()
	}
	historical := run
	historical.Version, historical.WorkerEpoch = reviewer.PlanVersion, reviewer.WorkerEpoch
	sourceBundle, _, err := readTeamReviewSourceBundle(tx, historical, reviewer, source)
	if err != nil {
		return nil, err
	}
	sourcePlan, err := teamTaskFileTaskAuthority(tx, run, source, *sourceBundle)
	if err != nil {
		return nil, err
	}
	reviewPlan, err := teamTaskFileTaskAuthority(tx, run, reviewer, reviewBundle)
	if err != nil {
		return nil, err
	}
	if !teamStringContains(reviewPlan.AllowedTools, teamTaskFileTool) || !teamStringContains(reviewBundle.AllowedTools, teamTaskFileTool) {
		return nil, teamTaskFileInvalid()
	}
	rules, err := teamSourceAcceptanceAuthority(tx, historical, reviewer, reviewBundle, source)
	if err != nil {
		return nil, err
	}
	originBundle := sourceBundle
	sourceHasSpec, reviewerHasSpec := false, false
	for _, rule := range sourcePlan.FileAcceptanceRules {
		sourceHasSpec = sourceHasSpec || rule.SpecRef == ref
	}
	for _, rule := range reviewPlan.FileAcceptanceRules {
		reviewerHasSpec = reviewerHasSpec || rule.SpecRef == ref
	}
	// A reviewer-only rule was accepted with its own frozen spec input. It
	// measures the acknowledged source artifact, but does not create source
	// acceptance coverage or pretend the source bound a verifier spec.
	if len(rules) > 0 || !sourceHasSpec && reviewerHasSpec {
		originBundle = &reviewBundle
	}
	var original *TeamRoleInput
	for i := range originBundle.Inputs {
		input := &originBundle.Inputs[i]
		if input.Key == "file_verification_spec" && input.Source == ref {
			if original != nil {
				return nil, teamTaskFileInvalid()
			}
			original = input
		}
	}
	if original == nil {
		return nil, teamTaskFileInvalid()
	}
	spec, err := parseTeamTaskFileSpec([]byte(original.Body))
	if err != nil {
		return nil, err
	}
	sourceCoverage := teamTaskFileCoverageFor(source.ID, *sourcePlan, ref, original.Digest)
	if len(rules) > 0 {
		sourceCoverage = []teamTaskFileAuthority{}
		for _, rule := range rules {
			if rule.FileRule != nil && rule.FileRule.SpecRef == ref && rule.FileRule.SpecSHA256 == original.Digest {
				sourceCoverage = append(sourceCoverage, teamTaskFileAuthority{TaskID: source.ID, AcceptanceID: rule.AcceptanceID, CoverageID: rule.FileRule.CoverageID, CheckIDs: append([]string(nil), rule.FileRule.CheckIDs...)})
			}
		}
	}
	reviewerCoverage := teamTaskFileCoverageFor(reviewer.ID, *reviewPlan, ref, original.Digest)
	if len(sourceCoverage)+len(reviewerCoverage) == 0 {
		return nil, teamTaskFileInvalid()
	}
	policy := &teamTaskFilePolicy{Schema: "team-task-file-policy/v1", Authority: "accepted_plan", Mode: "review", ProjectID: run.ProjectID, RunID: run.ID, TaskID: reviewer.ID, PlanVersion: reviewer.PlanVersion, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: reviewBundle.InputSnapshotID, SpecOrigin: teamImageVerificationOrigin{InputKey: original.Key, InputRef: ref, ContextReceiptID: originBundle.InputSnapshotID}, Spec: teamImageVerificationSpecFile{Path: strings.TrimPrefix(ref, "file:"), SHA256: original.Digest, Body: original.Body}, Target: teamImageVerificationTarget{TaskID: source.ID, SubmissionID: submission.ID, ResultDigest: digest, SourceBundleDigest: sourceBundle.Digest}, Files: []teamTaskFileSource{}, SourceCoverage: sourceCoverage, ReviewerCoverage: reviewerCoverage}
	var result dto.TeamRoleResult
	if common.Unmarshal([]byte(submission.ResultJSON), &result) != nil || result.TaskID != source.ID {
		return nil, teamTaskFileInvalid()
	}
	facts, err := teamRoleFacts(tx, source, *sourceBundle)
	if err != nil {
		return nil, err
	}
	for _, file := range spec.Files {
		var found *teamTaskFileSource
		for _, delivery := range result.Deliverables {
			for _, fact := range facts {
				if delivery.ArtifactRef != fact.Ref || delivery.Digest != fact.Digest || fact.TaskID != source.ID || fact.Kind != "artifact" || fact.Source != "tool_journal" || fact.State != "completed" || !teamSHA256Digest(fact.Digest) {
					continue
				}
				parts := strings.SplitN(fact.Ref, ":", 3)
				if len(parts) != 3 || parts[0] != "artifact" || parts[2] != file.Path {
					continue
				}
				var op model.TeamToolOperation
				var grant model.TeamGrant
				if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", parts[1], run.ID, source.ID, "completed").First(&op).Error != nil || tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, run.ID, source.ID).First(&grant).Error != nil || grant.RunVersion != source.PlanVersion || grant.WorkerEpoch != source.WorkerEpoch {
					return nil, teamTaskFileInvalid()
				}
				candidate := teamTaskFileSource{FileID: file.FileID, Path: file.Path, SourceArtifactRef: fact.Ref, SourceOperationID: op.ID, SourceSHA256: fact.Digest}
				if found != nil && *found != candidate {
					return nil, teamTaskFileInvalid()
				}
				found = &candidate
			}
		}
		if found == nil {
			return nil, teamTaskFileInvalid()
		}
		policy.Files = append(policy.Files, *found)
	}
	return policy, nil
}

func (s TeamRunService) prepareTaskFileVerificationInputs(ctx context.Context, owner TeamOwner, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, inputs []TeamRoleInput, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if !teamStringContains(plan.AllowedTools, teamTaskFileTool) {
		return nil, nil
	}
	missing := func() ([]TeamRoleInput, error) {
		err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			current, err := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), run.ID)
			if err != nil {
				return err
			}
			if current.Version != run.Version || current.WorkerEpoch != run.WorkerEpoch {
				return teamTaskFileInvalid()
			}
			return registerTeamGap(tx, *current, task, TeamRegisteredGap{GapKey: "task_file_verification", Kind: "verification_evidence", MissingItem: "fixed file capability, accepted specification and committed source artifacts", Impact: "verification cannot use an unbound standard", ResolutionOwner: model.TeamRoleAssistant, NextAction: "coordinate the real file specification and acknowledged source delivery", ResumeCondition: "accepted source and client fixed file verification are available"}, time.Now().Unix())
		})
		if err != nil {
			return nil, err
		}
		return nil, teamProtocolError("team_task_file_not_ready", 409, "fixed file verification requires its accepted source and capability")
	}
	if !hasTeamTaskFileCapability(envelope.ToolsCapabilities) {
		return missing()
	}
	bundle := TeamRoleBundle{TaskID: task.ID, RunID: run.ID, ProjectID: run.ProjectID, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: run.InputSnapshotID, InputDigest: "", Inputs: inputs, AllowedTools: plan.AllowedTools}
	var receipt model.TeamContextReceipt
	if err := s.DB.WithContext(ctx).Where("id = ?", run.InputSnapshotID).First(&receipt).Error; err != nil {
		return nil, err
	}
	bundle.InputDigest = receipt.Digest
	result := []TeamRoleInput{}
	for _, target := range reviews {
		var source model.TeamTask
		var sourcePlan dto.TeamPlannedTask
		if s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", target.TaskID, run.ID).First(&source).Error != nil || common.Unmarshal([]byte(source.Specification), &sourcePlan) != nil {
			return nil, teamTaskFileInvalid()
		}
		seen := map[string]string{}
		rules := append([]dto.TeamFileAcceptanceRule(nil), sourcePlan.FileAcceptanceRules...)
		for _, mapping := range teamSourceRulesFor(plan, source.ID) {
			if mapping.FileRule != nil {
				rules = append(rules, *mapping.FileRule)
			}
		}
		rules = append(rules, plan.FileAcceptanceRules...)
		for _, rule := range rules {
			if digest, exists := seen[rule.SpecRef]; exists {
				if digest != rule.SpecSHA256 {
					return nil, teamTaskFileInvalid()
				}
				continue
			}
			seen[rule.SpecRef] = rule.SpecSHA256
			policy, err := buildTeamTaskFilePolicy(s.DB.WithContext(ctx), run, task, bundle, target, rule.SpecRef)
			if err != nil || policy.Spec.SHA256 != rule.SpecSHA256 {
				return missing()
			}
			raw, err := common.Marshal(policy)
			if err != nil {
				return nil, err
			}
			if _, _, err = parseTeamTaskFilePolicy(raw); err != nil {
				return nil, err
			}
			digest := TeamBytesDigest(raw)
			result = append(result, TeamRoleInput{Key: "task_file_policy_" + TeamBytesDigest([]byte(source.ID+"\x00"+rule.SpecRef)), Source: rule.SpecRef, Version: digest, Digest: digest, State: "loaded", Body: string(raw)})
		}
	}
	if len(result) == 0 {
		return missing()
	}
	return result, nil
}

func parseTeamTaskFilePolicy(raw []byte) (*teamTaskFilePolicy, *teamTaskFileSpec, error) {
	var p teamTaskFilePolicy
	if len(raw) > 131072 || decodeTeamTaskFileJSON(raw, &p) != nil || p.Schema != "team-task-file-policy/v1" || p.Authority != "accepted_plan" || p.Mode != "review" || p.PlanVersion < 1 || !validTeamIdentifier(p.WorkspaceEpoch) || p.SpecOrigin.InputKey != "file_verification_spec" || p.SpecOrigin.InputRef != "file:"+p.Spec.Path || !validTeamVerificationPath(p.Spec.Path) || !strings.HasSuffix(p.Spec.Path, ".json") || TeamBytesDigest([]byte(p.Spec.Body)) != p.Spec.SHA256 || p.TaskID == p.Target.TaskID {
		return nil, nil, teamTaskFileInvalid()
	}
	for _, id := range []string{p.ProjectID, p.RunID, p.TaskID, p.InputSnapshotID, p.SpecOrigin.ContextReceiptID, p.Target.TaskID, p.Target.SubmissionID} {
		if !teamDocumentRegistryControlID(id) {
			return nil, nil, teamTaskFileInvalid()
		}
	}
	if !teamSHA256Digest(p.Target.ResultDigest) || !teamSHA256Digest(p.Target.SourceBundleDigest) {
		return nil, nil, teamTaskFileInvalid()
	}
	spec, err := parseTeamTaskFileSpec([]byte(p.Spec.Body))
	if err != nil {
		return nil, nil, err
	}
	if len(p.Files) != len(spec.Files) || p.SourceCoverage == nil || p.ReviewerCoverage == nil || len(p.SourceCoverage)+len(p.ReviewerCoverage) == 0 {
		return nil, nil, teamTaskFileInvalid()
	}
	for i, f := range p.Files {
		if f.FileID != spec.Files[i].FileID || f.Path != spec.Files[i].Path || !teamDocumentRegistryControlID(f.SourceOperationID) || f.SourceArtifactRef != "artifact:"+f.SourceOperationID+":"+f.Path || !teamSHA256Digest(f.SourceSHA256) {
			return nil, nil, teamTaskFileInvalid()
		}
	}
	for i, group := range [][]teamTaskFileAuthority{p.SourceCoverage, p.ReviewerCoverage} {
		taskID := p.Target.TaskID
		if i == 1 {
			taskID = p.TaskID
		}
		seen := map[string]bool{}
		for _, c := range group {
			if c.TaskID != taskID || !validTeamIdentifier(c.AcceptanceID) || seen[c.AcceptanceID] {
				return nil, nil, teamTaskFileInvalid()
			}
			seen[c.AcceptanceID] = true
			found := false
			for _, expected := range spec.Coverage {
				if c.CoverageID == expected.CoverageID && sameTeamImageCheckSet(c.CheckIDs, expected.CheckIDs) {
					found = true
				}
			}
			if !found {
				return nil, nil, teamTaskFileInvalid()
			}
		}
	}
	return &p, spec, nil
}

func selectTeamTaskFilePolicy(bundle TeamRoleBundle, request []byte) (*teamTaskFilePolicy, *teamTaskFileSpec, error) {
	args, err := parseTeamTaskFileArgs(request)
	if err != nil {
		return nil, nil, err
	}
	var chosen *teamTaskFilePolicy
	var spec *teamTaskFileSpec
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(input.Key, "task_file_policy_") || input.Digest != args.PolicyDigest {
			continue
		}
		if chosen != nil || input.State != "loaded" || input.Version != input.Digest || TeamBytesDigest([]byte(input.Body)) != input.Digest {
			return nil, nil, teamTaskFileInvalid()
		}
		chosen, spec, err = parseTeamTaskFilePolicy([]byte(input.Body))
		if err != nil {
			return nil, nil, err
		}
		if chosen.RunID != bundle.RunID || chosen.TaskID != bundle.TaskID || chosen.ProjectID != bundle.ProjectID || chosen.WorkspaceEpoch != bundle.WorkspaceEpoch || chosen.InputSnapshotID != bundle.InputSnapshotID || chosen.Spec.Path != args.SpecPath || chosen.Spec.SHA256 != args.SpecSHA256 || chosen.Target.SubmissionID != args.SubmissionID {
			return nil, nil, teamTaskFileInvalid()
		}
		matched := false
		for _, target := range bundle.ReviewTargets {
			if target.TaskID == chosen.Target.TaskID && target.SubmissionID == chosen.Target.SubmissionID && target.ResultDigest == chosen.Target.ResultDigest {
				matched = true
			}
		}
		if !matched {
			return nil, nil, teamTaskFileInvalid()
		}
	}
	if chosen == nil {
		return nil, nil, teamTaskFileInvalid()
	}
	return chosen, spec, nil
}

func validateTeamTaskFilePolicyAuthority(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, policy teamTaskFilePolicy) error {
	target := TeamRoleReviewTarget{TaskID: policy.Target.TaskID, SubmissionID: policy.Target.SubmissionID, ResultDigest: policy.Target.ResultDigest}
	expected, err := buildTeamTaskFilePolicy(tx, run, task, bundle, target, policy.SpecOrigin.InputRef)
	if err != nil {
		return err
	}
	a, _ := common.Marshal(expected)
	b, _ := common.Marshal(policy)
	if TeamBytesDigest(a) != TeamBytesDigest(b) {
		return teamTaskFileInvalid()
	}
	return nil
}

const teamTaskFilePlannerInstruction = `The fixed read-only verify_task_files tool does not execute project code. This limitation applies only to verify_task_files; other advertised tools remain available subject to the frozen allowed_tools and write_paths. For explicitly byte/text-only criteria, put file_acceptance_rules inside the individual task object, never at the plan root: "file_acceptance_rules":[{"acceptance_id":"criterion-1","kind":"fixed_file_v1","spec_ref":"file:actual.json","spec_sha256":"actual loaded SHA256","coverage_id":"actual coverage ID","check_ids":["actual check ID"]}]. Use an actually loaded team-task-file-spec/v1 and that same task's acceptance_ids. Add "file:actual.json" to the task's input_refs and bind it as {"key":"file_verification_spec","ref":"file:actual.json"}; copy real SHA and all coverage checks, never invent expected values or relabel semantic/code tests. Only sha256, utf8_exact and literal nonempty utf8_contains are supported. Assign the tool to an independent reviewer with a committed source dependency. Parameters only policy_digest/spec_path/spec_sha256/submission_id select its frozen task_file_policy input. The reviewer may have its own explicitly accepted byte-check rule, but source/reviewer task coverage remains separate. Full byte facts do not replace a TeamReviewDecision, prove report semantics or complete a project. Missing capability/specification/source is assistant-owned work; no read/exec or exit0 may be relabeled as verification. command_test_v1 is separate and usable only when its own fixed runtime capability is actually advertised and registered.`
