package service

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

const TeamProjectExecutionOriginalLimit int64 = 8 << 20

// Descriptors contain identities, never an original body or secret value. The
// archive freezes these records before a later, bounded read of each source.
type TeamProjectExecutionEvidenceDescriptor struct {
	EvidenceID         string `json:"evidence_id"`
	OwnerKey           string `json:"owner_key"`
	ProjectID          string `json:"project_id"`
	RunID              string `json:"run_id"`
	TaskID             string `json:"task_id"`
	PlanVersion        int64  `json:"plan_version"`
	SourceKind         string `json:"source_kind"`
	SourceID           string `json:"source_id"`
	SourceVersion      string `json:"source_version"`
	SourceReference    string `json:"source_reference,omitempty"`
	Field              string `json:"field"`
	OriginalSHA256     string `json:"original_sha256"`
	Bytes              int64  `json:"bytes"`
	Availability       string `json:"availability"`
	MissingReason      string `json:"missing_reason,omitempty"`
	ProtectionRequired bool   `json:"protection_required,omitempty"`
	CaptureID          string `json:"capture_id,omitempty"`
}

type TeamProjectExecutionEvidenceCollection struct {
	Descriptors     []TeamProjectExecutionEvidenceDescriptor `json:"descriptors"`
	CoverageGaps    []string                                 `json:"coverage_gaps"`
	SourceDigest    string                                   `json:"source_digest"`
	ApplicableTasks int                                      `json:"applicable_tasks"`
}

type teamExecutionEvidenceSource struct {
	kind, table, field, taskColumn, digestColumn string
	required                                     string
}

var teamExecutionEvidenceSources = []teamExecutionEvidenceSource{
	{"task_result", "team_tasks", "result_json", "id", "result_digest", "terminal"},
	{"role_submission_result", "team_role_submissions", "result_json", "task_id", "result_digest", "always"},
	{"role_submission_validation", "team_role_submissions", "validation_json", "task_id", "", "always"},
	{"tool_receipt", "team_tool_operations", "result_json", "task_id", "result_digest", "terminal"},
	{"task_gap_evidence", "team_gaps", "evidence_json", "task_id", "", "always"},
	{"semantic_acceptance_evidence", "team_semantic_acceptances", "evidence_json", "", "decision_digest", "always"},
	{"expert_decision", "team_task_result_review_episodes", "decision_json", "task_id", "", "decision"},
	{"assistant_disposition", "team_task_result_review_episodes", "assistant_disposition_json", "task_id", "", "disposition"},
}

type teamExecutionEvidenceRow struct {
	ID, RunID, TaskID, State, ExpectedDigest, Reference string
	PlanVersion                                         int64
	Bytes                                               int64
	Body                                                string
	OriginalNull                                        bool
}

// Scope checks are repeated by the reader; a forged descriptor cannot select
// a different owner or arbitrary table/column. All identifiers below are fixed.
func teamExecutionEvidenceQuery(db *gorm.DB, p model.TeamProject, source teamExecutionEvidenceSource) *gorm.DB {
	q := db.Table(source.table+" AS e").Joins("JOIN team_runs r ON r.id = e.run_id").Where("r.owner_key = ? AND r.project_id = ? AND r.user_id = ? AND r.answer_user_id = ?", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)
	if source.kind == "semantic_acceptance_evidence" {
		q = q.Joins("LEFT JOIN team_role_submissions s ON s.id = e.submission_id AND s.run_id = e.run_id").Joins("LEFT JOIN team_tasks t ON t.id = s.task_id AND t.run_id = e.run_id")
	} else {
		q = q.Joins("LEFT JOIN team_tasks t ON t.id = e." + source.taskColumn + " AND t.run_id = e.run_id")
	}
	if source.table == "team_task_result_review_episodes" {
		q = q.Where("e.owner_key = ? AND e.project_id = ?", p.OwnerKey, p.ID)
	}
	return q
}

func teamExecutionEvidenceSelection(db *gorm.DB, s teamExecutionEvidenceSource, body bool) string {
	state := "e.state"
	if s.kind == "semantic_acceptance_evidence" {
		state = "e.decision"
	}
	digest := "''"
	if s.digestColumn != "" {
		digest = "COALESCE(e." + s.digestColumn + ", '')"
	}
	length := "OCTET_LENGTH(e." + s.field + ")"
	if db.Dialector.Name() == "sqlite" {
		length = "LENGTH(CAST(e." + s.field + " AS BLOB))"
	}
	columns := "e.id, e.run_id, COALESCE(t.id, '') AS task_id, COALESCE(t.plan_version, 0) AS plan_version, " + state + " AS state, " + digest + " AS expected_digest, COALESCE(" + length + ", 0) AS bytes"
	if s.kind == "expert_decision" {
		columns += ", e.decision_ref AS reference"
	}
	if s.kind == "assistant_disposition" {
		columns += ", e.assistant_disposition_ref AS reference"
	}
	if body {
		columns += fmt.Sprintf(", CASE WHEN %s <= %d THEN e.%s ELSE '' END AS body", length, TeamProjectExecutionOriginalLimit, s.field)
	}
	return columns
}

// Collect is read-only and uses the caller's transaction. Source timestamps do
// not decide identity; original byte changes and precise missing states do.
func CollectTeamProjectExecutionEvidence(ctx context.Context, tx *gorm.DB, project model.TeamProject) (*TeamProjectExecutionEvidenceCollection, error) {
	if tx == nil || project.ID == "" || project.OwnerKey == "" || project.UserID <= 0 {
		return nil, errors.New("team_execution_evidence_scope_invalid")
	}
	db := tx.WithContext(ctx)
	var authenticated model.TeamProject
	if err := db.Where("id = ? AND owner_key = ? AND user_id = ? AND answer_user_id = ?", project.ID, project.OwnerKey, project.UserID, project.AnswerUserID).First(&authenticated).Error; err != nil {
		return nil, err
	}
	out := &TeamProjectExecutionEvidenceCollection{Descriptors: []TeamProjectExecutionEvidenceDescriptor{}, CoverageGaps: []string{}}
	var count int64
	if err := db.Table("team_tasks AS t").Joins("JOIN team_runs r ON r.id = t.run_id").Where("r.owner_key = ? AND r.project_id = ? AND r.user_id = ? AND r.answer_user_id = ?", project.OwnerKey, project.ID, project.UserID, project.AnswerUserID).Count(&count).Error; err != nil {
		return nil, err
	}
	out.ApplicableTasks = int(count)
	scanned := 0
	{
	sources:
		for _, source := range teamExecutionEvidenceSources {
			if !db.Migrator().HasTable(source.table) {
				if count > 0 {
					out.CoverageGaps = append(out.CoverageGaps, "execution_source_table_unavailable:"+source.kind)
				}
				continue
			}
			last := ""
			for {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				var rows []teamExecutionEvidenceRow
				if err := teamExecutionEvidenceQuery(db, project, source).Select(teamExecutionEvidenceSelection(db, source, false)).Where("e.id > ?", last).Order("e.id").Limit(128).Scan(&rows).Error; err != nil {
					return nil, err
				}
				for _, row := range rows {
					if scanned >= 8192 || len(out.Descriptors) >= 4096 {
						out.CoverageGaps = append(out.CoverageGaps, "execution_source_scan_incomplete:"+source.kind+":after:"+last)
						break sources
					}
					scanned++
					last = row.ID
					required := source.required == "always" || row.ExpectedDigest != "" || row.Reference != "" || (source.required == "terminal" && (row.State == "completed" || row.State == "failed" || row.State == "succeeded")) || (source.required == "decision" && (row.State == "reviewed" || row.State == "assistant_disposition_recorded")) || (source.required == "disposition" && row.State == "assistant_disposition_recorded")
					if row.Bytes == 0 && !required {
						continue
					}
					if row.Bytes > 0 && row.Bytes <= TeamProjectExecutionOriginalLimit {
						var original teamExecutionEvidenceRow
						if err := teamExecutionEvidenceQuery(db, project, source).Select(teamExecutionEvidenceSelection(db, source, true)).Where("e.id = ?", row.ID).Take(&original).Error; err != nil {
							return nil, err
						}
						row = original
					}
					d := teamExecutionEvidenceDescriptor(project, source, row)
					out.Descriptors = append(out.Descriptors, d)
					if d.MissingReason != "" {
						out.CoverageGaps = append(out.CoverageGaps, "execution_original:"+d.EvidenceID+":"+d.MissingReason)
					}
				}
				if len(rows) < 128 {
					break
				}
			}
		}
	}
	sort.Slice(out.Descriptors, func(i, j int) bool { return out.Descriptors[i].EvidenceID < out.Descriptors[j].EvidenceID })
	sort.Strings(out.CoverageGaps)
	raw, err := common.Marshal([]any{out.ApplicableTasks, out.Descriptors, out.CoverageGaps})
	if err != nil {
		return nil, err
	}
	out.SourceDigest = TeamBytesDigest(raw)
	return out, nil
}

func teamExecutionEvidenceDescriptor(p model.TeamProject, source teamExecutionEvidenceSource, row teamExecutionEvidenceRow) TeamProjectExecutionEvidenceDescriptor {
	return teamExecutionEvidenceDescriptorForSource(p, source, row, false)
}

func teamExecutionEvidenceDescriptorForSource(p model.TeamProject, source teamExecutionEvidenceSource, row teamExecutionEvidenceRow, preserveOrphan bool) TeamProjectExecutionEvidenceDescriptor {
	d := TeamProjectExecutionEvidenceDescriptor{OwnerKey: p.OwnerKey, ProjectID: p.ID, RunID: row.RunID, TaskID: row.TaskID, PlanVersion: row.PlanVersion, SourceKind: source.kind, SourceID: row.ID, SourceReference: row.Reference, Field: source.field, Bytes: row.Bytes, Availability: "received"}
	switch {
	case row.TaskID == "" && !preserveOrphan:
		d.MissingReason = "task_binding_missing"
	case row.OriginalNull:
		d.MissingReason = "original_null"
	case row.Bytes == 0:
		d.MissingReason = "original_not_recorded"
	case row.Bytes > TeamProjectExecutionOriginalLimit:
		d.MissingReason = "original_exceeds_object_limit"
	case int64(len(row.Body)) != row.Bytes:
		d.MissingReason = "original_read_incomplete"
	default:
		d.OriginalSHA256 = TeamBytesDigest([]byte(row.Body))
		// Existing task/submission/tool/acceptance writers use TeamJSONDigest,
		// not a byte digest. Preserve formatting in OriginalSHA256 separately.
		canonical, err := TeamJSONDigest([]byte(row.Body))
		if row.ExpectedDigest != "" && (err != nil || row.ExpectedDigest != canonical) {
			d.MissingReason = "recorded_digest_mismatch"
		} else {
			d.MissingReason = teamExecutionEvidenceProtectionReason([]byte(row.Body))
		}
	}
	if d.MissingReason != "" {
		d.Availability = "missing"
	}
	if d.MissingReason == "protected_archive_unavailable" {
		// Reception and publication protection are separate facts. The raw
		// reader remains closed; only the protected object sink can consume it.
		d.Availability = "received_protected"
		d.ProtectionRequired = true
		d.MissingReason = ""
	}
	d.SourceVersion = d.OriginalSHA256
	if d.SourceVersion == "" {
		d.SourceVersion = "missing-" + teamScopeKey(row.ExpectedDigest, row.Reference, row.Bytes, row.State, d.MissingReason)
	}
	d.EvidenceID = teamScopeKey("execution-original/v1", p.OwnerKey, p.ID, d.RunID, d.TaskID, d.PlanVersion, d.SourceKind, d.SourceID, d.Field, d.SourceVersion)
	return d
}

// Returns the exact stored JSON bytes, never a digest, projection or rewritten
// JSON substitute. A changed/deleted row cannot silently satisfy an old freeze.
func ReadTeamProjectExecutionEvidence(ctx context.Context, db *gorm.DB, project model.TeamProject, descriptor TeamProjectExecutionEvidenceDescriptor) ([]byte, error) {
	return readTeamProjectExecutionEvidence(ctx, db, project, descriptor, false)
}

func readTeamProjectExecutionEvidence(ctx context.Context, db *gorm.DB, project model.TeamProject, descriptor TeamProjectExecutionEvidenceDescriptor, protectedSink bool) ([]byte, error) {
	if descriptor.CaptureID != "" {
		return readCapturedExecutionEvidence(ctx, db, project, descriptor, protectedSink)
	}
	allowed := descriptor.Availability == "received" && !descriptor.ProtectionRequired
	if protectedSink {
		allowed = descriptor.Availability == "received_protected" && descriptor.ProtectionRequired
	}
	if db == nil || descriptor.OwnerKey != project.OwnerKey || descriptor.ProjectID != project.ID || !allowed || descriptor.MissingReason != "" {
		return nil, errors.New("team_execution_evidence_scope_invalid")
	}
	var source *teamExecutionEvidenceSource
	for i := range teamExecutionEvidenceSources {
		s := &teamExecutionEvidenceSources[i]
		if s.kind == descriptor.SourceKind && s.field == descriptor.Field {
			source = s
			break
		}
	}
	if source == nil {
		return nil, errors.New("team_execution_evidence_source_invalid")
	}
	var row teamExecutionEvidenceRow
	if err := teamExecutionEvidenceQuery(db.WithContext(ctx), project, *source).Select(teamExecutionEvidenceSelection(db, *source, true)).Where("e.id = ?", descriptor.SourceID).Take(&row).Error; err != nil {
		return nil, errors.New("team_execution_evidence_original_unavailable")
	}
	actual := teamExecutionEvidenceDescriptor(project, *source, row)
	if actual != descriptor {
		return nil, errors.New("team_execution_evidence_original_changed")
	}
	return []byte(row.Body), nil
}

// The existing context and payment ciphers have different lifecycle/domain
// contracts. Until durable team ciphertext/recovery is integrated, protected
// sources are gaps, never redacted substitutes asserted to be originals.
var teamExecutionCredentialShape = regexp.MustCompile(`(?i)\b(?:bearer|basic)\s+[a-z0-9+/_.=-]+|[a-z][a-z0-9+.-]*://[^\s/@]+@|\beyJ[a-z0-9_-]+\.[a-z0-9_-]+\.[a-z0-9_-]+\b|\b(?:password|passwd|api[_-]?key|access[_-]?token|refresh[_-]?token)["']?\s*[:=]\s*\S+`)

func teamExecutionEvidenceProtectionReason(body []byte) string {
	if !utf8.Valid(body) {
		return "original_json_unreadable"
	}
	if teamProjectArchiveSecret.Match(body) || teamExecutionCredentialShape.Match(body) {
		return "protected_archive_unavailable"
	}
	var value any
	if common.DecodeJsonStrict(body, &value) != nil {
		return "original_json_unreadable"
	}
	stack := []any{value}
	for len(stack) > 0 {
		v := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		switch item := v.(type) {
		case map[string]any:
			for key, child := range item {
				n := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
				if (strings.Contains(n, "password") || strings.Contains(n, "passwd") || strings.Contains(n, "secret") || n == "token" || strings.HasSuffix(n, "accesstoken") || strings.HasSuffix(n, "refreshtoken") || strings.Contains(n, "apikey") || strings.Contains(n, "privatekey") || n == "authorization" || n == "cookie" || n == "setcookie") && child != nil && child != "" {
					return "protected_archive_unavailable"
				}
				stack = append(stack, child)
			}
		case []any:
			stack = append(stack, item...)
		case string:
			if teamProjectArchiveSecret.MatchString(item) || teamExecutionCredentialShape.MatchString(item) {
				return "protected_archive_unavailable"
			}
		}
	}
	return ""
}
