package controller

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamWorkerThreadsShareParentSessionAdmission(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "sessions.sqlite")), &gorm.Config{Logger: logger.Discard})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.SessionCreationIdentity{}, &model.SessionCreationQuota{}, &model.ContextSummarySession{}))
	old := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = old; sql, e := db.DB(); require.NoError(t, e); require.NoError(t, sql.Close()) })
	call := func(worker string, authorization *service.TeamRoleRelayAuthorization) *types.NewAPIError {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := `{"model":"test","metadata":{"aiopentool_team":"untrusted","session_id":"client-provided"}}`
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
		c.Request.Header.Set("Session_id", worker)
		common.SetContextKey(c, constant.ContextKeyUserId, 123)
		common.SetContextKey(c, constant.ContextKeyUserLevel, "A")
		if authorization != nil {
			c.Request = c.Request.WithContext(service.WithTeamRoleRelay(c.Request.Context(), &service.TeamRoleRelay{Authorization: authorization}))
		}
		defer common.CleanupBodyStorage(c)
		return admitUserSessionCreation(c, types.RelayFormatOpenAIResponses)
	}
	auth := &service.TeamRoleRelayAuthorization{Owner: service.TeamOwner{UserID: 123}, Metadata: service.TeamRoleRelayMetadata{RunID: "original"}, Run: model.TeamRun{ID: "original", UserID: 123, SessionID: "user-parent"}}
	for i := 0; i < 12; i++ {
		require.Nil(t, call(fmt.Sprintf("worker-%d", i), auth))
	}
	var count int64
	require.NoError(t, db.Model(&model.SessionCreationIdentity{}).Where("user_id = ?", 123).Count(&count).Error)
	require.EqualValues(t, 1, count)
	require.Nil(t, call("user-parent", nil), "ordinary continuation reuses the same parent identity")
	for i := 0; i < 3; i++ {
		require.Nil(t, call(fmt.Sprintf("ordinary-%d", i), nil))
	}
	rejected := call("ordinary-excess", nil)
	require.NotNil(t, rejected)
	require.Equal(t, 429, rejected.StatusCode, "client metadata must not bypass normal limits")
	require.Nil(t, call("another-worker", auth), "existing team continues during new-session cooldown")
	for _, mutate := range []func(*service.TeamRoleRelayAuthorization){func(a *service.TeamRoleRelayAuthorization) { a.Owner.UserID = 124 }, func(a *service.TeamRoleRelayAuthorization) { a.Run.UserID = 124 }, func(a *service.TeamRoleRelayAuthorization) { a.Run.SessionID = "" }, func(a *service.TeamRoleRelayAuthorization) { a.Metadata.RunID = "foreign" }} {
		bad := *auth
		mutate(&bad)
		e := call("worker", &bad)
		require.NotNil(t, e)
		require.Equal(t, 403, e.StatusCode)
	}
}
