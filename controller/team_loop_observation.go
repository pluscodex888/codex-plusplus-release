package controller

import (
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ReceiveTeamLoopObservations(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2*1024*1024)
	raw, err := io.ReadAll(c.Request.Body)
	var input service.TeamLoopObservationInput
	if err != nil || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.DecodeJsonStrict(raw, &input) != nil || len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "invalid workflow observation payload")
		return
	}
	id, err := (service.TeamLoopObservationService{DB: model.DB}).Record(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("workflow_key"), input, time.Now().Unix())
	teamDashboardResponse(c, gin.H{"workflow_id": id, "evidence_status": "reported_git_references_not_independently_verified", "execution_authority": false}, err)
}

func GetTeamLoopObservationStatus(c *gin.Context) {
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "workflow status does not accept query parameters")
		return
	}
	result, err := (service.TeamLoopObservationService{DB: model.DB}).Status(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), c.Param("workflow_key"), time.Now().Unix())
	teamDashboardResponse(c, result, err)
}
