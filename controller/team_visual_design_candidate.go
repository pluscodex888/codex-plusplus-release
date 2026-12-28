package controller

import (
	"errors"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// This is the manifest's raw-byte budget, not a model or image execution limit.
const teamVisualDesignCandidateBodyLimit = 64 * 1024

func RegisterTeamVisualDesignCandidate(c *gin.Context) {
	keys := c.Request.Header.Values("Idempotency-Key")
	if len(keys) != 1 || keys[0] == "" {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_design_invalid", Message: "exactly one Idempotency-Key header is required", HTTPStatus: http.StatusBadRequest})
		return
	}
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, teamVisualDesignCandidateBodyLimit)
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_design_too_large", Message: "visual design manifest exceeds the byte budget", HTTPStatus: http.StatusRequestEntityTooLarge})
		} else {
			teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_design_invalid", Message: "could not read visual design manifest", HTTPStatus: http.StatusBadRequest})
		}
		return
	}
	// Do not decode, wrap or remarshal: whitespace and number spellings are part
	// of the immutable request identity returned later through ManifestRaw.
	result, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).Register(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), keys[0], raw)
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func GetTeamVisualDesignCandidate(c *gin.Context) {
	// Reject a real body even when its declared length is unknown or zero.
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 0)
	defer reader.Close()
	if _, err := io.ReadAll(reader); err != nil {
		teamRuntimeError(c, &dto.TeamProtocolError{Code: "team_visual_design_invalid", Message: "visual design reads do not accept a request body", HTTPStatus: http.StatusBadRequest})
		return
	}
	result, err := (service.TeamVisualDesignCandidateService{DB: model.DB}).Read(c.Request.Context(), teamRuntimeOwner(c), c.Param("run_id"), c.Param("candidate_id"))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
