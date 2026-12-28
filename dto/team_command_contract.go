package dto

import "encoding/json"

// These are inactive fixed-profile contracts, not a capability advertisement
// or an execution permit. Admission must obtain every binding field from the
// existing authenticated operation, source ACK and independent review bundle.
const TeamCommandTestProfile = "node-json-function/v1"

// Reviewer-owned acceptance is separate from the source task's coverage in
// the original specification. These rules never change that specification.
type TeamCommandAcceptanceRule struct {
	AcceptanceID       string   `json:"acceptance_id"`
	Kind               string   `json:"kind"`
	SpecRef            string   `json:"spec_ref"`
	SpecSHA256         string   `json:"spec_sha256"`
	SourceAcceptanceID string   `json:"source_acceptance_id"`
	CaseIDs            []string `json:"case_ids"`
}

type TeamCommandTestArgs struct {
	PolicyDigest string `json:"policy_digest"`
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	SubmissionID string `json:"submission_id"`
}

type TeamCommandTestCase struct {
	CaseID   string          `json:"case_id"`
	Input    json.RawMessage `json:"input"`
	Expected json.RawMessage `json:"expected"`
}

type TeamCommandTestCoverage struct {
	AcceptanceID string   `json:"acceptance_id"`
	CaseIDs      []string `json:"case_ids"`
}

type TeamCommandTestSpec struct {
	Schema        string                    `json:"schema"`
	RunnerProfile string                    `json:"runner_profile"`
	EntryFileID   string                    `json:"entry_file_id"`
	Export        string                    `json:"export"`
	Cases         []TeamCommandTestCase     `json:"cases"`
	Coverage      []TeamCommandTestCoverage `json:"coverage"`
}

type TeamCommandTestSource struct {
	TaskID       string `json:"task_id"`
	RoleKey      string `json:"role_key"`
	SubmissionID string `json:"submission_id"`
	ReceiptID    string `json:"receipt_id"`
	ResultDigest string `json:"result_digest"`
	BundleDigest string `json:"bundle_digest"`
	FileID       string `json:"file_id"`
	Path         string `json:"path"`
	ArtifactRef  string `json:"artifact_ref"`
	OperationID  string `json:"operation_id"`
	SHA256       string `json:"sha256"`
}

type TeamCommandTestSpecInput struct {
	ContextReceiptID string `json:"context_receipt_id"`
	InputKey         string `json:"input_key"`
	InputRef         string `json:"input_ref"`
	Path             string `json:"path"`
	SHA256           string `json:"sha256"`
	Body             string `json:"body"`
}

// Actual registered identities are supplied by the future authority reader.
// Platform names describe wire facts; neither platform is enabled by this DTO.
type TeamCommandTestRuntime struct {
	Platform                string `json:"platform"`
	CandidateID             string `json:"candidate_id"`
	NodeVersion             string `json:"node_version"`
	NodeSHA256              string `json:"node_sha256"`
	RunnerSHA256            string `json:"runner_sha256"`
	WorkerSHA256            string `json:"worker_sha256"`
	IsolationEvidenceDigest string `json:"isolation_evidence_digest"`
}

type TeamCommandTestBudget struct {
	SpecBytes             int64 `json:"spec_bytes"`
	SourceBytes           int64 `json:"source_bytes"`
	CaseCount             int64 `json:"case_count"`
	ValueBytes            int64 `json:"value_bytes"`
	OutputBytes           int64 `json:"output_bytes"`
	FrameBytes            int64 `json:"frame_bytes"`
	CasePipeBytes         int64 `json:"case_pipe_bytes"`
	CaseMilliseconds      int64 `json:"case_ms"`
	OperationMilliseconds int64 `json:"operation_ms"`
	CleanupMilliseconds   int64 `json:"cleanup_ms"`
	MemoryBytes           int64 `json:"memory_bytes"`
	Processes             int64 `json:"processes"`
	FactsBytes            int64 `json:"facts_bytes"`
}

// Stored as the original operation's VerificationBindingJSON/Digest only after
// a dedicated admission/receipt integration exists. No new journal is defined.
// RunVersion/WorkerEpoch are the existing grant's revision identities; there
// is no invented renewable grant_revision counter.
type TeamCommandTestBinding struct {
	Schema           string                   `json:"schema"`
	RunnerProfile    string                   `json:"runner_profile"`
	OperationID      string                   `json:"operation_id"`
	OperationKey     string                   `json:"operation_key"`
	GrantID          string                   `json:"grant_id"`
	OwnerKey         string                   `json:"owner_key"`
	ProjectID        string                   `json:"project_id"`
	RunID            string                   `json:"run_id"`
	TaskID           string                   `json:"task_id"`
	ReviewerRoleKey  string                   `json:"reviewer_role_key"`
	ClientInstanceID string                   `json:"client_instance_id"`
	WorkspaceID      string                   `json:"workspace_id"`
	WorkspaceEpoch   string                   `json:"workspace_epoch"`
	PlanVersion      int64                    `json:"plan_version"`
	WorkerEpoch      int64                    `json:"worker_epoch"`
	InputSnapshotID  string                   `json:"input_snapshot_id"`
	BundleDigest     string                   `json:"bundle_digest"`
	PolicyDigest     string                   `json:"policy_digest"`
	AdmittedAtMS     int64                    `json:"admitted_at_ms"`
	ExpiresAtMS      int64                    `json:"expires_at_ms"`
	GrantExpiresAtMS int64                    `json:"grant_expires_at_ms"`
	TaskDeadlineMS   int64                    `json:"task_deadline_ms"`
	Source           TeamCommandTestSource    `json:"source"`
	Spec             TeamCommandTestSpecInput `json:"spec"`
	Runtime          TeamCommandTestRuntime   `json:"runtime"`
	Budget           TeamCommandTestBudget    `json:"budget"`
}

type TeamCommandTestWindowsStarted struct {
	PID                   int64    `json:"pid"`
	ProcessCreatedAt100ns string   `json:"process_created_at_100ns"`
	SID                   string   `json:"sid"`
	FilterIDs             []string `json:"filter_ids"`
}

type TeamCommandTestWindowsExit struct {
	PID                 int64 `json:"pid"`
	ExitCode            int64 `json:"exit_code"`
	Terminated          bool  `json:"terminated"`
	ActiveProcesses     int64 `json:"active_processes"`
	NetworkRulesRemoved bool  `json:"network_rules_removed"`
}

type TeamCommandTestWindowsProcess struct {
	Started *TeamCommandTestWindowsStarted `json:"started,omitempty"`
	Exit    *TeamCommandTestWindowsExit    `json:"exit,omitempty"`
}

// Mirrors Linux ownedprocess receipts without manufacturing Windows facts.
type TeamCommandTestLinuxIdentity struct {
	BootID         string `json:"boot_id"`
	PID            int64  `json:"pid"`
	ParentPID      int64  `json:"parent_pid"`
	StartTimeTicks string `json:"start_time_ticks"`
}

type TeamCommandTestLinuxStarted struct {
	Version    int                          `json:"version"`
	BoundaryID string                       `json:"boundary_id"`
	Supervisor TeamCommandTestLinuxIdentity `json:"supervisor"`
	AppServer  TeamCommandTestLinuxIdentity `json:"app_server"`
}

type TeamCommandTestLinuxExit struct {
	Version           int                         `json:"version"`
	BoundaryID        string                      `json:"boundary_id"`
	Started           TeamCommandTestLinuxStarted `json:"started"`
	Reason            string                      `json:"reason"`
	ReapedCount       int64                       `json:"reaped_count"`
	NoChildren        bool                        `json:"no_children"`
	AppServerExitCode *int64                      `json:"app_server_exit_code,omitempty"`
	AppServerSignal   string                      `json:"app_server_signal,omitempty"`
}

type TeamCommandTestLinuxProcess struct {
	Started *TeamCommandTestLinuxStarted `json:"started,omitempty"`
	Exit    *TeamCommandTestLinuxExit    `json:"exit,omitempty"`
}

type TeamCommandTestCaseFact struct {
	CaseID      string `json:"case_id"`
	InputSHA256 string `json:"input_sha256"`
	// RawMessage is compacted by Go's JSON encoder. Keep the exact value bytes
	// in a string so their native SHA survives transport through either client.
	ObservedJSON *string                        `json:"observed_json,omitempty"`
	OutputSHA256 string                         `json:"output_sha256,omitempty"`
	ReplyKind    string                         `json:"reply_kind,omitempty"`
	StartedAtMS  int64                          `json:"started_at_ms"`
	DurationMS   int64                          `json:"duration_ms"`
	Status       string                         `json:"status"`
	ErrorCode    string                         `json:"error_code,omitempty"`
	Windows      *TeamCommandTestWindowsProcess `json:"windows,omitempty"`
	Linux        *TeamCommandTestLinuxProcess   `json:"linux,omitempty"`
}

type TeamCommandTestFacts struct {
	Schema             string                    `json:"schema"`
	OperationID        string                    `json:"operation_id"`
	BindingDigest      string                    `json:"binding_digest"`
	SpecSHA256         string                    `json:"spec_sha256"`
	SourceSHA256       string                    `json:"source_sha256"`
	SnapshotSHA256     string                    `json:"snapshot_sha256,omitempty"`
	SourceFileIdentity string                    `json:"source_file_identity,omitempty"`
	Runtime            TeamCommandTestRuntime    `json:"runtime"`
	SourceRevalidated  bool                      `json:"source_revalidated"`
	RuntimeRevalidated bool                      `json:"runtime_revalidated"`
	Cases              []TeamCommandTestCaseFact `json:"cases"`
	Status             string                    `json:"status"`
}
