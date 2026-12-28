package service

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"gorm.io/gorm"
)

const TeamProjectFactSchema = "team-project-facts/v1"

type TeamProjectFactCaptureService struct {
	DB          *gorm.DB
	Now         func() time.Time
	CopyTimeout time.Duration
	// Zero means no total row/byte ceiling. Explicit limits are resource
	// policy, not task/model quota or a truncation permission.
	MaxRows, MaxBytes int64
	// Internal fault injection only; no HTTP input can supply transaction code.
	copyTransaction func(*gorm.DB, *sql.TxOptions, func(*gorm.DB) error) error
}

func (s TeamProjectFactCaptureService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}

func TeamProjectFactSourceColumnsDigest() (string, error) {
	type columns struct {
		Kind, SourceTable, StagingTable string
		Columns                         []string
		IDNumeric                       bool
	}
	var list []columns
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		list = append(list, columns{spec.Kind, spec.SourceTable, spec.StagingTable, spec.Columns, spec.IDNumeric})
	}
	raw, err := common.Marshal(list)
	if err != nil {
		return "", err
	}
	return TeamBytesDigest(raw), nil
}

func (s TeamProjectFactCaptureService) policy() (string, time.Duration, *sql.TxOptions, error) {
	if s.DB == nil {
		return "", 0, nil, errors.New("team_fact_database_unavailable")
	}
	timeout := s.CopyTimeout
	if timeout == 0 {
		timeout = 30 * time.Second
	}
	if timeout < time.Millisecond || timeout > 2*time.Minute || s.MaxRows < 0 || s.MaxBytes < 0 {
		return "", 0, nil, errors.New("team_fact_copy_policy_invalid")
	}
	var policy string
	var options *sql.TxOptions
	switch s.DB.Dialector.Name() {
	case "sqlite":
		policy = "sqlite-first-write/v1"
	case "postgres":
		policy = "postgres-repeatable-read/v1"
		options = &sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	case "mysql":
		policy = "mysql-serializable/v1"
		options = &sql.TxOptions{Isolation: sql.LevelSerializable}
	default:
		return "", 0, nil, errors.New("team_fact_copy_dialect_unsupported")
	}
	policy += ":" + teamScopeKey(timeout.Nanoseconds(), s.MaxRows, s.MaxBytes)[:24]
	return policy, timeout, options, nil
}

// Capture commits one fixed database cut. Only explicit schema columns enter
// staging; no project-sized result set is loaded into application memory.
func (s TeamProjectFactCaptureService) Capture(ctx context.Context, userID int, projectID, requestKey string) (*model.TeamProjectFactCapture, error) {
	policy, timeout, options, err := s.policy()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(requestKey) == "" || len(requestKey) > 128 || strings.ContainsAny(requestKey, "\r\n\x00") {
		return nil, errors.New("team_fact_request_key_invalid")
	}
	project, err := (TeamDashboardService{DB: s.DB}).project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	columnsDigest, err := TeamProjectFactSourceColumnsDigest()
	if err != nil {
		return nil, err
	}
	scopeKey := teamScopeKey("project-fact-request/v1", project.OwnerKey, project.ID, requestKey)
	var capture model.TeamProjectFactCapture
	err = s.DB.WithContext(ctx).First(&capture, "request_scope_key = ?", scopeKey).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		capture = model.TeamProjectFactCapture{ID: common.GetUUID(), RequestScopeKey: scopeKey, RequestKey: requestKey, OwnerKey: project.OwnerKey, ProjectID: project.ID, UserID: project.UserID, AnswerUserID: project.AnswerUserID, SchemaVersion: TeamProjectFactSchema, SourceColumnsDigest: columnsDigest, CopyPolicy: policy, State: "requested", Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
		if err = s.DB.WithContext(ctx).Create(&capture).Error; err != nil {
			// A raced idempotent create is reconciled by the exact authenticated
			// key, never INSERT IGNORE or an unrelated duplicate error.
			if readErr := s.DB.WithContext(ctx).First(&capture, "request_scope_key = ?", scopeKey).Error; readErr != nil {
				return nil, errors.New("team_fact_request_receipt_unconfirmed")
			}
		}
	} else if err != nil {
		return nil, err
	}
	if capture.OwnerKey != project.OwnerKey || capture.ProjectID != project.ID || capture.UserID != userID || capture.AnswerUserID != project.AnswerUserID || capture.RequestKey != requestKey {
		return nil, model.ErrTeamNotFound
	}
	if capture.State == "staged" || capture.State == "paging" || capture.State == "ready" {
		return &capture, s.verifyFactCaptureReceipt(ctx, capture)
	}
	if capture.CancelRequested || capture.State == "canceled" {
		return &capture, errors.New("team_fact_capture_canceled")
	}
	if capture.SourceColumnsDigest != columnsDigest || capture.SchemaVersion != TeamProjectFactSchema {
		return &capture, errors.New("team_fact_source_schema_changed")
	}
	if strings.HasSuffix(capture.FailureCode, "_budget_exceeded") && capture.CopyPolicy == policy {
		return &capture, errors.New("team_fact_copy_budget_unresolved")
	}
	if capture.LeaseUntil > s.now() || capture.NextRetryAt > s.now() {
		return &capture, errors.New("team_fact_copy_deferred")
	}
	worker := common.GetUUID()
	now := s.now()
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectFactCapture{}).
		Where("id = ? AND revision = ? AND cancel_requested = ? AND state IN ? AND lease_until <= ? AND next_retry_at <= ?", capture.ID, capture.Revision, false, []string{"requested", "copying", "copy_retry_pending", "copy_unknown"}, now, now).
		Updates(map[string]any{"state": "copying", "copy_attempt": capture.CopyAttempt + 1, "copy_started_at": now, "copy_policy": policy, "lease_owner": worker, "lease_until": now + int64(timeout/time.Second) + 10, "revision": capture.Revision + 1, "updated_at": now})
	if claim.Error != nil {
		return &capture, claim.Error
	}
	if claim.RowsAffected != 1 {
		return s.reconcileFactCapture(ctx, capture, errors.New("team_fact_copy_busy"))
	}
	capture.Revision++
	capture.CopyAttempt++
	capture.CopyStartedAt = now
	capture.CopyPolicy = policy
	capture.LeaseOwner = worker
	capture.State = "copying"
	window, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	copyComplete := false
	transaction := s.copyTransaction
	if transaction == nil {
		transaction = func(db *gorm.DB, opts *sql.TxOptions, work func(*gorm.DB) error) error {
			return db.Transaction(work, opts)
		}
	}
	err = transaction(s.DB.WithContext(window), options, func(tx *gorm.DB) error {
		if err := teamFactRequireTransactionalEngines(tx); err != nil {
			return err
		}
		// On SQLite this MUST remain the first SQL statement in the transaction:
		// the engine guard issues no SQLite SQL. It takes the writer lock before
		// any source read/upgrade. MySQL's metadata guard precedes its first CAS.
		lock := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND lease_owner = ? AND state = ? AND cancel_requested = ?", capture.ID, capture.Revision, worker, "copying", false).Update("revision", capture.Revision+1)
		if lock.Error != nil {
			return lock.Error
		}
		if lock.RowsAffected != 1 {
			return errors.New("team_fact_copy_lease_lost")
		}
		if err := s.copyFactSources(window, tx, &capture); err != nil {
			return err
		}
		copyComplete = true
		return nil
	})
	if err == nil {
		return s.reconcileFactCapture(ctx, capture, errors.New("team_fact_staged_receipt_unconfirmed"))
	}
	// A COMMIT error is not proof of rollback. First read the same durable
	// header; a committed staged cut is returned without replaying any SQL.
	if reconciled, readErr := s.reconcileFactCapture(ctx, capture, err); readErr == nil {
		return reconciled, nil
	}
	state := "copy_retry_pending"
	code := teamFactCopyErrorCode(err)
	if copyComplete {
		state = "copy_unknown"
		code = "team_fact_copy_commit_unknown" + teamFactSQLFailureClass(err)
	}
	finish, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer finishCancel()
	history, historyErr := teamFactCopyFailureHistory(capture, code, s.now())
	if historyErr != nil {
		return &capture, historyErr
	}
	// This CAS also waits for any prior transaction lock. If COMMIT actually
	// succeeded its revision/state no longer match and no staged data is reset.
	u := s.DB.WithContext(finish).Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND lease_owner = ? AND state = ?", capture.ID, capture.Revision, worker, "copying").Updates(map[string]any{"state": state, "failure_code": code, "failure_history_json": history, "next_retry_at": s.now() + 60, "lease_owner": "", "lease_until": 0, "updated_at": s.now()})
	if u.Error != nil {
		return &capture, errors.New("team_fact_copy_outcome_unconfirmed")
	}
	return s.reconcileFactCapture(finish, capture, errors.New(code))
}

func (s TeamProjectFactCaptureService) reconcileFactCapture(ctx context.Context, expected model.TeamProjectFactCapture, otherwise error) (*model.TeamProjectFactCapture, error) {
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	var row model.TeamProjectFactCapture
	if err := s.DB.WithContext(probe).First(&row, "id = ? AND request_scope_key = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", expected.ID, expected.RequestScopeKey, expected.OwnerKey, expected.ProjectID, expected.UserID, expected.AnswerUserID).Error; err != nil {
		return &expected, errors.New("team_fact_copy_outcome_unconfirmed")
	}
	if row.State == "staged" || row.State == "paging" || row.State == "ready" {
		return &row, s.verifyFactCaptureReceipt(probe, row)
	}
	return &row, otherwise
}

func (s TeamProjectFactCaptureService) copyFactSources(ctx context.Context, tx *gorm.DB, capture *model.TeamProjectFactCapture) error {
	p, err := (TeamDashboardService{DB: tx}).project(ctx, capture.UserID, capture.ProjectID)
	if err != nil || p.OwnerKey != capture.OwnerKey || p.AnswerUserID != capture.AnswerUserID {
		return errors.New("team_fact_copy_scope_changed")
	}
	counts, byteCounts := map[string]int64{}, map[string]int64{}
	var totalRows, totalBytes int64
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		if err = ctx.Err(); err != nil {
			return err
		}
		query, args, err := teamFactSourceSelection(tx, spec, *capture, *p)
		if err != nil {
			return err
		}
		columns := make([]string, 0, len(spec.Columns))
		selected := make([]string, 0, len(spec.Columns))
		lengths := make([]string, 0, len(spec.Columns))
		for _, name := range spec.Columns {
			q, e := teamFactQuote(tx, name)
			if e != nil {
				return e
			}
			columns = append(columns, q)
			selected = append(selected, "s."+q)
			field := "s." + q
			switch tx.Dialector.Name() {
			case "sqlite":
				lengths = append(lengths, "COALESCE(LENGTH(CAST("+field+" AS BLOB)),0)")
			case "postgres":
				lengths = append(lengths, "COALESCE(OCTET_LENGTH(CAST("+field+" AS TEXT)),0)")
			case "mysql":
				lengths = append(lengths, "COALESCE(OCTET_LENGTH("+field+"),0)")
			}
		}
		var measured struct {
			Rows  int64
			Bytes int64
		}
		measure := "SELECT COUNT(*) AS " + teamFactMustQuote(tx, "rows") + ", COALESCE(SUM(" + strings.Join(lengths, " + ") + "),0) AS " + teamFactMustQuote(tx, "bytes") + query
		if err = tx.Raw(measure, args...).Scan(&measured).Error; err != nil {
			return &teamFactCopyStageError{Source: spec.Kind, Stage: "measure", Cause: err}
		}
		if measured.Rows < 0 || measured.Bytes < 0 || measured.Rows > int64(^uint64(0)>>1)-totalRows || measured.Bytes > int64(^uint64(0)>>1)-totalBytes {
			return errors.New("team_fact_copy_measure_overflow")
		}
		totalRows += measured.Rows
		totalBytes += measured.Bytes
		if s.MaxRows > 0 && totalRows > s.MaxRows {
			return errors.New("team_fact_copy_rows_budget_exceeded")
		}
		if s.MaxBytes > 0 && totalBytes > s.MaxBytes {
			return errors.New("team_fact_copy_bytes_budget_exceeded")
		}
		target, e := teamFactQuote(tx, spec.StagingTable)
		if e != nil {
			return e
		}
		var prior int64
		if err = tx.Table(spec.StagingTable).Where("capture_id = ?", capture.ID).Count(&prior).Error; err != nil {
			return &teamFactCopyStageError{Source: spec.Kind, Stage: "target", Cause: err}
		}
		if prior != 0 {
			return errors.New("team_fact_copy_partial_rows_conflict")
		}
		statement := "INSERT INTO " + target + " (" + teamFactMustQuote(tx, "capture_id") + ", " + strings.Join(columns, ", ") + ") SELECT ?, " + strings.Join(selected, ", ") + query
		values := append([]any{capture.ID}, args...)
		if err = tx.Exec(statement, values...).Error; err != nil {
			return &teamFactCopyStageError{Source: spec.Kind, Stage: "insert", Cause: err}
		}
		var actual int64
		if err = tx.Table(spec.StagingTable).Where("capture_id = ?", capture.ID).Count(&actual).Error; err != nil {
			return &teamFactCopyStageError{Source: spec.Kind, Stage: "count", Cause: err}
		}
		if actual != measured.Rows {
			return errors.New("team_fact_copy_" + spec.Kind + "_count_mismatch")
		}
		counts[spec.Kind], byteCounts[spec.Kind] = actual, measured.Bytes
		checkpoint := model.TeamProjectFactCaptureSource{CaptureID: capture.ID, SourceKind: spec.Kind, State: "pending", ExpectedRows: actual, Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
		if err = tx.Create(&checkpoint).Error; err != nil {
			return &teamFactCopyStageError{Source: spec.Kind, Stage: "checkpoint", Cause: err}
		}
	}
	if counts["projects"] != 1 {
		return errors.New("team_fact_copy_project_missing")
	}
	var binding model.TeamCaptureProjectRepositoryBinding
	if err = tx.Where("capture_id = ?", capture.ID).Limit(1).Find(&binding).Error; err != nil {
		return err
	}
	var bindingRevision int64
	if binding.Revision != nil {
		bindingRevision = *binding.Revision
	}
	countJSON, err := common.Marshal(counts)
	if err != nil {
		return err
	}
	bytesJSON, err := common.Marshal(byteCounts)
	if err != nil {
		return err
	}
	u := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND lease_owner = ? AND state = ? AND cancel_requested = ?", capture.ID, capture.Revision+1, capture.LeaseOwner, "copying", false).
		Updates(map[string]any{"state": "staged", "source_counts_json": model.TeamDocument(countJSON), "source_bytes_json": model.TeamDocument(bytesJSON), "binding_id": p.RepositoryBindingID, "binding_revision": bindingRevision, "observed_at": capture.CopyStartedAt, "staged_at": s.now(), "failure_code": "", "next_retry_at": 0, "lease_owner": "", "lease_until": 0, "revision": capture.Revision + 2, "updated_at": s.now()})
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_copy_final_cas_lost")
	}
	return nil
}

var teamFactSQLIdentifier = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

func teamFactQuote(db *gorm.DB, name string) (string, error) {
	if !teamFactSQLIdentifier.MatchString(name) {
		return "", errors.New("team_fact_source_identifier_invalid")
	}
	var out strings.Builder
	db.Dialector.QuoteTo(&out, name)
	return out.String(), nil
}
func teamFactMustQuote(db *gorm.DB, name string) string { q, _ := teamFactQuote(db, name); return q }

func teamFactSourceSelection(tx *gorm.DB, spec model.TeamProjectFactSourceSpec, capture model.TeamProjectFactCapture, p model.TeamProject) (string, []any, error) {
	source, err := teamFactQuote(tx, spec.SourceTable)
	if err != nil {
		return "", nil, err
	}
	q := func(name string) string { return teamFactMustQuote(tx, name) }
	query := " FROM " + source + " s"
	runs := q("team_capture_runs")
	runExists := "EXISTS (SELECT 1 FROM " + runs + " r WHERE r." + q("capture_id") + " = ? AND r." + q("id") + " = s." + q("run_id") + ")"
	switch spec.Kind {
	case "projects":
		return query + " WHERE s." + q("id") + " = ? AND s." + q("owner_key") + " = ? AND s." + q("user_id") + " = ? AND s." + q("answer_user_id") + " = ?", []any{p.ID, p.OwnerKey, p.UserID, p.AnswerUserID}, nil
	case "repository_bindings":
		return query + " WHERE s." + q("id") + " = ? AND s." + q("owner_key") + " = ? AND s." + q("project_id") + " = ?", []any{p.RepositoryBindingID, p.OwnerKey, p.ID}, nil
	case "runs":
		return query + " WHERE s." + q("project_id") + " = ? AND s." + q("owner_key") + " = ? AND s." + q("user_id") + " = ? AND s." + q("answer_user_id") + " = ?", []any{p.ID, p.OwnerKey, p.UserID, p.AnswerUserID}, nil
	case "execution_snapshots":
		return query + " WHERE EXISTS (SELECT 1 FROM " + runs + " r WHERE r." + q("capture_id") + " = ? AND r." + q("config_snapshot_id") + " = s." + q("id") + " AND r." + q("user_id") + " = s." + q("user_id") + " AND r." + q("team_id") + " = s." + q("team_id") + ")", []any{capture.ID}, nil
	case "result_review_episodes":
		return query + " WHERE s." + q("owner_key") + " = ? AND s." + q("project_id") + " = ?", []any{p.OwnerKey, p.ID}, nil
	case "document_versions":
		return query + " WHERE s." + q("owner_key") + " = ? AND s." + q("project_id") + " = ? AND (s." + q("source_kind") + " IS NULL OR s." + q("source_kind") + " <> ?)", []any{p.OwnerKey, p.ID, "execution_original_frozen"}, nil
	case "expert_escalations":
		return query + " WHERE s." + q("owner_key") + " = ? AND s." + q("project_id") + " = ? AND " + runExists, []any{p.OwnerKey, p.ID, capture.ID}, nil
	case "run_events":
		return query + " WHERE EXISTS (SELECT 1 FROM " + runs + " r WHERE r." + q("capture_id") + " = ? AND r." + q("id") + " = s." + q("run_id") + " AND s." + q("sequence") + " <= r." + q("event_sequence") + ")", []any{capture.ID}, nil
	case "tasks", "task_dependencies", "role_submissions", "semantic_acceptances", "tool_operations", "gaps", "model_steps":
		return query + " WHERE " + runExists, []any{capture.ID}, nil
	default:
		return "", nil, errors.New("team_fact_source_kind_unsupported")
	}
}

func teamFactCopyErrorCode(err error) string {
	var staged *teamFactCopyStageError
	if errors.As(err, &staged) {
		return staged.Error()
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "team_fact_copy_deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "team_fact_copy_canceled"
	}
	code := err.Error()
	if len(code) < 128 && strings.HasPrefix(code, "team_fact_") && teamFactSQLIdentifier.MatchString(code) {
		return code
	}
	return "team_fact_copy" + teamFactSQLFailureClass(err)
}

func teamFactCopyFailureHistory(row model.TeamProjectFactCapture, code string, now int64) (model.TeamDocument, error) {
	type failure struct {
		Attempt int64  `json:"attempt"`
		Policy  string `json:"policy"`
		Code    string `json:"code"`
		At      int64  `json:"at"`
	}
	history := []failure{}
	if row.FailureHistoryJSON != "" && common.Unmarshal([]byte(row.FailureHistoryJSON), &history) != nil {
		return "", errors.New("team_fact_copy_failure_history_invalid")
	}
	history = append(history, failure{row.CopyAttempt, row.CopyPolicy, code, now})
	raw, err := common.Marshal(history)
	if err != nil {
		return "", errors.New("team_fact_copy_failure_history_encode")
	}
	return model.TeamDocument(raw), nil
}

type teamFactCopyStageError struct {
	Source, Stage string
	Cause         error
}

func (e *teamFactCopyStageError) Error() string {
	return "team_fact_copy_" + e.Source + "_" + e.Stage + teamFactSQLFailureClass(e.Cause)
}
func (e *teamFactCopyStageError) Unwrap() error { return e.Cause }

// Only numeric/SQLSTATE classification is durable. Never use driver error
// message text, which can contain SQL, original values, paths or credentials.
func teamFactSQLFailureClass(err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return "_deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "_canceled"
	}
	var mysql *mysqlDriver.MySQLError
	if errors.As(err, &mysql) {
		return "_mysql_" + strconv.FormatUint(uint64(mysql.Number), 10)
	}
	var state interface{ SQLState() string }
	if errors.As(err, &state) {
		value := strings.ToLower(state.SQLState())
		if len(value) == 5 && regexp.MustCompile(`^[a-z0-9]{5}$`).MatchString(value) {
			return "_sqlstate_" + value
		}
	}
	var sqlite interface{ Code() int }
	if errors.As(err, &sqlite) && sqlite.Code() >= 0 {
		return "_sqlite_" + strconv.Itoa(sqlite.Code())
	}
	return "_database_error"
}

func teamFactTransactionalTables() []string {
	tables := []string{"team_project_fact_captures", "team_project_fact_capture_sources", "team_project_fact_pages", "team_project_fact_capture_heads"}
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		tables = append(tables, spec.SourceTable, spec.StagingTable)
	}
	return tables
}

func (s TeamProjectFactCaptureService) verifyFactCaptureReceipt(ctx context.Context, row model.TeamProjectFactCapture) error {
	counts := map[string]int64{}
	bytes := map[string]int64{}
	if common.Unmarshal([]byte(row.SourceCountsJSON), &counts) != nil || common.Unmarshal([]byte(row.SourceBytesJSON), &bytes) != nil {
		return errors.New("team_fact_staged_receipt_invalid")
	}
	specs := model.TeamProjectFactSourceSpecs()
	if len(counts) != len(specs) || len(bytes) != len(specs) {
		return errors.New("team_fact_staged_receipt_incomplete")
	}
	var checkpoints []model.TeamProjectFactCaptureSource
	if err := s.DB.WithContext(ctx).Where("capture_id = ?", row.ID).Limit(len(specs) + 1).Find(&checkpoints).Error; err != nil {
		return errors.New("team_fact_staged_checkpoint_unconfirmed")
	}
	if len(checkpoints) != len(specs) {
		return errors.New("team_fact_staged_checkpoint_incomplete")
	}
	byKind := map[string]model.TeamProjectFactCaptureSource{}
	for _, checkpoint := range checkpoints {
		byKind[checkpoint.SourceKind] = checkpoint
	}
	for _, spec := range specs {
		count, exists := counts[spec.Kind]
		size, sizeExists := bytes[spec.Kind]
		checkpoint, found := byKind[spec.Kind]
		if !exists || !sizeExists || !found || count < 0 || size < 0 || checkpoint.ExpectedRows != count {
			return errors.New("team_fact_staged_count_mismatch")
		}
	}
	return nil
}

func teamFactRequireTransactionalEngines(tx *gorm.DB) error {
	if tx.Dialector.Name() == "mysql" {
		// The SERIALIZABLE plan requires transactional source AND staging
		// tables. This is a query, never a shared engine/configuration change.
		for _, table := range teamFactTransactionalTables() {
			var engine string
			if err := tx.Raw("SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ?", table).Scan(&engine).Error; err != nil {
				return &teamFactCopyStageError{Source: "schema", Stage: "engine_query", Cause: err}
			}
			if !strings.EqualFold(engine, "InnoDB") {
				return errors.New("team_fact_copy_transactional_engine_required")
			}
		}
	}
	return nil
}
