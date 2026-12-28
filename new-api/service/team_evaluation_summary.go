package service

import (
	"context"
	"math"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

type TeamEvaluationSummaryEvidence struct {
	ID                string `json:"id"`
	SHA256            string `json:"sha256"`
	DocumentVersionID string `json:"document_version_id"`
	ArchiveGitCommit  string `json:"archive_git_commit"`
	ArchiveState      string `json:"archive_state"`
}

type TeamEvaluationSummaryRole struct {
	RoleKey    string                   `json:"role_key"`
	Model      string                   `json:"model"`
	Assessment *TeamEvaluationRoleMatch `json:"assessment"`
}

type TeamEvaluationSummary struct {
	Schema              string                          `json:"schema"`
	PlanID              string                          `json:"plan_id"`
	ResultID            string                          `json:"result_id"`
	ReviewID            string                          `json:"review_id"`
	Weights             TeamEvaluationWeights           `json:"weights"`
	ScoringScale        *TeamEvaluationScoringScale     `json:"scoring_scale"`
	Totals              dto.TeamUsageTotals             `json:"totals"`
	RelayDurationMS     int64                           `json:"relay_duration_ms"`
	KnownDurationSteps  int                             `json:"known_duration_steps"`
	TimeBasis           string                          `json:"time_basis"`
	WallClock           *TeamEvaluationWallClock        `json:"wall_clock,omitempty"`
	WallDurationSeconds *int64                          `json:"wall_duration_seconds,omitempty"`
	QualityScore        *int                            `json:"quality_score"`
	CompositeScore      *float64                        `json:"composite_score"`
	Roles               []TeamEvaluationSummaryRole     `json:"roles"`
	Evidence            []TeamEvaluationSummaryEvidence `json:"evidence"`
	Gaps                []string                        `json:"gaps"`
	State               string                          `json:"state"`
}

// Summary joins immutable documents. It never selects the best review, refreshes
// pricing, starts a run, archives evidence, or promotes an execution to accepted.
func (s TeamEvaluationService) Summary(ctx context.Context, userID int, teamID int64, planID, resultID, reviewID string) (*TeamEvaluationSummary, error) {
	plan, err := s.Read(ctx, userID, teamID, planID)
	if err != nil {
		return nil, err
	}
	result, err := s.ReadResult(ctx, userID, teamID, planID, resultID)
	if err != nil {
		return nil, err
	}
	var definition TeamEvaluationDefinition
	var snapshot TeamEvaluationResultSnapshot
	if common.Unmarshal([]byte(plan.Content), &definition) != nil || common.Unmarshal([]byte(result.Content), &snapshot) != nil || definition.Schema != "team-evaluation-plan/v1" || snapshot.Schema != "team-evaluation-result/v1" || snapshot.PlanID != plan.ID || snapshot.PlanDigest != plan.Digest || snapshot.ProjectID != definition.ProjectID || snapshot.RunID != definition.Input.RunID || validateTeamEvaluationInput(userID, teamID, definition.Input) != nil {
		return nil, model.ErrTeamSnapshotInvalid
	}
	out := &TeamEvaluationSummary{Schema: "team-evaluation-summary/v1", PlanID: planID, ResultID: resultID, ReviewID: reviewID, Weights: definition.Input.Weights, ScoringScale: definition.Input.ScoringScale, Totals: snapshot.Totals, TimeBasis: "sum_of_recorded_local_relay_duration_ms_not_wall_clock", Roles: []TeamEvaluationSummaryRole{}, Evidence: []TeamEvaluationSummaryEvidence{}, Gaps: []string{}, State: "incomplete"}
	views := []*TeamEvaluationView{plan, result}
	var review TeamEvaluationQualityReviewSnapshot
	if reviewID == "" {
		out.Gaps = append(out.Gaps, "quality_review_missing")
	} else {
		v, err := s.ReadQualityReview(ctx, userID, teamID, planID, resultID, reviewID)
		if err != nil {
			return nil, err
		}
		if common.Unmarshal([]byte(v.Content), &review) != nil || review.Schema != "team-evaluation-quality-review/v1" || review.PlanID != planID || review.ResultID != resultID || review.ProjectID != definition.ProjectID || review.ReviewerID != userID || validateTeamEvaluationQualityInput(TeamEvaluationQualityReviewInput{IdempotencyKey: "summary-read", ReviewerRole: review.ReviewerRole, Score: review.Score, Criteria: review.Criteria, EvidenceRefs: review.EvidenceRefs, Summary: review.Summary, RoleMatches: review.RoleMatches}) != nil {
			return nil, model.ErrTeamSnapshotInvalid
		}
		out.QualityScore = &review.Score
		views = append(views, &TeamEvaluationView{ID: v.ID, Digest: v.Digest, DocumentVersionID: v.DocumentVersionID, ArchiveGitCommit: v.ArchiveGitCommit, ArchiveState: v.ArchiveState})
	}
	for _, v := range views {
		out.Evidence = append(out.Evidence, TeamEvaluationSummaryEvidence{ID: v.ID, SHA256: v.Digest, DocumentVersionID: v.DocumentVersionID, ArchiveGitCommit: v.ArchiveGitCommit, ArchiveState: v.ArchiveState})
		if v.ArchiveState != "archived" {
			out.Gaps = append(out.Gaps, "git_archive_pending:"+v.ID)
		}
	}
	assessments := map[string]*TeamEvaluationRoleMatch{}
	for i := range review.RoleMatches {
		assessments[review.RoleMatches[i].RoleKey] = &review.RoleMatches[i]
	}
	for _, role := range definition.Config.Roles {
		assessment := assessments[role.RoleKey]
		out.Roles = append(out.Roles, TeamEvaluationSummaryRole{RoleKey: role.RoleKey, Model: role.EffectiveModel, Assessment: assessment})
		if assessment == nil {
			out.Gaps = append(out.Gaps, "role_assessment_missing:"+role.RoleKey)
		}
		delete(assessments, role.RoleKey)
	}
	if len(assessments) != 0 {
		return nil, model.ErrTeamSnapshotInvalid
	}
	calculable := out.QualityScore != nil && out.ScoringScale != nil
	if out.ScoringScale == nil {
		out.Gaps = append(out.Gaps, "scoring_scale_not_frozen")
	}
	if snapshot.RunState != "completed" {
		out.Gaps = append(out.Gaps, "run_not_completed")
		calculable = false
	}
	if snapshot.BudgetChanged || snapshot.BudgetExceeded {
		out.Gaps = append(out.Gaps, "budget_changed_or_exceeded")
		calculable = false
	}
	if snapshot.Totals.Steps != len(snapshot.Steps) || snapshot.Totals.RecordedQuota < 0 || snapshot.RunSettledQuota != snapshot.Totals.RecordedQuota || snapshot.Totals.UnsettledSteps != 0 || snapshot.Totals.HistoricalUnknownSteps != 0 || snapshot.Totals.UnknownAttemptSteps != 0 || snapshot.Totals.ReservedQuota != 0 {
		out.Gaps = append(out.Gaps, "ledger_not_reconciled")
		calculable = false
	}
	for _, step := range snapshot.Steps {
		if step.RelayDurationMS == nil {
			continue
		}
		if *step.RelayDurationMS < 0 || out.RelayDurationMS > math.MaxInt64-*step.RelayDurationMS {
			return nil, model.ErrTeamSnapshotInvalid
		}
		out.RelayDurationMS += *step.RelayDurationMS
		out.KnownDurationSteps++
	}
	linear := out.ScoringScale != nil && out.ScoringScale.Schema == teamEvaluationLinearWall
	if linear {
		out.TimeBasis = "run_created_to_project_completed_unix_seconds"
		out.WallClock = snapshot.WallClock
		clock := snapshot.WallClock
		if out.ScoringScale.CostTargetQuota != definition.MaxCostQuota {
			return nil, model.ErrTeamSnapshotInvalid
		}
		if clock == nil || clock.StartedAt <= 0 || clock.CompletionSequence <= 0 ||
			clock.CompletedAt < clock.StartedAt || clock.CompletedAt < definition.FrozenAt ||
			clock.CompletedAt > snapshot.CapturedAt {
			out.Gaps = append(out.Gaps, "project_wall_clock_incomplete")
			calculable = false
		} else {
			elapsed := clock.CompletedAt - clock.StartedAt
			out.WallDurationSeconds = &elapsed
			if clock.StartedModelSteps != len(snapshot.Steps) || len(snapshot.Steps) == 0 {
				out.Gaps = append(out.Gaps, "model_step_count_mismatch")
				calculable = false
			}
		}
	} else if len(snapshot.Steps) == 0 || out.KnownDurationSteps != len(snapshot.Steps) {
		out.Gaps = append(out.Gaps, "relay_duration_incomplete")
		calculable = false
	}
	if calculable {
		scale := out.ScoringScale
		cost, duration := 100.0, 100.0
		if linear {
			cost *= math.Max(0, 1-float64(snapshot.Totals.RecordedQuota)/float64(scale.CostTargetQuota))
			duration *= math.Max(0, 1-float64(*out.WallDurationSeconds)/float64(*scale.WallLimitSeconds))
		} else {
			if snapshot.Totals.RecordedQuota > scale.CostTargetQuota {
				cost *= float64(scale.CostTargetQuota) / float64(snapshot.Totals.RecordedQuota)
			}
			if out.RelayDurationMS > scale.RelayTimeTargetMS {
				duration *= float64(scale.RelayTimeTargetMS) / float64(out.RelayDurationMS)
			}
		}
		value := (float64(*out.QualityScore)*float64(out.Weights.Quality) + cost*float64(out.Weights.Cost) + duration*float64(out.Weights.Time)) / 100
		out.CompositeScore = &value
		out.State = "provisional"
		if len(out.Gaps) == 0 {
			out.State = "evidence_complete_not_business_acceptance"
		}
	}
	return out, nil
}
