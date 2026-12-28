package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Opt-in browser fixture only. Actual API handlers and authentication are used;
// no response mocks, published Git writes, model calls or production config.
func serveTeamRestoreBrowser(t *testing.T, server *httptest.Server, engine *gin.Engine, db *gorm.DB, runtime string, owner int, initialObjects int64) {
	t.Helper()
	dist := os.Getenv("TEAM_RESTORE_BROWSER_DIST")
	require.True(t, strings.HasPrefix(filepath.ToSlash(dist), "D:/team-scratch/"))
	_, err := os.Stat(filepath.Join(dist, "index.html"))
	require.NoError(t, err)
	previousSetup, previousLogin := constant.Setup, common.PasswordLoginEnabled
	previousLogDB := model.LOG_DB
	model.LOG_DB = db
	t.Cleanup(func() { model.LOG_DB = previousLogDB })
	constant.Setup, common.PasswordLoginEnabled = true, true
	t.Cleanup(func() { constant.Setup, common.PasswordLoginEnabled = previousSetup, previousLogin })
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.TeamTemplate{}, &model.TeamTemplateRole{}))
	require.NoError(t, model.EnsureBuiltInTeamTemplates())
	password := common.GetUUID()
	hashed, err := common.Password2Hash(password)
	require.NoError(t, err)
	require.NoError(t, db.Model(&model.User{}).Where("id = ?", owner).Updates(map[string]any{"password": hashed, "group": "default"}).Error)
	engine.NoRoute(func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/api/") {
			c.Status(http.StatusNotFound)
			return
		}
		name := filepath.Join(dist, filepath.FromSlash(strings.TrimPrefix(c.Request.URL.Path, "/")))
		if !strings.HasPrefix(filepath.Clean(name), filepath.Clean(dist)+string(os.PathSeparator)) {
			c.File(filepath.Join(dist, "index.html"))
			return
		}
		if info, e := os.Stat(name); e == nil && !info.IsDir() {
			c.File(name)
			return
		}
		c.File(filepath.Join(dist, "index.html"))
	})
	credentials, err := common.Marshal(map[string]any{"url": server.URL, "username": "restore-owner", "password": password, "owner_id": owner})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(runtime, "browser.private.json"), credentials, 0600))
	ready, err := common.Marshal(map[string]any{"schema": "team.browser-runtime/v1", "url": server.URL, "runtime": runtime, "dist": dist, "initial_objects": initialObjects, "started_at": time.Now().UTC().Format(time.RFC3339Nano), "expires_in_seconds": 1200, "synthetic": true, "production_changed": false})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(os.Getenv("TEAM_RESTORE_BROWSER_READY"), ready, 0600))
	t.Logf("browser_fixture_ready=%s initial_objects=%d", server.URL, initialObjects)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("browser fixture expired before explicit stop")
		case <-ticker.C:
			if _, e := os.Stat(os.Getenv("TEAM_RESTORE_BROWSER_STOP")); e == nil {
				t.Log("browser_fixture_stopped=true lifecycle_only_not_business_acceptance=true")
				return
			}
		}
	}
}
