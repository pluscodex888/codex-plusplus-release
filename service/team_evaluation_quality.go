package service

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamEvaluationQualityReviewInput is submitted by an independent reviewer
// after a result has been captured. It never changes the usage observation.
type TeamEvaluationQualityReviewInput struct {
	IdempotencyKey string                    `json:"idempotency_key"`
	ReviewerRole   string                    `json:"reviewer_role"`
	Score          int                       `json:"score"`
	Criteria       []string                  `json:"criteria"`
	EvidenceRefs   []string                  `json:"evidence_refs"`
	Summary        string                    `json:"summary"`
	RoleMatches    []TeamEvaluationRoleMatch `json:"role_matches,omitempty"`
}

type TeamEvaluationRoleMatch struct {
	RoleKey      string   `json:"role_key"`
	Score        int      `json:"score"`
	Reason       string   `json:"reason"`
	EvidenceRefs []string `json:"evidence_refs"`
}

type TeamEvaluationQualityReviewSnapshot struct {
	Schema       string                    `json:"schema"`
	PlanID       string                    `json:"plan_id"`
	ResultID     string                    `json:"result_id"`
	ProjectID    string                    `json:"project_id"`
	ReviewerID   int                       `json:"reviewer_id"`
	ReviewerRole string                    `json:"reviewer_role"`
	Score        int                       `json:"score"`
	Criteria     []string                  `json:"criteria"`
	EvidenceRefs []string                  `json:"evidence_refs"`
	Summary      string                    `json:"summary"`
	SubmittedAt  int64                     `json:"submitted_at"`
	RoleMatches  []TeamEvaluationRoleMatch `json:"role_matches,omitempty"`
}

type TeamEvaluationQualityReviewView struct {
	ID                string             `json:"id"`
	Digest            string             `json:"sha256"`
	Content           model.TeamDocument `json:"content"`
	DocumentVersionID string             `json:"document_version_id"`
	ArchiveGitCommit  string             `json:"archive_git_commit"`
	ArchiveState      string             `json:"archive_state"`
}

func validTeamEvaluationQualityText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= limit && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func validateTeamEvaluationQualityInput(input TeamEvaluationQualityReviewInput) error {
	if len(input.RoleMatches) > 64 {
		return teamProtocolError("team_evaluation_quality_invalid", 400, "too many role assessments")
	}
	roles := map[string]bool{}
	for _, role := range input.RoleMatches {
		if !validTeamEvaluationText(role.RoleKey, 64) || roles[role.RoleKey] || role.Score < 0 || role.Score > 100 || !validTeamEvaluationQualityText(role.Reason, 2048) || len(role.EvidenceRefs) == 0 || len(role.EvidenceRefs) > 64 {
			return teamProtocolError("team_evaluation_quality_invalid", 400, "invalid or duplicate role assessment")
		}
		roles[role.RoleKey] = true
		refs := map[string]bool{}
		for _, ref := range role.EvidenceRefs {
			if !validTeamEvaluationQualityText(ref, 512) || refs[ref] {
				return teamProtocolError("team_evaluation_quality_invalid", 400, "invalid role evidence")
			}
			refs[ref] = true
		}
	}
	if !validTeamEvaluationText(input.IdempotencyKey, 128) || !validTeamEvaluationQualityText(input.ReviewerRole, 64) || input.Score < 0 || input.Score > 100 || len(input.Criteria) < 1 || len(input.Criteria) > 32 || len(input.EvidenceRefs) < 1 || len(input.EvidenceRefs) > 64 || !validTeamEvaluationQualityText(input.Summary, 8192) {
		return teamProtocolError("team_evaluation_quality_invalid", 400, "score, reviewer role, criteria, evidence and summary are required")
	}
	seen := map[string]bool{}
	for _, value := range input.Criteria {
		if !validTeamEvaluationQualityText(value, 1024) || seen[value] {
			return teamProtocolError("team_evaluation_quality_invalid", 400, "invalid or duplicate quality criterion")
		}
		seen[value] = true
	}
	seen = map[string]bool{}
	for _, value := range input.EvidenceRefs {
		if !validTeamEvaluationQualityText(value, 512) || seen[value] {
			return teamProtocolError("team_evaluation_quality_invalid", 400, "invalid or duplicate quality evidence reference")
		}
		seen[value] = true
	}
	return nil
}

func (s TeamEvaluationService) readQualityReview(ctx context.Context, userID int, teamID int64, planID, resultID, reviewID string) (*TeamEvaluationQualityReviewView, error) {
	var review model.TeamEvaluationQualityReview
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ? AND plan_id = ? AND result_id = ?", reviewID, userID, teamID, planID, resultID).First(&review).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	var document model.TeamProjectDocumentVersion
	if err := s.DB.WithContext(ctx).Where("id = ? AND project_id = ?", review.DocumentVersionID, review.ProjectID).First(&document).Error; err != nil {
		return nil, err
	}
	body, err := TeamProjectDocumentBytes(document)
	if err != nil || string(body) != string(review.Content) || TeamBytesDigest(body) != review.Digest {
		return nil, model.ErrTeamSnapshotInvalid
	}
	state := "pending_git_archive"
	if document.ArchiveGitCommit != "" {
		state = "archived"
	}
	return &TeamEvaluationQualityReviewView{ID: review.ID, Digest: review.Digest, Content: review.Content, DocumentVersionID: review.DocumentVersionID, ArchiveGitCommit: document.ArchiveGitCommit, ArchiveState: state}, nil
}

// SubmitQualityReview persists a single idempotent, immutable independent
// review. The reviewer identity is taken from the authenticated user and is
// included in the frozen document so it cannot be replaced by a client claim.
func (s TeamEvaluationService) SubmitQualityReview(ctx context.Context, userID int, teamID int64, planID, resultID string, input TeamEvaluationQualityReviewInput) (*TeamEvaluationQualityReviewView, error) {
	if userID <= 0 || teamID <= 0 || planID == "" || resultID == "" {
		return nil, model.ErrTeamNotFound
	}
	if err := validateTeamEvaluationQualityInput(input); err != nil {
		return nil, err
	}
	raw, err := common.Marshal(input)
	if err != nil {
		return nil, err
	}
	requestDigest := TeamBytesDigest(raw)
	var review model.TeamEvaluationQualityReview
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var plan model.TeamEvaluationPlan
		if err := tx.Where("id = ? AND user_id = ? AND team_id = ?", planID, userID, teamID).First(&plan).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		var result model.TeamEvaluationResult
		if err := tx.Where("id = ? AND plan_id = ?", resultID, plan.ID).First(&result).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return model.ErrTeamNotFound
			}
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND plan_id = ?", resultID, plan.ID).First(&result).Error; err != nil {
			return err
		}
		if err := tx.Where("result_id = ? AND idempotency_key = ?", result.ID, input.IdempotencyKey).First(&review).Error; err == nil {
			if review.RequestDigest != requestDigest {
				return teamProtocolError("team_evaluation_quality_conflict", 409, "quality review idempotency key already has different content")
			}
			return nil
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var definition TeamEvaluationDefinition
		if TeamBytesDigest([]byte(plan.Content)) != plan.Digest || common.Unmarshal([]byte(plan.Content), &definition) != nil || definition.Schema != "team-evaluation-plan/v1" {
			return model.ErrTeamSnapshotInvalid
		}
		knownRoles := map[string]bool{}
		for _, role := range definition.Config.Roles {
			knownRoles[role.RoleKey] = true
		}
		for _, role := range input.RoleMatches {
			if !knownRoles[role.RoleKey] {
				return teamProtocolError("team_evaluation_quality_invalid", 400, "role is not in the frozen configuration")
			}
		}
		now := time.Now().Unix()
		snapshot := TeamEvaluationQualityReviewSnapshot{Schema: "team-evaluation-quality-review/v1", PlanID: plan.ID, ResultID: result.ID, ProjectID: plan.ProjectID, ReviewerID: userID, ReviewerRole: input.ReviewerRole, Score: input.Score, Criteria: append([]string(nil), input.Criteria...), EvidenceRefs: append([]string(nil), input.EvidenceRefs...), Summary: input.Summary, SubmittedAt: now}
		snapshot.RoleMatches = input.RoleMatches
		body, err := common.Marshal(snapshot)
		if err != nil {
			return err
		}
		text := string(body)
		review = model.TeamEvaluationQualityReview{ID: common.GetUUID(), UserID: userID, TeamID: teamID, ProjectID: plan.ProjectID, PlanID: plan.ID, ResultID: result.ID, ReviewerID: userID, ReviewerRole: input.ReviewerRole, IdempotencyKey: input.IdempotencyKey, RequestDigest: requestDigest, Digest: TeamBytesDigest(body), Content: model.TeamDocument(text), CreatedAt: now}
		doc, err := (TeamProjectDocumentService{DB: tx}).ReceiveInline(ctx, userID, plan.ProjectID, TeamProjectDocumentInput{LogicalPath: "evaluations/" + plan.ID + "/results/" + result.ID + "/quality/" + review.ID + ".json", Kind: "evaluation_quality_review", Content: &text, ContentSHA256: review.Digest, ContentType: "application/json"})
		if err != nil {
			return err
		}
		review.DocumentVersionID = doc.ID
		return tx.Create(&review).Error
	})
	if err != nil {
		return nil, err
	}
	return s.readQualityReview(ctx, userID, teamID, planID, resultID, review.ID)
}

func (s TeamEvaluationService) ReadQualityReview(ctx context.Context, userID int, teamID int64, planID, resultID, reviewID string) (*TeamEvaluationQualityReviewView, error) {
	return s.readQualityReview(ctx, userID, teamID, planID, resultID, reviewID)
}
