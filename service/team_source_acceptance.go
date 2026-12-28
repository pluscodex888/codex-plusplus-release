package service

import (
	"context"
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamSourceAcceptanceInvalid() error {
	return teamProtocolError("team_source_acceptance_invalid", 422, "source review requires its complete accepted criterion contract and bound evidence")
}

// The new task owns this mapping. It never adds authority to the old task.
func validateTeamSourceAcceptancePlan(task dto.TeamPlannedTask, envelope dto.TeamContextEnvelope) error {
	if len(task.SourceAcceptanceRules) > 64 {
		return teamSourceAcceptanceInvalid()
	}
	seen := map[string]bool{}
	for _, rule := range task.SourceAcceptanceRules {
		id := strings.TrimPrefix(rule.SourceRef, "continuation:")
		key := rule.SourceRef + ":" + rule.AcceptanceID
		if !strings.HasPrefix(rule.SourceRef, "continuation:") || !teamDocumentRegistryControlID(id) || !teamDocumentRegistryControlID(rule.SourceSubmissionID) || !teamSHA256Digest(rule.SourceResultDigest) || !validTeamIdentifier(rule.AcceptanceID) || !teamStringContains(task.InputRefs, rule.SourceRef) || seen[key] || rule.FileRule == nil && len(rule.DesignInputs) == 0 || len(rule.DesignInputs) > 8 {
			return teamSourceAcceptanceInvalid()
		}
		seen[key] = true
		if rule.FileRule != nil {
			if rule.FileRule.AcceptanceID != rule.AcceptanceID || !teamStringContains(task.AllowedTools, teamTaskFileTool) {
				return teamSourceAcceptanceInvalid()
			}
			machine := task
			machine.AcceptanceIDs = []string{rule.AcceptanceID}
			machine.FileAcceptanceRules = []dto.TeamFileAcceptanceRule{*rule.FileRule}
			if validateTeamTaskFilePlan(machine, envelope) != nil {
				return teamSourceAcceptanceInvalid()
			}
		}
		docs := map[string]bool{}
		for _, input := range rule.DesignInputs {
			if docs[input.InputRef] || !strings.HasPrefix(input.InputRef, "file:") || !teamSHA256Digest(input.InputSHA256) || !teamStringContains(task.InputRefs, input.InputRef) {
				return teamSourceAcceptanceInvalid()
			}
			docs[input.InputRef] = true
			bound := false
			for _, binding := range task.InputBindings {
				bound = bound || binding.Ref == input.InputRef
			}
			if !bound {
				return teamSourceAcceptanceInvalid()
			}
			found := 0
			for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
				if "file:"+file.Path == input.InputRef {
					if file.State != "loaded" || file.Digest != input.InputSHA256 || TeamBytesDigest([]byte(file.Body)) != input.InputSHA256 || strings.TrimSpace(file.Body) == "" {
						return teamSourceAcceptanceInvalid()
					}
					found++
				}
			}
			if found != 1 {
				return teamSourceAcceptanceInvalid()
			}
		}
	}
	return nil
}

func teamSourceRulesFor(plan dto.TeamPlannedTask, sourceID string) []dto.TeamSourceAcceptanceRule {
	rules := []dto.TeamSourceAcceptanceRule{}
	for _, rule := range plan.SourceAcceptanceRules {
		if rule.SourceRef == "continuation:"+sourceID {
			rules = append(rules, rule)
		}
	}
	return rules
}

// Called both before proposing a candidate and while accepting that exact plan.
func validateTeamSourceAcceptanceObligation(tx *gorm.DB, run model.TeamRun, task dto.TeamPlannedTask, obligation model.TeamContextContinuationObligation) error {
	var source model.TeamTask
	var record model.TeamRoleBundleRecord
	var sourcePlan dto.TeamPlannedTask
	if tx.Where("id = ? AND run_id = ?", obligation.TaskID, run.ID).First(&source).Error != nil || common.DecodeJsonStrict([]byte(source.Specification), &sourcePlan) != nil || tx.Where("id = ? AND task_id = ? AND run_id = ?", obligation.SourceBundleID, source.ID, run.ID).First(&record).Error != nil || record.Digest != obligation.SourceBundleDigest {
		return teamSourceAcceptanceInvalid()
	}
	bundle, err := decodeTeamRoleBundle(record)
	if err != nil {
		return err
	}
	specDigest, err := TeamJSONDigest([]byte(source.Specification))
	if err != nil || specDigest != obligation.SpecificationDigest || source.PlanVersion != obligation.SourcePlanVersion || source.AcceptanceOwner != obligation.AcceptanceOwner || !sameTeamImageCheckSet(bundle.AcceptanceIDs, obligation.AcceptanceIDs) {
		return teamSourceAcceptanceInvalid()
	}
	rules := teamSourceRulesFor(task, source.ID)
	if len(rules) == 0 {
		// Legacy non-file reviews retain their existing contract. A fixed-file
		// reviewer, however, must not be admitted with no executable source policy.
		if teamStringContains(task.AllowedTools, teamTaskFileTool) {
			if len(sourcePlan.FileAcceptanceRules) == 0 {
				return teamSourceAcceptanceInvalid()
			}
			covered := map[string]bool{}
			for _, rule := range sourcePlan.FileAcceptanceRules {
				covered[rule.AcceptanceID] = true
			}
			for _, id := range obligation.AcceptanceIDs {
				if !covered[id] {
					return teamSourceAcceptanceInvalid()
				}
			}
		}
		return nil
	}
	if len(rules) != len(obligation.AcceptanceIDs) || len(sourcePlan.CommandAcceptanceRules) != 0 || len(sourcePlan.ImageAcceptanceRules) != 0 {
		return teamSourceAcceptanceInvalid()
	}
	seen := map[string]bool{}
	requiredDesign := map[string]string{}
	for _, path := range append(append([]string{}, bundle.Objectives.BusinessDesignRefs...), bundle.Objectives.TechnicalDesignRefs...) {
		for _, input := range bundle.Inputs {
			if input.Source == "file:"+path {
				if input.State != "loaded" || !teamSHA256Digest(input.Digest) || TeamBytesDigest([]byte(input.Body)) != input.Digest {
					return teamSourceAcceptanceInvalid()
				}
				requiredDesign[input.Source] = input.Digest
			}
		}
	}
	for _, rule := range rules {
		if seen[rule.AcceptanceID] || !teamStringContains(obligation.AcceptanceIDs, rule.AcceptanceID) || rule.SourceSubmissionID != obligation.SubmissionID || rule.SourceResultDigest != obligation.ResultDigest {
			return teamSourceAcceptanceInvalid()
		}
		seen[rule.AcceptanceID] = true
		if rule.FileRule != nil {
			found := false
			for _, input := range bundle.Inputs {
				if input.Source == rule.FileRule.SpecRef && input.State == "loaded" && input.Digest == rule.FileRule.SpecSHA256 && TeamBytesDigest([]byte(input.Body)) == input.Digest {
					found = true
				}
			}
			if !found {
				return teamSourceAcceptanceInvalid()
			}
		}
		typedMachine := false
		for _, existing := range sourcePlan.FileAcceptanceRules {
			if existing.AcceptanceID == rule.AcceptanceID && (rule.FileRule == nil || !reflect.DeepEqual(existing, *rule.FileRule)) {
				return teamSourceAcceptanceInvalid()
			}
			typedMachine = typedMachine || existing.AcceptanceID == rule.AcceptanceID
		}
		if !typedMachine {
			for ref, sha := range requiredDesign {
				included := false
				for _, input := range rule.DesignInputs {
					included = included || input.InputRef == ref && input.InputSHA256 == sha
				}
				if !included {
					return teamSourceAcceptanceInvalid()
				}
			}
		}
		for _, input := range rule.DesignInputs {
			if _, err = teamSourceDesignBody(*bundle, input); err != nil {
				return err
			}
		}
	}
	return nil
}

func teamSourceDesignBody(bundle TeamRoleBundle, required dto.TeamSourceDesignInput) (TeamRoleInput, error) {
	var found *TeamRoleInput
	for i := range bundle.Inputs {
		input := &bundle.Inputs[i]
		if input.Source != required.InputRef {
			continue
		}
		if input.State != "loaded" || input.Digest != required.InputSHA256 || TeamBytesDigest([]byte(input.Body)) != required.InputSHA256 || strings.TrimSpace(input.Body) == "" {
			return TeamRoleInput{}, teamSourceAcceptanceInvalid()
		}
		// Two bindings may name the same input, but must agree byte for byte.
		if found != nil && (found.Body != input.Body || found.Version != input.Version) {
			return TeamRoleInput{}, teamSourceAcceptanceInvalid()
		}
		found = input
	}
	if found == nil {
		return TeamRoleInput{}, teamSourceAcceptanceInvalid()
	}
	return *found, nil
}

// Revalidate all authority through the accepted continuation and immutable source.
func teamSourceAcceptanceAuthority(tx *gorm.DB, run model.TeamRun, review model.TeamTask, bundle TeamRoleBundle, source model.TeamTask) ([]dto.TeamSourceAcceptanceRule, error) {
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(review.Specification), &plan) != nil {
		return nil, teamSourceAcceptanceInvalid()
	}
	rules := teamSourceRulesFor(plan, source.ID)
	if len(rules) == 0 {
		return nil, nil
	}
	obligation, err := authorizedTeamContinuationReview(tx, run, review.ID, source.ID)
	if err != nil {
		return nil, err
	}
	if err = validateTeamSourceAcceptanceObligation(tx, run, plan, *obligation); err != nil {
		return nil, err
	}
	var receipt model.TeamContextReceipt
	var envelope dto.TeamContextEnvelope
	if tx.Where("id = ? AND owner_key = ? AND project_id = ? AND workspace_epoch = ?", bundle.InputSnapshotID, run.OwnerKey, run.ProjectID, run.WorkspaceEpoch).First(&receipt).Error != nil || receipt.Digest != bundle.InputDigest || verifyTeamContextMirror(receipt) != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || validateTeamSourceAcceptancePlan(plan, envelope) != nil {
		return nil, teamSourceAcceptanceInvalid()
	}
	for _, rule := range rules {
		for _, input := range rule.DesignInputs {
			if _, err = teamSourceDesignBody(bundle, input); err != nil {
				return nil, err
			}
		}
	}
	return rules, nil
}

func (s TeamRunService) prepareSourceAcceptanceInputs(ctx context.Context, run model.TeamRun, task model.TeamTask, plan dto.TeamPlannedTask, inputs []TeamRoleInput, reviews []TeamRoleReviewTarget) ([]TeamRoleInput, error) {
	if len(plan.SourceAcceptanceRules) == 0 {
		return nil, nil
	}
	var receipt model.TeamContextReceipt
	if err := s.DB.WithContext(ctx).Where("id = ?", run.InputSnapshotID).First(&receipt).Error; err != nil {
		return nil, err
	}
	bundle := TeamRoleBundle{TaskID: task.ID, RunID: run.ID, ProjectID: run.ProjectID, WorkspaceEpoch: run.WorkspaceEpoch, InputSnapshotID: receipt.ID, InputDigest: receipt.Digest, Inputs: inputs}
	count := 0
	for _, target := range reviews {
		var source model.TeamTask
		if err := s.DB.WithContext(ctx).Where("id = ? AND run_id = ?", target.TaskID, run.ID).First(&source).Error; err != nil {
			return nil, err
		}
		rules, err := teamSourceAcceptanceAuthority(s.DB.WithContext(ctx), run, task, bundle, source)
		if err != nil {
			return nil, err
		}
		count += len(rules)
	}
	if count != len(plan.SourceAcceptanceRules) {
		return nil, teamSourceAcceptanceInvalid()
	}
	reviewSchema := teamRoleResultDTOShape(reflect.TypeOf(TeamReviewDecision{}))
	reviewSchema["required"] = append(reviewSchema["required"].([]string), "criterion_reviews")
	properties := reviewSchema["properties"].(map[string]any)
	properties["decision"].(map[string]any)["enum"] = []string{"accept", "needs_revision"}
	criterionProperties := properties["criterion_reviews"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	criterionProperties["verdict"].(map[string]any)["enum"] = []string{"pass", "fail"}
	body, err := common.Marshal(map[string]any{"schema": "team-source-acceptance/v1", "rules": plan.SourceAcceptanceRules, "review_json_schema": reviewSchema, "instructions": teamSourceAcceptanceReviewInstruction})
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(body)
	return []TeamRoleInput{{Key: "source_acceptance_contract", Source: "accepted_plan", Version: digest, State: "loaded", Body: string(body), Digest: digest}}, nil
}

// A new fixed-file plan must have an actual declared source specification.
// Durable historical refs are checked by their continuation/accepted validators.
func validateTeamSourceFilePlanClosure(plan dto.TeamPlan) error {
	byKey := map[string]dto.TeamPlannedTask{}
	for _, task := range plan.Tasks {
		byKey[task.TaskKey] = task
	}
	for _, task := range plan.Tasks {
		// Design-document intake writes the project's governing documents; it is
		// itself the source producer and therefore has no prior fixed-file source
		// to bind. Its write scope, consumer and acceptance are validated by the
		// design-document admission contract.
		if task.Purpose == teamDesignDocumentPurpose {
			continue
		}
		if !teamStringContains(task.AllowedTools, teamTaskFileTool) {
			continue
		}
		fixedSource, historical := false, false
		for _, ref := range task.InputRefs {
			if strings.HasPrefix(ref, "continuation:") || teamAcceptedSourceID(ref) != "" {
				historical = true
			}
		}
		for _, dep := range task.Dependencies {
			source, exists := byKey[dep]
			// The executable fixed-file specification may be carried by the
			// reviewer that invokes verify_task_files (the current contract),
			// while older plans attached it to the producing task. Accept either
			// only across an explicit cross-role task edge.
			if exists && source.RoleKey != task.RoleKey && teamStringContains(task.InputRefs, "task:"+dep) && (len(task.FileAcceptanceRules) > 0 || len(source.FileAcceptanceRules) > 0) {
				fixedSource = true
			}
		}
		if !fixedSource && !historical {
			return teamSourceAcceptanceInvalid()
		}
	}
	return nil
}

const teamSourceAcceptancePlannerExample = `{"source_ref":"continuation:actual-source-task-id","source_submission_id":"actual-source-submission-id","source_result_digest":"actual source result SHA256","acceptance_id":"source-criterion-id","file_rule":{"acceptance_id":"source-criterion-id","kind":"fixed_file_v1","spec_ref":"file:actual.json","spec_sha256":"actual loaded spec SHA256","coverage_id":"actual coverage ID","check_ids":["all actual coverage check IDs"]},"design_inputs":[{"input_ref":"file:actual-design.md","input_sha256":"actual loaded design SHA256"}]}`

const teamSourceAcceptancePlannerInstruction = `A continuation review cannot rewrite the old source's acceptance_ids, specification, report or bundle. If a historical source lacks executable file rules, propose source_acceptance_rules on its NEW independent reviewer, one entry for EVERY old acceptance_id. Each entry binds source_ref=continuation:<actual source task ID>, source_submission_id and source_result_digest from the actual continuation obligation. file_rule uses the complete real fixed_file_v1 coverage (never a subset) and that source acceptance_id; add design_inputs [{input_ref:file:<actual path>,input_sha256:<loaded original SHA>}] for semantic design adoption. A compound byte/text-plus-design criterion requires BOTH forms. For EVERY historical source criterion without an already typed machine rule, include all source-loaded design inputs named by its frozen objectives.business_design_refs and technical_design_refs. Do not omit them from a file-only mapping or guess their scope from criterion prose. Bind the spec as file_verification_spec and include the original loaded design bodies in the reviewer's input_refs/input_bindings. The current plan and client ACK authorize this new review mapping only; they do not alter prior budgets or source authority. Keep the reviewer's own file_acceptance_rules/acceptance_ids separate. Do not guess missing standards or downgrade source command/image rules. Missing input bodies, criterion mappings or a source policy must be repaired before proposing executable work. Each source_acceptance_rules entry with a file_rule has this complete JSON shape (replace placeholders with the frozen source and loaded inputs): ` + teamSourceAcceptancePlannerExample + ` The outer acceptance_id and nested file_rule.acceptance_id are BOTH required and must be byte-identical to the same original source acceptance_id. Repeat that ID explicitly inside file_rule; it is not inherited automatically. Do not use the reviewer's own acceptance_id or the coverage_id there. A missing or conflicting nested ID is rejected; do not omit it to avoid duplication.`

const teamSourceAcceptanceReviewInstruction = `For this accepted source_acceptance_contract, return TeamReviewDecision with its ordinary source submission_id/result_digest and criterion_reviews, exactly one entry per mapped SOURCE acceptance_id: {acceptance_id,verdict:pass|fail,reason,evidence_refs:[actual independent verify operation refs],design_evidence:[{input_ref,input_sha256,source_evidence_refs:[original report-cited design read operation or its derived artifact refs],assessment}]}. Inspect the frozen design BODY, original source report and actual source artifacts; give a concrete adoption assessment for each required design input. Copy its exact SHA, never substitute a model assertion, read receipt, or passing file check for that semantic assessment. For each design input, source_evidence_refs must include its actual completed read_file operation already cited by the original report Evidence, or the artifact derived from that same operation, with the exact frozen path and SHA. The design need not be a product deliverable. Product artifacts may supplement this reference but cannot replace the design read. Never invent source operations or paths. A file rule requires the recorded verifier's complete passing coverage for pass; a compound criterion additionally requires all design assessments. Global evidence_refs is the union of the criterion operation references and design input_refs. decision=accept requires all criteria pass; any fail requires needs_revision. These semantic verdicts belong to the independently completed model response and do not change RoleResult.test_results or certify the source's not_run tests. After the review, continue the reviewer's own separately frozen criteria and report.`
