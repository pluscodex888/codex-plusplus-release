package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Discovery reports the installed execution path, not permission to execute a
// particular run. Every write still passes its own protocol/owner/token gates.
// The linked owner comes from the bridge's authenticated database/cache lookup.
func teamContextExecutionAvailable(userID int, user *model.UserBase) bool {
	if userID <= 0 || !common.GetEnvOrDefaultBool("TEAM_CONTEXT_ENABLED", false) ||
		!common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) ||
		!common.GetEnvOrDefaultBool("TEAM_PLANNER_ENABLED", false) ||
		!common.GetEnvOrDefaultBool("TEAM_ROLE_RELAY_ENABLED", false) {
		return false
	}
	return user != nil && user.Id == userID && user.Status == common.UserStatusEnabled && user.AnswerUserID != ""
}
