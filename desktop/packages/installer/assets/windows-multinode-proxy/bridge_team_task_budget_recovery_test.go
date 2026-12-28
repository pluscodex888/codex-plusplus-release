//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protowire"
)

func teamTaskBudgetRecoveryPayload(run, task string, body []byte) []byte {
	p := appendProtoString(appendProtoVarint(nil, 1, 1), 2, "task_budget_recover")
	if run != "" {
		p = appendProtoString(p, 4, run)
	}
	if task != "" {
		p = appendProtoString(p, 8, task)
	}
	return appendProtoBytes(p, 6, body)
}

func TestTeamTaskBudgetRecoveryWorkerStrictSelectorsAndBody(t *testing.T) {
	body := []byte(`{"decision_key":"fixture-decision"}`)
	payload := teamTaskBudgetRecoveryPayload(teamTestID, teamTestID, body)
	if action, err := decodeBridgeTeamControl(payload); err != nil || action != "task_budget_recover" {
		t.Fatal(action, err)
	}
	for _, field := range []protowire.Number{3, 4, 5, 8, 9, 10, 11, 12} {
		if _, err := decodeBridgeTeamControl(appendProtoString(bytes.Clone(payload), field, teamTestID)); err == nil {
			t.Fatal("unexpected or duplicate selector accepted", field)
		}
	}
	if _, err := decodeBridgeTeamControl(appendProtoVarint(bytes.Clone(payload), 7, 1)); err == nil {
		t.Fatal("cursor accepted")
	}
	for _, scope := range [][2]string{{"", teamTestID}, {teamTestID, ""}, {"../foreign", teamTestID}, {teamTestID, "../foreign"}} {
		if _, err := decodeBridgeTeamControl(teamTaskBudgetRecoveryPayload(scope[0], scope[1], body)); err == nil {
			t.Fatal("invalid run/task scope accepted")
		}
	}
	for _, tc := range []struct {
		name  string
		body  string
		valid bool
	}{
		{"bounded", `{"value":"` + strings.Repeat("a", 8180) + `"}`, true},
		{"overflow", `{"value":"` + strings.Repeat("a", 8181) + `"}`, false},
		{"whitespace-preserved", " \n{\"decision_key\": \"fixture\"}\n", true},
		{"empty", "", false}, {"empty-object", "{}", false},
		{"array", "[]", false}, {"null", "null", false},
		{"duplicate-key", `{"key":1,"key":2}`, false},
		{"escaped-duplicate-key", `{"key":1,"\u006bey":2}`, false},
		{"trailing-object", `{"key":1}{}`, false},
		{"malformed", `{"key":`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeBridgeTeamControl(teamTaskBudgetRecoveryPayload(teamTestID, teamTestID, []byte(tc.body)))
			if (err == nil) != tc.valid {
				t.Fatalf("valid=%v, err=%v, bytes=%d", tc.valid, err, len(tc.body))
			}
		})
	}
	if _, err := decodeBridgeTeamControl(appendProtoString(teamTestPayload("run_get", nil), 8, teamTestID)); err == nil {
		t.Fatal("task selector leaked to old action")
	}
}

func TestTeamTaskBudgetRecoveryWorkerRequiresIndependentNegotiation(t *testing.T) {
	if bytes.Contains(encodeClientHello("v", "windows", "device", false), []byte(bridgeTeamTaskBudgetRecoveryCapability)) ||
		bytes.Contains(encodeClientHello("v", "windows", "device", false, false), []byte(bridgeTeamTaskBudgetRecoveryCapability)) ||
		!bytes.Contains(encodeClientHello("v", "windows", "device", false, true), []byte(bridgeTeamTaskBudgetRecoveryCapability)) {
		t.Fatal("budget recovery offer must follow context opt-in")
	}
	for _, negotiated := range []bool{false, true} {
		client, _ := teamWorkerFixture(t)
		client.connection.teamReadNegotiated = true
		client.connection.teamHandoffACKRecoveryNegotiated = true
		client.connection.teamTaskBudgetRecoveryNegotiated = negotiated
		writer := httptest.NewRecorder()
		if err := client.ServeTeamControl(context.Background(), writer, "GET", "/_codexpp/team/capabilities", nil); err != nil {
			t.Fatal(err)
		}
		var body struct {
			Capabilities []string `json:"capabilities"`
		}
		if json.Unmarshal(writer.Body.Bytes(), &body) != nil || stringSliceContains(body.Capabilities, bridgeTeamTaskBudgetRecoveryCapability) != negotiated {
			t.Fatal("budget capability advertisement did not match independent negotiation")
		}
		if !negotiated {
			payload := teamTaskBudgetRecoveryPayload(teamTestID, teamTestID, []byte(`{"decision_key":"fixture"}`))
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload); err == nil || err.Error() != "team_task_budget_recovery_not_negotiated" {
				t.Fatal("old read/ACK capability authorized budget action", err)
			}
			if client.connection.clientSequence.Load() != 0 {
				t.Fatal("unnegotiated action sent a frame")
			}
		}
	}
}

func TestTeamTaskBudgetRecoveryWorkerUses82AndPreservesOriginalBytes(t *testing.T) {
	client, peer := teamWorkerFixture(t)
	client.connection.teamTaskBudgetRecoveryNegotiated = true
	// The worker supplies no execution proof or authority. Gateway method 82
	// must resolve current command authority and sign these unchanged bytes.
	payload := teamTaskBudgetRecoveryPayload(teamTestID, teamTestID, []byte("{\n\"decision_key\": \"fixture-decision\",\"target_remaining_model_steps\":3}\n"))
	want := []byte(`{"success":true,"data":{"state":"deferred","authorization":"none"}}`)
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
			observed <- errors.New("budget recovery changed protobuf/body or method")
			return
		}
		event := appendProtoVarint(appendProtoBytes(appendProtoString(nil, 4, "json"), 5, want), 6, 200)
		response, err := sealBridgeFrame(client.session, client.connection.connectionID, frame.RequestID, 82, 1, frame.Sequence, event, "s2c", client.session.WSS2C)
		if err == nil {
			response.Final = true
			err = writeUnmaskedBridgeTestFrame(peer, encodeBridgeFrame(response))
		}
		observed <- err
	}()
	writer := httptest.NewRecorder()
	if err := client.ServeTeamControl(context.Background(), writer, "POST", "/_codexpp/team/control", payload); err != nil {
		t.Fatal(err)
	}
	if err := <-observed; err != nil {
		t.Fatal(err)
	}
	if writer.Code != 200 || !bytes.Equal(writer.Body.Bytes(), want) {
		t.Fatal("decision response changed")
	}
}

func TestTeamTaskBudgetRecoveryWorkerDisabledAndCancelledNeverSend(t *testing.T) {
	for _, disabled := range []bool{false, true} {
		client, _ := teamWorkerFixture(t)
		client.connection.teamTaskBudgetRecoveryNegotiated = true
		client.config.TeamContextEnabled = !disabled
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		payload := teamTaskBudgetRecoveryPayload(teamTestID, teamTestID, []byte(`{"decision_key":"fixture"}`))
		err := client.ServeTeamControl(ctx, httptest.NewRecorder(), "POST", "/_codexpp/team/control", payload)
		if disabled && (err == nil || err.Error() != "team_context_disabled") || !disabled && !errors.Is(err, context.Canceled) {
			t.Fatal("disabled/cancelled request did not fail closed", err)
		}
		if client.connection.clientSequence.Load() != 0 || len(client.connection.pending) != 0 {
			t.Fatal("disabled/cancelled request sent or leaked pending request")
		}
		if disabled {
			if err := client.ServeTeamControl(context.Background(), httptest.NewRecorder(), "GET", "/_codexpp/team/capabilities", nil); err == nil || err.Error() != "team_context_disabled" {
				t.Fatal("disabled context advertised budget capability", err)
			}
		}
	}
}
