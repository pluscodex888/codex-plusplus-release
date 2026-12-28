package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"sort"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamVisualDecisionInvalid() error {
	return teamProtocolError("team_visual_decision_invalid", 422, "visual decision input is incomplete or inconsistent")
}
func teamVisualDecisionConflict() error {
	return teamProtocolError("team_visual_decision_conflict", 409, "visual decision identity or committed version changed")
}
func teamVisualDecisionNotFound() error {
	return teamProtocolError("team_visual_decision_not_found", 404, "visual decision was not found")
}

// The sole nullable union member is explicitly handled here. The old exact
// decoder and every other field retain their original null/alias rejection.
func decodeTeamVisualDecisionSubmit(raw []byte) (*dto.TeamVisualDecisionSubmitRequest, error) {
	var r dto.TeamVisualDecisionSubmitRequest
	if len(raw) == 0 || len(raw) > dto.TeamVisualGatewayBodyLimit || !utf8.Valid(raw) {
		return nil, teamVisualDecisionInvalid()
	}
	if _, err := TeamJSONDigest(raw); err != nil || common.DecodeJsonStrict(raw, &r) != nil {
		return nil, teamVisualDecisionInvalid()
	}
	expectedRaw, err := common.Marshal(r)
	if err != nil {
		return nil, err
	}
	var supplied, expected map[string]any
	if common.Unmarshal(raw, &supplied) != nil || common.Unmarshal(expectedRaw, &expected) != nil {
		return nil, teamVisualDecisionInvalid()
	}
	if r.Decision == "approve" {
		v, exists := supplied["reject_payload"]
		if !exists || v != nil || r.RejectPayload != nil || r.DecisionRaw == "" {
			return nil, teamVisualDecisionInvalid()
		}
		delete(supplied, "reject_payload")
		delete(expected, "reject_payload")
	} else if r.Decision != "reject" || r.RejectPayload == nil || r.DecisionRaw != "" {
		return nil, teamVisualDecisionInvalid()
	}
	if r.Schema != dto.TeamVisualDecisionSubmitSchema || !teamVisualDesignExactShape(supplied, expected) || !teamDocumentRegistryControlID(r.ChallengeID) {
		return nil, teamVisualDecisionInvalid()
	}
	return &r, nil
}

func teamVisualDecisionInputValid(e dto.TeamVisualDecisionInput) bool {
	return validTeamIdentifier(e.EventID) && validTeamIdentifier(e.ClientTurnID) && validTeamVisualDesignText(e.InputText, teamVisualUserTextLimit) && e.InputSHA256 == TeamBytesDigest([]byte(e.InputText))
}

func teamVisualDecisionSignature(source dto.TeamVisualGatewayDeviceSource, keyText, signatureText, domain string, payload any) ([]byte, string, error) {
	raw, digest, err := teamVisualCanonical(payload, "")
	if err != nil {
		return nil, "", err
	}
	key, err := base64.StdEncoding.DecodeString(keyText)
	if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != keyText || TeamBytesDigest(key) != source.Device.PublicKeySHA256 {
		return nil, "", teamVisualDecisionInvalid()
	}
	signature, err := base64.StdEncoding.DecodeString(signatureText)
	if err != nil || len(signature) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(signature) != signatureText || !ed25519.Verify(key, []byte(domain+"\n"+digest), signature) {
		return nil, "", teamVisualDecisionInvalid()
	}
	return raw, digest, nil
}

func teamVisualDecisionDB(db *gorm.DB, owner TeamOwner) error {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return teamVisualGatewayRequired()
	}
	if db == nil {
		return &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
	}
	return nil
}

func teamVisualDecisionFind(db *gorm.DB, owner TeamOwner, projectID, field, value string) (*model.TeamVisualDecisionRecord, error) {
	var row model.TeamVisualDecisionRecord
	err := db.Where("owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ?", teamScopeKey(owner.UserID, owner.AnswerUserID), owner.UserID, owner.AnswerUserID, projectID).Where(field+" = ?", value).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamVisualDecisionNotFound()
	}
	return &row, err
}

func teamVisualDecisionScopeLock(tx *gorm.DB, owner TeamOwner, projectID, scopeID string) (*model.TeamVisualDecisionScope, error) {
	var scope model.TeamVisualDecisionScope
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND project_id = ?", scopeID, teamScopeKey(owner.UserID, owner.AnswerUserID), owner.UserID, owner.AnswerUserID, projectID).First(&scope).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamVisualDecisionNotFound()
	}
	if err != nil {
		return nil, err
	}
	if scope.Version < 0 || scope.Version > teamVisualSafeInteger {
		return nil, teamVisualDecisionConflict()
	}
	return &scope, nil
}

func teamVisualDecisionStates(tx *gorm.DB, scopeID string, ids []string, lock bool) ([]model.TeamVisualStateAuthorization, error) {
	ordered := append([]string(nil), ids...)
	sort.Strings(ordered)
	q := tx.Where("scope_id = ? AND state_id IN ?", scopeID, ordered).Order("state_id ASC")
	if lock {
		q = q.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	var rows []model.TeamVisualStateAuthorization
	err := q.Find(&rows).Error
	return rows, err
}

func teamVisualDecisionResponse(tx *gorm.DB, row model.TeamVisualDecisionRecord, scope *model.TeamVisualDecisionScope, replayed bool) (*dto.TeamVisualDecisionResponse, error) {
	var states, requirements []string
	if scope.ID != row.ScopeID || scope.Version < row.Version || row.Version != row.ExpectedDecisionVersion+1 || TeamBytesDigest([]byte(row.RequestJSON)) != row.RequestRawSHA256 || common.Unmarshal([]byte(row.StateIDsJSON), &states) != nil || common.Unmarshal([]byte(row.RequirementIDsJSON), &requirements) != nil {
		return nil, teamVisualDecisionConflict()
	}
	if _, ok := teamVisualDesignIDs(states, teamImageVerificationAssetLimit); !ok {
		return nil, teamVisualDecisionConflict()
	}
	// A prior parent/run lookup may already have opened a MySQL RR snapshot.
	// Locking current reads after the scope fence must not reuse that snapshot.
	rows, err := teamVisualDecisionStates(tx, row.ScopeID, states, true)
	if err != nil {
		return nil, err
	}
	if len(rows) != len(states) {
		return nil, teamVisualDecisionConflict()
	}
	byID := map[string]model.TeamVisualStateAuthorization{}
	for _, v := range rows {
		byID[v.StateID] = v
	}
	out := &dto.TeamVisualDecisionResponse{DecisionID: row.ID, ScopeID: row.ScopeID, CandidateID: row.CandidateID, RecordedVersion: row.Version, Decision: row.Decision, StateIDs: states, RequirementIDs: requirements, RequestRawSHA256: row.RequestRawSHA256, CreatedAtMs: row.CreatedAtMs, Replayed: replayed, CurrentScopeVersion: scope.Version, EffectiveStates: []dto.TeamVisualEffectiveState{}}
	for _, id := range states {
		v := byID[id]
		var reqs []string
		if common.Unmarshal([]byte(v.RequirementIDsJSON), &reqs) != nil || v.DecisionVersion > scope.Version {
			return nil, teamVisualDecisionConflict()
		}
		out.EffectiveStates = append(out.EffectiveStates, dto.TeamVisualEffectiveState{StateID: v.StateID, PageID: v.PageID, CandidateID: v.CandidateID, DecisionID: v.DecisionID, DecisionVersion: v.DecisionVersion, ManifestDigest: v.ManifestDigest, StateInputsDigest: v.StateInputsDigest, RequirementIDs: reqs, State: v.State})
	}
	return out, nil
}

// Reads are recovery operations: no active run, old grant or online device is
// required. A scope lock keeps the head and selected-state projection coherent.
func (s TeamVisualConfirmationService) readDecision(ctx context.Context, owner TeamOwner, projectID, field, value string) (*dto.TeamVisualDecisionResponse, error) {
	if err := teamVisualDecisionDB(s.DB, owner); err != nil {
		return nil, err
	}
	if !teamDocumentRegistryControlID(projectID) || (field == "id" && !teamDocumentRegistryControlID(value)) || (field == "idempotency_key" && !validTeamIdentifier(value)) {
		return nil, teamVisualDecisionInvalid()
	}
	row, err := teamVisualDecisionFind(s.DB.WithContext(ctx), owner, projectID, field, value)
	if err != nil {
		return nil, err
	}
	var out *dto.TeamVisualDecisionResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope, e := teamVisualDecisionScopeLock(tx, owner, projectID, row.ScopeID)
		if e != nil {
			return e
		}
		out, e = teamVisualDecisionResponse(tx, *row, scope, false)
		return e
	})
	return out, err
}

func (s TeamVisualConfirmationService) ReadDecision(ctx context.Context, owner TeamOwner, projectID, decisionID string) (*dto.TeamVisualDecisionResponse, error) {
	return s.readDecision(ctx, owner, projectID, "id", decisionID)
}
func (s TeamVisualConfirmationService) ReadDecisionByIdempotency(ctx context.Context, owner TeamOwner, projectID, key string) (*dto.TeamVisualDecisionResponse, error) {
	return s.readDecision(ctx, owner, projectID, "idempotency_key", key)
}

// Replay is checked before active-display gates. It can only read an immutable
// record and its CURRENT projection, never consume a challenge or restore state.
func teamVisualDecisionReplay(tx *gorm.DB, owner TeamOwner, projectID, key string, raw []byte) (*model.TeamVisualDecisionRecord, error) {
	row, err := teamVisualDecisionFind(tx, owner, projectID, "idempotency_key", key)
	var pe *dto.TeamProtocolError
	if errors.As(err, &pe) && pe.Code == "team_visual_decision_not_found" {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if row.RequestRawSHA256 != TeamBytesDigest(raw) || string(row.RequestJSON) != string(raw) {
		return nil, teamVisualDecisionConflict()
	}
	return row, nil
}

func (s TeamVisualConfirmationService) replayDecision(ctx context.Context, owner TeamOwner, row *model.TeamVisualDecisionRecord) (*dto.TeamVisualDecisionResponse, error) {
	var out *dto.TeamVisualDecisionResponse
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		scope, e := teamVisualDecisionScopeLock(tx, owner, row.ProjectID, row.ScopeID)
		if e != nil {
			return e
		}
		out, e = teamVisualDecisionResponse(tx, *row, scope, true)
		return e
	})
	return out, err
}

func teamVisualDecisionAdvance(tx *gorm.DB, scope *model.TeamVisualDecisionScope, expected, now int64) error {
	if expected < 0 || expected >= teamVisualSafeInteger || scope.Version != expected {
		return teamVisualDecisionConflict()
	}
	r := tx.Model(&model.TeamVisualDecisionScope{}).Where("id = ? AND version = ?", scope.ID, expected).Updates(map[string]any{"version": expected + 1, "updated_at_ms": now})
	if r.Error != nil {
		return r.Error
	}
	if r.RowsAffected != 1 {
		return teamVisualDecisionConflict()
	}
	scope.Version = expected + 1
	return nil
}

func teamVisualDecisionStoreStates(tx *gorm.DB, record model.TeamVisualDecisionRecord, states []model.TeamVisualStateAuthorization) error {
	if err := tx.Create(&record).Error; err != nil {
		return err
	}
	for _, state := range states {
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "scope_id"}, {Name: "state_id"}}, DoUpdates: clause.AssignmentColumns([]string{"page_id", "candidate_id", "decision_id", "decision_version", "manifest_digest", "state_inputs_digest", "requirement_ids_json", "state", "updated_at_ms"})}).Create(&state).Error; err != nil {
			return err
		}
	}
	return nil
}

// Image identity belongs to the state input, not merely its reusable image ID.
// Execution admission must additionally bind the then-current goal/task inputs;
// this digest alone is not authorization for a later run.
func teamVisualStateInputsDigest(manifest dto.TeamVisualDesignManifest, state dto.TeamVisualDesignState) (string, error) {
	for _, image := range manifest.Images {
		if image.ImageID == state.ReferenceImageID {
			_, digest, err := teamVisualCanonical(struct {
				BaselineID string                    `json:"baseline_id"`
				State      dto.TeamVisualDesignState `json:"state"`
				Image      dto.TeamVisualDesignImage `json:"image"`
			}{manifest.BaselineID, state, image}, "")
			return digest, err
		}
	}
	return "", teamVisualDecisionConflict()
}

// Resolve only observed uniqueness collisions after rollback; database outages
// are not mislabeled as conflicts and a failed transaction is never reused.
func (s TeamVisualConfirmationService) decisionWriteError(ctx context.Context, owner TeamOwner, projectID, key, sessionID, eventID string, err error) error {
	if err == nil {
		return nil
	}
	var pe *dto.TeamProtocolError
	if errors.As(err, &pe) {
		return err
	}
	var n int64
	if e := s.DB.WithContext(ctx).Model(&model.TeamVisualDecisionRecord{}).Where("owner_key = ? AND project_id = ? AND (idempotency_key = ? OR (session_id = ? AND event_id = ?))", teamScopeKey(owner.UserID, owner.AnswerUserID), projectID, key, sessionID, eventID).Count(&n).Error; e == nil && n > 0 {
		return teamVisualDecisionConflict()
	}
	return err
}

func (s TeamVisualConfirmationService) RecordUserDecision(ctx context.Context, owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, sourceRunID, candidateID string, raw []byte) (*dto.TeamVisualDecisionResponse, error) {
	if err := teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
		return nil, err
	}
	if err := teamVisualDecisionDB(s.DB, owner); err != nil {
		return nil, err
	}
	r, err := decodeTeamVisualDecisionSubmit(raw)
	if err != nil {
		return nil, err
	}
	if !teamDocumentRegistryControlID(sourceRunID) || !teamDocumentRegistryControlID(candidateID) {
		return nil, teamVisualDecisionInvalid()
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var initial model.TeamVisualDisplayChallenge
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", r.ChallengeID, ownerKey, owner.UserID, owner.AnswerUserID).First(&initial).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamVisualDecisionNotFound()
		}
		return nil, err
	}
	if initial.SourceRunID != sourceRunID || initial.CandidateID != candidateID {
		return nil, teamVisualDecisionConflict()
	}
	var decision dto.TeamVisualDesignDecision
	var input dto.TeamVisualDecisionInput
	var key string
	var expected int64
	var decisionDigest string
	if r.Decision == "approve" {
		proof, e := decodeTeamVisualDesign([]byte(r.DecisionRaw), teamVisualDecisionLimit, &decision)
		if e != nil {
			return nil, teamVisualDecisionInvalid()
		}
		key, expected, decisionDigest = decision.IdempotencyKey, decision.ExpectedDecisionVersion, proof.Digest
		input = dto.TeamVisualDecisionInput{EventID: decision.SourceEvent.EventID, ClientTurnID: decision.SourceEvent.ClientTurnID, InputText: decision.SourceEvent.InputText, InputSHA256: decision.SourceEvent.InputSHA256}
	} else {
		key, expected, input = r.RejectPayload.IdempotencyKey, r.RejectPayload.ExpectedDecisionVersion, r.RejectPayload.Event
		_, decisionDigest, err = teamVisualCanonical(r.RejectPayload, "")
		if err != nil {
			return nil, err
		}
	}
	if !validTeamIdentifier(key) || !teamVisualDecisionInputValid(input) || expected < 0 || expected >= teamVisualSafeInteger {
		return nil, teamVisualDecisionInvalid()
	}
	replay, err := teamVisualDecisionReplay(s.DB.WithContext(ctx), owner, initial.ProjectID, key, raw)
	if err != nil {
		return nil, err
	}
	if replay != nil {
		return s.replayDecision(ctx, owner, replay)
	}
	if _, err = teamVisualChallengeResponse(initial, false); err != nil {
		return nil, err
	}
	var challenge dto.TeamVisualDisplayChallengePayload
	if common.DecodeJsonStrict([]byte(initial.ChallengeJSON), &challenge) != nil {
		return nil, teamVisualDecisionConflict()
	}
	reader := TeamVisualDesignCandidateService{DB: s.DB}
	candidate, err := reader.Read(ctx, owner, sourceRunID, candidateID)
	if err != nil {
		return nil, err
	}
	var manifest dto.TeamVisualDesignManifest
	if common.DecodeJsonStrict([]byte(candidate.ManifestRaw), &manifest) != nil {
		return nil, teamVisualDecisionConflict()
	}
	if candidate.RawSHA256 != initial.ManifestRawSHA256 || candidate.Digest != initial.ManifestDigest {
		return nil, teamVisualDecisionConflict()
	}
	if r.Decision == "approve" {
		validated, _, e := ValidateTeamVisualDesignDecision([]byte(r.DecisionRaw), []byte(candidate.ManifestRaw), manifest.Scope)
		if e != nil {
			return nil, e
		}
		decision = *validated
		if decision.Decision != "approve" || decision.CandidateID != candidateID || initial.DisplayReceiptID == nil || decision.SourceEvent.DisplayReceiptID != *initial.DisplayReceiptID || !teamVisualEqualJSON(decision.StateIDs, challenge.StateIDs) || !teamVisualEqualJSON(decision.RequirementIDs, challenge.RequirementIDs) {
			return nil, teamVisualDecisionInvalid()
		}
		if _, err = teamVisualReceiptResponse(initial, false); err != nil {
			return nil, err
		}
	} else {
		p := r.RejectPayload
		if p.Schema != dto.TeamVisualRejectSchema || p.CandidateID != candidateID || p.ManifestDigest != initial.ManifestDigest || !teamVisualEqualJSON(p.StateIDs, challenge.StateIDs) || !teamVisualEqualJSON(p.RequirementIDs, challenge.RequirementIDs) {
			return nil, teamVisualDecisionInvalid()
		}
	}
	deviceDigest, err := teamVisualDeviceBindingDigest(source)
	if err != nil {
		return nil, err
	}
	e := r.NativeEventPayload
	if e.Schema != dto.TeamVisualUserEventSchema || e.ChallengeID != initial.ID || e.ChallengeDigest != initial.ChallengeDigest || e.Decision != r.Decision || e.DecisionDigest != decisionDigest || e.DisplayRunID != initial.DisplayRunID || e.ProjectID != initial.ProjectID || e.SessionID != initial.SessionID || e.ClientInstanceID != initial.ClientInstanceID || e.WorkspaceID != initial.WorkspaceID || e.WorkspaceEpoch != initial.WorkspaceEpoch || e.DeviceBindingDigest != deviceDigest || deviceDigest != initial.DeviceBindingDigest || e.SurfaceKind != initial.SurfaceKind || e.SurfaceBindingRef != initial.SurfaceBindingRef || e.OccurredAtMs < initial.CreatedAtMs || e.OccurredAtMs >= initial.ExpiresAtMs || time.UnixMilli(e.OccurredAtMs).Sub(s.now()).Abs() > 60*time.Second || expected != initial.ExpectedDecisionVersion {
		return nil, teamVisualDecisionInvalid()
	}
	if r.Decision == "approve" {
		if e.DisplayReceiptID != *initial.DisplayReceiptID || e.ReceiptDigest != initial.DisplayPayloadDigest || e.OccurredAtMs < initial.DisplayedAtMs {
			return nil, teamVisualDecisionInvalid()
		}
	} else if e.DisplayReceiptID != "" || e.ReceiptDigest != "" {
		return nil, teamVisualDecisionInvalid()
	}
	eventRaw, eventDigest, err := teamVisualDecisionSignature(source, r.DevicePublicKey, r.DeviceSignature, dto.TeamVisualUserEventSchema, e)
	if err != nil {
		return nil, err
	}
	var out *dto.TeamVisualDecisionResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := teamVisualSQLiteReserve(tx, ownerKey, initial.DisplayRunID); err != nil {
			return err
		}
		run, err := teamVisualLockDisplayRun(tx, owner, initial.DisplayRunID, manifest.Scope)
		if err != nil {
			return err
		}
		if run.SessionID != initial.SessionID || run.ClientInstanceID != initial.ClientInstanceID {
			return teamVisualDecisionConflict()
		}
		scope, err := teamVisualDecisionScopeLock(tx, owner, initial.ProjectID, initial.ScopeID)
		if err != nil {
			return err
		}
		if scope.TeamID != initial.TeamID || scope.BaselineID != manifest.BaselineID {
			return teamVisualDecisionConflict()
		}
		if replay, err := teamVisualDecisionReplay(tx.Clauses(clause.Locking{Strength: "UPDATE"}), owner, initial.ProjectID, key, raw); err != nil {
			return err
		} else if replay != nil {
			out, err = teamVisualDecisionResponse(tx, *replay, scope, true)
			return err
		}
		if _, err = teamVisualDecisionStates(tx, scope.ID, challenge.StateIDs, true); err != nil {
			return err
		}
		var row model.TeamVisualDisplayChallenge
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", initial.ID, ownerKey).First(&row).Error; err != nil {
			return err
		}
		if row.ChallengeDigest != initial.ChallengeDigest || row.ExpectedDecisionVersion != expected || (r.Decision == "approve" && row.State != "displayed") || (r.Decision == "reject" && row.State != "issued" && row.State != "displayed") {
			return teamVisualDecisionConflict()
		}
		if r.Decision == "approve" && (row.DisplayReceiptID == nil || *row.DisplayReceiptID != e.DisplayReceiptID || row.DisplayPayloadDigest != e.ReceiptDigest) {
			return teamVisualDecisionConflict()
		}
		sources, err := (TeamVisualDesignCandidateService{DB: tx}).ReadSources(ctx, owner, sourceRunID, candidateID)
		if err != nil {
			return err
		}
		sourceBytes, _, err := teamVisualCanonical(sources, "")
		if err != nil {
			return err
		}
		if string(sourceBytes) != string(row.SourcesJSON) {
			return teamVisualDecisionConflict()
		}
		now := s.now()
		if err = teamVisualDisplaySource(owner, source, raw, now); err != nil {
			return err
		}
		if row.ExpiresAtMs <= now.UnixMilli() {
			return teamVisualDisplayExpired()
		}
		if err = teamVisualDecisionAdvance(tx, scope, expected, now.UnixMilli()); err != nil {
			return err
		}
		stateRaw, _ := common.Marshal(challenge.StateIDs)
		reqRaw, _ := common.Marshal(challenge.RequirementIDs)
		sourceRaw, err := common.Marshal(source)
		if err != nil {
			return err
		}
		record := model.TeamVisualDecisionRecord{ID: common.GetUUID(), OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: initial.ProjectID, SessionID: initial.SessionID, ScopeID: scope.ID, Version: scope.Version, CandidateID: candidateID, SourceRunID: sourceRunID, DisplayRunID: run.ID, BaselineID: manifest.BaselineID, Revision: manifest.Revision, ManifestDigest: initial.ManifestDigest, Decision: r.Decision, StateIDsJSON: model.TeamDocument(stateRaw), RequirementIDsJSON: model.TeamDocument(reqRaw), ChallengeID: row.ID, EventID: input.EventID, ClientTurnID: input.ClientTurnID, InputText: model.TeamDocument(input.InputText), InputSHA256: input.InputSHA256, ExpectedDecisionVersion: expected, IdempotencyKey: key, RequestJSON: model.TeamDocument(raw), RequestRawSHA256: TeamBytesDigest(raw), EventPayloadJSON: model.TeamDocument(eventRaw), EventPayloadDigest: eventDigest, DevicePublicKey: r.DevicePublicKey, DeviceSignature: r.DeviceSignature, SourceJSON: model.TeamDocument(sourceRaw), CreatedAtMs: now.UnixMilli()}
		if r.Decision == "approve" {
			record.ReceiptID = row.DisplayReceiptID
		}
		selected := map[string]bool{}
		for _, id := range challenge.StateIDs {
			selected[id] = true
		}
		states := []model.TeamVisualStateAuthorization{}
		for _, state := range manifest.States {
			if !selected[state.StateID] {
				continue
			}
			digest, err := teamVisualStateInputsDigest(manifest, state)
			if err != nil {
				return err
			}
			reqs, _ := common.Marshal(state.RequirementIDs)
			status := "approved"
			if r.Decision == "reject" {
				status = "rejected"
			}
			states = append(states, model.TeamVisualStateAuthorization{ScopeID: scope.ID, StateID: state.StateID, PageID: state.PageID, CandidateID: candidateID, DecisionID: record.ID, DecisionVersion: scope.Version, ManifestDigest: initial.ManifestDigest, StateInputsDigest: digest, RequirementIDsJSON: model.TeamDocument(reqs), State: status, UpdatedAtMs: now.UnixMilli()})
		}
		sort.Slice(states, func(i, j int) bool { return states[i].StateID < states[j].StateID })
		if err = teamVisualDecisionStoreStates(tx, record, states); err != nil {
			return err
		}
		update := tx.Model(&model.TeamVisualDisplayChallenge{}).Where("id = ? AND state = ? AND challenge_digest = ?", row.ID, row.State, row.ChallengeDigest).Updates(map[string]any{"state": "consumed", "updated_at_ms": now.UnixMilli()})
		if update.Error != nil {
			return update.Error
		}
		if update.RowsAffected != 1 {
			return teamVisualDecisionConflict()
		}
		if err = teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
			return err
		}
		if row.ExpiresAtMs <= s.now().UnixMilli() {
			return teamVisualDisplayExpired()
		}
		out, err = teamVisualDecisionResponse(tx, record, scope, false)
		return err
	})
	err = s.decisionWriteError(ctx, owner, initial.ProjectID, key, initial.SessionID, input.EventID, err)
	if err == nil {
		// A rejection or replacement approval also invalidates old per-state
		// grant bindings. Wake only after commit; ordinary unrelated states and
		// historical idempotent replays do not acquire new execution authority.
		notifyTeamVisualRevocation()
	}
	return out, err
}

// Revocation only requires the current owner's authenticated device event.
// Its event namespace is the immutable target's real display session; clients
// cannot choose another session to reuse an event. No old run/binding is locked.
func (s TeamVisualConfirmationService) RevokeDecision(ctx context.Context, owner TeamOwner, source dto.TeamVisualGatewayDeviceSource, projectID, decisionID string, raw []byte) (*dto.TeamVisualDecisionResponse, error) {
	if err := teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
		return nil, err
	}
	if err := teamVisualDecisionDB(s.DB, owner); err != nil {
		return nil, err
	}
	var r dto.TeamVisualRevokeRequest
	if _, err := decodeTeamVisualDesign(raw, dto.TeamVisualGatewayBodyLimit, &r); err != nil || r.Schema != dto.TeamVisualRevokeSchema || !teamDocumentRegistryControlID(projectID) || !teamDocumentRegistryControlID(decisionID) {
		return nil, teamVisualDecisionInvalid()
	}
	p := r.Payload
	selected, valid := teamVisualDesignIDs(p.StateIDs, teamImageVerificationAssetLimit)
	if p.Schema != dto.TeamVisualRevokeEventSchema || p.ProjectID != projectID || p.DecisionID != decisionID || !valid || !validTeamIdentifier(p.IdempotencyKey) || !teamVisualDecisionInputValid(p.Event) || p.ExpectedDecisionVersion < 0 || p.ExpectedDecisionVersion >= teamVisualSafeInteger {
		return nil, teamVisualDecisionInvalid()
	}
	replay, err := teamVisualDecisionReplay(s.DB.WithContext(ctx), owner, projectID, p.IdempotencyKey, raw)
	if err != nil {
		return nil, err
	}
	if replay != nil {
		return s.replayDecision(ctx, owner, replay)
	}
	target, err := teamVisualDecisionFind(s.DB.WithContext(ctx), owner, projectID, "id", decisionID)
	if err != nil {
		return nil, err
	}
	if target.Decision != "approve" || p.SessionID != target.SessionID {
		return nil, teamVisualDecisionConflict()
	}
	var targetStates []string
	if common.Unmarshal([]byte(target.StateIDsJSON), &targetStates) != nil {
		return nil, teamVisualDecisionConflict()
	}
	allowed := map[string]bool{}
	for _, id := range targetStates {
		allowed[id] = true
	}
	for id := range selected {
		if !allowed[id] {
			return nil, teamVisualDecisionInvalid()
		}
	}
	deviceDigest, err := teamVisualDeviceBindingDigest(source)
	if err != nil {
		return nil, err
	}
	if p.DeviceBindingDigest != deviceDigest || !validTeamVisualSurface(p.SurfaceKind) || !validTeamIdentifier(p.SurfaceBindingRef) || p.OccurredAtMs < target.CreatedAtMs || time.UnixMilli(p.OccurredAtMs).Sub(s.now()).Abs() > 60*time.Second {
		return nil, teamVisualDecisionInvalid()
	}
	eventRaw, eventDigest, err := teamVisualDecisionSignature(source, r.DevicePublicKey, r.DeviceSignature, dto.TeamVisualRevokeEventSchema, p)
	if err != nil {
		return nil, err
	}
	var out *dto.TeamVisualDecisionResponse
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			if e := tx.Model(&model.TeamVisualDecisionScope{}).Where("id = ? AND owner_key = ?", target.ScopeID, target.OwnerKey).UpdateColumn("version", gorm.Expr("version")).Error; e != nil {
				return e
			}
		}
		scope, err := teamVisualDecisionScopeLock(tx, owner, projectID, target.ScopeID)
		if err != nil {
			return err
		}
		if replay, err := teamVisualDecisionReplay(tx.Clauses(clause.Locking{Strength: "UPDATE"}), owner, projectID, p.IdempotencyKey, raw); err != nil {
			return err
		} else if replay != nil {
			out, err = teamVisualDecisionResponse(tx, *replay, scope, true)
			return err
		}
		states, err := teamVisualDecisionStates(tx, scope.ID, p.StateIDs, true)
		if err != nil {
			return err
		}
		if len(states) != len(selected) {
			return teamVisualDecisionConflict()
		}
		for _, v := range states {
			if v.DecisionID != target.ID || v.DecisionVersion != target.Version || v.CandidateID != target.CandidateID || v.ManifestDigest != target.ManifestDigest || v.State != "approved" {
				return teamVisualDecisionConflict()
			}
		}
		// Immutable target is reread after scope/state locks, never a run lock.
		var current model.TeamVisualDecisionRecord
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", target.ID, target.OwnerKey).First(&current).Error; err != nil {
			return err
		}
		if current.RequestRawSHA256 != target.RequestRawSHA256 {
			return teamVisualDecisionConflict()
		}
		now := s.now()
		if err = teamVisualDisplaySource(owner, source, raw, now); err != nil {
			return err
		}
		if err = teamVisualDecisionAdvance(tx, scope, p.ExpectedDecisionVersion, now.UnixMilli()); err != nil {
			return err
		}
		ids := []string{}
		required := map[string]bool{}
		for _, state := range states {
			ids = append(ids, state.StateID)
			var reqs []string
			if common.Unmarshal([]byte(state.RequirementIDsJSON), &reqs) != nil {
				return teamVisualDecisionConflict()
			}
			for _, id := range reqs {
				required[id] = true
			}
		}
		reqs := []string{}
		for id := range required {
			reqs = append(reqs, id)
		}
		sort.Strings(reqs)
		stateRaw, _ := common.Marshal(ids)
		reqRaw, _ := common.Marshal(reqs)
		sourceRaw, err := common.Marshal(source)
		if err != nil {
			return err
		}
		record := model.TeamVisualDecisionRecord{ID: common.GetUUID(), OwnerKey: target.OwnerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, ProjectID: projectID, SessionID: target.SessionID, ScopeID: scope.ID, Version: scope.Version, CandidateID: target.CandidateID, SourceRunID: target.SourceRunID, DisplayRunID: target.DisplayRunID, BaselineID: target.BaselineID, Revision: target.Revision, ManifestDigest: target.ManifestDigest, Decision: "revoke", TargetDecisionID: target.ID, StateIDsJSON: model.TeamDocument(stateRaw), RequirementIDsJSON: model.TeamDocument(reqRaw), EventID: p.Event.EventID, ClientTurnID: p.Event.ClientTurnID, InputText: model.TeamDocument(p.Event.InputText), InputSHA256: p.Event.InputSHA256, ExpectedDecisionVersion: p.ExpectedDecisionVersion, IdempotencyKey: p.IdempotencyKey, RequestJSON: model.TeamDocument(raw), RequestRawSHA256: TeamBytesDigest(raw), EventPayloadJSON: model.TeamDocument(eventRaw), EventPayloadDigest: eventDigest, DevicePublicKey: r.DevicePublicKey, DeviceSignature: r.DeviceSignature, SourceJSON: model.TeamDocument(sourceRaw), CreatedAtMs: now.UnixMilli()}
		for i := range states {
			states[i].DecisionID = record.ID
			states[i].DecisionVersion = record.Version
			states[i].State = "revoked"
			states[i].UpdatedAtMs = now.UnixMilli()
		}
		if err = teamVisualDecisionStoreStates(tx, record, states); err != nil {
			return err
		}
		if err = teamVisualDisplaySource(owner, source, raw, s.now()); err != nil {
			return err
		}
		out, err = teamVisualDecisionResponse(tx, record, scope, false)
		return err
	})
	err = s.decisionWriteError(ctx, owner, projectID, p.IdempotencyKey, target.SessionID, p.Event.EventID, err)
	if err == nil {
		notifyTeamVisualRevocation()
	}
	return out, err
}
