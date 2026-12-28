package config

import "testing"

func TestTeamContextRequiresExplicitEnable(t *testing.T) {
	setBaseEnv(t)
	for _, value := range []string{"", "false", "true"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("BRIDGE_TEAM_CONTEXT_ENABLED", value)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TeamContextEnabled != (value == "true") {
				t.Fatalf("flag %q: enabled=%v", value, cfg.TeamContextEnabled)
			}
		})
	}
}
