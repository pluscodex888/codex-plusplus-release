package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const TeamRoleLifetimeSchema = "team-role-lifetime/v1"

func TeamRoleLifetimeEnabled() bool {
	return common.GetEnvOrDefaultBool("TEAM_ROLE_LIFETIME_ENABLED", false)
}

func validateTeamRoleLifetimeCapability(envelope dto.TeamContextEnvelope, expectedDigest string) error {
	var caps struct {
		RoleLifetime *struct {
			Schema string `json:"schema"`
		} `json:"role_lifetime"`
	}
	digest, err := TeamJSONDigest(envelope.ToolsCapabilities)
	if err != nil || digest != expectedDigest || envelope.CapabilitiesDigest != digest || common.Unmarshal(envelope.ToolsCapabilities, &caps) != nil || caps.RoleLifetime == nil || caps.RoleLifetime.Schema != TeamRoleLifetimeSchema {
		return teamProtocolError("team_role_lifetime_unsupported", 409, "the accepted client context must support the required role lifetime")
	}
	return nil
}

func validateTeamRoleLifetime(bundle TeamRoleBundle) error {
	lifetime := bundle.ExecutionLifetime
	if lifetime != nil && (lifetime.Schema != TeamRoleLifetimeSchema || lifetime.HardDeadlineAt <= 0 || lifetime.HardDeadlineAt > 9007199254740991 || lifetime.HardDeadlineAt != bundle.Deadline) {
		return teamProtocolError("team_role_lifetime_invalid", 409, "the frozen role lifetime is invalid")
	}
	return nil
}

func authorizeTeamRoleLifetime(bundle TeamRoleBundle) error {
	if err := validateTeamRoleLifetime(bundle); err != nil {
		return err
	}
	if bundle.ExecutionLifetime != nil && time.Now().Unix() >= bundle.ExecutionLifetime.HardDeadlineAt {
		return teamProtocolError("team_role_lifetime_expired", 409, "the frozen role execution lifetime has expired")
	}
	return nil
}

func teamRoleGrantExpiry(bundle TeamRoleBundle, now int64) int64 {
	expires := now + 120
	if bundle.ExecutionLifetime != nil {
		expires = min(expires, bundle.ExecutionLifetime.HardDeadlineAt)
	}
	return expires
}

func observeTeamRoleLifetime(grant *dto.TeamExecutionGrant, bundle TeamRoleBundle) {
	grant.ExecutionLifetime = bundle.ExecutionLifetime
	if bundle.ExecutionLifetime != nil {
		grant.ServerNow = time.Now().Unix()
	}
}
