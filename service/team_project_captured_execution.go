package service

import (
	"context"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// This is an internal source page, not a public dashboard response or a claim
// that all evidence is archived. The archive consumer persists its cursor.
type TeamCapturedExecutionPage struct {
	CaptureID    string                                   `json:"capture_id"`
	SourceKind   string                                   `json:"source_kind"`
	After        string                                   `json:"after"`
	LastID       string                                   `json:"last_id"`
	Scanned      int                                      `json:"scanned"`
	Descriptors  []TeamProjectExecutionEvidenceDescriptor `json:"descriptors"`
	CoverageGaps []string                                 `json:"coverage_gaps"`
	NextCursor   string                                   `json:"next_cursor"`
	Complete     bool                                     `json:"complete"`
	PageDigest   string                                   `json:"page_digest"`
}

type teamCapturedExecutionCursor struct {
	Schema, Scope, CaptureID string
	Source                   int
	After                    string
}

type teamCapturedExecutionRow struct {
	Evidence                                 teamExecutionEvidenceRow `gorm:"embedded"`
	TaskMissing, RunMissing, MetadataInvalid bool
}

const teamCapturedExecutionSchema = "team-captured-execution/v1"
const teamCapturedExecutionReadBudget int64 = 32 << 20

// Current project authorization governs private historical reads. An old
// binding is an origin identifier, never permission to push to that repository.
func authorizeCapturedExecution(ctx context.Context, db *gorm.DB, userID int, projectID, captureID string) (*model.TeamProject, *model.TeamProjectFactCapture, error) {
	p, err := (TeamDashboardService{DB: db}).project(ctx, userID, projectID)
	if err != nil {
		return nil, nil, err
	}
	if p.RepositoryBindingID == "" {
		return nil, nil, errors.New("team_captured_execution_authorization_required")
	}
	if _, err = teamFactCurrentBinding(ctx, db, *p, nil); err != nil {
		return nil, nil, err
	}
	var cut model.TeamProjectFactCapture
	err = db.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", captureID, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID).First(&cut).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, model.ErrTeamNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	digest, err := TeamProjectFactSourceColumnsDigest()
	if err != nil {
		return nil, nil, err
	}
	if cut.SchemaVersion != TeamProjectFactSchema || cut.SourceColumnsDigest != digest || cut.StagedAt <= 0 {
		return nil, nil, errors.New("team_captured_execution_source_contract_unknown")
	}
	switch cut.State {
	case "staged", "paging", "ready", "superseded", "canceled":
	default:
		return nil, nil, errors.New("team_captured_execution_source_not_committed")
	}
	if err = (TeamProjectFactCaptureService{DB: db}).verifyFactCaptureReceipt(ctx, cut); err != nil {
		return nil, nil, err
	}
	return p, &cut, nil
}

func teamCapturedExecutionQuery(db *gorm.DB, p model.TeamProject, captureID string, source teamExecutionEvidenceSource) (*gorm.DB, error) {
	stage := ""
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		if spec.SourceTable == source.table {
			stage = spec.StagingTable
			break
		}
	}
	if stage == "" {
		return nil, errors.New("team_captured_execution_source_invalid")
	}
	q := db.Table(stage+" AS e").Where("e.capture_id = ?", captureID)
	join := "JOIN"
	if source.table == "team_task_result_review_episodes" {
		join = "LEFT JOIN"
	}
	q = q.Joins(join + " team_capture_runs r ON r.capture_id = e.capture_id AND r.id = e.run_id")
	if source.table == "team_task_result_review_episodes" {
		q = q.Where("e.owner_key = ? AND e.project_id = ?", p.OwnerKey, p.ID)
	} else {
		q = q.Where("r.owner_key = ? AND r.project_id = ? AND r.user_id = ? AND r.answer_user_id = ?", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)
	}
	if source.kind == "semantic_acceptance_evidence" {
		q = q.Joins("LEFT JOIN team_capture_role_submissions s ON s.capture_id = e.capture_id AND s.id = e.submission_id AND s.run_id = e.run_id").Joins("LEFT JOIN team_capture_tasks t ON t.capture_id = e.capture_id AND t.id = s.task_id AND t.run_id = e.run_id")
	} else {
		q = q.Joins("LEFT JOIN team_capture_tasks t ON t.capture_id = e.capture_id AND t.id = e." + source.taskColumn + " AND t.run_id = e.run_id")
	}
	return q, nil
}

func teamCapturedExecutionSelection(db *gorm.DB, source teamExecutionEvidenceSource, body bool) string {
	length := func(expression string) string {
		if db.Dialector.Name() == "sqlite" {
			return "LENGTH(CAST(" + expression + " AS BLOB))"
		}
		return "OCTET_LENGTH(" + expression + ")"
	}
	invalid := []string{}
	text := func(expression, alias string, limit string) string {
		condition := "COALESCE(" + length(expression) + ",0) > " + limit
		invalid = append(invalid, condition)
		return "CASE WHEN " + condition + " THEN '' ELSE COALESCE(" + expression + ",'') END AS " + alias
	}
	state, task, digest, reference := "e.state", "e."+source.taskColumn, "''", "''"
	if source.kind == "semantic_acceptance_evidence" {
		state, task = "e.decision", "s.task_id"
	}
	if source.digestColumn != "" {
		digest = "e." + source.digestColumn
	}
	if source.kind == "expert_decision" {
		reference = "e.decision_ref"
	}
	if source.kind == "assistant_disposition" {
		reference = "e.assistant_disposition_ref"
	}
	columns := []string{text("e.id", "id", "256"), text("e.run_id", "run_id", "128"), text(task, "task_id", "128"), text(state, "state", "64"), text(digest, "expected_digest", "128"), text(reference, "reference", "4096"), "COALESCE(t.plan_version,0) AS plan_version", "COALESCE(" + length("e."+source.field) + ",0) AS bytes", "(e." + source.field + " IS NULL) AS original_null", "(t.id IS NULL) AS task_missing", "(r.id IS NULL) AS run_missing"}
	columns = append(columns, "("+strings.Join(invalid, " OR ")+") AS metadata_invalid")
	if body {
		columns = append(columns, "CASE WHEN "+length("e."+source.field)+" <= "+strconv.FormatInt(TeamProjectExecutionOriginalLimit, 10)+" THEN e."+source.field+" ELSE '' END AS body")
	}
	return strings.Join(columns, ",")
}

func teamCapturedExecutionKey(db *gorm.DB) (string, error) {
	expr, err := teamFactPageKeyExpression(db, false)
	if err != nil {
		return "", err
	}
	column, err := teamFactQuote(db, "id")
	return strings.ReplaceAll(expr, column, "e."+column), err
}

func CollectCapturedExecutionPage(ctx context.Context, db *gorm.DB, userID int, projectID, captureID, rawCursor string, limit int) (*TeamCapturedExecutionPage, error) {
	if limit == 0 {
		limit = 128
	}
	if limit < 1 || limit > 128 || len(rawCursor) > 2048 {
		return nil, errors.New("team_captured_execution_page_invalid")
	}
	var page *TeamCapturedExecutionPage
	err := (TeamDashboardService{DB: db}).readSnapshot(ctx, func(reader TeamDashboardService) error {
		p, _, err := authorizeCapturedExecution(ctx, reader.DB, userID, projectID, captureID)
		if err != nil {
			return err
		}
		cursor := teamCapturedExecutionCursor{Schema: teamCapturedExecutionSchema, Scope: teamScopeKey(p.OwnerKey, p.ID, p.UserID, p.AnswerUserID), CaptureID: captureID}
		if rawCursor != "" {
			decoded, e := base64.RawURLEncoding.DecodeString(rawCursor)
			if e != nil || common.DecodeJsonStrict(decoded, &cursor) != nil || cursor.Schema != teamCapturedExecutionSchema || cursor.Scope != teamScopeKey(p.OwnerKey, p.ID, p.UserID, p.AnswerUserID) || cursor.CaptureID != captureID || cursor.Source < 0 || cursor.Source >= len(teamExecutionEvidenceSources) || len(cursor.After) > 256 || !utf8.ValidString(cursor.After) {
				return errors.New("team_captured_execution_cursor_invalid")
			}
		}
		source := teamExecutionEvidenceSources[cursor.Source]
		q, err := teamCapturedExecutionQuery(reader.DB.WithContext(ctx), *p, captureID, source)
		if err != nil {
			return err
		}
		key, err := teamCapturedExecutionKey(reader.DB)
		if err != nil {
			return err
		}
		if cursor.After != "" {
			q = q.Where(key+" > ?", cursor.After)
		}
		var rows []teamCapturedExecutionRow
		if err = q.Select(teamCapturedExecutionSelection(reader.DB, source, false)).Order(key).Limit(limit + 1).Scan(&rows).Error; err != nil {
			return err
		}
		page = &TeamCapturedExecutionPage{CaptureID: captureID, SourceKind: source.kind, After: cursor.After, Descriptors: []TeamProjectExecutionEvidenceDescriptor{}, CoverageGaps: []string{}}
		var readBytes int64
		for i, row := range rows {
			if i >= limit {
				break
			}
			if row.MetadataInvalid || row.Evidence.ID == "" || !utf8.ValidString(row.Evidence.ID) || row.Evidence.Bytes < 0 {
				return errors.New("team_captured_execution_metadata_invalid")
			}
			required := source.required == "always" || row.Evidence.ExpectedDigest != "" || row.Evidence.Reference != "" || (source.required == "terminal" && (row.Evidence.State == "completed" || row.Evidence.State == "failed" || row.Evidence.State == "succeeded")) || (source.required == "decision" && (row.Evidence.State == "reviewed" || row.Evidence.State == "assistant_disposition_recorded")) || (source.required == "disposition" && row.Evidence.State == "assistant_disposition_recorded")
			if row.Evidence.Bytes > 0 && row.Evidence.Bytes <= TeamProjectExecutionOriginalLimit {
				if readBytes+row.Evidence.Bytes > teamCapturedExecutionReadBudget {
					break
				}
				originalQuery, e := teamCapturedExecutionQuery(reader.DB.WithContext(ctx), *p, captureID, source)
				if e != nil {
					return e
				}
				var original teamCapturedExecutionRow
				if e = originalQuery.Select(teamCapturedExecutionSelection(reader.DB, source, true)).Where("e.id = ?", row.Evidence.ID).Take(&original).Error; e != nil {
					return e
				}
				if original.MetadataInvalid || original.Evidence.ID != row.Evidence.ID || original.Evidence.Bytes != row.Evidence.Bytes || original.Evidence.OriginalNull != row.Evidence.OriginalNull {
					return errors.New("team_captured_execution_source_changed")
				}
				row = original
				readBytes += row.Evidence.Bytes
			}
			page.Scanned++
			page.LastID = row.Evidence.ID
			if row.TaskMissing {
				page.CoverageGaps = append(page.CoverageGaps, "task_binding_missing:"+source.kind+":"+row.Evidence.ID)
			}
			if row.RunMissing {
				page.CoverageGaps = append(page.CoverageGaps, "run_binding_missing:"+source.kind+":"+row.Evidence.ID)
			}
			if row.Evidence.Bytes == 0 && !required {
				continue
			}
			d := teamExecutionEvidenceDescriptorForSource(*p, source, row.Evidence, true)
			d.CaptureID = captureID
			page.Descriptors = append(page.Descriptors, d)
			if d.Availability == "missing" {
				page.CoverageGaps = append(page.CoverageGaps, d.MissingReason+":"+source.kind+":"+row.Evidence.ID)
			}
		}
		if page.Scanned == len(rows) {
			cursor.Source++
			cursor.After = ""
		} else {
			if page.Scanned == 0 {
				return errors.New("team_captured_execution_no_progress")
			}
			cursor.After = page.LastID
		}
		page.Complete = cursor.Source == len(teamExecutionEvidenceSources)
		if !page.Complete {
			raw, e := common.Marshal(cursor)
			if e != nil {
				return e
			}
			page.NextCursor = base64.RawURLEncoding.EncodeToString(raw)
		}
		raw, err := common.Marshal(page)
		if err != nil {
			return err
		}
		page.PageDigest = TeamBytesDigest(raw)
		return nil
	})
	return page, err
}

func readCapturedExecutionEvidence(ctx context.Context, db *gorm.DB, project model.TeamProject, descriptor TeamProjectExecutionEvidenceDescriptor, protectedSink bool) ([]byte, error) {
	allowed := descriptor.Availability == "received" && !descriptor.ProtectionRequired
	if protectedSink {
		allowed = descriptor.Availability == "received_protected" && descriptor.ProtectionRequired
	}
	if !allowed || descriptor.MissingReason != "" || descriptor.OwnerKey != project.OwnerKey || descriptor.ProjectID != project.ID {
		return nil, errors.New("team_execution_evidence_scope_invalid")
	}
	var body []byte
	err := (TeamDashboardService{DB: db}).readSnapshot(ctx, func(reader TeamDashboardService) error {
		p, _, err := authorizeCapturedExecution(ctx, reader.DB, project.UserID, project.ID, descriptor.CaptureID)
		if err != nil {
			return err
		}
		if p.OwnerKey != project.OwnerKey || p.AnswerUserID != project.AnswerUserID {
			return model.ErrTeamNotFound
		}
		for _, source := range teamExecutionEvidenceSources {
			if source.kind != descriptor.SourceKind || source.field != descriptor.Field {
				continue
			}
			q, e := teamCapturedExecutionQuery(reader.DB.WithContext(ctx), *p, descriptor.CaptureID, source)
			if e != nil {
				return e
			}
			var row teamCapturedExecutionRow
			if e = q.Select(teamCapturedExecutionSelection(reader.DB, source, true)).Where("e.id = ?", descriptor.SourceID).Take(&row).Error; e != nil {
				return errors.New("team_execution_evidence_original_unavailable")
			}
			if row.MetadataInvalid {
				return errors.New("team_captured_execution_metadata_invalid")
			}
			actual := teamExecutionEvidenceDescriptorForSource(*p, source, row.Evidence, true)
			actual.CaptureID = descriptor.CaptureID
			if actual != descriptor {
				return errors.New("team_execution_evidence_original_changed")
			}
			body = []byte(row.Evidence.Body)
			return nil
		}
		return errors.New("team_execution_evidence_source_invalid")
	})
	return body, err
}
