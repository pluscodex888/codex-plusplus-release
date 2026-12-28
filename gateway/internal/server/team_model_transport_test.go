package server

import "testing"

func TestTeamModelSingleAttemptRequiresNegotiationAndMarker(t *testing.T) {
	for _, item := range []struct {
		body             string
		negotiated, want bool
	}{
		{`{"metadata":{"aiopentool_team":"opaque"}}`, true, true},
		{`{"metadata":{"aiopentool_team":"opaque"}}`, false, false},
		{`{"metadata":{"ordinary":"value"}}`, true, false},
		{`{"metadata":{"aiopentool_team":null}}`, true, false},
	} {
		if got := teamModelSingleAttempt([]byte(item.body), item.negotiated); got != item.want {
			t.Fatalf("negotiated=%v got=%v", item.negotiated, got)
		}
	}
}
