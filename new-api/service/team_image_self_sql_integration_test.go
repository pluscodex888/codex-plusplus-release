package service

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"flag"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	mysqldriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	gormmysql "gorm.io/driver/mysql"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// This registry is populated only by the explicitly selected integration test.
// Neither normal tests nor teamContextFixture consult a DSN or a global model.DB.
var teamImageSelfSQLFixtureFactories sync.Map // test ancestry -> func(*testing.T) *gorm.DB

func teamImageSelfSQLFixtureDB(t *testing.T) *gorm.DB {
	t.Helper()
	for name := t.Name(); name != ""; {
		if factory, ok := teamImageSelfSQLFixtureFactories.Load(name); ok {
			return factory.(func(*testing.T) *gorm.DB)(t)
		}
		end := strings.LastIndexByte(name, '/')
		if end < 0 {
			break
		}
		name = name[:end]
	}
	return nil
}

// Each fixture receives its own newly created database. No pre-existing schema
// is migrated, copied or cleared. Parent-owned loopback MySQL must already run.
//
// Invocation (secrets belong only in the process environment, never evidence):
//
//	TEAM_IMAGE_SELF_SQL_DSN=<dedicated loopback admin DSN>
//	TEAM_IMAGE_SELF_SQL_ACK=CREATE_DROP_ISOLATED_DATABASES
//	go test ./service -run '^TestTeamImageSelfSQLIntegration$' -count=1 -timeout=180s
//
// The endpoint/admin database are deliberately pinned to this local gate. Even
// with those variables inherited, go test ./... or -run TestTeam stays SQLite.
// PostgreSQL is not covered by this harness and must not be reported as passed.
func TestTeamImageSelfSQLIntegration(t *testing.T) {
	enableTeamIsolatedSQLFixtures(t, "image-self")
	for _, test := range []struct {
		name string
		run  func(*testing.T)
	}{
		{"original_admission", TestTeamImageSelfAdmissionFreezesOriginalClaimBeforeCollectingAgain},
		{"frozen_dependency_crop", TestTeamImageSelfAdmissionUsesExactFrozenDependencyCrop},
		{"acknowledged_image_source", TestTeamImageSelfAdmissionUsesOnlyAcknowledgedFrozenImages},
		{"historical_result_idempotency", TestTeamImageSelfResultRecoversOriginalFactsAfterGrantRetirement},
		{"incomplete_results", TestTeamImageSelfIncompleteResultsCannotInjectEvidence},
		{"receipt_and_owner", TestTeamImageSelfReceiptRequiresDurableResultAndOwner},
		{"self_handoff_independent_review", TestTeamImageSelfHandoffRetainsFactsAndRequiresIndependentReview},
		{"two_connection_admission", testTeamImageSelfSQLConcurrentAdmission},
	} {
		t.Run(test.name, test.run)
	}
}

func enableTeamIsolatedSQLFixtures(t *testing.T, suite string) {
	t.Helper()
	var selector, environment, databasePrefix string
	switch suite {
	case "image-self":
		selector, environment, databasePrefix = "^TestTeamImageSelfSQLIntegration$", "TEAM_IMAGE_SELF_SQL", "codex_team_self_"
	case "task-files":
		selector, environment, databasePrefix = "^TestTeamTaskFileSQLIntegration$", "TEAM_TASK_FILE_SQL", "codex_team_files_"
	case "visual-candidates":
		selector, environment, databasePrefix = "^TestTeamVisualCandidateSQLIntegration$", "TEAM_VISUAL_CANDIDATE_SQL", "codex_team_visual_"
	case "visual-execution":
		selector, environment, databasePrefix = "^TestTeamVisualExecutionSQLIntegration$", "TEAM_VISUAL_EXECUTION_SQL", "codex_team_vexec_"
	default:
		t.Fatal("unknown isolated SQL suite")
	}
	databasePattern := "^" + regexp.QuoteMeta(databasePrefix) + "[a-f0-9]{32}$"
	// An anchored descendant selector can resume only a failed subtest without
	// repeating successful database fixtures. A broad normal selector cannot.
	if strings.SplitN(flag.Lookup("test.run").Value.String(), "/", 2)[0] != selector {
		t.Skip("requires the exact SQL integration test selector")
	}
	raw := os.Getenv(environment + "_DSN")
	if raw == "" || os.Getenv(environment+"_ACK") == "" {
		t.Skip("requires a dedicated SQL DSN and explicit isolated-database ACK")
	}
	require.Equal(t, "CREATE_DROP_ISOLATED_DATABASES", os.Getenv(environment+"_ACK"))
	cfg, err := mysqldriver.ParseDSN(raw)
	require.NoError(t, err, "invalid integration DSN")
	require.Equal(t, "tcp", cfg.Net, "only the dedicated loopback TCP instance is permitted")
	require.Equal(t, "127.0.0.1:33263", cfg.Addr)
	require.Equal(t, "codex_team_gate_admin", cfg.DBName, "a business database is forbidden")
	require.False(t, cfg.MultiStatements)
	require.False(t, cfg.AllowAllFiles)
	for key, value := range cfg.Params {
		require.Equal(t, "charset", key, "unreviewed session variables are forbidden")
		require.Equal(t, "utf8mb4", value)
	}
	cfg.ParseTime, cfg.Loc = true, time.UTC
	cfg.Timeout, cfg.ReadTimeout, cfg.WriteTimeout = 5*time.Second, 15*time.Second, 15*time.Second
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	admin.SetMaxOpenConns(1)
	t.Cleanup(func() { assert.NoError(t, admin.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	require.NoError(t, admin.PingContext(ctx))
	var current, version string
	require.NoError(t, admin.QueryRowContext(ctx, "SELECT DATABASE(), VERSION()").Scan(&current, &version))
	require.Equal(t, "codex_team_gate_admin", current)
	t.Logf("isolated mysql integration server version=%s; no production DSN or schema used", version)

	factory := func(t *testing.T) *gorm.DB {
		t.Helper()
		var nonce [16]byte
		_, err := rand.Read(nonce[:])
		require.NoError(t, err)
		name := databasePrefix + hex.EncodeToString(nonce[:])
		require.Regexp(t, databasePattern, name)
		createCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		_, err = admin.ExecContext(createCtx, "CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_bin")
		require.NoError(t, err, "a fixture must create a new database, never reuse one")
		// Register cleanup immediately after successful creation, including when
		// opening/migration/assertions below fail. No wildcard cleanup is used.
		t.Cleanup(func() {
			require.True(t, regexp.MustCompile(databasePattern).MatchString(name))
			dropCtx, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			_, dropErr := admin.ExecContext(dropCtx, "DROP DATABASE `"+name+"`")
			assert.NoError(t, dropErr, "cleanup of the exact newly-created database")
			var remaining int
			countErr := admin.QueryRowContext(dropCtx, "SELECT COUNT(*) FROM information_schema.schemata WHERE schema_name = ?", name).Scan(&remaining)
			assert.NoError(t, countErr)
			assert.Zero(t, remaining, "the exact fixture database must be removed")
			t.Logf("isolated database cleanup name=%s remaining=%d", name, remaining)
		})
		fixtureConfig := cfg.Clone()
		fixtureConfig.DBName = name
		db := openTeamImageSelfSQLConnection(t, fixtureConfig)
		t.Logf("isolated database created name=%s", name)
		return db
	}
	_, loaded := teamImageSelfSQLFixtureFactories.LoadOrStore(t.Name(), factory)
	require.False(t, loaded)
	t.Cleanup(func() { teamImageSelfSQLFixtureFactories.Delete(t.Name()) })
}

func openTeamImageSelfSQLConnection(t *testing.T, cfg *mysqldriver.Config) *gorm.DB {
	t.Helper()
	require.Equal(t, "tcp", cfg.Net)
	require.Equal(t, "127.0.0.1:33263", cfg.Addr)
	require.Regexp(t, `^codex_team_(self|files|visual|vexec)_[a-f0-9]{32}$`, cfg.DBName)
	db, err := gorm.Open(gormmysql.Open(cfg.FormatDSN()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	pool.SetMaxIdleConns(1)
	t.Cleanup(func() { assert.NoError(t, pool.Close()) })
	var actual string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&actual).Error)
	require.Equal(t, cfg.DBName, actual)
	return db
}

func testTeamImageSelfSQLConcurrentAdmission(t *testing.T) {
	f := prepareTeamImageSelfResultFixture(t)
	assertTeamSQLConcurrentClaim(t, f.s, f.owner, f.grant, f.run.ID, teamImageVerificationTool, f.request)
}

func assertTeamSQLConcurrentClaim(t *testing.T, service TeamRunService, owner TeamOwner, grant *dto.TeamExecutionGrant, runID, tool string, request []byte) {
	t.Helper()
	dialector, ok := service.DB.Dialector.(*gormmysql.Dialector)
	require.True(t, ok, "this gate requires real MySQL connections, never SQLite VACUUM")
	cfg, err := mysqldriver.ParseDSN(dialector.DSN)
	require.NoError(t, err)
	second := openTeamImageSelfSQLConnection(t, cfg)
	databases := []*gorm.DB{service.DB, second}
	var firstID, secondID uint64
	require.NoError(t, databases[0].Raw("SELECT CONNECTION_ID()").Scan(&firstID).Error)
	require.NoError(t, databases[1].Raw("SELECT CONNECTION_ID()").Scan(&secondID).Error)
	require.NotEqual(t, firstID, secondID, "two distinct server-side connections are mandatory")
	t.Logf("concurrent admission connection IDs=%d,%d", firstID, secondID)
	for _, db := range databases {
		var isolation string
		require.NoError(t, db.Raw("SELECT @@transaction_isolation").Scan(&isolation).Error)
		require.Equal(t, "REPEATABLE-READ", strings.ToUpper(isolation), "the stale snapshot regression requires the real default isolation")
		t.Logf("verified connection transaction isolation=%s", isolation)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	arrived, release := make(chan struct{}, 2), make(chan struct{})
	for _, db := range databases {
		first := new(atomic.Bool)
		// Stop after each transaction's first consistent workstream identity
		// read, before either acquires the run lock. Both now hold a real old
		// InnoDB read view: scheduling cannot accidentally avoid the regression.
		require.NoError(t, db.Callback().Query().After("gorm:query").Register("test_team_sql_snapshot_barrier", func(tx *gorm.DB) {
			_, locking := tx.Statement.Clauses["FOR"]
			if tx.Statement.Schema == nil || tx.Statement.Schema.Name != "TeamRun" || locking || !first.CompareAndSwap(false, true) {
				return
			}
			arrived <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
				tx.AddError(ctx.Err())
			}
		}))
	}
	type observation struct {
		op  *model.TeamToolOperation
		err error
	}
	results := make(chan observation, 2)
	key := TeamBytesDigest([]byte("mysql-two-connection-original-claim"))
	var workers sync.WaitGroup
	t.Cleanup(func() { cancel(); workers.Wait() })
	for _, db := range databases {
		workers.Add(1)
		go func(db *gorm.DB) {
			defer workers.Done()
			op, err := (TeamRunService{DB: db}).AdmitToolOperation(ctx, owner, grant.GrantID, grant.Token, "client1", key, tool, request)
			results <- observation{op, err}
		}(db)
	}
	for range databases {
		select {
		case <-arrived:
		case <-ctx.Done():
			require.NoError(t, ctx.Err(), "both transactions must establish their read view before either run lock")
		}
	}
	close(release)
	completed := make([]observation, 0, 2)
	for range databases {
		select {
		case result := <-results:
			completed = append(completed, result)
		case <-ctx.Done():
			require.NoError(t, ctx.Err(), "concurrent admission must terminate within its deadline")
		}
	}
	require.NoError(t, completed[0].err, "deadlock/timeout is not a successful admission")
	require.NoError(t, completed[1].err, "both requests must resolve to the same original claim")
	require.NotNil(t, completed[0].op)
	require.NotNil(t, completed[1].op)
	assert.Equal(t, completed[0].op.ID, completed[1].op.ID)
	require.NotNil(t, completed[0].op.VerificationBindingJSON)
	assert.Equal(t, completed[0].op.VerificationBindingJSON, completed[1].op.VerificationBindingJSON)
	assert.Equal(t, completed[0].op.VerificationBindingDigest, completed[1].op.VerificationBindingDigest)
	var count int64
	require.NoError(t, service.DB.Model(&model.TeamToolOperation{}).Where("run_id = ? AND operation_key = ?", runID, key).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}
