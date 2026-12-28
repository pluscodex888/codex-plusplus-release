package service

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type acceptedSourceFixture struct {
	*continuationReviewFixture
	contexts   TeamContextService
	acceptance model.TeamSemanticAcceptance
}

// The source is delivered, ACKed and independently accepted through the actual
// services. A subsequent actual user turn fences execution before historical
// reuse is tested; no succeeded flag or acceptance row is seeded here.
func newAcceptedSourceFixture(t *testing.T) *acceptedSourceFixture {
	t.Helper()
	ctx := context.Background()
	prior := newContinuationReviewFixture(t, false)
	f := &acceptedSourceFixture{continuationReviewFixture: prior, contexts: TeamContextService{DB: prior.s.DB}}
	freezeTeamTestBundle(t, f.s, f.owner, f.reviewer)
	grant, err := f.s.IssueGrant(ctx, f.owner, f.run.ID, f.reviewer.ID, f.run.ClientInstanceID)
	require.NoError(t, err)
	op := teamRecordedTestOperation(t, f.s, f.owner, grant, "accepted-source-review")
	reviewTeamRoleFixture(t, f.s, f.owner, grant, f.source.ID, op.ID, "accepted-source-decision")
	require.NoError(t, f.s.DB.First(&f.source, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.First(&f.submission, "id = ?", f.submission.ID).Error)
	require.NoError(t, f.s.DB.First(&f.acceptance, "submission_id = ?", f.submission.ID).Error)
	require.Equal(t, "succeeded", f.source.State)
	require.Equal(t, "accepted", f.submission.State)
	base, err := f.contexts.Read(ctx, f.owner, f.run.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.IdempotencyKey, envelope.ClientTurnID = "accepted-next-context", "accepted-next-turn"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	request := dto.TeamStartRequest{Model: "team:11", ContextReceiptID: receipt.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "accepted-next-start", Input: []byte(`"Reuse the accepted delivery without repeating its work"`), MaxModelSteps: 8, MaxCostQuota: 10000}
	advanced, err := f.s.Start(ctx, f.owner, request)
	require.NoError(t, err)
	require.True(t, advanced.Amendment)
	require.Equal(t, f.run.ID, advanced.RunID)
	require.NoError(t, f.s.ReconcileQuiescence(ctx, f.owner, f.run.ID, f.run.ClientInstanceID))
	require.NoError(t, f.s.DB.First(&f.run, "id = ?", f.run.ID).Error)
	require.Equal(t, "planning", f.run.State)
	require.Greater(t, f.run.Version, f.source.PlanVersion)
	return f
}

func acceptedSourcePlan(f *acceptedSourceFixture) dto.TeamPlan {
	ref := "accepted:" + f.source.ID
	return dto.TeamPlan{Version: 1, Action: "continue", Summary: "Reuse the explicitly accepted original delivery", Tasks: []dto.TeamPlannedTask{{TaskKey: "reuse", RoleKey: model.TeamRoleMainProgram, Goal: "Continue from the accepted source", InputRefs: []string{ref}, InputBindings: []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: ref}}, AcceptanceCriteria: []string{"Preserve the already accepted result"}, AllowedTools: []string{"exec"}, MaxModelSteps: 1}}}
}

func submitAcceptedSourcePlanReceipt(t *testing.T, f *acceptedSourceFixture, candidate *model.TeamHandoffCandidate) *dto.TeamContextReceipt {
	t.Helper()
	base, err := f.contexts.Read(context.Background(), f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = base.ID, base.Digest
	envelope.IdempotencyKey = "accepted-plan-" + candidate.ID
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	return receipt
}

func TestTeamAcceptedSourceActualAcceptanceAndHistoricalRead(t *testing.T) {
	f := newAcceptedSourceFixture(t)
	source, bundle, row, err := readTeamAcceptedSource(f.s.DB, f.run, f.source.ID)
	require.NoError(t, err)
	assert.Equal(t, f.source, *source)
	assert.Equal(t, f.bundle, *row)
	assert.Equal(t, f.bundle.InputSnapshotID, bundle.InputSnapshotID)
	assert.NotEqual(t, f.run.InputSnapshotID, bundle.InputSnapshotID)
	_, _, err = readTeamBundle(f.s.DB, f.run, f.source)
	requireTeamContextError(t, err, "team_role_bundle_conflict")
	_, err = f.s.IssueGrant(context.Background(), f.owner, f.run.ID, f.source.ID, f.run.ClientInstanceID)
	require.Error(t, err, "historical read does not renew execution authority")

	plan := acceptedSourcePlan(f)
	candidate, err := f.s.ProposePlan(context.Background(), f.owner, f.run.ID, f.run.Version, plan)
	require.NoError(t, err)
	receipt := submitAcceptedSourcePlanReceipt(t, f, candidate)
	require.NoError(t, f.s.AcceptPlan(context.Background(), f.owner, f.run.ID, candidate.ID, candidate.CommitID, receipt.SnapshotID))
	var consumer model.TeamTask
	require.NoError(t, f.s.DB.First(&consumer, "run_id = ? AND plan_version = ? AND task_key = ?", f.run.ID, f.run.Version, "reuse").Error)
	_, actualRow, err := readTeamAcceptedSourceBundle(f.s.DB, f.run, consumer, f.source)
	require.NoError(t, err)
	assert.Equal(t, f.bundle, *actualRow)
	prepared, err := f.s.PrepareRoleBundleFromPlan(context.Background(), f.owner, f.run.ID, consumer.ID, "accepted-quote", time.Now().Unix()+3600)
	require.NoError(t, err)
	matched := false
	for _, input := range prepared.Inputs {
		if input.Key == "source_code" {
			matched = true
			assert.Equal(t, "accepted:"+f.source.ID, input.Source)
			assert.Equal(t, "loaded", input.State)
			assert.Equal(t, string(f.source.ResultJSON), input.Body)
		}
	}
	assert.True(t, matched)
	targets, err := f.s.prepareReviewTargets(context.Background(), f.run, consumer)
	require.NoError(t, err)
	assert.Empty(t, targets, "accepted sources do not become pending independent reviews")
	var afterSource model.TeamTask
	var afterSubmission model.TeamRoleSubmission
	var afterBundle model.TeamRoleBundleRecord
	var afterAcceptance model.TeamSemanticAcceptance
	require.NoError(t, f.s.DB.First(&afterSource, "id = ?", f.source.ID).Error)
	require.NoError(t, f.s.DB.First(&afterSubmission, "id = ?", f.submission.ID).Error)
	require.NoError(t, f.s.DB.First(&afterBundle, "id = ?", f.bundle.ID).Error)
	require.NoError(t, f.s.DB.First(&afterAcceptance, "id = ?", f.acceptance.ID).Error)
	assert.Equal(t, f.source, afterSource)
	assert.Equal(t, f.submission, afterSubmission)
	assert.Equal(t, f.bundle, afterBundle)
	assert.Equal(t, f.acceptance, afterAcceptance)
}

func TestTeamAcceptedSourceRejectsForeignScopeAndNonhistoricalVersion(t *testing.T) {
	f := newAcceptedSourceFixture(t)
	for _, tc := range []struct {
		name string
		edit func(*model.TeamRun)
	}{
		{"run", func(r *model.TeamRun) { r.ID = common.GetUUID() }},
		{"owner", func(r *model.TeamRun) { r.OwnerKey = teamScopeKey(2, "other") }},
		{"user", func(r *model.TeamRun) { r.UserID++ }},
		{"answer_user", func(r *model.TeamRun) { r.AnswerUserID += "-other" }},
		{"team", func(r *model.TeamRun) { r.TeamID++ }},
		{"project", func(r *model.TeamRun) { r.ProjectID = common.GetUUID() }},
		{"session", func(r *model.TeamRun) { r.SessionID += "-other" }},
		{"binding", func(r *model.TeamRun) { r.BindingID = common.GetUUID() }},
		{"workspace", func(r *model.TeamRun) { r.WorkspaceID += "-other" }},
		{"workspace_epoch", func(r *model.TeamRun) { r.WorkspaceEpoch += "-other" }},
		{"client", func(r *model.TeamRun) { r.ClientInstanceID += "-other" }},
		{"same_plan_version", func(r *model.TeamRun) { r.Version = f.source.PlanVersion }},
		{"future_source_epoch", func(r *model.TeamRun) { r.WorkerEpoch = f.source.WorkerEpoch - 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := f.run
			tc.edit(&run)
			_, _, _, err := readTeamAcceptedSource(f.s.DB, run, f.source.ID)
			requireTeamContextError(t, err, "team_accepted_source_invalid")
		})
	}
}

func TestTeamAcceptedSourceRequiresOriginalProof(t *testing.T) {
	f := newAcceptedSourceFixture(t)
	for _, tc := range []struct {
		name string
		edit func(*gorm.DB) error
	}{
		{"locally_committed_only", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamRoleSubmission{}).Where("id = ?", f.submission.ID).Update("state", "locally_committed").Error
		}},
		{"succeeded_flag_only", func(tx *gorm.DB) error {
			return tx.Delete(&model.TeamSemanticAcceptance{}, "id = ?", f.acceptance.ID).Error
		}},
		{"not_independently_accepted", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("state", "handed_off").Error
		}},
		{"bundle_bytes_changed", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ?", f.bundle.ID).Update("content", `{}`).Error
		}},
		{"bundle_epoch_changed", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamRoleBundleRecord{}).Where("id = ?", f.bundle.ID).Update("worker_epoch", f.bundle.WorkerEpoch+1).Error
		}},
		{"receipt_missing", func(tx *gorm.DB) error {
			return tx.Delete(&model.TeamContextReceipt{}, "id = ?", f.bundle.InputSnapshotID).Error
		}},
		{"receipt_mirror_changed", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamContextReceipt{}).Where("id = ?", f.bundle.InputSnapshotID).Update("envelope_json", `{}`).Error
		}},
		{"source_spec_changed", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("specification", `{}`).Error
		}},
		{"source_result_changed", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).Update("result_json", `{}`).Error
		}},
		{"original_plan_unaccepted", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND run_version = ? AND kind = ?", f.run.ID, f.source.PlanVersion, "plan").Update("state", "proposed").Error
		}},
		{"local_ack_missing", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamHandoffCandidate{}).Where("id = ?", f.submission.CandidateID).Update("committed_receipt_id", "").Error
		}},
		{"local_ack_receipt_missing", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamHandoffCandidate{}).Where("id = ?", f.submission.CandidateID).Update("committed_receipt_id", common.GetUUID()).Error
		}},
		{"local_ack_points_to_input", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamHandoffCandidate{}).Where("id = ?", f.submission.CandidateID).Update("committed_receipt_id", f.bundle.InputSnapshotID).Error
		}},
		{"fake_acceptance_bytes", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamSemanticAcceptance{}).Where("id = ?", f.acceptance.ID).Update("evidence_json", `{}`).Error
		}},
		{"self_acceptance", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamSemanticAcceptance{}).Where("id = ?", f.acceptance.ID).Update("review_task_id", f.source.ID).Error
		}},
		{"review_terminal_missing", func(tx *gorm.DB) error {
			return tx.Model(&model.TeamModelStep{}).Where("id = ?", f.acceptance.ModelStepID).Update("state", "unknown").Error
		}},
		{"review_edge_missing", func(tx *gorm.DB) error {
			return tx.Delete(&model.TeamTaskDependency{}, "run_id = ? AND task_id = ? AND depends_on_id = ?", f.run.ID, f.acceptance.ReviewTaskID, f.source.ID).Error
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tx := f.s.DB.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			require.NoError(t, tc.edit(tx))
			_, _, _, err := readTeamAcceptedSource(tx, f.run, f.source.ID)
			requireTeamContextError(t, err, "team_accepted_source_invalid")
		})
	}
}

func TestTeamAcceptedSourceBundleRequiresExactCurrentAssignment(t *testing.T) {
	f := newAcceptedSourceFixture(t)
	plan := acceptedSourcePlan(f)
	body, err := common.Marshal(plan.Tasks[0])
	require.NoError(t, err)
	consumer := model.TeamTask{ID: common.GetUUID(), RunID: f.run.ID, PlanVersion: f.run.Version, WorkerEpoch: f.run.WorkerEpoch, Specification: model.TeamDocument(body)}
	for _, tc := range []struct {
		name string
		edit func(*model.TeamTask, *model.TeamTask, *dto.TeamPlannedTask)
		edge bool
	}{
		{"valid_read", func(*model.TeamTask, *model.TeamTask, *dto.TeamPlannedTask) {}, true},
		{"no_edge", func(*model.TeamTask, *model.TeamTask, *dto.TeamPlannedTask) {}, false},
		{"consumer_run", func(c, _ *model.TeamTask, _ *dto.TeamPlannedTask) { c.RunID = common.GetUUID() }, true},
		{"source_run", func(_, s *model.TeamTask, _ *dto.TeamPlannedTask) { s.RunID = common.GetUUID() }, true},
		{"self_read", func(c, s *model.TeamTask, _ *dto.TeamPlannedTask) { c.ID = s.ID }, true},
		{"old_consumer_plan", func(c, _ *model.TeamTask, _ *dto.TeamPlannedTask) { c.PlanVersion-- }, true},
		{"old_consumer_epoch", func(c, _ *model.TeamTask, _ *dto.TeamPlannedTask) { c.WorkerEpoch-- }, true},
		{"no_input_ref", func(_, _ *model.TeamTask, s *dto.TeamPlannedTask) { s.InputRefs = nil }, true},
		{"no_semantic_binding", func(_, _ *model.TeamTask, s *dto.TeamPlannedTask) { s.InputBindings = nil }, true},
		{"same_task_key_not_exact_id", func(_, _ *model.TeamTask, s *dto.TeamPlannedTask) {
			s.InputRefs = []string{"accepted:" + f.source.TaskKey}
			s.InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: s.InputRefs[0]}}
		}, true},
		{"continuation_is_not_accepted", func(_, _ *model.TeamTask, s *dto.TeamPlannedTask) {
			s.InputRefs = []string{"continuation:" + f.source.ID}
			s.InputBindings = []dto.TeamPlannedInputBinding{{Key: "source_code", Ref: s.InputRefs[0]}}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, source := consumer, f.source
			var spec dto.TeamPlannedTask
			require.NoError(t, common.Unmarshal(body, &spec))
			tc.edit(&c, &source, &spec)
			encoded, e := common.Marshal(spec)
			require.NoError(t, e)
			c.Specification = model.TeamDocument(encoded)
			tx := f.s.DB.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			if tc.edge {
				require.NoError(t, tx.Create(&model.TeamTaskDependency{RunID: f.run.ID, TaskID: c.ID, DependsOnID: f.source.ID}).Error)
			}
			_, row, e := readTeamAcceptedSourceBundle(tx, f.run, c, source)
			if tc.name == "valid_read" {
				require.NoError(t, e)
				assert.Equal(t, f.bundle, *row)
			} else {
				requireTeamContextError(t, e, "team_accepted_source_invalid")
			}
		})
	}
}

func TestTeamAcceptedSourcePlanRevalidatesAtLocalACK(t *testing.T) {
	for _, changeAfterProposal := range []bool{false, true} {
		name := "invalid_at_proposal"
		if changeAfterProposal {
			name = "proof_changes_before_ack"
		}
		t.Run(name, func(t *testing.T) {
			f := newAcceptedSourceFixture(t)
			plan := acceptedSourcePlan(f)
			if !changeAfterProposal {
				require.NoError(t, f.s.DB.Delete(&model.TeamSemanticAcceptance{}, "id = ?", f.acceptance.ID).Error)
				_, err := f.s.ProposePlan(context.Background(), f.owner, f.run.ID, f.run.Version, plan)
				requireTeamContextError(t, err, "team_accepted_source_invalid")
				var n int64
				require.NoError(t, f.s.DB.Model(&model.TeamHandoffCandidate{}).Where("run_id = ? AND run_version = ?", f.run.ID, f.run.Version).Count(&n).Error)
				assert.Zero(t, n)
				return
			}
			candidate, err := f.s.ProposePlan(context.Background(), f.owner, f.run.ID, f.run.Version, plan)
			require.NoError(t, err)
			receipt := submitAcceptedSourcePlanReceipt(t, f, candidate)
			require.NoError(t, f.s.DB.Model(&model.TeamRoleBundleRecord{}).Where("id = ?", f.bundle.ID).Update("content", `{}`).Error)
			err = f.s.AcceptPlan(context.Background(), f.owner, f.run.ID, candidate.ID, candidate.CommitID, receipt.SnapshotID)
			requireTeamContextError(t, err, "team_accepted_source_invalid")
			var n int64
			require.NoError(t, f.s.DB.Model(&model.TeamTask{}).Where("run_id = ? AND plan_version = ?", f.run.ID, f.run.Version).Count(&n).Error)
			assert.Zero(t, n, "failed source validation rolls back newly allocated tasks")
			var stored model.TeamHandoffCandidate
			require.NoError(t, f.s.DB.First(&stored, "id = ?", candidate.ID).Error)
			assert.Equal(t, "proposed", stored.State)
			assert.Empty(t, stored.CommittedReceiptID, "real local write is not falsely accepted by the server")
		})
	}
}

func TestTeamAcceptedSourcePlannerAdvertisesVerifiedOriginalID(t *testing.T) {
	for _, valid := range []bool{true, false} {
		name := "verified"
		if !valid {
			name = "succeeded_without_acceptance"
		}
		t.Run(name, func(t *testing.T) {
			f := newAcceptedSourceFixture(t)
			require.NoError(t, f.s.DB.AutoMigrate(&model.TeamPlannerAttempt{}))
			if !valid {
				require.NoError(t, f.s.DB.Delete(&model.TeamSemanticAcceptance{}, "id = ?", f.acceptance.ID).Error)
			}
			attempt, _, err := (TeamPlannerService{DB: f.s.DB}).Prepare(context.Background(), f.owner, f.run.ID, "accepted-planner")
			require.NoError(t, err)
			var request struct {
				Instructions string `json:"instructions"`
				Input        []struct {
					Content string `json:"content"`
				} `json:"input"`
			}
			require.NoError(t, common.Unmarshal([]byte(attempt.RequestJSON), &request))
			require.Len(t, request.Input, 1)
			var view struct {
				Accepted []struct {
					Ref      string `json:"ref"`
					TaskID   string `json:"task_id"`
					Snapshot string `json:"input_snapshot_id"`
					Digest   string `json:"bundle_digest"`
				} `json:"accepted_sources"`
			}
			require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
			if valid {
				require.Len(t, view.Accepted, 1)
				assert.Equal(t, "accepted:"+f.source.ID, view.Accepted[0].Ref)
				assert.Equal(t, f.source.ID, view.Accepted[0].TaskID)
				assert.Equal(t, f.bundle.InputSnapshotID, view.Accepted[0].Snapshot)
				assert.Equal(t, f.bundle.Digest, view.Accepted[0].Digest)
			} else {
				assert.Empty(t, view.Accepted)
			}
			assert.True(t, strings.Contains(request.Instructions, "read-only original deliveries"))
		})
	}
}
