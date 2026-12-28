package egress

import (
	"net/http"
	"testing"
)

func TestPublicNativeRouteRejected(t *testing.T) {
	if tr, err := NewNativeTransport(Options{}); tr != nil || err == nil {
		t.Fatal("native profile must fail closed")
	}
	if d, err := proxyDialer("unknown://localhost:1000"); err == nil || d != nil {
		t.Fatal("invalid proxy accepted")
	}
	h := http.Header{}
	h.Set("Connection", "X-Hop")
	h.Set("X-Hop", "x")
	h.Set("Authorization", "keep")
	stripH2HopHeaders(h)
	if h.Get("X-Hop") != "" || h.Get("Connection") != "" || h.Get("Authorization") != "keep" {
		t.Fatal("hop header handling")
	}
}
