package controller

import (
	"io"
	"net/http"
	"net/url"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ListTeamVisualDecisions(c *gin.Context) {
	invalid := &dto.TeamProtocolError{Code: "team_visual_decision_directory_invalid", Message: "visual decision directory accepts only one optional decision cursor and an empty body", HTTPStatus: http.StatusBadRequest}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		teamRuntimeError(c, invalid)
		return
	}
	for key, values := range query {
		if key != "after_decision_id" || len(values) != 1 {
			teamRuntimeError(c, invalid)
			return
		}
	}
	if c.Request.Body == nil {
		c.Request.Body = http.NoBody
	}
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 0)
	defer reader.Close()
	if _, err = io.ReadAll(reader); err != nil {
		teamRuntimeError(c, invalid)
		return
	}
	result, err := (service.TeamVisualConfirmationService{DB: model.DB}).ListDecisions(c.Request.Context(), teamRuntimeOwner(c), c.Param("project_id"), query.Get("after_decision_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
