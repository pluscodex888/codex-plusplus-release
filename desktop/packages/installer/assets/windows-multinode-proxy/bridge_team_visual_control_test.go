//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

func TestTeamControlVisualAcceptsActualTypeScriptEncoder(t *testing.T) {
	raw, err := os.ReadFile("testdata/visual-team-control.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Action     string `json:"action"`
		PayloadHex string `json:"payload_hex"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil || len(cases) != 5 {
		t.Fatal("producer fixture invalid", err)
	}
	for _, tc := range cases {
		payload, err := hex.DecodeString(tc.PayloadHex)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := decodeBridgeTeamControl(payload); err != nil || got != tc.Action {
			t.Fatal(tc.Action, got, err)
		}
	}
}

func teamVisualPayload(action, candidate string, body []byte) []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, action)
	if action == "visual_decision_get" || action == "visual_decision_lookup" || action == "visual_decision_revoke" || action == "visual_decision_revoke_context" || action == "visual_decision_directory" {
		p = appendProtoString(p, 3, teamTestID)
	} else if action != "visual_display_receipt_record" {
		p = appendProtoString(p, 4, teamTestID)
	}
	if candidate != "" {
		p = appendProtoString(p, 5, candidate)
	}
	if body != nil {
		p = appendProtoBytes(p, 6, body)
	}
	return p
}

func teamVisualControlCases() []struct {
	name, action, candidate string
	body                    []byte
} {
	return []struct {
		name, action, candidate string
		body                    []byte
	}{
		{"register", "visual_design_candidate_register", "", []byte("{\n\"original\":\"设计稿\"}\n")},
		{"candidate", "visual_design_candidate_get", teamTestID, nil},
		{"sources", "visual_design_candidate_sources_get", teamTestID, nil},
		{"first_page", "visual_design_candidates_list", "", nil},
		{"next_page", "visual_design_candidates_list", teamTestID, nil},
		{"display_challenge", "visual_display_challenge_create", teamTestID, []byte("{\n\"schema\":\"team-visual-display-request/v1\"}\n")},
		{"display_receipt", "visual_display_receipt_record", teamTestID, []byte("{\n\"schema\":\"team-visual-display-proof/v1\"}\n")},
		{"decision_submit", "visual_decision_submit", teamTestID, []byte("{\n\"schema\":\"team-visual-decision-submit/v1\"}\n")},
		{"decision_get", "visual_decision_get", teamTestID, nil},
		{"decision_directory_first", "visual_decision_directory", "", nil},
		{"decision_directory_next", "visual_decision_directory", teamTestID, nil},
		{"decision_lookup", "visual_decision_lookup", ".original:key-1", nil},
		{"decision_revoke", "visual_decision_revoke", teamTestID, []byte("{\n\"schema\":\"team-visual-revoke/v1\"}\n")},
		{"decision_revoke_context", "visual_decision_revoke_context", teamTestID, []byte("{\n\"schema\":\"team-visual-revoke-context/v1\"}\n")},
		{"handoff_recovery_get", "handoff_visual_recovery_get", teamTestID, nil},
		{"handoff_recovery_record", "handoff_visual_recovery_record", teamTestID, []byte("{\n\"schema\":\"team-visual-handoff-recovery/v1\"}\n")},
	}
}

func TestTeamControlVisualHandoffRecoveryBudget(t *testing.T) {
	for _, size := range []int{1, 4096} {
		if _, err := decodeBridgeTeamControl(teamVisualPayload("handoff_visual_recovery_record", teamTestID, make([]byte, size))); err != nil {
			t.Fatal(size, err)
		}
	}
	for _, size := range []int{0, 4097} {
		if _, err := decodeBridgeTeamControl(teamVisualPayload("handoff_visual_recovery_record", teamTestID, make([]byte, size))); err == nil {
			t.Fatal("invalid size accepted", size)
		}
	}
	if _, err := decodeBridgeTeamControl(teamVisualPayload("handoff_ack", teamTestID, make([]byte, 4097))); err != nil {
		t.Fatal("ordinary ACK narrowed", err)
	}
	for _, action := range []string{"handoff_visual_recovery_get", "handoff_visual_recovery_record"} {
		body := []byte(nil)
		if action == "handoff_visual_recovery_record" {
			body = []byte("{}")
		}
		if _, err := decodeBridgeTeamControl(teamVisualPayload(action, "", body)); err == nil {
			t.Fatal("missing candidate accepted", action)
		}
	}
}

func TestTeamControlVisualSelectorsAndBudgets(t *testing.T) {
	for _, tc := range teamVisualControlCases() {
		t.Run(tc.name, func(t *testing.T) {
			payload := teamVisualPayload(tc.action, tc.candidate, tc.body)
			if got, err := decodeBridgeTeamControl(payload); err != nil || got != tc.action {
				t.Fatal(got, err)
			}
			for _, field := range []protowire.Number{3, 4, 8, 9, 10, 11, 12} {
				if _, err := decodeBridgeTeamControl(appendProtoString(append([]byte(nil), payload...), field, teamTestID)); err == nil {
					t.Fatalf("foreign/duplicate selector %d accepted", field)
				}
			}
			if tc.candidate != "" {
				if _, err := decodeBridgeTeamControl(appendProtoString(append([]byte(nil), payload...), 5, teamTestID)); err == nil {
					t.Fatal("duplicate candidate/challenge selector accepted")
				}
			}
			if _, err := decodeBridgeTeamControl(appendProtoVarint(append([]byte(nil), payload...), 7, 1)); err == nil {
				t.Fatal("event cursor accepted for visual action")
			}
			if tc.body == nil {
				if _, err := decodeBridgeTeamControl(appendProtoBytes(append([]byte(nil), payload...), 6, []byte("{}"))); err == nil {
					t.Fatal("read action accepted a body")
				}
			}
		})
	}
	invalid := [][]byte{
		teamVisualPayload("visual_design_candidate_register", teamTestID, []byte("{}")),
		teamVisualPayload("visual_design_candidate_register", "", nil),
		teamVisualPayload("visual_design_candidate_register", "", make([]byte, bridgeTeamVisualManifestLimit+1)),
		teamVisualPayload("visual_design_candidate_get", "", nil),
		teamVisualPayload("visual_design_candidate_sources_get", "", nil),
		teamVisualPayload("visual_design_candidates_list", "../else?after=1", nil),
		teamVisualPayload("visual_design_candidate_approve", teamTestID, []byte("{}")),
		teamVisualPayload("visual_design_candidate_display", teamTestID, []byte("{}")),
		appendProtoString(appendProtoVarint(nil, 1, 1), 2, "visual_design_candidates_list"),
	}
	for n, payload := range invalid {
		if _, err := decodeBridgeTeamControl(payload); err == nil {
			t.Fatalf("invalid visual payload %d accepted", n)
		}
	}
	if _, err := decodeBridgeTeamControl(teamVisualPayload("visual_design_candidate_register", "", make([]byte, bridgeTeamVisualManifestLimit))); err != nil {
		t.Fatal("exact manifest limit rejected", err)
	}
}

func TestTeamControlVisualDisplayBodyAndSelectors(t *testing.T) {
	for _, action := range []string{"visual_display_challenge_create", "visual_display_receipt_record"} {
		for _, size := range []int{1, bridgeTeamVisualDisplayLimit} {
			if got, err := decodeBridgeTeamControl(teamVisualPayload(action, teamTestID, make([]byte, size))); err != nil || got != action {
				t.Fatal(action, size, got, err)
			}
		}
		for _, size := range []int{0, bridgeTeamVisualDisplayLimit + 1} {
			if _, err := decodeBridgeTeamControl(teamVisualPayload(action, teamTestID, make([]byte, size))); err == nil {
				t.Fatal("display body outside exact budget", action, size)
			}
		}
		for _, candidate := range []string{"", "1004046f9249edb5b2b9558d2c1292a4", "../challenge?other=1"} {
			if _, err := decodeBridgeTeamControl(teamVisualPayload(action, candidate, []byte("{}"))); err == nil {
				t.Fatal("invalid challenge/candidate selector", action, candidate)
			}
		}
	}
	missingRun := appendProtoBytes(appendProtoString(appendProtoString(appendProtoVarint(nil, 1, 1), 2, "visual_display_challenge_create"), 5, teamTestID), 6, []byte("{}"))
	if _, err := decodeBridgeTeamControl(missingRun); err == nil {
		t.Fatal("challenge without source run accepted")
	}
}

func TestTeamControlVisualUsesEncrypted82AndRetainsUpstreamBody(t *testing.T) {
	for _, tc := range teamVisualControlCases() {
		t.Run(tc.name, func(t *testing.T) {
			client, peer := teamWorkerFixture(t)
			if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			payload := teamVisualPayload(tc.action, tc.candidate, tc.body)
			want := []byte("{\n\"success\":false,\"error\":{\"code\":\"team_visual_source_changed\"}}\n")
			observed := make(chan error, 1)
			go func() {
				raw, err := readTeamWorkerTestFrame(bufio.NewReader(peer))
				if err != nil {
					observed <- err
					return
				}
				frame, err := decodeBridgeFrame(raw)
				if err != nil {
					observed <- err
					return
				}
				plain, err := openBridgeFrame(client.session, frame, "c2s", client.session.WSC2S)
				if err != nil || frame.Method != 82 || !bytes.Equal(plain, payload) {
					observed <- errors.New("visual control request changed before authenticated transport")
					return
				}
				event := appendProtoVarint(appendProtoBytes(appendProtoString(nil, 4, "json"), 5, want), 6, 409)
				response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
				if err == nil {
					response.Final = true
					err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
				}
				observed <- err
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			writer := httptest.NewRecorder()
			if err := client.ServeTeamControl(ctx, writer, "POST", "/_codexpp/team/control", payload); err != nil {
				t.Fatal(err)
			}
			if err := <-observed; err != nil {
				t.Fatal(err)
			}
			if writer.Code != 409 || !bytes.Equal(writer.Body.Bytes(), want) {
				t.Fatal("upstream status/body changed")
			}
		})
	}
}

func TestTeamControlVisualRequiresEnableAndNegotiation(t *testing.T) {
	for _, tc := range teamVisualControlCases() {
		for _, enabled := range []bool{false, true} {
			client, _ := teamWorkerFixture(t)
			client.config.TeamContextEnabled = enabled
			client.connection.teamContextNegotiated = false
			want := "team_context_disabled"
			if enabled {
				want = "team_protocol_not_negotiated"
			}
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", teamVisualPayload(tc.action, tc.candidate, tc.body)); err == nil || err.Error() != want {
				t.Fatal(tc.name, enabled, err)
			}
		}
	}
}

func TestTeamControlVisualDecisionLookupBudget(t *testing.T) {
	for _, key := range []string{".", "_", ":", "-", strings.Repeat("A", 128), "key.with:parts-2_"} {
		if _, err := decodeBridgeTeamControl(teamVisualPayload("visual_decision_lookup", key, nil)); err != nil {
			t.Fatal("valid key", key, err)
		}
	}
	for _, key := range []string{"", strings.Repeat("a", 129), "key?x=1", "key&x=1", "../key", "key%26x", "键", "bad\n"} {
		if _, err := decodeBridgeTeamControl(teamVisualPayload("visual_decision_lookup", key, nil)); err == nil {
			t.Fatal("invalid key accepted", key)
		}
	}
	for _, action := range []string{"visual_decision_submit", "visual_decision_revoke", "visual_decision_revoke_context"} {
		for _, size := range []int{1, bridgeTeamVisualDisplayLimit} {
			if _, err := decodeBridgeTeamControl(teamVisualPayload(action, teamTestID, make([]byte, size))); err != nil {
				t.Fatal(action, size, err)
			}
		}
		for _, size := range []int{0, bridgeTeamVisualDisplayLimit + 1} {
			if _, err := decodeBridgeTeamControl(teamVisualPayload(action, teamTestID, make([]byte, size))); err == nil {
				t.Fatal("invalid body accepted", action, size)
			}
		}
		for _, candidate := range []string{"", ".original:key-1", teamTestID + "\n"} {
			if _, err := decodeBridgeTeamControl(teamVisualPayload(action, candidate, []byte("{}"))); err == nil {
				t.Fatal("non-registry ID accepted", action, candidate)
			}
		}
	}
}

func TestTeamControlVisualDecisionDirectoryCursor(t *testing.T) {
	for _, cursor := range []string{"opaque:key", "../else", "a&x=1", strings.Repeat("A", 32), teamTestID + "\n"} {
		if _, err := decodeBridgeTeamControl(teamVisualPayload("visual_decision_directory", cursor, nil)); err == nil {
			t.Fatal("invalid cursor accepted", cursor)
		}
	}
	if _, err := decodeBridgeTeamControl(appendProtoString(appendProtoVarint(nil, 1, 1), 2, "visual_decision_directory")); err == nil {
		t.Fatal("missing project accepted")
	}
}
