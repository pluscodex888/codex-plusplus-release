package model

type TeamRun struct {
	ID           string `gorm:"primaryKey;size:64"`
	OwnerKey     string `gorm:"size:64;index"`
	UserID       int    `gorm:"index;index:idx_team_usage_owner,priority:1"`
	AnswerUserID string `gorm:"size:128"`
	TeamID       int64  `gorm:"index;index:idx_team_usage_owner,priority:2"`
	ProjectID    string `gorm:"size:64;index"`
	// Existing-project admission provenance and the continuation ceiling are
	// immutable for the primary run. OriginalConsumedRequests is never added
	// to StartedModelSteps; it describes the source project only.
	SourceProjectRef         string `gorm:"size:128;index"`
	OriginalConsumedRequests int
	MaxAdditionalRequests    int
	CarryoverSettled         bool
	BindingID                string `gorm:"size:64"`
	SessionID                string `gorm:"size:128"`
	ClientInstanceID         string `gorm:"size:128"`
	WorkspaceID              string `gorm:"size:128"`
	WorkspaceEpoch           string `gorm:"size:128"`
	// Workstream identity is optional during the compatibility phase. Empty
	// values mean the historical primary project run; side-task routing must
	// populate these fields before it can be enabled.
	ParentRunID          string `gorm:"size:64;index"`
	SourceRunID          string `gorm:"size:64;index"`
	WorkstreamID         string `gorm:"size:64;index"`
	WorkstreamKind       string `gorm:"size:32;index"`
	SourceRunVersion     int64
	SourceWorkerEpoch    int64
	SourceReceiptID      string `gorm:"size:64"`
	SourceGoalAnchor     string `gorm:"size:64"`
	IntentJSON           TeamDocument
	IntentDigest         string `gorm:"size:64"`
	IntakePlanDigest     string `gorm:"size:64"`
	AssistantReply       TeamDocument
	AssistantReplyDigest string `gorm:"size:64"`
	AssistantAction      string `gorm:"size:32"`
	NextAction           string `gorm:"size:128"`
	NextCheckAt          int64  `gorm:"index"`
	// The two clocks are intentionally separate. Step progress is derived from
	// durable completed model/tool rows; business acceptance is derived from an
	// accepted semantic review. Heartbeats, plans and report writes never move
	// either clock.
	LastVerifiedStepProgressAt int64 `gorm:"index"`
	LastBusinessAcceptanceAt   int64 `gorm:"index"`
	// One five-hour stagnation episode may produce one expert decomposition.
	// The key is stable across incremental run versions and changes only when
	// the evidence baseline (or accepted goal anchor) changes.
	StagnationEpisodeKey      string `gorm:"size:128;index"`
	StagnationEscalationState string `gorm:"size:32;index"` // pending, queued, completed
	StagnationEscalationAt    int64  `gorm:"index"`
	CapabilitiesDigest        string `gorm:"size:64"`
	InputSnapshotID           string `gorm:"size:64"`
	// GoalAnchorDigest is server-derived from the versioned objective document
	// and current goal in the accepted context receipt. It fences a run from
	// silently continuing work planned for a different objective revision.
	GoalAnchorDigest      string `gorm:"size:64;index"`
	ConfigSnapshotID      int64
	ConfigSnapshotDigest  string `gorm:"size:64"`
	LabelsJSON            TeamDocument
	State                 string `gorm:"size:32;index"`
	Version               int64
	WorkerEpoch           int64
	LatestTurnID          string `gorm:"size:64"`
	AcceptedCandidateID   string `gorm:"size:64"`
	ContextContinuationID string `gorm:"size:64"`
	MaxModelSteps         int
	StartedModelSteps     int
	MaxCostQuota          int64
	BudgetPolicyVersion   string `gorm:"size:64"`
	ReservedQuota         int64
	SettledQuota          int64
	// A committed patrol gives ordinary work one durable admission opportunity.
	// Only a new ordinary grant consumes it; elapsed time and replay do not.
	PatrolOrdinaryYieldPending bool
	EventSequence              int64
	CreatedAt                  int64
	UpdatedAt                  int64
}

type TeamRunTurn struct {
	ID              string `gorm:"primaryKey;size:64"`
	OwnerKey        string `gorm:"size:64;uniqueIndex:idx_team_turn_idem,priority:1;uniqueIndex:idx_team_client_turn,priority:1"`
	ProjectID       string `gorm:"size:64;uniqueIndex:idx_team_turn_idem,priority:2;uniqueIndex:idx_team_client_turn,priority:2"`
	SessionID       string `gorm:"size:128;uniqueIndex:idx_team_turn_idem,priority:3;uniqueIndex:idx_team_client_turn,priority:3"`
	IdempotencyKey  string `gorm:"size:128;uniqueIndex:idx_team_turn_idem,priority:4"`
	ClientTurnID    string `gorm:"size:128;uniqueIndex:idx_team_client_turn,priority:4"`
	RunID           string `gorm:"size:64;index"`
	InputSnapshotID string `gorm:"size:64"`
	RequestDigest   string `gorm:"size:64"`
	InputJSON       TeamDocument
	Amendment       bool
	// These fields are persisted separately from Amendment so a future
	// assistant classification can distinguish a side task from an amendment
	// without changing the old client response shape.
	TurnKind     string `gorm:"size:32;index"`
	WorkstreamID string `gorm:"size:64;index"`
	ParentTurnID string `gorm:"size:64;index"`
	TargetTaskID string `gorm:"size:64;index"`
	IntentDigest string `gorm:"size:64"`
	RunVersion   int64
	CreatedAt    int64
}

type TeamTask struct {
	ID string `gorm:"primaryKey;size:64"`
	// A tree root is not a task lineage. Replanning the same work preserves
	// TaskLineageID and its original timing evidence; decomposition keeps both.
	TaskLineageID           string `gorm:"size:64;index"`
	ParentTaskID            string `gorm:"size:64;index"`
	RootTaskID              string `gorm:"size:64;index"`
	ReplacesTaskID          string `gorm:"size:64;index"`
	Ordinal                 int
	DecompositionReason     string `gorm:"size:512"`
	SourceEventID           int64
	FirstStartedAt          int64 `gorm:"index"`
	CurrentAttemptStartedAt int64
	AttemptCount            int
	FinishedAt              int64
	ActiveDurationMS        *int64
	ExplicitPauseDurationMS *int64
	LastQualifyingResultAt  int64
	ResultAnchor            string `gorm:"size:128"`
	TimingStatus            string `gorm:"size:64"`
	TimingSourceCursor      int64
	DocumentVersionIDsJSON  TeamDocument
	DocumentBindingStatus   string `gorm:"size:64"`
	ResultReviewDueAt       int64  `gorm:"index;default:0"`
	RunID                   string `gorm:"size:64;uniqueIndex:idx_team_task_key,priority:1;index:idx_team_task_run_purpose,priority:1"`
	TaskKey                 string `gorm:"size:128;uniqueIndex:idx_team_task_key,priority:2"`
	PlanVersion             int64  `gorm:"uniqueIndex:idx_team_task_key,priority:3"`
	RoleKey                 string `gorm:"size:64"`
	Purpose                 string `gorm:"size:64;index:idx_team_task_run_purpose,priority:2"`
	CoordinatorRole         string `gorm:"size:64"`
	AcceptanceOwner         string `gorm:"size:64"`
	NextAction              string `gorm:"size:128"`
	WaitingReason           string `gorm:"size:128"`
	NextCheckAt             int64  `gorm:"index"`
	Model                   string `gorm:"size:128"`
	ReasoningEffort         string `gorm:"size:16"`
	Specification           TeamDocument
	State                   string `gorm:"size:32;index"`
	Version                 int64
	WorkerEpoch             int64
	MaxModelSteps           int
	StartedModelSteps       int
	ResultJSON              TeamDocument
	ResultDigest            string `gorm:"size:64"`
	// Counts independent acceptance failures for this assignment. It is a
	// durable routing signal: after three failed handoffs the assistant may
	// request one bounded technical-expert diagnosis instead of repeating the
	// same dispatch loop.
	HandoffFailureCount int
	// GoalAnchorDigest is copied from the context receipt when the task is
	// accepted. It is never taken from a model's prose and is checked by the
	// periodic goal patrol before new work is dispatched.
	GoalAnchorDigest string `gorm:"size:64;index"`
	CreatedAt        int64
	UpdatedAt        int64
}

type TeamTaskDependency struct {
	ID          int64  `gorm:"primaryKey"`
	RunID       string `gorm:"size:64;index"`
	TaskID      string `gorm:"size:64;uniqueIndex:idx_team_task_edge,priority:1"`
	DependsOnID string `gorm:"size:64;uniqueIndex:idx_team_task_edge,priority:2"`
}

type TeamRunEvent struct {
	ID        int64  `gorm:"primaryKey"`
	RunID     string `gorm:"size:64;uniqueIndex:idx_team_run_sequence,priority:1"`
	Sequence  int64  `gorm:"uniqueIndex:idx_team_run_sequence,priority:2"`
	Kind      string `gorm:"size:64"`
	Payload   TeamDocument
	CreatedAt int64
}

type TeamGrant struct {
	ReportCorrectionSuccessorID string `gorm:"size:64;index"`
	TransportRecoveryID         string `gorm:"size:64;index"`
	ReportCorrectionID          string `gorm:"size:64"`
	ID                          string `gorm:"primaryKey;size:64;index:idx_team_visual_grant_recovery,priority:2"`
	RunID                       string `gorm:"size:64;index"`
	TaskID                      string `gorm:"size:64;index"`
	FlowCheckID                 string `gorm:"size:64;index" json:"-"`
	// DispatchID binds this grant to the durable control-plane admission. It
	// remains empty for historical direct team service tests while the team
	// execution gate is disabled.
	DispatchID             string `gorm:"size:64;index"`
	TokenHash              string `gorm:"size:64;uniqueIndex"`
	RunVersion             int64
	WorkerEpoch            int64
	State                  string `gorm:"size:32;index:idx_team_visual_grant_recovery,priority:1"`
	ExpiresAt              int64
	CreatedAt              int64
	VisualBindingDigest    string `gorm:"size:64" json:"-"`
	VisualRevokeDecisionID string `gorm:"size:64" json:"-"`
	VisualRevokeClosedAt   int64  `json:"-"`
}

type TeamModelStep struct {
	ID             string `gorm:"primaryKey;size:64"`
	Sequence       int
	RunID          string `gorm:"size:64;uniqueIndex:idx_team_step_idem,priority:1;index:idx_team_usage_time,priority:1;index:idx_team_task_actual_start,priority:1"`
	TaskID         string `gorm:"size:64;index:idx_team_task_actual_start,priority:2"`
	GrantID        string `gorm:"size:64"`
	FlowCheckID    string `gorm:"size:64;index" json:"-"`
	IdempotencyKey string `gorm:"size:128;uniqueIndex:idx_team_step_idem,priority:2"`
	RequestDigest  string `gorm:"size:64"`
	RequestJSON    TeamDocument
	State          string `gorm:"size:32"` // reserved, sent, completed, failed, unknown
	ReservedQuota  int64
	ActualQuota    int64
	ResponseJSON   TeamDocument
	ResponseDigest string `gorm:"size:64"`
	// Image responses retain only metadata in ResponseJSON. Keep its own
	// storage proof without replacing the original provider terminal digest.
	StoredResponseDigest string `gorm:"size:64" json:"-"`
	CreatedAt            int64  `gorm:"index:idx_team_usage_time,priority:2"`
	UpdatedAt            int64
	// Nullable fields preserve unknown history. These are observation copies;
	// ActualQuota remains the ordinary BillingSession's authoritative ledger.
	UsageSnapshotJSON *TeamDocument
	UsageJSON         *TeamDocument
	BillingConfirmed  *bool
	// Local send-to-finish observation; nil means never measured, not zero.
	RelayDurationMS *int64
	SentAt          int64 `gorm:"index:idx_team_task_actual_start,priority:3"`
}

// Actual client operations must be reconciled before a role handoff, takeover,
// cancellation completion or new plan can become executable.
type TeamToolOperation struct {
	ID                  string        `gorm:"primaryKey;size:64"`
	RunID               string        `gorm:"size:64;uniqueIndex:idx_team_operation_idem,priority:1"`
	TaskID              string        `gorm:"size:64"`
	GrantID             string        `gorm:"size:64"`
	OperationKey        string        `gorm:"size:128;uniqueIndex:idx_team_operation_idem,priority:2"`
	ToolName            string        `gorm:"size:128"`
	RequestDigest       string        `gorm:"size:64"`
	RequestJSON         *TeamDocument // Image operations and declared fixed context writes freeze parameters; historical/generic rows remain NULL.
	VisualBindingDigest string        `gorm:"size:64" json:"-"`
	// Self verification freezes the complete admitted asset set separately
	// from the model's original arguments. Old/review operations remain NULL.
	VerificationBindingJSON   *TeamDocument `json:"-"`
	VerificationBindingDigest string        `gorm:"size:64" json:"-"`
	State                     string        `gorm:"size:32"`
	ResultJSON                TeamDocument
	ResultDigest              string `gorm:"size:64"`
	CreatedAt                 int64
	UpdatedAt                 int64
}

type TeamHandoffCandidate struct {
	FlowCheckID           string `gorm:"size:64;index"`
	FlowSubmissionID      string `gorm:"size:64"`
	SupersedesCandidateID string `gorm:"size:64"`
	ID                    string `gorm:"primaryKey;size:64"`
	RunID                 string `gorm:"size:64;index"`
	TaskID                string `gorm:"size:64"`
	Kind                  string `gorm:"size:32"`
	RunVersion            int64
	BaseReceiptID         string `gorm:"size:64"`
	BaseFileDigest        string `gorm:"size:64"`
	CommitID              string `gorm:"size:64"`
	Content               TeamDocument
	FileDigest            string `gorm:"size:64"`
	PayloadDigest         string `gorm:"size:64"`
	PlanJSON              TeamDocument
	State                 string `gorm:"size:32"`
	CommittedReceiptID    string `gorm:"size:64"`
	// A withdrawn delivery can be durably saved without being accepted. These
	// fields are immutable after recovery; original content and commit survive.
	VisualRecoveryGrantID    string `gorm:"size:64"`
	VisualRecoveryDecisionID string `gorm:"size:64"`
	VisualRecoveryDigest     string `gorm:"size:64"`
	VisualRecoveredAt        int64
	CreatedAt                int64
}
