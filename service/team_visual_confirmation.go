package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gowebpki/jcs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamVisualConfirmationService struct {
	DB  *gorm.DB
	Now func() time.Time
}

func (s TeamVisualConfirmationService) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func teamVisualDisplayInvalid() error {
	return teamProtocolError("team_visual_display_invalid", 422, "visual display input is incomplete or inconsistent")
}
func teamVisualDisplayConflict() error {
	return teamProtocolError("team_visual_display_conflict", 409, "visual display identity or committed state changed")
}
func teamVisualDisplayNotFound() error {
	return teamProtocolError("team_visual_display_not_found", 404, "visual display challenge was not found")
}
func teamVisualDisplayExpired() error {
	return teamProtocolError("team_visual_display_expired", 409, "visual display challenge or current device presence expired")
}

// The surface identifies where the user viewed the gallery, not which model
// produced it. A phone viewing a Windows host must not claim desktop display.
func validTeamVisualSurface(kind string) bool {
	return kind == "windows_desktop" || kind == "windows_mobile" || kind == "linux_mobile"
}

func teamVisualDisplayBindingReadError(err error) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return teamVisualDisplayConflict()
	}
	return err
}

func teamVisualCanonical(value any, domain string) ([]byte, string, error) {
	raw, err := common.Marshal(value)
	if err != nil {
		return nil, "", err
	}
	canonical, err := jcs.Transform(raw)
	if err != nil {
		return nil, "", err
	}
	if domain != "" {
		return canonical, TeamBytesDigest(append([]byte(domain+"\n"), canonical...)), nil
	}
	return canonical, TeamBytesDigest(canonical), nil
}

// The original project session is NOT the gateway bridge session. Both
// identity layers are frozen; only a controlled device event relates them.
func teamVisualDeviceBindingDigest(source dto.TeamVisualGatewayDeviceSource) (string, error) {
	_, digest, err := teamVisualCanonical(map[string]any{
		"user_id": source.Gateway.UserID, "answer_user_id": source.Gateway.AnswerUserID,
		"bridge_session_id": source.Gateway.BridgeSessionID, "bridge_connection_id": source.Gateway.BridgeConnectionID,
		"device_id": source.Device.DeviceID, "auth_version": source.Device.AuthVersion, "ownership_revision": source.Device.OwnershipRevision, "credential_version": source.Device.CredentialVersion, "public_key_sha256": source.Device.PublicKeySHA256,
		"terminal_gateway_id": source.Device.TerminalGatewayID, "tunnel_generation": source.Device.TunnelGeneration, "desktop_bind_id": source.Device.DesktopBindID, "connection_epoch": source.Device.ConnectionEpoch,
	}, "team-visual-device-binding/v1")
	return digest, err
}

func teamVisualDisplaySource(owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, raw []byte, now time.Time) error {
	if source.Gateway.Version != dto.TeamVisualGatewayDeviceVersion || source.Device.Profile != dto.TeamVisualGatewayDeviceProfile || owner.UserID <= 0 || owner.AnswerUserID == "" || source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID || source.Gateway.BodySHA256 != TeamBytesDigest(raw) {
		return teamVisualGatewayRequired()
	}
	if source.Device.ObservedAtMS <= 0 || source.Device.ValidUntilMS <= source.Device.ObservedAtMS || source.Device.AuthorizationExpiresAtMS < source.Device.ValidUntilMS || !time.UnixMilli(source.Device.ValidUntilMS).After(now) || time.UnixMilli(source.Device.ObservedAtMS).Sub(now).Abs() > 60*time.Second {
		return teamVisualDisplayExpired()
	}
	return nil
}

func teamVisualDisplayRequest(raw []byte) (*dto.TeamVisualDisplayRequest, error) {
	var request dto.TeamVisualDisplayRequest
	if _, err := decodeTeamVisualDesign(raw, dto.TeamVisualGatewayBodyLimit, &request); err != nil {
		return nil, teamVisualDisplayInvalid()
	}
	if request.Schema != dto.TeamVisualDisplayRequestSchema || !teamDocumentRegistryControlID(request.DisplayRunID) || !validTeamIdentifier(request.IdempotencyKey) || !validTeamIdentifier(request.SurfaceBindingRef) || !validTeamVisualSurface(request.SurfaceKind) {
		return nil, teamVisualDisplayInvalid()
	}
	if _, ok := teamVisualDesignIDs(request.StateIDs, teamImageVerificationAssetLimit); !ok {
		return nil, teamVisualDisplayInvalid()
	}
	return &request, nil
}

func teamVisualDisplaySelection(manifest *dto.TeamVisualDesignManifest, requested []string) ([]string, []string, error) {
	selected, ok := teamVisualDesignIDs(requested, teamImageVerificationAssetLimit)
	if !ok {
		return nil, nil, teamVisualDisplayInvalid()
	}
	states := []string{}
	requirements := []string{}
	needed := map[string]bool{}
	for _, state := range manifest.States {
		if selected[state.StateID] {
			states = append(states, state.StateID)
			for _, id := range state.RequirementIDs {
				needed[id] = true
			}
		}
	}
	if len(states) != len(selected) {
		return nil, nil, teamVisualDisplayInvalid()
	}
	for _, id := range manifest.RequirementIDs {
		if needed[id] {
			requirements = append(requirements, id)
		}
	}
	if len(requirements) == 0 || len(requirements) != len(needed) {
		return nil, nil, teamVisualDisplayInvalid()
	}
	return states, requirements, nil
}

func teamVisualDisplayGallery(sources *dto.TeamVisualDesignSources) ([]dto.TeamVisualGalleryImage, string, error) {
	images := make([]dto.TeamVisualGalleryImage, 0, len(sources.Images))
	for _, image := range sources.Images {
		images = append(images, dto.TeamVisualGalleryImage{ImageID: image.ImageID, ArtifactRef: image.ArtifactRef, SHA256: image.SHA256, SizeBytes: image.SizeBytes, MimeType: image.MimeType, WidthPX: image.ExpectedWidthPX, HeightPX: image.ExpectedHeightPX})
	}
	_, digest, err := teamVisualCanonical(images, dto.TeamVisualReviewGalleryDomain)
	return images, digest, err
}

// Current display admission reuses the parent->run fence, then binding. It
// never issues/reopens an old grant and never rewrites a historical manifest.
func teamVisualLockDisplayRun(tx *gorm.DB, owner TeamOwner, displayID string, historical dto.TeamVisualDesignScope) (*model.TeamRun, error) {
	key := teamScopeKey(owner.UserID, owner.AnswerUserID)
	run, parent, err := lockTeamWorkstreamRunScope(tx, key, displayID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamVisualDisplayNotFound()
		}
		return nil, err
	}
	if err = validateTeamWorkstreamSource(run, parent); err != nil {
		return nil, err
	}
	if run.UserID != owner.UserID || run.AnswerUserID != owner.AnswerUserID || run.ProjectID != historical.ProjectID || run.WorkspaceID != historical.WorkspaceID || run.WorkspaceEpoch != historical.WorkspaceEpoch {
		return nil, teamVisualDisplayConflict()
	}
	switch run.State {
	case "planning", "running", "awaiting_user", "awaiting_client_commit":
	default:
		return nil, teamVisualDisplayConflict()
	}
	var project model.TeamProject
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.ProjectID, key).First(&project).Error; err != nil {
		return nil, teamVisualDisplayBindingReadError(err)
	}
	active := run.ID
	if parent != nil {
		active = parent.ID
	}
	if project.ActiveRunID != active || project.TeamID != run.TeamID || project.UserID != owner.UserID || project.AnswerUserID != owner.AnswerUserID {
		return nil, teamVisualDisplayConflict()
	}
	var binding model.TeamWorkspaceBinding
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, key).First(&binding).Error; err != nil {
		return nil, teamVisualDisplayBindingReadError(err)
	}
	if binding.UserID != run.UserID || binding.AnswerUserID != run.AnswerUserID || binding.TeamID != run.TeamID || binding.ProjectID != run.ProjectID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch {
		return nil, teamVisualDisplayConflict()
	}
	var receipt model.TeamContextReceipt
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", binding.LatestReceiptID, key).First(&receipt).Error; err != nil {
		return nil, teamVisualDisplayBindingReadError(err)
	}
	if receipt.BindingID != binding.ID || receipt.Digest != binding.LatestDigest || receipt.ContextRevision != binding.Version || receipt.UserID != owner.UserID || receipt.AnswerUserID != owner.AnswerUserID || receipt.ProjectID != run.ProjectID || receipt.TeamID != run.TeamID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || verifyTeamContextMirror(receipt) != nil {
		return nil, teamVisualDisplayConflict()
	}
	var envelope dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.ProjectID != run.ProjectID || envelope.SessionID != run.SessionID {
		return nil, teamVisualDisplayConflict()
	}
	return run, nil
}

func teamVisualSQLiteReserve(tx *gorm.DB, ownerKey, runID string) error {
	if tx.Dialector.Name() != "sqlite" {
		return nil
	}
	return tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, ownerKey).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error
}

func teamVisualChallengeResponse(row model.TeamVisualDisplayChallenge, replayed bool) (*dto.TeamVisualDisplayChallengeResponse, error) {
	digest, err := TeamJSONDigest([]byte(row.ChallengeJSON))
	if err != nil || digest != row.ChallengeDigest {
		return nil, teamVisualDisplayConflict()
	}
	var payload dto.TeamVisualDisplayChallengePayload
	if _, err = decodeTeamVisualDesign([]byte(row.ChallengeJSON), teamVisualManifestLimit, &payload); err != nil || payload.ChallengeID != row.ID || payload.CandidateID != row.CandidateID || payload.SourceRunID != row.SourceRunID || payload.DisplayRunID != row.DisplayRunID || payload.ManifestDigest != row.ManifestDigest || payload.GalleryDigest != row.GalleryDigest || payload.DeviceBindingDigest != row.DeviceBindingDigest || payload.ExpectedDecisionVersion != row.ExpectedDecisionVersion || payload.ExpiresAtMs != row.ExpiresAtMs || TeamBytesDigest([]byte(payload.Nonce)) != row.NonceHash {
		return nil, teamVisualDisplayConflict()
	}
	var states, requirements []string
	if common.Unmarshal([]byte(row.StateIDsJSON), &states) != nil || common.Unmarshal([]byte(row.RequirementIDsJSON), &requirements) != nil || payload.Schema != dto.TeamVisualDisplayChallengeSchema || payload.ScopeID != row.ScopeID || payload.ProjectID != row.ProjectID || payload.SessionID != row.SessionID || payload.ClientInstanceID != row.ClientInstanceID || payload.WorkspaceID != row.WorkspaceID || payload.WorkspaceEpoch != row.WorkspaceEpoch || payload.ManifestRawSHA256 != row.ManifestRawSHA256 || payload.SurfaceKind != row.SurfaceKind || payload.SurfaceBindingRef != row.SurfaceBindingRef || payload.IssuedAtMs != row.CreatedAtMs || !teamVisualEqualJSON(states, payload.StateIDs) || !teamVisualEqualJSON(requirements, payload.RequirementIDs) {
		return nil, teamVisualDisplayConflict()
	}
	return &dto.TeamVisualDisplayChallengeResponse{ChallengeID: row.ID, ChallengeRaw: string(row.ChallengeJSON), ChallengeDigest: row.ChallengeDigest, ExpiresAtMs: row.ExpiresAtMs, Replayed: replayed}, nil
}

// CreateDisplayChallenge freezes an unapproved historical candidate and a
// current display binding. Source reads prove journal provenance, not pixels.
func (s TeamVisualConfirmationService) CreateDisplayChallenge(ctx context.Context, owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, sourceRunID, candidateID string, raw []byte) (*dto.TeamVisualDisplayChallengeResponse, error) {
	if err := teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
	}
	request, err := teamVisualDisplayRequest(raw)
	if err != nil {
		return nil, err
	}
	reader := TeamVisualDesignCandidateService{DB: s.DB}
	candidate, err := reader.Read(ctx, owner, sourceRunID, candidateID)
	if err != nil {
		return nil, err
	}
	var original model.TeamRun
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", sourceRunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&original).Error; err != nil {
		return nil, err
	}
	manifest, _, err := ValidateTeamVisualDesignManifest([]byte(candidate.ManifestRaw), teamVisualCandidateScope(original))
	if err != nil {
		return nil, err
	}
	states, requirements, err := teamVisualDisplaySelection(manifest, request.StateIDs)
	if err != nil {
		return nil, err
	}
	deviceDigest, err := teamVisualDeviceBindingDigest(source)
	if err != nil {
		return nil, err
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var result *dto.TeamVisualDisplayChallengeResponse
	var scopeCreateErr error
	for attempt := 0; attempt < 2; attempt++ {
		scopeCreateErr = nil
		err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := teamVisualSQLiteReserve(tx, ownerKey, request.DisplayRunID); err != nil {
				return err
			}
			// Historical exact replay creates no new lease, even after stop.
			var existing model.TeamVisualDisplayChallenge
			err := tx.Where("owner_key = ? AND project_id = ? AND idempotency_key = ?", ownerKey, original.ProjectID, request.IdempotencyKey).First(&existing).Error
			if err == nil {
				if existing.SourceRunID != sourceRunID || existing.CandidateID != candidateID || existing.RequestRawSHA256 != TeamBytesDigest(raw) || string(existing.RequestJSON) != string(raw) || existing.DeviceBindingDigest != deviceDigest {
					return teamVisualDisplayConflict()
				}
				result, err = teamVisualChallengeResponse(existing, true)
				return err
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			run, err := teamVisualLockDisplayRun(tx, owner, request.DisplayRunID, manifest.Scope)
			if err != nil {
				return err
			}
			sources, err := (TeamVisualDesignCandidateService{DB: tx}).ReadSources(ctx, owner, sourceRunID, candidateID)
			if err != nil {
				return err
			}
			if sources.ManifestRawSHA256 != candidate.RawSHA256 || sources.ManifestDigest != candidate.Digest {
				return teamVisualDisplayConflict()
			}
			images, galleryDigest, err := teamVisualDisplayGallery(sources)
			if err != nil {
				return err
			}
			var scope model.TeamVisualDecisionScope
			err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND project_id = ? AND baseline_id = ?", ownerKey, original.ProjectID, manifest.BaselineID).First(&scope).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				scope = model.TeamVisualDecisionScope{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: original.TeamID, ProjectID: original.ProjectID, BaselineID: manifest.BaselineID, Version: 0, CreatedAtMs: s.now().UnixMilli(), UpdatedAtMs: s.now().UnixMilli()}
				if err = tx.Create(&scope).Error; err != nil {
					scopeCreateErr = err
					return err
				}
			} else if err != nil {
				return err
			}
			if scope.UserID != owner.UserID || scope.AnswerUserID != owner.AnswerUserID || scope.TeamID != original.TeamID || scope.Version < 0 || scope.Version > teamVisualSafeInteger {
				return teamVisualDisplayConflict()
			}
			// Recheck under final locking-current read after run/scope wait.
			err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND project_id = ? AND idempotency_key = ?", ownerKey, original.ProjectID, request.IdempotencyKey).First(&existing).Error
			if err == nil {
				if existing.SourceRunID != sourceRunID || existing.CandidateID != candidateID || existing.RequestRawSHA256 != TeamBytesDigest(raw) || string(existing.RequestJSON) != string(raw) || existing.DeviceBindingDigest != deviceDigest {
					return teamVisualDisplayConflict()
				}
				result, err = teamVisualChallengeResponse(existing, true)
				return err
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			now := s.now()
			if err = teamVisualDisplaySource(owner, source, raw, now); err != nil {
				return err
			}
			nonce := make([]byte, 32)
			if _, err = rand.Read(nonce); err != nil {
				return err
			}
			payload := dto.TeamVisualDisplayChallengePayload{Schema: dto.TeamVisualDisplayChallengeSchema, ChallengeID: common.GetUUID(), ScopeID: scope.ID, CandidateID: candidateID, SourceRunID: sourceRunID, DisplayRunID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, BaselineID: manifest.BaselineID, Revision: manifest.Revision, ManifestRawSHA256: candidate.RawSHA256, ManifestDigest: candidate.Digest, StateIDs: states, RequirementIDs: requirements, Images: images, GalleryDigest: galleryDigest, DeviceBindingDigest: deviceDigest, SurfaceKind: request.SurfaceKind, SurfaceBindingRef: request.SurfaceBindingRef, ExpectedDecisionVersion: scope.Version, Nonce: base64.RawURLEncoding.EncodeToString(nonce), IssuedAtMs: now.UnixMilli(), ExpiresAtMs: now.Add(5 * time.Minute).UnixMilli()}
			payloadRaw, payloadDigest, err := teamVisualCanonical(payload, "")
			if err != nil {
				return err
			}
			sourcesRaw, _, err := teamVisualCanonical(sources, "")
			if err != nil {
				return err
			}
			// Audit source includes a uint64 frame sequence. Preserve its exact
			// JSON number instead of passing that audit through JCS float64.
			sourceRaw, err := common.Marshal(source)
			if err != nil {
				return err
			}
			stateRaw, _ := common.Marshal(states)
			requirementRaw, _ := common.Marshal(requirements)
			row := model.TeamVisualDisplayChallenge{ID: payload.ChallengeID, OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: original.TeamID, ProjectID: original.ProjectID, ScopeID: scope.ID, CandidateID: candidateID, SourceRunID: sourceRunID, DisplayRunID: run.ID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, ManifestRawSHA256: candidate.RawSHA256, ManifestDigest: candidate.Digest, StateIDsJSON: model.TeamDocument(stateRaw), RequirementIDsJSON: model.TeamDocument(requirementRaw), GalleryDigest: galleryDigest, SourcesJSON: model.TeamDocument(sourcesRaw), DeviceBindingDigest: deviceDigest, SurfaceKind: request.SurfaceKind, SurfaceBindingRef: request.SurfaceBindingRef, ExpectedDecisionVersion: scope.Version, NonceHash: TeamBytesDigest([]byte(payload.Nonce)), ChallengeJSON: model.TeamDocument(payloadRaw), ChallengeDigest: payloadDigest, IdempotencyKey: request.IdempotencyKey, RequestJSON: model.TeamDocument(raw), RequestRawSHA256: TeamBytesDigest(raw), SourceJSON: model.TeamDocument(sourceRaw), State: "issued", ExpiresAtMs: payload.ExpiresAtMs, CreatedAtMs: payload.IssuedAtMs, UpdatedAtMs: payload.IssuedAtMs}
			if err = tx.Create(&row).Error; err != nil {
				return err
			}
			if err = teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
				return err
			}
			result, err = teamVisualChallengeResponse(row, false)
			return err
		})
		if err == nil {
			return result, nil
		}
		if scopeCreateErr == nil || attempt != 0 {
			return nil, err
		}
		// A uniqueness race aborted the whole transaction. Only an exact
		// independently visible head permits one retry; never reuse failed tx.
		var scope model.TeamVisualDecisionScope
		if lookup := s.DB.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND baseline_id = ?", ownerKey, original.ProjectID, manifest.BaselineID).First(&scope).Error; lookup != nil || scope.UserID != owner.UserID || scope.AnswerUserID != owner.AnswerUserID || scope.TeamID != original.TeamID {
			return nil, err
		}
	}
	return nil, err
}

func teamVisualReceiptResponse(row model.TeamVisualDisplayChallenge, replayed bool) (*dto.TeamVisualDisplayReceiptResponse, error) {
	if row.DisplayReceiptID == nil || *row.DisplayReceiptID == "" || row.DisplayPayloadDigest == "" {
		return nil, teamVisualDisplayConflict()
	}
	digest, err := TeamJSONDigest([]byte(row.DisplayPayloadJSON))
	if err != nil || digest != row.DisplayPayloadDigest {
		return nil, teamVisualDisplayConflict()
	}
	return &dto.TeamVisualDisplayReceiptResponse{DisplayReceiptID: *row.DisplayReceiptID, ChallengeID: row.ID, ReceiptDigest: row.DisplayPayloadDigest, ManifestDigest: row.ManifestDigest, GalleryDigest: row.GalleryDigest, Replayed: replayed}, nil
}

func (s TeamVisualConfirmationService) RecordDisplayReceipt(ctx context.Context, owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, challengeID string, raw []byte) (*dto.TeamVisualDisplayReceiptResponse, error) {
	if err := teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
		return nil, err
	}
	if s.DB == nil {
		return nil, &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
	}
	var request dto.TeamVisualDisplayProofRequest
	if _, err := decodeTeamVisualDesign(raw, dto.TeamVisualGatewayBodyLimit, &request); err != nil || request.Schema != dto.TeamVisualDisplayProofSchema || !teamDocumentRegistryControlID(challengeID) {
		return nil, teamVisualDisplayInvalid()
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var initial model.TeamVisualDisplayChallenge
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", challengeID, ownerKey, owner.UserID, owner.AnswerUserID).First(&initial).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamVisualDisplayNotFound()
		}
		return nil, err
	}
	if initial.DisplayReceiptID != nil {
		if initial.DisplayRequestRawSHA256 != TeamBytesDigest(raw) || string(initial.DisplayRequestJSON) != string(raw) {
			return nil, teamVisualDisplayConflict()
		}
		return teamVisualReceiptResponse(initial, true)
	}
	if _, err := teamVisualChallengeResponse(initial, false); err != nil {
		return nil, err
	}
	var challenge dto.TeamVisualDisplayChallengePayload
	if common.DecodeJsonStrict([]byte(initial.ChallengeJSON), &challenge) != nil {
		return nil, teamVisualDisplayConflict()
	}
	deviceDigest, err := teamVisualDeviceBindingDigest(source)
	if err != nil {
		return nil, err
	}
	payload := request.DisplayPayload
	if payload.Schema != dto.TeamVisualDisplayEventSchema || payload.ChallengeID != challengeID || payload.ChallengeDigest != initial.ChallengeDigest || payload.DeviceBindingDigest != deviceDigest || deviceDigest != initial.DeviceBindingDigest || payload.SurfaceKind != initial.SurfaceKind || payload.SurfaceBindingRef != initial.SurfaceBindingRef || payload.ManifestDigest != initial.ManifestDigest || payload.GalleryDigest != initial.GalleryDigest || !validTeamIdentifier(payload.PresentationID) || payload.DisplayGeneration < 1 || payload.DisplayGeneration > teamVisualSafeInteger || !teamDocumentRegistryControlID(payload.DisplayReceiptID) || payload.DisplayedAtMs < initial.CreatedAtMs || payload.DisplayedAtMs >= initial.ExpiresAtMs || time.UnixMilli(payload.DisplayedAtMs).Sub(s.now()) > 60*time.Second {
		return nil, teamVisualDisplayInvalid()
	}
	if !teamVisualEqualJSON(payload.StateIDs, challenge.StateIDs) || !teamVisualEqualJSON(payload.RequirementIDs, challenge.RequirementIDs) || len(payload.Images) != len(challenge.Images) {
		return nil, teamVisualDisplayInvalid()
	}
	seen := map[string]bool{}
	for i, image := range payload.Images {
		expected := challenge.Images[i]
		if image.ImageID != expected.ImageID || image.SHA256 != expected.SHA256 || image.WidthPX != expected.WidthPX || image.HeightPX != expected.HeightPX || !validTeamIdentifier(image.DisplayEventID) || seen[image.DisplayEventID] {
			return nil, teamVisualDisplayInvalid()
		}
		seen[image.DisplayEventID] = true
	}
	payloadRaw, payloadDigest, err := teamVisualCanonical(payload, "")
	if err != nil {
		return nil, err
	}
	publicKey, err := base64.StdEncoding.DecodeString(request.DevicePublicKey)
	if err != nil || len(publicKey) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(publicKey) != request.DevicePublicKey || TeamBytesDigest(publicKey) != source.Device.PublicKeySHA256 {
		return nil, teamVisualDisplayInvalid()
	}
	signature, err := base64.StdEncoding.DecodeString(request.DeviceSignature)
	if err != nil || len(signature) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(signature) != request.DeviceSignature || !ed25519.Verify(publicKey, []byte(dto.TeamVisualDisplayEventSchema+"\n"+payloadDigest), signature) {
		return nil, teamVisualDisplayInvalid()
	}
	var result *dto.TeamVisualDisplayReceiptResponse
	var receiptWriteErr error
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := teamVisualSQLiteReserve(tx, ownerKey, initial.DisplayRunID); err != nil {
			return err
		}
		historical := dto.TeamVisualDesignScope{ProjectID: initial.ProjectID, WorkspaceID: initial.WorkspaceID, WorkspaceEpoch: initial.WorkspaceEpoch}
		run, err := teamVisualLockDisplayRun(tx, owner, initial.DisplayRunID, historical)
		if err != nil {
			return err
		}
		if run.SessionID != initial.SessionID || run.ClientInstanceID != initial.ClientInstanceID || run.WorkspaceID != initial.WorkspaceID || run.WorkspaceEpoch != initial.WorkspaceEpoch {
			return teamVisualDisplayConflict()
		}
		var scope model.TeamVisualDecisionScope
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ?", initial.ScopeID, ownerKey, initial.ProjectID).First(&scope).Error; err != nil {
			return err
		}
		var row model.TeamVisualDisplayChallenge
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", challengeID, ownerKey).First(&row).Error; err != nil {
			return err
		}
		if row.DisplayReceiptID != nil {
			if row.DisplayRequestRawSHA256 != TeamBytesDigest(raw) || string(row.DisplayRequestJSON) != string(raw) {
				return teamVisualDisplayConflict()
			}
			result, err = teamVisualReceiptResponse(row, true)
			return err
		}
		if row.State != "issued" || row.ChallengeDigest != initial.ChallengeDigest || scope.Version != row.ExpectedDecisionVersion {
			return teamVisualDisplayConflict()
		}
		sources, err := (TeamVisualDesignCandidateService{DB: tx}).ReadSources(ctx, owner, row.SourceRunID, row.CandidateID)
		if err != nil {
			return err
		}
		currentSources, _, err := teamVisualCanonical(sources, "")
		if err != nil {
			return err
		}
		if string(currentSources) != string(row.SourcesJSON) {
			return teamVisualDisplayConflict()
		}
		now := s.now()
		if err = teamVisualDisplaySource(owner, source, raw, now); err != nil {
			return err
		}
		if row.ExpiresAtMs <= now.UnixMilli() {
			return teamVisualDisplayExpired()
		}
		sourceRaw, err := common.Marshal(source)
		if err != nil {
			return err
		}
		update := tx.Model(&model.TeamVisualDisplayChallenge{}).Where("id = ? AND owner_key = ? AND state = ? AND display_receipt_id IS NULL AND challenge_digest = ?", row.ID, ownerKey, "issued", initial.ChallengeDigest).Updates(map[string]any{"state": "displayed", "display_receipt_id": payload.DisplayReceiptID, "display_payload_json": model.TeamDocument(payloadRaw), "display_payload_digest": payloadDigest, "display_request_json": model.TeamDocument(raw), "display_request_raw_sha256": TeamBytesDigest(raw), "device_public_key": request.DevicePublicKey, "device_signature": request.DeviceSignature, "display_source_json": model.TeamDocument(sourceRaw), "displayed_at_ms": payload.DisplayedAtMs, "received_at_ms": now.UnixMilli(), "updated_at_ms": now.UnixMilli()})
		if update.Error != nil {
			receiptWriteErr = update.Error
			return update.Error
		}
		if update.RowsAffected != 1 {
			return teamVisualDisplayConflict()
		}
		if err = teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
			return err
		}
		if row.ExpiresAtMs <= s.now().UnixMilli() {
			return teamVisualDisplayExpired()
		}
		row.DisplayReceiptID = &payload.DisplayReceiptID
		row.DisplayPayloadJSON = model.TeamDocument(payloadRaw)
		row.DisplayPayloadDigest = payloadDigest
		result, err = teamVisualReceiptResponse(row, false)
		return err
	})
	if receiptWriteErr != nil {
		var duplicate model.TeamVisualDisplayChallenge
		// The unique receipt constraint is global. Resolve a confirmed collision
		// after rollback, without locking another scope or leaking its owner.
		if lookup := s.DB.WithContext(ctx).Select("id").Where("display_receipt_id = ?", payload.DisplayReceiptID).First(&duplicate).Error; lookup == nil {
			return nil, teamVisualDisplayConflict()
		}
	}
	return result, err
}

func teamVisualEqualJSON(a, b any) bool {
	left, err := common.Marshal(a)
	if err != nil {
		return false
	}
	right, err := common.Marshal(b)
	return err == nil && string(left) == string(right)
}
