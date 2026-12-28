//go:build windows

package main

import (
	"google.golang.org/protobuf/encoding/protowire"
	"testing"
)

func TestTeamProjectWorkspaceWorkerSelectors(t *testing.T) {
	for _, action := range []string{"project_list", "project_workspace_bind"} {
		base := appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
		if action == "project_workspace_bind" {
			base = appendProtoString(base, 3, teamTestID)
		}
		valid := appendProtoBytes(append([]byte(nil), base...), 6, []byte("{}"))
		if got, err := decodeBridgeTeamControl(valid); err != nil || got != action {
			t.Fatal(got, err)
		}
		for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
			bad := appendProtoString(append([]byte(nil), valid...), field, teamTestID)
			if _, err := decodeBridgeTeamControl(bad); err == nil {
				t.Fatalf("%s accepted selector %d", action, field)
			}
		}
		for _, size := range []int{0, 4097} {
			if _, err := decodeBridgeTeamControl(appendProtoBytes(append([]byte(nil), base...), 6, make([]byte, size))); err == nil {
				t.Fatalf("%s accepted body %d", action, size)
			}
		}
		if _, err := decodeBridgeTeamControl(appendProtoVarint(append([]byte(nil), valid...), 7, 1)); err == nil {
			t.Fatal("execution cursor accepted")
		}
	}
}
