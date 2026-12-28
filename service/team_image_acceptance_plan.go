package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

// This validates a deliberately narrow, explicit plan declaration. It does not
// turn a specification or successful model reply into a passed test. Runtime
// acceptance still needs independently observed and authenticated tool evidence.
func validateTeamImageAcceptancePlan(task dto.TeamPlannedTask, envelope dto.TeamContextEnvelope) error {
	if len(task.ImageAcceptanceRules) == 0 {
		return nil // Historical plans retain their exact semantics and bytes.
	}
	invalid := teamProtocolError("team_image_acceptance_plan_invalid", 422, "machine image acceptance must match the frozen plan specification")
	if len(task.ImageAcceptanceRules) > teamImageVerificationCheckLimit || len(task.AcceptanceIDs) == 0 {
		return invalid
	}
	files := append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...)
	seen := map[string]bool{}
	pixelSpecs := map[string]bool{}
	for _, rule := range task.ImageAcceptanceRules {
		if rule.Kind == teamVisualPixelRule {
			identity := rule.SpecRef + "\x00" + rule.SpecSHA256
			if seen[rule.AcceptanceID] || pixelSpecs[identity] {
				return invalid
			}
			seen[rule.AcceptanceID] = true
			pixelSpecs[identity] = true
			if err := validateTeamVisualPixelAcceptanceRule(task, envelope, rule); err != nil {
				return err
			}
			continue
		}
		if rule.Kind != "machine_image_v1" || seen[rule.AcceptanceID] || !teamStringContains(task.AcceptanceIDs, rule.AcceptanceID) || !teamSHA256Digest(rule.SpecSHA256) ||
			!strings.HasPrefix(rule.SpecRef, "file:") || !teamStringContains(task.InputRefs, rule.SpecRef) {
			return invalid
		}
		seen[rule.AcceptanceID] = true
		path := strings.TrimPrefix(rule.SpecRef, "file:")
		if !validTeamVerificationPath(path) || !strings.HasSuffix(path, ".json") {
			return invalid
		}
		bound := false
		for _, input := range task.InputBindings {
			if input.Ref == rule.SpecRef && teamStringContains([]string{"asset_specification", "visual_specification", "asset_manifest"}, input.Key) {
				bound = true
			}
		}
		if !bound {
			return invalid
		}
		var loaded *dto.TeamContextFile
		for i := range files {
			if files[i].Path != path {
				continue
			}
			if loaded != nil || files[i].State != "loaded" || files[i].Digest != rule.SpecSHA256 || TeamBytesDigest([]byte(files[i].Body)) != rule.SpecSHA256 {
				return invalid
			}
			loaded = &files[i]
		}
		if loaded == nil {
			return invalid
		}
		spec, err := parseTeamImageVerificationSpec([]byte(loaded.Body))
		if err != nil {
			return invalid
		}
		matched := false
		for _, coverage := range spec.Coverage {
			if coverage.AcceptanceID == rule.AcceptanceID && coverage.Kind == rule.Kind && sameTeamImageCheckSet(rule.CheckIDs, coverage.CheckIDs) {
				matched = true
			}
		}
		if !matched {
			return invalid
		}
	}
	return nil
}

func sameTeamImageCheckSet(actual, expected []string) bool {
	if len(actual) == 0 || len(actual) != len(expected) || len(actual) > teamImageVerificationCheckLimit {
		return false
	}
	seen := map[string]bool{}
	for _, id := range actual {
		if seen[id] || !teamStringContains(expected, id) {
			return false
		}
		seen[id] = true
	}
	return true
}

// Returns only the complete explicitly authorized machine coverage for this
// source submission. No authority is inferred from a spec's own coverage list.
// Callers must separately authenticate the review grant and measured results.
func teamImageVerificationMachineAuthority(source model.TeamTask, sourceBundle TeamRoleBundle, binding teamImageVerificationBinding) ([]string, bool) {
	return teamImageVerificationMachineAuthorityAtVersion(source, sourceBundle, binding, binding.PlanVersion)
}

// sourceVersion may differ from the reviewer only after the caller authenticates
// the accepted continuation. The wire binding keeps the real reviewer version.
func teamImageVerificationMachineAuthorityAtVersion(source model.TeamTask, sourceBundle TeamRoleBundle, binding teamImageVerificationBinding, sourceVersion int64) ([]string, bool) {
	if source.ID != binding.Target.TaskID || source.RunID != binding.RunID || source.PlanVersion != sourceVersion ||
		sourceBundle.TaskID != source.ID || sourceBundle.RunID != source.RunID || sourceBundle.Digest != binding.Target.SourceBundleDigest ||
		sourceBundle.InputSnapshotID != binding.SpecOrigin.ContextReceiptID {
		return nil, false
	}
	var task dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(source.Specification), &task) != nil || task.RoleKey != source.RoleKey || len(task.ImageAcceptanceRules) == 0 {
		return nil, false
	}
	contextFiles := []dto.TeamContextFile{}
	byPath := map[string]dto.TeamContextFile{}
	for _, input := range sourceBundle.Inputs {
		if !strings.HasPrefix(input.Source, "file:") {
			continue
		}
		// Derived self policies and review bindings cite the same file but
		// contain authorization metadata, not the file's original bytes.
		// Reconstruct only inputs explicitly bound by the accepted task.
		declared := false
		for _, binding := range task.InputBindings {
			if binding.Key == input.Key && binding.Ref == input.Source {
				declared = true
				break
			}
		}
		if !declared {
			continue
		}
		file := dto.TeamContextFile{Path: strings.TrimPrefix(input.Source, "file:"), State: input.State, Body: input.Body, Digest: input.Digest}
		if previous, exists := byPath[file.Path]; exists {
			if previous != file {
				return nil, false
			}
			continue
		}
		byPath[file.Path] = file
		contextFiles = append(contextFiles, file)
	}
	if validateTeamImageAcceptancePlan(task, dto.TeamContextEnvelope{FileContext: contextFiles}) != nil {
		return nil, false
	}
	spec, err := parseTeamImageVerificationSpec([]byte(binding.Spec.Body))
	if err != nil || binding.SpecOrigin.InputRef != "file:"+binding.Spec.Path || binding.Spec.SHA256 != TeamBytesDigest([]byte(binding.Spec.Body)) || len(binding.CoverageIDs) != len(spec.Coverage) {
		return nil, false
	}
	ids := []string{}
	for i, coverage := range spec.Coverage {
		if binding.CoverageIDs[i] != coverage.AcceptanceID || !teamStringContains(sourceBundle.AcceptanceIDs, coverage.AcceptanceID) {
			return nil, false
		}
		matched := false
		for _, rule := range task.ImageAcceptanceRules {
			if rule.AcceptanceID == coverage.AcceptanceID && rule.SpecRef == binding.SpecOrigin.InputRef && rule.SpecSHA256 == binding.Spec.SHA256 &&
				rule.Kind == coverage.Kind && sameTeamImageCheckSet(rule.CheckIDs, coverage.CheckIDs) {
				matched = true
			}
		}
		if !matched {
			return nil, false
		}
		ids = append(ids, coverage.AcceptanceID)
	}
	return ids, len(ids) > 0
}
