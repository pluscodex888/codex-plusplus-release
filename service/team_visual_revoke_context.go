package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"gorm.io/gorm"
)

// ReadRevokeContext supplies only the facts needed to prepare a NEW signed user
// revocation. It neither consumes a challenge nor changes any authorization.
// Historical run/device availability is deliberately irrelevant to this read.
func (s TeamVisualConfirmationService) ReadRevokeContext(ctx context.Context, owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, projectID, decisionID string, raw []byte) (*dto.TeamVisualRevokeContextResponse, error) {
	if err := teamVisualDecisionDB(s.DB, owner); err != nil {
		return nil, err
	}
	if err := teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
		return nil, err
	}
	var request dto.TeamVisualRevokeContextRequest
	_, decodeErr := decodeTeamVisualDesign(raw, dto.TeamVisualGatewayBodyLimit, &request)
	if !teamDocumentRegistryControlID(projectID) || !teamDocumentRegistryControlID(decisionID) || decodeErr != nil || request.Schema != dto.TeamVisualRevokeContextSchema {
		return nil, teamVisualDecisionInvalid()
	}
	row, err := teamVisualDecisionFind(s.DB.WithContext(ctx), owner, projectID, "id", decisionID)
	if err != nil {
		return nil, err
	}
	if row.Decision != "approve" || !validTeamIdentifier(row.SessionID) {
		return nil, teamVisualDecisionInvalid()
	}
	binding, err := teamVisualDeviceBindingDigest(source)
	if err != nil {
		return nil, err
	}
	var decision *dto.TeamVisualDecisionResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope, e := teamVisualDecisionScopeLock(tx, owner, projectID, row.ScopeID)
		if e != nil {
			return e
		}
		decision, e = teamVisualDecisionResponse(tx, *row, scope, false)
		return e
	})
	if err != nil {
		return nil, err
	}
	// A blocked DB read must not turn an expired connection observation into a
	// fresh lease. The original Revoke transaction still performs its own CAS.
	now := s.now()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	if err = teamVisualDisplaySource(owner, source, raw, now); err != nil {
		return nil, err
	}
	expires := now.Add(time.Minute).UnixMilli()
	if source.Device.ValidUntilMS < expires {
		expires = source.Device.ValidUntilMS
	}
	if source.Device.AuthorizationExpiresAtMS < expires {
		expires = source.Device.AuthorizationExpiresAtMS
	}
	return &dto.TeamVisualRevokeContextResponse{Schema: dto.TeamVisualRevokeContextSchema, ProjectID: projectID, SessionID: row.SessionID, DeviceBindingDigest: binding, IssuedAtMs: now.UnixMilli(), ExpiresAtMs: expires, Decision: decision}, nil
}
