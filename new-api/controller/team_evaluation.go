package controller

import (
	"context"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func FreezeTeamEvaluation(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "evaluation does not accept query selectors")
		return
	}
	var input service.TeamEvaluationInput
	if !decodeTeamRequest(c, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	data, err := (service.TeamEvaluationService{DB: model.DB}).Freeze(ctx, c.GetInt("id"), id, input, teamEvaluationPriceResolver(ctx, c.GetInt("id")))
	teamDashboardResponse(c, data, err)
}

// Load current pricing only for a genuinely new plan. Replay does not depend
// on today's catalog, and no caller-provided price can enter this resolver.
func teamEvaluationPriceResolver(ctx context.Context, userID int) service.TeamUsagePriceResolver {
	var resolver service.TeamUsagePriceResolver
	return func(name, group, effort string) (types.PriceData, string, error) {
		if resolver == nil {
			var user model.User
			if err := model.DB.WithContext(ctx).Select("id", "group").First(&user, userID).Error; err != nil {
				return types.PriceData{}, "", err
			}
			catalog, err := model.GetEnabledModelPoolCatalogContext(ctx)
			if err != nil {
				return types.PriceData{}, "", err
			}
			resolver = teamUsagePriceResolver(ctx, user.Id, user.Group, catalog)
		}
		return resolver(name, group, effort)
	}
}

func StartTeamEvaluationRun(c *gin.Context) {
	if !teamPlannerEnabled() {
		teamFailure(c, http.StatusServiceUnavailable, "team planner is disabled")
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "evaluation does not accept query selectors")
		return
	}
	var input service.TeamEvaluationStartRequest
	if !decodeTeamControl(c, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	data, err := teamRuntimeRunService(ctx).StartEvaluation(ctx, teamRuntimeOwner(c), input, teamEvaluationPriceResolver(ctx, c.GetInt("id")))
	if err != nil {
		teamRuntimeError(c, err)
		return
	}
	// StartEvaluation has committed both records; only now may a model be prepared.
	if data.Run.State == "planning" {
		if err = EnqueueTeamPlanner(c, data.Run.RunID); err != nil {
			c.JSON(http.StatusOK, gin.H{"success": true, "data": data, "planning_deferred": true})
			return
		}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func GetTeamEvaluation(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "evaluation does not accept query selectors")
		return
	}
	data, err := (service.TeamEvaluationService{DB: model.DB}).Read(c.Request.Context(), c.GetInt("id"), id, c.Param("evaluation_id"))
	teamDashboardResponse(c, data, err)
}

func CaptureTeamEvaluationResult(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "evaluation does not accept query selectors")
		return
	}
	var input struct {
		IdempotencyKey string `json:"idempotency_key"`
	}
	if !decodeTeamRequest(c, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	data, err := (service.TeamEvaluationService{DB: model.DB}).Capture(ctx, c.GetInt("id"), id, c.Param("evaluation_id"), input.IdempotencyKey)
	teamDashboardResponse(c, data, err)
}

func GetTeamEvaluationResult(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "evaluation does not accept query selectors")
		return
	}
	data, err := (service.TeamEvaluationService{DB: model.DB}).ReadResult(c.Request.Context(), c.GetInt("id"), id, c.Param("evaluation_id"), c.Param("result_id"))
	teamDashboardResponse(c, data, err)
}

func SubmitTeamEvaluationQualityReview(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "quality review does not accept query selectors")
		return
	}
	var input service.TeamEvaluationQualityReviewInput
	if !decodeTeamRequest(c, &input) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	defer cancel()
	data, err := (service.TeamEvaluationService{DB: model.DB}).SubmitQualityReview(ctx, c.GetInt("id"), id, c.Param("evaluation_id"), c.Param("result_id"), input)
	teamDashboardResponse(c, data, err)
}

func GetTeamEvaluationQualityReview(c *gin.Context) {
	id, ok := parseTeamID(c)
	if !ok {
		return
	}
	if len(c.Request.URL.Query()) != 0 {
		teamFailure(c, 400, "quality review does not accept query selectors")
		return
	}
	data, err := (service.TeamEvaluationService{DB: model.DB}).ReadQualityReview(c.Request.Context(), c.GetInt("id"), id, c.Param("evaluation_id"), c.Param("result_id"), c.Param("review_id"))
	teamDashboardResponse(c, data, err)
}
