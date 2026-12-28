package service

import (
	"context"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestTeamRolePreparedChecksAssignmentAndEvidenceAtCommit(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	prepared, err := s.ReadRoleBundle(context.Background(), owner, run.RunID, task.ID)
	require.NoError(t, err)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	current, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	require.NoError(t, s.DB.First(&task, "id = ?", task.ID).Error)
	requireTeamContextError(t, prepared.ValidateLocked(s.DB, *current, task), "team_role_bundle_conflict")
	versions, err := teamEvidenceVersions(s.DB, task.ID)
	require.NoError(t, err)
	_, err = s.AdmitToolOperation(context.Background(), owner, grant.GrantID, grant.Token, "client1", "op-race", "exec", []byte(`{"command":"true"}`))
	require.NoError(t, err)
	requireTeamContextError(t, validateTeamEvidenceVersions(s.DB, task.ID, versions), "team_evidence_changed")
	prepared, err = s.ReadRoleBundle(context.Background(), owner, run.RunID, task.ID)
	require.NoError(t, err)
	require.NoError(t, s.DB.Model(&model.TeamRoleBundleRecord{}).Where("id = ?", prepared.Record.ID).Update("digest", "changed").Error)
	requireTeamContextError(t, prepared.ValidateLocked(s.DB, *current, task), "team_role_bundle_conflict")
}

func TestTeamRunFreeModelStepStillConsumesStepBudget(t *testing.T) {
	s, contexts, owner, envelope, receipt := teamRunFixture(t)
	run, _ := startTeamRun(t, s, owner, receipt)
	acceptTeamPlan(t, s, contexts, owner, envelope, receipt, run)
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	grant, err := s.IssueGrant(context.Background(), owner, run.RunID, task.ID, "client1")
	require.NoError(t, err)
	step, err := s.ReserveModelStep(context.Background(), owner, grant.GrantID, grant.Token, "client1", "free-step", []byte(`{"model":"gemini-3.1-pro","reasoning":{"effort":"high"},"input":"work"}`), 0)
	require.NoError(t, err)
	require.Zero(t, step.ReservedQuota)
	current, err := s.Read(context.Background(), owner, run.RunID)
	require.NoError(t, err)
	require.EqualValues(t, 1, current.StartedModelSteps)
	require.Zero(t, current.ReservedQuota)
}
