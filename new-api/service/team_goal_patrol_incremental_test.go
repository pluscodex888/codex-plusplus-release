package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamPatrolIncrementalClosedRequirementsDoNotFollowUnrelatedWork(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("run_id = ?", run.ID).Update("state", "succeeded").Error)
	var taskA model.TeamTask
	require.NoError(t, s.DB.First(&taskA, "run_id = ?", run.ID).Error)
	closed := seedPatrolRequirementTurn(t, s.DB, *run, `"`+strings.Repeat("完整历史补充不应每小时重复收费。", 1500)+`"`, report.WindowStart-3600)
	require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", closed.ID).Update("target_task_id", taskA.ID).Error)
	// A repaired failure and a late discarded model result remain visible
	// evidence, but are terminal; they must not force eternal re-review.
	op := model.TeamToolOperation{ID: common.GetUUID(), RunID: run.ID, TaskID: taskA.ID, OperationKey: "old-fixed-failure", State: "failed", ResultJSON: `{"error":"historical failure later repaired"}`}
	require.NoError(t, s.DB.Create(&op).Error)
	step := model.TeamModelStep{ID: common.GetUUID(), RunID: run.ID, TaskID: taskA.ID, IdempotencyKey: "discarded-old-response", State: "discarded"}
	require.NoError(t, s.DB.Create(&step).Error)
	items, facts := readPatrolRequirementsFixture(t, s.DB, *run, report)
	baseline, err := common.Marshal(map[string]any{"requirements": items, "evidence": facts})
	require.NoError(t, err)
	old := report
	old.ID = common.GetUUID()
	seedPatrolCoverageReport(t, s.DB, *run, old, patrolRequirementsInput(t, *run, report, items, facts), patrolRequirementReviews(items), "completed")
	zero, zeroFacts, census, gaps, err := collectTeamPatrolRequirements(s.DB, *run, report)
	require.NoError(t, err)
	require.Empty(t, gaps)
	require.Empty(t, zero)
	require.Empty(t, zeroFacts, "closed history must not be sent as unused model evidence")
	require.Len(t, census, len(items))
	for _, entry := range census {
		assert.False(t, entry.RequiresReview)
		assert.Equal(t, old.ID, entry.ReviewedBy)
	}
	changed := *run
	changed.Version++
	newTurn := seedPatrolRequirementTurn(t, s.DB, changed, `"new independent request B"`, report.WindowEnd)
	taskB := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "independent-b", PlanVersion: changed.Version, RoleKey: model.TeamRoleMainProgram, State: "running", CoordinatorRole: model.TeamRoleAssistant, NextAction: "implement requested B", WaitingReason: "bounded work in progress"}
	require.NoError(t, s.DB.Create(&taskB).Error)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("version", changed.Version).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.DB.Model(&taskB).Update("result_json", fmt.Sprintf(`{"progress":%d}`, i)).Error)
		next, nextFacts := readPatrolRequirementsFixture(t, s.DB, *run, report)
		require.Len(t, next, 1)
		assert.Equal(t, "turn:"+newTurn.ID, next[0].RequirementID)
		assert.NotContains(t, next[0].EvidenceRefs, "task:"+taskA.ID)
		incremental, e := common.Marshal(map[string]any{"requirements": next, "evidence": nextFacts})
		require.NoError(t, e)
		assert.Less(t, len(incremental), len(baseline))
		t.Logf("requirement section actual UTF-8 bytes: prior full=%d incremental=%d; old original removed, mandatory design/objective payload is separately retained", len(baseline), len(incremental))
	}
	// The patrol's own task/dispatch events cannot invalidate requirement A.
	patrol := model.TeamTask{ID: common.GetUUID(), RunID: run.ID, TaskKey: "self-audit", PlanVersion: run.Version, Purpose: teamGoalPatrolTask, State: "running"}
	require.NoError(t, s.DB.Create(&patrol).Error)
	require.NoError(t, s.DB.Create(&model.TeamRunEvent{RunID: run.ID, Sequence: 99999, Kind: "task.dispatched", Payload: model.TeamDocument(`{"task_id":"` + patrol.ID + `"}`)}).Error)
	next, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
	require.Len(t, next, 1)
	assert.Equal(t, "turn:"+newTurn.ID, next[0].RequirementID)
	for _, state := range []string{"prepared", "reserved", "sent", "unknown"} {
		t.Run("unfinished_model_"+state, func(t *testing.T) {
			body, _ := common.Marshal(map[string]string{"state": state})
			assert.True(t, teamPatrolHandlingUnresolved([]teamPatrolRequirementEvidence{{Kind: "task", BodyJSON: `{"state":"succeeded"}`}, {Kind: "model_step", BodyJSON: string(body)}}))
		})
	}
}

func TestTeamPatrolIncrementalIntakeTargetIncludesItsOwnExecution(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	var target model.TeamTask
	require.NoError(t, s.DB.First(&target, "run_id = ?", run.ID).Error)
	child, turn := seedPatrolRequirementIntake(t, s.DB, *run, "planning", nil)
	require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", turn.ID).Update("target_task_id", target.ID).Error)
	local := model.TeamTask{ID: common.GetUUID(), RunID: child.ID, TaskKey: "own-side-work", PlanVersion: turn.RunVersion, Purpose: teamAssistantSideTask, RoleKey: model.TeamRoleAssistant, State: "running"}
	require.NoError(t, s.DB.Create(&local).Error)
	op := model.TeamToolOperation{ID: common.GetUUID(), RunID: child.ID, TaskID: local.ID, OperationKey: "side-tool", State: "completed", ResultJSON: `{"answer":"first"}`}
	require.NoError(t, s.DB.Create(&op).Error)
	items, facts := readPatrolRequirementsFixture(t, s.DB, *run, report)
	before := patrolRequirementIndex(t, items)
	item := before["turn:"+turn.ID]
	assert.Contains(t, item.EvidenceRefs, "task:"+target.ID)
	assert.Contains(t, item.EvidenceRefs, "task:"+local.ID)
	assert.Contains(t, item.EvidenceRefs, "operation:"+op.ID)
	require.NoError(t, validateTeamPatrolFrozenRequirements(patrolRequirementsInput(t, *run, report, items, facts)))
	require.NoError(t, s.DB.Model(&op).Update("result_json", `{"answer":"second"}`).Error)
	next, _ := readPatrolRequirementsFixture(t, s.DB, *run, report)
	after := patrolRequirementIndex(t, next)
	assert.NotEqual(t, item.HandlingDigest, after[item.RequirementID].HandlingDigest)
	assert.Equal(t, before["turn:"+run.LatestTurnID].HandlingDigest, after["turn:"+run.LatestTurnID].HandlingDigest, "child progress must not rewrite the parent turn's handling fingerprint")
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", child.ID).Update("source_run_version", target.PlanVersion+1).Error)
	next, _ = readPatrolRequirementsFixture(t, s.DB, *run, report)
	assert.Contains(t, patrolRequirementIndex(t, next)[item.RequirementID].MissingEvidence, "requirement_target_task_scope_invalid")
}

func TestTeamPatrolIncrementalReceiptAndCensusCannotHideMissingEvidence(t *testing.T) {
	for _, mode := range []string{"missing", "foreign_owner", "foreign_binding"} {
		t.Run(mode, func(t *testing.T) {
			s, run, report := patrolRequirementsFixture(t)
			turn := seedPatrolRequirementTurn(t, s.DB, *run, `"supplement receipt must be checked too"`, report.WindowEnd)
			id := common.GetUUID()
			if mode != "missing" {
				var receipt model.TeamContextReceipt
				require.NoError(t, s.DB.First(&receipt, "id = ?", turn.InputSnapshotID).Error)
				receipt.ID = id
				receipt.IdempotencyKey = "other-" + id
				if mode == "foreign_owner" {
					receipt.OwnerKey = "foreign-owner"
				} else {
					receipt.BindingID = common.GetUUID()
				}
				require.NoError(t, s.DB.Create(&receipt).Error)
			}
			require.NoError(t, s.DB.Model(&model.TeamRunTurn{}).Where("id = ?", turn.ID).Update("input_snapshot_id", id).Error)
			items, facts := readPatrolRequirementsFixture(t, s.DB, *run, report)
			item := patrolRequirementIndex(t, items)["turn:"+turn.ID]
			require.NotEmpty(t, item.MissingEvidence)
			assert.NotContains(t, item.EvidenceRefs, "context:"+id)
			input := patrolRequirementsInput(t, *run, report, items, facts)
			requireTeamContextError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, patrolRequirementReviews(items), "good"), "team_patrol_coverage_invalid")
		})
	}
	s, run, report := patrolRequirementsFixture(t)
	body, gaps, err := buildTeamPatrolCompleteInput(s.DB, *run, &report)
	require.NoError(t, err)
	require.Empty(t, gaps)
	var input teamPatrolCompleteInput
	require.NoError(t, common.DecodeJsonStrict(body, &input))
	require.NoError(t, validateTeamPatrolCoverageRecord(report, input))
	for _, mode := range []string{"digest", "count", "omitted", "duplicate", "false_reuse"} {
		t.Run("census_"+mode, func(t *testing.T) {
			bad, copyInput := report, input
			var census []teamPatrolCoverageEntry
			require.NoError(t, common.DecodeJsonStrict([]byte(bad.ExpertCoverageJSON), &census))
			switch mode {
			case "digest":
				bad.ExpertCoverageDigest = strings.Repeat("0", 64)
			case "count":
				copyInput.CoverageCount++
			case "omitted":
				census = census[1:]
			case "duplicate":
				census = append(census, census[0])
			case "false_reuse":
				census[0].RequiresReview = false
				census[0].ReviewedBy = "invented"
				census[0].Resolution = "resolved"
			}
			if mode != "digest" && mode != "count" {
				raw, e := common.Marshal(census)
				require.NoError(t, e)
				bad.ExpertCoverageJSON = model.TeamDocument(raw)
				bad.ExpertCoverageDigest = TeamBytesDigest(raw)
				copyInput.CoverageDigest = bad.ExpertCoverageDigest
			}
			requireTeamContextError(t, validateTeamPatrolCoverageRecord(bad, copyInput), "team_patrol_coverage_invalid")
		})
	}
}

// This ensures review defects stay individually addressable in the local goal
// audit even when one patrol has multiple assistant corrections.
func TestTeamPatrolIncrementalCorrectionOwnerAndActionAreRequired(t *testing.T) {
	s, run, report := patrolRequirementsFixture(t)
	items, facts := readPatrolRequirementsFixture(t, s.DB, *run, report)
	input := patrolRequirementsInput(t, *run, report, items, facts)
	reviews := patrolRequirementReviews(items)
	reviews[0].AssistantJudgment, reviews[0].Resolution = "missed", "pending"
	require.NoError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, reviews, "needs_attention"))
	for _, mode := range []string{"owner", "action"} {
		t.Run(mode, func(t *testing.T) {
			copyReviews := append([]dto.TeamPatrolRequirementReview{}, reviews...)
			if mode == "owner" {
				copyReviews[0].CorrectionOwner = "nobody"
			} else {
				copyReviews[0].CorrectionAction = ""
			}
			requireTeamContextError(t, validateTeamPatrolRequirementReviews(input, teamPatrolEvaluationV2, input.RequirementsDigest, copyReviews, "needs_attention"), "team_patrol_coverage_invalid")
		})
	}
}
