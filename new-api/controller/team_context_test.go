package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamContextControllerRejectsUntrustedOwnerAndRouteMismatch(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/projects/:project_id/context", func(c *gin.Context) {
		c.Set("id", 1)
		common.SetContextKey(c, constant.ContextKeyAnswerUserID, "answer1")
		SubmitTeamContext(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/projects/a/context", bytes.NewBufferString(`{"project_id":"b"}`))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 400, w.Code)
	assert.Contains(t, w.Body.String(), "team_context_invalid")
	req = httptest.NewRequest(http.MethodPost, "/projects/a/context", bytes.NewBufferString(`{"project_id":"a","user_id":2,"answer_user_id":"other"}`))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 400, w.Code)
}

func TestTeamContextControllerBoundsBodiesBeforeStorage(t *testing.T) {
	r := gin.New()
	r.POST("/adopt", SubmitTeamContext)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest("POST", "/adopt", bytes.NewReader(bytes.Repeat([]byte("x"), dto.TeamContextByteBudget+1))))
	assert.Equal(t, 413, w.Code)
	assert.Contains(t, w.Body.String(), "team_context_too_large")
}

func TestTeamContextControllerMissingAuthenticationCannotWrite(t *testing.T) {
	prior := model.DB
	t.Cleanup(func() { model.DB = prior })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	r := gin.New()
	r.POST("/adopt", SubmitTeamContext)
	req := httptest.NewRequest("POST", "/adopt", bytes.NewBufferString(`{}`))
	req.Header.Set("X-Answer-User-ID", "spoof")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	assert.Equal(t, 401, w.Code)
	assert.Contains(t, w.Body.String(), "team_auth_required")
}
