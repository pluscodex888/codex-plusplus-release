package middleware

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/errorregression"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

func admitPublicRequestModel(c *gin.Context, requested string) bool {
	publicName := requested
	// getModelRequest creates the native compact capability internally. Admit
	// its public base model; do not expose that derivative to ordinary requests.
	if strings.HasPrefix(c.Request.URL.Path, "/v1/responses/compact") {
		publicName = strings.TrimSuffix(publicName, ratio_setting.CompactModelSuffix)
	}
	// Rejections happen before channel metadata is bound. Keep their public
	// model in the private regression index too; this must not select a route.
	errorregression.Metadata(c.Request.Context(), publicName, "")
	allowed, err := model.IsPublicModelAvailable(c.Request.Context(), publicName)
	if err != nil {
		abortWithOpenAiMessage(c, http.StatusServiceUnavailable, "model catalog temporarily unavailable", types.ErrorCodeModelNotFound)
		return false
	}
	if !allowed {
		abortWithOpenAiMessage(c, http.StatusNotFound, "model is not enabled; select a model from /v1/models", types.ErrorCodeModelNotFound)
		return false
	}
	return true
}
