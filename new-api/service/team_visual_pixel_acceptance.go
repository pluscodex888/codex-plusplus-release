package service

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func validateTeamVisualPixelAcceptanceRule(task dto.TeamPlannedTask, envelope dto.TeamContextEnvelope, rule dto.TeamImageAcceptanceRule) error {
	invalid := teamProtocolError("team_image_acceptance_plan_invalid", 422, "exact RGBA acceptance requires its original frozen specification")
	if rule.Kind != teamVisualPixelRule || !teamStringContains(task.AcceptanceIDs, rule.AcceptanceID) || !validTeamIdentifier(rule.AcceptanceID) ||
		!teamVisualPixelSHA(rule.SpecSHA256) || len(rule.CheckIDs) != 1 || rule.CheckIDs[0] != teamVisualPixelCheck || !strings.HasPrefix(rule.SpecRef, "file:") || !teamStringContains(task.InputRefs, rule.SpecRef) {
		return invalid
	}
	path := strings.TrimPrefix(rule.SpecRef, "file:")
	if !teamVisualPixelPath(path) {
		return invalid
	}
	bound := 0
	for _, binding := range task.InputBindings {
		if binding.Key == teamVisualPixelSpecKey && binding.Ref == rule.SpecRef {
			bound++
		}
	}
	if bound != 1 {
		return invalid
	}
	var loaded *dto.TeamContextFile
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.Path != path {
			continue
		}
		if loaded != nil || file.State != "loaded" || file.Digest != rule.SpecSHA256 || TeamBytesDigest([]byte(file.Body)) != rule.SpecSHA256 {
			return invalid
		}
		copy := file
		loaded = &copy
	}
	if loaded == nil {
		return invalid
	}
	if _, err := parseTeamVisualPixelSpec([]byte(loaded.Body)); err != nil {
		return invalid
	}
	return nil
}

// Rule authority belongs to the actual review target, which can differ from
// the artifact owner when a tester replays a lead artist's measurement.
func teamVisualPixelAcceptanceRules(source model.TeamTask, bundle TeamRoleBundle, spec teamVisualPixelSpecFile) ([]teamVisualPixelAcceptanceRule, error) {
	var plan dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(source.Specification), &plan) != nil {
		return nil, teamVisualPixelError("binding_invalid")
	}
	files := []dto.TeamContextFile{}
	for _, input := range bundle.Inputs {
		if input.Key == teamVisualPixelSpecKey && strings.HasPrefix(input.Source, "file:") {
			if input.Source == "file:"+spec.Path && (input.Body != spec.Body || input.Digest != spec.SHA256 || input.State != "loaded") {
				return nil, teamVisualPixelError("spec_missing")
			}
			files = append(files, dto.TeamContextFile{Path: strings.TrimPrefix(input.Source, "file:"), State: input.State, Body: input.Body, Digest: input.Digest})
		}
	}
	rules := []teamVisualPixelAcceptanceRule{}
	for _, rule := range plan.ImageAcceptanceRules {
		if rule.Kind != teamVisualPixelRule || rule.SpecRef != "file:"+spec.Path || rule.SpecSHA256 != spec.SHA256 {
			continue
		}
		if validateTeamVisualPixelAcceptanceRule(plan, dto.TeamContextEnvelope{FileContext: files}, rule) != nil || !teamStringContains(bundle.AcceptanceIDs, rule.AcceptanceID) {
			return nil, teamVisualPixelError("binding_invalid")
		}
		rules = append(rules, teamVisualPixelAcceptanceRule{AcceptanceID: rule.AcceptanceID, Kind: rule.Kind, SpecRef: rule.SpecRef, SpecSHA256: rule.SpecSHA256, CheckIDs: append([]string{}, rule.CheckIDs...)})
	}
	sort.Slice(rules, func(i, j int) bool { return rules[i].AcceptanceID < rules[j].AcceptanceID })
	if len(rules) > 1 {
		return nil, teamVisualPixelError("binding_invalid")
	}
	return rules, nil
}

func deriveTeamVisualPixelAcceptance(tx *gorm.DB, operation model.TeamToolOperation, targetID string) (string, []string, error) {
	if operation.ToolName != teamVisualPixelTool || operation.State != "completed" {
		return "", nil, nil
	}
	input, binding, err := readTeamVisualPixelOperationBinding(tx, operation, false)
	if err != nil {
		return "", nil, err
	}
	facts, err := parseTeamVisualPixelResult([]byte(operation.ResultJSON), *binding, input.Digest)
	if err != nil {
		return "", nil, err
	}
	if binding.Scope.RoleKey != model.TeamRoleRegressionTesting || binding.ReviewTarget == nil || targetID != "" && targetID != binding.ReviewTarget.TaskID || len(binding.AcceptanceRules) == 0 {
		return "", nil, nil
	}
	outcome := ""
	if facts.Status == "equal" {
		outcome = "pass"
	}
	if facts.Status == "different" {
		outcome = "fail"
	}
	if outcome == "" {
		return "", nil, nil
	}
	ids := make([]string, 0, len(binding.AcceptanceRules))
	for _, rule := range binding.AcceptanceRules {
		ids = append(ids, rule.AcceptanceID)
	}
	return outcome, ids, nil
}

// Generic exec claims and older verifier kinds cannot cover this new kind,
// even if they reuse an acceptance ID. No new rule leaves old facts intact.
type teamVisualPixelAcceptanceFilter struct {
	target    model.TeamTask
	exclusive map[string]bool
}

func prepareTeamVisualPixelAcceptanceFilter(target model.TeamTask) (*teamVisualPixelAcceptanceFilter, error) {
	filter := &teamVisualPixelAcceptanceFilter{target: target, exclusive: map[string]bool{}}
	var plan dto.TeamPlannedTask
	// Historical empty/legacy specifications have no new authority. Do not
	// impose a new parser failure on their existing acceptance path.
	if common.Unmarshal([]byte(target.Specification), &plan) != nil {
		return filter, nil
	}
	for _, rule := range plan.ImageAcceptanceRules {
		if rule.Kind == teamVisualPixelRule {
			filter.exclusive[rule.AcceptanceID] = true
		}
	}
	if len(filter.exclusive) > 0 && common.DecodeJsonStrict([]byte(target.Specification), &plan) != nil {
		return nil, teamVisualPixelError("binding_invalid")
	}
	return filter, nil
}

func (filter *teamVisualPixelAcceptanceFilter) factForTarget(tx *gorm.DB, fact TeamRoleEvidenceFact) (TeamRoleEvidenceFact, error) {
	target := filter.target
	if len(fact.VisualPixelComparison) > 0 {
		if fact.Kind != "tool_result" || !strings.HasPrefix(fact.Ref, "operation:") {
			return fact, teamVisualPixelError("result_invalid")
		}
		var operation model.TeamToolOperation
		if err := tx.Where("id = ? AND task_id = ? AND run_id = ?", strings.TrimPrefix(fact.Ref, "operation:"), fact.TaskID, target.RunID).First(&operation).Error; err != nil {
			return fact, err
		}
		if operation.ToolName != teamVisualPixelTool || operation.ResultDigest != fact.Digest {
			return fact, teamVisualPixelError("result_invalid")
		}
		var err error
		fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamVisualPixelAcceptance(tx, operation, target.ID)
		return fact, err
	}
	if len(filter.exclusive) == 0 {
		return fact, nil
	}
	ids := make([]string, 0, len(fact.AcceptanceIDs))
	for _, id := range fact.AcceptanceIDs {
		if !filter.exclusive[id] {
			ids = append(ids, id)
		}
	}
	fact.AcceptanceIDs = ids
	return fact, nil
}

func teamVisualPixelFactsRaw(facts *teamVisualPixelFacts) (json.RawMessage, error) {
	return common.Marshal(facts)
}
