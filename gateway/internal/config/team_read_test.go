package config

import "testing"

func TestTeamReadRequiresExplicitEnable(t *testing.T) {
	setBaseEnv(t)
	for _, value := range []string{"", "false", "true"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("BRIDGE_TEAM_READ_ENABLED", value)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TeamReadEnabled != (value == "true") {
				t.Fatalf("flag %q: enabled=%v", value, cfg.TeamReadEnabled)
			}
		})
	}
}
