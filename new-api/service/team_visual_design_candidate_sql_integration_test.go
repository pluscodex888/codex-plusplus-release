package service

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
)

func TestTeamVisualCandidateDefaultFixtureIgnoresSQLVariables(t *testing.T) {
	t.Setenv("TEAM_VISUAL_CANDIDATE_SQL_DSN", "not-a-database-must-not-be-opened")
	t.Setenv("TEAM_VISUAL_CANDIDATE_SQL_ACK", "CREATE_DROP_ISOLATED_DATABASES")
	s, _, _ := teamContextFixture(t)
	require.Equal(t, "sqlite", s.DB.Dialector.Name())
}

// Requires the exact selector, dedicated loopback administrator, explicit ACK
// and random database creation. Ordinary test invocations never consume a DSN.
func TestTeamVisualCandidateSQLIntegration(t *testing.T) {
	enableTeamIsolatedSQLFixtures(t, "visual-candidates")
	t.Run("exact_raw_persistence", func(t *testing.T) {
		f := newTeamVisualCandidateFixture(t)
		ctx := context.Background()
		raw := []byte(strings.ReplaceAll(string(f.raw), `"dpr":1`, `"dpr":1.0`) + "\r\n ")
		originalDigest, err := TeamJSONDigest(f.raw)
		require.NoError(t, err)
		actualDigest, err := TeamJSONDigest(raw)
		require.NoError(t, err)
		require.Equal(t, originalDigest, actualDigest)
		require.NotEqual(t, TeamBytesDigest(f.raw), TeamBytesDigest(raw))
		got, err := f.service.Register(ctx, f.owner, f.run.ID, "mysql-raw-manifest", raw)
		require.NoError(t, err)
		pool, err := f.service.DB.DB()
		require.NoError(t, err)
		require.NoError(t, pool.Close())
		reopened := openTeamImageSelfSQLConnection(t, visualCandidateSQLConfig(t, f.service.DB))
		reader := TeamVisualDesignCandidateService{DB: reopened}
		read, err := reader.Read(ctx, f.owner, f.run.ID, got.CandidateID)
		require.NoError(t, err)
		require.Equal(t, got, read)
		require.Equal(t, string(raw), read.ManifestRaw)
		require.Equal(t, TeamBytesDigest(raw), read.RawSHA256)
		require.Equal(t, actualDigest, read.Digest)
		require.Equal(t, "requires_trusted_source", read.ProofState)
		// Stopped work is still readable, but does not authorize another design.
		require.NoError(t, reopened.Model(&model.TeamRun{}).Where("id = ?", f.run.ID).Updates(map[string]any{"state": "canceled", "version": f.run.Version + 1}).Error)
		replay, err := reader.Register(ctx, f.owner, f.run.ID, "mysql-raw-manifest", raw)
		require.NoError(t, err)
		require.Equal(t, got, replay)
		_, err = reader.Register(ctx, f.owner, f.run.ID, "mysql-raw-manifest", f.raw)
		requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
		_, err = reader.Register(ctx, f.owner, f.run.ID, "cannot-create-after-stop", raw)
		requireTeamContextError(t, err, "team_visual_design_candidate_conflict")
		foreign := f.owner
		foreign.AnswerUserID = "foreign-mysql-owner"
		_, err = reader.Read(ctx, foreign, f.run.ID, got.CandidateID)
		requireTeamContextError(t, err, "team_visual_design_candidate_not_found")
		t.Log("original whitespace, CRLF and 1.0 bytes read through a new connection; original replay survives cancellation; changed bytes, new key and foreign owner denied")
	})
	t.Run("two_connection_same_key", func(t *testing.T) {
		assertVisualCandidateSQLRace(t, false)
	})
	t.Run("two_connection_same_revision", func(t *testing.T) {
		assertVisualCandidateSQLRace(t, true)
	})
}

func visualCandidateSQLConfig(t *testing.T, db *gorm.DB) *mysqldriver.Config {
	t.Helper()
	dialector, ok := db.Dialector.(*gormmysql.Dialector)
	require.True(t, ok, "this is a real MySQL gate, not a SQLite concurrency substitute")
	cfg, err := mysqldriver.ParseDSN(dialector.DSN)
	require.NoError(t, err)
	return cfg
}

func assertVisualCandidateSQLRace(t *testing.T, sameRevision bool) {
	t.Helper()
	f := newTeamVisualCandidateFixture(t)
	second := openTeamImageSelfSQLConnection(t, visualCandidateSQLConfig(t, f.service.DB))
	dbs := []*gorm.DB{f.service.DB, second}
	ids := [2]uint64{}
	for index, db := range dbs {
		require.NoError(t, db.Raw("SELECT CONNECTION_ID()").Scan(&ids[index]).Error)
		var isolation string
		require.NoError(t, db.Raw("SELECT @@transaction_isolation").Scan(&isolation).Error)
		require.Equal(t, "REPEATABLE-READ", strings.ToUpper(isolation))
		t.Logf("candidate connection=%d isolation=%s", ids[index], isolation)
	}
	require.NotEqual(t, ids[0], ids[1])
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	for _, db := range dbs {
		first := new(atomic.Bool)
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_visual_candidate_rr_barrier", func(tx *gorm.DB) {
			_, transactional := tx.Statement.ConnPool.(gorm.TxCommitter)
			_, locking := tx.Statement.Clauses["FOR"]
			if !transactional || tx.Statement.Schema == nil || tx.Statement.Schema.Name != "TeamRun" || locking || !first.CompareAndSwap(false, true) {
				return
			}
			// This is the real ordinary identity SELECT inside Register's
			// transaction, before either request is allowed to take the run lock.
			arrived <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				tx.AddError(ctx.Err())
			}
		}))
	}
	keys := []string{"mysql-same-key", "mysql-same-key"}
	requests := [][]byte{f.raw, f.raw}
	if sameRevision {
		keys[1] = "mysql-other-key-same-revision"
		changed := f.manifest
		changed.Images[0].SHA256 = TeamBytesDigest([]byte("a different unverified proposal"))
		requests[1] = visualDesignJSON(t, changed)
	}
	type result struct {
		value *dto.TeamVisualDesignCandidate
		err   error
		index int
	}
	out := make(chan result, 2)
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); workers.Wait() })
	for index, db := range dbs {
		workers.Add(1)
		go func(index int, db *gorm.DB) {
			defer workers.Done()
			value, err := (TeamVisualDesignCandidateService{DB: db}).Register(ctx, f.owner, f.run.ID, keys[index], requests[index])
			out <- result{value, err, index}
		}(index, db)
	}
	for range dbs {
		select {
		case <-arrived:
		case <-ctx.Done():
			require.NoError(t, ctx.Err(), "both RR transactions must establish their old read view")
		}
	}
	close(release)
	results := make([]result, 0, 2)
	for range dbs {
		select {
		case value := <-out:
			results = append(results, value)
		case <-ctx.Done():
			require.NoError(t, ctx.Err())
		}
	}
	workers.Wait()
	for _, db := range dbs {
		require.NoError(t, db.Callback().Query().Remove("test_visual_candidate_rr_barrier"))
	}
	winners := 0
	var winner *dto.TeamVisualDesignCandidate
	for _, observation := range results {
		if observation.err != nil {
			require.True(t, sameRevision, "same-key requests must both replay the sole winner")
			requireTeamContextError(t, observation.err, "team_visual_design_candidate_conflict")
			continue
		}
		winners++
		require.Equal(t, string(requests[observation.index]), observation.value.ManifestRaw)
		if winner != nil {
			require.Equal(t, winner, observation.value)
		}
		winner = observation.value
	}
	if sameRevision {
		require.Equal(t, 1, winners)
	} else {
		require.Equal(t, 2, winners)
	}
	require.NotNil(t, winner)
	var count int64
	require.NoError(t, f.service.DB.Model(&model.TeamVisualDesignCandidate{}).Where("run_id = ?", f.run.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
	stored, err := f.service.Read(context.Background(), f.owner, f.run.ID, winner.CandidateID)
	require.NoError(t, err)
	require.Equal(t, winner, stored)
	t.Logf("both transactions passed the consistent-read barrier; same_revision=%t successful_returns=%d durable_candidates=1; no duplicate retry", sameRevision, winners)
}
