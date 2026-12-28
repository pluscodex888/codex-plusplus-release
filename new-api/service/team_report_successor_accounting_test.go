package service

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func TestTeamReportSuccessorUnsentAccountingSurvivesRenewal(t *testing.T) {
	f, q, g, _, failed := unsentSuccessorFixture(t)
	s := f.o.Service
	owner := f.o.Authorization.Owner
	read := func() (*TeamReportUnsentResult, error) {
		return s.ReadReportSuccessorUnsentResult(t.Context(), owner, g.RunID, g.TaskID, q.CorrectionID, failed.Step.ID)
	}
	before, err := read()
	require.NoError(t, err)
	require.Equal(t, "failed_unsent", before.State)
	_, err = callSuccessor(t, f, q, strings.Repeat("e5", 32))
	require.NoError(t, err)
	after, err := read()
	require.NoError(t, err)
	require.Equal(t, before, after, "renewal must not change the earlier failed attempt")
	_, err = s.ReadReportSuccessorUnsentResult(t.Context(), TeamOwner{}, g.RunID, g.TaskID, q.CorrectionID, failed.Step.ID)
	require.Error(t, err)
	_, err = s.ReadReportSuccessorUnsentResult(t.Context(), owner, g.RunID, g.TaskID, "other-correction", failed.Step.ID)
	require.Error(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRoleRelayAttempt{}).Where("id=?", failed.Step.ID).Update("wire_digest", strings.Repeat("a", 64)).Error)
	_, err = read()
	require.Error(t, err, "wire evidence prevents unsent classification even if its timestamp is absent")
}
