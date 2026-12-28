package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

// The parent is the existing UserAuth /team group. No execution gate or token
// middleware is involved: an OFF team still has readable owned history.
func registerTeamDashboardRoutes(team *gin.RouterGroup) {
	projects := team.Group("/dashboard/projects")
	projects.GET("/repository-choices", controller.ListTeamProjectRepositoryChoices)
	projects.GET("", controller.ListTeamDashboardProjects)
	projects.POST("", middleware.CriticalRateLimit(), controller.RegisterTeamDashboardProject)
	projects.POST("/:project_id/repository", middleware.CriticalRateLimit(), controller.BindTeamProjectRepository)
	projects.GET("/:project_id/progress", controller.GetTeamDashboardProgress)
	projects.GET("/:project_id/runs/:run_id/roles/:role_key/activities", controller.GetTeamDashboardRoleActivity)
	projects.GET("/:project_id/record-status", controller.GetTeamProjectRecordStatus)
	projects.GET("/:project_id/loop-reviews", controller.GetTeamLoopDashboard)
	projects.POST("/:project_id/workflows/:workflow_key/observations", middleware.CriticalRateLimit(), controller.ReceiveTeamLoopObservations)
	projects.GET("/:project_id/workflows/:workflow_key/loop-review", controller.GetTeamLoopObservationStatus)
	projects.GET("/:project_id/tasks/:task_id", controller.GetTeamDashboardTask)
	projects.GET("/:project_id/documents", controller.ListTeamDashboardDocuments)
	projects.POST("/:project_id/documents", middleware.CriticalRateLimit(), controller.ReceiveTeamProjectDocument)
	projects.POST("/:project_id/documents/import-git", middleware.CriticalRateLimit(), controller.ImportTeamProjectGitDocuments)
	projects.GET("/:project_id/documents/:document_id/versions", controller.ListTeamDashboardDocuments)
	projects.GET("/:project_id/documents/:document_id/versions/:version_id", controller.GetTeamDashboardDocumentBody)
	projects.GET("/:project_id/documents/:document_id/versions/:version_id/download", controller.DownloadTeamProjectDocument)
	projects.HEAD("/:project_id/documents/:document_id/versions/:version_id/download", controller.DownloadTeamProjectDocument)
	projects.POST("/:project_id/documents/:document_id/versions/:version_id/restore", middleware.CriticalRateLimit(), controller.RestoreTeamProjectDocument)
	projects.GET("/:project_id/evidence-versions", controller.ListTeamDashboardEvidenceVersions)
}
