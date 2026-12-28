package router

import (
	"context"
	"crypto/rand"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-contrib/sessions"
	"github.com/gin-contrib/sessions/cookie"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Explicit, finite local fixture for the actual React dashboard and UserAuth.
// It starts no scheduler, tool executor or model/production transport.
func TestTeamDashboardBrowserFixture(t *testing.T) {
	runtimeDir := os.Getenv("TEAM_DASHBOARD_BROWSER_FIXTURE_DIR")
	if runtimeDir == "" {
		t.Skip("opt-in browser fixture")
	}
	require.True(t, filepath.IsAbs(runtimeDir))
	require.NoError(t, os.MkdirAll(runtimeDir, 0700))
	dbPath := filepath.Join(runtimeDir, "dashboard.sqlite")
	_, err := os.Stat(dbPath)
	require.True(t, os.IsNotExist(err), "use a new fixture directory; never overwrite a previous run")
	db, err := gorm.Open(sqlite.Open(dbPath), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldRedis, oldLogin, oldRateLimit := common.RedisEnabled, common.PasswordLoginEnabled, common.GlobalApiRateLimitEnable
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.RedisEnabled, common.PasswordLoginEnabled, common.GlobalApiRateLimitEnable = oldRedis, oldLogin, oldRateLimit
		common.SetMainDatabaseType(oldMainType)
		common.SetLogDatabaseType(oldLogType)
	})
	require.False(t, model.AnswerIdentityEnabled(), "external identity must not be initialized")
	t.Setenv("ANSWER_AUTH_ENABLED", "false")
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	common.RedisEnabled = false
	common.PasswordLoginEnabled = true
	common.GlobalApiRateLimitEnable = false
	common.SetMainDatabaseType("sqlite")
	common.SetLogDatabaseType("sqlite")
	require.NoError(t, db.AutoMigrate(
		&model.User{}, &model.TwoFA{}, &model.Log{}, &model.TeamTemplate{}, &model.TeamTemplateRole{},
		&model.Team{}, &model.TeamRole{}, &model.TeamExecutionSnapshot{}, &model.TeamProject{}, &model.TeamRun{},
		&model.TeamTask{}, &model.TeamTaskDependency{}, &model.TeamRunEvent{}, &model.TeamRoleSubmission{},
		&model.TeamSemanticAcceptance{}, &model.TeamExpertEscalation{}, &model.TeamProjectRepositoryBinding{},
		&model.TeamProjectProgressSnapshot{}, &model.TeamTaskResultReviewEpisode{}, &model.TeamProjectDocumentVersion{},
		&model.TeamToolOperation{}, &model.TeamGap{}, &model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{},
		&model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}, &model.TeamProjectGitTreeSpool{},
	))
	require.NoError(t, model.EnsureBuiltInTeamTemplates())
	password, err := common.Password2Hash("local-fixture-only")
	require.NoError(t, err)
	user := model.User{Id: 481, Username: "dashboard-fixture", Password: password, AffCode: "fixture481", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&model.User{Id: 482, Username: "dashboard-other", Password: password, AffCode: "fixture482", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Group: "default"}).Error)
	require.NoError(t, model.EnsureDefaultTeamsForUser(user.Id))
	var team model.Team
	require.NoError(t, db.Where("user_id = ?", user.Id).First(&team).Error)
	now := time.Now().Unix()
	ownerBytes, err := common.Marshal([]any{user.Id, ""})
	require.NoError(t, err)
	project := model.TeamProject{ID: "fixture-project", OwnerKey: service.TeamBytesDigest(ownerBytes), SourceKey: "fixture-source-481", UserID: user.Id, TeamID: team.ID, ProjectKey: "fixture", DisplayName: "本地合成验收项目", AIEnabled: true, RepositoryBindingID: "fixture-binding", Version: 1, CreatedAt: now - 7*3600}
	require.NoError(t, db.Create(&project).Error)
	require.NoError(t, db.Create(&model.TeamProject{ID: "fixture-disabled", OwnerKey: project.OwnerKey, SourceKey: "fixture-disabled-source", UserID: user.Id, TeamID: team.ID, ProjectKey: "disabled", DisplayName: "未启用团队的项目"}).Error)
	// This binding is synthetic display data, not a real remote verification.
	require.NoError(t, db.Create(&model.TeamProjectRepositoryBinding{ID: "fixture-binding", OwnerKey: project.OwnerKey, ProjectID: project.ID, RepositoryID: "fixture-repository", NormalizedRemote: "https://example.invalid/fixture/project.git", Branch: "main", AuthorizationRef: "synthetic-display-authorization", State: "verified", Private: true, VerifiedAt: now - 100, GitObjectFormat: "sha1"}).Error)
	config, err := common.Marshal(model.TeamExecutionConfig{SchemaVersion: 1, TeamID: team.ID, Roles: []model.TeamExecutionRole{{RoleKey: "main_program", DefaultName: "开发岗位"}, {RoleKey: "expert", DefaultName: "专家岗位"}}})
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 481, TeamID: team.ID, UserID: user.Id, ConfigJSON: string(config), Digest: service.TeamBytesDigest(config)}).Error)
	run := model.TeamRun{ID: "fixture-run", OwnerKey: project.OwnerKey, UserID: user.Id, TeamID: team.ID, ProjectID: project.ID, ConfigSnapshotID: 481, ConfigSnapshotDigest: service.TeamBytesDigest(config), Version: 1, WorkerEpoch: 1, State: "running", CreatedAt: now - 7*3600, EventSequence: 1}
	require.NoError(t, db.Create(&run).Error)
	for i := 0; i < 6; i++ {
		task := model.TeamTask{ID: fmt.Sprintf("fixture-task-%d", i), RunID: run.ID, TaskKey: fmt.Sprintf("拆分任务%d", i+1), RoleKey: "main_program", PlanVersion: 1, Version: 1, Ordinal: i, State: "ready", Specification: `{"title":"验证文档与任务版本对应","goal":"保留真实回执"}`, TaskLineageID: fmt.Sprintf("fixture-lineage-%d", i), TimingStatus: "verified", CreatedAt: now - 7*3600}
		if i == 0 {
			task.State, task.FirstStartedAt, task.CurrentAttemptStartedAt, task.AttemptCount = "running", now-7*3600, now-3600, 2
			task.DocumentVersionIDsJSON, task.DocumentBindingStatus = `["fixture-document-v1"]`, "bound"
		}
		require.NoError(t, db.Create(&task).Error)
	}
	body := model.TeamDocument("# 本地合成设计原件\r\n版本一：绑定任务与对应 Git 版本。\n")
	require.NoError(t, db.Create(&model.TeamProjectDocumentVersion{ID: "fixture-document-v1", DocumentID: "fixture-document", OwnerKey: project.OwnerKey, ProjectID: project.ID, LogicalPath: "docs/项目设计.md", Kind: "design", Revision: 1, Content: &body, ContentEncoding: "utf8", ContentSHA256: service.TeamBytesDigest([]byte(body)), Bytes: int64(len(body)), ReceivedAt: now, Availability: "received", ContentType: "text/markdown", AdoptedTaskIDsJSON: `["fixture-task-0"]`}).Error)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(gin.Recovery(), middleware.RequestId())
	key := make([]byte, 32)
	_, err = rand.Read(key)
	require.NoError(t, err)
	store := cookie.NewStore(key)
	store.Options(sessions.Options{Path: "/", MaxAge: 1200, HttpOnly: true, SameSite: http.SameSiteStrictMode})
	engine.Use(sessions.Sessions("team-local-fixture", store))
	engine.POST("/api/user/login", controller.Login)
	engine.GET("/api/user/logout", controller.Logout)
	group := engine.Group("/api/team", middleware.UserAuth())
	group.GET("/instances", controller.ListUserTeams)
	group.GET("/templates", controller.ListTeamTemplates)
	registerTeamDashboardRoutes(group)
	listener, err := net.Listen("tcp", "127.0.0.1:48131")
	require.NoError(t, err)
	server := &http.Server{Handler: engine, ReadHeaderTimeout: 5 * time.Second}
	finished := make(chan error, 1)
	go func() { finished <- server.Serve(listener) }()
	ready, err := common.Marshal(map[string]any{"schema": "team.browser.fixture/v1", "url": "http://" + listener.Addr().String(), "started_at": now, "expires_at": now + 1200, "synthetic_data": true, "production_changed": false, "model_calls": 0, "database": dbPath})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(runtimeDir, "ready.json"), ready, 0600))
	t.Logf("local UserAuth fixture ready: %s", listener.Addr())
	deadline := time.NewTimer(20 * time.Minute)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for running := true; running; {
		select {
		case <-deadline.C:
			running = false
		case <-ticker.C:
			if _, err := os.Stat(filepath.Join(runtimeDir, "stop")); err == nil {
				running = false
			}
		}
	}
	stop, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, server.Shutdown(stop))
	require.ErrorIs(t, <-finished, http.ErrServerClosed)
}
