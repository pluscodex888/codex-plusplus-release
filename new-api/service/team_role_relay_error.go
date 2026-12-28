package service

import (
	"errors"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
)

// A trusted execution fence/budget rejection must remain a non-retryable
// protocol conflict rather than being disguised as a provider failure.
func TeamModelRelayError(err error, fallback types.ErrorCode) *types.NewAPIError {
	var protocol *dto.TeamProtocolError
	if errors.As(err, &protocol) {
		return types.NewErrorWithStatusCode(err, types.ErrorCode(protocol.Code), protocol.HTTPStatus, types.ErrOptionWithSkipRetry())
	}
	return types.NewError(err, fallback, types.ErrOptionWithSkipRetry())
}
