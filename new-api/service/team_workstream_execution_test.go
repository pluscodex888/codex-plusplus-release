package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Exercise the actual intake planner and grant services. Only the intentional
// source mutations below bypass an API, to isolate one fence at a time.
func teamWorkstreamExecutionFixture(t *testing.T) (teamWorkstreamFixture, model.TeamRun, model.TeamTask) {
	t.Helper()
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	planner, attempt, intake := startTeamIntakePlanner(t, f)
	plan := dto.TeamPlan{Version: 1, Action: "continue", Summary: "Inspect the requested side material and report the actual findings.",
		Intent:        &dto.TeamPlanIntent{Kind: "side_task", Confidence: "medium", Summary: "Inspect the side material", EvidenceRefs: []string{"turn:" + intake.LatestTurnID, "context:" + intake.SourceReceiptID}},
		AssistantWork: &dto.TeamAssistantWork{AllowedTools: []string{"exec"}, WritePaths: []string{"side-notes"}}, Tasks: []dto.TeamPlannedTask{}}
	require.NoError(t, planner.BeginSend(ctx, *attempt))
	require.NoError(t, planner.Finish(ctx, *attempt, teamIntakeResponseForPlan(t, plan), true, true, 120))
	require.NoError(t, planner.ProposeStored(ctx, f.owner, *attempt))
	run, err := f.runs.Read(ctx, f.owner, intake.ID)
	require.NoError(t, err)
	require.Equal(t, "running", run.State)
	var task model.TeamTask
	require.NoError(t, f.runs.DB.Where("run_id = ? AND state = ?", run.ID, "ready").First(&task).Error)
	require.Equal(t, model.TeamRoleAssistant, task.RoleKey)
	bundle, err := f.runs.FreezeRoleBundle(ctx, f.owner, TeamRoleBundleInput{Run: *run, Task: task, ActivityKind: "discovery",
		AcceptanceIDs: []string{"assistant-side:complete"}, NextAction: "inspect_the_side_material", QuoteRef: "fixture-side-quote", Deadline: time.Now().Unix() + 3600})
	require.NoError(t, err)
	require.True(t, bundle.Ready)
	f.assertPrimaryUnchanged(t)
	return f, *run, task
}

func issueTeamWorkstreamExecutionGrant(t *testing.T, f teamWorkstreamFixture, run model.TeamRun, task model.TeamTask) *dto.TeamExecutionGrant {
	t.Helper()
	grant, err := f.runs.IssueGrant(context.Background(), f.owner, run.ID, task.ID, run.ClientInstanceID)
	require.NoError(t, err)
	return grant
}

func validateTeamWorkstreamExecutionGrant(f teamWorkstreamFixture, grant *dto.TeamExecutionGrant) error {
	return f.runs.DB.Transaction(func(tx *gorm.DB) error {
		_, _, _, err := validateTeamGrantTx(tx, f.owner, grant.GrantID, grant.Token, grant.ClientInstanceID)
		return err
	})
}

func TestTeamWorkstreamExecutionSourceChangesFenceAllGrantEntrypoints(t *testing.T) {
	for _, stage := range []string{"issue", "validate", "renew"} {
		for _, changed := range []string{"version", "worker_epoch", "goal_anchor_digest", "cancel"} {
			t.Run(stage+"/"+changed, func(t *testing.T) {
				f, run, task := teamWorkstreamExecutionFixture(t)
				ctx := context.Background()
				var grant *dto.TeamExecutionGrant
				if stage != "issue" {
					grant = issueTeamWorkstreamExecutionGrant(t, f, run, task)
				}
				expected := "team_intent_stale"
				if changed == "cancel" {
					require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
					expected = "team_run_stopping"
				} else {
					var value any
					switch changed {
					case "version":
						value = f.parent.Version + 1
					case "worker_epoch":
						value = f.parent.WorkerEpoch + 1
					case "goal_anchor_digest":
						value = TeamBytesDigest([]byte("an amended primary objective"))
					}
					require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update(changed, value).Error)
				}
				var err error
				switch stage {
				case "issue":
					_, err = f.runs.IssueGrant(ctx, f.owner, run.ID, task.ID, run.ClientInstanceID)
				case "validate":
					err = validateTeamWorkstreamExecutionGrant(f, grant)
				case "renew":
					_, err = f.runs.RenewGrant(ctx, f.owner, run.ID, grant.GrantID, grant.Token, run.ClientInstanceID)
				}
				requireTeamContextError(t, err, expected)
				current, err := f.runs.Read(ctx, f.owner, run.ID)
				require.NoError(t, err)
				assert.Equal(t, run.StartedModelSteps, current.StartedModelSteps)
				assert.Equal(t, run.SettledQuota, current.SettledQuota)
				assert.Equal(t, run.ReservedQuota, current.ReservedQuota)
				if stage == "issue" {
					var grants int64
					require.NoError(t, f.runs.DB.Model(&model.TeamGrant{}).Where("run_id = ?", run.ID).Count(&grants).Error)
					assert.Zero(t, grants)
				}
			})
		}
	}
}

func TestTeamWorkstreamExecutionRejectsStoppedParentWithoutVersionChange(t *testing.T) {
	for _, state := range []string{"paused", "cancel_requested", "canceled", "completed", "failed", "awaiting_quiescence"} {
		t.Run(state, func(t *testing.T) {
			f, run, task := teamWorkstreamExecutionFixture(t)
			grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
			require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("state", state).Error)
			requireTeamContextError(t, validateTeamWorkstreamExecutionGrant(f, grant), "team_run_stopping")
			_, err := f.runs.RenewGrant(context.Background(), f.owner, run.ID, grant.GrantID, grant.Token, run.ClientInstanceID)
			requireTeamContextError(t, err, "team_run_stopping")
		})
	}
}

func TestTeamWorkstreamExecutionKeepsIndependentContextThroughPrimaryHandoff(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	// Publish another valid primary context receipt without changing the
	// accepted objective, worker epoch or source version.
	previous, err := f.contexts.Read(ctx, f.owner, f.parent.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(previous.EnvelopeJSON), &envelope))
	envelope.ClientTurnID, envelope.IdempotencyKey = "ordinary-handoff", "ordinary-handoff-context"
	envelope.BaseContextReceiptID, envelope.BaseDigest = previous.ID, previous.Digest
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: previous.ID}
	receipt, err := f.contexts.Submit(ctx, f.owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NotEqual(t, previous.ID, receipt.SnapshotID)
	require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("input_snapshot_id", receipt.SnapshotID).Error)
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	require.NoError(t, validateTeamWorkstreamExecutionGrant(f, grant))
	_, err = f.runs.RenewGrant(ctx, f.owner, run.ID, grant.GrantID, grant.Token, run.ClientInstanceID)
	require.NoError(t, err)
	current, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.Equal(t, run.InputSnapshotID, current.InputSnapshotID)
	assert.Equal(t, run.SourceReceiptID, current.SourceReceiptID)
	assert.NotEqual(t, receipt.SnapshotID, current.InputSnapshotID)
}

func TestTeamWorkstreamExecutionRejectsChangedScopeAndRevokedGrant(t *testing.T) {
	for _, changed := range []string{"project_id", "session_id", "workspace_id", "workspace_epoch", "binding_id", "source_run_id", "source_answer_owner", "revoked", "wrong_owner"} {
		t.Run(changed, func(t *testing.T) {
			f, run, task := teamWorkstreamExecutionFixture(t)
			grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
			expected := "team_workstream_scope_mismatch"
			switch changed {
			case "revoked":
				require.NoError(t, f.runs.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("state", "revoked").Error)
				expected = "team_grant_denied"
			case "wrong_owner":
				f.owner.AnswerUserID = "unrelated-answer-user"
				expected = "team_grant_denied"
			case "source_answer_owner":
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("answer_user_id", "other-source-owner").Error)
			default:
				value := "different-scope"
				if changed == "binding_id" {
					value = f.parent.BindingID
				}
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update(changed, value).Error)
			}
			requireTeamContextError(t, validateTeamWorkstreamExecutionGrant(f, grant), expected)
		})
	}
}

func TestTeamWorkstreamExecutionStopPreventsNewWorkButKeepsExecutedFacts(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	request := []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"},"input":"inspect side material"}`)
	step, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-sent-before-stop", request, 200)
	require.NoError(t, err)
	require.NoError(t, f.runs.BeginModelSend(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, step.ID))
	operation, err := f.runs.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-tool-before-stop", "exec", []byte(`{"cmd":"inspect side material"}`))
	require.NoError(t, err)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	_, err = f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-after-stop", request, 200)
	requireTeamContextError(t, err, "team_run_stopping")
	_, err = f.runs.AdmitToolOperation(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-tool-after-stop", "exec", []byte(`{}`))
	requireTeamContextError(t, err, "team_run_stopping")
	toolResult := []byte(`{"exit_code":0,"stdout":"actual side inspection result"}`)
	require.NoError(t, f.runs.RecordToolResult(ctx, f.owner, operation.ID, run.ClientInstanceID, toolResult, "completed"))
	require.NoError(t, f.runs.RecordToolResult(ctx, f.owner, operation.ID, run.ClientInstanceID, toolResult, "completed"))
	response := []byte(`{"status":"completed","output":[]}`)
	require.NoError(t, f.runs.FinishModelStep(ctx, f.owner, step.ID, response, true, "completed", 90))
	require.NoError(t, f.runs.FinishModelStep(ctx, f.owner, step.ID, response, true, "completed", 90))
	var storedStep model.TeamModelStep
	var storedOperation model.TeamToolOperation
	require.NoError(t, f.runs.DB.Where("id = ?", step.ID).First(&storedStep).Error)
	require.NoError(t, f.runs.DB.Where("id = ?", operation.ID).First(&storedOperation).Error)
	assert.EqualValues(t, 90, storedStep.ActualQuota)
	assert.Equal(t, "completed", storedOperation.State)
	assert.JSONEq(t, string(toolResult), string(storedOperation.ResultJSON))
	current, err := f.runs.Read(ctx, f.owner, run.ID)
	require.NoError(t, err)
	assert.EqualValues(t, run.SettledQuota+90, current.SettledQuota)
	assert.Zero(t, current.ReservedQuota)
	assert.Equal(t, run.StartedModelSteps+1, current.StartedModelSteps)
	var afterStopSteps, afterStopOperations int64
	require.NoError(t, f.runs.DB.Model(&model.TeamModelStep{}).Where("run_id = ? AND idempotency_key = ?", run.ID, "side-after-stop").Count(&afterStopSteps).Error)
	require.NoError(t, f.runs.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND operation_key = ?", run.ID, "side-tool-after-stop").Count(&afterStopOperations).Error)
	assert.Zero(t, afterStopSteps)
	assert.Zero(t, afterStopOperations)
}

func TestTeamWorkstreamExecutionStopBeforeWireSendReleasesProvedUnsentReservation(t *testing.T) {
	f, run, task := teamWorkstreamExecutionFixture(t)
	ctx := context.Background()
	grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
	step, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "side-reserved-before-stop", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
	require.NoError(t, err)
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	err = f.runs.BeginModelSend(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, step.ID)
	requireTeamContextError(t, err, "team_run_stopping")
	var stored model.TeamModelStep
	require.NoError(t, f.runs.DB.Where("id = ?", step.ID).First(&stored).Error)
	assert.Equal(t, "canceled", stored.State)
	assert.Zero(t, stored.ReservedQuota)
	assert.Zero(t, stored.ActualQuota)
}

func TestTeamWorkstreamReportedRunRetainsFactsAfterSourceStopOrAmendment(t *testing.T) {
	for _, changed := range []string{"cancel", "paused", "completed", "failed", "awaiting_quiescence", "version", "worker_epoch", "goal_anchor_digest"} {
		t.Run(changed, func(t *testing.T) {
			f, run, task := teamWorkstreamExecutionFixture(t)
			ctx := context.Background()
			grant := issueTeamWorkstreamExecutionGrant(t, f, run, task)
			step, err := f.runs.ReserveModelStep(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, "before-source-change", []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"}}`), 200)
			require.NoError(t, err)
			require.NoError(t, f.runs.BeginModelSend(ctx, f.owner, grant.GrantID, grant.Token, run.ClientInstanceID, step.ID))
			response := []byte(`{"status":"completed","output":[]}`)
			require.NoError(t, f.runs.FinishModelStep(ctx, f.owner, step.ID, response, true, "completed", 90))
			expected := "team_run_stopping"
			switch changed {
			case "cancel":
				require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
			case "version", "worker_epoch", "goal_anchor_digest":
				expected = "team_intent_stale"
				var value any
				switch changed {
				case "version":
					value = f.parent.Version + 1
				case "worker_epoch":
					value = f.parent.WorkerEpoch + 1
				case "goal_anchor_digest":
					value = TeamBytesDigest([]byte("revised primary objective"))
				}
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update(changed, value).Error)
			default:
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("state", changed).Error)
			}
			before, err := f.runs.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			require.NoError(t, f.runs.DB.Transaction(func(tx *gorm.DB) error {
				reported, sourceAllowed, err := lockTeamReportedRun(tx, run.OwnerKey, run.ID)
				require.NoError(t, err)
				require.NotNil(t, reported)
				assert.False(t, sourceAllowed, "existing facts cannot authorize resumed execution")
				assert.Equal(t, *before, *reported)
				return nil
			}))
			// Reporting permission is not reusable as a grant: the existing
			// paid-send admission still rejects the same source state.
			requireTeamContextError(t, validateTeamWorkstreamExecutionGrant(f, grant), expected)
			var recorded model.TeamModelStep
			require.NoError(t, f.runs.DB.Where("id = ?", step.ID).First(&recorded).Error)
			assert.Equal(t, "completed", recorded.State)
			assert.JSONEq(t, string(response), string(recorded.ResponseJSON))
			assert.EqualValues(t, 90, recorded.ActualQuota)
			current, err := f.runs.Read(ctx, f.owner, run.ID)
			require.NoError(t, err)
			assert.Equal(t, *before, *current, "the reporting lock cannot alter history or restart the run")
		})
	}
}

func TestTeamWorkstreamReportedRunStillEnforcesImmutableOwnerAndScope(t *testing.T) {
	for _, changed := range []string{"owner", "source_run_id", "session_id", "primary_binding"} {
		t.Run(changed, func(t *testing.T) {
			f, run, _ := teamWorkstreamExecutionFixture(t)
			ownerKey := run.OwnerKey
			switch changed {
			case "owner":
				ownerKey = teamScopeKey(f.owner.UserID, "different-user")
			case "primary_binding":
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("binding_id", f.parent.BindingID).Error)
			default:
				require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update(changed, "different-source").Error)
			}
			err := f.runs.DB.Transaction(func(tx *gorm.DB) error {
				reported, sourceAllowed, err := lockTeamReportedRun(tx, ownerKey, run.ID)
				assert.Nil(t, reported)
				assert.False(t, sourceAllowed)
				return err
			})
			if changed == "owner" {
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			} else {
				requireTeamContextError(t, err, "team_workstream_scope_mismatch")
			}
		})
	}
}

func TestTeamWorkstreamReportedRunAllowsCurrentSourceAndKeepsOrdinarySemantics(t *testing.T) {
	f, run, _ := teamWorkstreamExecutionFixture(t)
	for _, state := range []string{"planning", "running", "awaiting_client_commit", "awaiting_user"} {
		require.NoError(t, f.runs.DB.Model(&model.TeamRun{}).Where("id = ?", f.parent.ID).Update("state", state).Error)
		require.NoError(t, f.runs.DB.Transaction(func(tx *gorm.DB) error {
			reported, sourceAllowed, err := lockTeamReportedRun(tx, run.OwnerKey, run.ID)
			require.NoError(t, err)
			assert.True(t, sourceAllowed)
			assert.Equal(t, run.ID, reported.ID)
			return nil
		}))
	}
	// Primary runs do not have a parent source fence. Their callers retain
	// the existing own-state and grant checks, rather than this helper
	// inventing a new ordinary execution policy.
	require.NoError(t, f.runs.Cancel(context.Background(), f.owner, f.parent.ID))
	require.NoError(t, f.runs.DB.Transaction(func(tx *gorm.DB) error {
		reported, sourceAllowed, err := lockTeamReportedRun(tx, f.parent.OwnerKey, f.parent.ID)
		require.NoError(t, err)
		assert.True(t, sourceAllowed)
		assert.Equal(t, "cancel_requested", reported.State)
		return nil
	}))
}
