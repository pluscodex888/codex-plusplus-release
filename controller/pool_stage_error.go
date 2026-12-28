package controller

import (
	"errors"
	"net/http"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
)

// poolStageAdmissionError keeps pool readiness failures separate from model
// pricing failures. A missing/expired/unverifiable signed manifest is a
// temporary pool admission condition; it must not be recorded as
// model_price_error or trigger a pricing fallback. Genuine missing prices are
// classified by helper.ModelPriceHelper as model_price_not_configured.
func poolStageAdmissionError(err error) *types.NewAPIError {
	if errors.Is(err, service.ErrPoolImagePermission) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode("pool_image_model_forbidden"), http.StatusForbidden, types.ErrOptionWithSkipRetry())
	}
	if errors.Is(err, service.ErrPoolStageNotReady) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode("pool_stage_disabled"), http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
	}
	return types.NewErrorWithStatusCode(err, types.ErrorCodeModelPriceError, http.StatusServiceUnavailable, types.ErrOptionWithSkipRetry())
}
