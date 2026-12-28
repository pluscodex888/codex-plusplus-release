package service

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamPlannerDeliveryR2MissingDesignRefs(t *testing.T) {
	s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, "testdata/team-planner-delivery-r2-request.json", "829a4d8c2fe550c7cdd8b7b136bae55d6a6a810314d32fd81acb7956ba9aa35d")
	raw, err := os.ReadFile("testdata/team-planner-delivery-r2-response.json")
	require.NoError(t, err)
	require.Equal(t, "5b6bc829e14c022dcbb53d9e5e183053efe77ad92e6da1367fb88a207e909454", TeamBytesDigest(raw))
	ctx := context.Background()
	claimed, err := s.Claim(ctx, attempt)
	require.NoError(t, err)
	require.True(t, claimed)
	require.NoError(t, s.Reserve(ctx, *attempt, 500))
	require.NoError(t, s.BeginSend(ctx, *attempt, "responses", "offline-delivery-r2"))
	// Synthetic local accounting; the captured provider usage is separate.
	require.NoError(t, s.Finish(ctx, *attempt, raw, true, true, 120))
	cause := s.ProposeStored(ctx, owner, *attempt)
	requireTeamContextError(t, cause, "team_design_document_invalid")
	repair, step, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, cause)
	require.NoError(t, err, "known completed planner output with missing design refs should enter its one bounded correction")
	require.NotNil(t, repair)
	require.Equal(t, "prepared", step.State)
	assert.Contains(t, string(repair.RequestJSON), "design_document_refs_require_objectives_update")
	assert.Contains(t, string(repair.RequestJSON), "planner_repair")
	run, err := runs.Read(ctx, owner, attempt.RunID)
	require.NoError(t, err)
	assert.EqualValues(t, 120, run.SettledQuota)
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamHandoffCandidate{}} {
		var count int64
		require.NoError(t, s.DB.Model(table).Where("run_id = ?", run.ID).Count(&count).Error)
		assert.Zero(t, count, "a rejected plan must not have effects")
	}
	var stored model.TeamModelStep
	require.NoError(t, s.DB.First(&stored, "id = ?", attempt.ID).Error)
	assert.Equal(t, string(raw), string(stored.ResponseJSON))
	plan, err := ParseTeamPlannerResponse(raw)
	require.NoError(t, err)
	assert.Nil(t, plan.ObjectivesUpdate, "the actual provider omitted the design-ref update")
	// The correction request must preserve the original context and goals.
	var request struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal([]byte(repair.RequestJSON), &request))
	var view struct{ Context dto.TeamContextEnvelope }
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	assert.Equal(t, int64(1), view.Context.Objectives.Revision)
	assert.Empty(t, view.Context.Objectives.BusinessDesignRefs)
	assert.Empty(t, view.Context.Objectives.TechnicalDesignRefs)
	var originalReceipt model.TeamContextReceipt
	require.NoError(t, s.DB.First(&originalReceipt, "id = ?", attempt.InputSnapshotID).Error)
	var originalContext dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(originalReceipt.EnvelopeJSON), &originalContext))
	assert.Equal(t, view.Context.Objectives, originalContext.Objectives, "diagnosis must not commit its projection")
	// A synthetic corrected response exercises the normal plan proposal. It is
	// not evidence that the external provider has made this correction yet.
	plan.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: view.Context.Objectives.Revision, BaseDigest: view.Context.Objectives.Digest, MidTerm: view.Context.Objectives.MidTerm, ShortTerm: view.Context.Objectives.ShortTerm}
	body, err := common.Marshal(plan)
	require.NoError(t, err)
	finishLiveR5Offline(t, s, repair, plannerSchemaResponse(t, string(body)))
	require.NoError(t, s.ProposeStored(ctx, owner, *repair))
	var current model.TeamModelStep
	require.NoError(t, s.DB.First(&current, "id = ?", attempt.ID).Error)
	assert.Equal(t, stored, current, "correction must retain the first charged response verbatim")
}

func TestTeamPlannerDesignCorrectionRetainsAuthority(t *testing.T) {
	for _, kind := range []string{"wrong-path", "wrong-role", "unavailable-tool", "missing-consumer", "already-updated", "snapshot-changed", "storage-failure"} {
		t.Run(kind, func(t *testing.T) {
			s, runs, _, owner, attempt := capturedTeamPlannerFixture(t, "testdata/team-planner-delivery-r2-request.json", "829a4d8c2fe550c7cdd8b7b136bae55d6a6a810314d32fd81acb7956ba9aa35d")
			raw, err := os.ReadFile("testdata/team-planner-delivery-r2-response.json")
			require.NoError(t, err)
			plan, err := ParseTeamPlannerResponse(raw)
			require.NoError(t, err)
			switch kind {
			case "wrong-path":
				plan.Tasks[0].WritePaths[0] = "unrelated.md"
			case "wrong-role":
				plan.Tasks[0].RoleKey = model.TeamRoleMainProgram
			case "unavailable-tool":
				plan.Tasks[0].AllowedTools = append(plan.Tasks[0].AllowedTools, "exec_command")
			case "missing-consumer":
				plan.Tasks[1].InputBindings = nil
			case "already-updated":
				plan.ObjectivesUpdate = &dto.TeamObjectivesUpdate{Mode: "refine", BaseRevision: 99, BaseDigest: "stale", MidTerm: "milestone", ShortTerm: "task"}
			}
			body, err := common.Marshal(plan)
			require.NoError(t, err)
			finishLiveR5Offline(t, s, attempt, plannerSchemaResponse(t, string(body)))
			ctx := context.Background()
			cause := s.ProposeStored(ctx, owner, *attempt)
			require.Error(t, cause)
			if kind == "snapshot-changed" {
				require.ErrorIs(t, s.DB.Model(&model.TeamExecutionSnapshot{}).Where("id = ?", attempt.ConfigSnapshotID).Update("digest", "changed").Error, model.ErrTeamSnapshotImmutable)
				// Fault injection only: normal application writes are immutable.
				require.NoError(t, s.DB.Session(&gorm.Session{SkipHooks: true}).Model(&model.TeamExecutionSnapshot{}).Where("id = ?", attempt.ConfigSnapshotID).Update("digest", "changed").Error)
			}
			storageFailure := errors.New("design correction snapshot storage unavailable")
			if kind == "storage-failure" {
				require.NoError(t, s.DB.Callback().Query().Before("gorm:query").Register("design_diagnostic_storage", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_execution_snapshots" {
						tx.AddError(storageFailure)
					}
				}))
			}
			// Even an internal caller claiming the design error cannot grant a
			// correction without proof from the stored response and snapshot.
			repair, _, err := s.RejectAndPrepareRepair(ctx, owner, *attempt, teamDesignInvalid())
			require.Error(t, err)
			assert.Nil(t, repair)
			if kind == "storage-failure" {
				require.ErrorIs(t, err, storageFailure)
				require.NoError(t, s.DB.Callback().Query().Remove("design_diagnostic_storage"))
			} else if kind == "snapshot-changed" {
				require.ErrorIs(t, err, model.ErrTeamSnapshotInvalid)
			} else {
				requireTeamContextError(t, err, "team_planner_repair_denied")
			}
			var children int64
			require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("parent_attempt_id = ?", attempt.ID).Count(&children).Error)
			assert.Zero(t, children)
			run, err := runs.Read(ctx, owner, attempt.RunID)
			require.NoError(t, err)
			assert.EqualValues(t, 120, run.SettledQuota)
			if kind == "storage-failure" || kind == "snapshot-changed" {
				assert.Equal(t, "planning", run.State, "diagnostic infrastructure failure must roll back its rejection")
			}
		})
	}
}
