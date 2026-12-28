package service

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"reflect"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const teamFactOriginalSchema = "team-project-fact-original/v1"
const teamFactOriginalSegmentBytes int64 = 4 << 20

// Internal archival payload, NEVER an HTTP DTO or a plain Git manifest.
// []byte is encoded as base64 so arbitrary original bytes survive JSON.
// Null distinguishes SQL NULL from an empty string or an explicit zero.
type teamFactOriginalField struct {
	Column string `json:"column"`
	Type   string `json:"type"`
	Null   bool   `json:"null"`
	Value  []byte `json:"value,omitempty"`
	Scalar string `json:"scalar,omitempty"`
}

type teamFactOriginalRow struct {
	ID              string                  `json:"id"`
	CanonicalDigest string                  `json:"canonical_digest"`
	Fields          []teamFactOriginalField `json:"fields"`
}

type teamFactOriginalSegment struct {
	Schema        string                `json:"schema"`
	CaptureID     string                `json:"capture_id"`
	ColumnsDigest string                `json:"columns_digest"`
	SourceKind    string                `json:"source_kind"`
	PageNo        int64                 `json:"page_no"`
	PageDigest    string                `json:"page_digest"`
	PageSHA256    string                `json:"page_sha256"`
	Start         int                   `json:"start"`
	Next          int                   `json:"next"`
	PageComplete  bool                  `json:"page_complete"`
	Rows          []teamFactOriginalRow `json:"rows"`
}

// All identifiers come from reviewed source specs, never caller SQL. Measure
// every string before selecting it, including columns omitted by canonical
// business equality (transport receipts and observation timestamps).
func readTeamFactOriginalRow(ctx context.Context, db *gorm.DB, spec model.TeamProjectFactSourceSpec, cut, key string, budget int64) (teamFactOriginalRow, int64, error) {
	row := teamFactOriginalRow{ID: key, Fields: []teamFactOriginalField{}}
	types, err := teamFactPageTypes(spec)
	if err != nil {
		return row, 0, err
	}
	columns, expressions := []string{}, []string{}
	for _, name := range spec.Columns {
		if types[name] == reflect.String {
			quoted, e := teamFactQuote(db, name)
			if e != nil {
				return row, 0, e
			}
			expr := "OCTET_LENGTH(" + quoted + ")"
			if db.Dialector.Name() == "sqlite" {
				expr = "LENGTH(CAST(" + quoted + " AS BLOB))"
			}
			columns = append(columns, name)
			expressions = append(expressions, expr)
		}
	}
	lengths := map[string]sql.NullInt64{}
	var size int64
	if len(columns) > 0 {
		measured := make([]sql.NullInt64, len(columns))
		dest := make([]any, len(columns))
		for i := range measured {
			dest[i] = &measured[i]
		}
		err = db.WithContext(ctx).Table(spec.StagingTable).Select(strings.Join(expressions, ",")).Where("capture_id = ? AND id = ?", cut, teamFactPageKeyValue(spec, key)).Row().Scan(dest...)
		if err != nil {
			return row, 0, err
		}
		for i, n := range measured {
			lengths[columns[i]] = n
			if !n.Valid {
				continue
			}
			if n.Int64 < 0 || n.Int64 > teamFactPageCellLimit {
				return row, 0, errors.New("team_fact_original_cell_capacity")
			}
			size += n.Int64
		}
	}
	if size > teamFactPageRowLimit {
		return row, 0, errors.New("team_fact_original_row_capacity")
	}
	if size > budget {
		return row, size, io.ErrShortBuffer
	}
	values, dest := make([]any, len(spec.Columns)), make([]any, len(spec.Columns))
	for i := range values {
		dest[i] = &values[i]
	}
	if err = db.WithContext(ctx).Table(spec.StagingTable).Select(spec.Columns).Where("capture_id = ? AND id = ?", cut, teamFactPageKeyValue(spec, key)).Row().Scan(dest...); err != nil {
		return row, 0, err
	}
	for i, name := range spec.Columns {
		f := teamFactOriginalField{Column: name, Null: values[i] == nil}
		switch types[name] {
		case reflect.String:
			f.Type = "string"
		case reflect.Bool:
			f.Type = "bool"
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			f.Type = "int64"
		default:
			return row, 0, errors.New("team_fact_original_type_invalid")
		}
		if f.Null {
			if f.Type == "string" && lengths[name].Valid {
				return row, 0, errors.New("team_fact_original_changed")
			}
			row.Fields = append(row.Fields, f)
			continue
		}
		switch f.Type {
		case "string":
			v, e := teamFactPageString(values[i])
			if e != nil {
				return row, 0, e
			}
			if !lengths[name].Valid || lengths[name].Int64 != int64(len(v)) {
				return row, 0, errors.New("team_fact_original_changed")
			}
			if len(v) > 0 {
				f.Value = []byte(v)
			}
		case "bool":
			if b, ok := values[i].(bool); ok {
				f.Scalar = strconv.FormatBool(b)
			} else {
				n, e := teamFactPageInteger(values[i])
				if e != nil || n < 0 || n > 1 {
					return row, 0, errors.New("team_fact_original_boolean_invalid")
				}
				f.Scalar = strconv.FormatBool(n == 1)
			}
		case "int64":
			n, e := teamFactPageInteger(values[i])
			if e != nil {
				return row, 0, e
			}
			f.Scalar = strconv.FormatInt(n, 10)
		}
		row.Fields = append(row.Fields, f)
	}
	// Compare the SAME read with the existing canonical receipt. Original
	// values are not normalized; e.g. verified stays verified in the archive.
	byColumn := map[string]teamFactOriginalField{}
	for _, f := range row.Fields {
		byColumn[f.Column] = f
	}
	summary := []TeamProjectFactFieldSummary{}
	for _, policy := range TeamProjectFactCanonicalColumns(spec) {
		f, ok := byColumn[policy.Column]
		if !ok {
			return row, 0, errors.New("team_fact_original_column_missing")
		}
		x := TeamProjectFactFieldSummary{Column: f.Column, Type: f.Type, Null: f.Null, Scalar: f.Scalar}
		if f.Type == "string" && !f.Null {
			v := string(f.Value)
			for _, mapping := range policy.StringMappings {
				if v == mapping[0] {
					v = mapping[1]
					break
				}
			}
			x.Bytes, x.SHA256 = int64(len(v)), TeamBytesDigest([]byte(v))
		}
		summary = append(summary, x)
	}
	encoded, err := common.Marshal(summary)
	if err != nil {
		return row, 0, err
	}
	row.CanonicalDigest = teamFactPageHash(TeamProjectFactCanonicalSchema+":row", spec.Kind, key, string(encoded))
	return row, size, nil
}

// readOriginalSegment is an archival-only internal consumer. It has no total
// project row cap. A large single row uses the existing bounded row allowance;
// subsequent rows fit the fixed segment budget, or resume at Next.
func (s TeamProjectFactPageService) readOriginalSegment(ctx context.Context, userID int, projectID, captureID, source string, pageNo int64, start int) (*teamFactOriginalSegment, error) {
	return s.readOriginalSegmentRows(ctx, userID, projectID, captureID, source, pageNo, start, 0)
}

// A document-body consumer needs exactly one fixed row, not all remaining
// original rows in that page. The normal fact segment keeps its byte budget.
func (s TeamProjectFactPageService) readOriginalSegmentRows(ctx context.Context, userID int, projectID, captureID, source string, pageNo int64, start, maxRows int) (*teamFactOriginalSegment, error) {
	cut, err := s.scope(ctx, s.DB, userID, projectID, captureID)
	if err != nil {
		return nil, err
	}
	if cut.State != "ready" {
		return nil, errors.New("team_fact_original_cut_not_ready")
	}
	var spec *model.TeamProjectFactSourceSpec
	for _, candidate := range model.TeamProjectFactSourceSpecs() {
		if candidate.Kind == source {
			v := candidate
			spec = &v
			break
		}
	}
	if spec == nil || pageNo < 0 || start < 0 {
		return nil, errors.New("team_fact_original_position_invalid")
	}
	var stored model.TeamProjectFactPage
	if err = s.DB.WithContext(ctx).First(&stored, "capture_id = ? AND page_kind = ? AND page_no = ?", captureID, source, pageNo).Error; err != nil {
		return nil, err
	}
	page, err := teamFactPageDecode(stored)
	if err != nil {
		return nil, err
	}
	if start > len(page.Entries) || (start == len(page.Entries) && start != 0) {
		return nil, errors.New("team_fact_original_position_invalid")
	}
	segment := &teamFactOriginalSegment{Schema: teamFactOriginalSchema, CaptureID: cut.ID, ColumnsDigest: cut.SourceColumnsDigest, SourceKind: source, PageNo: pageNo, PageDigest: stored.PageDigest, PageSHA256: stored.PayloadSHA256, Start: start, Next: start, Rows: []teamFactOriginalRow{}}
	var used int64
	for i := start; i < len(page.Entries); i++ {
		if maxRows > 0 && len(segment.Rows) >= maxRows {
			break
		}
		budget := teamFactOriginalSegmentBytes - used
		if i == start {
			budget = teamFactPageRowLimit
		}
		if budget < 0 {
			break
		}
		row, size, e := readTeamFactOriginalRow(ctx, s.DB, *spec, cut.ID, page.Entries[i].ID, budget)
		if errors.Is(e, io.ErrShortBuffer) && i > start {
			break
		}
		if e != nil {
			return nil, e
		}
		if row.CanonicalDigest != page.Entries[i].RowDigest {
			return nil, errors.New("team_fact_original_canonical_mismatch")
		}
		segment.Rows = append(segment.Rows, row)
		segment.Next++
		used += size
	}
	segment.PageComplete = segment.Next == len(page.Entries)
	// Revocation/cancellation during a bounded read cannot expose its payload.
	if _, err = s.scope(ctx, s.DB, userID, projectID, captureID); err != nil {
		return nil, err
	}
	return segment, nil
}
