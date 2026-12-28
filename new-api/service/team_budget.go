package service

import (
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/dto"
)

// TeamDefaultBudget is an advertised server policy, not a claim that the user
// selected a price. There is intentionally no implicit monetary default.
type TeamDefaultBudget struct {
	Configured    bool   `json:"configured"`
	PolicyVersion string `json:"policy_version,omitempty"`
	MaxModelSteps int    `json:"max_model_steps,omitempty"`
	MaxCostQuota  int64  `json:"max_cost_quota,omitempty"`
	Source        string `json:"source"`
}

func ReadTeamDefaultBudget() TeamDefaultBudget {
	policy := TeamDefaultBudget{Source: "server_default"}
	steps, stepErr := strconv.Atoi(strings.TrimSpace(os.Getenv("TEAM_DEFAULT_MAX_MODEL_STEPS")))
	quota, quotaErr := strconv.ParseInt(strings.TrimSpace(os.Getenv("TEAM_DEFAULT_MAX_COST_QUOTA")), 10, 64)
	if stepErr != nil || quotaErr != nil || steps < 1 || steps > 100 || quota < 1 || quota > math.MaxInt32 {
		return policy
	}
	policy.Configured, policy.MaxModelSteps, policy.MaxCostQuota = true, steps, quota
	policy.PolicyVersion = TeamBytesDigest([]byte("team-budget/v1:" + strconv.Itoa(steps) + ":" + strconv.FormatInt(quota, 10)))
	return policy
}

func resolveTeamBudget(request *dto.TeamStartRequest) error {
	if request.BudgetPolicyVersion != "" {
		policy := ReadTeamDefaultBudget()
		if !policy.Configured || request.BudgetPolicyVersion != policy.PolicyVersion {
			return teamProtocolError("team_budget_policy_changed", 409, "refresh the configured team budget policy before starting")
		}
		if (request.MaxModelSteps != 0 && request.MaxModelSteps != policy.MaxModelSteps) || (request.MaxCostQuota != 0 && request.MaxCostQuota != policy.MaxCostQuota) {
			return teamProtocolError("team_budget_policy_mismatch", 409, "requested budget differs from the advertised server policy")
		}
		request.MaxModelSteps, request.MaxCostQuota = policy.MaxModelSteps, policy.MaxCostQuota
	}
	if request.MaxModelSteps < 1 || request.MaxCostQuota < 1 {
		return teamProtocolError("team_budget_required", 409, "an explicit budget or configured server budget policy is required")
	}
	return nil
}
