package service

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamProjectFactCanonicalSchema = "team-project-fact-canonical/v2"
const teamFactPageCellLimit int64 = 8 << 20
const teamFactPageRowLimit int64 = 16 << 20
const teamFactPageReadLimit int64 = 32 << 20
const teamFactPageJSONLimit = 2 << 20

type TeamProjectFactPageService struct {
	DB              *gorm.DB
	Now             func() time.Time
	pageTransaction func(*gorm.DB, func(*gorm.DB) error) error
}

// A length gate does not read or hash the original. The receipt identifies
// only the fixed staged cell and the checkpoint at which it was rejected.
type TeamProjectFactSourceFailureDetail struct {
	Schema              string `json:"schema"`
	CaptureID           string `json:"capture_id"`
	SourceKind          string `json:"source_kind"`
	SourceID            string `json:"source_id"`
	Column              string `json:"column"`
	Code                string `json:"code"`
	CanonicalPolicy     string `json:"canonical_policy"`
	Condition           string `json:"condition"`
	MeasuredBytes       int64  `json:"measured_bytes"`
	CellLimit           int64  `json:"cell_limit"`
	OriginalSHA256State string `json:"original_sha256_state"`
	LastTextID          string `json:"last_text_id"`
	LastNumericID       int64  `json:"last_numeric_id"`
	ProcessedRows       int64  `json:"processed_rows"`
	ExpectedRows        int64  `json:"expected_rows"`
	SourceRevision      int64  `json:"source_revision"`
}
type teamFactPageSourceError struct {
	Detail TeamProjectFactSourceFailureDetail
}

func (e *teamFactPageSourceError) Error() string { return e.Detail.Code }

type teamFactPageAttempt struct {
	Capture model.TeamProjectFactCapture
	Page    *model.TeamProjectFactPage
}

// Shared metadata for the B1 SQL equality check and B2 canonical digest. SQL
// consumers must use these exact mappings rather than recreate the policy.
type TeamProjectFactCanonicalColumn struct {
	Column         string
	Normalizer     string
	StringMappings [][2]string
}

func TeamProjectFactCanonicalColumns(spec model.TeamProjectFactSourceSpec) []TeamProjectFactCanonicalColumn {
	columns := teamFactCanonicalColumns(spec)
	out := make([]TeamProjectFactCanonicalColumn, 0, len(columns))
	for _, column := range columns {
		field := TeamProjectFactCanonicalColumn{Column: column, Normalizer: "identity/v1"}
		if spec.Kind == "repository_bindings" && column == "state" {
			field.Normalizer = "repository-authorization-state/v1"
			field.StringMappings = [][2]string{{"verified", "authorized"}}
		}
		out = append(out, field)
	}
	return out
}

type TeamProjectFactFieldSummary struct {
	Column string `json:"column"`
	Type   string `json:"type"`
	Null   bool   `json:"null"`
	Scalar string `json:"scalar,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
}

// CaptureID + SourceKind + ID + Column is the fixed private original reference.
// No original text or arbitrary filesystem/database selector is exposed.
type TeamProjectFactPageEntry struct {
	ID        string                        `json:"id"`
	RowDigest string                        `json:"row_digest"`
	Fields    []TeamProjectFactFieldSummary `json:"fields"`
}
type TeamProjectFactPagePayload struct {
	Schema          string                     `json:"schema"`
	CaptureID       string                     `json:"capture_id"`
	SourceKind      string                     `json:"source_kind"`
	PageNo          int64                      `json:"page_no"`
	ProcessedBefore int64                      `json:"processed_before"`
	ProcessedAfter  int64                      `json:"processed_after"`
	RollingBefore   string                     `json:"rolling_before"`
	RollingAfter    string                     `json:"rolling_after"`
	Entries         []TeamProjectFactPageEntry `json:"entries"`
}

func (s TeamProjectFactPageService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}
func teamFactPageHash(domain string, values ...string) string {
	h := sha256.New()
	for _, value := range append([]string{domain}, values...) {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(value)))
		_, _ = h.Write(size[:])
		_, _ = io.WriteString(h, value)
	}
	return hex.EncodeToString(h.Sum(nil))
}
func teamFactPageSeed(kind string) string {
	return teamFactPageHash(TeamProjectFactCanonicalSchema+":source", kind)
}

func teamFactCanonicalColumns(spec model.TeamProjectFactSourceSpec) []string {
	excluded := map[string]bool{"updated_at": true}
	switch spec.Kind {
	case "repository_bindings":
		for _, c := range []string{"verified_commit", "verified_at", "git_object_format"} {
			excluded[c] = true
		}
	case "tasks":
		excluded["result_review_due_at"] = true
	case "result_review_episodes":
		excluded["revision"] = true
	case "document_versions":
		for _, c := range []string{"data_version", "archive_git_commit", "object_ref"} {
			excluded[c] = true
		}
	case "expert_escalations":
		excluded["version"] = true
	}
	columns := []string{}
	for _, c := range spec.Columns {
		if !excluded[c] {
			columns = append(columns, c)
		}
	}
	return columns
}

func (s TeamProjectFactPageService) scope(ctx context.Context, db *gorm.DB, userID int, projectID, captureID string) (*model.TeamProjectFactCapture, error) {
	p, err := (TeamDashboardService{DB: db}).project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	var row model.TeamProjectFactCapture
	if err = db.WithContext(ctx).First(&row, "id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", captureID, p.OwnerKey, p.ID, userID, p.AnswerUserID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, model.ErrTeamNotFound
		}
		return nil, err
	}
	if p.RepositoryBindingID != row.BindingID {
		return nil, errors.New("team_fact_page_authorization_changed")
	}
	if row.BindingID != "" {
		var binding model.TeamProjectRepositoryBinding
		if err = db.WithContext(ctx).First(&binding, "id = ? AND owner_key = ? AND project_id = ? AND revision = ?", row.BindingID, row.OwnerKey, row.ProjectID, row.BindingRevision).Error; err != nil {
			return nil, errors.New("team_fact_page_authorization_changed")
		}
		if !binding.Private || binding.AuthorizationRef == "" || (binding.State != "authorized" && binding.State != "verified") {
			return nil, errors.New("team_fact_page_authorization_changed")
		}
	}
	digest, err := TeamProjectFactSourceColumnsDigest()
	if err != nil {
		return nil, err
	}
	if row.SchemaVersion != TeamProjectFactSchema || row.SourceColumnsDigest != digest {
		return nil, errors.New("team_fact_page_schema_changed")
	}
	if row.CancelRequested || row.State == "canceled" {
		return nil, errors.New("team_fact_page_canceled")
	}
	if row.State != "staged" && row.State != "ready" {
		return nil, errors.New("team_fact_page_cut_not_staged")
	}
	return &row, nil
}

func teamFactPageSources(ctx context.Context, db *gorm.DB, row model.TeamProjectFactCapture) ([]model.TeamProjectFactCaptureSource, error) {
	var counts map[string]int64
	if common.DecodeJsonStrict([]byte(row.SourceCountsJSON), &counts) != nil {
		return nil, errors.New("team_fact_page_source_counts_invalid")
	}
	specs := model.TeamProjectFactSourceSpecs()
	var sources []model.TeamProjectFactCaptureSource
	if err := db.WithContext(ctx).Where("capture_id = ?", row.ID).Limit(len(specs) + 1).Find(&sources).Error; err != nil {
		return nil, err
	}
	if len(specs) != 15 || len(counts) != len(specs) || len(sources) != len(specs) {
		return nil, errors.New("team_fact_page_source_set_incomplete")
	}
	byKind := map[string]model.TeamProjectFactCaptureSource{}
	for _, source := range sources {
		byKind[source.SourceKind] = source
	}
	ordered := make([]model.TeamProjectFactCaptureSource, 0, len(specs))
	for _, spec := range specs {
		expected, ok := counts[spec.Kind]
		source, exists := byKind[spec.Kind]
		if !ok || !exists || expected < 0 || source.ExpectedRows != expected || source.ProcessedRows < 0 || source.ProcessedRows > expected || source.PageCount < 0 || source.CanonicalBytes < 0 || source.Revision < 1 {
			return nil, errors.New("team_fact_page_source_counts_invalid")
		}
		if source.State == "complete" && (source.ProcessedRows != expected || source.PageCount == 0 || len(source.RollingDigest) != 64) {
			return nil, errors.New("team_fact_page_checkpoint_invalid")
		}
		ordered = append(ordered, source)
	}
	return ordered, nil
}

func teamFactPageKeyExpression(db *gorm.DB, numeric bool) (string, error) {
	key, err := teamFactQuote(db, "id")
	if err != nil {
		return "", err
	}
	if numeric {
		return key, nil
	}
	switch db.Dialector.Name() {
	case "sqlite":
		return key + " COLLATE BINARY", nil
	case "mysql":
		return "CAST(" + key + " AS BINARY)", nil
	case "postgres":
		return key + ` COLLATE "C"`, nil
	}
	return "", errors.New("team_fact_page_dialect_unsupported")
}
func teamFactPageKeys(ctx context.Context, db *gorm.DB, spec model.TeamProjectFactSourceSpec, source model.TeamProjectFactCaptureSource, limit int) ([]string, error) {
	expr, err := teamFactPageKeyExpression(db, spec.IDNumeric)
	if err != nil {
		return nil, err
	}
	q := db.WithContext(ctx).Table(spec.StagingTable).Select("id").Where("capture_id = ?", source.CaptureID)
	if source.ProcessedRows > 0 {
		if spec.IDNumeric {
			q = q.Where(expr+" > ?", source.LastNumericID)
		} else {
			q = q.Where(expr+" > ?", source.LastTextID)
		}
	}
	rows, err := q.Order(expr + " ASC").Limit(limit).Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys := []string{}
	for rows.Next() {
		var value any
		if err = rows.Scan(&value); err != nil {
			return nil, err
		}
		key := ""
		if spec.IDNumeric {
			n, e := teamFactPageInteger(value)
			if e != nil {
				return nil, e
			}
			key = strconv.FormatInt(n, 10)
		} else {
			key, err = teamFactPageString(value)
			if err != nil || key == "" || len(key) > 256 || !utf8.ValidString(key) {
				return nil, errors.New("team_fact_page_source_key_invalid")
			}
		}
		keys = append(keys, key)
	}
	return keys, rows.Err()
}
func teamFactPageString(v any) (string, error) {
	switch x := v.(type) {
	case string:
		return x, nil
	case []byte:
		return string(x), nil
	}
	return "", errors.New("team_fact_page_string_type_invalid")
}
func teamFactPageInteger(v any) (int64, error) {
	switch x := v.(type) {
	case int64:
		return x, nil
	case int:
		return int64(x), nil
	case int32:
		return int64(x), nil
	case []byte:
		n, e := strconv.ParseInt(string(x), 10, 64)
		if e == nil {
			return n, nil
		}
	case string:
		n, e := strconv.ParseInt(x, 10, 64)
		if e == nil {
			return n, nil
		}
	}
	return 0, errors.New("team_fact_page_integer_type_invalid")
}
func teamFactPageTypes(spec model.TeamProjectFactSourceSpec) (map[string]reflect.Kind, error) {
	t := reflect.TypeOf(spec.Model)
	if t == nil || t.Kind() != reflect.Pointer || t.Elem().Kind() != reflect.Struct {
		return nil, errors.New("team_fact_page_type_schema_invalid")
	}
	t = t.Elem()
	out := map[string]reflect.Kind{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		column := ""
		for _, tag := range strings.Split(f.Tag.Get("gorm"), ";") {
			if strings.HasPrefix(tag, "column:") {
				column = strings.TrimPrefix(tag, "column:")
			}
		}
		kind := f.Type
		if kind.Kind() == reflect.Pointer {
			kind = kind.Elem()
		}
		if column != "" {
			out[column] = kind.Kind()
		}
	}
	return out, nil
}
func teamFactPageKeyValue(spec model.TeamProjectFactSourceSpec, key string) any {
	if spec.IDNumeric {
		n, _ := strconv.ParseInt(key, 10, 64)
		return n
	}
	return key
}

// Measure before loading strings, then read at most one bounded staged row.
// The raw body is discarded once its exact byte digest/reference is recorded.
func teamFactPageRow(ctx context.Context, db *gorm.DB, spec model.TeamProjectFactSourceSpec, captureID, key string, remaining int64) (TeamProjectFactPageEntry, int64, int64, error) {
	entry := TeamProjectFactPageEntry{ID: key, Fields: []TeamProjectFactFieldSummary{}}
	policy := TeamProjectFactCanonicalColumns(spec)
	columns := make([]string, 0, len(policy))
	for _, field := range policy {
		columns = append(columns, field.Column)
	}
	types, err := teamFactPageTypes(spec)
	if err != nil {
		return entry, 0, 0, err
	}
	stringColumns, measure := []string{}, []string{}
	for _, column := range columns {
		kind, ok := types[column]
		if !ok {
			return entry, 0, 0, errors.New("team_fact_page_type_schema_invalid")
		}
		if kind == reflect.String {
			q, e := teamFactQuote(db, column)
			if e != nil {
				return entry, 0, 0, e
			}
			expr := "OCTET_LENGTH(" + q + ")"
			if db.Dialector.Name() == "sqlite" {
				expr = "LENGTH(CAST(" + q + " AS BLOB))"
			}
			stringColumns = append(stringColumns, column)
			measure = append(measure, expr)
		}
	}
	lengths := map[string]sql.NullInt64{}
	var bytesRead int64
	if len(measure) > 0 {
		values := make([]sql.NullInt64, len(measure))
		dest := make([]any, len(measure))
		for i := range values {
			dest[i] = &values[i]
		}
		r := db.WithContext(ctx).Table(spec.StagingTable).Select(strings.Join(measure, ",")).Where("capture_id = ? AND id = ?", captureID, teamFactPageKeyValue(spec, key)).Row()
		if err = r.Scan(dest...); err != nil {
			return entry, 0, 0, errors.New("team_fact_page_staged_row_missing")
		}
		for i, value := range values {
			lengths[stringColumns[i]] = value
			if value.Valid {
				if value.Int64 < 0 {
					return entry, 0, 0, errors.New("team_fact_page_original_length_invalid")
				}
				if value.Int64 > teamFactPageCellLimit {
					return entry, 0, 0, &teamFactPageSourceError{Detail: TeamProjectFactSourceFailureDetail{
						Schema: "team-project-fact-source-failure/v1", CaptureID: captureID, SourceKind: spec.Kind, SourceID: key, Column: stringColumns[i],
						Code: "team_fact_page_original_cell_capacity", CanonicalPolicy: TeamProjectFactCanonicalSchema, Condition: "measured_bytes>cell_limit",
						MeasuredBytes: value.Int64, CellLimit: teamFactPageCellLimit, OriginalSHA256State: "not_computed_length_gate",
					}}
				}
				bytesRead += value.Int64
			}
		}
	}
	if bytesRead > teamFactPageRowLimit {
		return entry, 0, 0, errors.New("team_fact_page_original_row_capacity")
	}
	if bytesRead > remaining {
		return entry, bytesRead, 0, io.ErrShortBuffer
	}
	values := make([]any, len(columns))
	dest := make([]any, len(columns))
	for i := range values {
		dest[i] = &values[i]
	}
	if err = db.WithContext(ctx).Table(spec.StagingTable).Select(columns).Where("capture_id = ? AND id = ?", captureID, teamFactPageKeyValue(spec, key)).Row().Scan(dest...); err != nil {
		return entry, 0, 0, errors.New("team_fact_page_staged_row_missing")
	}
	for i, column := range columns {
		field := TeamProjectFactFieldSummary{Column: column, Null: values[i] == nil}
		kind := types[column]
		switch kind {
		case reflect.String:
			field.Type = "string"
		case reflect.Bool:
			field.Type = "bool"
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			field.Type = "int64"
		default:
			return entry, 0, 0, errors.New("team_fact_page_type_schema_invalid")
		}
		if field.Null {
			if kind == reflect.String && lengths[column].Valid {
				return entry, 0, 0, errors.New("team_fact_page_staged_row_changed")
			}
			entry.Fields = append(entry.Fields, field)
			continue
		}
		switch kind {
		case reflect.String:
			value, e := teamFactPageString(values[i])
			if e != nil {
				return entry, 0, 0, e
			}
			measured := lengths[column]
			if !measured.Valid || int64(len(value)) != measured.Int64 {
				return entry, 0, 0, errors.New("team_fact_page_staged_row_changed")
			}
			for _, mapping := range policy[i].StringMappings {
				if value == mapping[0] {
					value = mapping[1]
					break
				}
			}
			field.Bytes = int64(len(value))
			field.SHA256 = TeamBytesDigest([]byte(value))
		case reflect.Bool:
			if value, ok := values[i].(bool); ok {
				field.Scalar = strconv.FormatBool(value)
			} else {
				n, e := teamFactPageInteger(values[i])
				if e != nil || n < 0 || n > 1 {
					return entry, 0, 0, errors.New("team_fact_page_boolean_type_invalid")
				}
				field.Scalar = strconv.FormatBool(n == 1)
			}
		default:
			n, e := teamFactPageInteger(values[i])
			if e != nil {
				return entry, 0, 0, e
			}
			field.Scalar = strconv.FormatInt(n, 10)
		}
		entry.Fields = append(entry.Fields, field)
	}
	canonical, err := common.Marshal(entry.Fields)
	if err != nil {
		return entry, 0, 0, err
	}
	entry.RowDigest = teamFactPageHash(TeamProjectFactCanonicalSchema+":row", spec.Kind, key, string(canonical))
	return entry, bytesRead, int64(len(canonical)), nil
}

func teamFactPageDecode(row model.TeamProjectFactPage) (*TeamProjectFactPagePayload, error) {
	if len(row.PayloadJSON) > teamFactPageJSONLimit || TeamBytesDigest([]byte(row.PayloadJSON)) != row.PayloadSHA256 || teamFactPageHash(TeamProjectFactCanonicalSchema+":page", row.PreviousPageDigest, row.PayloadSHA256) != row.PageDigest {
		return nil, errors.New("team_fact_page_integrity")
	}
	var p TeamProjectFactPagePayload
	if common.Unmarshal([]byte(row.PayloadJSON), &p) != nil || p.Schema != TeamProjectFactCanonicalSchema || p.CaptureID != row.CaptureID || p.SourceKind != row.PageKind || p.PageNo != row.PageNo || int64(len(p.Entries)) != row.ItemCount || p.ProcessedAfter-p.ProcessedBefore != row.ItemCount {
		return nil, errors.New("team_fact_page_identity_invalid")
	}
	if len(p.Entries) > 0 && (p.Entries[0].ID != row.FirstKey || p.Entries[len(p.Entries)-1].ID != row.LastKey) {
		return nil, errors.New("team_fact_page_identity_invalid")
	}
	rolling := p.RollingBefore
	for _, entry := range p.Entries {
		raw, e := common.Marshal(entry.Fields)
		if e != nil || teamFactPageHash(TeamProjectFactCanonicalSchema+":row", p.SourceKind, entry.ID, string(raw)) != entry.RowDigest {
			return nil, errors.New("team_fact_page_row_integrity")
		}
		rolling = teamFactPageHash(TeamProjectFactCanonicalSchema+":chain", rolling, entry.RowDigest)
	}
	if rolling != p.RollingAfter {
		return nil, errors.New("team_fact_page_row_chain_invalid")
	}
	return &p, nil
}
func teamFactPageCheckpoint(ctx context.Context, db *gorm.DB, spec model.TeamProjectFactSourceSpec, source model.TeamProjectFactCaptureSource) (string, string, error) {
	if source.PageCount == 0 {
		if source.ProcessedRows != 0 || source.RollingDigest != "" || source.LastTextID != "" || source.LastNumericID != 0 {
			return "", "", errors.New("team_fact_page_checkpoint_invalid")
		}
		return teamFactPageSeed(spec.Kind), "", nil
	}
	var tail model.TeamProjectFactPage
	if err := db.WithContext(ctx).First(&tail, "capture_id = ? AND page_kind = ? AND page_no = ?", source.CaptureID, source.SourceKind, source.PageCount-1).Error; err != nil {
		return "", "", errors.New("team_fact_page_checkpoint_missing")
	}
	p, err := teamFactPageDecode(tail)
	if err != nil {
		return "", "", err
	}
	key := source.LastTextID
	if spec.IDNumeric && source.ProcessedRows > 0 {
		key = strconv.FormatInt(source.LastNumericID, 10)
	}
	if p.ProcessedAfter != source.ProcessedRows || p.RollingAfter != source.RollingDigest || tail.LastKey != key {
		return "", "", errors.New("team_fact_page_checkpoint_invalid")
	}
	return source.RollingDigest, tail.PageDigest, nil
}

func (s TeamProjectFactPageService) Advance(ctx context.Context, userID int, projectID, captureID string, pageSize int) (*model.TeamProjectFactCapture, error) {
	if pageSize == 0 {
		pageSize = 128
	}
	if pageSize < 1 || pageSize > 256 {
		return nil, errors.New("team_fact_page_size_invalid")
	}
	row, err := s.scope(ctx, s.DB, userID, projectID, captureID)
	if err != nil {
		return nil, err
	}
	if row.State == "ready" {
		return row, nil
	}
	if row.NextRetryAt > s.now() {
		return row, errors.New("team_fact_page_retry_deferred")
	}
	var active *model.TeamProjectFactCaptureSource
	var attempt *teamFactPageAttempt
	transaction := s.pageTransaction
	if transaction == nil {
		transaction = func(db *gorm.DB, work func(*gorm.DB) error) error { return db.Transaction(work) }
	}
	err = transaction(s.DB.WithContext(ctx), func(tx *gorm.DB) error {
		// First SQL obtains SQLite's writer slot before any stage read.
		claim := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND state = ? AND cancel_requested = ?", row.ID, row.Revision, "staged", false).Update("revision", row.Revision+1)
		if claim.Error != nil {
			return claim.Error
		}
		if claim.RowsAffected != 1 {
			return errors.New("team_fact_page_capture_cas")
		}
		if _, e := s.scope(ctx, tx, userID, projectID, captureID); e != nil {
			return e
		}
		sources, e := teamFactPageSources(ctx, tx, *row)
		if e != nil {
			return e
		}
		specs := model.TeamProjectFactSourceSpecs()
		for i, source := range sources {
			if source.State != "complete" {
				copy := source
				active = &copy
				if e = s.advanceSource(ctx, tx, *row, specs[i], copy, pageSize); e != nil {
					return e
				}
				break
			}
		}
		sources, e = teamFactPageSources(ctx, tx, *row)
		if e != nil {
			return e
		}
		complete := true
		for _, source := range sources {
			if source.State != "complete" {
				complete = false
				break
			}
		}
		if complete {
			if e = s.finish(ctx, tx, *row, sources); e != nil {
				return e
			}
		}
		pending := &teamFactPageAttempt{}
		if e = tx.First(&pending.Capture, "id = ?", row.ID).Error; e != nil {
			return e
		}
		if active != nil {
			pending.Page = &model.TeamProjectFactPage{}
			if e = tx.First(pending.Page, "capture_id = ? AND page_kind = ? AND page_no = ?", row.ID, active.SourceKind, active.PageCount).Error; e != nil {
				return e
			}
		}
		attempt = pending
		return nil
	})
	if err != nil {
		if reconciled, committed, readErr := s.reconcilePageAttempt(ctx, *row, attempt); readErr != nil {
			return row, readErr
		} else if committed {
			return reconciled, nil
		}
		if saveErr := s.recordFailure(ctx, *row, active, err); saveErr != nil {
			// A competing commit may have won between the read and failure CAS.
			if reconciled, committed, _ := s.reconcilePageAttempt(ctx, *row, attempt); committed {
				return reconciled, nil
			}
			return row, errors.New("team_fact_page_outcome_unconfirmed")
		}
		return row, err
	}
	return s.scope(ctx, s.DB, userID, projectID, captureID)
}

func (s TeamProjectFactPageService) advanceSource(ctx context.Context, tx *gorm.DB, row model.TeamProjectFactCapture, spec model.TeamProjectFactSourceSpec, source model.TeamProjectFactCaptureSource, pageSize int) error {
	rolling, previous, err := teamFactPageCheckpoint(ctx, tx, spec, source)
	if err != nil {
		return err
	}
	keys, err := teamFactPageKeys(ctx, tx, spec, source, pageSize+1)
	if err != nil {
		return err
	}
	if len(keys) == 0 && source.ProcessedRows != source.ExpectedRows {
		return errors.New("team_fact_page_staged_rows_missing")
	}
	if source.ProcessedRows+int64(len(keys)) > source.ExpectedRows {
		return errors.New("team_fact_page_staged_rows_excess")
	}
	payload := TeamProjectFactPagePayload{Schema: TeamProjectFactCanonicalSchema, CaptureID: row.ID, SourceKind: spec.Kind, PageNo: source.PageCount, ProcessedBefore: source.ProcessedRows, RollingBefore: rolling, Entries: []TeamProjectFactPageEntry{}}
	var readBytes, canonicalBytes int64
	pageBytes := 4096
	for i, key := range keys {
		if i >= pageSize {
			break
		}
		entry, size, canonical, e := teamFactPageRow(ctx, tx, spec, row.ID, key, teamFactPageReadLimit-readBytes)
		if errors.Is(e, io.ErrShortBuffer) && len(payload.Entries) > 0 {
			break
		}
		if e != nil {
			return e
		}
		encoded, e := common.Marshal(entry)
		if e != nil {
			return e
		}
		if pageBytes+len(encoded) > teamFactPageJSONLimit {
			if len(payload.Entries) > 0 {
				break
			}
			return errors.New("team_fact_page_payload_capacity")
		}
		readBytes += size
		canonicalBytes += canonical
		pageBytes += len(encoded) + 1
		payload.Entries = append(payload.Entries, entry)
		rolling = teamFactPageHash(TeamProjectFactCanonicalSchema+":chain", rolling, entry.RowDigest)
	}
	payload.ProcessedAfter = source.ProcessedRows + int64(len(payload.Entries))
	payload.RollingAfter = rolling
	complete := payload.ProcessedAfter == source.ExpectedRows
	if len(payload.Entries) == 0 && !complete {
		return errors.New("team_fact_page_no_progress")
	}
	raw, err := common.Marshal(payload)
	if err != nil {
		return err
	}
	if len(raw) > teamFactPageJSONLimit {
		return errors.New("team_fact_page_payload_capacity")
	}
	page := model.TeamProjectFactPage{CaptureID: row.ID, PageKind: spec.Kind, PageNo: source.PageCount, ItemCount: int64(len(payload.Entries)), PayloadJSON: model.TeamDocument(raw), PayloadSHA256: TeamBytesDigest(raw), PreviousPageDigest: previous, CreatedAt: s.now()}
	updates := map[string]any{"processed_rows": payload.ProcessedAfter, "rolling_digest": rolling, "canonical_bytes": source.CanonicalBytes + canonicalBytes, "page_count": source.PageCount + 1, "revision": source.Revision + 1, "updated_at": s.now(), "failure_code": "", "failure_detail_json": "", "state": "pending"}
	if len(payload.Entries) > 0 {
		page.FirstKey = payload.Entries[0].ID
		page.LastKey = payload.Entries[len(payload.Entries)-1].ID
		if spec.IDNumeric {
			n, _ := strconv.ParseInt(page.LastKey, 10, 64)
			updates["last_numeric_id"] = n
		} else {
			updates["last_text_id"] = page.LastKey
		}
	}
	if complete {
		updates["state"] = "complete"
	}
	page.PageDigest = teamFactPageHash(TeamProjectFactCanonicalSchema+":page", previous, page.PayloadSHA256)
	if err = tx.Create(&page).Error; err != nil {
		return err
	}
	u := tx.Model(&model.TeamProjectFactCaptureSource{}).Where("capture_id = ? AND source_kind = ? AND revision = ? AND processed_rows = ? AND page_count = ?", row.ID, spec.Kind, source.Revision, source.ProcessedRows, source.PageCount).Updates(updates)
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_page_source_cas")
	}
	root := teamFactPageHash(TeamProjectFactCanonicalSchema+":page-root", row.ResultPageRoot, spec.Kind, strconv.FormatInt(page.PageNo, 10), page.PageDigest)
	u = tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND state = ?", row.ID, row.Revision+1, "staged").Updates(map[string]any{"result_page_root": root, "result_page_count": row.ResultPageCount + 1, "failure_code": "", "next_retry_at": 0, "updated_at": s.now()})
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_page_capture_cas")
	}
	return nil
}

// Reconcile the exact attempted page. A driver COMMIT error must not overwrite
// durable progress or trigger the same page again. An unchanged revision is
// only permission to attempt the original-revision failure CAS.
func (s TeamProjectFactPageService) reconcilePageAttempt(ctx context.Context, before model.TeamProjectFactCapture, attempt *teamFactPageAttempt) (*model.TeamProjectFactCapture, bool, error) {
	probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	current, err := s.scope(probe, s.DB, before.UserID, before.ProjectID, before.ID)
	if err != nil {
		return nil, false, errors.New("team_fact_page_outcome_unconfirmed")
	}
	if current.Revision == before.Revision && current.State == before.State && current.ResultPageCount == before.ResultPageCount && current.ResultPageRoot == before.ResultPageRoot {
		return current, false, nil
	}
	if attempt == nil || current.Revision < attempt.Capture.Revision || current.ResultPageCount < attempt.Capture.ResultPageCount {
		return current, false, errors.New("team_fact_page_outcome_unconfirmed")
	}
	if current.ResultPageCount == attempt.Capture.ResultPageCount && current.ResultPageRoot != attempt.Capture.ResultPageRoot {
		return current, false, errors.New("team_fact_page_outcome_unconfirmed")
	}
	if attempt.Page != nil {
		var page model.TeamProjectFactPage
		if err = s.DB.WithContext(probe).First(&page, "capture_id = ? AND page_kind = ? AND page_no = ?", before.ID, attempt.Page.PageKind, attempt.Page.PageNo).Error; err != nil {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
		if page.PayloadSHA256 != attempt.Page.PayloadSHA256 || page.PageDigest != attempt.Page.PageDigest || page.PreviousPageDigest != attempt.Page.PreviousPageDigest {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
		payload, e := teamFactPageDecode(page)
		if e != nil {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
		sources, e := teamFactPageSources(probe, s.DB, *current)
		if e != nil {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
		found := false
		for i, source := range sources {
			if source.SourceKind != page.PageKind {
				continue
			}
			found = source.PageCount > page.PageNo && source.ProcessedRows >= payload.ProcessedAfter
			if _, _, e = teamFactPageCheckpoint(probe, s.DB, model.TeamProjectFactSourceSpecs()[i], source); e != nil {
				found = false
			}
			break
		}
		if !found {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
	}
	if attempt.Capture.State == "ready" {
		if current.State != "ready" || current.SourceDigest != attempt.Capture.SourceDigest || current.DataVersion != attempt.Capture.DataVersion || VerifyTeamProjectFactReady(probe, s.DB, *current) != nil {
			return current, false, errors.New("team_fact_page_outcome_unconfirmed")
		}
	}
	return current, true, nil
}

func teamFactPageReadyDigest(ctx context.Context, tx *gorm.DB, row model.TeamProjectFactCapture, sources []model.TeamProjectFactCaptureSource) (string, int64, error) {
	specs := model.TeamProjectFactSourceSpecs()
	root := teamFactPageHash(TeamProjectFactCanonicalSchema+":root", row.OwnerKey, row.ProjectID, row.BindingID, strconv.FormatInt(row.BindingRevision, 10), row.SourceColumnsDigest)
	var pageCount int64
	for i, source := range sources {
		if source.State != "complete" || source.ProcessedRows != source.ExpectedRows {
			return "", 0, errors.New("team_fact_page_sources_incomplete")
		}
		if _, _, err := teamFactPageCheckpoint(ctx, tx, specs[i], source); err != nil {
			return "", 0, err
		}
		var count int64
		if err := tx.WithContext(ctx).Table(specs[i].StagingTable).Where("capture_id = ?", row.ID).Count(&count).Error; err != nil {
			return "", 0, err
		}
		if count != source.ExpectedRows {
			return "", 0, errors.New("team_fact_page_staged_rows_changed")
		}
		remaining, err := teamFactPageKeys(ctx, tx, specs[i], source, 1)
		if err != nil {
			return "", 0, err
		}
		if len(remaining) != 0 {
			return "", 0, errors.New("team_fact_page_staged_rows_excess")
		}
		root = teamFactPageHash(TeamProjectFactCanonicalSchema+":root-source", root, source.SourceKind, strconv.FormatInt(source.ProcessedRows, 10), source.RollingDigest)
		pageCount += source.PageCount
	}
	var actualPages int64
	if err := tx.Model(&model.TeamProjectFactPage{}).Where("capture_id = ?", row.ID).Count(&actualPages).Error; err != nil {
		return "", 0, err
	}
	if actualPages != pageCount {
		return "", 0, errors.New("team_fact_page_result_pages_missing")
	}
	return root, pageCount, nil
}

// This validates an already-authorized fixed receipt without writing or
// replacing its staged facts with current live values. Callers retain their
// own current user/project/binding authorization checks.
func VerifyTeamProjectFactReady(ctx context.Context, db *gorm.DB, row model.TeamProjectFactCapture) error {
	columns, err := TeamProjectFactSourceColumnsDigest()
	if err != nil {
		return err
	}
	if row.State != "ready" || row.SchemaVersion != TeamProjectFactSchema || row.SourceColumnsDigest != columns || row.CancelRequested {
		return errors.New("team_fact_page_ready_receipt_invalid")
	}
	sources, err := teamFactPageSources(ctx, db, row)
	if err != nil {
		return err
	}
	digest, count, err := teamFactPageReadyDigest(ctx, db, row, sources)
	if err != nil {
		return err
	}
	if row.SourceDigest != digest || row.DataVersion != "project-facts-v2-"+digest || row.ResultPageCount != count {
		return errors.New("team_fact_page_ready_receipt_invalid")
	}
	return nil
}

func (s TeamProjectFactPageService) finish(ctx context.Context, tx *gorm.DB, row model.TeamProjectFactCapture, sources []model.TeamProjectFactCaptureSource) error {
	root, pageCount, err := teamFactPageReadyDigest(ctx, tx, row, sources)
	if err != nil {
		return err
	}
	u := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND state = ? AND result_page_count = ?", row.ID, row.Revision+1, "staged", pageCount).Updates(map[string]any{"state": "ready", "source_digest": root, "data_version": "project-facts-v2-" + root, "ready_at": s.now(), "failure_code": "", "next_retry_at": 0, "updated_at": s.now()})
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_page_ready_cas")
	}
	return nil
}

func (s TeamProjectFactPageService) recordFailure(ctx context.Context, row model.TeamProjectFactCapture, source *model.TeamProjectFactCaptureSource, cause error) error {
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	code := teamFactCopyErrorCode(cause)
	var detail *TeamProjectFactSourceFailureDetail
	var sourceError *teamFactPageSourceError
	if errors.As(cause, &sourceError) && source != nil {
		copy := sourceError.Detail
		if copy.CaptureID != row.ID || copy.SourceKind != source.SourceKind || copy.CanonicalPolicy != TeamProjectFactCanonicalSchema {
			return errors.New("team_fact_page_failure_identity_invalid")
		}
		copy.LastTextID, copy.LastNumericID = source.LastTextID, source.LastNumericID
		copy.ProcessedRows, copy.ExpectedRows, copy.SourceRevision = source.ProcessedRows, source.ExpectedRows, source.Revision+1
		detail = &copy
	}
	history := []json.RawMessage{}
	if row.FailureHistoryJSON != "" && common.Unmarshal([]byte(row.FailureHistoryJSON), &history) != nil {
		return errors.New("team_fact_page_failure_history_invalid")
	}
	entry, err := common.Marshal(struct {
		Attempt int64                               `json:"attempt"`
		Policy  string                              `json:"policy"`
		Code    string                              `json:"code"`
		At      int64                               `json:"at"`
		Detail  *TeamProjectFactSourceFailureDetail `json:"detail,omitempty"`
	}{row.CopyAttempt, TeamProjectFactCanonicalSchema, code, s.now(), detail})
	if err != nil {
		return err
	}
	history = append(history, json.RawMessage(entry))
	historyRaw, err := common.Marshal(history)
	if err != nil {
		return err
	}
	detailRaw := []byte{}
	if detail != nil {
		if detailRaw, err = common.Marshal(detail); err != nil {
			return err
		}
	}
	return s.DB.WithContext(finish).Transaction(func(tx *gorm.DB) error {
		u := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND state = ?", row.ID, row.Revision, "staged").Updates(map[string]any{"failure_code": code, "failure_history_json": model.TeamDocument(historyRaw), "next_retry_at": s.now() + 60, "revision": row.Revision + 1, "updated_at": s.now()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_fact_page_failure_receipt_cas")
		}
		if source != nil {
			u = tx.Model(&model.TeamProjectFactCaptureSource{}).Where("capture_id = ? AND source_kind = ? AND revision = ?", row.ID, source.SourceKind, source.Revision).Updates(map[string]any{"failure_code": code, "failure_detail_json": model.TeamDocument(detailRaw), "revision": source.Revision + 1, "updated_at": s.now()})
			if u.Error != nil {
				return u.Error
			}
			if u.RowsAffected != 1 {
				return errors.New("team_fact_page_failure_source_cas")
			}
		}
		return nil
	})
}

func (s TeamProjectFactPageService) ReadPage(ctx context.Context, userID int, projectID, captureID, source string, pageNo int64) (*TeamProjectFactPagePayload, error) {
	if pageNo < 0 {
		return nil, errors.New("team_fact_page_number_invalid")
	}
	if _, err := s.scope(ctx, s.DB, userID, projectID, captureID); err != nil {
		return nil, err
	}
	known := false
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		known = known || source == spec.Kind
	}
	if !known {
		return nil, errors.New("team_fact_page_source_invalid")
	}
	var row model.TeamProjectFactPage
	if err := s.DB.WithContext(ctx).First(&row, "capture_id = ? AND page_kind = ? AND page_no = ?", captureID, source, pageNo).Error; err != nil {
		return nil, err
	}
	return teamFactPageDecode(row)
}
