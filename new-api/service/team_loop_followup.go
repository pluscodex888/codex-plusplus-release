package service

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamLoopConsumerFact struct {
	TaskID             string `json:"task_id"`
	TaskLineageID      string `json:"task_lineage_id"`
	PlanBound          bool   `json:"plan_bound"`
	ModelInputProven   bool   `json:"model_input_proven"`
	ModelStepID        string `json:"model_step_id,omitempty"`
	QualifyingResultAt int64  `json:"qualifying_result_at,omitempty"`
	ResultAnchor       string `json:"result_anchor,omitempty"`
	Gap                string `json:"gap,omitempty"`
}
type teamLoopFollowupInput struct {
	FindingID          string                 `json:"finding_id"`
	DispositionRef     string                 `json:"disposition_ref"`
	DispositionDigest  string                 `json:"disposition_digest"`
	Disposition        json.RawMessage        `json:"disposition"`
	DocumentID         string                 `json:"document_id"`
	DocumentPath       string                 `json:"document_path,omitempty"`
	FirstDetectedAt    int64                  `json:"first_detected_at"`
	PreviousFollowupAt int64                  `json:"previous_followup_at"`
	PreviousFollowup   json.RawMessage        `json:"previous_followup,omitempty"`
	Consumers          []teamLoopConsumerFact `json:"consumers"`
	CoverageGap        string                 `json:"coverage_gap,omitempty"`
	Digest             string                 `json:"digest"`
}
type teamLoopFollowupDecision struct {
	FindingID       string `json:"finding_id"`
	InputDigest     string `json:"input_digest"`
	Observation     string `json:"observation"`
	Owner           string `json:"owner"`
	NextAction      string `json:"next_action"`
	ResumeCondition string `json:"resume_condition"`
}
type teamLoopFollowupResult struct {
	ReportID               string                   `json:"report_id"`
	ResultRef              string                   `json:"result_ref"`
	CheckedWindowEnd       int64                    `json:"checked_window_end"`
	Input                  teamLoopFollowupInput    `json:"input"`
	Decision               teamLoopFollowupDecision `json:"decision"`
	ImplementationVerified bool                     `json:"implementation_verified"`
}

// All facts are read-only and owner/run scoped. A model seeing a document or
// delivering a result is still not proof that its recommended fix worked.
func readTeamLoopFollowup(tx *gorm.DB, run model.TeamRun, f model.TeamLoopPersistentFinding) (teamLoopFollowupInput, error) {
	input := teamLoopFollowupInput{FindingID: f.ID, DispositionRef: f.DispositionRef, DispositionDigest: TeamBytesDigest([]byte(f.DispositionJSON)), Disposition: json.RawMessage(f.DispositionJSON), DocumentID: teamLoopEvidenceID("disposition", teamScopeKey(f.ID, f.DispositionRef)), FirstDetectedAt: f.FirstDetectedAt, PreviousFollowupAt: f.LastFollowupAt, Consumers: []teamLoopConsumerFact{}}
	var disposition teamLoopPatrolResult
	if common.DecodeJsonStrict([]byte(f.DispositionJSON), &disposition) != nil || disposition.ResultRef != f.DispositionRef || disposition.Assistant == nil || disposition.Assistant.FindingID != f.ID {
		return input, errors.New("team_loop_disposition_invalid")
	}
	if f.FollowupRef != "" {
		var previous teamLoopFollowupResult
		if common.DecodeJsonStrict([]byte(f.FollowupJSON), &previous) != nil || previous.ResultRef != f.FollowupRef || previous.Input.FindingID != f.ID {
			return input, errors.New("team_loop_followup_invalid")
		}
		// Do not recursively embed previous input histories each hour.
		raw, err := common.Marshal(previous.Decision)
		if err != nil {
			return input, err
		}
		input.PreviousFollowup = raw
	}
	var doc model.TeamProjectDocumentVersion
	err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", input.DocumentID, run.OwnerKey, run.ProjectID).First(&doc).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		input.CoverageGap = "disposition_document_missing"
	} else if err != nil {
		return input, err
	} else {
		body, e := TeamProjectDocumentBytes(doc)
		var stored teamLoopEvidence
		if e != nil || common.DecodeJsonStrict(body, &stored) != nil || stored.PatrolResult == nil {
			input.CoverageGap = "disposition_document_invalid"
		} else {
			raw, e := common.Marshal(stored.PatrolResult)
			if e != nil {
				return input, e
			}
			if string(raw) != string(f.DispositionJSON) {
				input.CoverageGap = "disposition_document_mismatch"
			} else {
				input.DocumentPath = doc.LogicalPath
				var ids []string
				if len(doc.AdoptedTaskIDsJSON) > 16384 || common.Unmarshal([]byte(doc.AdoptedTaskIDsJSON), &ids) != nil || ids == nil || len(ids) > 128 {
					input.CoverageGap = "consumer_index_invalid_or_over_limit"
				} else if len(ids) > 0 {
					var tasks []model.TeamTask
					if e = tx.Where("run_id = ? AND id IN ?", run.ID, ids).Order("id").Limit(9).Find(&tasks).Error; e != nil {
						return input, e
					}
					if len(tasks) > 8 {
						input.CoverageGap = "consumer_scope_truncated"
						tasks = tasks[:8]
					}
					for _, task := range tasks {
						fact := teamLoopConsumerFact{TaskID: task.ID, TaskLineageID: task.TaskLineageID}
						var bound []string
						fact.PlanBound = task.DocumentBindingStatus == "accepted_inputs_bound" && common.Unmarshal([]byte(task.DocumentVersionIDsJSON), &bound) == nil && containsTeamString(bound, doc.ID)
						if !fact.PlanBound {
							fact.Gap = "document_not_bound_in_accepted_plan"
							input.Consumers = append(input.Consumers, fact)
							continue
						}
						var submission model.TeamRoleSubmission
						e = tx.Where("run_id = ? AND task_id = ?", run.ID, task.ID).First(&submission).Error
						if errors.Is(e, gorm.ErrRecordNotFound) {
							fact.Gap = "model_consumption_unproven"
						} else if e != nil {
							return input, e
						} else {
							var bundle model.TeamRoleBundleRecord
							e = tx.Where("id = ? AND run_id = ? AND task_id = ?", submission.BundleID, run.ID, task.ID).First(&bundle).Error
							if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) {
								return input, e
							}
							decoded, decodeErr := decodeTeamRoleBundle(bundle)
							if e == nil && decodeErr == nil {
								proofs, proofErr := teamDesignInputsModelConsumption(tx, run, task, *decoded, submission.ModelStepID, []byte(submission.ResultJSON), []dto.TeamSourceDesignInput{{InputRef: "file:" + doc.LogicalPath, InputSHA256: doc.ContentSHA256}})
								if proofErr == nil && len(proofs) == 1 {
									fact.ModelInputProven = true
									fact.ModelStepID = submission.ModelStepID
								}
							}
							if !fact.ModelInputProven {
								fact.Gap = "model_consumption_unproven"
							} else {
								task.LastQualifyingResultAt = 0
								task.ResultAnchor = ""
								if e = refreshTeamTaskQualifyingResult(tx, run, &task); e != nil {
									return input, e
								}
								fact.QualifyingResultAt, fact.ResultAnchor = task.LastQualifyingResultAt, task.ResultAnchor
							}
						}
						input.Consumers = append(input.Consumers, fact)
					}
				}
			}
		}
	}
	raw, err := common.Marshal(input)
	if err != nil {
		return input, err
	}
	input.Digest = TeamBytesDigest(raw)
	return input, nil
}

func validateTeamLoopFollowups(input teamPatrolCompleteInput, decisions []teamLoopFollowupDecision) error {
	var frozen []teamLoopFollowupInput
	if input.LoopReview != nil {
		frozen = input.LoopReview.Followups
	}
	invalid := teamProtocolError("team_loop_followup_incomplete", 422, "every frozen unresolved disposition requires a scoped follow-up; no closure authority")
	if len(frozen) != len(decisions) || len(frozen) > 8 {
		return invalid
	}
	want := map[string]string{}
	for _, f := range frozen {
		want[f.FindingID] = f.Digest
	}
	for _, d := range decisions {
		if digest, ok := want[d.FindingID]; !ok || digest != d.InputDigest {
			return invalid
		}
		for _, text := range []string{d.Observation, d.Owner, d.NextAction, d.ResumeCondition} {
			if strings.TrimSpace(text) == "" || len(text) > 2048 {
				return invalid
			}
		}
		delete(want, d.FindingID)
	}
	return nil
}

func recordTeamLoopFollowups(tx *gorm.DB, report model.TeamGoalPatrolReport, ref string, decisions []teamLoopFollowupDecision, now int64) error {
	var input teamPatrolCompleteInput
	if common.DecodeJsonStrict([]byte(report.ExpertInputJSON), &input) != nil {
		return errors.New("team_loop_followup_input_invalid")
	}
	if err := validateTeamLoopFollowups(input, decisions); err != nil {
		return err
	}
	if len(decisions) == 0 {
		return nil
	}
	if report.WindowEnd <= 0 || input.WindowEnd != report.WindowEnd || input.ReportID != report.ID || input.RunID != report.RunID || input.ProjectID != report.ProjectID {
		return errors.New("team_loop_followup_scope_invalid")
	}
	wid := teamScopeKey("team-loop-workflow/v1", report.OwnerKey, report.ProjectID, "server-run:"+report.RunID)
	var project model.TeamProject
	if err := tx.Where("id = ? AND owner_key = ?", report.ProjectID, report.OwnerKey).First(&project).Error; err != nil {
		return err
	}
	for _, decision := range decisions {
		var frozen teamLoopFollowupInput
		for _, f := range input.LoopReview.Followups {
			if f.FindingID == decision.FindingID {
				frozen = f
				break
			}
		}
		var finding model.TeamLoopPersistentFinding
		if err := tx.Where("id = ? AND workflow_id = ?", decision.FindingID, wid).First(&finding).Error; err != nil {
			return err
		}
		if finding.DispositionRef != frozen.DispositionRef || TeamBytesDigest([]byte(finding.DispositionJSON)) != frozen.DispositionDigest {
			return errors.New("team_loop_followup_disposition_changed")
		}
		result := teamLoopFollowupResult{ReportID: report.ID, ResultRef: ref, CheckedWindowEnd: report.WindowEnd, Input: frozen, Decision: decision}
		raw, err := common.Marshal(result)
		if err != nil {
			return err
		}
		evidence := teamLoopEvidence{Schema: "team-loop-followup/v1", ProjectID: project.ID, WorkflowID: wid, WorkflowKey: "server-run:" + report.RunID, Followup: &result}
		if err = storeTeamLoopEvidence(tx, project, "followup", teamScopeKey(finding.ID, ref), evidence, now); err != nil {
			return err
		}
		// Late results remain evidence but cannot replace a newer work card.
		if err = tx.Model(&model.TeamLoopPersistentFinding{}).Where("id = ? AND workflow_id = ? AND COALESCE(last_followup_at,0) < ?", finding.ID, wid, report.WindowEnd).Updates(map[string]any{"last_followup_at": report.WindowEnd, "followup_ref": ref, "followup_json": model.TeamDocument(raw)}).Error; err != nil {
			return err
		}
	}
	return nil
}

const teamLoopFollowupInstruction = `For every loop_review.followups entry return loop_followups:[{finding_id,input_digest,observation,owner,next_action,resume_condition}] in the sole assistant decision. Copy the frozen digest. Compare previous follow-up with exact consumer facts. plan_bound proves only accepted plan input; model_input_proven proves only exposure of the exact document; qualifying_result_at is a delivered result, not a verified fix or original node recovery. Unknown or absent proof must remain explicit. Do not ask again whether to adopt an already recorded disposition, reset the task clock, declare closure, repeat unchanged failed actions or grant execution. Follow adopted, deferred and rejected decisions until an authorized closure exists; preserve original identity and counter-evidence.`
