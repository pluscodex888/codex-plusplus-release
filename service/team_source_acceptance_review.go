package service

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// A completed independent model terminal is checked by AcceptRoleReview. This
// validator separately proves the exact documents, source and machine facts it
// reviewed. Neither an arbitrary reason nor a file pass can substitute for it.
func validateTeamSourceAcceptanceReview(tx *gorm.DB, run model.TeamRun, review, source model.TeamTask, bundle TeamRoleBundle, submission model.TeamRoleSubmission, decision TeamReviewDecision) error {
	return validateTeamSourceAcceptanceReviewWithConsumption(tx, run, review, source, bundle, submission, decision, nil)
}

func validateTeamSourceAcceptanceReviewWithConsumption(tx *gorm.DB, run model.TeamRun, review, source model.TeamTask, bundle TeamRoleBundle, submission model.TeamRoleSubmission, decision TeamReviewDecision, compatibility *teamSourceDesignCompatibilityProof) error {
	rules, err := teamSourceAcceptanceAuthority(tx, run, review, bundle, source)
	if err != nil {
		return err
	}
	if len(rules) == 0 || len(decision.CriterionReviews) != len(rules) || source.ResultDigest != submission.ResultDigest || decision.ResultDigest != submission.ResultDigest || decision.SubmissionID != submission.ID {
		return teamSourceAcceptanceInvalid()
	}
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || string(source.ResultJSON) != string(submission.ResultJSON) {
		return teamSourceAcceptanceInvalid()
	}
	var result dto.TeamRoleResult
	if common.DecodeJsonStrict([]byte(submission.ResultJSON), &result) != nil || result.TaskID != source.ID || result.Outcome != "delivered" {
		return teamSourceAcceptanceInvalid()
	}
	sourceBundle, _, err := readTeamReviewSourceBundle(tx, run, review, source)
	if err != nil {
		return err
	}
	if compatibility != nil {
		inputs := []dto.TeamSourceDesignInput{}
		seen := map[string]string{}
		for _, rule := range rules {
			for _, input := range rule.DesignInputs {
				if digest, exists := seen[input.InputRef]; exists {
					if digest != input.InputSHA256 {
						return teamSourceAcceptanceInvalid()
					}
					continue
				}
				seen[input.InputRef] = input.InputSHA256
				inputs = append(inputs, input)
			}
		}
		// Hash and parse each original request once per validation, sharing the
		// immutable input proof across all mapped criteria and design documents.
		sourceInputs, err := teamDesignInputsModelConsumption(tx, run, source, *sourceBundle, submission.ModelStepID, []byte(submission.ResultJSON), inputs)
		if err != nil {
			return err
		}
		reviewBytes, err := common.Marshal(decision)
		if err != nil {
			return err
		}
		reviewInputs, err := teamDesignInputsModelConsumption(tx, run, review, bundle, compatibility.ReviewModelStepID, reviewBytes, inputs)
		if err != nil {
			return err
		}
		compatibility.Inputs = append(sourceInputs, reviewInputs...)
	}
	sourceFacts, err := teamRoleFacts(tx, source, *sourceBundle)
	if err != nil {
		return err
	}
	artifacts := map[string]bool{}
	for _, deliverable := range result.Deliverables {
		for _, fact := range sourceFacts {
			if fact.Ref == deliverable.ArtifactRef && fact.Digest == deliverable.Digest && fact.TaskID == source.ID && fact.Source == "tool_journal" && fact.Kind == "artifact" && fact.State == "completed" && teamSHA256Digest(fact.Digest) {
				artifacts[fact.Ref] = true
			}
		}
	}
	artifactOperations := map[string]bool{}
	if compatibility != nil {
		for _, evidence := range result.Evidence {
			if evidence.Source != "tool_journal" || !strings.HasPrefix(evidence.ActualResultRef, "operation:") {
				continue
			}
			id := strings.TrimPrefix(evidence.ActualResultRef, "operation:")
			var operation model.TeamToolOperation
			if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", id, run.ID, source.ID, "completed").First(&operation).Error != nil || operation.ResultDigest != evidence.Version {
				continue
			}
			for ref := range artifacts {
				if strings.HasPrefix(ref, "artifact:"+id+":") {
					artifactOperations[evidence.ActualResultRef] = true
				}
			}
		}
	}
	// Design reads need not be listed as product deliverables. A report may
	// cite the actual read operation instead; bind it to that exact input path
	// and journal-derived artifact digest, never to the model's description.
	designReads := map[string]map[string]bool{}
	for _, evidence := range result.Evidence {
		if evidence.Source != "tool_journal" || !strings.HasPrefix(evidence.ActualResultRef, "operation:") {
			continue
		}
		var op model.TeamToolOperation
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", strings.TrimPrefix(evidence.ActualResultRef, "operation:"), run.ID, source.ID, "completed").First(&op).Error != nil || op.ToolName != "read_file" || op.ResultDigest != evidence.Version {
			continue
		}
		for _, fact := range sourceFacts {
			prefix := "artifact:" + op.ID + ":"
			path := strings.TrimPrefix(fact.Ref, prefix)
			if strings.HasPrefix(fact.Ref, prefix) && validTeamVerificationPath(path) && fact.TaskID == source.ID && fact.Kind == "artifact" && fact.State == "completed" && fact.Source == "tool_journal" && teamSHA256Digest(fact.Digest) {
				request, _ := common.Marshal(map[string]string{"path": path})
				requestDigest, _ := TeamJSONDigest(request)
				if op.RequestJSON != nil {
					var recorded struct {
						Path string `json:"path"`
					}
					actualDigest, e := TeamJSONDigest([]byte(*op.RequestJSON))
					if e != nil || actualDigest != op.RequestDigest || common.Unmarshal([]byte(*op.RequestJSON), &recorded) != nil || recorded.Path != path {
						continue
					}
				} else if requestDigest != op.RequestDigest {
					continue
				}
				key := "file:" + path + ":" + fact.Digest
				if designReads[key] == nil {
					designReads[key] = map[string]bool{}
				}
				designReads[key][evidence.ActualResultRef], designReads[key][fact.Ref] = true, true
			}
		}
	}
	actual, err := teamRoleFacts(tx, review, bundle)
	if err != nil {
		return err
	}
	verification := map[string]TeamRoleEvidenceFact{}
	for _, fact := range actual {
		if !fact.TaskFileVerification || fact.Kind != "tool_result" || fact.TaskID != review.ID {
			continue
		}
		fact, err = teamTaskFileFactForTarget(tx, fact, source.ID)
		if err != nil {
			return err
		}
		if fact.State == "completed" && (fact.TestOutcome == "pass" || fact.TestOutcome == "fail") {
			verification[fact.Ref] = fact
		}
	}
	// A source-design review may cite more than the design-file read itself:
	// the source report can preserve historical operation/artifact provenance,
	// while the independent reviewer supplies the current verification result.
	// Keep these references in the source task's own journal and the review
	// task's completed verification facts; never accept an arbitrary string.
	sourceProvenance := map[string]bool{}
	for _, evidence := range result.Evidence {
		if evidence.Source != "tool_journal" || !strings.HasPrefix(evidence.ActualResultRef, "operation:") {
			continue
		}
		operationID := strings.TrimPrefix(evidence.ActualResultRef, "operation:")
		var operation model.TeamToolOperation
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", operationID, run.ID, source.ID, "completed").First(&operation).Error != nil || operation.ResultDigest != evidence.Version {
			continue
		}
		sourceProvenance[evidence.ActualResultRef] = true
		for _, fact := range sourceFacts {
			if strings.HasPrefix(fact.Ref, "artifact:"+operationID+":") && fact.TaskID == source.ID && fact.Kind == "artifact" && fact.Source == "tool_journal" && fact.State == "completed" && teamSHA256Digest(fact.Digest) {
				sourceProvenance[fact.Ref] = true
			}
		}
	}
	byID := map[string]TeamCriterionReview{}
	for _, item := range decision.CriterionReviews {
		if _, duplicate := byID[item.AcceptanceID]; duplicate || (item.Verdict != "pass" && item.Verdict != "fail") || strings.TrimSpace(item.Reason) == "" || len(item.Reason) > 8000 {
			return teamSourceAcceptanceInvalid()
		}
		byID[item.AcceptanceID] = item
	}
	allRefs := map[string]bool{}
	failed := false
	for _, rule := range rules {
		item, ok := byID[rule.AcceptanceID]
		if !ok || rule.SourceSubmissionID != submission.ID || rule.SourceResultDigest != submission.ResultDigest {
			return teamSourceAcceptanceInvalid()
		}
		failed = failed || item.Verdict == "fail"
		if rule.FileRule != nil {
			if len(item.EvidenceRefs) == 0 || len(item.EvidenceRefs) > 32 {
				return teamSourceAcceptanceInvalid()
			}
			seen := map[string]bool{}
			for _, ref := range item.EvidenceRefs {
				fact, exists := verification[ref]
				if seen[ref] || !exists || !teamStringContains(fact.AcceptanceIDs, rule.AcceptanceID) || item.Verdict == "pass" && fact.TestOutcome != "pass" {
					return teamSourceAcceptanceInvalid()
				}
				seen[ref], allRefs[ref] = true, true
			}
		} else if len(item.EvidenceRefs) != 0 {
			return teamSourceAcceptanceInvalid()
		}
		if len(item.DesignEvidence) != len(rule.DesignInputs) {
			return teamSourceAcceptanceInvalid()
		}
		seenDesign := map[string]bool{}
		for _, evidence := range item.DesignEvidence {
			if seenDesign[evidence.InputRef] || strings.TrimSpace(evidence.Assessment) == "" || len(evidence.Assessment) > 16000 || len(evidence.SourceEvidenceRefs) == 0 || len(evidence.SourceEvidenceRefs) > 32 {
				return teamSourceAcceptanceInvalid()
			}
			seenDesign[evidence.InputRef] = true
			matched := false
			for _, expected := range rule.DesignInputs {
				if expected.InputRef == evidence.InputRef && expected.InputSHA256 == evidence.InputSHA256 {
					if _, err = teamSourceDesignBody(bundle, expected); err != nil {
						return err
					}
					if _, err = teamSourceDesignBody(*sourceBundle, expected); err != nil {
						return err
					}
					matched = true
				}
			}
			if !matched {
				return teamSourceAcceptanceInvalid()
			}
			seenSource := map[string]bool{}
			designRead := false
			productEvidence := false
			for _, ref := range evidence.SourceEvidenceRefs {
				matchesRead := designReads[evidence.InputRef+":"+evidence.InputSHA256][ref]
				matchesProduct := artifacts[ref] || compatibility != nil && artifactOperations[ref]
				reviewerFact, reviewerExists := verification[ref]
				matchesReviewer := compatibility != nil && reviewerExists && teamStringContains(item.EvidenceRefs, ref) && teamStringContains(reviewerFact.AcceptanceIDs, rule.AcceptanceID) && (item.Verdict != "pass" || reviewerFact.TestOutcome == "pass")
				matchesHistorical := compatibility != nil && sourceProvenance[ref]
				if (!matchesProduct && !matchesRead && !matchesReviewer && !matchesHistorical) || seenSource[ref] {
					return teamSourceAcceptanceInvalid()
				}
				seenSource[ref] = true
				designRead = designRead || matchesRead
				productEvidence = productEvidence || matchesProduct
			}
			if !designRead {
				if compatibility == nil || !productEvidence {
					return teamSourceAcceptanceInvalid()
				}
				required := dto.TeamSourceDesignInput{InputRef: evidence.InputRef, InputSHA256: evidence.InputSHA256}
				if !compatibility.hasInput(source.ID, submission.ModelStepID, required) || !compatibility.hasInput(review.ID, compatibility.ReviewModelStepID, required) {
					return teamSourceAcceptanceInvalid()
				}
			}
			allRefs[evidence.InputRef] = true
		}
	}
	if (decision.Decision == "accept") == failed || len(decision.EvidenceRefs) != len(allRefs) {
		return teamSourceAcceptanceInvalid()
	}
	seen := map[string]bool{}
	for _, ref := range decision.EvidenceRefs {
		if !allRefs[ref] || seen[ref] {
			return teamSourceAcceptanceInvalid()
		}
		seen[ref] = true
	}
	return nil
}
