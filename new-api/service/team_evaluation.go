package service

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/types"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type TeamEvaluationWeights struct {
	Quality int `json:"quality"`
	Cost    int `json:"cost"`
	Time    int `json:"time"`
}

// Optional for old plans; never infer a normalization scale from later results.
type TeamEvaluationScoringScale struct {
	Schema            string `json:"schema"`
	CostTargetQuota   int64  `json:"cost_target_quota"`
	RelayTimeTargetMS int64  `json:"relay_time_target_ms,omitempty"`
	WallLimitSeconds  *int64 `json:"wall_limit_seconds,omitempty"`
}

const teamEvaluationLinearWall = "budget-linear-wall/v1"

func (scale TeamEvaluationScoringScale) valid() bool {
	if scale.CostTargetQuota <= 0 {
		return false
	}
	switch scale.Schema {
	case "target-ratio/v1":
		return scale.RelayTimeTargetMS > 0 && scale.WallLimitSeconds == nil
	case teamEvaluationLinearWall:
		return scale.RelayTimeTargetMS == 0 && scale.WallLimitSeconds != nil && *scale.WallLimitSeconds > 0
	}
	return false
}

type TeamEvaluationInput struct {
	RunID              string                      `json:"run_id"`
	IdempotencyKey     string                      `json:"idempotency_key"`
	ProjectDefinition  string                      `json:"project_definition"`
	AcceptanceCriteria []string                    `json:"acceptance_criteria"`
	Models             []string                    `json:"models"`
	Weights            TeamEvaluationWeights       `json:"weights"`
	ScoringScale       *TeamEvaluationScoringScale `json:"scoring_scale,omitempty"`
}

type TeamEvaluationDefinition struct {
	Schema              string                    `json:"schema"`
	Input               TeamEvaluationInput       `json:"input"`
	ProjectID           string                    `json:"project_id"`
	GoalDigest          string                    `json:"goal_digest"`
	Config              model.TeamExecutionConfig `json:"config"`
	ConfigDigest        string                    `json:"config_digest"`
	MaxCostQuota        int64                     `json:"max_cost_quota"`
	MaxModelSteps       int                       `json:"max_model_steps"`
	BudgetPolicyVersion string                    `json:"budget_policy_version"`
	Prices              []dto.TeamUsageSnapshot   `json:"prices"`
	FrozenAt            int64                     `json:"frozen_at"`
}

// The document reference exposes real archive state, never a client assertion.
// A stored plan/result alone cannot be used as a Git-archived acceptance.
type TeamEvaluationView struct {
	ID                string             `json:"id"`
	Digest            string             `json:"sha256"`
	Content           model.TeamDocument `json:"content"`
	DocumentVersionID string             `json:"document_version_id"`
	ArchiveGitCommit  string             `json:"archive_git_commit"`
	ArchiveState      string             `json:"archive_state"`
}

type TeamEvaluationService struct{ DB *gorm.DB }

func validTeamEvaluationText(s string, limit int) bool {
	return strings.TrimSpace(s) != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsRune(s, 0)
}

func (s TeamEvaluationService) view(ctx context.Context, id, projectID, digest string, content model.TeamDocument, documentID string) (*TeamEvaluationView, error) {
	if TeamBytesDigest([]byte(content)) != digest {
		return nil, model.ErrTeamSnapshotInvalid
	}
	var document model.TeamProjectDocumentVersion
	if err := s.DB.WithContext(ctx).Where("id = ? AND project_id = ?", documentID, projectID).First(&document).Error; err != nil {
		return nil, err
	}
	body, err := TeamProjectDocumentBytes(document)
	if err != nil || string(body) != string(content) {
		return nil, model.ErrTeamSnapshotInvalid
	}
	state := "pending_git_archive"
	if document.ArchiveGitCommit != "" {
		state = "archived"
	}
	return &TeamEvaluationView{ID: id, Digest: digest, Content: content, DocumentVersionID: document.ID, ArchiveGitCommit: document.ArchiveGitCommit, ArchiveState: state}, nil
}

func (s TeamEvaluationService) Read(ctx context.Context, userID int, teamID int64, id string) (*TeamEvaluationView, error) {
	var plan model.TeamEvaluationPlan
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", id, userID, teamID).First(&plan).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	return s.view(ctx, plan.ID, plan.ProjectID, plan.Digest, plan.Content, plan.DocumentVersionID)
}

func validateTeamEvaluationInput(userID int, teamID int64, input TeamEvaluationInput) error {
	if scale := input.ScoringScale; scale != nil && !scale.valid() {
		return teamProtocolError("team_evaluation_invalid", 400, "freeze a positive cost target and the time basis required by the scoring schema")
	}
	w := input.Weights
	if userID <= 0 || teamID <= 0 || !validTeamEvaluationText(input.RunID, 64) || !validTeamEvaluationText(input.IdempotencyKey, 128) || !validTeamEvaluationText(input.ProjectDefinition, 32768) || len(input.AcceptanceCriteria) < 1 || len(input.AcceptanceCriteria) > 64 || len(input.Models) < 1 || len(input.Models) > 5 || w.Quality <= 0 || w.Cost <= 0 || w.Time < 0 || w.Quality > 100 || w.Cost > 100 || w.Time > 100 || w.Quality+w.Cost+w.Time != 100 || w.Quality < w.Time || w.Cost < w.Time {
		return teamProtocolError("team_evaluation_invalid", 400, "provide a bounded project, acceptance criteria, candidate models and quality/cost-led weights")
	}
	seen := map[string]bool{}
	for _, v := range input.AcceptanceCriteria {
		if !validTeamEvaluationText(v, 2048) || seen[v] {
			return teamProtocolError("team_evaluation_invalid", 400, "invalid or duplicate acceptance criterion")
		}
		seen[v] = true
	}
	seen = map[string]bool{}
	for _, v := range input.Models {
		if !validTeamEvaluationText(v, 128) || strings.TrimSpace(v) != v || strings.ContainsFunc(v, func(r rune) bool { return r < 32 || r == 127 }) || seen[v] {
			return teamProtocolError("team_evaluation_invalid", 400, "invalid or duplicate model")
		}
		seen[v] = true
	}
	return nil
}

func (s TeamEvaluationService) Freeze(ctx context.Context, userID int, teamID int64, input TeamEvaluationInput, resolve TeamUsagePriceResolver) (*TeamEvaluationView, error) {
	if err := validateTeamEvaluationInput(userID, teamID, input); err != nil {
		return nil, err
	}
	raw, err := common.Marshal(input)
	if err != nil {
		return nil, err
	}
	requestDigest := TeamBytesDigest(raw)
	var existing model.TeamEvaluationPlan
	err = s.DB.WithContext(ctx).Where("user_id = ? AND team_id = ? AND idempotency_key = ?", userID, teamID, input.IdempotencyKey).First(&existing).Error
	if err == nil {
		if existing.RequestDigest != requestDigest {
			return nil, teamProtocolError("team_evaluation_conflict", 409, "evaluation request already has different content")
		}
		return s.Read(ctx, userID, teamID, existing.ID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	var candidate model.TeamRun
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", input.RunID, userID, teamID).First(&candidate).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	// Resolve prices before opening the write transaction: the ordinary resolver
	// reads the DB too, and a one-connection pool must not deadlock itself.
	var config model.TeamExecutionSnapshot
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", candidate.ConfigSnapshotID, userID, teamID).First(&config).Error; err != nil {
		return nil, err
	}
	if config.Digest != candidate.ConfigSnapshotDigest || TeamBytesDigest([]byte(config.ConfigJSON)) != config.Digest {
		return nil, model.ErrTeamSnapshotInvalid
	}
	definition := TeamEvaluationDefinition{Schema: "team-evaluation-plan/v1", Input: input, ProjectID: candidate.ProjectID, GoalDigest: candidate.GoalAnchorDigest, ConfigDigest: config.Digest, MaxCostQuota: candidate.MaxCostQuota, MaxModelSteps: candidate.MaxModelSteps, BudgetPolicyVersion: candidate.BudgetPolicyVersion, FrozenAt: time.Now().Unix(), Prices: []dto.TeamUsageSnapshot{}}
	if err := common.Unmarshal([]byte(config.ConfigJSON), &definition.Config); err != nil {
		return nil, err
	}
	efforts := map[string]bool{}
	for _, role := range definition.Config.Roles {
		efforts[role.ReasoningEffort] = true
	}
	if len(efforts) == 0 || len(efforts) > 16 {
		return nil, model.ErrTeamSnapshotInvalid
	}
	ordered := make([]string, 0, len(efforts))
	for effort := range efforts {
		ordered = append(ordered, effort)
	}
	sort.Strings(ordered)
	if resolve == nil {
		return nil, teamProtocolError("team_evaluation_price_unavailable", 422, "verified candidate prices are required")
	}
	for _, name := range input.Models {
		for _, effort := range ordered {
			price, group, err := resolve(name, "", effort)
			if err != nil || group == "" || !validTeamUsagePrice(price) {
				return nil, teamProtocolError("team_evaluation_price_unavailable", 422, "candidate price cannot be frozen")
			}
			body, err := common.Marshal(price)
			if err != nil {
				return nil, err
			}
			definition.Prices = append(definition.Prices, dto.TeamUsageSnapshot{Schema: "team-usage-price/v1", Model: name, ReasoningEffort: effort, Group: group, Price: body, PriceDigest: TeamBytesDigest(body), QuotaPerUnit: common.QuotaPerUnit, CapturedAt: definition.FrozenAt})
		}
	}
	var plan model.TeamEvaluationPlan
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if err := tx.Where("id = ? AND user_id = ? AND team_id = ?", input.RunID, userID, teamID).First(&run).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		// Keep the established project-before-run write ordering used by document intake.
		var project model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND team_id = ? AND owner_key = ?", run.ProjectID, userID, teamID, run.OwnerKey).First(&project).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ? AND team_id = ? AND project_id = ?", run.ID, userID, teamID, project.ID).First(&run).Error; err != nil {
			return err
		}
		err := tx.Where("user_id = ? AND team_id = ? AND idempotency_key = ?", userID, teamID, input.IdempotencyKey).First(&plan).Error
		if err == nil {
			if plan.RequestDigest != requestDigest {
				return teamProtocolError("team_evaluation_conflict", 409, "evaluation request already has different content")
			}
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var count int64
		if err := tx.Model(&model.TeamEvaluationPlan{}).Where("run_id = ?", run.ID).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return teamProtocolError("team_evaluation_conflict", 409, "run already has a frozen evaluation")
		}
		if run.StartedModelSteps != 0 || run.ReservedQuota != 0 || run.SettledQuota != 0 || run.MaxModelSteps <= 0 || run.MaxCostQuota <= 0 || run.State != "planning" {
			return teamProtocolError("team_evaluation_already_started", 409, "freeze evaluation before execution; existing work will not be replayed")
		}
		for _, entity := range []any{&model.TeamModelStep{}, &model.TeamToolOperation{}} {
			if err := tx.Model(entity).Where("run_id = ?", run.ID).Count(&count).Error; err != nil {
				return err
			}
			if count != 0 {
				return teamProtocolError("team_evaluation_already_started", 409, "execution records already exist")
			}
		}
		if run.ConfigSnapshotDigest != definition.ConfigDigest || run.GoalAnchorDigest != definition.GoalDigest {
			return model.ErrTeamSnapshotInvalid
		}
		if scale := input.ScoringScale; scale != nil && scale.Schema == teamEvaluationLinearWall && scale.CostTargetQuota != run.MaxCostQuota {
			return teamProtocolError("team_evaluation_invalid", 400, "linear scoring requires the frozen run quota ceiling")
		}
		definition.MaxCostQuota, definition.MaxModelSteps, definition.BudgetPolicyVersion = run.MaxCostQuota, run.MaxModelSteps, run.BudgetPolicyVersion
		content, err := common.Marshal(definition)
		if err != nil {
			return err
		}
		text := string(content)
		plan = model.TeamEvaluationPlan{ID: common.GetUUID(), UserID: userID, TeamID: teamID, ProjectID: project.ID, RunID: run.ID, IdempotencyKey: input.IdempotencyKey, RequestDigest: requestDigest, Digest: TeamBytesDigest(content), Content: model.TeamDocument(text), CreatedAt: definition.FrozenAt}
		doc, err := (TeamProjectDocumentService{DB: tx}).ReceiveInline(ctx, userID, project.ID, TeamProjectDocumentInput{LogicalPath: "evaluations/" + plan.ID + "/plan.json", Kind: "evaluation_plan", Content: &text, ContentSHA256: plan.Digest, ContentType: "application/json"})
		if err != nil {
			return err
		}
		plan.DocumentVersionID = doc.ID
		return tx.Create(&plan).Error
	})
	if err != nil {
		return nil, err
	}
	return s.Read(ctx, userID, teamID, plan.ID)
}

// A resolver made from a frozen definition never reads live configuration.
func (definition TeamEvaluationDefinition) resolve(name, _ string, effort string) (types.PriceData, string, error) {
	for _, snapshot := range definition.Prices {
		if snapshot.Model != name || snapshot.ReasoningEffort != effort {
			continue
		}
		var price types.PriceData
		if TeamBytesDigest(snapshot.Price) != snapshot.PriceDigest || snapshot.QuotaPerUnit != common.QuotaPerUnit || common.Unmarshal(snapshot.Price, &price) != nil || !validTeamUsagePrice(price) {
			return price, "", model.ErrTeamSnapshotInvalid
		}
		return price, snapshot.Group, nil
	}
	return types.PriceData{}, "", errors.New("no frozen price for this model and reasoning effort")
}
