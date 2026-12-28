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

func ListTeamVisualDesignCandidates(c *gin.Context) {
	invalid := &dto.TeamProtocolError{Code: "team_visual_design_directory_invalid", Message: "visual design directory accepts only an optional candidate cursor", HTTPStatus: http.StatusBadRequest}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		teamRuntimeError(c, invalid)
		return
	}
	for key, values := range query {
		if key != "after_candidate_id" || len(values) != 1 || values[0] == "" {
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
	result, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).List(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), query.Get("after_candidate_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
