package service

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamPatrolInputV2 = "team-goal-patrol-input/v2"
const teamPatrolEvaluationV2 = "team-goal-patrol-evaluation/v2"

var errTeamPatrolPreviousCoverage = errors.New("patrol prior coverage evidence invalid")

type teamPatrolRequirementEvidence struct {
	Ref      string `json:"ref"`
	RunID    string `json:"run_id"`
	Kind     string `json:"kind"`
	BodyJSON string `json:"body_json"`
	SHA256   string `json:"sha256"`
}

type teamPatrolPreviousReview struct {
	Review    dto.TeamPatrolRequirementReview
	ReportID  string
	CreatedAt int64
}

// Only verified immutable v2 reports advance coverage. Pending, failed and
// legacy reports never hide a user turn. Pagination is internal and complete.
func readTeamPatrolPreviousReviews(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport) (map[string]teamPatrolPreviousReview, error) {
	previous := map[string]teamPatrolPreviousReview{}
	var roots []model.TeamGoalPatrolReport
	err := tx.Where("owner_key = ? AND project_id = ? AND run_id = ? AND id <> ?", run.OwnerKey, run.ProjectID, run.ID, report.ID).Where("expert_state = ? OR active_attempt_id <> ''", "completed").Order("id").FindInBatches(&roots, 32, func(_ *gorm.DB, _ int) error {
		for _, root := range roots {
			old, err := effectiveTeamPatrolReport(tx, root)
			if err != nil {
				return err
			}
			if old.ExpertState != "completed" {
				continue
			}
			var input teamPatrolCompleteInput
			if len(old.ExpertInputJSON) == 0 {
				continue
			} // Historical structural-only report.
			if err := common.DecodeJsonStrict([]byte(old.ExpertInputJSON), &input); err != nil {
				return errTeamPatrolPreviousCoverage
			}
			if input.Schema != teamPatrolInputV2 {
				continue
			}
			if validateTeamPatrolCoverageRecord(old, input) != nil {
				return errTeamPatrolPreviousCoverage
			}
			var result TeamGoalPatrolExpertResult
			digest, digestErr := TeamJSONDigest([]byte(old.ExpertResultJSON))
			if input.ReportID != old.ID || input.RunID != run.ID || input.ProjectID != run.ProjectID || input.SessionID != run.SessionID || TeamBytesDigest([]byte(old.ExpertInputJSON)) != old.ExpertInputDigest || digestErr != nil || digest != old.ExpertResultDigest || old.ExpertModelStepID == "" || old.ExpertResponseDigest == "" || common.DecodeJsonStrict([]byte(old.ExpertResultJSON), &result) != nil || result.ReportID != old.ID || validateTeamPatrolRequirementReviews(input, result.EvaluationSchema, result.RequirementsDigest, result.RequirementReviews, result.Quality) != nil {
				return errTeamPatrolPreviousCoverage
			}
			for _, review := range result.RequirementReviews {
				prior, exists := previous[review.RequirementID]
				if !exists || old.CreatedAt > prior.CreatedAt || old.CreatedAt == prior.CreatedAt && old.ID > prior.ReportID {
					previous[review.RequirementID] = teamPatrolPreviousReview{Review: review, ReportID: old.ID, CreatedAt: old.CreatedAt}
				}
			}
		}
		return nil
	}).Error
	return previous, err
}

// The mainline lock also serializes legitimate intake admission. All descendants
// are excluded except directly-owned intake runs with the same physical scope.
type teamPatrolCoverageEntry struct {
	RequirementID  string `json:"requirement_id"`
	InputSHA256    string `json:"input_sha256"`
	HandlingDigest string `json:"handling_digest"`
	ReviewedBy     string `json:"reviewed_by,omitempty"`
	Resolution     string `json:"resolution,omitempty"`
	RequiresReview bool   `json:"requires_review"`
}

func readTeamPatrolRequirements(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport) ([]dto.TeamPatrolRequirement, []teamPatrolRequirementEvidence, []string, error) {
	items, evidence, _, gaps, err := collectTeamPatrolRequirements(tx, run, report)
	return items, evidence, gaps, err
}

// Census scans all accepted IDs locally; the model sees only new, unresolved,
// or relevantly changed originals. Already reviewed unrelated work is not sent.
func collectTeamPatrolRequirements(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport) ([]dto.TeamPatrolRequirement, []teamPatrolRequirementEvidence, []teamPatrolCoverageEntry, []string, error) {
	previous, err := readTeamPatrolPreviousReviews(tx, run, report)
	if errors.Is(err, errTeamPatrolPreviousCoverage) {
		return nil, nil, nil, []string{"previous_requirement_coverage_invalid"}, nil
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var family []model.TeamRun
	familyScope := tx.Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND team_id = ? AND project_id = ? AND session_id = ? AND client_instance_id = ? AND workspace_id = ? AND workspace_epoch = ?", run.OwnerKey, run.UserID, run.AnswerUserID, run.TeamID, run.ProjectID, run.SessionID, run.ClientInstanceID, run.WorkspaceID, run.WorkspaceEpoch)
	if run.ParentRunID != "" || run.WorkstreamKind == "intake" {
		familyScope = familyScope.Where("id = ?", run.ID)
	} else {
		familyScope = familyScope.Where("id = ? OR (parent_run_id = ? AND source_run_id = ? AND workstream_kind = ?)", run.ID, run.ID, run.ID, "intake")
	}
	if err := familyScope.Order("id").Find(&family).Error; err != nil {
		return nil, nil, nil, nil, err
	}
	requirements := []dto.TeamPatrolRequirement{}
	evidence := []teamPatrolRequirementEvidence{}
	census := []teamPatrolCoverageEntry{}
	evidenceSeen := map[string]string{}
	idsSeen := map[string]bool{}
	bytes := 0
	var expectedCount int64
	appendRequirement := func(item dto.TeamPatrolRequirement, facts []teamPatrolRequirementEvidence) error {
		if idsSeen[item.RequirementID] {
			return errors.New("patrol duplicate census identity")
		}
		idsSeen[item.RequirementID] = true
		sort.Slice(facts, func(i, j int) bool { return facts[i].Ref < facts[j].Ref })
		item.EvidenceRefs = []string{}
		for _, fact := range facts {
			item.EvidenceRefs = append(item.EvidenceRefs, fact.Ref)
		}
		raw, e := common.Marshal(facts)
		if e != nil {
			return e
		}
		// Only this turn's frozen relations affect its fingerprint, never root
		// version, unrelated task progress, or the patrol's own execution events.
		handling, e := common.Marshal(map[string]any{"facts_digest": TeamBytesDigest(raw), "turn_kind": item.TurnKind, "target_task_id": item.TargetTaskID, "pending_action_recorded": item.PendingActionRecorded, "missing_evidence": item.MissingEvidence})
		if e != nil {
			return e
		}
		item.HandlingDigest = TeamBytesDigest(handling)
		entry := teamPatrolCoverageEntry{RequirementID: item.RequirementID, InputSHA256: item.InputSHA256, HandlingDigest: item.HandlingDigest, RequiresReview: true}
		item.CoverageReason = "unreviewed"
		if old, ok := previous[item.RequirementID]; ok {
			entry.ReviewedBy, entry.Resolution = old.ReportID, old.Review.Resolution
			if old.Review.InputSHA256 == item.InputSHA256 && old.Review.HandlingDigest == item.HandlingDigest && old.Review.AssistantJudgment == "correct" && (old.Review.Resolution == "resolved" || old.Review.Resolution == "withdrawn") && len(item.MissingEvidence) == 0 && !teamPatrolHandlingUnresolved(facts) {
				entry.RequiresReview = false
			}
			item.CoverageReason = "unresolved_or_changed"
		}
		census = append(census, entry)
		if !entry.RequiresReview {
			return nil
		}
		body, e := common.Marshal(item)
		if e != nil {
			return e
		}
		bytes += len(body)
		for _, fact := range facts {
			if digest, ok := evidenceSeen[fact.Ref]; ok {
				if digest != fact.SHA256 {
					return errors.New("patrol shared evidence changed within snapshot")
				}
				continue
			}
			encoded, e := common.Marshal(fact)
			if e != nil {
				return e
			}
			bytes += len(encoded)
			evidenceSeen[fact.Ref] = fact.SHA256
			evidence = append(evidence, fact)
		}
		if bytes > dto.TeamContextByteBudget {
			return errTeamPatrolRequirementBudget
		}
		requirements = append(requirements, item)
		return nil
	}
	for _, source := range family {
		turnScope := tx.Model(&model.TeamRunTurn{}).Where("run_id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", source.ID, run.OwnerKey, run.ProjectID, run.SessionID)
		var count int64
		if err = turnScope.Count(&count).Error; err != nil {
			break
		}
		expectedCount += count
		var turns []model.TeamRunTurn
		err = turnScope.Order("id").FindInBatches(&turns, 64, func(_ *gorm.DB, _ int) error {
			for _, turn := range turns {
				facts, missing, pending, e := readTeamPatrolTurnEvidence(tx, run, source, turn)
				if e != nil {
					return e
				}
				if len(turn.InputJSON) == 0 || common.ValidateJSONNoDuplicateObjectKeys([]byte(turn.InputJSON)) != nil {
					missing = append(missing, "original_user_input_missing_or_invalid")
				}
				item := dto.TeamPatrolRequirement{RequirementID: "turn:" + turn.ID, RunID: source.ID, TurnID: turn.ID, ReceiptID: turn.InputSnapshotID, ParentTurnID: turn.ParentTurnID, AcceptedAt: turn.CreatedAt, UserInputJSON: string(turn.InputJSON), InputSHA256: TeamBytesDigest([]byte(turn.InputJSON)), TurnKind: turn.TurnKind, TargetTaskID: turn.TargetTaskID, RunState: source.State, PendingActionRecorded: pending, MissingEvidence: missing}
				if e := appendRequirement(item, facts); e != nil {
					return e
				}
			}
			return nil
		}).Error
		if err != nil {
			break
		}
		controlScope := tx.Model(&model.TeamRunEvent{}).Where("run_id = ? AND kind = ?", source.ID, "run.cancel_requested")
		if err = controlScope.Count(&count).Error; err != nil {
			break
		}
		expectedCount += count
		var controls []model.TeamRunEvent
		err = controlScope.Order("id").FindInBatches(&controls, 64, func(_ *gorm.DB, _ int) error {
			for _, event := range controls {
				body, e := common.Marshal(event)
				if e != nil {
					return e
				}
				fact := teamPatrolRequirementEvidence{Ref: fmt.Sprintf("event:%d", event.ID), RunID: source.ID, Kind: "control", BodyJSON: string(body), SHA256: TeamBytesDigest(body)}
				if e := appendRequirement(dto.TeamPatrolRequirement{RequirementID: fmt.Sprintf("control:%d", event.ID), RunID: source.ID, AcceptedAt: event.CreatedAt, TurnKind: "cancel", RunState: source.State, InputSHA256: TeamBytesDigest(nil), MissingEvidence: []string{"original_control_text_not_recorded"}}, []teamPatrolRequirementEvidence{fact}); e != nil {
					return e
				}
			}
			return nil
		}).Error
		if err != nil {
			break
		}
	}
	if errors.Is(err, errTeamPatrolRequirementBudget) {
		return nil, nil, nil, []string{"complete_patrol_input_exceeds_byte_budget"}, nil
	}
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if int64(len(census)) != expectedCount {
		return nil, nil, nil, []string{"requirement_census_incomplete"}, nil
	}
	sort.Slice(requirements, func(i, j int) bool {
		if requirements[i].AcceptedAt != requirements[j].AcceptedAt {
			return requirements[i].AcceptedAt < requirements[j].AcceptedAt
		}
		return requirements[i].RequirementID < requirements[j].RequirementID
	})
	sort.Slice(evidence, func(i, j int) bool { return evidence[i].Ref < evidence[j].Ref })
	sort.Slice(census, func(i, j int) bool { return census[i].RequirementID < census[j].RequirementID })
	return requirements, evidence, census, nil, nil
}

// Expert evaluation cannot make unfinished execution disappear from the next
// census. Its written conclusion remains intact, but closure reuse requires
// terminal handling evidence and no outstanding related work.
func teamPatrolHandlingUnresolved(facts []teamPatrolRequirementEvidence) bool {
	terminal := false
	for _, fact := range facts {
		var state struct {
			State            string `json:"state"`
			VerifiedTerminal bool   `json:"verified_terminal"`
		}
		if common.Unmarshal([]byte(fact.BodyJSON), &state) != nil {
			return true
		}
		switch fact.Kind {
		case "task":
			if state.State != "succeeded" && state.State != "canceled" {
				return true
			}
			terminal = true
		case "classification":
			if state.State != "completed" && state.State != "canceled" {
				return true
			}
			terminal = terminal || state.VerifiedTerminal
		case "operation":
			if state.State != "completed" && state.State != "failed" && state.State != "canceled" && state.State != "aborted" {
				return true
			}
		case "submission":
			if state.State == "proposed" || state.State == "locally_committed" {
				return true
			}
		case "model_step":
			if state.State != "completed" && state.State != "failed" && state.State != "canceled" && state.State != "discarded" {
				return true
			}
		}
	}
	return !terminal
}

func teamPatrolRequirementsDigest(items []dto.TeamPatrolRequirement) string {
	if items == nil {
		items = []dto.TeamPatrolRequirement{}
	}
	body, _ := common.Marshal(items)
	return TeamBytesDigest(body)
}

func validateTeamPatrolCoverageRecord(report model.TeamGoalPatrolReport, input teamPatrolCompleteInput) error {
	if input.Schema == "team-goal-patrol-input/v1" {
		return nil
	}
	invalid := teamProtocolError("team_patrol_coverage_invalid", 422, "patrol local census does not match frozen review coverage")
	var census []teamPatrolCoverageEntry
	if input.Schema != teamPatrolInputV2 || !teamSHA256Digest(input.CoverageDigest) || input.CoverageDigest != report.ExpertCoverageDigest || TeamBytesDigest([]byte(report.ExpertCoverageJSON)) != input.CoverageDigest || common.DecodeJsonStrict([]byte(report.ExpertCoverageJSON), &census) != nil || len(census) != input.CoverageCount || input.CoverageCount != len(input.Requirements)+input.ReusedCoverageCount {
		return invalid
	}
	required := map[string]dto.TeamPatrolRequirement{}
	for _, item := range input.Requirements {
		required[item.RequirementID] = item
	}
	seen := map[string]bool{}
	for _, entry := range census {
		if seen[entry.RequirementID] {
			return invalid
		}
		seen[entry.RequirementID] = true
		if entry.RequiresReview {
			item, ok := required[entry.RequirementID]
			if !ok || item.InputSHA256 != entry.InputSHA256 || item.HandlingDigest != entry.HandlingDigest {
				return invalid
			}
			delete(required, entry.RequirementID)
		} else if !validTeamIdentifier(entry.ReviewedBy) || entry.Resolution != "resolved" && entry.Resolution != "withdrawn" {
			return invalid
		}
	}
	if len(required) != 0 {
		return invalid
	}
	return nil
}

func validateTeamPatrolFrozenRequirements(input teamPatrolCompleteInput) error {
	invalid := teamProtocolError("team_patrol_coverage_invalid", 422, "patrol frozen requirements are incomplete")
	if validateTeamPatrolProgress(input) != nil {
		return invalid
	}
	if input.Schema == "team-goal-patrol-input/v1" {
		if len(input.Requirements) != 0 || input.RequirementsDigest != "" || len(input.RequirementEvidence) != 0 || input.CoverageDigest != "" || input.CoverageCount != 0 || input.ReusedCoverageCount != 0 {
			return invalid
		}
		return nil
	}
	if input.Schema != teamPatrolInputV2 || input.RequirementsDigest != teamPatrolRequirementsDigest(input.Requirements) {
		return invalid
	}
	refs := map[string]teamPatrolRequirementEvidence{}
	for _, evidence := range input.RequirementEvidence {
		if _, ok := refs[evidence.Ref]; ok {
			return invalid
		}
		if evidence.Ref == "" || evidence.RunID == "" || evidence.SHA256 != TeamBytesDigest([]byte(evidence.BodyJSON)) {
			return invalid
		}
		refs[evidence.Ref] = evidence
	}
	seen := map[string]bool{}
	for _, item := range input.Requirements {
		if seen[item.RequirementID] || !validTeamIdentifier(item.RequirementID) || item.InputSHA256 != TeamBytesDigest([]byte(item.UserInputJSON)) || !teamSHA256Digest(item.HandlingDigest) || len(item.EvidenceRefs) == 0 {
			return invalid
		}
		seen[item.RequirementID] = true
		for _, ref := range item.EvidenceRefs {
			if evidence, ok := refs[ref]; !ok || evidence.RunID != item.RunID && evidence.RunID != input.RunID {
				return invalid
			}
		}
	}
	return nil
}

func validateTeamPatrolRequirementReviews(input teamPatrolCompleteInput, schema, digest string, reviews []dto.TeamPatrolRequirementReview, quality string) error {
	invalid := teamProtocolError("team_patrol_coverage_invalid", 422, "patrol evaluation must review every frozen requirement with matching evidence")
	if input.ProgressSnapshot != nil && input.ProgressSnapshot.Coverage != "complete" && quality == "good" {
		return invalid
	}
	if input.Schema != teamPatrolInputV2 {
		if input.Schema != "team-goal-patrol-input/v1" || schema != "" && schema != "team-goal-patrol-evaluation/v1" || digest != "" || len(reviews) != 0 {
			return invalid
		}
		return nil
	}
	if validateTeamPatrolFrozenRequirements(input) != nil || schema != teamPatrolEvaluationV2 || digest != input.RequirementsDigest || len(reviews) != len(input.Requirements) {
		return invalid
	}
	items := map[string]dto.TeamPatrolRequirement{}
	for _, item := range input.Requirements {
		if _, exists := items[item.RequirementID]; exists {
			return invalid
		}
		items[item.RequirementID] = item
	}
	for _, review := range reviews {
		item, ok := items[review.RequirementID]
		if !ok {
			return invalid
		}
		delete(items, review.RequirementID)
		if review.InputSHA256 != item.InputSHA256 || review.HandlingDigest != item.HandlingDigest || strings.TrimSpace(review.Reason) == "" || len(review.Reason) > 8192 || len(review.EvidenceRefs) == 0 {
			return invalid
		}
		if !containsTeamString([]string{"correct", "missed", "misclassified", "misdispatched", "pending", "insufficient_evidence"}, review.AssistantJudgment) || !containsTeamString([]string{"resolved", "pending", "failed", "withdrawn", "unknown"}, review.Resolution) {
			return invalid
		}
		if len(item.MissingEvidence) != 0 && (review.AssistantJudgment != "insufficient_evidence" || review.Resolution != "unknown") {
			return invalid
		}
		needsCorrection := review.AssistantJudgment != "correct" || review.Resolution == "failed" || review.Resolution == "unknown"
		if needsCorrection && (review.CorrectionOwner != model.TeamRoleAssistant || strings.TrimSpace(review.CorrectionAction) == "" || len(review.CorrectionAction) > 8192) {
			return invalid
		}
		if review.CorrectionOwner != "" && review.CorrectionOwner != model.TeamRoleAssistant {
			return invalid
		}
		if quality == "good" && (review.AssistantJudgment != "correct" || review.Resolution != "resolved" && review.Resolution != "withdrawn" && !(review.Resolution == "pending" && item.PendingActionRecorded)) {
			return invalid
		}
		seen := map[string]bool{}
		for _, ref := range review.EvidenceRefs {
			if seen[ref] || !containsTeamString(item.EvidenceRefs, ref) {
				return invalid
			}
			seen[ref] = true
		}
	}
	return nil
}
