package service

import (
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// References never authorize filesystem access: every byte comes from the
// exact accepted receipt. Original/current references are resolved separately.
type teamPatrolContextSource struct {
	receiptBytes       int                             // Construction-only budget evidence, never a frozen field.
	ReceiptID          string                          `json:"receipt_id"`
	Digest             string                          `json:"receipt_digest"`
	CurrentGoal        string                          `json:"current_goal"`
	Objectives         dto.TeamObjectiveContext        `json:"objectives"`
	ObjectiveState     string                          `json:"objective_state"`
	Documents          []teamPatrolDocument            `json:"documents"`
	Constraints        []dto.TeamContextFile           `json:"constraints"`
	UserInput          string                          `json:"user_input_json"`
	RegressionLedger   *teamRegressionLedgerProjection `json:"regression_ledger,omitempty"`
	ProjectMemoryIndex *teamProjectMemoryIndex         `json:"project_memory_index,omitempty"`
}

type teamPatrolDocument struct {
	Kind string              `json:"kind"`
	File dto.TeamContextFile `json:"file"`
}

type teamPatrolCompleteInput struct {
	RoleContextPolicy            string                                 `json:"role_context_policy,omitempty"`
	RoleContextStatus            string                                 `json:"role_context_status,omitempty"`
	RoleContexts                 []teamProjectRoleContext               `json:"role_contexts,omitempty"`
	LoopReview                   *teamLoopPatrolInput                   `json:"loop_review,omitempty"`
	TaskResultReviewPolicy       string                                 `json:"task_result_review_policy,omitempty"`
	TaskResultReviews            []teamTaskResultReviewInput            `json:"task_result_reviews,omitempty"`
	TaskResultDispositions       []teamTaskResultReviewDispositionInput `json:"task_result_dispositions,omitempty"`
	Schema                       string                                 `json:"schema"`
	ReportID                     string                                 `json:"report_id"`
	RunID                        string                                 `json:"run_id"`
	ProjectID                    string                                 `json:"project_id"`
	SessionID                    string                                 `json:"session_id"`
	RunVersion                   int64                                  `json:"run_version"`
	WorkerEpoch                  int64                                  `json:"worker_epoch"`
	WorkspaceEpoch               string                                 `json:"workspace_epoch"`
	ConfigSnapshotID             int64                                  `json:"config_snapshot_id"`
	ConfigSnapshotDigest         string                                 `json:"config_snapshot_digest"`
	Original                     teamPatrolContextSource                `json:"original"`
	Current                      teamPatrolContextSource                `json:"current"`
	WindowStart                  int64                                  `json:"window_start"`
	WindowEnd                    int64                                  `json:"window_end"`
	AuditJSON                    string                                 `json:"audit_json"`
	Tasks                        []model.TeamTask                       `json:"tasks"`
	Events                       []model.TeamRunEvent                   `json:"events"`
	Requirements                 []dto.TeamPatrolRequirement            `json:"requirements,omitempty"`
	RequirementsDigest           string                                 `json:"requirements_digest,omitempty"`
	RequirementEvidence          []teamPatrolRequirementEvidence        `json:"requirement_evidence,omitempty"`
	CoverageDigest               string                                 `json:"coverage_digest,omitempty"`
	CoverageCount                int                                    `json:"coverage_count,omitempty"`
	ReusedCoverageCount          int                                    `json:"reused_coverage_count,omitempty"`
	ProgressSnapshot             *teamPatrolProgressSnapshot            `json:"progress_snapshot,omitempty"`
	RegressionReviewPolicy       string                                 `json:"regression_review_policy,omitempty"`
	ProjectMemoryPolicy          string                                 `json:"project_memory_policy,omitempty"`
	ProjectMemoryRetentionPolicy string                                 `json:"project_memory_retention_policy,omitempty"`
}

func readTeamPatrolContextSource(tx *gorm.DB, run model.TeamRun, turn model.TeamRunTurn, receiptID string, current bool) (teamPatrolContextSource, []string, error) {
	var source teamPatrolContextSource
	var receipt model.TeamContextReceipt
	err := tx.Where("id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", receiptID, run.OwnerKey, run.ProjectID, run.SessionID).First(&receipt).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return source, []string{"accepted_receipt_missing"}, nil
	}
	if err != nil {
		return source, nil, err
	}
	var envelope dto.TeamContextEnvelope
	if verifyTeamContextMirror(receipt) != nil || common.DecodeJsonStrict([]byte(receipt.EnvelopeJSON), &envelope) != nil || receipt.UserID != run.UserID || receipt.AnswerUserID != run.AnswerUserID || receipt.TeamID != run.TeamID || envelope.WorkspaceID != run.WorkspaceID || envelope.ClientInstanceID != run.ClientInstanceID || current && receipt.WorkspaceEpoch != run.WorkspaceEpoch {
		return source, []string{"accepted_receipt_invalid"}, nil
	}
	if current {
		anchor, e := teamGoalAnchorDigest(envelope)
		if e != nil || anchor != run.GoalAnchorDigest {
			return source, []string{"current_goal_anchor_changed"}, nil
		}
	}
	source = teamPatrolContextSource{ReceiptID: receipt.ID, Digest: receipt.Digest, CurrentGoal: envelope.CurrentGoal, Objectives: envelope.Objectives, ObjectiveState: "versioned", UserInput: string(turn.InputJSON), Documents: []teamPatrolDocument{}, Constraints: envelope.Constraints}
	source.receiptBytes = len(receipt.EnvelopeJSON)
	source.RegressionLedger = projectTeamRegressionLedger(envelope)
	source.ProjectMemoryIndex = projectTeamProjectMemory(receipt, envelope)
	gaps := []string{}
	objectiveErr := validateTeamObjectiveContext(envelope.Objectives)
	legacyOriginal := !current && envelope.Objectives.SchemaVersion == 0 && objectiveErr == nil
	if legacyOriginal {
		source.ObjectiveState = "legacy_unstructured"
	}
	if strings.TrimSpace(envelope.CurrentGoal) == "" || len(turn.InputJSON) == 0 || common.ValidateJSONNoDuplicateObjectKeys([]byte(turn.InputJSON)) != nil || objectiveErr != nil || !legacyOriginal && envelope.Objectives.SchemaVersion != 1 {
		gaps = append(gaps, "versioned_long_mid_short_objectives_required")
	}
	groups := []struct {
		kind     string
		refs     []string
		required bool
	}{
		{"objectives", envelope.Objectives.DocumentRefs, false},
		{"business_design", envelope.Objectives.BusinessDesignRefs, current},
		{"technical_design", envelope.Objectives.TechnicalDesignRefs, current},
	}
	files := map[string][]dto.TeamContextFile{}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		files[file.Path] = append(files[file.Path], file)
	}
	for _, group := range groups {
		if group.required && len(group.refs) == 0 {
			gaps = append(gaps, group.kind+":reference_required")
		}
		seen := map[string]bool{}
		for _, ref := range group.refs {
			if !validTeamIdentifier(ref) || seen[ref] {
				gaps = append(gaps, group.kind+":invalid_reference")
				continue
			}
			seen[ref] = true
			matches := files[ref]
			if len(matches) != 1 {
				gaps = append(gaps, group.kind+":"+ref+":missing_or_ambiguous")
				continue
			}
			file := matches[0]
			if file.State != "loaded" || !utf8.ValidString(file.Body) || strings.TrimSpace(file.Body) == "" || file.Digest != TeamBytesDigest([]byte(file.Body)) {
				gaps = append(gaps, group.kind+":"+ref+":body_or_digest_invalid")
				continue
			}
			source.Documents = append(source.Documents, teamPatrolDocument{Kind: group.kind, File: file})
		}
	}
	for _, file := range envelope.Constraints {
		if file.State != "loaded" || !utf8.ValidString(file.Body) || file.Digest != TeamBytesDigest([]byte(file.Body)) {
			gaps = append(gaps, "constraint:"+file.Path+":body_required")
		}
	}
	return source, gaps, nil
}

func buildTeamPatrolCompleteInput(tx *gorm.DB, run model.TeamRun, report *model.TeamGoalPatrolReport) ([]byte, []string, error) {
	var originalTurn, currentTurn model.TeamRunTurn
	scope := tx.Where("run_id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", run.ID, run.OwnerKey, run.ProjectID, run.SessionID)
	err := scope.Where("amendment = ?", false).Order("created_at, id").First(&originalTurn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, []string{"original_user_turn_missing"}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	err = tx.Where("id = ? AND run_id = ? AND owner_key = ? AND project_id = ? AND session_id = ?", run.LatestTurnID, run.ID, run.OwnerKey, run.ProjectID, run.SessionID).First(&currentTurn).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, []string{"current_user_turn_missing"}, nil
	}
	if err != nil {
		return nil, nil, err
	}
	input := teamPatrolCompleteInput{Schema: "team-goal-patrol-input/v1", ReportID: report.ID, RunID: run.ID, ProjectID: run.ProjectID, SessionID: run.SessionID, RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, WorkspaceEpoch: run.WorkspaceEpoch, ConfigSnapshotID: run.ConfigSnapshotID, ConfigSnapshotDigest: run.ConfigSnapshotDigest, WindowStart: report.WindowStart, WindowEnd: report.WindowEnd, AuditJSON: string(report.ObjectiveAuditJSON)}
	gaps := []string{}
	var missing []string
	input.Schema = teamPatrolInputV2
	input.ProjectMemoryRetentionPolicy = teamProjectMemoryRetentionPolicy
	input.RegressionReviewPolicy = teamRegressionReviewPolicyVersion
	input.Original, missing, err = readTeamPatrolContextSource(tx, run, originalTurn, originalTurn.InputSnapshotID, false)
	if err != nil {
		return nil, nil, err
	}
	for _, item := range missing {
		gaps = append(gaps, "original:"+item)
	}
	input.Current, missing, err = readTeamPatrolContextSource(tx, run, currentTurn, run.InputSnapshotID, true)
	if err != nil {
		return nil, nil, err
	}
	for _, item := range missing {
		gaps = append(gaps, "current:"+item)
	}
	if input.Original.ProjectMemoryIndex != nil || input.Current.ProjectMemoryIndex != nil {
		input.ProjectMemoryPolicy = teamProjectMemoryIndexPolicy
	}
	if len(gaps) != 0 {
		return nil, gaps, nil
	}
	var census []teamPatrolCoverageEntry
	input.Requirements, input.RequirementEvidence, census, missing, err = collectTeamPatrolRequirements(tx, run, *report)
	if err != nil || len(missing) != 0 {
		return nil, missing, err
	}
	input.RequirementsDigest = teamPatrolRequirementsDigest(input.Requirements)
	censusBody, err := common.Marshal(census)
	if err != nil {
		return nil, nil, err
	}
	if len(censusBody) > dto.TeamContextByteBudget {
		return nil, []string{"complete_patrol_coverage_exceeds_byte_budget"}, nil
	}
	input.CoverageDigest, input.CoverageCount, input.ReusedCoverageCount = TeamBytesDigest(censusBody), len(census), len(census)-len(input.Requirements)
	if err = tx.Where("run_id = ? AND plan_version = ? AND (purpose IS NULL OR purpose <> ?)", run.ID, run.Version, teamGoalPatrolTask).Order("created_at, task_key, id").Find(&input.Tasks).Error; err != nil {
		return nil, nil, err
	}
	if err = tx.Where("run_id = ? AND created_at >= ? AND created_at < ?", run.ID, report.WindowStart, report.WindowEnd).Order("sequence, id").Find(&input.Events).Error; err != nil {
		return nil, nil, err
	}
	// Only newly built inputs observe progress. Existing reports and attempts
	// retain their original bytes even if this diagnostic gate changes later.
	if common.GetEnvOrDefaultBool("TEAM_WAIT_SUPERVISOR_ENABLED", false) {
		input.ProgressSnapshot, err = readTeamPatrolProgress(tx, run, report.WindowStart, report.WindowEnd, time.Now().Unix())
		if errors.Is(err, errTeamPatrolProgressUnavailable) {
			return nil, []string{"progress_snapshot_unavailable:assistant_inspects_original_scoped_evidence"}, nil
		}
		if err != nil {
			return nil, nil, err
		}
	}
	if err = freezeTeamTaskResultReviews(tx, run, &input); err != nil {
		return nil, nil, err
	}
	if err = freezeTeamLoopPatrol(tx, run, &input); err != nil {
		return nil, nil, err
	}
	freezeTeamProjectRoleContexts(tx, run, &input)
	body, err := marshalTeamProjectMemoryPatrolInput(&input)
	if err != nil {
		return nil, nil, err
	}
	if len(body) > dto.TeamContextByteBudget {
		return nil, []string{"complete_patrol_input_exceeds_byte_budget"}, nil
	}
	report.ExpertCoverageJSON, report.ExpertCoverageDigest = model.TeamDocument(censusBody), input.CoverageDigest
	return body, nil, nil
}
