package model

// TeamPlannerAttempt pins the server-created planner input. Its ID is also the
// TeamModelStep ID; the shared step ledger participates in stop/reconciliation.
type TeamPlannerAttempt struct {
	ID             string `gorm:"primaryKey;size:64"`
	RunID          string `gorm:"size:64;uniqueIndex:idx_team_planner_idem,priority:1;index"`
	IdempotencyKey string `gorm:"size:128;uniqueIndex:idx_team_planner_idem,priority:2"`
	OwnerKey       string `gorm:"size:64;index"`
	// Repair is a new paid attempt, never a replay of an unknown send. Empty
	// parent/zero generation preserve historical planner records.
	ParentAttemptID  string `gorm:"size:64;index"`
	RepairGeneration int
	TurnID           string `gorm:"size:64"`
	RunVersion       int64
	WorkerEpoch      int64
	InputSnapshotID  string `gorm:"size:64"`
	ConfigSnapshotID int64
	Model            string `gorm:"size:128"`
	ReasoningEffort  string `gorm:"size:16"`
	RequestDigest    string `gorm:"size:64"`
	RequestJSON      TeamDocument
	ClaimID          string `gorm:"size:64"`
	ClaimExpiresAt   int64
	// Execution timing is distinct from the claim lease. Once set, recovery
	// must preserve these values even when acquiring a replacement claim.
	AttemptStartedAt  int64
	AttemptDeadlineAt int64
	WireProtocol      string `gorm:"size:32"`
	WireDigest        string `gorm:"size:64"`
	CreatedAt         int64
}
