package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/gowebpki/jcs"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamOwner struct {
	UserID       int
	AnswerUserID string
}

type TeamContextService struct{ DB *gorm.DB }

func teamProtocolError(code string, status int, message string) error {
	return &dto.TeamProtocolError{Code: code, HTTPStatus: status, Message: message}
}

func TeamBytesDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Digest only: original history/IDs are never reconstructed from canonical bytes.
func TeamJSONDigest(data []byte) (string, error) {
	if err := common.ValidateJSONNoDuplicateObjectKeys(data); err != nil {
		return "", err
	}
	b, err := jcs.Transform(data)
	if err != nil {
		return "", err
	}
	return TeamBytesDigest(b), nil
}

// The self-describing digest field is excluded; file_digest still detects any
// byte change, including whitespace and an edited digest declaration.
func TeamHandoffDigest(data []byte) (string, error) {
	var content map[string]json.RawMessage
	if err := common.DecodeJsonStrict(data, &content); err != nil {
		return "", err
	}
	if content == nil {
		return "", errors.New("handoff must be an object")
	}
	delete(content, "payload_digest")
	b, err := common.Marshal(content)
	if err != nil {
		return "", err
	}
	return TeamJSONDigest(b)
}

func teamScopeKey(parts ...any) string {
	b, _ := common.Marshal(parts)
	return TeamBytesDigest(b)
}

func validTeamIdentifier(s string) bool {
	if len(s) < 1 || len(s) > 128 {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_.:", r)) {
			return false
		}
	}
	return true
}

func validateTeamCarryover(e *dto.TeamContextEnvelope) error {
	if e.Carryover == nil {
		return nil
	}
	invalid := teamProtocolError("team_carryover_invalid", 400, "invalid existing-project carryover admission")
	if !validTeamIdentifier(e.SourceProjectRef) || e.Carryover.SchemaVersion != 1 || e.Carryover.OriginalConsumedRequests < 0 || e.Carryover.MaxAdditionalRequests < 1 || e.Carryover.MaxAdditionalRequests > 100 || (e.Carryover.SourceRunID != "" && !validTeamIdentifier(e.Carryover.SourceRunID)) {
		return invalid
	}
	return nil
}

func validateTeamContext(e *dto.TeamContextEnvelope) (int64, error) {
	invalid := teamProtocolError("team_context_invalid", 400, "invalid team context envelope")
	if e.ProtocolVersion != dto.TeamProtocolVersion {
		return 0, invalid
	}
	teamID, err := strconv.ParseInt(e.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != e.TeamID {
		return 0, invalid
	}
	for _, id := range []string{e.ClientInstanceID, e.WorkspaceID, e.WorkspaceEpoch, e.ProjectID, e.ProjectKey, e.SessionID, e.BranchID, e.ClientTurnID, e.IdempotencyKey, e.Handoff.Epoch} {
		if !validTeamIdentifier(id) {
			return 0, invalid
		}
	}
	if (e.BaseContextReceiptID == "") != (e.BaseDigest == "") || e.Handoff.Revision < 0 || e.Handoff.Revision > 9007199254740991 {
		return 0, invalid
	}
	if e.History.Mode != "full" && e.History.Mode != "delta" && e.History.Mode != "none" {
		return 0, invalid
	}
	if e.History.Mode == "full" && e.History.BaseSnapshotID != "" || e.History.Mode == "none" && len(e.History.Items) != 0 {
		return 0, invalid
	}
	if e.History.Mode != "full" && (e.BaseContextReceiptID == "" || e.History.BaseSnapshotID != e.BaseContextReceiptID) {
		return 0, teamProtocolError("team_context_need_full", 409, "a complete context snapshot is required")
	}
	if err := validateTeamObjectiveContext(e.Objectives); err != nil {
		return 0, err
	}
	if e.SourceProjectRef != "" && !validTeamIdentifier(e.SourceProjectRef) {
		return 0, teamProtocolError("team_carryover_invalid", 400, "source project reference is invalid")
	}
	if err := validateTeamCarryover(e); err != nil {
		return 0, err
	}
	for _, files := range [][]dto.TeamContextFile{e.Constraints, e.FileContext} {
		seen := map[string]bool{}
		for _, f := range files {
			if f.Path == "" || len(f.Path) > 1024 || path.IsAbs(f.Path) || path.Clean(f.Path) != f.Path || f.Path == ".." || strings.HasPrefix(f.Path, "../") || strings.ContainsAny(f.Path, "\\:\x00") || seen[f.Path] {
				return 0, invalid
			}
			seen[f.Path] = true
			if f.State == "not_loaded" {
				if f.Body != "" || f.Digest != "" {
					return 0, invalid
				}
				continue
			}
			if f.State != "loaded" || !utf8.ValidString(f.Body) || TeamBytesDigest([]byte(f.Body)) != f.Digest {
				return 0, invalid
			}
		}
	}
	if !utf8.ValidString(e.Handoff.Content) || TeamBytesDigest([]byte(e.Handoff.Content)) != e.Handoff.FileDigest {
		return 0, invalid
	}
	digest, err := TeamHandoffDigest([]byte(e.Handoff.Content))
	if err != nil || digest != e.Handoff.PayloadDigest {
		return 0, invalid
	}
	var handoff struct {
		SchemaVersion int    `json:"schema_version"`
		ProjectKey    string `json:"project_key"`
		StateEpoch    string `json:"state_epoch"`
		Revision      int64  `json:"revision"`
		PayloadDigest string `json:"payload_digest"`
	}
	if common.Unmarshal([]byte(e.Handoff.Content), &handoff) != nil || handoff.SchemaVersion != 1 || handoff.ProjectKey != e.ProjectKey || handoff.StateEpoch != e.Handoff.Epoch || handoff.Revision != e.Handoff.Revision || handoff.PayloadDigest != e.Handoff.PayloadDigest {
		return 0, invalid
	}
	if err = alignTeamHandoffObjectives(e); err != nil {
		return 0, err
	}
	digest, err = TeamJSONDigest(e.ToolsCapabilities)
	if err != nil || digest != e.CapabilitiesDigest || common.GetJsonType(e.ToolsCapabilities) != "object" || common.GetJsonType(e.WorkspaceManifest) != "object" {
		return 0, invalid
	}
	return teamID, nil
}

func validateTeamObjectiveContext(objectives dto.TeamObjectiveContext) error {
	empty := objectives.SchemaVersion == 0 && objectives.Revision == 0 && objectives.LongTerm == "" && objectives.MidTerm == "" && objectives.ShortTerm == "" && len(objectives.DocumentRefs) == 0 && len(objectives.BusinessDesignRefs) == 0 && len(objectives.TechnicalDesignRefs) == 0 && objectives.Digest == ""
	if empty {
		return nil
	}
	if objectives.SchemaVersion != 1 || objectives.Revision < 1 || objectives.LongTerm == "" || objectives.MidTerm == "" || objectives.ShortTerm == "" || !teamSHA256Digest(objectives.Digest) {
		return teamProtocolError("team_objectives_invalid", 400, "objective context needs versioned long, mid and short term documents")
	}
	for _, ref := range append(append(append([]string{}, objectives.DocumentRefs...), objectives.BusinessDesignRefs...), objectives.TechnicalDesignRefs...) {
		if !validTeamIdentifier(ref) {
			return teamProtocolError("team_objectives_invalid", 400, "objective document reference is invalid")
		}
	}
	copyObjectives := objectives
	copyObjectives.Digest = ""
	body, err := common.Marshal(copyObjectives)
	if err != nil {
		return teamProtocolError("team_objectives_invalid", 400, "objective context is not valid JSON")
	}
	digest, err := TeamJSONDigest(body)
	if err != nil || digest != objectives.Digest {
		return teamProtocolError("team_objectives_invalid", 400, "objective context digest does not match")
	}
	return nil
}

// teamGoalAnchorDigest is the stable identity of the user's intent for one
// context revision. It intentionally contains only server-validated protocol
// fields: the versioned long/mid/short objective document and the current
// goal, scoped to the project. Task specifications copy this digest so a
// later patrol can detect an unrelated branch without asking a model to guess
// whether two pieces of prose are related.
func teamGoalAnchorDigest(e dto.TeamContextEnvelope) (string, error) {
	body, err := common.Marshal(map[string]any{
		"project_id":   e.ProjectID,
		"project_key":  e.ProjectKey,
		"objectives":   e.Objectives,
		"current_goal": e.CurrentGoal,
	})
	if err != nil {
		return "", err
	}
	return TeamJSONDigest(body)
}

// Submit accepts client-committed state only. It does not call a model, reserve
// billing, or modify canonical model-response history.
func (s TeamContextService) Submit(ctx context.Context, owner TeamOwner, raw []byte) (*dto.TeamContextReceipt, error) {
	return s.submit(ctx, owner, raw, false)
}

func (s TeamContextService) submit(ctx context.Context, owner TeamOwner, raw []byte, adopting bool) (*dto.TeamContextReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if len(raw) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_context_too_large", 413, "team context exceeds the byte budget")
	}
	var e dto.TeamContextEnvelope
	if err := common.DecodeJsonStrict(raw, &e); err != nil {
		return nil, teamProtocolError("team_context_invalid", 400, "invalid team context envelope")
	}
	teamID, err := validateTeamContext(&e)
	if err != nil {
		return nil, err
	}
	requestDigest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, teamProtocolError("team_context_invalid", 400, "invalid team context envelope")
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	bindingID := teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectID, e.SessionID, e.BranchID)
	var team model.Team
	if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", teamID, owner.UserID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_not_found", 404, "team was not found")
		}
		return nil, err
	}
	var project model.TeamProject
	if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND team_id = ? AND project_key = ?", e.ProjectID, ownerKey, teamID, e.ProjectKey).First(&project).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_project_not_found", 404, "team project was not found")
		}
		return nil, err
	}
	var existing model.TeamContextReceipt
	if project.SourceKey != teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectKey) {
		return nil, teamProtocolError("team_workspace_mismatch", 409, "project is bound to another physical workspace; adopt this workspace explicitly")
	}
	if !carryoverMatchesProject(e, project) {
		return nil, teamProtocolError("team_carryover_rebind", 409, "existing-project carryover does not match the server admission")
	}
	err = s.DB.WithContext(ctx).Where("owner_key = ? AND binding_id = ? AND idempotency_key = ?", ownerKey, bindingID, e.IdempotencyKey).First(&existing).Error
	if err == nil {
		return teamContextReplay(existing, requestDigest)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var binding model.TeamWorkspaceBinding
	err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", bindingID, ownerKey).First(&binding).Error
	newBinding := errors.Is(err, gorm.ErrRecordNotFound)
	if err != nil && !newBinding {
		return nil, err
	}
	if newBinding && e.BaseContextReceiptID != "" || !newBinding && (e.BaseContextReceiptID != binding.LatestReceiptID || e.BaseDigest != binding.LatestDigest || e.WorkspaceEpoch != binding.WorkspaceEpoch) {
		return nil, teamProtocolError("team_context_conflict", 409, "context baseline changed; synchronize local state")
	}
	// Objective documents are append-only intent for a project.  Older clients
	// may omit the optional field; inherit the last committed version rather
	// than silently clearing the assistant's long/mid/short-term goals.
	if e.Objectives.Revision == 0 && !newBinding && binding.LatestReceiptID != "" {
		var prior model.TeamContextReceipt
		if err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND binding_id = ?", binding.LatestReceiptID, ownerKey, bindingID).First(&prior).Error; err != nil {
			return nil, err
		}
		var priorEnvelope dto.TeamContextEnvelope
		if err = common.Unmarshal([]byte(prior.EnvelopeJSON), &priorEnvelope); err != nil {
			return nil, teamProtocolError("team_context_invalid", 400, "previous objective context is invalid")
		}
		e.Objectives = priorEnvelope.Objectives
	}
	items := e.History.Items
	history, err := rawTeamContextHistory(raw)
	if err != nil {
		return nil, err
	}
	if e.History.Mode != "full" {
		var base model.TeamContextReceipt
		err = s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND binding_id = ?", e.BaseContextReceiptID, ownerKey, bindingID).First(&base).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_context_need_full", 409, "a complete context snapshot is required")
		}
		if err != nil {
			return nil, err
		}
		if err = verifyTeamContextMirror(base); err != nil {
			return nil, err
		}
		var priorItems []json.RawMessage
		if err = common.Unmarshal([]byte(base.HistoryJSON), &priorItems); err != nil {
			return nil, err
		}
		items = append(priorItems, items...)
		history = appendRawTeamContextHistory([]byte(base.HistoryJSON), history)
	}
	if len(history) > dto.TeamHistoryByteBudget {
		return nil, teamProtocolError("team_history_too_large", 413, "team history exceeds the byte budget")
	}
	if err = validateTeamCommittedHistory(items); err != nil {
		return nil, err
	}
	e.History = dto.TeamContextHistory{Mode: "full", Items: items}
	envelope, err := marshalTeamContextWithHistory(e, history)
	if err != nil {
		return nil, err
	}
	if len(envelope) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_context_too_large", 413, "team context exceeds the byte budget")
	}
	digest, err := TeamJSONDigest(envelope)
	if err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	receipt := model.TeamContextReceipt{ID: common.GetUUID(), OwnerKey: ownerKey, BindingID: bindingID, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectID: e.ProjectID, SessionID: e.SessionID, ClientTurnID: e.ClientTurnID, WorkspaceEpoch: e.WorkspaceEpoch, ContextRevision: binding.Version + 1, IdempotencyKey: e.IdempotencyKey, RequestDigest: requestDigest, Digest: digest, EnvelopeJSON: model.TeamDocument(envelope), HistoryJSON: model.TeamDocument(history), HistoryBytes: len(history), CreatedAt: now}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := validateTeamDocumentRegistryContext(tx, owner, bindingID, binding, e, newBinding, adopting); err != nil {
			return err
		}
		if newBinding {
			candidate := model.TeamWorkspaceBinding{ID: bindingID, OwnerKey: ownerKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ClientInstanceID: e.ClientInstanceID, WorkspaceID: e.WorkspaceID, WorkspaceEpoch: e.WorkspaceEpoch, ProjectID: e.ProjectID, SessionID: e.SessionID, BranchID: e.BranchID}
			created := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&candidate)
			if created.Error != nil {
				return created.Error
			}
			if created.RowsAffected != 1 {
				return teamProtocolError("team_context_conflict", 409, "context baseline changed; synchronize local state")
			}
		}
		updated := tx.Model(&model.TeamWorkspaceBinding{}).Where("id = ? AND owner_key = ? AND version = ? AND latest_receipt_id = ?", bindingID, ownerKey, binding.Version, binding.LatestReceiptID).Updates(map[string]any{"version": receipt.ContextRevision, "latest_receipt_id": receipt.ID, "latest_digest": receipt.Digest, "updated_at": now})
		if updated.Error != nil {
			return updated.Error
		}
		if updated.RowsAffected != 1 {
			return teamProtocolError("team_context_conflict", 409, "context baseline changed; synchronize local state")
		}
		return tx.Create(&receipt).Error
	})
	if err != nil {
		// A same-key concurrent winner is a replay, never a second submission.
		if lookup := s.DB.WithContext(ctx).Where("owner_key = ? AND binding_id = ? AND idempotency_key = ?", ownerKey, bindingID, e.IdempotencyKey).First(&existing); lookup.Error == nil {
			return teamContextReplay(existing, requestDigest)
		}
		return nil, err
	}
	return teamContextReplay(receipt, requestDigest)
}

func teamContextReplay(r model.TeamContextReceipt, digest string) (*dto.TeamContextReceipt, error) {
	if r.RequestDigest != digest {
		return nil, teamProtocolError("team_idempotency_conflict", 409, "idempotency key was used for different context")
	}
	if err := verifyTeamContextMirror(r); err != nil {
		return nil, err
	}
	return &dto.TeamContextReceipt{ProjectID: r.ProjectID, ContextReceiptID: r.ID, SnapshotID: r.ID, ContextRevision: r.ContextRevision, Digest: r.Digest, WorkspaceEpoch: r.WorkspaceEpoch, HistoryBytes: r.HistoryBytes}, nil
}

// Adopt is explicit and owner-scoped. A copied project_key never discovers an
// existing account's or another physical workspace's project association.
func (s TeamContextService) Adopt(ctx context.Context, owner TeamOwner, raw []byte) (*dto.TeamContextReceipt, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if len(raw) > dto.TeamContextByteBudget {
		return nil, teamProtocolError("team_context_too_large", 413, "team context exceeds the byte budget")
	}
	var e dto.TeamContextEnvelope
	if common.DecodeJsonStrict(raw, &e) != nil || e.ProjectID != "" || e.BaseContextReceiptID != "" || e.History.Mode != "full" {
		return nil, teamProtocolError("team_context_invalid", 400, "invalid project adoption envelope")
	}
	e.ProjectID = common.GetUUID()
	teamID, err := validateTeamContext(&e)
	if err != nil {
		return nil, err
	}
	var team model.Team
	if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", teamID, owner.UserID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamProtocolError("team_not_found", 404, "team was not found")
		}
		return nil, err
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	// A continuation is resolved from the owner's durable source project. The
	// client may omit the carryover object on the first adoption; it may not
	// choose the historical counts. Existing destination replays reuse the
	// already persisted admission below.
	var carryover *teamCarryoverAdmission
	if e.SourceProjectRef != "" {
		carryover, err = (TeamContextService{DB: s.DB}).resolveCarryoverSource(ctx, ownerKey, teamID, e.SourceProjectRef)
		if err != nil {
			return nil, err
		}
		if e.Carryover != nil {
			if err = validateTeamCarryover(&e); err != nil || e.Carryover.SourceRunID != carryover.SourceRunID || e.Carryover.OriginalConsumedRequests != carryover.OriginalConsumed || e.Carryover.MaxAdditionalRequests != carryover.MaxAdditionalRequests {
				return nil, teamProtocolError("team_carryover_invalid", 409, "carryover admission does not match the owned source project")
			}
		}
		e.Carryover = carryoverDTO(carryover)
	} else if e.Carryover != nil {
		return nil, teamProtocolError("team_carryover_invalid", 400, "carryover requires a source project reference")
	}
	sourceKey := teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectKey)
	project := model.TeamProject{ID: e.ProjectID, OwnerKey: ownerKey, SourceKey: sourceKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ProjectKey: e.ProjectKey, CreatedAt: time.Now().Unix()}
	if carryover != nil {
		project.CarryoverSourceProjectID = carryover.SourceProjectID
		project.CarryoverSourceRunID = carryover.SourceRunID
		project.CarryoverOriginalMaxRequests = carryover.OriginalMaxRequests
		project.CarryoverOriginalConsumed = carryover.OriginalConsumed
		project.CarryoverMaxAdditionalRequests = carryover.MaxAdditionalRequests
	}
	history, err := rawTeamContextHistory(raw)
	if err != nil {
		return nil, err
	}
	if len(history) > dto.TeamHistoryByteBudget {
		return nil, teamProtocolError("team_history_too_large", 413, "team history exceeds the byte budget")
	}
	if err = validateTeamCommittedHistory(e.History.Items); err != nil {
		return nil, err
	}
	// Reserving identity is retryable and does not commit context or execution.
	// No serialization, hashing or model calls run inside a DB transaction.
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&project).Error; err != nil {
		return nil, err
	}
	// GORM combines a populated destination PK with Where; clear the losing
	// reservation's generated ID before reading the durable concurrent winner.
	project = model.TeamProject{}
	if err = s.DB.WithContext(ctx).Where("source_key = ? AND owner_key = ?", sourceKey, ownerKey).First(&project).Error; err != nil {
		return nil, err
	}
	e.ProjectID = project.ID
	body, err := marshalTeamContextWithHistory(e, history)
	if err != nil {
		return nil, err
	}
	// The pre-objectives DTO normalized adoption without an objectives field.
	// A struct-valued omitempty field now emits {}, so an old accepted request
	// whose response was lost would otherwise change identity during replay.
	// Only an originally omitted field and a matching immutable legacy receipt
	// qualify. Explicit new objective input keeps the ordinary strict identity.
	var original map[string]json.RawMessage
	if err = common.Unmarshal(raw, &original); err != nil {
		return nil, err
	}
	objectivesProvided := false
	for key := range original {
		objectivesProvided = objectivesProvided || strings.EqualFold(key, "objectives")
	}
	if !objectivesProvided {
		var legacy map[string]json.RawMessage
		if err = common.Unmarshal(body, &legacy); err != nil {
			return nil, err
		}
		delete(legacy, "objectives")
		legacyBody, marshalErr := common.Marshal(legacy)
		if marshalErr != nil {
			return nil, marshalErr
		}
		legacyDigest, digestErr := TeamJSONDigest(legacyBody)
		if digestErr != nil {
			return nil, digestErr
		}
		bindingID := teamScopeKey(ownerKey, teamID, e.ClientInstanceID, e.WorkspaceID, e.ProjectID, e.SessionID, e.BranchID)
		var accepted model.TeamContextReceipt
		lookupErr := s.DB.WithContext(ctx).Where("owner_key = ? AND binding_id = ? AND idempotency_key = ?", ownerKey, bindingID, e.IdempotencyKey).First(&accepted).Error
		if lookupErr != nil && !errors.Is(lookupErr, gorm.ErrRecordNotFound) {
			return nil, lookupErr
		}
		if lookupErr == nil && accepted.RequestDigest == legacyDigest {
			var previous map[string]json.RawMessage
			if common.Unmarshal([]byte(accepted.EnvelopeJSON), &previous) == nil {
				previousObjectives := false
				for key := range previous {
					previousObjectives = previousObjectives || strings.EqualFold(key, "objectives")
				}
				if !previousObjectives {
					return teamContextReplay(accepted, legacyDigest)
				}
			}
		}
	}
	return s.submit(ctx, owner, body, true)
}

func (s TeamContextService) Read(ctx context.Context, owner TeamOwner, receiptID string) (*model.TeamContextReceipt, error) {
	var r model.TeamContextReceipt
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ?", receiptID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&r).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamProtocolError("team_context_not_found", 404, "context snapshot was not found")
	}
	if err != nil {
		return nil, err
	}
	if err = verifyTeamContextMirror(r); err != nil {
		return nil, err
	}
	return &r, nil
}

func verifyTeamContextMirror(r model.TeamContextReceipt) error {
	digest, err := TeamJSONDigest([]byte(r.EnvelopeJSON))
	if err != nil || digest != r.Digest {
		return teamProtocolError("team_context_integrity_error", 409, "context mirror integrity check failed; submit a full local snapshot")
	}
	var e dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(r.EnvelopeJSON), &e) != nil {
		return teamProtocolError("team_context_integrity_error", 409, "context mirror integrity check failed; submit a full local snapshot")
	}
	history, err := rawTeamContextHistory([]byte(r.EnvelopeJSON))
	if err != nil || string(history) != string(r.HistoryJSON) || len(history) != r.HistoryBytes {
		return teamProtocolError("team_context_integrity_error", 409, "context mirror integrity check failed; submit a full local snapshot")
	}
	return nil
}

// Checks Responses history without rewriting call/output IDs, arguments,
// provider extensions or order. Tool outputs must reference earlier calls.
func validateTeamCommittedHistory(items []json.RawMessage) error {
	pending := map[string]map[string]bool{}
	seen := map[string]bool{}
	for _, raw := range items {
		var item struct {
			Type       string `json:"type"`
			Status     string `json:"status"`
			Role       string `json:"role"`
			CallID     string `json:"call_id"`
			ToolCallID string `json:"tool_call_id"`
			ToolUseID  string `json:"tool_use_id"`
			ID         string `json:"id"`
		}
		if common.Unmarshal(raw, &item) != nil || common.GetJsonType(raw) != "object" {
			return teamProtocolError("team_history_invalid", 400, "invalid committed history")
		}
		if item.Status != "" && item.Status != "completed" {
			return teamProtocolError("team_history_incomplete", 409, "history contains an incomplete response")
		}
		var object map[string]json.RawMessage
		if common.Unmarshal(raw, &object) != nil {
			return teamProtocolError("team_history_invalid", 400, "invalid committed history")
		}
		if callsRaw, present := object["tool_calls"]; present {
			if item.Role != "assistant" || common.GetJsonType(callsRaw) != "array" {
				return teamProtocolError("team_history_invalid", 400, "invalid chat tool calls")
			}
			var calls []json.RawMessage
			if common.Unmarshal(callsRaw, &calls) != nil {
				return teamProtocolError("team_history_invalid", 400, "invalid chat tool calls")
			}
			for _, callRaw := range calls {
				var call struct {
					Type     string          `json:"type"`
					ID       string          `json:"id"`
					Function json.RawMessage `json:"function"`
				}
				if common.Unmarshal(callRaw, &call) != nil || common.GetJsonType(callRaw) != "object" || call.Type != "function" || !validToolHistoryID(call.ID) {
					return teamProtocolError("team_history_invalid", 400, "invalid chat tool call")
				}
				var function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				}
				if common.Unmarshal(call.Function, &function) != nil || function.Name == "" || !json.Valid(call.Function) {
					return teamProtocolError("team_history_invalid", 400, "invalid chat tool call payload")
				}
				var functionObject map[string]json.RawMessage
				if common.Unmarshal(call.Function, &functionObject) != nil || common.GetJsonType(call.Function) != "object" {
					return teamProtocolError("team_history_invalid", 400, "invalid chat tool call payload")
				}
				arguments, hasArguments := functionObject["arguments"]
				if !hasArguments || common.GetJsonType(arguments) != "string" || seen[call.ID] {
					return teamProtocolError("team_history_invalid", 400, "invalid chat tool call payload")
				}
				seen[call.ID] = true
				pending[call.ID] = map[string]bool{"chat_tool_output": true}
			}
		}
		if item.Role == "tool" {
			if !validToolHistoryID(item.ToolCallID) || !pending[item.ToolCallID]["chat_tool_output"] {
				return teamProtocolError("team_history_invalid", 400, "invalid chat tool output relationship")
			}
			delete(pending, item.ToolCallID)
			continue
		}
		switch item.Type {
		case "function_call", "custom_tool_call", "tool_call", "tool_use":
			callID := item.CallID
			if callID == "" {
				callID = item.ToolCallID
			}
			if callID == "" {
				callID = item.ToolUseID
			}
			if callID == "" {
				callID = item.ID
			}
			if !validToolHistoryID(callID) || seen[callID] {
				return teamProtocolError("team_history_invalid", 400, "invalid tool call relationship")
			}
			seen[callID] = true
			expected := map[string]bool{}
			switch item.Type {
			case "function_call":
				expected["function_call_output"] = true
			case "custom_tool_call":
				expected["custom_tool_call_output"] = true
			default:
				expected["tool_result"] = true
				expected["tool_call_result"] = true
			}
			pending[callID] = expected
		case "function_call_output", "custom_tool_call_output", "tool_result", "tool_call_result":
			callID := item.CallID
			if callID == "" {
				callID = item.ToolCallID
			}
			if callID == "" {
				callID = item.ToolUseID
			}
			if !validToolHistoryID(callID) || !pending[callID][item.Type] {
				return teamProtocolError("team_history_invalid", 400, "invalid tool output relationship")
			}
			delete(pending, callID)
		}
	}
	if len(pending) > 0 {
		return teamProtocolError("team_history_incomplete", 409, "committed history has unfinished tool calls")
	}
	return nil
}

func validToolHistoryID(id string) bool {
	if len(id) < 1 || len(id) > 256 {
		return false
	}
	for _, r := range id {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == ':' || r == '-') {
			return false
		}
	}
	return true
}
