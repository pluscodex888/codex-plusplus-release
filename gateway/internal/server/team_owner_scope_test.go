package server

import (
	bridgev2 "answergata/proto/bridge/v2"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTeamOwnerScopeTrustedAuthorityAndExactOwner(t *testing.T) {
	body := []byte(`{"success":true,"data":{"protocol":"team-read/v1","large_opaque_integer":9223372036854775807,"owner_scope":{"authority":"https://caller.invalid","answer_user_id":"answer-owner","relay_user_id":"9223372036854775807"}}}`)
	result, err := bindTeamOwnerScope(body, "https://sample:invalid@Relay.Example:443/prefix/./v1/?key=secret#private", "answer-owner")
	if err != nil {
		t.Fatal(err)
	}
	var output struct {
		Data struct {
			Owner   map[string]string `json:"owner_scope"`
			Integer json.Number       `json:"large_opaque_integer"`
		} `json:"data"`
	}
	if json.Unmarshal(result, &output) != nil || output.Data.Owner["authority"] != "https://relay.example/prefix/v1" || output.Data.Integer.String() != "9223372036854775807" {
		t.Fatal(string(result))
	}
	for _, bad := range []string{`{}`, `{"data":{"owner_scope":{"answer_user_id":"wrong","relay_user_id":"1"}}}`, `{"data":{"owner_scope":{"answer_user_id":"answer-owner","relay_user_id":"01"}}}`, `{"data":{"owner_scope":{"answer_user_id":"answer-owner","relay_user_id":1}}}`} {
		if _, err := bindTeamOwnerScope([]byte(bad), "https://relay.example/v1", "answer-owner"); err == nil {
			t.Fatal("untrusted scope accepted")
		}
	}
}

func TestTeamOwnerScopeCapabilitiesWireRejectsMismatchWithoutAffectingReads(t *testing.T) {
	for _, owner := range []string{"answer-owner-not-newapi-id", "different-answer"} {
		t.Run(owner, func(t *testing.T) {
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "data": map[string]any{"protocol": "team-read/v1", "read_enabled": true, "execution_enabled": false, "owner_scope": map[string]string{"answer_user_id": owner, "relay_user_id": "42"}}})
			}))
			defer upstream.Close()
			f := newTeamReadWireFixture(t, upstream.URL, true, true)
			f.send(t, "owner-request", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "capabilities"})
			status := 200
			if owner != "answer-owner-not-newapi-id" {
				status = 502
			}
			body, _ := f.receiveJSON(t, "owner-request", bridgev2.Method_TEAM_READ, status)
			if status == 502 {
				assertTeamReadError(t, body, "owner-request", "team_owner_scope_invalid", false)
			} else {
				var result struct {
					Data struct {
						Owner map[string]string `json:"owner_scope"`
					} `json:"data"`
				}
				if json.Unmarshal(body, &result) != nil || result.Data.Owner["authority"] != upstream.URL+"/v1" || result.Data.Owner["relay_user_id"] != "42" {
					t.Fatal(string(body))
				}
			}
			f.send(t, "ordinary-read", bridgev2.Method_TEAM_READ, &bridgev2.TeamReadRequest{ProtocolVersion: 1, Resource: "instances"})
			f.receiveJSON(t, "ordinary-read", bridgev2.Method_TEAM_READ, 200)
		})
	}
}
