package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// The assistant cites an accepted review, not a new execution of its source's
// tests. Only the frozen target and this assistant's durable acceptance expose
// these facts. Internal tool journals are not revalidated by the final report.
func teamAssistantAcceptedReportEvidence(tx *gorm.DB, task model.TeamTask, bundle TeamRoleBundle) ([]TeamRoleEvidenceFact, string, error) {
	facts := []TeamRoleEvidenceFact{}
	receipts := []any{}
	if task.RoleKey != model.TeamRoleAssistant || bundle.ActivityKind != "handoff" {
		return facts, "", nil
	}
	invalid := teamProtocolError("team_accepted_report_evidence_invalid", 409, "accepted review evidence changed before final report")
	seen := map[string]TeamRoleEvidenceFact{}
	for _, target := range bundle.ReviewTargets {
		if target.RoleKey != model.TeamRoleRegressionTesting {
			continue
		}
		var accepted model.TeamSemanticAcceptance
		err := tx.Where("run_id = ? AND submission_id = ? AND review_task_id = ? AND decision = ?", task.RunID, target.SubmissionID, task.ID, "accept").First(&accepted).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, "", err
		}
		var submission model.TeamRoleSubmission
		if tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", target.SubmissionID, task.RunID, target.TaskID, "accepted").First(&submission).Error != nil || submission.ResultDigest != target.ResultDigest {
			return nil, "", invalid
		}
		var decision TeamReviewDecision
		if common.DecodeJsonStrict([]byte(accepted.EvidenceJSON), &decision) != nil || decision.SubmissionID != target.SubmissionID || decision.ResultDigest != target.ResultDigest || decision.Decision != "accept" {
			return nil, "", invalid
		}
		digest, e := TeamJSONDigest([]byte(accepted.EvidenceJSON))
		if e != nil || digest != accepted.DecisionDigest {
			return nil, "", invalid
		}
		digest, e = TeamJSONDigest([]byte(submission.ResultJSON))
		if e != nil || digest != target.ResultDigest {
			return nil, "", invalid
		}
		digest, e = TeamJSONDigest(target.Result)
		if e != nil || digest != target.ResultDigest {
			return nil, "", invalid
		}
		receipts = append(receipts, []string{accepted.ID, accepted.DecisionDigest, accepted.ModelStepID, submission.ID, submission.ResultDigest})
		for _, source := range target.Evidence {
			if !teamStringContains(decision.EvidenceRefs, source.Ref) {
				continue
			}
			if source.TaskID != target.TaskID || source.State != "completed" || source.Ref == "" || source.Source == "" || source.Version == "" || source.Digest == "" {
				return nil, "", invalid
			}
			fact := TeamRoleEvidenceFact{TaskID: task.ID, InputSnapshotID: bundle.InputSnapshotID, Ref: source.Ref, Source: source.Source, Version: source.Version, Digest: source.Digest, Kind: "accepted_review", State: "completed"}
			if prior, ok := seen[fact.Ref]; ok {
				if prior.Source != fact.Source || prior.Version != fact.Version || prior.Digest != fact.Digest {
					return nil, "", invalid
				}
				continue
			}
			seen[fact.Ref] = fact
			facts = append(facts, fact)
		}
	}
	raw, err := common.Marshal(receipts)
	if err != nil {
		return nil, "", err
	}
	return facts, TeamBytesDigest(raw), nil
}
