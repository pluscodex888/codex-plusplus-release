package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamAssistantInFlightBindingUsesOnlyRunJournal(t *testing.T) {
	for _, test := range []struct{ name, role, source string }{
		{"assistant_context_binding", model.TeamRoleAssistant, "context"},
		{"assistant_file_binding_cannot_supply_operations", model.TeamRoleAssistant, "file"},
		{"ordinary_role_file_binding_retains_original_semantics", model.TeamRoleMainProgram, "file"},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx := context.Background()
			s, contexts, owner, envelope, receipt := teamRunFixture(t)
			const body = `{"untrusted_operation_list":"must not replace the run journal"}`
			envelope.FileContext = []dto.TeamContextFile{{Path: "ordinary-input.json", State: "loaded", Body: body, Digest: TeamBytesDigest([]byte(body))}}
			envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.SnapshotID, receipt.Digest
			envelope.IdempotencyKey = "in-flight-binding-context"
			envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
			var err error
			receipt, err = contexts.Submit(ctx, owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			run, _ := startTeamRun(t, s, owner, receipt)
			plan := simpleTeamPlan(receipt.SnapshotID)
			plan.Tasks[0].RoleKey, plan.Tasks[0].ActivityKind = test.role, "discovery"
			plan.Tasks[0].AllowedTools, plan.Tasks[0].WritePaths = nil, nil
			ref := "context:" + receipt.SnapshotID
			if test.source == "file" {
				ref = "file:ordinary-input.json"
				plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, ref)
			}
			plan.Tasks[0].InputBindings = []dto.TeamPlannedInputBinding{{Key: "in_flight_operations", Ref: ref}}
			candidate, err := s.ProposePlan(ctx, owner, run.RunID, run.Version, plan)
			require.NoError(t, err)
			commitTeamRoleCandidate(t, s, contexts, owner, candidate)
			var task model.TeamTask
			require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
			bundle, err := s.PrepareRoleBundleFromPlan(ctx, owner, run.RunID, task.ID, "actual-input-quote", time.Now().Unix()+600)
			require.NoError(t, err)
			entries := []TeamRoleInput{}
			for _, input := range bundle.Inputs {
				if input.Key == "in_flight_operations" {
					entries = append(entries, input)
				}
			}
			require.Len(t, entries, 1)
			if test.role == model.TeamRoleAssistant {
				require.Equal(t, "run_journal", entries[0].Source)
				require.Equal(t, "[]", entries[0].Body, "the actual journal is empty; model input is not authority")
			} else {
				require.Equal(t, ref, entries[0].Source)
				require.Equal(t, body, entries[0].Body)
			}
			require.Equal(t, "loaded", entries[0].State)
			require.Equal(t, TeamBytesDigest([]byte(entries[0].Body)), entries[0].Digest)
		})
	}
}
