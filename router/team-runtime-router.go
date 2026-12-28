package router

import (
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/gin-gonic/gin"
)

const (
	teamVisualDisplayChallengeRoute = "/api/team/runs/:run_id/visual-design-candidates/:candidate_id/display-challenges"
	teamVisualDisplayReceiptRoute   = "/api/team/visual-display-challenges/:challenge_id/receipts"
	teamVisualUserDecisionRoute     = "/api/team/runs/:run_id/visual-design-candidates/:candidate_id/decisions"
	teamVisualRevokeDecisionRoute   = "/api/team/projects/:project_id/visual-design-decisions/:decision_id/revoke"
	teamVisualRevokeContextRoute    = "/api/team/projects/:project_id/visual-design-decisions/:decision_id/revoke-context"
)

func registerTeamRuntimeRoutes(apiRouter *gin.RouterGroup) {
	// Recovery identity discovery survives disabled discovery/context/execution.
	// It does not advertise a directory, budget, grant or permission to start work.
	apiRouter.GET("/team/recovery/capabilities", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.GetTeamResultRecoveryCapabilities)
	commandRuntime := apiRouter.Group("/team/command-runtime-registrations")
	commandRuntime.POST("", middleware.TeamContextGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamCommandGatewaySource(true), controller.RegisterTeamCommandRuntime)
	receipts := apiRouter.Group("/team/context-receipts")
	receipts.Use(middleware.TeamContextGate(), middleware.TokenAuth())
	receipts.GET("/:receipt_id", controller.GetTeamContextReceipt)
	bridges := apiRouter.Group("/team/session-bridges")
	bridges.Use(middleware.TeamContextGate(), middleware.TokenAuth())
	bridges.POST("", controller.PrepareTeamSessionBridge)
	bridges.GET("/:intent_id", controller.GetTeamSessionBridge)
	bridges.POST("/:intent_id/ack", controller.AcknowledgeTeamSessionBridge)
	bridges.POST("/:intent_id/history", controller.ImportTeamSessionBridgeHistory)
	bridges.GET("/:intent_id/history", controller.GetTeamSessionBridgeHistory)
	contextRoutes := apiRouter.Group("/team/projects")
	contextRoutes.Use(middleware.TeamContextGate(), middleware.TokenAuth())
	contextRoutes.POST("/adopt", controller.SubmitTeamContext)
	// Registration metadata is independent from context sync and execution.
	projects := apiRouter.Group("/team/projects")
	projects.Use(middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner())
	projects.GET("/capabilities", controller.GetTeamProjectMetadataCapabilities)
	projects.POST("/list", controller.ListTeamWorkspaceProjects)
	projects.POST("/:project_id/workspace-binding", controller.BindTeamProjectWorkspace)
	contextRoutes.POST("/:project_id/context", controller.SubmitTeamContext)
	// Candidate registration records unapproved design inputs. It neither
	// requires nor enables model scheduling, grants or semantic acceptance.
	visualCandidates := apiRouter.Group("/team/runs")
	visualCandidates.POST("/:run_id/visual-design-candidates", middleware.TeamContextGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), controller.RegisterTeamVisualDesignCandidate)
	// Historical proposals remain observable after new context work is disabled.
	visualCandidates.GET("/:run_id/visual-design-candidates", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.ListTeamVisualDesignCandidates)
	visualCandidates.GET("/:run_id/visual-design-candidates/:candidate_id", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.GetTeamVisualDesignCandidate)
	visualCandidates.GET("/:run_id/visual-design-candidates/:candidate_id/sources", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.GetTeamVisualDesignCandidateSources)
	// These routes record a challenge or a device-signed display report only.
	// They cannot approve a design or issue an execution grant. v1 provenance
	// and direct API keys alone are insufficient for either new write.
	visualCandidates.POST("/:run_id/visual-design-candidates/:candidate_id/display-challenges", middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(teamVisualDisplayChallengeRoute), controller.CreateTeamVisualDisplayChallenge)
	visualDisplays := apiRouter.Group("/team/visual-display-challenges")
	visualDisplays.POST("/:challenge_id/receipts", middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(teamVisualDisplayReceiptRoute), controller.RecordTeamVisualDisplayReceipt)
	// Persistent decisions do not issue grants or enable execution. Revocation
	// and recovery remain available with all execution/context switches off.
	visualCandidates.POST("/:run_id/visual-design-candidates/:candidate_id/decisions", middleware.TeamControlProtocolGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(teamVisualUserDecisionRoute), controller.RecordTeamVisualUserDecision)
	visualDecisions := apiRouter.Group("/team/projects/:project_id/visual-design-decisions")
	visualDecisions.POST("/:decision_id/revoke", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(teamVisualRevokeDecisionRoute), controller.RevokeTeamVisualDecision)
	visualDecisions.POST("/:decision_id/revoke-context", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), middleware.TeamVisualGatewayDeviceSource(teamVisualRevokeContextRoute), controller.GetTeamVisualRevokeContext)
	visualDecisions.GET("", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.LookupTeamVisualDecision)
	visualDecisions.GET("/directory", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.ListTeamVisualDecisions)
	visualDecisions.GET("/:decision_id", middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner(), controller.GetTeamVisualDecision)
	execution := apiRouter.Group("/team/runs")
	execution.Use(middleware.TeamExecutionGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner())
	execution.POST("", middleware.TeamCommandGatewaySource(false), controller.StartTeamRun)
	execution.POST("/evaluations", middleware.TeamCommandGatewaySource(false), controller.StartTeamEvaluationRun)
	execution.POST("/:run_id/operations/admit", middleware.TeamCommandGatewaySource(false), controller.AdmitTeamToolOperation)
	execution.POST("/:run_id/operations/begin", middleware.TeamCommandGatewaySource(false), controller.BeginTeamToolOperation)
	execution.POST("/:run_id/tasks/:task_id/budget-recovery", middleware.TeamCommandGatewaySource(true), controller.RecoverTeamTaskBudget)
	grants := apiRouter.Group("/team/runs")
	grants.POST("/:run_id/grants", middleware.TeamGrantExecutionGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamCommandGatewaySource(false), controller.IssueTeamGrant)
	// Independent check claims still require the existing grant gates and
	// authenticated owner. A check purpose or capability string alone never
	// bypasses the service's frozen input, scope, budget and execution checks.
	grants.POST("/:run_id/flow-checks/:check_id/claim", middleware.TeamGrantExecutionGate(), middleware.TokenAuth(), middleware.TeamAuthenticatedOwner(), middleware.TeamCommandGatewaySource(false), controller.ClaimTeamFlowCheck)
	control := apiRouter.Group("/team/runs")
	control.Use(middleware.TeamControlProtocolGate(), middleware.TokenAuthReadOnly(), middleware.TeamAuthenticatedOwner())
	control.POST("/lookup", controller.LookupTeamRun)
	control.GET("/:run_id", controller.GetTeamRun)
	control.GET("/:run_id/events", controller.GetTeamRunEvents)
	control.GET("/:run_id/waits", controller.GetTeamWaits)
	control.GET("/:run_id/flow-checks", controller.GetTeamFlowChecks)
	control.GET("/:run_id/tasks/:task_id/bundle", controller.GetTeamRoleBundle)
	// Planning resume is a control/recovery operation. It is deliberately
	// authenticated like the other control methods and cannot supply a new
	// prompt, model, or idempotency key.
	control.POST("/:run_id/plan", controller.PlanTeamRun)
	control.POST("/:run_id/cancel", controller.CancelTeamRun)
	control.POST("/:run_id/handoffs/:candidate_id/ack", middleware.TeamCommandGatewaySource(false), controller.AcceptTeamPlan)
	control.POST("/:run_id/handoffs/:candidate_id/recover-ack", middleware.TeamCommandGatewaySource(true), controller.RecoverTeamHandoffAck)
	control.POST("/:run_id/handoffs/:candidate_id/recover-ack/validate", middleware.TeamCommandGatewaySource(true), controller.ValidateTeamHandoffAck)
	// Saved local facts can be reconciled after withdrawal/stop without issuing
	// a new execution grant. Ordinary ACK semantics remain unchanged.
	control.GET("/:run_id/handoffs/:candidate_id/visual-recovery", controller.GetTeamVisualHandoffRecovery)
	control.POST("/:run_id/handoffs/:candidate_id/visual-recovery", controller.RecoverTeamVisualHandoff)
	control.POST("/:run_id/operations/result", controller.RecordTeamToolResult)
	control.GET("/:run_id/operations/:operation_id/start", controller.ReadTeamToolOperationStart)
	control.POST("/:run_id/image-artifacts/:artifact_id/ack", controller.AcknowledgeTeamImageArtifact)
	control.POST("/:run_id/reconcile", middleware.TeamCommandGatewaySource(false), controller.ReconcileTeamRun)
	control.POST("/:run_id/results", middleware.TeamCommandGatewaySource(false), controller.SubmitTeamRoleResult)
	control.POST("/:run_id/patrol/:report_id/expert-result", controller.SubmitTeamGoalPatrolExpertResult)
	// Dispatch inbox is a solicited control read. It is deliberately separate
	// from the model stream and remains available while execution is disabled.
	dispatch := control.Group("/:run_id/dispatches")
	dispatch.GET("", controller.WatchTeamDispatch)
	dispatch.GET("/:dispatch_id", controller.GetTeamDispatchStatus)
	dispatch.POST("/:dispatch_id/ack", controller.AcknowledgeTeamDispatch)
}
