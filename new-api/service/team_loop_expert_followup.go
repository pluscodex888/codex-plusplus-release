package service

import "strings"

const teamLoopExpertFollowupPolicy = "team-loop-independent-expert-followup/v1"

// An independent opinion about a recorded disposition, not a new execution
// permission or an authoritative declaration that the original problem closed.
type teamLoopExpertFollowup struct {
	FindingID       string   `json:"finding_id"`
	InputDigest     string   `json:"input_digest"`
	Judgment        string   `json:"judgment"`
	Reason          string   `json:"reason"`
	CounterEvidence string   `json:"counter_evidence"`
	StopAction      string   `json:"stop_action"`
	MinimalChange   string   `json:"minimal_change"`
	ExitEvidence    string   `json:"exit_evidence"`
	EvidenceRefs    []string `json:"evidence_refs"`
}

func validateTeamLoopExpertFollowups(input teamPatrolCompleteInput, decisions []teamLoopExpertFollowup, quality string) error {
	invalid := teamProtocolError("team_loop_expert_followup_invalid", 422, "independent expert must review exact frozen dispositions and consumer evidence; no closure authority")
	if input.LoopReview == nil || input.LoopReview.ExpertFollowupPolicy == "" {
		// Already frozen work keeps its original contract.
		if len(decisions) != 0 {
			return invalid
		}
		return nil
	}
	frozen := input.LoopReview
	if frozen.ExpertFollowupPolicy != teamLoopExpertFollowupPolicy || len(frozen.Followups) > 8 || len(decisions) != len(frozen.Followups) {
		return invalid
	}
	want := map[string]teamLoopFollowupInput{}
	for _, f := range frozen.Followups {
		if _, exists := want[f.FindingID]; exists {
			return invalid
		}
		want[f.FindingID] = f
	}
	for _, d := range decisions {
		f, ok := want[d.FindingID]
		if !ok || f.Digest != d.InputDigest || len(d.EvidenceRefs) != 1 || d.EvidenceRefs[0] != "goal-patrol:"+input.ReportID {
			return invalid
		}
		switch d.Judgment {
		case "handoff_missing", "diagnosis_needs_revision", "evidence_insufficient":
			if quality == "good" {
				return invalid
			}
		case "continue_observing":
			// A consumer result is only a lead for review. It never closes a finding.
			if quality == "good" && (f.CoverageGap != "" || len(f.Consumers) == 0) {
				return invalid
			}
			if quality == "good" {
				for _, fact := range f.Consumers {
					if fact.Gap != "" || !fact.ModelInputProven || fact.QualifyingResultAt <= 0 || fact.ResultAnchor == "" {
						return invalid
					}
				}
			}
		default:
			return invalid
		}
		for _, value := range []string{d.Reason, d.CounterEvidence, d.StopAction, d.MinimalChange, d.ExitEvidence} {
			if strings.TrimSpace(value) == "" || len(value) > 2048 {
				return invalid
			}
		}
		delete(want, d.FindingID)
	}
	return nil
}

const teamLoopExpertFollowupInstruction = `Independent project workflow reviewer: for EACH loop_review.followups entry return loop_followup_reviews:[{finding_id,input_digest,judgment:handoff_missing|diagnosis_needs_revision|evidence_insufficient|continue_observing,reason,counter_evidence,stop_action,minimal_change,exit_evidence,evidence_refs:[the actual goal-patrol input source]}] in the same expert decision. Review the assistant's adopt/reject/defer disposition against the server-frozen consumer facts and previous follow-up, not merely its summary. Check circular prerequisites, contradictory current states, expanding acceptance scope, and child maintenance activity without parent closure. Identify an alternative explanation or the exact missing counter-evidence. Name the specific repeated action to stop (or explain why none), the smallest change and observable exit at the ORIGINAL node. A plan binding is not consumption; model exposure is not effective repair; a delivered result is not original-node recovery. Missing evidence cannot yield good quality. Never reset the original clock, close the issue, grant execution, require all supervision work before independent business work, or recursively create experts. Preserve the original problem identity.`
