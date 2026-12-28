package service

import (
	"reflect"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A reviewer may only claim its own explicitly assigned machine criteria.
// The loaded source coverage is not authority to invent reviewer criteria.
func validateTeamCommandAcceptancePlan(task dto.TeamPlannedTask, envelope dto.TeamContextEnvelope) error {
	if len(task.CommandAcceptanceRules) == 0 {
		return nil
	}
	if len(task.CommandAcceptanceRules) > 32 || !teamStringContains(task.AllowedTools, TeamCommandTestTool) {
		return teamCommandTestInvalid()
	}
	seen := map[string]bool{}
	files := append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...)
	for _, rule := range task.CommandAcceptanceRules {
		if rule.Kind != TeamCommandTestTool || seen[rule.AcceptanceID] || !validTeamIdentifier(rule.AcceptanceID) || !teamStringContains(task.AcceptanceIDs, rule.AcceptanceID) ||
			!strings.HasPrefix(rule.SpecRef, "file:") || !teamStringContains(task.InputRefs, rule.SpecRef) || !teamSHA256Digest(rule.SpecSHA256) {
			return teamCommandTestInvalid()
		}
		seen[rule.AcceptanceID] = true
		for _, other := range task.FileAcceptanceRules {
			if other.AcceptanceID == rule.AcceptanceID {
				return teamCommandTestInvalid()
			}
		}
		for _, other := range task.ImageAcceptanceRules {
			if other.AcceptanceID == rule.AcceptanceID {
				return teamCommandTestInvalid()
			}
		}
		bound := 0
		for _, input := range task.InputBindings {
			if input.Key == "command_test_spec" {
				if input.Ref != rule.SpecRef {
					return teamCommandTestInvalid()
				}
				bound++
			}
		}
		path := strings.TrimPrefix(rule.SpecRef, "file:")
		if bound != 1 || !validTeamVerificationPath(path) || !strings.HasSuffix(path, ".json") {
			return teamCommandTestInvalid()
		}
		var loaded *dto.TeamContextFile
		for i := range files {
			if files[i].Path == path {
				if loaded != nil {
					return teamCommandTestInvalid()
				}
				loaded = &files[i]
			}
		}
		if loaded == nil || loaded.State != "loaded" || loaded.Digest != rule.SpecSHA256 || TeamBytesDigest([]byte(loaded.Body)) != rule.SpecSHA256 {
			return teamCommandTestInvalid()
		}
		spec, err := ParseTeamCommandTestSpec([]byte(loaded.Body))
		if err != nil {
			return err
		}
		matched := false
		for _, coverage := range spec.Coverage {
			if coverage.AcceptanceID == rule.SourceAcceptanceID && sameTeamImageCheckSet(rule.CaseIDs, coverage.CaseIDs) {
				matched = true
			}
		}
		if !matched {
			return teamCommandTestInvalid()
		}
	}
	return nil
}

// Revalidate the original journal, source ACK, specification, process terminal
// and observed values before deriving coverage. Neither success nor exit 0 is
// sufficient. This does not alter stored request, binding or receipt bytes.
func deriveTeamCommandTestAcceptance(tx *gorm.DB, op model.TeamToolOperation, targetTaskID string) (string, []string, error) {
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return "", nil, teamCommandTestInvalid()
	}
	facts, err := validateTeamCommandTestOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return "", nil, err
	}
	binding, spec, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON))
	if err != nil {
		return "", nil, err
	}
	var run model.TeamRun
	var task model.TeamTask
	var row model.TeamRoleBundleRecord
	if tx.Where("id = ?", op.RunID).First(&run).Error != nil || tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error != nil ||
		tx.Where("task_id = ? AND run_id = ?", op.TaskID, op.RunID).First(&row).Error != nil {
		return "", nil, teamCommandTestInvalid()
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil {
		return "", nil, err
	}
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &plan) != nil || bundle.Digest != binding.BundleDigest ||
		(len(plan.CommandAcceptanceRules) != 0 || len(bundle.CommandAcceptanceRules) != 0) && !reflect.DeepEqual(plan.CommandAcceptanceRules, bundle.CommandAcceptanceRules) {
		return "", nil, teamCommandTestInvalid()
	}
	_, envelope, err := readTeamCommandTestContext(tx, run, binding.InputSnapshotID)
	if err != nil {
		return "", nil, err
	}
	if err = validateTeamCommandAcceptancePlan(plan, *envelope); err != nil {
		return "", nil, err
	}
	coverage := []dto.TeamCommandTestCoverage{}
	if targetTaskID == binding.Source.TaskID {
		coverage = spec.Coverage
	} else if targetTaskID == binding.TaskID {
		for _, rule := range bundle.CommandAcceptanceRules {
			if rule.SpecRef != binding.Spec.InputRef || rule.SpecSHA256 != binding.Spec.SHA256 || !teamStringContains(bundle.AcceptanceIDs, rule.AcceptanceID) {
				return "", nil, teamCommandTestInvalid()
			}
			coverage = append(coverage, dto.TeamCommandTestCoverage{AcceptanceID: rule.AcceptanceID, CaseIDs: rule.CaseIDs})
		}
	}
	if op.State != "completed" || len(coverage) == 0 {
		return "", nil, nil
	}
	byCase := map[string]string{}
	for _, item := range facts.Cases {
		byCase[item.CaseID] = item.Status
	}
	status := "pass"
	ids := make([]string, 0, len(coverage))
	for _, item := range coverage {
		for _, id := range item.CaseIDs {
			if byCase[id] != "pass" {
				status = "fail"
			}
		}
		ids = append(ids, item.AcceptanceID)
	}
	return status, ids, nil
}

// Re-scope exactly the same immutable observation for a source review or the
// assistant's review of the tester. Matching ID text alone grants no coverage.
func teamCommandTestFactForTarget(tx *gorm.DB, fact TeamRoleEvidenceFact, targetTaskID string) (TeamRoleEvidenceFact, error) {
	if !fact.CommandTestVerification {
		return fact, nil
	}
	if fact.Kind != "tool_result" || !strings.HasPrefix(fact.Ref, "operation:") {
		return fact, teamCommandTestInvalid()
	}
	var op model.TeamToolOperation
	if tx.Where("id = ? AND task_id = ?", strings.TrimPrefix(fact.Ref, "operation:"), fact.TaskID).First(&op).Error != nil ||
		op.ToolName != TeamCommandTestTool || op.ResultDigest != fact.Digest {
		return fact, teamCommandTestInvalid()
	}
	var err error
	fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamCommandTestAcceptance(tx, op, targetTaskID)
	return fact, err
}

const teamCommandAcceptancePlannerInstruction = `When command_test_v1 is actually advertised, it requires the registered fixed Node runtime, an acknowledged independent source dependency, loaded command_test_spec and command_test_entry file bindings, and the exact source coverage in team-command-test-spec/v1. It does not accept arbitrary shell commands. For a review task's own machine-verification criteria, add optional command_acceptance_rules to that task: [{"acceptance_id":"reviewer criterion","kind":"command_test_v1","spec_ref":"file:loaded-spec.json","spec_sha256":"actual loaded SHA256","source_acceptance_id":"original source coverage ID","case_ids":["all cases for that source coverage"]}]. Each rule maps one of this task's acceptance_ids to the entire matching source coverage, never a passing subset. Preserve the source spec bytes and source acceptance IDs. One passing command does not authorize unrelated reviewer criteria, semantic review or project completion. Missing source/spec/runtime remains assistant-owned work; do not relabel ordinary exec success as command verification.`
