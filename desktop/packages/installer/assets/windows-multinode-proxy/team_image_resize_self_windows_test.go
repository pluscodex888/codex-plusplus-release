//go:build windows

package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestTeamImageResizeSelfWindowsBinding(t *testing.T) {
	for _, mode := range []string{"resize", "other_grant", "extra_field", "unknown_kind"} {
		t.Run(mode, func(t *testing.T) {
			c := selfFixture(t)
			var b map[string]any
			if err := json.Unmarshal([]byte(c.BindingBody), &b); err != nil {
				t.Fatal(err)
			}
			p := b["artifacts"].([]any)[0].(map[string]any)["producer"].(map[string]any)
			p["kind"] = "resize_operation"
			switch mode {
			case "other_grant":
				p["task_id"] = b["task_id"]
				p["grant_id"] = strings.Repeat("f", 32)
			case "extra_field":
				p["artifact_id"] = strings.Repeat("f", 32)
			case "unknown_kind":
				p["kind"] = "untrusted_operation"
			}
			raw, _ := json.Marshal(b)
			c.BindingBody = string(raw)
			c.BindingDigest = teamNativeDigest(raw)
			out, err := selfRun(c)
			if mode == "resize" {
				if err != nil || !strings.Contains(out.String(), `"state":"completed"`) {
					t.Fatalf("%v %s", err, out.String())
				}
			} else if err == nil {
				t.Fatalf("accepted invalid %s binding: %s", mode, out.String())
			}
		})
	}
}
