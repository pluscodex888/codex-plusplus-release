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

// Both revisions use the real service lifecycle. Initial fixture setup supplies
// the negotiated heavy-team configuration; no task, run, grant or projection is
// edited in the database to manufacture the second turn. Client file bytes and
// model terminals remain synthetic; this is not installed-client evidence.
func TestTeamVisualProtectionSamePathRevisionActualACK(t *testing.T) {
	for _, mode := range []string{"v1_to_v2", "v2_expands_scope", "v2_old_readback"} {
		t.Run(mode, func(t *testing.T) {
			ctx := context.Background()
			f := newContextOutputFixtureWithVisualScope(t, "write_file", true)
			if mode == "v1_to_v2" {
				f.body = verificationGolden(t, "spec")
				f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
			}
			first := visualProtectionRevisionCandidate(t, f, "first")
			firstBody := append([]byte(nil), f.body...)
			firstReceipt := commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, first, dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(f.body), Digest: TeamBytesDigest(f.body)})
			_, originalRegistry, err := teamDocumentRegistryFromHandoff([]byte(first.Content))
			require.NoError(t, err)
			require.NotNil(t, originalRegistry)
			require.Len(t, originalRegistry.Entries, 1)
			firstTaskID := f.task.ID
			var before int64
			require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&before).Error)
			if mode == "v1_to_v2" {
				require.Zero(t, before)
			} else {
				require.EqualValues(t, 1, before)
			}

			// A new actual user turn cancels the old internal continuation through
			// Start, then quiescence closes the old tasks before a new plan.
			stored, err := f.contexts.Read(ctx, f.owner, firstReceipt.SnapshotID)
			require.NoError(t, err)
			var envelope dto.TeamContextEnvelope
			require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
			envelope.BaseContextReceiptID, envelope.BaseDigest = stored.ID, stored.Digest
			envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: stored.ID}
			envelope.ClientTurnID, envelope.IdempotencyKey = "visual-revision-turn-2", "visual-revision-context-2"
			nextReceipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			accepted, err := f.s.Start(ctx, f.owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: nextReceipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "visual-revision-start-2", Input: []byte(`"Update the same visual specification with the additional checkout state scope"`), MaxModelSteps: 8, MaxCostQuota: 10000})
			require.NoError(t, err)
			require.True(t, accepted.Amendment)
			require.Equal(t, f.task.RunID, accepted.RunID)
			require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, accepted.RunID, "client1"))
			run, err := f.s.Read(ctx, f.owner, accepted.RunID)
			require.NoError(t, err)
			require.Equal(t, "planning", run.State)
			require.Empty(t, run.ContextContinuationID)
			plan := contextOutputPlan(t, nextReceipt.SnapshotID, "write_file")
			plan.Tasks[0].AllowedTools = []string{"write_file", "read_file"}
			plan.Tasks[0].WritePaths = []string{"docs"}
			plan.ComplexityAssessment = complexityAssessment(teamComplexityRoutine)
			plan.ComplexityAssessment.EvidenceRefs = []string{"context:" + nextReceipt.SnapshotID}
			planned, err := f.s.ProposePlan(ctx, f.owner, run.ID, run.Version, plan)
			require.NoError(t, err)
			commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, planned)
			f.task = model.TeamTask{}
			require.NoError(t, f.s.DB.Where("run_id = ? AND task_key = ? AND plan_version = ?", run.ID, "code", planned.RunVersion).First(&f.task).Error)
			require.NotEqual(t, firstTaskID, f.task.ID)
			f.bundle, err = f.s.PrepareRoleBundleFromPlan(ctx, f.owner, run.ID, f.task.ID, "visual-revision-quote-2", time.Now().Unix()+600)
			require.NoError(t, err)
			f.grant, err = f.s.IssueGrant(ctx, f.owner, run.ID, f.task.ID, "client1")
			require.NoError(t, err)
			require.ElementsMatch(t, []string{"write_file", "read_file"}, f.grant.AllowedTools)
			require.Equal(t, []string{"docs"}, f.grant.WritePaths)

			var revised map[string]any
			require.NoError(t, common.Unmarshal(visualProtectionGolden(t, "spec-v2.json"), &revised))
			scope := revised["visual_scope"].(map[string]any)
			revision := int64(1)
			if mode != "v1_to_v2" {
				revision = 2
			}
			scope["revision"] = revision
			scope["states"].([]any)[0].(map[string]any)["implementation_paths"] = []string{"web/checkout", "web/second-checkout"}
			f.body = mustImageEvidenceJSON(t, revised)
			f.request = mustImageEvidenceJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
			second := visualProtectionRevisionCandidate(t, f, "second")
			_, nextRegistry, err := teamDocumentRegistryFromHandoff([]byte(second.Content))
			require.NoError(t, err)
			require.Equal(t, originalRegistry, nextRegistry, "same-path rewrite must retain the first registry provenance")
			additions, err := teamDocumentRegistryAdditions([]byte(first.Content), []byte(second.Content))
			require.NoError(t, err)
			require.Empty(t, additions, "the regression requires no first-registration addition")
			hit, err := teamVisualProtectionExists(f.s.DB, *run, "web/second-checkout/button.tsx")
			require.NoError(t, err)
			require.False(t, hit, "role result alone is not the ACK")

			base, err := f.contexts.Read(ctx, f.owner, second.BaseReceiptID)
			require.NoError(t, err)
			require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
			envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
			envelope.IdempotencyKey = "visual-revision-ack-2"
			envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
			envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(second.Content), PayloadDigest: second.PayloadDigest, FileDigest: second.FileDigest}
			replaced := false
			readback := f.body
			if mode == "v2_old_readback" {
				readback = firstBody
			}
			for i := range envelope.FileContext {
				if envelope.FileContext[i].Path == "docs/image-spec.json" {
					envelope.FileContext[i] = dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(readback), Digest: TeamBytesDigest(readback)}
					replaced = true
				}
			}
			require.True(t, replaced)
			committed, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			hit, err = teamVisualProtectionExists(f.s.DB, *run, "web/second-checkout/button.tsx")
			require.NoError(t, err)
			require.False(t, hit, "uploaded receipt alone must not install revision")
			if mode == "v2_old_readback" {
				requireTeamContextError(t, f.s.AcceptHandoff(ctx, f.owner, run.ID, second.ID, second.CommitID, committed.SnapshotID), "team_visual_protection_invalid")
				var count int64
				require.NoError(t, f.s.DB.Model(&model.TeamVisualProtectionRevision{}).Count(&count).Error)
				require.Equal(t, before, count, "old first-registration SHA cannot install new revision")
				hit, err = teamVisualProtectionExists(f.s.DB, *run, "web/second-checkout/button.tsx")
				require.NoError(t, err)
				require.False(t, hit)
				return
			}
			require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, run.ID, second.ID, second.CommitID, committed.SnapshotID))
			require.NoError(t, f.s.AcceptHandoff(ctx, f.owner, run.ID, second.ID, second.CommitID, committed.SnapshotID))
			for _, path := range []string{"web/checkout/button.tsx", "web/second-checkout/button.tsx", "mobile/checkout/screen.tsx"} {
				hit, err = teamVisualProtectionExists(f.s.DB, *run, path)
				require.NoError(t, err)
				require.True(t, hit, "ACK must retain prior paths and install added scope: %s", path)
			}
			var rows []model.TeamVisualProtectionRevision
			require.NoError(t, f.s.DB.Order("revision").Find(&rows).Error)
			require.Len(t, rows, int(before)+1)
			latest := rows[len(rows)-1]
			require.Equal(t, revision, latest.Revision)
			require.Equal(t, "docs/image-spec.json", latest.SpecPath)
			require.Equal(t, TeamBytesDigest(f.body), latest.SpecSHA256)
			require.Equal(t, f.task.ID, latest.SourceTaskID)
			require.Equal(t, second.ID, latest.SourceCandidateID)
			require.Equal(t, committed.SnapshotID, latest.CommittedReceiptID)
		})
	}
}

func visualProtectionRevisionCandidate(t *testing.T, f contextOutputFixture, key string) *model.TeamHandoffCandidate {
	t.Helper()
	ctx := context.Background()
	op, err := f.s.AdmitToolOperation(ctx, f.owner, f.grant.GrantID, f.grant.Token, "client1", "visual-revision-write-"+key, f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(ctx, f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Updated the declared visual specification, without user approval", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}, NextRecipient: model.TeamRoleRegressionTesting}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "visual-revision-result-"+key, raw)
	candidate, err := f.s.SubmitRoleResult(ctx, f.owner, f.task.RunID, TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	return candidate
}
