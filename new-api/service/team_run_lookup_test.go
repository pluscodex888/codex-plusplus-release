package service

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamRunLookupRecoversFrozenSideReceiptWithoutEffects(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	request := f.request(t, "lookup-side")
	_, err := f.runs.LookupStart(ctx, f.owner, request)
	requireTeamContextError(t, err, "team_run_not_found")
	accepted, err := f.runs.Start(ctx, f.owner, request)
	require.NoError(t, err)
	before, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	for i := 0; i < 2; i++ {
		found, err := f.runs.LookupStart(ctx, f.owner, request)
		require.NoError(t, err)
		assert.Equal(t, accepted, found)
	}
	after, err := f.runs.Read(ctx, f.owner, accepted.RunID)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	var attempts, steps int64
	require.NoError(t, f.runs.DB.Model(&model.TeamPlannerAttempt{}).Where("run_id = ?", accepted.RunID).Count(&attempts).Error)
	require.NoError(t, f.runs.DB.Model(&model.TeamModelStep{}).Where("run_id = ?", accepted.RunID).Count(&steps).Error)
	assert.Zero(t, attempts)
	assert.Zero(t, steps)
	f.assertPrimaryUnchanged(t)
	// Recovery remains a read after normal execution has been disabled/stopped.
	require.NoError(t, f.runs.Cancel(ctx, f.owner, f.parent.ID))
	t.Setenv("TEAM_EXECUTION_ENABLED", "false")
	t.Setenv("TEAM_WORKSTREAM_ENABLED", "false")
	found, err := f.runs.LookupStart(ctx, f.owner, request)
	require.NoError(t, err)
	assert.Equal(t, accepted.RunID, found.RunID)
	assert.Equal(t, "needs_rebase", found.State)
}

func TestTeamRunLookupRequiresOriginalBodyAndOwner(t *testing.T) {
	f := newTeamWorkstreamFixture(t)
	ctx := context.Background()
	request := f.request(t, "lookup-identity")
	_, err := f.runs.Start(ctx, f.owner, request)
	require.NoError(t, err)
	for _, owner := range []TeamOwner{{UserID: f.owner.UserID + 1, AnswerUserID: f.owner.AnswerUserID}, {UserID: f.owner.UserID, AnswerUserID: f.owner.AnswerUserID + "-other"}} {
		_, err := f.runs.LookupStart(ctx, owner, request)
		requireTeamContextError(t, err, "team_context_not_found")
	}
	changed := request
	changed.Input = json.RawMessage(`"different side request"`)
	_, err = f.runs.LookupStart(ctx, f.owner, changed)
	requireTeamContextError(t, err, "team_idempotency_conflict")
	changed = request
	changed.IdempotencyKey += "-other"
	_, err = f.runs.LookupStart(ctx, f.owner, changed)
	requireTeamContextError(t, err, "team_idempotency_conflict")
	changed = request
	changed.ClientTurnID += "-other"
	_, err = f.runs.LookupStart(ctx, f.owner, changed)
	requireTeamContextError(t, err, "team_run_not_found")
	_, err = f.runs.LookupStart(ctx, f.owner, f.request(t, "different-session-turn"))
	requireTeamContextError(t, err, "team_run_not_found")
	f.assertPrimaryUnchanged(t)
}
