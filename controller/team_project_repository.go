package controller

import (
	"github.com/QuantumNous/new-api/common"
	"io"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func ListTeamProjectRepositoryChoices(c *gin.Context) {
	registry, err := service.LoadTeamProjectRepositoryRegistry()
	if err != nil {
		teamFailure(c, 503, "repository registry unavailable")
		return
	}
	items := []gin.H{}
	for _, entry := range registry.Entries {
		if _, ok := registry.ForUser(c.GetInt("id"), entry.ID); ok {
			items = append(items, gin.H{"repository_id": entry.ID, "provider": entry.Provider, "remote_url": entry.Remote, "branch": entry.Branch, "default": entry.Default, "authorization_required": true, "credential_loader_configured": !strings.HasPrefix(entry.Remote, "https://") || entry.CredentialHelper != ""})
		}
	}
	c.Header("Cache-Control", "private, no-store")
	teamOK(c, gin.H{"items": items})
}

func BindTeamProjectRepository(c *gin.Context) {
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	body, readErr := io.ReadAll(c.Request.Body)
	var input service.TeamProjectRepositoryInput
	if readErr != nil || common.ValidateJSONNoDuplicateObjectKeys(body) != nil || common.DecodeJsonStrict(body, &input) != nil {
		teamFailure(c, 400, "invalid repository authorization")
		return
	}
	registry, err := service.LoadTeamProjectRepositoryRegistry()
	if err != nil {
		teamFailure(c, 503, "repository registry unavailable")
		return
	}
	binding, err := (service.TeamProjectRepositoryService{DB: model.DB, Registry: registry}).Bind(c.Request.Context(), c.GetInt("id"), c.Param("project_id"), input)
	if err != nil {
		teamDashboardResponse(c, nil, err)
		return
	}
	teamOK(c, gin.H{"binding_id": binding.ID, "repository_id": binding.RepositoryID, "revision": binding.Revision, "state": binding.State, "ai_enabled": input.AIEnabled})
}
