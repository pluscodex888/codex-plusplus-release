package service

import (
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func supportsTeamVisualProtectionV2(capabilities []byte) bool {
	var caps struct {
		Versions []string `json:"image_verification_spec_versions"`
	}
	if common.Unmarshal(capabilities, &caps) != nil || len(caps.Versions) == 0 || len(caps.Versions) > 2 {
		return false
	}
	seen := map[string]bool{}
	for _, version := range caps.Versions {
		if seen[version] || version != "team-image-verification-spec/v1" && version != teamImageVerificationSpecV2 {
			return false
		}
		seen[version] = true
	}
	return seen[teamImageVerificationSpecV2]
}

func validateTeamVisualProtectionTemplate(tx *gorm.DB, run model.TeamRun) error {
	var snapshot model.TeamExecutionSnapshot
	if err := tx.Where("id = ? AND team_id = ? AND user_id = ?", run.ConfigSnapshotID, run.TeamID, run.UserID).First(&snapshot).Error; err != nil {
		return err
	}
	var config model.TeamExecutionConfig
	if snapshot.Digest != run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.Unmarshal([]byte(snapshot.ConfigJSON), &config) != nil || config.TemplateKey != model.TeamTemplateHeavy {
		return teamVisualProtectionInvalid()
	}
	return nil
}

// Called only after the real grant and declared fixed-write contract passed.
// v1 documents preserve the old behavior and do not gain a protection claim.
func validateTeamVisualContextWriteTx(tx *gorm.DB, run model.TeamRun, write *teamContextOutputWrite) error {
	if write == nil || write.Content == nil || write.kind != teamImageSpecContextOutput {
		return nil
	}
	spec, err := parseTeamImageVerificationSpec([]byte(*write.Content))
	if err != nil {
		return err
	}
	if spec.VisualScope == nil {
		return nil
	}
	if err = validateTeamVisualProtectionTemplate(tx, run); err != nil {
		return err
	}
	var receipt model.TeamContextReceipt
	if err = tx.Where("id = ? AND owner_key = ? AND project_id = ?", run.InputSnapshotID, run.OwnerKey, run.ProjectID).First(&receipt).Error; err != nil {
		return err
	}
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || !supportsTeamVisualProtectionV2(envelope.ToolsCapabilities) {
		return teamVisualProtectionInvalid()
	}
	return validateTeamVisualRequirementBodies(*spec.VisualScope, envelope)
}

func validateTeamVisualRequirementBodies(scope dto.TeamVisualProtectionScope, envelope dto.TeamContextEnvelope) error {
	files := map[string]dto.TeamContextFile{}
	for _, file := range envelope.FileContext {
		key := strings.ToLower(file.Path)
		if _, duplicate := files[key]; duplicate {
			return teamVisualProtectionInvalid()
		}
		files[key] = file
	}
	for _, state := range scope.States {
		for _, document := range state.RequirementDocuments {
			path := strings.TrimPrefix(document.Ref, "file:")
			file, exists := files[strings.ToLower(path)]
			if !exists || file.Path != path || file.Scope != "project" || file.State != "loaded" || file.Digest != document.SHA256 || TeamBytesDigest([]byte(file.Body)) != document.SHA256 {
				return teamVisualProtectionInvalid()
			}
		}
	}
	return nil
}

// The caller already holds parent/run/task locks. Project is the shared
// serialization point for installing a restriction versus another run's send.
func lockTeamVisualProtectionProject(tx *gorm.DB, run model.TeamRun) error {
	var project model.TeamProject
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ? AND owner_key = ?", run.ProjectID, run.OwnerKey).First(&project).Error
}

// Invoked only inside AcceptHandoff after exact candidate, source, receipt,
// original history and fixed-write readback validation. It cannot be called by
// a client endpoint or a planner. The immutable receipt retains original bytes.
func installTeamVisualProtectionsTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, candidate model.TeamHandoffCandidate, receiptID string, committed dto.TeamContextEnvelope) error {
	if len(task.Specification) == 0 {
		return nil // Preserve pre-declaration role submissions.
	}
	var taskSpec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &taskSpec) != nil {
		return teamVisualProtectionInvalid()
	}
	if len(taskSpec.ContextOutputs) == 0 {
		return nil
	}
	// Registry additions only cover a path's first origin. Read this exact
	// submission so same-path v1->v2 and subsequent revisions cannot disappear.
	var submission model.TeamRoleSubmission
	if err := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ? AND state = ?", candidate.ID, run.ID, task.ID, "proposed").First(&submission).Error; err != nil {
		return err
	}
	bundle, record, err := readTeamBundle(tx, run, task)
	if err != nil {
		return err
	}
	var result dto.TeamRoleResult
	digest, err := TeamJSONDigest([]byte(submission.ResultJSON))
	if err != nil || digest != submission.ResultDigest || digest != task.ResultDigest || record.ID != submission.BundleID || bundle.ProjectID != run.ProjectID || common.Unmarshal([]byte(submission.ResultJSON), &result) != nil || result.TaskID != task.ID {
		return teamVisualProtectionInvalid()
	}
	seen := map[string]bool{}
	for _, delivery := range result.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" {
			continue
		}
		declaration := teamContextOutputPath(taskSpec, parts[2])
		if declaration == nil {
			continue
		}
		if parts[2] != declaration.Path || seen[declaration.Path] || !teamDocumentRegistryControlID(parts[1]) {
			return teamVisualProtectionInvalid()
		}
		artifact, _, err := verifiedTeamContextOutputDelivery(tx, run, task, *declaration, parts[1], delivery, result.Evidence)
		if err != nil {
			return err
		}
		if artifact == nil {
			continue
		}
		seen[declaration.Path] = true
		if artifact.Kind != teamImageSpecContextOutput {
			continue // Comparison drafts do not install image protection claims.
		}
		spec, err := parseTeamImageVerificationSpec([]byte(artifact.Content))
		if err != nil {
			return err
		}
		if spec.VisualScope == nil {
			continue
		}
		matches := 0
		for _, file := range committed.FileContext {
			if strings.EqualFold(file.Path, artifact.Path) {
				if file.Path != artifact.Path || file.Scope != "project" || file.State != "loaded" || file.Body != artifact.Content || file.Digest != artifact.Digest || TeamBytesDigest([]byte(file.Body)) != artifact.Digest {
					return teamVisualProtectionInvalid()
				}
				matches++
			}
		}
		if matches != 1 || !supportsTeamVisualProtectionV2(committed.ToolsCapabilities) {
			return teamVisualProtectionInvalid()
		}
		if err = validateTeamVisualProtectionTemplate(tx, run); err != nil {
			return err
		}
		if err = validateTeamVisualRequirementBodies(*spec.VisualScope, committed); err != nil {
			return err
		}
		if err = lockTeamVisualProtectionProject(tx, run); err != nil {
			return err
		}
		raw, err := common.Marshal(spec.VisualScope)
		if err != nil {
			return err
		}
		digest, err := TeamJSONDigest(raw)
		if err != nil {
			return err
		}
		key, _ := common.Marshal([]any{run.OwnerKey, run.ProjectID, spec.VisualScope.BaselineID, spec.VisualScope.Revision})
		row := model.TeamVisualProtectionRevision{ID: TeamBytesDigest(key), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, BaselineID: spec.VisualScope.BaselineID, Revision: spec.VisualScope.Revision, SourceRunID: run.ID, SourceTaskID: candidate.TaskID, SourceCandidateID: candidate.ID, CommittedReceiptID: receiptID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, SpecPath: artifact.Path, SpecSHA256: artifact.Digest, ScopeJSON: model.TeamDocument(raw), ScopeDigest: digest, CreatedAt: time.Now().Unix()}
		if err = persistTeamVisualProtectionRevisionTx(tx, row, *spec.VisualScope); err != nil {
			return err
		}
	}
	return nil
}

// Only the verified ACK installer calls this persistence primitive in product
// code. Its inputs have already passed full provenance and project locking.
func persistTeamVisualProtectionRevisionTx(tx *gorm.DB, row model.TeamVisualProtectionRevision, scope dto.TeamVisualProtectionScope) error {
	var old model.TeamVisualProtectionRevision
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", row.ID).First(&old).Error
	if err == nil {
		if old.OwnerKey != row.OwnerKey || old.ProjectID != row.ProjectID || old.ScopeDigest != row.ScopeDigest || old.SpecPath != row.SpecPath || old.SpecSHA256 != row.SpecSHA256 {
			return teamVisualProtectionInvalid()
		}
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err = tx.Create(&row).Error; err != nil {
		return err
	}
	for _, state := range scope.States {
		for _, path := range state.ImplementationPaths {
			path = strings.ToLower(path)
			identity, _ := common.Marshal([]string{row.OwnerKey, row.ProjectID, row.BaselineID, state.StateID, path})
			projection := model.TeamVisualProtectionPath{ID: TeamBytesDigest(identity), OwnerKey: row.OwnerKey, ProjectID: row.ProjectID, BaselineID: row.BaselineID, StateID: state.StateID, PageID: state.PageID, NormalizedPath: path, PathSHA256: TeamBytesDigest([]byte(path)), OriginRevisionID: row.ID, CreatedAt: row.CreatedAt}
			if err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&projection).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

func teamVisualProtectionExists(tx *gorm.DB, run model.TeamRun, path string) (bool, error) {
	query := tx.Model(&model.TeamVisualProtectionPath{}).Where("owner_key = ? AND project_id = ?", run.OwnerKey, run.ProjectID)
	if path != "" && path != "." {
		path = strings.ToLower(path)
		ancestors := []string{}
		parts := strings.Split(path, "/")
		for i := range parts {
			ancestors = append(ancestors, TeamBytesDigest([]byte(strings.Join(parts[:i+1], "/"))))
		}
		escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(path)
		query = query.Where("path_sha256 IN ? OR normalized_path LIKE ? ESCAPE '!'", ancestors, escaped+"/%")
	}
	var rows []model.TeamVisualProtectionPath
	err := query.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Limit(1).Find(&rows).Error
	return len(rows) != 0, err
}

func teamVisualProtectionClosed() error {
	return teamProtocolError("team_visual_execution_unavailable", 409, "protected visual execution requires verified project scope and operation-begin support")
}

// A fixed host tool may establish read-only behavior. A role name, a model's
// description or an arbitrary shell's declared write roots do not establish it.
func teamVisualProtectionReadOnly(tool string) bool {
	return tool == "read_file" || tool == teamImageVerificationTool || tool == "inspect_image" || tool == teamVisualPixelTool || tool == teamRuntimeCandidateTool
}

func validateTeamVisualTaskProtectionTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask) error {
	if err := lockTeamVisualProtectionProject(tx, run); err != nil {
		return err
	}
	exists, err := teamVisualProtectionExists(tx, run, "")
	if err != nil || !exists {
		return err
	}
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return teamVisualProtectionInvalid()
	}
	write := false
	for _, tool := range spec.AllowedTools {
		if teamVisualProtectionReadOnly(tool) {
			continue
		}
		if !isTeamContextOutputTool(tool) {
			return teamVisualProtectionClosed()
		}
		write = true
	}
	if !write {
		return nil
	}
	if len(spec.WritePaths) == 0 || len(spec.WritePaths) > 128 {
		return teamVisualProtectionClosed()
	}
	for _, path := range spec.WritePaths {
		if path != "." && !validTeamVisualProtectionPath(path) {
			return teamVisualProtectionClosed()
		}
		exists, err = teamVisualProtectionExists(tx, run, path)
		if err != nil {
			return err
		}
		if exists {
			return teamVisualProtectionClosed()
		}
	}
	return nil
}

// Exact fixed-write request paths are checked in addition to the task roots.
// Old unrelated writes keep their existing contract when no protection exists.
func validateTeamVisualToolProtectionTx(tx *gorm.DB, run model.TeamRun, tool string, raw []byte) error {
	if tool == teamVisualCompositionTool || tool == teamRuntimePageCaptureTool {
		return teamVisualProtectionClosed()
	}
	if !isTeamContextOutputTool(tool) {
		return nil
	}
	exists, err := teamVisualProtectionExists(tx, run, "")
	if err != nil || !exists {
		return err
	}
	var args struct {
		Path string `json:"path"`
	}
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &args) != nil || !validTeamVisualProtectionPath(args.Path) {
		return teamVisualProtectionInvalid()
	}
	exists, err = teamVisualProtectionExists(tx, run, args.Path)
	if err != nil {
		return err
	}
	if exists {
		return teamVisualProtectionClosed()
	}
	return nil
}
