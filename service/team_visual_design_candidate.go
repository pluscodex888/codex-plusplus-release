package service

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamVisualDesignCandidateService struct{ DB *gorm.DB }

func teamVisualCandidateNotFound() error {
	return teamProtocolError("team_visual_design_candidate_not_found", 404, "visual design candidate was not found")
}
func teamVisualCandidateConflict() error {
	return teamProtocolError("team_visual_design_candidate_conflict", 409, "visual design candidate source or immutable revision changed")
}

func teamVisualCandidateScope(run model.TeamRun) dto.TeamVisualDesignScope {
	return dto.TeamVisualDesignScope{UserID: run.UserID, AnswerUserID: run.AnswerUserID, TeamID: strconv.FormatInt(run.TeamID, 10), TemplateKey: model.TeamTemplateHeavy, ConfigSnapshotDigest: run.ConfigSnapshotDigest, ProjectID: run.ProjectID, RunID: run.ID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch}
}

func teamVisualCandidateView(row model.TeamVisualDesignCandidate, run model.TeamRun) (*dto.TeamVisualDesignCandidate, error) {
	manifest, proof, err := ValidateTeamVisualDesignManifest([]byte(row.ManifestJSON), teamVisualCandidateScope(run))
	if err != nil || row.OwnerKey != run.OwnerKey || row.UserID != run.UserID || row.AnswerUserID != run.AnswerUserID || row.TeamID != run.TeamID || row.ProjectID != run.ProjectID || row.RunID != run.ID || row.BindingID != run.BindingID || row.ConfigSnapshotID != run.ConfigSnapshotID || row.ConfigSnapshotDigest != run.ConfigSnapshotDigest {
		return nil, teamVisualCandidateConflict()
	}
	if proof.RawSHA256 != row.RawSHA256 || proof.Digest != row.Digest || manifest.BaselineID != row.BaselineID || manifest.Revision != row.Revision || manifest.InputSnapshotID != row.InputSnapshotID || manifest.GoalAnchorDigest != row.GoalAnchorDigest {
		return nil, teamVisualCandidateConflict()
	}
	return &dto.TeamVisualDesignCandidate{CandidateID: row.ID, RunID: row.RunID, BaselineID: row.BaselineID, Revision: row.Revision, InputSnapshotID: row.InputSnapshotID, RawSHA256: row.RawSHA256, Digest: row.Digest, ProofState: proof.ProofState, ManifestRaw: string(row.ManifestJSON), CreatedAt: row.CreatedAt}, nil
}

// Historical reads require real owner/project identity, not a currently active
// grant or latest receipt. They do not authorize a new registration or action.
func (s TeamVisualDesignCandidateService) Read(ctx context.Context, owner TeamOwner, runID, candidateID string) (*dto.TeamVisualDesignCandidate, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !teamDocumentRegistryControlID(runID) || !teamDocumentRegistryControlID(candidateID) {
		return nil, teamVisualCandidateNotFound()
	}
	run, err := s.readOwnedRun(s.DB.WithContext(ctx), owner, runID)
	if err != nil {
		return nil, err
	}
	var row model.TeamVisualDesignCandidate
	err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ? AND project_id = ?", candidateID, run.ID, run.OwnerKey, run.ProjectID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamVisualCandidateNotFound()
	}
	if err != nil {
		return nil, err
	}
	return teamVisualCandidateView(row, *run)
}

func (s TeamVisualDesignCandidateService) readOwnedRun(db *gorm.DB, owner TeamOwner, runID string) (*model.TeamRun, error) {
	key := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var run model.TeamRun
	err := db.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", runID, key, owner.UserID, owner.AnswerUserID).First(&run).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamVisualCandidateNotFound()
	}
	if err != nil {
		return nil, err
	}
	var count int64
	if err = db.Model(&model.TeamProject{}).Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ? AND team_id = ?", run.ProjectID, key, owner.UserID, owner.AnswerUserID, run.TeamID).Count(&count).Error; err != nil {
		return nil, err
	}
	if count != 1 {
		return nil, teamVisualCandidateNotFound()
	}
	return &run, nil
}

// Register stores only an immutable, unapproved proposal. No run versions,
// grants, tasks, workers, budgets or semantic acceptance rows are changed.
func (s TeamVisualDesignCandidateService) Register(ctx context.Context, owner TeamOwner, runID, idempotencyKey string, raw []byte) (*dto.TeamVisualDesignCandidate, error) {
	if owner.UserID <= 0 || owner.AnswerUserID == "" {
		return nil, teamProtocolError("team_auth_required", 401, "authenticated owner is required")
	}
	if !teamDocumentRegistryControlID(runID) || !validTeamIdentifier(idempotencyKey) {
		return nil, teamVisualDesignInvalid()
	}
	run, err := s.readOwnedRun(s.DB.WithContext(ctx), owner, runID)
	if err != nil {
		return nil, err
	}
	manifest, proof, err := ValidateTeamVisualDesignManifest(raw, teamVisualCandidateScope(*run))
	if err != nil {
		return nil, err
	}
	var result *dto.TeamVisualDesignCandidate
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// SQLite's reservation precedes reads; SQL row-locking backends use the
		// shared parent -> run order. No visible run field is changed here.
		if tx.Dialector.Name() == "sqlite" {
			if err := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", runID, run.OwnerKey).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; err != nil {
				return err
			}
		}
		locked, parent, err := lockTeamWorkstreamRunScope(tx, run.OwnerKey, runID)
		if err != nil {
			return err
		}
		if teamVisualCandidateScope(*locked) != manifest.Scope || locked.BindingID != run.BindingID {
			return teamVisualCandidateConflict()
		}
		var existing model.TeamVisualDesignCandidate
		// A current locking read is required even after waiting on the run lock:
		// MySQL REPEATABLE READ may already have an older snapshot from lookup.
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND run_id = ? AND idempotency_key = ?", run.OwnerKey, runID, idempotencyKey).First(&existing).Error
		if err == nil {
			if existing.RawSHA256 != proof.RawSHA256 || string(existing.ManifestJSON) != string(raw) {
				return teamVisualCandidateConflict()
			}
			result, err = teamVisualCandidateView(existing, *locked)
			return err
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err = validateTeamWorkstreamSource(locked, parent); err != nil {
			return err
		}
		// Only a currently owned project run can register a new proposal. The
		// historical replay above deliberately does not require this activity.
		var project model.TeamProject
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", locked.ProjectID, locked.OwnerKey).First(&project).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamVisualCandidateConflict()
			}
			return err
		}
		activeID := locked.ID
		if parent != nil {
			activeID = parent.ID
		}
		if project.ActiveRunID != activeID || project.UserID != locked.UserID || project.AnswerUserID != locked.AnswerUserID || project.TeamID != locked.TeamID {
			return teamVisualCandidateConflict()
		}
		switch locked.State {
		case "planning", "running", "awaiting_user", "awaiting_client_commit":
		default:
			return teamVisualCandidateConflict()
		}
		if locked.InputSnapshotID != manifest.InputSnapshotID || locked.GoalAnchorDigest != manifest.GoalAnchorDigest {
			return teamVisualCandidateConflict()
		}
		if err = validateTeamVisualCandidateSource(tx, *locked, *manifest); err != nil {
			return err
		}
		var revision model.TeamVisualDesignCandidate
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND run_id = ? AND baseline_id = ? AND revision = ?", run.OwnerKey, runID, manifest.BaselineID, manifest.Revision).First(&revision).Error
		if err == nil {
			return teamVisualCandidateConflict()
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		row := model.TeamVisualDesignCandidate{ID: common.GetUUID(), OwnerKey: locked.OwnerKey, RunID: locked.ID, IdempotencyKey: idempotencyKey, BaselineID: manifest.BaselineID, Revision: manifest.Revision, UserID: locked.UserID, AnswerUserID: locked.AnswerUserID, TeamID: locked.TeamID, ProjectID: locked.ProjectID, BindingID: locked.BindingID, InputSnapshotID: locked.InputSnapshotID, ConfigSnapshotID: locked.ConfigSnapshotID, ConfigSnapshotDigest: locked.ConfigSnapshotDigest, GoalAnchorDigest: locked.GoalAnchorDigest, RunVersion: locked.Version, ManifestJSON: model.TeamDocument(string(raw)), RawSHA256: proof.RawSHA256, Digest: proof.Digest, CreatedAt: time.Now().Unix()}
		var receipt model.TeamContextReceipt
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", locked.InputSnapshotID, locked.OwnerKey).First(&receipt).Error; err != nil {
			return err
		}
		row.ContextDigest = receipt.Digest
		if err = tx.Create(&row).Error; err != nil {
			return err
		}
		result, err = teamVisualCandidateView(row, *locked)
		return err
	})
	return result, err
}

func validateTeamVisualCandidateSource(tx *gorm.DB, run model.TeamRun, manifest dto.TeamVisualDesignManifest) error {
	var snapshot model.TeamExecutionSnapshot
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamVisualCandidateConflict()
		}
		return err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil || config.SchemaVersion != 1 || config.TeamID != run.TeamID || config.TemplateKey != model.TeamTemplateHeavy || config.TemplateRevision != snapshot.TemplateRevision || config.ExecutionConfigRevision != snapshot.ExecutionConfigRevision {
		return teamVisualCandidateConflict()
	}
	leads := 0
	for _, role := range config.Roles {
		if role.RoleKey == model.TeamRoleLeadArt && role.ContractVersion == model.TeamRoleContractFor(model.TeamRoleLeadArt) && role.EffectiveModel != "" {
			leads++
		}
	}
	if leads != 1 {
		return teamVisualCandidateConflict()
	}
	var binding model.TeamWorkspaceBinding
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamVisualCandidateConflict()
		}
		return err
	}
	if binding.UserID != run.UserID || binding.AnswerUserID != run.AnswerUserID || binding.TeamID != run.TeamID || binding.ProjectID != run.ProjectID || binding.SessionID != run.SessionID || binding.ClientInstanceID != run.ClientInstanceID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.LatestReceiptID != manifest.InputSnapshotID {
		return teamVisualCandidateConflict()
	}
	var receipt model.TeamContextReceipt
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", manifest.InputSnapshotID, run.OwnerKey).First(&receipt).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return teamVisualCandidateConflict()
		}
		return err
	}
	if receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.BindingID != run.BindingID || receipt.ProjectID != run.ProjectID || receipt.TeamID != run.TeamID || receipt.SessionID != run.SessionID || receipt.WorkspaceEpoch != run.WorkspaceEpoch || receipt.Digest != binding.LatestDigest || verifyTeamContextMirror(receipt) != nil {
		return teamVisualCandidateConflict()
	}
	var envelope dto.TeamContextEnvelope
	if common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.ProjectID != run.ProjectID || envelope.TeamID != strconv.FormatInt(run.TeamID, 10) || envelope.SessionID != run.SessionID {
		return teamVisualCandidateConflict()
	}
	anchor, err := teamGoalAnchorDigest(envelope)
	if err != nil || anchor != run.GoalAnchorDigest {
		return teamVisualCandidateConflict()
	}
	files := map[string]dto.TeamContextFile{}
	for _, group := range [][]dto.TeamContextFile{envelope.FileContext, envelope.Constraints} {
		for _, file := range group {
			if _, exists := files[strings.ToLower(file.Path)]; exists {
				return teamVisualCandidateConflict()
			}
			files[strings.ToLower(file.Path)] = file
		}
	}
	for _, state := range manifest.States {
		for _, ref := range []dto.TeamVisualDesignDocumentRef{state.Environment.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
			path := strings.TrimPrefix(ref.Ref, "file:")
			file, ok := files[strings.ToLower(path)]
			if !ok || file.Path != path || file.State != "loaded" || file.Digest != ref.SHA256 || TeamBytesDigest([]byte(file.Body)) != ref.SHA256 {
				return teamVisualCandidateConflict()
			}
		}
	}
	return nil
}
