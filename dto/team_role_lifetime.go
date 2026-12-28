package dto

// TeamRoleLifetime is immutable assignment authority, shared by the frozen
// bundle and every grant observation. It is absent from legacy assignments.
type TeamRoleLifetime struct {
	Schema         string `json:"schema"`
	HardDeadlineAt int64  `json:"hard_deadline_at"`
}
