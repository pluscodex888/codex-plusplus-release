package dto

import "encoding/json"

// TeamReportCorrectionRequest asks for one new report, never re-execution of
// the original assignment or a replacement of its frozen inputs.
type TeamReportCorrectionRequest struct {
	CorrectionKind      string          `json:"correction_kind,omitempty"`
	SourceDesignPolicy  string          `json:"source_design_policy,omitempty"`
	AcceptedReviewID    string          `json:"accepted_review_id,omitempty"`
	RecoveryKey         string          `json:"recovery_key"`
	OriginalGrantID     string          `json:"original_grant_id"`
	OriginalGrantToken  string          `json:"original_grant_token"`
	OriginalModelStepID string          `json:"original_model_step_id"`
	OriginalReport      json.RawMessage `json:"original_report"`
	ReportDigest        string          `json:"report_digest"`
	RejectionCode       string          `json:"rejection_code"`
	BundleDigest        string          `json:"bundle_digest"`
	RunVersion          int64           `json:"run_version"`
	WorkerEpoch         int64           `json:"worker_epoch"`
	TaskRevision        int64           `json:"task_revision"`
	ResumeGrantID       string          `json:"resume_grant_id,omitempty"`
	ResumeGrantToken    string          `json:"resume_grant_token,omitempty"`
}

type TeamReportCorrectionAuthority struct {
	Schema              string `json:"schema"`
	ID                  string `json:"id"`
	OriginalGrantID     string `json:"original_grant_id"`
	OriginalModelStepID string `json:"original_model_step_id"`
	ReportDigest        string `json:"report_digest"`
	RejectionCode       string `json:"rejection_code"`
	Deadline            int64  `json:"deadline"`
	State               string `json:"state"`
	CorrectionKind      string `json:"correction_kind,omitempty"`
	SourceDesignPolicy  string `json:"source_design_policy,omitempty"`
	SourceSubmissionID  string `json:"source_submission_id,omitempty"`
	SourceResultDigest  string `json:"source_result_digest,omitempty"`
	AcceptedReviewID    string `json:"accepted_review_id,omitempty"`
}
