package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// The source delivery, gap registration, quiescence, proposal and ACK all use
// their real services. Only model/tool payloads and a negative foreign gap are
// fixtures; no continuation, accepted plan or receipt is inserted directly.
func TestTeamContextContinuationPreservesGapResponsibleRole(t *testing.T) {
	for _, name := range []string{"assigned responsible role", "missing assignment", "wrong owner", "duplicate assignment", "cross run", "deferred replacement gap", "changed original goal"} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f, _ := firstGapContinuationFixture(t)
			require.NoError(t, registerTeamGap(f.s.DB, f.run, f.reviewer, TeamRegisteredGap{
				GapKey: "assistant-input-repair", Kind: "verification_evidence", MissingItem: "accepted specification input",
				Impact: "reviewer needs assistant coordination", ResolutionOwner: model.TeamRoleAssistant,
				NextAction: "bind the missing specification", ResumeCondition: "independent acceptance of the repaired input",
			}, time.Now().Unix()))
			var ownedElsewhere model.TeamGap
			require.NoError(t, f.s.DB.First(&ownedElsewhere, "run_id = ? AND gap_key = ?", f.run.ID, "assistant-input-repair").Error)
			require.Equal(t, f.reviewer.ID, ownedElsewhere.TaskID)
			require.Equal(t, model.TeamRoleAssistant, ownedElsewhere.ResolutionOwner)
			transition, err := f.s.ReplanForOpenGaps(ctx, f.owner, f.run.ID)
			require.NoError(t, err)
			require.Equal(t, "awaiting_quiescence", transition.State)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, "client1"))
			run, err := f.s.Read(ctx, f.owner, f.run.ID)
			require.NoError(t, err)
			var row model.TeamContextContinuation
			require.NoError(t, f.s.DB.First(&row, "id = ?", run.ContextContinuationID).Error)
			contexts := TeamContextService{DB: f.s.DB}
			plan := continuationTestPlan(t, contextOutputFixture{s: f.s, contexts: contexts, owner: f.owner, task: f.source}, row)
			plan.Tasks = append(plan.Tasks, dto.TeamPlannedTask{TaskKey: "final", RoleKey: model.TeamRoleAssistant,
				Goal: "confirm preserved obligations and the coordinated specification", ActivityKind: "handoff", InputRefs: []string{"task:test"}, Dependencies: []string{"test"},
				AcceptanceCriteria: []string{"all deliveries and the repaired specification independently accepted"}, MaxModelSteps: 1})
			var gaps []model.TeamGap
			require.NoError(t, f.s.DB.Where("run_id = ? AND state = ?", run.ID, "open").Find(&gaps).Error)
			reviewer, assistant := -1, -1
			for i := range plan.Tasks {
				if plan.Tasks[i].RoleKey == f.reviewer.RoleKey {
					reviewer = i
				}
				if plan.Tasks[i].RoleKey == model.TeamRoleAssistant {
					assistant = i
				}
				for _, gap := range gaps {
					if gap.ResolutionOwner == plan.Tasks[i].RoleKey {
						plan.Tasks[i].ResolvesGapIDs = append(plan.Tasks[i].ResolvesGapIDs, gap.ID)
					}
				}
			}
			require.GreaterOrEqual(t, reviewer, 0)
			require.GreaterOrEqual(t, assistant, 0)
			// Every negative starts from the same actually valid owner/continuation
			// preconditions; a shared earlier error cannot masquerade as its pass.
			_, err = validateTeamContextContinuationPlanTx(f.s.DB, *run, plan)
			require.NoError(t, err)
			require.NoError(t, validateTeamPlanGapAssignments(f.s.DB, run.ID, plan))
			removeAssistant := func() {
				ids := []string{}
				for _, id := range plan.Tasks[assistant].ResolvesGapIDs {
					if id != ownedElsewhere.ID {
						ids = append(ids, id)
					}
				}
				plan.Tasks[assistant].ResolvesGapIDs = ids
			}
			expected := "team_context_continuation_conflict"
			switch name {
			case "missing assignment":
				removeAssistant()
			case "wrong owner":
				removeAssistant()
				plan.Tasks[reviewer].ResolvesGapIDs = append(plan.Tasks[reviewer].ResolvesGapIDs, ownedElsewhere.ID)
			case "duplicate assignment":
				plan.Tasks[assistant].ResolvesGapIDs = append(plan.Tasks[assistant].ResolvesGapIDs, ownedElsewhere.ID)
			case "cross run":
				foreign := ownedElsewhere
				foreign.ID, foreign.RunID, foreign.TaskID = common.GetUUID(), common.GetUUID(), common.GetUUID()
				foreign.GapKey = "foreign-assistant-input-repair"
				require.NoError(t, f.s.DB.Create(&foreign).Error)
				require.NotEqual(t, run.ID, foreign.RunID)
				require.NotEqual(t, ownedElsewhere.TaskID, foreign.TaskID)
				plan.Tasks[assistant].ResolvesGapIDs = append(plan.Tasks[assistant].ResolvesGapIDs, foreign.ID)
				expected = "team_gap_assignment_invalid"
			case "deferred replacement gap":
				removeAssistant()
				plan.DeferredGapIDs = []string{ownedElsewhere.ID}
			case "changed original goal":
				plan.Tasks[reviewer].Goal += " changed original obligation"
			}
			candidate, err := f.s.ProposePlan(ctx, f.owner, run.ID, run.Version, plan)
			if name != "assigned responsible role" {
				var protocol *dto.TeamProtocolError
				require.ErrorAs(t, err, &protocol)
				require.Equal(t, expected, protocol.Code)
				var proposed int64
				require.NoError(t, f.s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND run_version = ? AND state = ?", run.ID, run.Version, "proposed").Count(&proposed).Error)
				require.Zero(t, proposed)
				return
			}
			require.NoError(t, err)
			commitTeamRoleCandidate(t, f.s, contexts, f.owner, candidate)
			var assigned model.TeamGap
			var resolver model.TeamTask
			require.NoError(t, f.s.DB.First(&assigned, "id = ?", ownedElsewhere.ID).Error)
			require.Equal(t, "open", assigned.State)
			require.Equal(t, ownedElsewhere.TaskID, assigned.TaskID)
			require.Equal(t, ownedElsewhere.ResolutionOwner, assigned.ResolutionOwner)
			require.NoError(t, f.s.DB.First(&resolver, "id = ? AND run_id = ? AND plan_version = ?", assigned.ResolutionTaskID, run.ID, run.Version).Error)
			require.Equal(t, model.TeamRoleAssistant, resolver.RoleKey)
			var old model.TeamRoleSubmission
			var bundle model.TeamRoleBundleRecord
			require.NoError(t, f.s.DB.First(&old, "id = ?", f.submission.ID).Error)
			require.NoError(t, f.s.DB.First(&bundle, "id = ?", f.bundle.ID).Error)
			require.Equal(t, f.submission, old)
			require.Equal(t, f.bundle, bundle)
			after, err := f.s.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			require.Equal(t, f.run.StartedModelSteps, after.StartedModelSteps)
			require.Equal(t, f.run.SettledQuota, after.SettledQuota)
			require.Equal(t, f.run.ReservedQuota, after.ReservedQuota)
		})
	}
}
