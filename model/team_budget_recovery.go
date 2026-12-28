package model

// A budget allocation decision is not a model step or coordinator transition.
// Only ordinary role Reserve may consume a ready decision while accounting.
type TeamTaskBudgetDecision struct {
	ID                 string `gorm:"primaryKey;size:64"`
	RunID              string `gorm:"size:64;uniqueIndex:idx_team_budget_decision_key,priority:1;uniqueIndex:idx_team_budget_recovery_key,priority:1;index"`
	TaskID             string `gorm:"size:64;index"`
	OwnerKey           string `gorm:"size:64"`
	DecisionKey        string `gorm:"size:128;uniqueIndex:idx_team_budget_decision_key,priority:2"`
	RecoveryRequestKey string `gorm:"size:128;uniqueIndex:idx_team_budget_recovery_key,priority:2"`
	RejectionEventID   int64
	RequestDigest      string `gorm:"size:64"`
	ResponseJSON       TeamDocument
	State              string `gorm:"size:32;index"`
	ExpiresAt          int64
	CreatedAt          int64
	ConsumedAt         int64
	ModelStepID        string `gorm:"size:64"`
}
