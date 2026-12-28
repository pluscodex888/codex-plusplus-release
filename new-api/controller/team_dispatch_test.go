package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func teamDispatchHTTPFixture(t *testing.T) (service.TeamOwner, service.TeamDispatchRequest, *service.TeamDispatchService) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TeamRun{}, &model.TeamTask{}, &model.TeamDispatchRecord{}, &model.TeamDispatchEvent{}))
	owner := service.TeamOwner{UserID: 71, AnswerUserID: "answer-http-71"}
	ownerBytes, err := json.Marshal([]any{owner.UserID, owner.AnswerUserID})
	require.NoError(t, err)
	ownerDigest := sha256.Sum256(ownerBytes)
	run := model.TeamRun{ID: "run-http-dispatch", OwnerKey: hex.EncodeToString(ownerDigest[:]), UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, SessionID: "session-http", WorkspaceEpoch: "epoch-http", Version: 2, WorkerEpoch: 3, State: "running"}
	task := model.TeamTask{ID: "task-http-dispatch", RunID: run.ID, TaskKey: "implementation", PlanVersion: run.Version, Version: 1, WorkerEpoch: run.WorkerEpoch, State: "ready"}
	require.NoError(t, db.Create(&run).Error)
	require.NoError(t, db.Create(&task).Error)
	req := service.TeamDispatchRequest{RunID: run.ID, TaskID: task.ID, SessionID: run.SessionID, DispatchKey: "dispatch-http-1", WorkspaceEpoch: run.WorkspaceEpoch, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, TaskRevision: task.Version, Payload: []byte(`{"input":"http"}`)}
	s := &service.TeamDispatchService{DB: db}
	_, err = s.Enqueue(context.Background(), owner, req)
	require.NoError(t, err)
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })
	return owner, req, s
}

func teamDispatchHTTPContext(req *http.Request, writer *httptest.ResponseRecorder, owner service.TeamOwner, runID, dispatchID string) *gin.Context {
	c, _ := gin.CreateTestContext(writer)
	c.Request = req
	c.Params = gin.Params{{Key: "run_id", Value: runID}, {Key: "dispatch_id", Value: dispatchID}}
	c.Set("id", owner.UserID)
	common.SetContextKey(c, constant.ContextKeyAnswerUserID, owner.AnswerUserID)
	return c
}

func TestTeamDispatchHTTPWatchAndStatusRemainOwnerBound(t *testing.T) {
	gin.SetMode(gin.TestMode)
	owner, req, s := teamDispatchHTTPFixture(t)
	var row model.TeamDispatchRecord
	require.NoError(t, s.DB.Where("dispatch_key = ?", req.DispatchKey).First(&row).Error)
	watchReq := httptest.NewRequest(http.MethodGet, "/api/team/runs/"+req.RunID+"/dispatches?session_id="+req.SessionID+"&workspace_epoch="+req.WorkspaceEpoch+"&run_version=2&worker_epoch=3", nil)
	watchRec := httptest.NewRecorder()
	c := teamDispatchHTTPContext(watchReq, watchRec, owner, req.RunID, row.ID)
	WatchTeamDispatch(c)
	require.Equal(t, http.StatusOK, watchRec.Code)
	var watchBody struct {
		Data struct {
			Cursor int64 `json:"cursor"`
			Items  []struct {
				Record struct {
					ID string `json:"id"`
				} `json:"record"`
				Events []struct {
					ID int64 `json:"id"`
				} `json:"events"`
			} `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(watchRec.Body.Bytes(), &watchBody))
	require.Len(t, watchBody.Data.Items, 1)
	require.Equal(t, row.ID, watchBody.Data.Items[0].Record.ID)
	require.NotZero(t, watchBody.Data.Cursor)

	statusReq := httptest.NewRequest(http.MethodGet, "/api/team/runs/"+req.RunID+"/dispatches/"+row.ID+"?task_id="+req.TaskID+"&session_id="+req.SessionID+"&workspace_epoch="+req.WorkspaceEpoch+"&run_version=2&worker_epoch=3&task_revision=1", nil)
	statusRec := httptest.NewRecorder()
	c = teamDispatchHTTPContext(statusReq, statusRec, owner, req.RunID, row.ID)
	GetTeamDispatchStatus(c)
	require.Equal(t, http.StatusOK, statusRec.Code)

	wrongReq := httptest.NewRequest(http.MethodGet, statusReq.URL.String(), nil)
	wrongRec := httptest.NewRecorder()
	c = teamDispatchHTTPContext(wrongReq, wrongRec, service.TeamOwner{UserID: 72, AnswerUserID: "other"}, req.RunID, row.ID)
	GetTeamDispatchStatus(c)
	require.Equal(t, http.StatusNotFound, wrongRec.Code)
}
