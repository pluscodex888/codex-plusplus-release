package controller

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func contextReceiptControllerRouter(owner service.TeamOwner) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", owner.UserID)
		common.SetContextKey(c, constant.ContextKeyAnswerUserID, owner.AnswerUserID)
	})
	r.POST("/adopt", SubmitTeamContext)
	r.GET("/receipts/:receipt_id", GetTeamContextReceipt)
	return r
}

func contextReceiptControllerFixture(t *testing.T) (service.TeamOwner, dto.TeamContextReceipt, model.TeamContextReceipt) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prior := model.DB
	t.Cleanup(func() { model.DB = prior })
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	model.DB = db
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&model.Team{}, &model.TeamProject{}, &model.TeamWorkspaceBinding{}, &model.TeamContextReceipt{}))
	require.NoError(t, db.Create(&model.Team{ID: 11, UserID: 1, TemplateID: 1, TemplateKey: "small_elite"}).Error)
	owner := service.TeamOwner{UserID: 1, AnswerUserID: "receipt-owner"}
	handoff := `{"schema_version":1,"project_key":"receipt-project","state_epoch":"state1","revision":1,"goal":"keep history"}`
	handoffDigest, err := service.TeamHandoffDigest([]byte(handoff))
	require.NoError(t, err)
	handoff = strings.TrimSuffix(handoff, "}") + `,"payload_digest":"` + handoffDigest + `"}`
	capabilities := json.RawMessage(`{"tools":["exec"],"cancel":true}`)
	capDigest, err := service.TeamJSONDigest(capabilities)
	require.NoError(t, err)
	e := dto.TeamContextEnvelope{
		ProtocolVersion: 1, ClientInstanceID: "client1", WorkspaceID: "workspace1", WorkspaceEpoch: "epoch1",
		ProjectKey: "receipt-project", TeamID: "11", SessionID: "session1", BranchID: "main", ClientTurnID: "turn1", IdempotencyKey: "idem1",
		History: dto.TeamContextHistory{Mode: "full", Items: []json.RawMessage{
			json.RawMessage(`{"type":"message","role":"user","content":"private-owner-history <>&\u2028黄鹂","opaque":{"n":9007199254740993,"scale":1.2300}}`),
			json.RawMessage(`{"type":"function_call","id":"fc1","call_id":"call:1","name":"exec","arguments":"{}"}`),
			json.RawMessage(`{"type":"function_call_output","id":"out1","call_id":"call:1","output":"ok"}`),
		}},
		Handoff:           dto.TeamContextHandoff{Epoch: "state1", Revision: 1, Content: handoff, PayloadDigest: handoffDigest, FileDigest: service.TeamBytesDigest([]byte(handoff))},
		WorkspaceManifest: json.RawMessage(`{"files":[]}`), ToolsCapabilities: capabilities, CapabilitiesDigest: capDigest, CurrentGoal: "continue",
	}
	body, err := common.Marshal(e)
	require.NoError(t, err)
	w := httptest.NewRecorder()
	contextReceiptControllerRouter(owner).ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/adopt", bytes.NewReader(body)))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var accepted struct {
		Success bool                   `json:"success"`
		Data    dto.TeamContextReceipt `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &accepted))
	require.True(t, accepted.Success)
	var fields struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &fields))
	assert.Len(t, fields.Data, 7, "normal context submission must not echo history")
	assert.NotContains(t, fields.Data, "history")
	assert.Regexp(t, `^[0-9a-f]{32}$`, accepted.Data.ContextReceiptID)
	stored, err := (service.TeamContextService{DB: db}).Read(t.Context(), owner, accepted.Data.ContextReceiptID)
	require.NoError(t, err)
	return owner, accepted.Data, *stored
}

func TestTeamContextReceiptControllerReturnsExactStoredSnapshot(t *testing.T) {
	owner, accepted, stored := contextReceiptControllerFixture(t)
	w := httptest.NewRecorder()
	contextReceiptControllerRouter(owner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/receipts/"+accepted.ContextReceiptID, nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var body struct {
		Success bool                           `json:"success"`
		Data    dto.TeamContextReceiptSnapshot `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &body))
	assert.True(t, body.Success)
	assert.Equal(t, accepted, body.Data.TeamContextReceipt)
	assert.Equal(t, []byte(stored.HistoryJSON), []byte(body.Data.History))
	assert.Equal(t, service.TeamBytesDigest([]byte(stored.HistoryJSON)), body.Data.HistoryDigest)
	assert.Contains(t, string(body.Data.History), "9007199254740993")
	assert.Contains(t, string(body.Data.History), "1.2300")
	assert.NotContains(t, w.Body.String(), owner.AnswerUserID)
	var fields struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &fields))
	assert.Len(t, fields.Data, 9)
	var after model.TeamContextReceipt
	require.NoError(t, model.DB.First(&after, "id = ?", accepted.ContextReceiptID).Error)
	assert.Equal(t, stored, after)
	assert.False(t, model.DB.Migrator().HasTable(&model.TeamRun{}))
}

func TestTeamContextReceiptControllerIsolationMissingAndCorruption(t *testing.T) {
	owner, accepted, _ := contextReceiptControllerFixture(t)
	for _, tc := range []struct {
		name   string
		owner  service.TeamOwner
		id     string
		status int
		code   string
	}{
		{"untrusted headers", service.TeamOwner{}, accepted.ContextReceiptID, 401, "team_auth_required"},
		{"different New API user", service.TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, accepted.ContextReceiptID, 404, "team_context_not_found"},
		{"different Answer user", service.TeamOwner{UserID: owner.UserID, AnswerUserID: "other"}, accepted.ContextReceiptID, 404, "team_context_not_found"},
		{"missing receipt", owner, common.GetUUID(), 404, "team_context_not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/receipts/"+tc.id+"?user_id=1&answer_user_id="+owner.AnswerUserID, nil)
			req.Header.Set("X-Answer-User-Id", owner.AnswerUserID)
			req.Header.Set("New-Api-User", "1")
			w := httptest.NewRecorder()
			contextReceiptControllerRouter(tc.owner).ServeHTTP(w, req)
			assert.Equal(t, tc.status, w.Code, w.Body.String())
			assert.Contains(t, w.Body.String(), tc.code)
			assert.NotContains(t, w.Body.String(), "private-owner-history")
			assert.NotContains(t, w.Body.String(), `"history"`)
		})
	}
	require.NoError(t, model.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", accepted.ContextReceiptID).Update("history_json", `[]`).Error)
	w := httptest.NewRecorder()
	contextReceiptControllerRouter(owner).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/receipts/"+accepted.ContextReceiptID, nil))
	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), "team_context_integrity_error")
	assert.NotContains(t, w.Body.String(), "private-owner-history")
	assert.NotContains(t, w.Body.String(), `"history"`)
}
