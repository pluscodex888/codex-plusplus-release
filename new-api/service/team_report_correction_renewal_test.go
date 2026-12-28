package service

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func expireCorrectionFixture(t *testing.T, f reportCorrectionFixture, grant *dto.TeamExecutionGrant) {
	t.Helper()
	// Test-only historical seed. The API under test never edits these rows.
	now := time.Now().Unix() - 1
	if grant.GrantID == f.grant.GrantID {
		t.Fatal("cannot expire original assignment as a correction")
	}
	var root model.TeamReportCorrection
	require.NoError(t, f.o.Service.DB.First(&root, "id = ?", grant.ReportCorrection.ID).Error)
	if root.GrantID == grant.GrantID {
		require.NoError(t, f.o.Service.DB.Model(&root).Update("deadline", now).Error)
	} else {
		require.NoError(t, f.o.Service.DB.Model(&model.TeamReportCorrectionRenewal{}).Where("grant_id = ?", grant.GrantID).Update("deadline", now).Error)
	}
	require.NoError(t, f.o.Service.DB.Model(&model.TeamGrant{}).Where("id = ?", grant.GrantID).Update("expires_at", now).Error)
}

func resumeCorrectionFixture(f reportCorrectionFixture, previous *dto.TeamExecutionGrant, token string, ctx context.Context) (*dto.TeamExecutionGrant, error) {
	r := f.request
	r.ResumeGrantID, r.ResumeGrantToken = previous.GrantID, previous.Token
	quote := f.quote
	quote.ID = common.GetUUID()
	return f.o.Service.CorrectRoleReport(ctx, f.o.Authorization.Owner, f.grant.RunID, f.grant.TaskID, f.grant.ClientInstanceID, token, TeamBytesDigest(f.body), r, quote)
}

func correctionRelayFixture(t *testing.T, f reportCorrectionFixture, grant *dto.TeamExecutionGrant, key string) *TeamRoleRelay {
	t.Helper()
	meta := f.o.Authorization.Metadata
	meta.GrantID, meta.GrantToken, meta.BundleDigest, meta.ModelStepIdempotencyKey = grant.GrantID, grant.Token, grant.BundleDigest, key
	a, err := f.o.Service.AuthorizeRoleRelay(t.Context(), f.o.Authorization.Owner, meta, []byte(`{"model":"gemini-3.1-pro","input":"same complete history","tools":[]}`))
	require.NoError(t, err)
	return &TeamRoleRelay{Service: f.o.Service, Authorization: a}
}

func TestTeamReportCorrectionRenewalExpiredUnsentConcurrentAndLateToken(t *testing.T) {
	f := makeReportCorrectionFixture(t)
	s, a := f.o.Service, f.o.Authorization
	old, err := f.correct(t)
	require.NoError(t, err)
	late := correctionRelayFixture(t, f, old, "late-old-request")
	expireCorrectionFixture(t, f, old)
	var original model.TeamReportCorrection
	var originalGrant model.TeamGrant
	var originalBundle model.TeamRoleBundleRecord
	require.NoError(t, s.DB.First(&original, "id = ?", old.ReportCorrection.ID).Error)
	require.NoError(t, s.DB.First(&originalGrant, "id = ?", old.GrantID).Error)
	require.NoError(t, s.DB.Where("task_id = ?", a.Task.ID).First(&originalBundle).Error)
	before, err := s.Read(t.Context(), a.Owner, a.Run.ID)
	require.NoError(t, err)
	ctx := designAckValidationContext(t, a.Owner, f.body)
	type result struct {
		grant *dto.TeamExecutionGrant
		err   error
	}
	start, results := make(chan struct{}), make(chan result, 8)
	for i := 0; i < 8; i++ {
		go func() {
			<-start
			g, e := resumeCorrectionFixture(f, old, strings.Repeat("c3", 32), ctx)
			results <- result{g, e}
		}()
	}
	close(start)
	var renewed *dto.TeamExecutionGrant
	for i := 0; i < 8; i++ {
		r := <-results
		require.NoError(t, r.err)
		if renewed == nil {
			renewed = r.grant
		} else {
			assert.Equal(t, renewed.GrantID, r.grant.GrantID)
		}
	}
	require.NotEqual(t, old.GrantID, renewed.GrantID)
	assert.Equal(t, old.ReportCorrection.ID, renewed.ReportCorrection.ID)
	assert.Greater(t, renewed.ReportCorrection.Deadline, original.Deadline)
	assert.LessOrEqual(t, renewed.ReportCorrection.Deadline, time.Now().Unix()+120)
	assert.Empty(t, renewed.AllowedTools)
	assert.Empty(t, renewed.WritePaths)
	_, err = resumeCorrectionFixture(f, old, strings.Repeat("d4", 32), ctx)
	requireTeamContextError(t, err, "team_report_correction_denied")
	_, err = late.Reserve(t.Context(), f.info)
	require.Error(t, err, "old token admitted before expiry must not reserve after renewal")
	_, err = s.RenewGrant(t.Context(), a.Owner, a.Run.ID, renewed.GrantID, renewed.Token, renewed.ClientInstanceID)
	requireTeamContextError(t, err, "team_report_correction_denied")
	var retained model.TeamReportCorrection
	var retainedGrant model.TeamGrant
	var retainedBundle model.TeamRoleBundleRecord
	require.NoError(t, s.DB.First(&retained, "id = ?", original.ID).Error)
	require.NoError(t, s.DB.First(&retainedGrant, "id = ?", originalGrant.ID).Error)
	require.NoError(t, s.DB.First(&retainedBundle, "id = ?", originalBundle.ID).Error)
	assert.Equal(t, original, retained)
	assert.Equal(t, originalGrant, retainedGrant)
	assert.Equal(t, originalBundle, retainedBundle)
	after, err := s.Read(t.Context(), a.Owner, a.Run.ID)
	require.NoError(t, err)
	assert.Equal(t, before.MaxModelSteps, after.MaxModelSteps)
	assert.Equal(t, before.StartedModelSteps, after.StartedModelSteps)
	assert.Equal(t, before.MaxCostQuota, after.MaxCostQuota)
	assert.Equal(t, before.ReservedQuota, after.ReservedQuota)
	assert.Equal(t, before.SettledQuota, after.SettledQuota)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionRenewal{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, s.DB.Model(&model.TeamRoleQuote{}).Count(&count).Error)
	assert.EqualValues(t, 2, count, "concurrent idempotent calls persist one new quote")
	// Competing actual reservation transactions still admit precisely one step
	// across the entire logical correction, not one per lease or HTTP request.
	workers := make([]*TeamRoleRelay, 8)
	for i := range workers {
		workers[i] = correctionRelayFixture(t, f, renewed, fmt.Sprintf("new-%d", i))
	}
	reserveStart, reserveResults := make(chan struct{}), make(chan error, len(workers))
	for _, worker := range workers {
		go func(o *TeamRoleRelay) { <-reserveStart; _, e := o.Reserve(t.Context(), f.info); reserveResults <- e }(worker)
	}
	close(reserveStart)
	succeeded := 0
	for range workers {
		if e := <-reserveResults; e == nil {
			succeeded++
		} else {
			requireTeamContextError(t, e, "team_report_correction_denied")
		}
	}
	assert.Equal(t, 1, succeeded)
	require.NoError(t, teamReportCorrectionSteps(s.DB, original.ID).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionConsumption{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
	replay, err := resumeCorrectionFixture(f, old, strings.Repeat("c3", 32), ctx)
	require.NoError(t, err)
	assert.Equal(t, "consumed", replay.ReportCorrection.State)
	rootReplay, err := f.correct(t)
	require.NoError(t, err)
	assert.Equal(t, "consumed", rootReplay.ReportCorrection.State, "root request observes consumption by any lease")
}

func TestTeamReportCorrectionRenewalRefusesUnprovenOrConsumed(t *testing.T) {
	for _, name := range []string{"not_expired", "no_proof", "wrong_token", "root_revoked", "different_report", "prepared", "reserved", "sent", "unknown", "completed", "failed", "same_task_inflight", "tool_inflight", "task_budget"} {
		t.Run(name, func(t *testing.T) {
			f := makeReportCorrectionFixture(t)
			s, a := f.o.Service, f.o.Authorization
			old, err := f.correct(t)
			require.NoError(t, err)
			if name != "not_expired" {
				expireCorrectionFixture(t, f, old)
			}
			ctx := designAckValidationContext(t, a.Owner, f.body)
			switch name {
			case "no_proof":
				ctx = t.Context()
			case "wrong_token":
				old.Token = strings.Repeat("f6", 32)
			case "root_revoked":
				require.NoError(t, s.DB.Model(&model.TeamGrant{}).Where("id = ?", old.GrantID).Update("state", "revoked").Error)
			case "different_report":
				f.request.RecoveryKey = "changed-logical-recovery"
			case "prepared", "reserved", "sent", "unknown", "completed", "failed":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: a.Task.ID, GrantID: old.GrantID, Sequence: 2, State: name, IdempotencyKey: name}).Error)
			case "same_task_inflight":
				require.NoError(t, s.DB.Create(&model.TeamModelStep{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: a.Task.ID, GrantID: f.grant.GrantID, Sequence: 2, State: "unknown", IdempotencyKey: name}).Error)
			case "tool_inflight":
				require.NoError(t, s.DB.Create(&model.TeamToolOperation{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: a.Task.ID, GrantID: f.grant.GrantID, State: "unknown"}).Error)
			case "task_budget":
				require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", a.Task.ID).Update("max_model_steps", a.Task.StartedModelSteps+1).Error)
			}
			_, err = resumeCorrectionFixture(f, old, strings.Repeat("c3", 32), ctx)
			require.Error(t, err)
			var count int64
			require.NoError(t, s.DB.Model(&model.TeamReportCorrectionRenewal{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamReportCorrectionRenewalChainsWithoutChangingOriginal(t *testing.T) {
	f := makeReportCorrectionFixture(t)
	old, err := f.correct(t)
	require.NoError(t, err)
	expireCorrectionFixture(t, f, old)
	ctx := designAckValidationContext(t, f.o.Authorization.Owner, f.body)
	next, err := resumeCorrectionFixture(f, old, strings.Repeat("c3", 32), ctx)
	require.NoError(t, err)
	expireCorrectionFixture(t, f, next)
	last, err := resumeCorrectionFixture(f, next, strings.Repeat("d4", 32), ctx)
	require.NoError(t, err)
	assert.Equal(t, old.ReportCorrection.ID, last.ReportCorrection.ID)
	assert.NotEqual(t, next.GrantID, last.GrantID)
	_, err = resumeCorrectionFixture(f, next, old.Token, ctx)
	require.Error(t, err, "an older credential must not acquire a successor")
	o := correctionRelayFixture(t, f, last, "only-logical-correction")
	_, err = o.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	expireCorrectionFixture(t, f, last)
	_, err = resumeCorrectionFixture(f, last, strings.Repeat("e5", 32), ctx)
	require.Error(t, err, "any reservation permanently consumes the logical correction")
}

func TestTeamReportCorrectionRenewalDoesNotBlockOtherTaskOrClaimRejectedBudget(t *testing.T) {
	f := makeReportCorrectionFixture(t)
	s, a := f.o.Service, f.o.Authorization
	old, err := f.correct(t)
	require.NoError(t, err)
	expireCorrectionFixture(t, f, old)
	// Other healthy task reservations retain their normal run budget cost;
	// they do not turn this task's explicit zero-send lease request into retry.
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.Run.ID).Update("reserved_quota", 1).Error)
	other := model.TeamModelStep{ID: common.GetUUID(), RunID: a.Run.ID, TaskID: "other-task", GrantID: "other-grant", Sequence: 2, State: "sent", ReservedQuota: 1, IdempotencyKey: "other-work"}
	require.NoError(t, s.DB.Create(&other).Error)
	ctx := designAckValidationContext(t, a.Owner, f.body)
	next, err := resumeCorrectionFixture(f, old, strings.Repeat("c3", 32), ctx)
	require.NoError(t, err)
	var retained model.TeamModelStep
	require.NoError(t, s.DB.First(&retained, "id = ?", other.ID).Error)
	assert.Equal(t, other, retained)
	// Finish that independent fixture activity before ordinary reservation.
	require.NoError(t, s.DB.Model(&other).Update("state", "completed").Error)
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.Run.ID).Update("reserved_quota", 0).Error)
	o := correctionRelayFixture(t, f, next, "budget-denied-no-claim")
	require.NoError(t, s.DB.Model(&model.TeamTask{}).Where("id = ?", a.Task.ID).Update("max_model_steps", 1).Error)
	_, err = o.Reserve(t.Context(), f.info)
	requireTeamContextError(t, err, "team_role_budget_changed")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamReportCorrectionConsumption{}).Count(&count).Error)
	assert.Zero(t, count, "budget refusal cannot leave a logical consumption")
	require.NoError(t, teamReportCorrectionSteps(s.DB, old.ReportCorrection.ID).Count(&count).Error)
	assert.Zero(t, count)
}
