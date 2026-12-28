package dto

// Transport progress is separate from the project's business acceptance.
type TeamProjectRecordStatus struct {
	ProjectRecords            *TeamProjectUnifiedRecordStatus `json:"project_records,omitempty"`
	SchemaVersion             string                          `json:"schema_version"`
	ProjectID                 string                          `json:"project_id"`
	Scope                     string                          `json:"scope"`
	Available                 bool                            `json:"available"`
	UnavailableReason         *string                         `json:"unavailable_reason"`
	Stage                     string                          `json:"stage"`
	CaptureID                 *string                         `json:"capture_id"`
	DataVersion               *string                         `json:"data_version"`
	CapturedAt                *int64                          `json:"captured_at"`
	FactPages                 *int64                          `json:"fact_pages"`
	FactRows                  *int64                          `json:"fact_rows"`
	ExecutionPages            *int64                          `json:"execution_pages"`
	PublishedSteps            *int64                          `json:"published_steps"`
	GitCommit                 *string                         `json:"git_commit"`
	VerifiedAt                *int64                          `json:"verified_at"`
	FailureCode               *string                         `json:"failure_code"`
	NextRetryAt               *int64                          `json:"next_retry_at"`
	LastCheckedAt             *int64                          `json:"last_checked_at"`
	PreviousVerifiedCaptureID *string                         `json:"previous_verified_capture_id"`
	PreviousVerifiedCommit    *string                         `json:"previous_verified_commit"`
}

// Captured records are not a guarantee that all project documents were imported.
type TeamProjectUnifiedRecordStatus struct {
	Restoration               *TeamProjectRestorationStatus `json:"restoration,omitempty"`
	Scope                     string                        `json:"scope"`
	CaptureID                 *string                       `json:"capture_id"`
	Stage                     string                        `json:"stage"`
	PendingCaptures           int64                         `json:"pending_captures"`
	ReviewCaptures            int64                         `json:"review_captures"`
	PublishedSteps            *int64                        `json:"published_steps"`
	AuditedSteps              *int64                        `json:"audited_steps"`
	FailureCount              *int64                        `json:"failure_count"`
	FailureCode               *string                       `json:"failure_code"`
	NextRetryAt               *int64                        `json:"next_retry_at"`
	GitCommit                 *string                       `json:"git_commit"`
	VerifiedAt                *int64                        `json:"verified_at"`
	PreviousVerifiedCaptureID *string                       `json:"previous_verified_capture_id"`
	PreviousVerifiedCommit    *string                       `json:"previous_verified_commit"`
	PreviousFailureCode       *string                       `json:"previous_failure_code"`
}

// Restoration indexing is independent of a verified Git publication and of
// actually restored document bytes. These are read-only review references.
type TeamProjectRestorationStatus struct {
	PendingVersions int64                        `json:"pending_versions"`
	ReviewVersions  int64                        `json:"review_versions"`
	Current         *TeamProjectRestorationItem  `json:"current"`
	ReviewItems     []TeamProjectRestorationItem `json:"review_items"`
	MoreReviews     bool                         `json:"more_reviews"`
}

type TeamProjectRestorationItem struct {
	CaptureID      string  `json:"capture_id"`
	PublicationID  string  `json:"publication_id"`
	Revision       int64   `json:"revision"`
	Stage          string  `json:"stage"`
	CompletedSteps *int64  `json:"completed_steps"`
	TotalSteps     int64   `json:"total_steps"`
	FailureCount   int64   `json:"failure_count"`
	FailureCode    *string `json:"failure_code"`
	NextRetryAt    *int64  `json:"next_retry_at"`
}
