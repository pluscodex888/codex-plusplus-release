package service

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTeamInitialDecompositionGrantReplayAndHourlyReservation(t *testing.T) {
	s, _, owner, _, task := initialDecompositionGrantFixture(t)
	ctx := context.Background()
	run, err := s.Read(ctx, owner, task.RunID)
	require.NoError(t, err)
	// Controller preparation is read-only, including a reconnect before send.
	require.NoError(t, s.EnsureExpertClaimForTask(ctx, owner, run.ID, task.ID))
	require.NoError(t, s.EnsureExpertClaimForTask(ctx, owner, run.ID, task.ID))
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Count(&count).Error)
	require.Zero(t, count)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.DB.Create(&model.TeamExpertEscalation{ID: common.GetUUID(), CandidateKey: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, State: "diagnosed", CreatedAt: time.Now().Unix()}).Error)
	}
	dispatch, err := s.EnqueueTaskDispatch(ctx, owner, run.ID, task.ID, "client1", "initial-first", nil)
	require.NoError(t, err)
	token := strings.Repeat("a", 64)
	start := make(chan struct{})
	var wg sync.WaitGroup
	type answer struct {
		grant *dto.TeamExecutionGrant
		err   error
	}
	answers := make(chan answer, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			g, e := s.IssueGrantWithDispatchToken(ctx, owner, run.ID, task.ID, "client1", dispatch.ID, token)
			answers <- answer{g, e}
		}()
	}
	close(start)
	wg.Wait()
	close(answers)
	var grant *dto.TeamExecutionGrant
	for result := range answers {
		if result.err != nil {
			// A racing preparation may observe the task-version CAS. It may only
			// resume by its original token, never admit a second execution.
			var protocol *dto.TeamProtocolError
			require.ErrorAs(t, result.err, &protocol)
			require.Contains(t, []string{"team_role_bundle_conflict", "team_task_not_ready"}, protocol.Code)
			continue
		}
		if grant != nil {
			require.Equal(t, grant.GrantID, result.grant.GrantID)
		}
		grant = result.grant
	}
	require.NotNil(t, grant)
	replayed, err := s.IssueGrantWithDispatchToken(ctx, owner, run.ID, task.ID, "client1", dispatch.ID, token)
	require.NoError(t, err)
	require.Equal(t, grant, replayed)
	_, err = s.RenewGrant(ctx, owner, run.ID, grant.GrantID, token, "client1")
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Where("owner_key = ? AND project_id = ?", run.OwnerKey, run.ProjectID).Count(&count).Error)
	require.EqualValues(t, 3, count)
	require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("task_id = ?", task.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	var claim model.TeamExpertEscalation
	require.NoError(t, s.DB.Where("expert_task_id = ?", task.ID).First(&claim).Error)
	require.Empty(t, claim.IssueID)
	require.Equal(t, teamInitialDecompositionReservation, claim.State)
	limited, err := teamExpertHourlyLimitReached(s.DB, run.OwnerKey, run.ProjectID, time.Now().Unix())
	require.NoError(t, err)
	require.True(t, limited)
	observations, err := s.ReconcileExpertClaimsForRun(ctx, owner, run.ID)
	require.NoError(t, err)
	require.Empty(t, observations, "initial reservation is not an issue claim")
}

func TestTeamInitialDecompositionGrantDeniedDoesNotReserve(t *testing.T) {
	for _, kind := range []string{"hourly", "quote", "route", "epoch", "purpose", "other-task", "grant-write-fails"} {
		t.Run(kind, func(t *testing.T) {
			s, _, owner, _, task := initialDecompositionGrantFixture(t)
			run, err := s.Read(context.Background(), owner, task.RunID)
			require.NoError(t, err)
			switch kind {
			case "hourly":
				for i := 0; i < 3; i++ {
					require.NoError(t, s.DB.Create(&model.TeamExpertEscalation{ID: common.GetUUID(), CandidateKey: common.GetUUID(), OwnerKey: run.OwnerKey, ProjectID: run.ProjectID, CreatedAt: time.Now().Unix()}).Error)
				}
			case "quote":
				require.NoError(t, s.DB.Model(&model.TeamRoleQuote{}).Where("task_id = ?", task.ID).Update("price_digest", strings.Repeat("f", 64)).Error)
			case "route":
				require.NoError(t, s.DB.Model(&model.Ability{}).Where("model = ?", task.Model).Update("enabled", false).Error)
			case "epoch":
				require.NoError(t, s.DB.Model(&task).Update("worker_epoch", task.WorkerEpoch+1).Error)
			case "purpose":
				require.NoError(t, s.DB.Model(&task).Update("purpose", "issue_debug").Error)
			case "other-task":
				other := task
				other.ID, other.TaskKey = common.GetUUID(), "another-initial"
				require.NoError(t, s.DB.Create(&other).Error)
			case "grant-write-fails":
				require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("fail-initial-grant", func(tx *gorm.DB) {
					if tx.Statement.Table == "team_grants" {
						tx.AddError(errors.New("injected grant storage failure"))
					}
				}))
			}
			_, err = s.IssueGrant(context.Background(), owner, run.ID, task.ID, "client1")
			require.Error(t, err)
			if kind == "hourly" {
				requireTeamContextError(t, err, "team_expert_hourly_limit")
			}
			if kind == "purpose" {
				requireTeamContextError(t, err, "team_expert_claim_conflict")
			}
			if kind == "grant-write-fails" {
				require.ErrorContains(t, err, "injected grant storage failure")
			}
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamExpertEscalation{}).Where("expert_task_id = ?", task.ID).Count(&count).Error)
			require.Zero(t, count)
			require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("task_id = ?", task.ID).Count(&count).Error)
			require.Zero(t, count)
		})
	}
}
