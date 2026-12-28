package router

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Optional local transport composition. It never changes production routing.
func teamCaptureGatewayURL(t *testing.T, upstream string) string {
	t.Helper()
	binary := os.Getenv("TEAM_CAPTURE_GATEWAY_TEST_BINARY")
	if binary == "" {
		return upstream
	}
	require.True(t, filepath.IsAbs(binary) && strings.HasPrefix(strings.ToLower(binary), `D:\team-scratch\`))
	dir := os.Getenv("TEAM_CAPTURE_HTTP_FIXTURE")
	ready := filepath.Join(dir, "gateway-ready.json")
	log, err := os.OpenFile(filepath.Join(dir, "gateway.log"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	require.NoError(t, err)
	cmd := exec.Command(binary, "-test.run=^TestTeamCaptureGatewayCompositionAdapter$", "-test.v", "-test.timeout=90s")
	cmd.Env = append(os.Environ(), "TEAM_CAPTURE_GATEWAY_UPSTREAM="+upstream, "TEAM_CAPTURE_GATEWAY_READY="+ready)
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	gateway := ""
	// Register after the parent server so shutdown ACK is observed before teardown.
	t.Cleanup(func() {
		if gateway != "" {
			c := &http.Client{Timeout: 3 * time.Second}
			r, e := c.Post(gateway+"/fixture-stop", "application/json", nil)
			if e == nil {
				r.Body.Close()
			}
		}
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			_ = cmd.Process.Kill()
			<-done
			t.Error("gateway did not stop")
		}
		require.NoError(t, log.Close())
	})
	deadline := time.After(20 * time.Second)
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline:
			t.Fatal("gateway readiness timed out")
		case err := <-done:
			done <- err
			t.Fatalf("gateway exited before ready: %v", err)
		case <-tick.C:
			raw, err := os.ReadFile(ready)
			if err != nil {
				continue
			}
			var value struct {
				URL string `json:"url"`
			}
			if json.Unmarshal(raw, &value) != nil {
				continue
			}
			require.True(t, strings.HasPrefix(value.URL, "http://127.0.0.1:"))
			gateway = value.URL
			return gateway
		}
	}
}
