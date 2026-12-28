package dto

// TeamGrantRecoveryBinding is journaled with the original grant request. Its
// task revision is the dispatch admission revision, before grant issuance.
type TeamGrantRecoveryBinding struct {
	SessionID      string `json:"session_id"`
	WorkspaceEpoch string `json:"workspace_epoch"`
	RunVersion     int64  `json:"run_version"`
	WorkerEpoch    int64  `json:"worker_epoch"`
	TaskRevision   int64  `json:"task_revision"`
	BundleDigest   string `json:"bundle_digest"`
}

// TeamGrantRecoveryDescriptor is an observation, never an execution grant or
// proof that an earlier worker/tool stopped. Renewal is a separate request.
// It deliberately contains neither bearer secret nor executable tool scope.
type TeamGrantRecoveryDescriptor struct {
	ExecutionLifetime   *TeamRoleLifetime `json:"execution_lifetime,omitempty"`
	ServerNow           int64             `json:"server_now,omitempty"`
	Schema              string            `json:"schema"`
	GrantID             string            `json:"grant_id"`
	DispatchID          string            `json:"dispatch_id"`
	RunID               string            `json:"run_id"`
	TaskID              string            `json:"task_id"`
	ClientInstanceID    string            `json:"client_instance_id"`
	ExpiresAt           int64             `json:"expires_at"`
	ExecutionAuthorized bool              `json:"execution_authorized"`
	RenewalRequired     bool              `json:"renewal_required"`
	TeamGrantRecoveryBinding
}
