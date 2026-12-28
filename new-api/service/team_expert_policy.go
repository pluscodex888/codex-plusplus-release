package service

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const TeamExpertPolicyVersion = "team-expert/v1"

// All timing, attempt and dependency fields come from persisted server/tool
// records. Feedback is a proposal tied to a stored user turn, not an authority.
type TeamExpertAttempt struct {
	AttemptID          string
	IssueID            string
	AcceptanceVersion  string
	Kind               string // repair, diagnosis; retries/preparation/waits never count
	Hypothesis         string
	ActionRef          string
	CodeVersion        string
	ResultRef          string
	ResultState        string // failed or completed
	EffectiveSeconds   int64
	EnvironmentBlocked bool
	ProgressEvidence   []string
}

type TeamExpertUserTurn struct {
	TurnID string
	Text   string
}

type TeamExpertFeedback = dto.TeamEscalationFeedback

type TeamExpertEscalationInput struct {
	OwnerKey                   string
	ProjectID                  string
	IssueID                    string
	IssueState                 string
	AcceptanceVersion          string
	HasTechnicalEvidence       bool
	CurrentReproductionFailing bool
	Attempts                   []TeamExpertAttempt // oldest to newest persisted order
	UserTurns                  []TeamExpertUserTurn
	Feedback                   []TeamExpertFeedback
	StopRequested              bool
	StopIntentUncertain        bool
	ModelCallsForbidden        bool
	ModificationsForbidden     bool
	ReadOnlyDiagnosisAllowed   bool
	EnvironmentBlock           string
	PendingOperations          []string
	RemainingQuota             int64
	EstimatedExpertQuota       int64
	RemainingModelSteps        int
	RemainingSeconds           int64
	ModelAvailable             bool
	CapabilityCompatible       bool
	ActiveEscalationID         string
	PreviousEscalationID       string
	PreviousEvidenceDigest     string
	CurrentEvidenceDigest      string
	HardProblemEvidenceRef     string
	TrustedEvidenceRefs        []string
}

type TeamExpertDecision struct {
	DiagnosisReassessmentRequired bool                 `json:"diagnosis_reassessment_required,omitempty"`
	FailedRepairAttemptIDs        []string             `json:"failed_repair_attempt_ids,omitempty"`
	PolicyVersion                 string               `json:"policy_version"`
	Action                        string               `json:"action"` // candidate/update_existing/check_evidence/wait/none/stop
	Reason                        string               `json:"reason"`
	ActiveSlotKey                 string               `json:"active_slot_key"`
	CandidateKey                  string               `json:"candidate_key,omitempty"`
	ActiveEscalationID            string               `json:"active_escalation_id,omitempty"`
	AllowedMode                   string               `json:"allowed_mode"`
	ValidFailedAttempts           int                  `json:"valid_failed_attempts"`
	EffectiveSeconds              int64                `json:"effective_seconds"`
	RecentNoProgressRounds        int                  `json:"recent_no_progress_rounds"`
	Feedback                      []TeamExpertFeedback `json:"feedback"`
	InterpretationUncertain       bool                 `json:"interpretation_uncertain"`
}

func EvaluateExpertEscalation(input TeamExpertEscalationInput) (TeamExpertDecision, error) {
	decision := TeamExpertDecision{PolicyVersion: TeamExpertPolicyVersion, Action: "none", Reason: "ordinary_work", AllowedMode: "read_only", Feedback: []TeamExpertFeedback{}}
	if input.OwnerKey == "" || !validTeamIdentifier(input.ProjectID) || !validTeamIdentifier(input.IssueID) || input.AcceptanceVersion == "" {
		return decision, teamProtocolError("team_expert_policy_invalid", 422, "expert evaluation needs a stable owned issue and acceptance baseline")
	}
	decision.ActiveSlotKey = teamScopeKey(input.OwnerKey, input.ProjectID, input.IssueID)
	// These controls are checked before evaluating any emotional signal.
	if input.StopRequested || input.StopIntentUncertain || input.ModelCallsForbidden {
		decision.Action, decision.Reason = "stop", "user_stop"
		return decision, nil
	}
	if input.ModificationsForbidden && !input.ReadOnlyDiagnosisAllowed {
		decision.Action, decision.Reason = "stop", "diagnosis_not_authorized"
		return decision, nil
	}
	if input.RemainingQuota < 0 || input.EstimatedExpertQuota < 0 || input.EstimatedExpertQuota > input.RemainingQuota || input.RemainingModelSteps <= 0 || input.RemainingSeconds <= 0 {
		decision.Action, decision.Reason = "wait", "budget_unavailable"
		return decision, nil
	}
	if input.EnvironmentBlock != "" || len(input.PendingOperations) > 0 {
		decision.Action, decision.Reason = "wait", "environment_or_operations_unresolved"
		return decision, nil
	}
	if input.IssueState != "open" || !input.HasTechnicalEvidence {
		decision.Action, decision.Reason = "check_evidence", "issue_evidence_required"
		return decision, nil
	}
	if !input.ModelAvailable || !input.CapabilityCompatible {
		decision.Action, decision.Reason = "wait", "expert_model_unavailable"
		return decision, nil
	}
	turns := map[string]string{}
	for _, turn := range input.UserTurns {
		if !validTeamIdentifier(turn.TurnID) || !utf8.ValidString(turn.Text) {
			return decision, teamProtocolError("team_expert_policy_invalid", 422, "invalid persisted user feedback turn")
		}
		if previous, ok := turns[turn.TurnID]; ok && previous != turn.Text {
			return decision, teamProtocolError("team_expert_policy_invalid", 422, "feedback turn has conflicting content")
		}
		turns[turn.TurnID] = turn.Text
	}
	early, impatient := false, false
	for _, feedback := range input.Feedback {
		text, exists := turns[feedback.TurnID]
		if !exists || feedback.TargetIssueID != input.IssueID || feedback.StartByte < 0 || feedback.EndByte <= feedback.StartByte || feedback.EndByte > len(text) || text[feedback.StartByte:feedback.EndByte] != feedback.EvidenceSpan || !utf8.ValidString(feedback.EvidenceSpan) {
			continue
		}
		if feedback.Quoted || feedback.InterpretationUncertain || expertFeedbackIsQuoted(text, feedback.StartByte, feedback.EndByte) {
			decision.InterpretationUncertain = true
			continue
		}
		if !teamStringContains([]string{"none", "impatient", "strong", "expert_request"}, feedback.Level) {
			return decision, teamProtocolError("team_expert_policy_invalid", 422, "unknown feedback classification")
		}
		decision.Feedback = append(decision.Feedback, feedback)
		early = early || feedback.Level == "strong" || feedback.Level == "expert_request"
		impatient = impatient || feedback.Level == "impatient"
	}
	seenAttempts, seenActions := map[string]TeamExpertAttempt{}, map[string]bool{}
	failedRepairs := []string{}
	for _, attempt := range input.Attempts {
		if attempt.IssueID != input.IssueID || attempt.AcceptanceVersion != input.AcceptanceVersion || attempt.EnvironmentBlocked || attempt.Kind != "repair" && attempt.Kind != "diagnosis" {
			continue
		}
		if attempt.AttemptID == "" || attempt.Hypothesis == "" || attempt.ActionRef == "" || attempt.CodeVersion == "" || attempt.ResultRef == "" || attempt.ResultState != "failed" && attempt.ResultState != "completed" {
			continue
		}
		if !teamStringContains(input.TrustedEvidenceRefs, attempt.ActionRef) || !teamStringContains(input.TrustedEvidenceRefs, attempt.ResultRef) {
			continue
		}
		if attempt.EffectiveSeconds < 0 || attempt.EffectiveSeconds > math.MaxInt64-decision.EffectiveSeconds {
			return decision, teamProtocolError("team_expert_policy_invalid", 422, "invalid persisted effective duration")
		}
		if previous, exists := seenAttempts[attempt.AttemptID]; exists {
			if previous.ActionRef != attempt.ActionRef || previous.ResultRef != attempt.ResultRef || previous.ResultState != attempt.ResultState || previous.CodeVersion != attempt.CodeVersion {
				return decision, teamProtocolError("team_expert_policy_invalid", 422, "attempt identity has conflicting evidence")
			}
			continue
		}
		seenAttempts[attempt.AttemptID] = attempt
		if seenActions[attempt.ActionRef] {
			continue
		}
		seenActions[attempt.ActionRef] = true
		decision.EffectiveSeconds += attempt.EffectiveSeconds
		if attempt.Kind == "repair" && attempt.ResultState == "failed" {
			decision.ValidFailedAttempts++
		}
		if attempt.Kind == "repair" {
			if attempt.ResultState == "completed" {
				failedRepairs = nil
			} else {
				failedRepairs = append(failedRepairs, attempt.AttemptID)
				if len(failedRepairs) > 2 {
					failedRepairs = failedRepairs[len(failedRepairs)-2:]
				}
			}
		}
		progress := false
		for _, ref := range attempt.ProgressEvidence {
			if teamStringContains(input.TrustedEvidenceRefs, ref) {
				progress = true
				break
			}
		}
		if progress {
			decision.RecentNoProgressRounds = 0
		} else {
			decision.RecentNoProgressRounds++
		}
	}
	if input.CurrentReproductionFailing && len(failedRepairs) == 2 {
		decision.DiagnosisReassessmentRequired = true
		decision.FailedRepairAttemptIDs = failedRepairs
	}
	if input.ActiveEscalationID != "" {
		decision.Action, decision.Reason, decision.ActiveEscalationID = "update_existing", "expert_already_active", input.ActiveEscalationID
		return decision, nil
	}
	if input.PreviousEscalationID != "" && (input.CurrentEvidenceDigest == "" || input.CurrentEvidenceDigest == input.PreviousEvidenceDigest) {
		decision.Action, decision.Reason = "wait", "no_new_evidence"
		return decision, nil
	}
	hardProblem := input.HardProblemEvidenceRef != "" && teamStringContains(input.TrustedEvidenceRefs, input.HardProblemEvidenceRef)
	threshold := decision.DiagnosisReassessmentRequired || input.CurrentReproductionFailing && decision.ValidFailedAttempts >= 3 || decision.EffectiveSeconds >= 1200 && decision.RecentNoProgressRounds >= 2
	if early || hardProblem || threshold {
		if input.CurrentEvidenceDigest == "" {
			decision.Action, decision.Reason = "check_evidence", "issue_evidence_required"
			return decision, nil
		}
		decision.Action, decision.Reason = "candidate", "effective_attempt_threshold"
		if early {
			decision.Reason = "current_user_feedback"
		} else if hardProblem {
			decision.Reason = "verified_technical_complexity"
		} else if decision.DiagnosisReassessmentRequired {
			decision.Reason = "two_ineffective_repairs_reassess_diagnosis"
		}
		decision.CandidateKey = teamScopeKey(decision.ActiveSlotKey, input.CurrentEvidenceDigest, TeamExpertPolicyVersion)
		return decision, nil
	}
	if impatient || decision.InterpretationUncertain {
		decision.Action, decision.Reason = "check_evidence", "clarify_issue_and_progress"
	}
	return decision, nil
}

// A quoted/logged/code span is never direct user frustration. This conservative
// check rejects spans crossing quote boundaries as well as spans inside quotes;
// interpretation outside these syntax forms still needs the explicit flag.
func expertFeedbackIsQuoted(text string, start, end int) bool {
	lineStart := strings.LastIndex(text[:start], "\n") + 1
	line := strings.TrimSpace(text[lineStart:])
	if strings.HasPrefix(line, ">") {
		return true
	}
	code, quoted := false, rune(0)
	for offset, char := range text {
		if offset >= end {
			break
		}
		inside := offset >= start
		if char == '`' {
			code = !code
			if inside {
				return true
			}
			continue
		}
		if code {
			if inside {
				return true
			}
			continue
		}
		if quoted != 0 {
			if inside {
				return true
			}
			if char == quoted {
				quoted = 0
			}
			continue
		}
		switch char {
		case '"':
			quoted = '"'
		case '“':
			quoted = '”'
		case '‘':
			quoted = '’'
		case '「':
			quoted = '」'
		case '『':
			quoted = '』'
		}
		if inside && quoted != 0 {
			return true
		}
	}
	return false
}

type TeamExpertEscalationBundle struct {
	PolicyVersion  string               `json:"policy_version"`
	RoleBundle     *TeamRoleBundle      `json:"role_bundle"`
	IssueID        string               `json:"issue_id"`
	SourceTaskID   string               `json:"source_task_id"`
	Expected       string               `json:"expected"`
	Actual         string               `json:"actual"`
	Impact         string               `json:"impact"`
	Reproduction   string               `json:"reproduction"`
	Attempts       []TeamExpertAttempt  `json:"attempts"`
	EvidenceRefs   []string             `json:"evidence_refs"`
	Feedback       []TeamExpertFeedback `json:"feedback"`
	EvidenceDigest string               `json:"evidence_digest"`
	Digest         string               `json:"digest,omitempty"`
}

func BuildExpertEscalationBundle(role *TeamRoleBundle, evaluation TeamExpertEscalationInput, sourceTaskID, expected, actual, impact, reproduction string) (*TeamExpertEscalationBundle, error) {
	decision, err := EvaluateExpertEscalation(evaluation)
	if err != nil {
		return nil, err
	}
	if role == nil || !role.Ready || role.RoleSnapshot.RoleKey != "technical_expert" || role.ProjectID != evaluation.ProjectID || decision.Action != "candidate" || sourceTaskID == "" || expected == "" || actual == "" || impact == "" || reproduction == "" || len(evaluation.TrustedEvidenceRefs) == 0 {
		return nil, teamProtocolError("team_expert_bundle_invalid", 422, "expert handoff needs a validated issue and actionable actual evidence")
	}
	attempts := []TeamExpertAttempt{}
	for _, attempt := range evaluation.Attempts {
		if attempt.IssueID == evaluation.IssueID {
			attempts = append(attempts, attempt)
		}
	}
	bundle := &TeamExpertEscalationBundle{PolicyVersion: TeamExpertPolicyVersion, RoleBundle: role, IssueID: evaluation.IssueID, SourceTaskID: sourceTaskID, Expected: expected, Actual: actual, Impact: impact, Reproduction: reproduction, Attempts: attempts, EvidenceRefs: evaluation.TrustedEvidenceRefs, Feedback: decision.Feedback, EvidenceDigest: evaluation.CurrentEvidenceDigest}
	body, err := common.Marshal(bundle)
	if err != nil {
		return nil, err
	}
	bundle.Digest, err = TeamJSONDigest(body)
	return bundle, err
}
