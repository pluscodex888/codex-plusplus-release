package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamPlannerContinuationRepairActualR66ReadOnly(t *testing.T) {
	if os.Getenv("TEAM_R66_READONLY_ADMISSION") != "VERIFY_NO_WRITES" {
		t.Skip("explicit local query-only R66 evidence check")
	}
	path := "D:/team-scratch/team-live-sidecar-native-20261005/delivery-live-r43/newapi/live-state.sqlite"
	before := map[string]string{}
	for _, suffix := range []string{"", "-wal"} {
		body, err := os.ReadFile(path + suffix)
		if os.IsNotExist(err) {
			before[suffix] = "absent"
			continue
		}
		require.NoError(t, err)
		before[suffix] = fmt.Sprintf("%x", sha256.Sum256(body))
	}
	db, err := gorm.Open(sqlite.Open("file:"+path+"?mode=ro"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	defer sqlDB.Close()
	require.NoError(t, db.Exec("PRAGMA query_only=ON").Error)
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	var run model.TeamRun
	require.NoError(t, tx.First(&run, "id = ?", "46c3748981f90dac7fcd077cad91df12").Error)
	require.Equal(t, "paused", run.State)
	var parent model.TeamPlannerAttempt
	require.NoError(t, tx.First(&parent, "id = ? AND run_id = ?", "b7e9cccf89326b9a78405e7988a9cd07", run.ID).Error)
	var request struct{ Input []struct{ Content string } }
	require.NoError(t, common.Unmarshal([]byte(parent.RequestJSON), &request))
	require.Len(t, request.Input, 1)
	var view map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(request.Input[0].Content), &view))
	require.NoError(t, validateTeamPlannerRepairHistoryTx(tx, run, view))
	diagnostics, err := teamPlannerPinnedDiagnostics(tx, run, parent)
	require.NoError(t, err)
	require.Contains(t, diagnostics, teamPlannerDiagnostic{"$.tasks[0].acceptance_ids", "acceptance_id_count_must_match_criteria"})
	require.Contains(t, diagnostics, teamPlannerDiagnostic{"$.tasks[1].acceptance_ids", "acceptance_id_count_must_match_criteria"})
	for _, path := range []string{"$.tasks[0].goal", "$.tasks[1].goal"} {
		require.Contains(t, diagnostics, teamPlannerDiagnostic{path, "continuation_requires_original_goal"})
	}
	for _, path := range []string{"$.tasks[0].acceptance_criteria", "$.tasks[1].acceptance_criteria"} {
		require.Contains(t, diagnostics, teamPlannerDiagnostic{path, "continuation_requires_original_acceptance_criteria"})
	}
	_, policy, err := loadTeamPlannerDeadline(tx, parent)
	require.NoError(t, err)
	require.NotNil(t, policy)
	// Historical repair eligibility is not current execution authorization.
	// Do not rewind the service clock or move the parent's frozen deadline.
	reason := teamPlannerDeadlineReason(parent, policy, time.Now().Unix(), true)
	require.Equal(t, "root_deadline_expired", reason)
	t.Logf("original_run=%s history_admission=pass diagnostics=%d execution_admission=%s hard_deadline=%d", run.ID, len(diagnostics), reason, policy.HardDeadlineAt)
	require.NoError(t, tx.Rollback().Error)
	require.NoError(t, sqlDB.Close())
	for suffix, expected := range before {
		body, err := os.ReadFile(path + suffix)
		if expected == "absent" {
			require.True(t, os.IsNotExist(err))
			continue
		}
		require.NoError(t, err)
		require.Equal(t, expected, fmt.Sprintf("%x", sha256.Sum256(body)))
	}
}
