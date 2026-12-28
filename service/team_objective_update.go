package service

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamObjectivePlannerInstruction = `Maintain the project's long, mid and short term goals in HANDOFF. The first actionable plan is not necessarily the first objective document: the team may be taking over an existing project. Select objectives_update only from the canonical context.objectives baseline, never from context.handoff.revision, the plan number or the current chat turn. Use mode=initialize only when context.objectives.revision is 0 and context.objectives.digest is empty; copy those exact values into base_revision/base_digest and derive the initial goals from the accepted original user request. When context.objectives.revision is greater than 0, an accepted objective document already exists, including on the first plan. Preserve all its goals by default and omit objectives_update when no refinement is needed. If the accepted user request authorizes refinement of the current milestone or next bounded task, use mode=refine with base_revision/base_digest copied exactly from context.objectives.revision/context.objectives.digest. Refine only mid_term/short_term within that authorization; omit long_term or copy its accepted value exactly, never paraphrase it. If a required design-document update needs objectives_update without a user-authorized goal change, use mode=refine with the exact existing goals unchanged; do not initialize or invent new goals. Never replace the original long-term goal from a newer side request, a status question or a model inference. The server generates revision, digest, fixed design references and immutable original-input provenance. objectives_update is optional for compatibility, never a reason to reject intake or bounce an incomplete request. Use objective_origin alongside current_input, not as an instruction overriding the user's current request. The fixed initial design files are business-design.md and technical-design.md. The assistant maintains their actual bodies with existing authorized tools (heavy-team architects supply professional input). Missing design bodies remain not_loaded and assistant-owned gaps; never invent file contents or claim files were written. Tasks drafting a missing file may reference the loaded context, not a fabricated file reference. The server's structural checks cannot prove semantic goal alignment; assess it against the original input and preserve it for expert patrol.`

// This is separate from TeamObjectiveContext so existing clients can consume
// the unchanged objective schema. Original input remains data, not a new user
// instruction. String storage preserves the exact original input JSON bytes.
type teamObjectiveOrigin struct {
	SchemaVersion int    `json:"schema_version"`
	Kind          string `json:"kind"`
	ProjectID     string `json:"project_id"`
	RunID         string `json:"run_id"`
	TurnID        string `json:"turn_id"`
	ReceiptID     string `json:"receipt_id"`
	ReceiptDigest string `json:"receipt_digest"`
	InputJSON     string `json:"input_json"`
	CurrentGoal   string `json:"current_goal"`
	LongTerm      string `json:"long_term"`
}

// Reads only owner-verified stored turns/receipts. A latest amendment must
// never become the alleged original project request.
func readTeamObjectiveOrigin(ctx context.Context, db *gorm.DB, owner TeamOwner, run model.TeamRun, e dto.TeamContextEnvelope) (teamObjectiveOrigin, error) {
	invalid := teamProtocolError("team_objective_origin_invalid", 409, "original objective evidence does not match the project")
	var handoff map[string]json.RawMessage
	if err := common.Unmarshal([]byte(e.Handoff.Content), &handoff); err != nil {
		return teamObjectiveOrigin{}, err
	}
	var origin teamObjectiveOrigin
	if raw, ok := handoff["objective_origin"]; ok {
		if common.DecodeJsonStrict(raw, &origin) != nil || origin.SchemaVersion != 1 || origin.ProjectID != run.ProjectID || (origin.Kind != "initial_team_request" && origin.Kind != "accepted_document") || origin.LongTerm != e.Objectives.LongTerm {
			return origin, invalid
		}
	} else {
		origin = teamObjectiveOrigin{SchemaVersion: 1, Kind: "initial_team_request", ProjectID: run.ProjectID, LongTerm: e.Objectives.LongTerm}
		var first model.TeamRunTurn
		if err := db.WithContext(ctx).Where("run_id = ? AND owner_key = ? AND project_id = ? AND session_id = ? AND amendment = ?", run.ID, run.OwnerKey, run.ProjectID, run.SessionID, false).Order("created_at, id").First(&first).Error; err != nil {
			return origin, err
		}
		origin.RunID, origin.TurnID, origin.ReceiptID = first.RunID, first.ID, first.InputSnapshotID
		origin.InputJSON = string(first.InputJSON)
		if e.Objectives.Revision > 0 {
			// An adopted objective document predates this team's request. Keep
			// that distinction instead of relabeling the latest chat as origin.
			origin.Kind, origin.ReceiptID = "accepted_document", run.InputSnapshotID
		}
	}
	var turn model.TeamRunTurn
	if err := db.WithContext(ctx).Where("id = ? AND run_id = ? AND owner_key = ? AND project_id = ? AND amendment = ?", origin.TurnID, origin.RunID, run.OwnerKey, run.ProjectID, false).First(&turn).Error; err != nil {
		return origin, invalid
	}
	if string(turn.InputJSON) != origin.InputJSON || (origin.Kind == "initial_team_request" && origin.ReceiptID != turn.InputSnapshotID) {
		return origin, invalid
	}
	source, err := (TeamContextService{DB: db}).Read(ctx, owner, origin.ReceiptID)
	if err != nil {
		return origin, err
	}
	if source.ProjectID != run.ProjectID || source.TeamID != run.TeamID {
		return origin, invalid
	}
	var sourceContext dto.TeamContextEnvelope
	if err = common.Unmarshal([]byte(source.EnvelopeJSON), &sourceContext); err != nil {
		return origin, err
	}
	if sourceContext.WorkspaceID != run.WorkspaceID || sourceContext.ClientInstanceID != run.ClientInstanceID || sourceContext.WorkspaceEpoch != run.WorkspaceEpoch {
		return origin, invalid
	}
	if _, existing := handoff["objective_origin"]; existing {
		if origin.ReceiptDigest != source.Digest || origin.CurrentGoal != sourceContext.CurrentGoal || origin.Kind == "accepted_document" && origin.LongTerm != sourceContext.Objectives.LongTerm {
			return origin, invalid
		}
	} else {
		origin.ReceiptDigest, origin.CurrentGoal = source.Digest, sourceContext.CurrentGoal
	}
	return origin, nil
}

func applyTeamObjectiveUpdate(ctx context.Context, db *gorm.DB, owner TeamOwner, run model.TeamRun, e dto.TeamContextEnvelope, plan dto.TeamPlan, handoff map[string]json.RawMessage) error {
	u := plan.ObjectivesUpdate
	if u == nil {
		return nil
	}
	invalid := teamProtocolError("team_objectives_update_invalid", 422, "objective update must refine the accepted main-project baseline")
	if run.WorkstreamKind == "intake" || run.ParentRunID != "" || run.SourceRunID != "" || (plan.Action != "create" && plan.Action != "continue" && plan.Action != "replan") || plan.Intent != nil && (plan.Intent.Kind != "in_scope_continue" && plan.Intent.Kind != "bounded_amendment") {
		return invalid
	}
	if u.BaseRevision != e.Objectives.Revision || u.BaseDigest != e.Objectives.Digest {
		return teamProtocolError("team_objectives_conflict", 409, "objective baseline changed")
	}
	for _, text := range []string{u.MidTerm, u.ShortTerm} {
		if strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
			return invalid
		}
	}
	next := e.Objectives
	switch u.Mode {
	case "initialize":
		if next.Revision != 0 || strings.TrimSpace(u.LongTerm) == "" || !utf8.ValidString(u.LongTerm) {
			return invalid
		}
		next = dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: u.LongTerm}
	case "refine":
		if next.Revision < 1 || next.Revision >= 9007199254740991 || u.LongTerm != "" && u.LongTerm != next.LongTerm {
			return invalid
		}
		next.Revision++
	default:
		return invalid
	}
	origin, err := readTeamObjectiveOrigin(ctx, db, owner, run, e)
	if err != nil {
		return err
	}
	if u.Mode == "initialize" {
		origin.LongTerm = next.LongTerm
	}
	next.MidTerm, next.ShortTerm, next.Digest = u.MidTerm, u.ShortTerm, ""
	if len(next.BusinessDesignRefs) == 0 {
		next.BusinessDesignRefs = []string{"business-design.md"}
	}
	if len(next.TechnicalDesignRefs) == 0 {
		next.TechnicalDesignRefs = []string{"technical-design.md"}
	}
	body, err := common.Marshal(next)
	if err != nil {
		return err
	}
	next.Digest, err = TeamJSONDigest(body)
	if err != nil {
		return err
	}
	if err = validateTeamObjectiveContext(next); err != nil {
		return err
	}
	handoff["objectives"], err = common.Marshal(next)
	if err != nil {
		return err
	}
	handoff["objective_origin"], err = common.Marshal(origin)
	return err
}

// Legacy contexts may have no embedded objective document. Once HANDOFF has
// one, the duplicate envelope projection must agree; an omitted projection is
// reconstructed from the canonical local document, never from current chat.
func alignTeamHandoffObjectives(e *dto.TeamContextEnvelope) error {
	var handoff map[string]json.RawMessage
	if err := common.Unmarshal([]byte(e.Handoff.Content), &handoff); err != nil {
		return err
	}
	raw, exists := handoff["objectives"]
	if !exists {
		return nil
	}
	var objectives dto.TeamObjectiveContext
	if common.DecodeJsonStrict(raw, &objectives) != nil || objectives.Revision == 0 {
		return teamProtocolError("team_objectives_invalid", 400, "handoff objectives are invalid")
	}
	if err := validateTeamObjectiveContext(objectives); err != nil {
		return err
	}
	if e.Objectives.Revision != 0 && e.Objectives.Digest != objectives.Digest {
		return teamProtocolError("team_objectives_conflict", 409, "handoff and context objectives differ")
	}
	e.Objectives = objectives
	return nil
}

func validateTeamObjectivePlanCommit(plan dto.TeamPlan, base, committed dto.TeamContextEnvelope) error {
	// Only Start accepts a new user goal and fences the old plan. Even an
	// explicit objective refinement must retain the goal this plan used.
	if committed.CurrentGoal != base.CurrentGoal {
		return teamProtocolError("team_handoff_conflict", 409, "plan commit changed its accepted goal; submit a new user turn")
	}
	if plan.ObjectivesUpdate == nil {
		if base.Objectives.Digest != committed.Objectives.Digest {
			return teamProtocolError("team_handoff_conflict", 409, "plan did not propose an objective update")
		}
		return nil
	}
	if err := alignTeamHandoffObjectives(&committed); err != nil {
		return err
	}
	if committed.Objectives.Revision != base.Objectives.Revision+1 {
		return teamProtocolError("team_handoff_conflict", 409, "objective commit changed its accepted baseline")
	}
	return nil
}

// Only files actually named in the candidate objective document may refresh
// during its local write/readback. All history, constraints and other files
// retain the old exact semantic comparison in AcceptPlan.
func teamObjectiveCommitFiles(plan dto.TeamPlan, objectives dto.TeamObjectiveContext, e dto.TeamContextEnvelope, requireRefs bool) ([]dto.TeamContextFile, error) {
	if plan.ObjectivesUpdate == nil {
		return e.FileContext, nil
	}
	refs := map[string]bool{}
	for _, ref := range append(append(append([]string{}, objectives.DocumentRefs...), objectives.BusinessDesignRefs...), objectives.TechnicalDesignRefs...) {
		refs[ref] = true
	}
	for _, constraint := range e.Constraints {
		delete(refs, constraint.Path)
	}
	result := make([]dto.TeamContextFile, 0, len(e.FileContext))
	seen := map[string]bool{}
	for _, file := range e.FileContext {
		if !refs[file.Path] {
			result = append(result, file)
			continue
		}
		if requireRefs && (seen[file.Path] || file.Scope != "project") {
			return nil, teamProtocolError("team_handoff_conflict", 409, "objective files must be read from the project workspace")
		}
		seen[file.Path] = true
	}
	if requireRefs {
		for ref := range refs {
			if !seen[ref] {
				return nil, teamProtocolError("team_handoff_conflict", 409, "objective files require an actual loaded or not_loaded readback")
			}
		}
	}
	return result, nil
}

func registerTeamObjectiveDesignGaps(tx *gorm.DB, run model.TeamRun, e dto.TeamContextEnvelope, now int64) error {
	files := map[string]dto.TeamContextFile{}
	for _, file := range append(append([]dto.TeamContextFile{}, e.FileContext...), e.Constraints...) {
		files[file.Path] = file
	}
	for _, path := range append(append([]string{}, e.Objectives.BusinessDesignRefs...), e.Objectives.TechnicalDesignRefs...) {
		if file, ok := files[path]; ok && file.State == "loaded" {
			continue
		}
		gap := TeamRegisteredGap{GapKey: "objective-design:" + teamScopeKey(run.ID, path), Kind: "design_conflict", MissingItem: path, Impact: "expert diagnosis and patrol need the actual design document", Evidence: []string{"context:" + run.InputSnapshotID}, ResolutionOwner: model.TeamRoleAssistant, Coordinator: model.TeamRoleAssistant, NextAction: "assistant drafts or obtains the actual design document using authorized workspace tools", ResumeCondition: "document is read from the local workspace and accepted with its actual digest", State: "open"}
		if err := registerTeamGap(tx, run, model.TeamTask{AcceptanceOwner: model.TeamRoleAssistant}, gap, now); err != nil {
			return err
		}
	}
	return nil
}
