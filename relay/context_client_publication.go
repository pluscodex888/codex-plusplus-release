package relay

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/gin-gonic/gin"
)

// Publication may reuse authorization already established by this request if
// its final epoch/revocation query becomes unavailable after model work. This
// store is authorization state, not a history-body mirror. We cannot claim a
// fresh revocation check during an outage; the exception lasts only for this
// request and never authorizes initial admission or a new model dispatch.
func clientHistoryPublicationError(c *gin.Context, admitted *clientHistoryAdmission, ownerID int, scope contextcompact.ClientHistoryScope, current *model.ClientHistoryMetadata, readErr error) error {
	if c == nil || c.Request == nil || admitted == nil || clientHistoryState(c) != admitted ||
		admitted.err != nil || admitted.original == "" || admitted.epoch <= 0 ||
		ownerID <= 0 || ownerID != admitted.ownerID || common.GetContextKeyInt(c, constant.ContextKeyUserId) != ownerID ||
		admitted.sessionID == "" || contextSummarySessionID(c) != admitted.sessionID ||
		scope.SessionSHA256 != model.PoolStageDigest([]byte(admitted.sessionID)) ||
		scope.Branch != contextSummaryBranch || scope.Epoch != admitted.epoch {
		return model.ErrClientHistoryMetadataConflict
	}
	ctx := c.Request.Context()
	if err := ctx.Err(); err != nil {
		return err
	}
	if current != nil && (current.Revoked || current.OwnerUserID != ownerID || current.SessionID != admitted.sessionID || current.Epoch != scope.Epoch) {
		if readErr != nil {
			return readErr
		}
		return model.ErrClientHistoryMetadataConflict
	}
	if readErr != nil {
		// SQL cancellation is wrapped with the store sentinel too. It must not
		// be treated as an outage even if the request context has not caught up.
		for _, denied := range []error{context.Canceled, context.DeadlineExceeded,
			model.ErrClientHistoryMetadataNotFound, model.ErrClientHistoryMetadataRevoked,
			model.ErrClientHistoryMetadataConflict, model.ErrClientHistoryMetadataInvalid} {
			if errors.Is(readErr, denied) {
				return readErr
			}
		}
		if clientHistoryCanReuseAuthorizedView(admitted, admitted.original, ctx, readErr) {
			return nil
		}
		return readErr
	}
	if current == nil {
		return model.ErrClientHistoryMetadataConflict
	}
	return nil
}
