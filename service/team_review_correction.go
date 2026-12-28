package service

import (
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamReviewCorrectionKind = "review_decision"
const teamAcceptedReviewReportKind = "accepted_review_report"

func reportCorrectionKind(q dto.TeamReportCorrectionRequest) (string, error) {
	switch q.CorrectionKind {
	case "", "role_result":
		if q.SourceDesignPolicy != "" || q.AcceptedReviewID != "" || q.RejectionCode != "team_role_evidence_required" {
			return "", reportCorrectionDenied()
		}
		return "", nil
	case teamReviewCorrectionKind:
		if q.SourceDesignPolicy != TeamSourceDesignConsumptionV2 || q.AcceptedReviewID != "" || q.RejectionCode != "team_source_acceptance_invalid" {
			return "", reportCorrectionDenied()
		}
	case teamAcceptedReviewReportKind:
		if q.SourceDesignPolicy != TeamSourceDesignConsumptionV2 || !validTeamIdentifier(q.AcceptedReviewID) || q.RejectionCode != "" {
			return "", reportCorrectionDenied()
		}
	default:
		return "", reportCorrectionDenied()
	}
	return q.CorrectionKind, nil
}

// Historical role_result intent bytes stay identical. New explicit kinds and
// their receipt are signed into their own immutable admission identity.
func reportCorrectionIdentity(runID, taskID, clientID, tokenHash string, q dto.TeamReportCorrectionRequest) ([]byte, error) {
	kind, err := reportCorrectionKind(q)
	if err != nil {
		return nil, err
	}
	values := []any{runID, taskID, clientID, q.RecoveryKey, q.OriginalGrantID, q.OriginalModelStepID, q.ReportDigest, q.RejectionCode, q.BundleDigest, q.RunVersion, q.WorkerEpoch, q.TaskRevision, tokenHash}
	if kind != "" {
		values = append(values, kind, q.SourceDesignPolicy, q.AcceptedReviewID)
	}
	return common.Marshal(values)
}

// Revalidate the original completed decision and actual source authority both
// outside and inside the run transaction. A client error string is not proof.
func validateReviewCorrection(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, step model.TeamModelStep, q dto.TeamReportCorrectionRequest) (*TeamReviewDecision, error) {
	kind, err := reportCorrectionKind(q)
	if err != nil || kind == "" {
		return nil, reportCorrectionDenied()
	}
	var decision TeamReviewDecision
	if len(q.OriginalReport) > dto.TeamContextByteBudget || common.DecodeJsonStrict(q.OriginalReport, &decision) != nil || decision.Reason == "" || len(decision.EvidenceRefs) == 0 || decision.Decision != "accept" && decision.Decision != "needs_revision" || !teamStepContainsJSON(step, q.OriginalReport) || step.GrantID != q.OriginalGrantID || step.TaskID != task.ID || step.RunID != run.ID {
		return nil, reportCorrectionDenied()
	}
	if err := validateTeamCompletedStep(tx, step); err != nil {
		return nil, err
	}
	var submission model.TeamRoleSubmission
	var source model.TeamTask
	if tx.Where("id = ? AND run_id = ?", decision.SubmissionID, run.ID).First(&submission).Error != nil || decision.ResultDigest != submission.ResultDigest || tx.Where("id = ? AND run_id = ?", submission.TaskID, run.ID).First(&source).Error != nil {
		return nil, reportCorrectionDenied()
	}
	var spec dto.TeamPlannedTask
	if common.DecodeJsonStrict([]byte(task.Specification), &spec) != nil || len(teamSourceRulesFor(spec, source.ID)) == 0 {
		return nil, reportCorrectionDenied()
	}
	if _, _, err := readTeamReviewSourceBundle(tx, run, task, source); err != nil {
		return nil, err
	}
	var receipt model.TeamSemanticAcceptance
	err = tx.Where("submission_id = ?", submission.ID).First(&receipt).Error
	if kind == teamAcceptedReviewReportKind {
		if err != nil || receipt.ID != q.AcceptedReviewID || receipt.RunID != run.ID || receipt.ReviewTaskID != task.ID || receipt.ModelStepID != step.ID || receipt.DecisionDigest != q.ReportDigest || receipt.Decision != "accept" || decision.Decision != "accept" || source.State != "succeeded" {
			return nil, reportCorrectionDenied()
		}
		// Every assigned target must already be accepted; a report lease cannot
		// skip another review or grant general task/tool execution.
		for _, target := range bundle.ReviewTargets {
			var accepted model.TeamSemanticAcceptance
			if tx.Where("submission_id = ? AND review_task_id = ? AND decision = ?", target.SubmissionID, task.ID, "accept").First(&accepted).Error != nil {
				return nil, reportCorrectionDenied()
			}
		}
		return &decision, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, reportCorrectionDenied()
	}
	legacyErr := validateTeamSourceAcceptanceReview(tx, run, task, source, bundle, submission, decision)
	var protocol *dto.TeamProtocolError
	if !errors.As(legacyErr, &protocol) || protocol.Code != "team_source_acceptance_invalid" || protocol.HTTPStatus != 422 {
		return nil, reportCorrectionDenied()
	}
	return &decision, nil
}

func reportCorrectionAuthority(row model.TeamReportCorrection) *dto.TeamReportCorrectionAuthority {
	a := &dto.TeamReportCorrectionAuthority{Schema: teamReportCorrectionSchema, ID: row.ID, OriginalGrantID: row.OriginalGrantID, OriginalModelStepID: row.OriginalModelStepID, ReportDigest: row.ReportDigest, RejectionCode: row.RejectionCode, Deadline: row.Deadline, State: "ready"}
	if row.Kind != "" {
		a.CorrectionKind, a.SourceDesignPolicy, a.SourceSubmissionID, a.SourceResultDigest, a.AcceptedReviewID = row.Kind, row.SourceDesignPolicy, row.SourceSubmissionID, row.SourceResultDigest, row.AcceptedReviewID
		if row.Kind == teamReviewCorrectionKind {
			a.Schema = "team-review-decision-correction/v1"
		} else {
			a.Schema = "team-accepted-review-report/v1"
		}
	}
	return a
}

func validateStoredReportCorrectionKind(row model.TeamReportCorrection) error {
	q := dto.TeamReportCorrectionRequest{CorrectionKind: row.Kind, SourceDesignPolicy: row.SourceDesignPolicy, AcceptedReviewID: row.AcceptedReviewID, RejectionCode: row.RejectionCode}
	if _, err := reportCorrectionKind(q); err != nil {
		return err
	}
	if row.Kind != "" && (!validTeamIdentifier(row.SourceSubmissionID) || !teamSHA256Digest(row.SourceResultDigest)) {
		return reportCorrectionDenied()
	}
	return nil
}

func validateReviewCorrectionOutput(tx *gorm.DB, run model.TeamRun, task model.TeamTask, step model.TeamModelStep, decision TeamReviewDecision, policy string) error {
	var grant model.TeamGrant
	err := tx.Where("id = ? AND run_id = ? AND task_id = ?", step.GrantID, run.ID, task.ID).First(&grant).Error
	// Legacy terminal validation did not require a report-correction grant.
	// This new check constrains only steps actually using that authority.
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if grant.ReportCorrectionID == "" {
		return nil
	}
	var row model.TeamReportCorrection
	if grant.State != "active" || grant.RunVersion != run.Version || grant.WorkerEpoch != run.WorkerEpoch || tx.Where("id = ?", grant.ReportCorrectionID).First(&row).Error != nil || row.Kind != teamReviewCorrectionKind || row.SourceDesignPolicy != policy || row.SourceSubmissionID != decision.SubmissionID || row.SourceResultDigest != decision.ResultDigest {
		return reportCorrectionDenied()
	}
	if grant.ReportCorrectionSuccessorID != "" {
		// A replacement request consumes its own successor, not the immutable
		// original correction claim. Validate that owning record rather than
		// requiring the completed replacement to overwrite the failed step.
		// This accepts an existing result only; it grants no new execution.
		successor, err := readReportSuccessorTx(tx, grant, run, task, false)
		if err != nil {
			return err
		}
		if successor == nil || successor.State != "consumed" || successor.FirstModelStepID != step.ID || successor.BundleDigest != row.BundleDigest {
			return reportCorrectionDenied()
		}
		return nil
	}
	var claim model.TeamReportCorrectionConsumption
	if tx.Where("id = ? AND model_step_id = ?", row.ID, step.ID).First(&claim).Error != nil {
		return reportCorrectionDenied()
	}
	return nil
}
