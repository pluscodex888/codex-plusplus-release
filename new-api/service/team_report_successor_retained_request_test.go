package service

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestTeamReportSuccessorRetainedRequestAcrossLease(t *testing.T) {
	f, q, token := successorFixture(t)
	db := f.o.Service.DB
	prepared, err := callSuccessor(t, f, q, token)
	require.NoError(t, err)
	// A real proposal may precede activation and renewal by many seconds.
	// Keep this deterministic, without sleeping or changing the process clock.
	require.NoError(t, db.Model(&model.TeamReportCorrectionSuccessor{}).Where("id = ?", prepared.ReportCorrectionSuccessor.ID).Update("lease_created_at", time.Now().Unix()-120).Error)
	var body map[string]json.RawMessage
	raw := successorNativeRequest(t, "33333333-3333-4333-8333-333333333333")
	require.NoError(t, json.Unmarshal(raw, &body))
	var metadata map[string]json.RawMessage
	var nested map[string]json.RawMessage
	var encoded string
	require.NoError(t, json.Unmarshal(body["client_metadata"], &metadata))
	require.NoError(t, json.Unmarshal(metadata["x-codex-turn-metadata"], &encoded))
	require.NoError(t, json.Unmarshal([]byte(encoded), &nested))
	nested["turn_started_at_unix_ms"], err = common.Marshal(time.Now().Add(-time.Minute).UnixMilli())
	require.NoError(t, err)
	inner, err := common.Marshal(nested)
	require.NoError(t, err)
	metadata["x-codex-turn-metadata"], err = common.Marshal(string(inner))
	require.NoError(t, err)
	body["client_metadata"], err = common.Marshal(metadata)
	require.NoError(t, err)
	raw, err = common.Marshal(body)
	require.NoError(t, err)
	g, q, raw := activateSuccessor(t, f, q, token, raw)
	q.Phase, q.ResumeGrantID, q.ResumeGrantToken = "resume", g.GrantID, token
	next, err := callSuccessor(t, f, q, strings.Repeat("e7", 32))
	require.NoError(t, err)
	_, err = successorRelay(t, f, g, raw)
	require.Error(t, err, "revoked predecessor cannot send retained content")
	changed := append([]byte(nil), raw...)
	changed = []byte(strings.Replace(string(changed), "33333333-3333-4333-8333-333333333333", "44444444-4444-4444-8444-444444444444", -1))
	_, err = successorRelay(t, f, next, changed)
	require.Error(t, err, "renewal cannot approve changed request metadata")
	current, err := successorRelay(t, f, next, raw)
	require.NoError(t, err, "current authority must accept the unchanged activated request")
	_, err = current.Reserve(t.Context(), f.info)
	require.NoError(t, err)
	_, err = (&TeamRoleRelay{Service: f.o.Service, Authorization: current.Authorization}).Reserve(t.Context(), f.info)
	require.Error(t, err, "unchanged content is not permission for a second reservation")
}

// This optional regression consumes the actual closed-window databases, read
// only. It never renews a grant, reserves a step, or sends a provider request.
func TestTeamReportSuccessorRetainedOriginalRequest(t *testing.T) {
	if os.Getenv("TEAM_RETAINED_REVIEW_READONLY") != "event69" {
		t.Skip("explicit closed-window read-only regression required")
	}
	open := func(path, sha string) *gorm.DB {
		before, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Equal(t, sha, TeamBytesDigest(before))
		db, err := gorm.Open(sqlite.Open("file:"+path+"?mode=ro&_pragma=query_only(1)"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
		conn, err := db.DB()
		require.NoError(t, err)
		t.Cleanup(func() {
			require.NoError(t, conn.Close())
			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, TeamBytesDigest(before), TeamBytesDigest(after))
		})
		return db
	}
	db := open("D:/team-scratch/team-p2-03-file-modification-20261023/runtime/newapi/live-state.sqlite", "dea2a3d7154c54ed5d7cb69c8222867ccca2242a29469193b52dbd7ffba85191")
	pc := open("D:/team-scratch/tlive-wXVjnf/AiOpenTool/team-context/52b47bdc1272ff886b595176aed90be8d44e65092ba30cd36189cf8b6cf1cad5/workspaces/a7f10f27-8e94-41b0-9c41-aea0f5186634/sync.sqlite", "ca27219a4df6074836b57342a59fd9a4148ca794385314ba53c501785e07fb76")
	var saved struct{ StateJSON string }
	require.NoError(t, pc.Table("team_role_attempts").Select("state_json").Where("attempt_id = ?", "333962f2-861c-460d-8a2e-bec6213a523f").Take(&saved).Error)
	var attempt struct {
		ReportSuccessor struct {
			Proposal struct{ BodyRaw string }
		}
	}
	require.NoError(t, json.Unmarshal([]byte(saved.StateJSON), &attempt))
	raw := []byte(attempt.ReportSuccessor.Proposal.BodyRaw)
	require.NotEmpty(t, raw)
	var row model.TeamReportCorrectionSuccessor
	var run model.TeamRun
	var task model.TeamTask
	var correction model.TeamReportCorrection
	require.NoError(t, db.First(&row, "id = ?", "2fa1a469abf611f1e76404c64a355c25").Error)
	require.NoError(t, db.First(&run, "id = ?", row.RunID).Error)
	require.NoError(t, db.First(&task, "id = ?", row.TaskID).Error)
	require.NoError(t, db.First(&correction, "id = ?", row.CorrectionID).Error)
	require.EqualValues(t, 69, run.EventSequence)
	require.Equal(t, 13, run.StartedModelSteps)
	require.Empty(t, row.FirstModelStepID)
	bundle, _, err := readTeamBundle(db, run, task)
	require.NoError(t, err)
	// The relay uses the current successor lease, retaining the old correction.
	correction.GrantID, correction.QuoteID, correction.Deadline = row.GrantID, row.QuoteID, row.Deadline
	a := &TeamRoleRelayAuthorization{Run: run, Task: task, Bundle: *bundle, ReportCorrection: &correction, ReportSuccessor: &row, Metadata: TeamRoleRelayMetadata{RunID: run.ID, TaskID: task.ID, GrantID: row.GrantID, ModelStepIdempotencyKey: row.NewRequestKey, BundleDigest: row.BundleDigest}}
	_, err = buildTeamRoleRelayRequest(a, raw)
	require.NoError(t, err)
	require.Equal(t, row.NewClientCanonicalDigest, a.clientCanonicalDigest)
	require.NoError(t, validateReportSuccessorRequest(db, a), "the exact previously activated request must remain valid after authority renewal")
}
