package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func teamDispatchIntQuery(c *gin.Context, name string, defaultValue int64) (int64, bool) {
	value := c.Query(name)
	if value == "" {
		return defaultValue, true
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_dispatch_invalid", Message: "invalid dispatch query", HTTPStatus: http.StatusBadRequest})
		return 0, false
	}
	return parsed, true
}

// WatchTeamDispatch is a solicited, non-blocking inbox read. It never starts
// a model or changes a dispatch; the durable event ID is the reconnect cursor.
func WatchTeamDispatch(c *gin.Context) {
	runVersion, ok := teamDispatchIntQuery(c, "run_version", 0)
	if !ok {
		return
	}
	workerEpoch, ok := teamDispatchIntQuery(c, "worker_epoch", 0)
	if !ok {
		return
	}
	afterEventID, ok := teamDispatchIntQuery(c, "after_event_id", 0)
	if !ok {
		return
	}
	limit, ok := teamDispatchIntQuery(c, "limit", 100)
	if !ok {
		return
	}
	result, err := (service.TeamDispatchService{DB: model.DB}).Watch(c.Request.Context(), teamRuntimeOwner(c), service.TeamDispatchWatchQuery{
		RunID: c.Param("run_id"), SessionID: c.Query("session_id"), WorkspaceEpoch: c.Query("workspace_epoch"),
		RunVersion: runVersion, WorkerEpoch: workerEpoch, AfterEventID: afterEventID, Limit: int(limit),
	})
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func dispatchReplayQuery(c *gin.Context) (service.TeamDispatchReplayQuery, bool) {
	runVersion, ok := teamDispatchIntQuery(c, "run_version", 0)
	if !ok {
		return service.TeamDispatchReplayQuery{}, false
	}
	workerEpoch, ok := teamDispatchIntQuery(c, "worker_epoch", 0)
	if !ok {
		return service.TeamDispatchReplayQuery{}, false
	}
	taskRevision, ok := teamDispatchIntQuery(c, "task_revision", 0)
	if !ok {
		return service.TeamDispatchReplayQuery{}, false
	}
	return service.TeamDispatchReplayQuery{RecordID: c.Param("dispatch_id"), RunID: c.Param("run_id"), TaskID: c.Query("task_id"), SessionID: c.Query("session_id"), WorkspaceEpoch: c.Query("workspace_epoch"), RunVersion: runVersion, WorkerEpoch: workerEpoch, TaskRevision: taskRevision}, true
}

func GetTeamDispatchStatus(c *gin.Context) {
	query, ok := dispatchReplayQuery(c)
	if !ok {
		return
	}
	record, err := (service.TeamDispatchService{DB: model.DB}).Status(c.Request.Context(), teamRuntimeOwner(c), query)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": record})
}

type teamDispatchAckBody struct {
	TaskID          string `json:"task_id"`
	SessionID       string `json:"session_id"`
	WorkspaceEpoch  string `json:"workspace_epoch"`
	RunVersion      int64  `json:"run_version"`
	WorkerEpoch     int64  `json:"worker_epoch"`
	TaskRevision    int64  `json:"task_revision"`
	AckID           string `json:"ack_id"`
	ObservedEventID int64  `json:"observed_event_id"`
}

func AcknowledgeTeamDispatch(c *gin.Context) {
	var body teamDispatchAckBody
	if !decodeTeamControl(c, &body) {
		return
	}
	record, err := (service.TeamDispatchService{DB: model.DB}).Acknowledge(c.Request.Context(), teamRuntimeOwner(c), service.TeamDispatchAckRequest{
		RecordID: c.Param("dispatch_id"), RunID: c.Param("run_id"), TaskID: body.TaskID, SessionID: body.SessionID,
		WorkspaceEpoch: body.WorkspaceEpoch, RunVersion: body.RunVersion, WorkerEpoch: body.WorkerEpoch,
		TaskRevision: body.TaskRevision, AckID: body.AckID, ObservedEventID: body.ObservedEventID,
	})
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": record})
}
