package controller

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestTeamRunEventRecoveryIdentity(t *testing.T) {
	// Another run may have consumed database IDs between this run's events.
	events := []teamRunEventProjection{
		{ID: 901, Sequence: 7, Kind: "task.budget_deferred", Payload: json.RawMessage(`{"authorization":"none"}`), CreatedAt: 100},
		{ID: 947, Sequence: 8, Kind: "task.budget_request_rejected", Payload: nil, CreatedAt: 101},
	}
	payload, err := json.Marshal(map[string]any{"http_status": 409, "code": "team_budget_exhausted", "budget_event_id": 901,
		"request": map[string]any{"schema": "team-role-budget-rejection/v1", "rejected_request_key": "request",
			"client_canonical_version": "team-role-client-request/v1", "client_canonical_digest": strings.Repeat("e", 64),
			"run_id": strings.Repeat("a", 32), "task_id": strings.Repeat("b", 32), "grant_id": strings.Repeat("c", 32),
			"session_id": "thread", "client_instance_id": "client", "workspace_id": "workspace", "workspace_epoch": "epoch",
			"run_version": 1, "worker_epoch": 1, "task_revision": 2, "bundle_digest": strings.Repeat("d", 64),
			"rejected_step_state": "not_created", "authorization": "none"}})
	if err != nil {
		t.Fatal(err)
	}
	events[1].Payload = payload
	raw, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	var got []struct {
		ID       int64          `json:"id"`
		Sequence int64          `json:"sequence"`
		Payload  map[string]any `json:"payload"`
	}
	if err = json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[1].ID != 947 || got[1].Sequence != 8 || got[0].ID != 901 || got[0].Payload["authorization"] != "none" {
		t.Fatalf("recovery identity or pagination cursor lost: %s", raw)
	}
	if _, ok := got[1].Payload["request"].(map[string]any); !ok {
		t.Fatalf("payload was stringified: %s", raw)
	}
	fmt.Printf("EVENTS_JSON=%s\n", raw)
}
