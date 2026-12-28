package controller

import "testing"

func TestTeamPlannerRecoveryHandlerRequiresBothGates(t *testing.T) {
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_PLANNER_ENABLED", "true")
	if (teamPlannerRecoveryHandler{}).Enabled() {
		t.Fatal("planner recovery must stay disabled when team execution is disabled")
	}

	t.Setenv("TEAM_EXECUTION_ENABLED", "true")
	t.Setenv("TEAM_PLANNER_ENABLED", "false")
	if (teamPlannerRecoveryHandler{}).Enabled() {
		t.Fatal("planner recovery must stay disabled when planner is disabled")
	}

	t.Setenv("TEAM_PLANNER_ENABLED", "true")
	if !(teamPlannerRecoveryHandler{}).Enabled() {
		t.Fatal("planner recovery should enable only when both gates are enabled")
	}
}
