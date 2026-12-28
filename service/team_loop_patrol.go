package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamLoopPatrolPolicy = "team-loop-patrol-handoff/v1"

type teamLoopPatrolSnapshot struct {
	FindingID       string          `json:"finding_id"`
	WorkflowID      string          `json:"workflow_id"`
	CheckID         string          `json:"check_id"`
	FirstDetectedAt int64           `json:"first_detected_at"`
	Finding         json.RawMessage `json:"finding"`
	Digest          string          `json:"digest"`
}
type teamLoopDispositionInput struct {
	FindingID      string          `json:"finding_id"`
	DecisionRef    string          `json:"decision_ref"`
	DecisionDigest string          `json:"decision_digest"`
	Decision       json.RawMessage `json:"decision"`
}
type teamLoopPatrolInput struct {
	ExpertFollowupPolicy string                     `json:"expert_followup_policy,omitempty"`
	Policy               string                     `json:"policy"`
	Reviews              []teamLoopPatrolSnapshot   `json:"reviews"`
	Dispositions         []teamLoopDispositionInput `json:"dispositions"`
	Followups            []teamLoopFollowupInput    `json:"followups,omitempty"`
	Omitted              int64                      `json:"omitted"`
}
type teamLoopExpertDecision struct {
	FindingID        string   `json:"finding_id"`
	SnapshotDigest   string   `json:"snapshot_digest"`
	Conclusion       string   `json:"conclusion"`
	ConflictA        string   `json:"conflict_a"`
	ConflictB        string   `json:"conflict_b"`
	CounterEvidence  string   `json:"counter_evidence"`
	MinimalCheck     string   `json:"minimal_check"`
	ResponsibleLayer string   `json:"responsible_layer"`
	EvidenceRefs     []string `json:"evidence_refs"`
}
type teamLoopAssistantDisposition struct {
	FindingID       string `json:"finding_id"`
	DecisionRef     string `json:"decision_ref"`
	DecisionDigest  string `json:"decision_digest"`
	Disposition     string `json:"disposition"`
	Reason          string `json:"reason"`
	Owner           string `json:"owner"`
	NextAction      string `json:"next_action"`
	ResumeCondition string `json:"resume_condition"`
}
type teamLoopPatrolResult struct {
	Policy                 string                        `json:"policy"`
	ReportID               string                        `json:"report_id"`
	ResultRef              string                        `json:"result_ref"`
	Snapshot               *teamLoopPatrolSnapshot       `json:"snapshot,omitempty"`
	Expert                 *teamLoopExpertDecision       `json:"expert,omitempty"`
	Assistant              *teamLoopAssistantDisposition `json:"assistant,omitempty"`
	ImplementationVerified bool                          `json:"implementation_verified"`
}

// Called only when constructing a new existing patrol. It never schedules a
// model or changes old frozen inputs. Only the trusted server run maps here.
func freezeTeamLoopPatrol(tx *gorm.DB, run model.TeamRun, input *teamPatrolCompleteInput) error {
	if !tx.Migrator().HasTable(&model.TeamLoopPersistentFinding{}) {
		return nil
	}
	wid := teamScopeKey("team-loop-workflow/v1", run.OwnerKey, run.ProjectID, "server-run:"+run.ID)
	var w model.TeamLoopWorkflow
	err := tx.Where("id = ? AND owner_key = ? AND project_id = ? AND workflow_key = ?", wid, run.OwnerKey, run.ProjectID, "server-run:"+run.ID).First(&w).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	query := tx.Model(&model.TeamLoopPersistentFinding{}).Where("workflow_id = ? AND state <> ?", wid, "closed")
	var count int64
	if err = query.Count(&count).Error; err != nil || count == 0 {
		return err
	}
	var rows []model.TeamLoopPersistentFinding
	if err = query.Order("COALESCE(last_followup_at,0),first_detected_at,id").Limit(8).Find(&rows).Error; err != nil {
		return err
	}
	base, err := common.Marshal(input)
	if err != nil {
		return err
	}
	budget := min(24*1024, dto.TeamContextByteBudget-len(base)-1024)
	batch := teamLoopPatrolInput{Policy: teamLoopPatrolPolicy, ExpertFollowupPolicy: teamLoopExpertFollowupPolicy, Reviews: []teamLoopPatrolSnapshot{}, Dispositions: []teamLoopDispositionInput{}, Omitted: count}
	metadata, err := common.Marshal(batch)
	if err != nil {
		return err
	}
	if len(base)+len(metadata)+len(`,"loop_review":`) > dto.TeamContextByteBudget {
		// Do not turn a previously admissible patrol into a blocked one merely
		// to attach supervision metadata. Findings stay pending in their owned
		// dashboard; absent loop_review is no proof that they were reviewed.
		return nil
	}
	for _, f := range rows {
		candidate := batch
		if f.DispositionRef != "" {
			followup, e := readTeamLoopFollowup(tx, run, f)
			if e != nil {
				return e
			}
			candidate.Followups = append(append([]teamLoopFollowupInput{}, batch.Followups...), followup)
		} else if f.ReviewRef == "" {
			var parsed TeamLoopFinding
			if common.DecodeJsonStrict([]byte(f.FindingJSON), &parsed) != nil || parsed.ID != f.ID || parsed.AuthorityEffect != "none" {
				return errors.New("team_loop_finding_invalid")
			}
			var check model.TeamLoopCheckReceipt
			if err = tx.Where("id = ? AND workflow_id = ?", f.LastCheckID, wid).First(&check).Error; err != nil {
				return err
			}
			var checked TeamLoopReviewResult
			if common.DecodeJsonStrict([]byte(check.ResultJSON), &checked) != nil {
				return errors.New("team_loop_check_invalid")
			}
			matched := false
			for _, entry := range checked.Findings {
				raw, e := common.Marshal(entry)
				if e != nil {
					return e
				}
				if string(raw) == string(f.FindingJSON) {
					matched = true
					break
				}
			}
			if !matched {
				return errors.New("team_loop_check_finding_mismatch")
			}
			s := teamLoopPatrolSnapshot{FindingID: f.ID, WorkflowID: wid, CheckID: check.ID, FirstDetectedAt: f.FirstDetectedAt, Finding: json.RawMessage(f.FindingJSON)}
			raw, e := common.Marshal(s)
			if e != nil {
				return e
			}
			s.Digest = TeamBytesDigest(raw)
			candidate.Reviews = append(append([]teamLoopPatrolSnapshot{}, batch.Reviews...), s)
		} else {
			var prior teamLoopPatrolResult
			if common.DecodeJsonStrict([]byte(f.ReviewJSON), &prior) != nil || prior.Policy != teamLoopPatrolPolicy || prior.ResultRef != f.ReviewRef || prior.Expert == nil || prior.Expert.FindingID != f.ID {
				return errors.New("team_loop_review_invalid")
			}
			candidate.Dispositions = append(append([]teamLoopDispositionInput{}, batch.Dispositions...), teamLoopDispositionInput{FindingID: f.ID, DecisionRef: f.ReviewRef, DecisionDigest: TeamBytesDigest([]byte(f.ReviewJSON)), Decision: json.RawMessage(f.ReviewJSON)})
		}
		candidate.Omitted--
		raw, e := common.Marshal(candidate)
		if e != nil {
			return e
		}
		if len(raw) <= budget {
			batch = candidate
		}
	}
	input.LoopReview = &batch // Even no room records the unreviewed count, never claims complete coverage.
	return nil
}

func validateTeamLoopPatrolResults(input teamPatrolCompleteInput, reviews []teamLoopExpertDecision, dispositions []teamLoopAssistantDisposition, expert bool) error {
	invalid := teamProtocolError("team_loop_patrol_result_invalid", 422, "loop review must address the exact frozen evidence without claiming implementation")
	if input.LoopReview == nil {
		if len(reviews)+len(dispositions) > 0 {
			return invalid
		}
		return nil
	}
	b := input.LoopReview
	if b.Policy != teamLoopPatrolPolicy || len(b.Reviews) > 8 || len(b.Dispositions) > 8 {
		return invalid
	}
	textOK := func(values ...string) bool {
		for _, v := range values {
			if strings.TrimSpace(v) == "" || len(v) > 2048 {
				return false
			}
		}
		return true
	}
	if expert {
		if len(reviews) != len(b.Reviews) || len(dispositions) != 0 {
			return invalid
		}
		want := map[string]string{}
		for _, s := range b.Reviews {
			want[s.FindingID] = s.Digest
		}
		for _, d := range reviews {
			digest, ok := want[d.FindingID]
			if !ok || digest != d.SnapshotDigest || d.Conclusion != "confirmed_conflict" && d.Conclusion != "hypothesis" && d.Conclusion != "not_found_in_scope" && d.Conclusion != "insufficient_evidence" || !textOK(d.ConflictA, d.ConflictB, d.CounterEvidence, d.MinimalCheck, d.ResponsibleLayer) || len(d.EvidenceRefs) != 1 || d.EvidenceRefs[0] != "goal-patrol:"+input.ReportID {
				return invalid
			}
			delete(want, d.FindingID)
		}
	} else {
		if len(dispositions) != len(b.Dispositions) || len(reviews) != 0 {
			return invalid
		}
		want := map[string]teamLoopDispositionInput{}
		for _, s := range b.Dispositions {
			want[s.FindingID] = s
		}
		for _, d := range dispositions {
			s, ok := want[d.FindingID]
			if !ok || d.DecisionRef != s.DecisionRef || d.DecisionDigest != s.DecisionDigest || d.Disposition != "adopt" && d.Disposition != "reject" && d.Disposition != "defer" || !textOK(d.Reason, d.Owner, d.NextAction, d.ResumeCondition) {
				return invalid
			}
			delete(want, d.FindingID)
		}
	}
	return nil
}

// Runs inside the existing authenticated role-result transaction. No closure,
// task result, budget, or timer changes are made by an opinion or disposition.
func recordTeamLoopPatrolResults(tx *gorm.DB, run model.TeamRun, report model.TeamGoalPatrolReport, ref string, reviews []teamLoopExpertDecision, dispositions []teamLoopAssistantDisposition, expert bool, now int64) error {
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil {
		return errors.New("team_loop_patrol_input_invalid")
	}
	if err := validateTeamLoopPatrolResults(input, reviews, dispositions, expert); err != nil {
		return err
	}
	if len(reviews)+len(dispositions) == 0 {
		return nil
	}
	if input.RunID != run.ID || input.ProjectID != run.ProjectID || input.ReportID != report.ID || report.OwnerKey != run.OwnerKey {
		return errors.New("team_loop_patrol_scope_invalid")
	}
	wid := teamScopeKey("team-loop-workflow/v1", run.OwnerKey, run.ProjectID, "server-run:"+run.ID)
	var p model.TeamProject
	if err := tx.Where("id = ? AND owner_key = ?", run.ProjectID, run.OwnerKey).First(&p).Error; err != nil {
		return err
	}
	results := []teamLoopPatrolResult{}
	for i := range reviews {
		d := reviews[i]
		for j := range input.LoopReview.Reviews {
			s := input.LoopReview.Reviews[j]
			if s.FindingID == d.FindingID {
				if s.WorkflowID != wid {
					return errors.New("team_loop_patrol_scope_invalid")
				}
				results = append(results, teamLoopPatrolResult{Policy: teamLoopPatrolPolicy, ReportID: report.ID, ResultRef: ref, Snapshot: &s, Expert: &d})
				break
			}
		}
	}
	for i := range dispositions {
		d := dispositions[i]
		results = append(results, teamLoopPatrolResult{Policy: teamLoopPatrolPolicy, ReportID: report.ID, ResultRef: ref, Assistant: &d})
	}
	for _, result := range results {
		id, kind, refCol, bodyCol, state := "", "review", "review_ref", "review_json", "expert_reviewed"
		if expert {
			id = result.Expert.FindingID
		} else {
			id = result.Assistant.FindingID
			kind, refCol, bodyCol, state = "disposition", "disposition_ref", "disposition_json", "assistant_disposition_recorded"
		}
		var f model.TeamLoopPersistentFinding
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND workflow_id = ?", id, wid).First(&f).Error; err != nil {
			return err
		}
		body, err := common.Marshal(result)
		if err != nil {
			return err
		}
		previousRef, previousBody := f.ReviewRef, f.ReviewJSON
		if !expert {
			d := result.Assistant
			if d.DecisionRef != f.ReviewRef || d.DecisionDigest != TeamBytesDigest([]byte(f.ReviewJSON)) {
				return errors.New("team_loop_expert_decision_changed")
			}
			previousRef, previousBody = f.DispositionRef, f.DispositionJSON
		}
		if previousRef != "" {
			if previousRef != ref || string(previousBody) != string(body) {
				return errors.New("team_loop_patrol_result_conflict")
			}
		} else {
			if f.State == "closed" {
				return errors.New("team_loop_finding_already_closed")
			}
			updated := tx.Model(&model.TeamLoopPersistentFinding{}).Where("id = ? AND workflow_id = ? AND ("+refCol+" IS NULL OR "+refCol+" = '')", id, wid).Updates(map[string]any{refCol: ref, bodyCol: model.TeamDocument(body), "state": state})
			if updated.Error != nil {
				return updated.Error
			}
			if updated.RowsAffected != 1 {
				return errors.New("team_loop_patrol_result_conflict")
			}
		}
		evidence := teamLoopEvidence{Schema: teamLoopPatrolPolicy, ProjectID: p.ID, WorkflowID: wid, WorkflowKey: "server-run:" + run.ID, PatrolResult: &result}
		if err = storeTeamLoopEvidence(tx, p, kind, teamScopeKey(id, ref), evidence, now); err != nil {
			return err
		}
	}
	return nil
}

const teamLoopExpertInstruction = `For each loop_review.reviews entry return loop_reviews in the sole expert decision: [{finding_id,snapshot_digest,conclusion:confirmed_conflict|hypothesis|not_found_in_scope|insufficient_evidence,conflict_a,conflict_b,counter_evidence,minimal_check,responsible_layer,evidence_refs:[the actual goal-patrol input source]}]. Cite concrete conflicting rules/states; state unknown evidence explicitly and distinguish a hypothesis from proof. Review original failure evidence, acceptance boundaries, dependency direction and whether the prior fix reached its consumer. A repeated failure is not itself a proven logic conflict. If omitted>0, report incomplete coverage. Do not repeat tools or create another expert. This opinion cannot close a problem, reset its clock or authorize execution.`
const teamLoopAssistantInstruction = `For each loop_review.dispositions entry return loop_dispositions in the sole assistant decision: [{finding_id,decision_ref,decision_digest,disposition:adopt|reject|defer,reason,owner,next_action,resume_condition}]. Copy the actual frozen expert reference and digest. Record responsibility and the smallest next action reconnecting to the original node; unchanged inputs do not justify repeating failed actions. Report omitted/unreviewed scope. Adoption is a decision, not proof a consumer applied a fix or business progress resumed. No authorization, budget, task clock or unresolved tool result changes.`
