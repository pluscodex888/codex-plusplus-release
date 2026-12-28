package model

// One successor execution lease for an independently reconciled local rejection.
// It never replaces the old grant, frozen bundle, failed step, or relay claim.
type TeamRoleTransportRecovery struct {
	ID                       string `gorm:"primaryKey;size:64"`
	RunID                    string `gorm:"size:64;index"`
	TaskID                   string `gorm:"size:64;index"`
	OwnerKey                 string `gorm:"size:64;index"`
	OriginalModelStepID      string `gorm:"size:64;uniqueIndex;default:null"`
	PreReservationRejection  bool
	VerifiedFailure          bool
	OriginalGrantID          string `gorm:"size:64"`
	OriginalRequestKey       string `gorm:"size:128"`
	OriginalClaimID          string `gorm:"size:64"`
	ReceiptSequence          int64
	EvidenceDigest           string `gorm:"size:64"`
	PermitDigest             string `gorm:"size:64"`
	ClientInstanceID         string `gorm:"size:128"`
	ClientAttemptID          string `gorm:"size:128"`
	NativeThreadID           string `gorm:"size:128"`
	BundleDigest             string `gorm:"size:64"`
	RunVersion               int64
	WorkerEpoch              int64
	TaskRevision             int64
	RunStartedModelSteps     int
	TaskStartedModelSteps    int
	GrantID                  string `gorm:"size:64;uniqueIndex"`
	QuoteID                  string `gorm:"size:64"`
	NewRequestKey            string `gorm:"size:128"`
	NewClientCanonicalDigest string `gorm:"size:64"`
	ActivationNonce          string `gorm:"size:64"`
	State                    string `gorm:"size:32"`
	FirstModelStepID         string `gorm:"size:64"`
	FirstWireDigest          string `gorm:"size:64"`
	Deadline                 int64
	CreatedAt                int64
	ActivatedAt              int64
	LeasePreviousGrantID     string       `gorm:"-"`
	LeasePreviousDeadline    int64        `gorm:"-"`
	LeasePreviousEvent       int64        `gorm:"-"`
	EnvironmentEarliestAt    int64        `gorm:"-"`
	CompletedResponseJSON    TeamDocument `gorm:"-"`
	DeliveryTurnID           string       `gorm:"-"`
	DeliveryProposalDigest   string       `gorm:"-"`
	DeliveryInputDigest      string       `gorm:"-"`
	DeliveredRejectionJSON   TeamDocument `gorm:"-"`
	ResumeTurnID             string       `gorm:"-"`
	ResumeProposalDigest     string       `gorm:"-"`
	ResumeInputDigest        string       `gorm:"-"`
	ResumeRequestKey         string       `gorm:"-"`
	UnreservedPredecessor    bool         `gorm:"-"`
}

// An independently authorized lease after an expired, never-activated prepare.
// The logical recovery and all prior lease fields remain unchanged.
type TeamRoleTransportRecoveryLease struct {
	ID                       string `gorm:"primaryKey;size:64"`
	RecoveryID               string `gorm:"size:64;index"`
	PreviousGrantID          string `gorm:"size:64;uniqueIndex"`
	PreviousDeadline         int64
	PredecessorEventSequence int64
	GrantID                  string `gorm:"size:64;uniqueIndex"`
	PermitDigest             string `gorm:"size:64"`
	RequestDigest            string `gorm:"size:64"`
	QuoteID                  string `gorm:"size:64"`
	ActivationNonce          string `gorm:"size:64"`
	State                    string `gorm:"size:32"`
	NewClientCanonicalDigest string `gorm:"size:64"`
	Deadline                 int64
	CreatedAt                int64
	ActivatedAt              int64
	ContinuationKind         string       `gorm:"size:32"`
	CompletedResponseJSON    TeamDocument `gorm:"type:json"`
	ClosureEvidenceDigest    string       `gorm:"size:64"`
	RunStartedModelSteps     int
	TaskStartedModelSteps    int
	DeliveryTurnID           string `gorm:"size:128"`
	DeliveryProposalDigest   string `gorm:"size:64"`
	DeliveryInputDigest      string `gorm:"size:64"`
}
