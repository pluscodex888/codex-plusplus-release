package service

import (
	"reflect"
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamVisualExecutionDescriptor(digest string) *dto.TeamVisualExecution {
	if digest == "" {
		return nil
	}
	return &dto.TeamVisualExecution{Schema: dto.TeamVisualOperationBeginSchema, BindingDigest: digest, BeginRequired: true}
}

func teamVisualBeginTools(raw []byte) map[string]bool {
	var caps struct {
		Begin map[string]any `json:"visual_operation_begin"`
	}
	if common.Unmarshal(raw, &caps) != nil || len(caps.Begin) != 2 || caps.Begin["schema"] != dto.TeamVisualOperationBeginSchema {
		return nil
	}
	list, ok := caps.Begin["tools"].([]any)
	if !ok || len(list) < 1 || len(list) > 4 {
		return nil
	}
	out := map[string]bool{}
	for _, item := range list {
		name, ok := item.(string)
		if !ok || !isTeamVisualControlledWrite(name) || out[name] {
			return nil
		}
		out[name] = true
	}
	return out
}

func teamVisualExecutionEnvelope(tx *gorm.DB, run model.TeamRun, receiptID string) (*dto.TeamContextEnvelope, error) {
	var receipt model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ? AND project_id = ? AND binding_id = ?", receiptID, run.OwnerKey, run.ProjectID, run.BindingID).First(&receipt).Error; err != nil {
		return nil, err
	}
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || envelope.ClientInstanceID != run.ClientInstanceID || envelope.WorkspaceID != run.WorkspaceID || envelope.WorkspaceEpoch != run.WorkspaceEpoch || envelope.SessionID != run.SessionID || envelope.ProjectID != run.ProjectID || envelope.TeamID != strconv.FormatInt(run.TeamID, 10) {
		return nil, teamVisualProtectionInvalid()
	}
	return &envelope, nil
}

func teamVisualExecutionFile(envelope dto.TeamContextEnvelope, ref dto.TeamVisualDesignDocumentRef) (*dto.TeamContextFile, error) {
	path := strings.TrimPrefix(ref.Ref, "file:")
	var found *dto.TeamContextFile
	for _, group := range [][]dto.TeamContextFile{envelope.FileContext, envelope.Constraints} {
		for _, file := range group {
			if !strings.EqualFold(file.Path, path) {
				continue
			}
			if found != nil || file.Path != path || file.State != "loaded" || file.Digest != ref.SHA256 || TeamBytesDigest([]byte(file.Body)) != ref.SHA256 {
				return nil, teamVisualProtectionInvalid()
			}
			copy := file
			found = &copy
		}
	}
	if found == nil {
		return nil, teamVisualProtectionInvalid()
	}
	return found, nil
}

func teamVisualPathCovers(root, path string) bool {
	root, path = strings.ToLower(root), strings.ToLower(path)
	return root == "." || root == path || strings.HasPrefix(path, root+"/")
}

// Only intersecting project restrictions are fetched. Old revision histories
// are not scanned; the bound is a request budget, not a project lifetime cap.
func teamVisualIntersectingPaths(tx *gorm.DB, run model.TeamRun, roots []string) ([]model.TeamVisualProtectionPath, error) {
	seen := map[string]bool{}
	out := []model.TeamVisualProtectionPath{}
	for _, root := range roots {
		q := tx.Model(&model.TeamVisualProtectionPath{}).Where("owner_key = ? AND project_id = ?", run.OwnerKey, run.ProjectID)
		if root != "." {
			lower := strings.ToLower(root)
			parts := strings.Split(lower, "/")
			ancestors := []string{}
			for i := range parts {
				ancestors = append(ancestors, TeamBytesDigest([]byte(strings.Join(parts[:i+1], "/"))))
			}
			escaped := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(lower)
			q = q.Where("path_sha256 IN ? OR normalized_path LIKE ? ESCAPE '!'", ancestors, escaped+"/%")
		}
		var rows []model.TeamVisualProtectionPath
		if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Order("id").Limit(1025).Find(&rows).Error; err != nil {
			return nil, err
		}
		if len(rows) > 1024 {
			return nil, teamProtocolError("team_visual_scope_query_budget", 422, "narrow the task write scope before requesting visual execution")
		}
		for _, row := range rows {
			if !seen[row.ID] {
				seen[row.ID] = true
				out = append(out, row)
			}
		}
		if len(out) > 1024 {
			return nil, teamProtocolError("team_visual_scope_query_budget", 422, "narrow the task write scope before requesting visual execution")
		}
	}
	return out, nil
}

type teamResolvedVisualState struct {
	Binding    model.TeamVisualGrantBinding
	BaselineID string
	Paths      []string
}

// Under run/task/project locks, resolve proposals against current decisions and
// actually acknowledged complete v2 specifications. Identity changes alone do
// not replace historical source scope or establish permission.
func resolveTeamVisualBindingsTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, spec dto.TeamPlannedTask) ([]model.TeamVisualGrantBinding, error) {
	if err := lockTeamVisualProtectionProject(tx, run); err != nil {
		return nil, err
	}
	if err := validateTeamVisualExecutionRefs(spec.VisualDesignRefs, model.TeamTemplateHeavy); err != nil {
		return nil, err
	}
	if err := validateTeamVisualProtectionTemplate(tx, run); err != nil {
		return nil, err
	}
	var currentBinding model.TeamWorkspaceBinding
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ?", run.BindingID, run.OwnerKey, run.ProjectID).First(&currentBinding).Error; err != nil {
		return nil, err
	}
	if currentBinding.ClientInstanceID != run.ClientInstanceID || currentBinding.WorkspaceID != run.WorkspaceID || currentBinding.WorkspaceEpoch != run.WorkspaceEpoch || currentBinding.SessionID != run.SessionID || currentBinding.LatestReceiptID != run.InputSnapshotID {
		return nil, teamVisualProtectionClosed()
	}
	current, err := teamVisualExecutionEnvelope(tx, run, run.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	anchor, err := teamGoalAnchorDigest(*current)
	if err != nil || anchor != run.GoalAnchorDigest {
		return nil, teamVisualProtectionClosed()
	}
	bundle, _, err := readTeamBundle(tx, run, task)
	if err != nil {
		return nil, err
	}
	frozen, err := teamVisualExecutionEnvelope(tx, run, bundle.InputSnapshotID)
	if err != nil {
		return nil, err
	}
	for _, envelope := range []*dto.TeamContextEnvelope{current, frozen} {
		tools := teamVisualBeginTools(envelope.ToolsCapabilities)
		if len(tools) == 0 {
			return nil, teamVisualProtectionClosed()
		}
		for _, tool := range spec.AllowedTools {
			if !teamVisualProtectionReadOnly(tool) && !tools[tool] {
				return nil, teamVisualProtectionClosed()
			}
		}
	}
	if len(spec.WritePaths) > 128 {
		return nil, teamVisualProtectionClosed()
	}
	for _, path := range spec.WritePaths {
		if path != "." && !validTeamVisualProtectionPath(path) {
			return nil, teamVisualProtectionClosed()
		}
	}
	intersections, err := teamVisualIntersectingPaths(tx, run, spec.WritePaths)
	if err != nil {
		return nil, err
	}
	resolved := []teamResolvedVisualState{}
	scopeIDs := map[string]bool{}
	for _, ref := range spec.VisualDesignRefs {
		var source model.TeamRun
		if err = tx.Where("id = ? AND owner_key = ? AND project_id = ?", ref.SourceRunID, run.OwnerKey, run.ProjectID).First(&source).Error; err != nil {
			return nil, err
		}
		var candidate model.TeamVisualDesignCandidate
		if err = tx.Where("id = ? AND run_id = ? AND owner_key = ? AND project_id = ?", ref.CandidateID, source.ID, run.OwnerKey, run.ProjectID).First(&candidate).Error; err != nil {
			return nil, err
		}
		view, e := teamVisualCandidateView(candidate, source)
		if e != nil {
			return nil, e
		}
		var manifest dto.TeamVisualDesignManifest
		if common.Unmarshal([]byte(view.ManifestRaw), &manifest) != nil {
			return nil, teamVisualProtectionInvalid()
		}
		if manifest.GoalAnchorDigest != run.GoalAnchorDigest {
			return nil, teamProtocolError("team_visual_goal_relevance_required", 409, "related visual goal inputs require renewed evidence before execution")
		}
		var scope model.TeamVisualDecisionScope
		if err = tx.Where("owner_key = ? AND project_id = ? AND baseline_id = ?", run.OwnerKey, run.ProjectID, manifest.BaselineID).First(&scope).Error; err != nil {
			return nil, err
		}
		scopeIDs[scope.ID] = true
		for _, stateID := range ref.StateIDs {
			var state *dto.TeamVisualDesignState
			for i := range manifest.States {
				if manifest.States[i].StateID == stateID {
					state = &manifest.States[i]
				}
			}
			if state == nil {
				return nil, teamVisualProtectionInvalid()
			}
			var revision model.TeamVisualProtectionRevision
			if err = tx.Where("owner_key = ? AND project_id = ? AND baseline_id = ? AND revision = ? AND spec_path = ? AND spec_sha256 = ?", run.OwnerKey, run.ProjectID, manifest.BaselineID, manifest.Revision, strings.TrimPrefix(state.LayerSpecification.Ref, "file:"), state.LayerSpecification.SHA256).First(&revision).Error; err != nil {
				return nil, teamVisualProtectionClosed()
			}
			var acknowledged model.TeamHandoffCandidate
			if err = tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ? AND committed_receipt_id = ?", revision.SourceCandidateID, revision.SourceRunID, revision.SourceTaskID, "accepted", revision.CommittedReceiptID).First(&acknowledged).Error; err != nil {
				return nil, teamVisualProtectionInvalid()
			}
			var acknowledgedScope dto.TeamVisualProtectionScope
			if common.Unmarshal([]byte(revision.ScopeJSON), &acknowledgedScope) != nil {
				return nil, teamVisualProtectionInvalid()
			}
			actualDigest, e := TeamJSONDigest([]byte(revision.ScopeJSON))
			if e != nil || actualDigest != revision.ScopeDigest || acknowledgedScope.BaselineID != manifest.BaselineID || acknowledgedScope.Revision != manifest.Revision {
				return nil, teamVisualProtectionInvalid()
			}
			var selected *dto.TeamVisualProtectionState
			for i := range acknowledgedScope.States {
				if acknowledgedScope.States[i].StateID == stateID {
					selected = &acknowledgedScope.States[i]
				}
			}
			if selected == nil || selected.PageID != state.PageID {
				return nil, teamVisualProtectionInvalid()
			}
			reqs := []string{}
			for _, document := range selected.RequirementDocuments {
				reqs = append(reqs, document.RequirementID)
			}
			stateReqs := append([]string{}, state.RequirementIDs...)
			sort.Strings(stateReqs)
			if !reflect.DeepEqual(reqs, stateReqs) {
				return nil, teamVisualProtectionInvalid()
			}
			for _, envelope := range []*dto.TeamContextEnvelope{current, frozen} {
				for _, document := range []dto.TeamVisualDesignDocumentRef{state.Environment.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
					file, e := teamVisualExecutionFile(*envelope, document)
					if e != nil {
						return nil, e
					}
					if document == state.LayerSpecification {
						parsed, e := parseTeamImageVerificationSpec([]byte(file.Body))
						if e != nil || parsed.VisualScope == nil || !reflect.DeepEqual(*parsed.VisualScope, acknowledgedScope) {
							return nil, teamVisualProtectionInvalid()
						}
					}
				}
				if e := validateTeamVisualRequirementBodies(dto.TeamVisualProtectionScope{States: []dto.TeamVisualProtectionState{*selected}}, *envelope); e != nil {
					return nil, e
				}
			}
			stateDigest, e := teamVisualStateInputsDigest(manifest, *state)
			if e != nil {
				return nil, e
			}
			requirementsRaw, e := common.Marshal(selected)
			if e != nil {
				return nil, e
			}
			requirementsDigest, e := TeamJSONDigest(requirementsRaw)
			if e != nil {
				return nil, e
			}
			resolved = append(resolved, teamResolvedVisualState{Binding: model.TeamVisualGrantBinding{ScopeID: scope.ID, StateID: stateID, RunID: run.ID, TaskID: task.ID, CandidateID: candidate.ID, ManifestDigest: candidate.Digest, StateInputsDigest: stateDigest, ProtectionRevisionID: revision.ID, SpecSHA256: revision.SpecSHA256, RequirementsDigest: requirementsDigest}, BaselineID: manifest.BaselineID, Paths: selected.ImplementationPaths})
		}
	}
	// A stable lock order matches decision scope->state transactions and does
	// not hold a decision scope while acquiring another run's lock.
	ordered := make([]string, 0, len(scopeIDs))
	for id := range scopeIDs {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	for _, id := range ordered {
		var scope model.TeamVisualDecisionScope
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ? AND project_id = ?", id, run.OwnerKey, run.ProjectID).First(&scope).Error; err != nil {
			return nil, err
		}
	}
	sort.Slice(resolved, func(i, j int) bool {
		a, b := resolved[i].Binding, resolved[j].Binding
		if a.ScopeID != b.ScopeID {
			return a.ScopeID < b.ScopeID
		}
		return a.StateID < b.StateID
	})
	for i := range resolved {
		binding := &resolved[i].Binding
		if i > 0 && resolved[i-1].Binding.ScopeID == binding.ScopeID && resolved[i-1].Binding.StateID == binding.StateID {
			return nil, teamVisualProtectionInvalid()
		}
		var authority model.TeamVisualStateAuthorization
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope_id = ? AND state_id = ?", binding.ScopeID, binding.StateID).First(&authority).Error; err != nil {
			return nil, teamVisualProtectionClosed()
		}
		if authority.State != "approved" || authority.CandidateID != binding.CandidateID || authority.ManifestDigest != binding.ManifestDigest || authority.StateInputsDigest != binding.StateInputsDigest {
			return nil, teamVisualProtectionClosed()
		}
		binding.DecisionID, binding.DecisionVersion = authority.DecisionID, authority.DecisionVersion
	}
	for _, path := range intersections {
		for _, root := range spec.WritePaths {
			if !teamVisualPathCovers(root, path.NormalizedPath) && !teamVisualPathCovers(path.NormalizedPath, root) {
				continue
			}
			required := path.NormalizedPath
			if teamVisualPathCovers(path.NormalizedPath, root) {
				required = root
			}
			covered := false
			for _, state := range resolved {
				if state.BaselineID == path.BaselineID && state.Binding.StateID == path.StateID {
					for _, allowed := range state.Paths {
						covered = covered || teamVisualPathCovers(allowed, required)
					}
				}
			}
			if !covered {
				return nil, teamVisualProtectionClosed()
			}
		}
	}
	bindings := make([]model.TeamVisualGrantBinding, len(resolved))
	for i := range resolved {
		bindings[i] = resolved[i].Binding
	}
	body, err := common.Marshal(bindings)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(body)
	if err != nil {
		return nil, err
	}
	for i := range bindings {
		bindings[i].BindingDigest = digest
	}
	return bindings, nil
}

func authorizeTeamVisualTaskTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grantID string) ([]model.TeamVisualGrantBinding, error) {
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return nil, teamVisualProtectionInvalid()
	}
	if len(spec.VisualDesignRefs) == 0 {
		if teamStringContains(spec.AllowedTools, teamVisualCompositionTool) || teamStringContains(spec.AllowedTools, teamRuntimePageCaptureTool) {
			return nil, teamVisualProtectionClosed()
		}
		return nil, validateTeamVisualTaskProtectionTx(tx, run, task)
	}
	bindings, err := resolveTeamVisualBindingsTx(tx, run, task, spec)
	if err != nil {
		return nil, err
	}
	if grantID == "" {
		return bindings, nil
	}
	var stored []model.TeamVisualGrantBinding
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("grant_id = ?", grantID).Order("scope_id,state_id").Limit(33).Find(&stored).Error; err != nil {
		return nil, err
	}
	for i := range bindings {
		bindings[i].GrantID = grantID
	}
	if !reflect.DeepEqual(stored, bindings) {
		return nil, teamVisualProtectionClosed()
	}
	return bindings, nil
}

func validateTeamVisualToolAuthorizationTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grant model.TeamGrant, tool string, raw []byte) error {
	if grant.VisualBindingDigest == "" {
		return validateTeamVisualToolProtectionTx(tx, run, tool, raw)
	}
	if teamVisualProtectionReadOnly(tool) {
		return nil
	}
	if tool == teamRuntimePageCaptureTool {
		bundle, _, err := readTeamBundle(tx, run, task)
		if err != nil {
			return err
		}
		_, binding, err := selectTeamRuntimePageCaptureBinding(*bundle, raw)
		if err != nil {
			return err
		}
		return validateTeamRuntimePageCaptureGrant(tx, run, task, grant, *binding)
	}
	if tool == teamVisualCompositionTool {
		bundle, _, err := readTeamBundle(tx, run, task)
		if err != nil {
			return err
		}
		_, binding, err := selectTeamVisualCompositionBinding(*bundle, raw)
		if err != nil {
			return err
		}
		return validateTeamVisualCompositionGrant(tx, run, task, grant, *binding)
	}
	if !isTeamContextOutputTool(tool) {
		return teamVisualProtectionClosed()
	}
	var args struct {
		Path string `json:"path"`
	}
	var spec dto.TeamPlannedTask
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &args) != nil || !validTeamVisualProtectionPath(args.Path) || common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return teamVisualProtectionInvalid()
	}
	for _, root := range spec.WritePaths {
		if teamVisualPathCovers(root, args.Path) {
			return nil
		}
	}
	return teamVisualProtectionClosed()
}

func TeamVisualOperationAdmissionFor(operation model.TeamToolOperation) *dto.TeamVisualExecution {
	return teamVisualExecutionDescriptor(operation.VisualBindingDigest)
}

// Tool/model facts remain collectible after withdrawal, but they must not be
// adopted as the current authorized implementation through a late handoff.
func validateTeamVisualTaskResultTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grantID string) error {
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return teamVisualProtectionInvalid()
	}
	if len(spec.VisualDesignRefs) == 0 {
		return nil
	}
	bindings, err := authorizeTeamVisualTaskTx(tx, run, task, grantID)
	if err != nil {
		return err
	}
	var grant model.TeamGrant
	if err = tx.Where("id = ? AND run_id = ? AND task_id = ?", grantID, run.ID, task.ID).First(&grant).Error; err != nil {
		return err
	}
	if len(bindings) == 0 || grant.VisualBindingDigest != bindings[0].BindingDigest {
		return teamVisualProtectionClosed()
	}
	return nil
}
