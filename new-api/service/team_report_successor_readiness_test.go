package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamReportSuccessorReadinessOwnsUnsentBoundary(t *testing.T) {
	f, q, grant, _, failed := unsentSuccessorFixture(t)
	s := f.o.Service
	owner := f.o.Authorization.Owner
	read := func() (*TeamReportSuccessorReadiness, error) {
		return s.ReadReportSuccessorReadiness(t.Context(), owner, grant.RunID, grant.TaskID, q.CorrectionID)
	}
	var before model.TeamRun
	require.NoError(t, s.DB.First(&before, "id=?", grant.RunID).Error)
	first, err := read()
	require.NoError(t, err)
	require.Equal(t, "failed_unsent", first.State)
	require.Equal(t, before.StartedModelSteps, first.RunStartedModelSteps)
	second, err := read()
	require.NoError(t, err)
	require.Equal(t, first, second)
	var after model.TeamRun
	require.NoError(t, s.DB.First(&after, "id=?", grant.RunID).Error)
	require.Equal(t, before, after, "observation cannot reset counters or create an event")
	_, err = s.ReadReportSuccessorReadiness(t.Context(), TeamOwner{}, grant.RunID, grant.TaskID, q.CorrectionID)
	require.Error(t, err)
	_, err = s.ReadReportSuccessorReadiness(t.Context(), owner, grant.RunID, "other-task", q.CorrectionID)
	require.Error(t, err)
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id=?", failed.Step.ID).Update("sent_at", 1).Error)
	_, err = read()
	require.Error(t, err, "a historical send cannot become a safe unsent retry")
	require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id=?", failed.Step.ID).Update("sent_at", 0).Error)
	next, err := callSuccessor(t, f, q, strings.Repeat("e5", 32))
	require.NoError(t, err)
	active, err := read()
	require.NoError(t, err)
	require.Equal(t, "active_unreserved", active.State)
	require.Equal(t, first.RunStartedModelSteps, active.RunStartedModelSteps)
	require.Equal(t, first.TaskStartedModelSteps, active.TaskStartedModelSteps)
	require.Equal(t, next.ReportCorrectionSuccessor.ID, active.SuccessorID)
}
