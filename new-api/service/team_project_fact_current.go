package service

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// ForceCheck is an internal notification/test capability, never an HTTP
// parameter or a scheduled-minute workaround for the persisted eligibility.
type TeamProjectFactCurrentOptions struct{ ForceCheck bool }
type TeamProjectFactCurrentResult struct {
	Capture         *model.TeamProjectFactCapture
	Reused          bool
	CheckCode       string
	NextCheckAt     int64
	ResumeState     string
	CanAdvancePages bool
}

func (s TeamProjectFactCaptureService) EnsureCurrent(ctx context.Context, userID int, projectID string, options ...TeamProjectFactCurrentOptions) (*TeamProjectFactCurrentResult, error) {
	if len(options) > 1 {
		return nil, errors.New("team_fact_current_options_invalid")
	}
	force := len(options) == 1 && options[0].ForceCheck
	policy, timeout, txOptions, err := s.policy()
	if err != nil {
		return nil, err
	}
	p, err := (TeamDashboardService{DB: s.DB}).project(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if _, err = teamFactCurrentBinding(ctx, s.DB, *p, nil); err != nil {
		return nil, err
	}
	digest, err := TeamProjectFactSourceColumnsDigest()
	if err != nil {
		return nil, err
	}
	scope := teamScopeKey("project-fact-current/v1", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)
	var head model.TeamProjectFactCaptureHead
	err = s.DB.WithContext(ctx).First(&head, "scope_key = ?", scope).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		head = model.TeamProjectFactCaptureHead{ScopeKey: scope, OwnerKey: p.OwnerKey, ProjectID: p.ID, UserID: p.UserID, AnswerUserID: p.AnswerUserID, SchemaVersion: TeamProjectFactSchema, SourceColumnsDigest: digest, CanonicalPolicyVersion: TeamProjectFactCanonicalSchema, Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
		if err = s.DB.WithContext(ctx).Create(&head).Error; err != nil {
			if e := s.DB.WithContext(ctx).First(&head, "scope_key = ?", scope).Error; e != nil {
				return nil, errors.New("team_fact_current_head_unconfirmed")
			}
		}
	} else if err != nil {
		return nil, err
	}
	if head.OwnerKey != p.OwnerKey || head.ProjectID != p.ID || head.UserID != p.UserID || head.AnswerUserID != p.AnswerUserID {
		return nil, model.ErrTeamNotFound
	}
	policyChanged := head.SchemaVersion != TeamProjectFactSchema || head.SourceColumnsDigest != digest || head.CanonicalPolicyVersion != TeamProjectFactCanonicalSchema
	if !force && !policyChanged && head.NextCheckAt > s.now() {
		cached, e := s.currentHeadResult(ctx, *p, head, true, "not_due")
		if e == nil {
			return cached, nil
		}
		// A newly authorized binding may make the previous cut ineligible.
		// Current authorization was verified above; observe it once below.
		if e.Error() != "team_fact_current_authorization_changed" {
			return nil, e
		}
	}
	worker := common.GetUUID()
	claim := s.DB.WithContext(ctx).Model(&model.TeamProjectFactCaptureHead{}).Where("scope_key = ? AND revision = ? AND lease_until <= ?", scope, head.Revision, s.now()).Updates(map[string]any{"lease_owner": worker, "lease_until": s.now() + int64(timeout/time.Second) + 10, "revision": head.Revision + 1, "updated_at": s.now()})
	if claim.Error != nil {
		return nil, claim.Error
	}
	if claim.RowsAffected != 1 {
		return nil, errors.New("team_fact_current_busy")
	}
	head.Revision++
	head.LeaseOwner = worker
	window, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result := &TeamProjectFactCurrentResult{Reused: true}
	transaction := s.copyTransaction
	if transaction == nil {
		transaction = func(db *gorm.DB, opts *sql.TxOptions, work func(*gorm.DB) error) error {
			return db.Transaction(work, opts)
		}
	}
	completed := false
	err = transaction(s.DB.WithContext(window), txOptions, func(tx *gorm.DB) error {
		if e := teamFactRequireTransactionalEngines(tx); e != nil {
			return e
		}
		lock := tx.Model(&model.TeamProjectFactCaptureHead{}).Where("scope_key = ? AND revision = ? AND lease_owner = ?", scope, head.Revision, worker).Update("revision", head.Revision+1)
		if lock.Error != nil {
			return lock.Error
		}
		if lock.RowsAffected != 1 {
			return errors.New("team_fact_current_lease_lost")
		}
		current, e := (TeamDashboardService{DB: tx}).project(window, userID, projectID)
		if e != nil {
			return e
		}
		if current.OwnerKey != head.OwnerKey || current.AnswerUserID != head.AnswerUserID {
			return model.ErrTeamNotFound
		}
		binding, e := teamFactCurrentBinding(window, tx, *current, nil)
		if e != nil {
			return e
		}
		// A rolled-back successor has no durable capture header. Keep its
		// deterministic resource failure on the project slot instead, and
		// prove capacity changed before another INSERT SELECT is permitted.
		budgetBlocked := func(cut *model.TeamProjectFactCapture) (bool, error) {
			guard := teamFactIsCopyBudgetCode(head.CopyFailureCode)
			if cut != nil && teamFactIsCopyBudgetCode(cut.FailureCode) {
				guard = true
			}
			if !guard {
				return false, nil
			}
			code, e := s.currentCopyBudgetCode(window, tx, *current)
			if e != nil || code == "" {
				return false, e
			}
			next := s.now() + 300
			u := tx.Model(&model.TeamProjectFactCaptureHead{}).Where("scope_key = ? AND revision = ? AND lease_owner = ?", scope, head.Revision+1, worker).Updates(map[string]any{"last_checked_at": s.now(), "last_check_code": "copy_budget_unresolved", "next_check_at": next, "copy_failure_policy": policy, "copy_failure_code": code, "lease_owner": "", "lease_until": 0, "revision": head.Revision + 2, "updated_at": s.now()})
			if u.Error != nil {
				return false, u.Error
			}
			if u.RowsAffected != 1 {
				return false, errors.New("team_fact_current_head_cas")
			}
			result.CheckCode, result.ResumeState, result.NextCheckAt = "copy_budget_unresolved", "copy_budget_blocked", next
			completed = true
			return true, nil
		}
		copySucceeded := false
		var active model.TeamProjectFactCapture
		if head.ActiveCaptureID != "" {
			e = tx.First(&active, "id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", head.ActiveCaptureID, head.OwnerKey, head.ProjectID, head.UserID, head.AnswerUserID).Error
		} else {
			e = tx.Where("owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ? AND schema_version = ? AND source_columns_digest = ? AND state IN ?", head.OwnerKey, head.ProjectID, head.UserID, head.AnswerUserID, head.SchemaVersion, head.SourceColumnsDigest, []string{"requested", "copying", "copy_unknown", "copy_retry_pending", "staged", "paging", "ready"}).Order("created_at DESC,id DESC").First(&active).Error
		}
		if e != nil && (!errors.Is(e, gorm.ErrRecordNotFound) || head.ActiveCaptureID != "") {
			return e
		}
		code, next := "initial", s.now()+60
		var predecessor *model.TeamProjectFactCapture
		var supersession model.TeamDocument
		if active.ID != "" {
			if active.CancelRequested || active.State == "canceled" || active.State == "superseded" {
				return errors.New("team_fact_current_cut_not_active")
			}
			copied := active.State == "ready" || active.State == "staged" || active.State == "paging"
			changedPolicy := active.SchemaVersion != TeamProjectFactSchema || active.SourceColumnsDigest != digest || policyChanged
			changedBinding := active.BindingID != current.RepositoryBindingID || active.BindingRevision != binding.Revision
			if copied && (changedPolicy || changedBinding) {
				previous := active
				predecessor = &previous
				code = "policy_successor"
				if changedBinding {
					code = "authorized_binding_successor"
				}
				proof, e := common.Marshal(map[string]any{"schema": "team-project-fact-supersession/v1", "reason": code, "predecessor_capture_id": active.ID, "predecessor_state": active.State, "previous_binding_id": active.BindingID, "previous_binding_revision": active.BindingRevision, "binding_id": binding.ID, "binding_revision": binding.Revision, "authorization_ref": binding.AuthorizationRef, "previous_columns_digest": active.SourceColumnsDigest, "source_columns_digest": digest, "previous_canonical_policy": head.CanonicalPolicyVersion, "canonical_policy": TeamProjectFactCanonicalSchema, "archive_predecessor_required": true})
				if e != nil {
					return e
				}
				supersession = model.TeamDocument(proof)
				head.ReadyCaptureID = ""
			} else {
				if changedPolicy {
					return errors.New("team_fact_current_uncommitted_policy_changed")
				}
				switch active.State {
				case "ready":
					if _, e = teamFactCurrentBinding(window, tx, *current, &active); e != nil {
						return e
					}
					if e = VerifyTeamProjectFactReady(window, tx, active); e != nil {
						return e
					}
					head.ReadyCaptureID = active.ID
					changed, e := teamFactCanonicalChanged(window, tx, *current, active)
					if e != nil {
						return e
					}
					if !changed {
						code = "unchanged"
						next = s.now() + 300
					} else {
						previous := active
						predecessor = &previous
						code = "changed"
					}
				case "staged", "paging":
					if _, e = teamFactCurrentBinding(window, tx, *current, &active); e != nil {
						return e
					}
					reader := s
					reader.DB = tx
					if e = reader.verifyFactCaptureReceipt(window, active); e != nil {
						return e
					}
					code = "resume_existing_cut"
					if active.FailureCode == "team_fact_page_original_cell_capacity" {
						repaired, proof, e := teamFactCellRepairProof(window, tx, *current, active)
						if e != nil {
							return e
						}
						if repaired {
							previous := active
							predecessor = &previous
							supersession = proof
							code = "source_repaired_successor"
						} else {
							code = "source_repair_not_observed"
							next = s.now() + 300
						}
					}
				case "requested", "copying", "copy_unknown", "copy_retry_pending":
					if active.LeaseUntil > s.now() || active.NextRetryAt > s.now() {
						code = "resume_copy_deferred"
						break
					}
					if blocked, e := budgetBlocked(&active); e != nil || blocked {
						return e
					}
					if e = s.copyCurrentCut(window, tx, &active, policy, worker, false); e != nil {
						return e
					}
					copySucceeded = true
					code = "copy_resumed"
				default:
					return errors.New("team_fact_current_cut_state_unknown")
				}
			}
		}
		if active.ID == "" || predecessor != nil {
			if blocked, e := budgetBlocked(nil); e != nil || blocked {
				return e
			}
			previous := ""
			if predecessor != nil {
				previous = predecessor.ID
			}
			// Deterministic control identity survives an unknown COMMIT; neither
			// scheduler time nor an uncommitted random UUID chooses a new cut.
			id := teamScopeKey("project-fact-current-cut/v1", scope, previous, digest, TeamProjectFactCanonicalSchema)
			key := "current:" + id
			active = model.TeamProjectFactCapture{ID: id, RequestScopeKey: teamScopeKey("project-fact-request/v1", head.OwnerKey, head.ProjectID, key), RequestKey: key, OwnerKey: head.OwnerKey, ProjectID: head.ProjectID, UserID: head.UserID, AnswerUserID: head.AnswerUserID, BindingID: current.RepositoryBindingID, BindingRevision: binding.Revision, SchemaVersion: TeamProjectFactSchema, SourceColumnsDigest: digest, CopyPolicy: policy, State: "requested", PredecessorCaptureID: previous, Revision: 1, CreatedAt: s.now(), UpdatedAt: s.now()}
			if e = s.copyCurrentCut(window, tx, &active, policy, worker, true); e != nil {
				return e
			}
			copySucceeded = true
			result.Reused = false
			if predecessor != nil && supersession != "" {
				updates := map[string]any{"superseded_by_capture_id": active.ID, "supersession_json": supersession, "revision": predecessor.Revision + 1, "updated_at": s.now()}
				if predecessor.State != "ready" {
					updates["state"] = "superseded"
				}
				u := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND state = ?", predecessor.ID, predecessor.Revision, predecessor.State).Updates(updates)
				if u.Error != nil {
					return u.Error
				}
				if u.RowsAffected != 1 {
					return errors.New("team_fact_current_supersession_cas")
				}
			}
		}
		head.ActiveCaptureID = active.ID
		updates := map[string]any{"active_capture_id": active.ID, "ready_capture_id": head.ReadyCaptureID, "schema_version": TeamProjectFactSchema, "source_columns_digest": digest, "canonical_policy_version": TeamProjectFactCanonicalSchema, "last_checked_at": s.now(), "last_check_code": code, "next_check_at": next, "check_failure_count": 0, "lease_owner": "", "lease_until": 0, "revision": head.Revision + 2, "updated_at": s.now()}
		if copySucceeded {
			updates["copy_failure_policy"], updates["copy_failure_code"] = "", ""
		}
		u := tx.Model(&model.TeamProjectFactCaptureHead{}).Where("scope_key = ? AND revision = ? AND lease_owner = ?", scope, head.Revision+1, worker).Updates(updates)
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_fact_current_head_cas")
		}
		result.Capture = &active
		result.CheckCode = code
		result.NextCheckAt = next
		teamFactCurrentResume(result, s.now())
		completed = true
		return nil
	})
	if err == nil {
		return result, nil
	}
	finish, finishCancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer finishCancel()
	var stored model.TeamProjectFactCaptureHead
	if e := s.DB.WithContext(finish).First(&stored, "scope_key = ?", scope).Error; e != nil {
		return nil, errors.New("team_fact_current_outcome_unconfirmed")
	}
	if stored.Revision > head.Revision && stored.LeaseOwner == "" {
		if completed && result.CheckCode == "copy_budget_unresolved" && stored.LastCheckCode == result.CheckCode {
			return result, nil
		}
		if stored.ActiveCaptureID != "" {
			reused := true
			if result.Capture != nil && result.Capture.ID == stored.ActiveCaptureID {
				reused = result.Reused
			}
			return s.currentHeadResult(finish, *p, stored, reused, "commit_reconciled")
		}
	}
	code := teamFactCopyErrorCode(err)
	if completed {
		code = "team_fact_current_commit_unknown" + teamFactSQLFailureClass(err)
	}
	failed := head.CheckFailureCount + 1
	delay := int64(60) << min(failed-1, 6)
	if delay > 3600 {
		delay = 3600
	}
	history, historyErr := teamFactCopyFailureHistory(model.TeamProjectFactCapture{CopyAttempt: failed, CopyPolicy: policy, FailureHistoryJSON: head.FailureHistoryJSON}, code, s.now())
	if historyErr != nil {
		return nil, historyErr
	}
	updates := map[string]any{"last_checked_at": s.now(), "last_check_code": code, "next_check_at": s.now() + delay, "check_failure_count": failed, "failure_history_json": history, "lease_owner": "", "lease_until": 0, "revision": head.Revision + 1, "updated_at": s.now()}
	if teamFactIsCopyBudgetCode(code) {
		updates["copy_failure_policy"], updates["copy_failure_code"] = policy, code
	}
	u := s.DB.WithContext(finish).Model(&model.TeamProjectFactCaptureHead{}).Where("scope_key = ? AND revision = ? AND lease_owner = ?", scope, head.Revision, worker).Updates(updates)
	if u.Error != nil || u.RowsAffected != 1 {
		return nil, errors.New("team_fact_current_failure_receipt_unconfirmed")
	}
	return nil, err
}

func (s TeamProjectFactCaptureService) copyCurrentCut(ctx context.Context, tx *gorm.DB, row *model.TeamProjectFactCapture, policy, worker string, create bool) error {
	if create {
		if err := tx.Create(row).Error; err != nil {
			return err
		}
	}
	u := tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND cancel_requested = ? AND state IN ?", row.ID, row.Revision, false, []string{"requested", "copying", "copy_retry_pending", "copy_unknown"}).Updates(map[string]any{"state": "copying", "copy_attempt": row.CopyAttempt + 1, "copy_policy": policy, "copy_started_at": s.now(), "lease_owner": worker, "revision": row.Revision + 1, "updated_at": s.now()})
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_current_copy_cas")
	}
	row.Revision++
	row.CopyAttempt++
	row.CopyPolicy = policy
	row.CopyStartedAt = s.now()
	row.LeaseOwner = worker
	row.State = "copying"
	u = tx.Model(&model.TeamProjectFactCapture{}).Where("id = ? AND revision = ? AND lease_owner = ?", row.ID, row.Revision, worker).Update("revision", row.Revision+1)
	if u.Error != nil {
		return u.Error
	}
	if u.RowsAffected != 1 {
		return errors.New("team_fact_current_copy_cas")
	}
	if err := s.copyFactSources(ctx, tx, row); err != nil {
		return err
	}
	return tx.First(row, "id = ?", row.ID).Error
}

func (s TeamProjectFactCaptureService) currentHeadResult(ctx context.Context, p model.TeamProject, head model.TeamProjectFactCaptureHead, reused bool, code string) (*TeamProjectFactCurrentResult, error) {
	result := &TeamProjectFactCurrentResult{Reused: reused, CheckCode: code, NextCheckAt: head.NextCheckAt, ResumeState: "waiting_check"}
	if head.LastCheckCode == "copy_budget_unresolved" || teamFactIsCopyBudgetCode(head.LastCheckCode) {
		result.ResumeState = "copy_budget_blocked"
	}
	if head.ActiveCaptureID == "" {
		return result, nil
	}
	var row model.TeamProjectFactCapture
	if err := s.DB.WithContext(ctx).First(&row, "id = ? AND owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", head.ActiveCaptureID, p.OwnerKey, p.ID, p.UserID, p.AnswerUserID).Error; err != nil {
		return nil, err
	}
	if _, err := teamFactCurrentBinding(ctx, s.DB, p, &row); err != nil {
		return nil, err
	}
	if row.CancelRequested || row.State == "canceled" || row.State == "superseded" {
		return nil, errors.New("team_fact_current_cut_not_active")
	}
	if row.State == "ready" {
		if err := VerifyTeamProjectFactReady(ctx, s.DB, row); err != nil {
			return nil, err
		}
	} else if row.State == "staged" || row.State == "paging" {
		if err := s.verifyFactCaptureReceipt(ctx, row); err != nil {
			return nil, err
		}
	}
	result.Capture = &row
	teamFactCurrentResume(result, s.now())
	return result, nil
}

func teamFactCurrentResume(result *TeamProjectFactCurrentResult, now int64) {
	if result.ResumeState == "copy_budget_blocked" {
		return
	}
	row := result.Capture
	if row == nil {
		result.ResumeState = "waiting_check"
		return
	}
	result.ResumeState = row.State
	if row.State != "staged" && row.State != "paging" {
		return
	}
	if row.FailureCode == "team_fact_page_original_cell_capacity" {
		result.ResumeState = "source_repair_required"
		return
	}
	if row.FailureCode != "" {
		switch row.FailureCode {
		case "team_fact_page_original_row_capacity", "team_fact_page_boolean_type_invalid", "team_fact_page_integer_type_invalid", "team_fact_page_string_type_invalid", "team_fact_page_payload_capacity", "team_fact_page_source_key_invalid":
			result.ResumeState = "source_repair_required"
		default:
			// Unknown/integrity/driver failures require a classified recovery
			// action. Eligibility time alone is not evidence of a repair.
			result.ResumeState = "failure_review_required"
		}
		return
	}
	if row.NextRetryAt > now {
		result.ResumeState = "page_retry_deferred"
		return
	}
	result.CanAdvancePages = true
}

func teamFactCurrentBinding(ctx context.Context, db *gorm.DB, p model.TeamProject, cut *model.TeamProjectFactCapture) (model.TeamProjectRepositoryBinding, error) {
	var b model.TeamProjectRepositoryBinding
	if p.RepositoryBindingID != "" {
		if err := db.WithContext(ctx).First(&b, "id = ? AND owner_key = ? AND project_id = ?", p.RepositoryBindingID, p.OwnerKey, p.ID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return b, errors.New("team_fact_current_authorization_changed")
			}
			return b, err
		}
		if !b.Private || b.AuthorizationRef == "" || (b.State != "authorized" && b.State != "verified") {
			return b, errors.New("team_fact_current_authorization_changed")
		}
	}
	if cut != nil && (cut.State == "staged" || cut.State == "paging" || cut.State == "ready") && (cut.BindingID != p.RepositoryBindingID || cut.BindingRevision != b.Revision) {
		return b, errors.New("team_fact_current_authorization_changed")
	}
	return b, nil
}

func teamFactCanonicalChanged(ctx context.Context, db *gorm.DB, p model.TeamProject, cut model.TeamProjectFactCapture) (bool, error) {
	for _, spec := range model.TeamProjectFactSourceSpecs() {
		from, args, err := teamFactCurrentSourceSelection(db, spec, p)
		if err != nil {
			return false, err
		}
		equal, eqArgs, err := teamFactCanonicalEquality(db, spec)
		if err != nil {
			return false, err
		}
		stage := teamFactMustQuote(db, spec.StagingTable)
		capCol := teamFactMustQuote(db, "capture_id")
		id := teamFactMustQuote(db, "id")
		var changed bool
		query := "SELECT EXISTS (SELECT 1" + from + " AND NOT EXISTS (SELECT 1 FROM " + stage + " t WHERE t." + capCol + " = ? AND t." + id + " = s." + id + " AND " + equal + "))"
		values := append(append(append([]any{}, args...), cut.ID), eqArgs...)
		if err = db.WithContext(ctx).Raw(query, values...).Scan(&changed).Error; err != nil {
			return false, &teamFactCopyStageError{Source: spec.Kind, Stage: "compare_live", Cause: err}
		}
		if changed {
			return true, nil
		}
		pk, err := teamFactExactEqual(db, "t."+id, "s."+id, !spec.IDNumeric)
		if err != nil {
			return false, err
		}
		query = "SELECT EXISTS (SELECT 1 FROM " + stage + " t WHERE t." + capCol + " = ? AND NOT EXISTS (SELECT 1" + from + " AND s." + id + " = t." + id + " AND " + pk + "))"
		values = append([]any{cut.ID}, args...)
		if err = db.WithContext(ctx).Raw(query, values...).Scan(&changed).Error; err != nil {
			return false, &teamFactCopyStageError{Source: spec.Kind, Stage: "compare_staged", Cause: err}
		}
		if changed {
			return true, nil
		}
	}
	return false, nil
}

func teamFactCurrentSourceSelection(db *gorm.DB, spec model.TeamProjectFactSourceSpec, p model.TeamProject) (string, []any, error) {
	switch spec.Kind {
	case "projects", "repository_bindings", "runs", "result_review_episodes", "document_versions":
		return teamFactSourceSelection(db, spec, model.TeamProjectFactCapture{}, p)
	}
	q := func(name string) string { return teamFactMustQuote(db, name) }
	query := " FROM " + q(spec.SourceTable) + " s WHERE "
	scope := "r." + q("project_id") + " = ? AND r." + q("owner_key") + " = ? AND r." + q("user_id") + " = ? AND r." + q("answer_user_id") + " = ?"
	args := []any{p.ID, p.OwnerKey, p.UserID, p.AnswerUserID}
	match := "r." + q("id") + " = s." + q("run_id")
	if spec.Kind == "execution_snapshots" {
		match = "r." + q("config_snapshot_id") + " = s." + q("id") + " AND r." + q("user_id") + " = s." + q("user_id") + " AND r." + q("team_id") + " = s." + q("team_id")
	}
	if spec.Kind == "run_events" {
		match += " AND s." + q("sequence") + " <= r." + q("event_sequence")
	}
	if spec.Kind == "expert_escalations" {
		query += "s." + q("owner_key") + " = ? AND s." + q("project_id") + " = ? AND "
		args = append([]any{p.OwnerKey, p.ID}, args...)
	}
	return query + "EXISTS (SELECT 1 FROM " + q("team_runs") + " r WHERE " + scope + " AND " + match + ")", args, nil
}

func teamFactExactEqual(db *gorm.DB, a, b string, text bool) (string, error) {
	switch db.Dialector.Name() {
	case "sqlite":
		if text {
			a = "CAST(" + a + " AS BLOB)"
			b = "CAST(" + b + " AS BLOB)"
		}
		return "(" + a + " IS " + b + ")", nil
	case "mysql":
		if text {
			a = "CAST(" + a + " AS BINARY)"
			b = "CAST(" + b + " AS BINARY)"
		}
		return "(" + a + " <=> " + b + ")", nil
	case "postgres":
		if text {
			a = "convert_to(" + a + ",'UTF8')"
			b = "convert_to(" + b + ",'UTF8')"
		}
		return "(" + a + " IS NOT DISTINCT FROM " + b + ")", nil
	default:
		return "", errors.New("team_fact_current_dialect_unsupported")
	}
}

func teamFactCanonicalEquality(db *gorm.DB, spec model.TeamProjectFactSourceSpec) (string, []any, error) {
	types, err := teamFactPageTypes(spec)
	if err != nil {
		return "", nil, err
	}
	pairs := []string{}
	args := []any{}
	for _, field := range TeamProjectFactCanonicalColumns(spec) {
		kind, known := types[field.Column]
		if !known {
			return "", nil, errors.New("team_fact_current_column_unknown")
		}
		q, err := teamFactQuote(db, field.Column)
		if err != nil {
			return "", nil, err
		}
		expressions := []string{"s." + q, "t." + q}
		for i, expression := range expressions {
			switch field.Normalizer {
			case "identity/v1":
				if len(field.StringMappings) != 0 {
					return "", nil, errors.New("team_fact_current_normalizer_invalid")
				}
			case "repository-authorization-state/v1":
				if kind != reflect.String || spec.Kind != "repository_bindings" || field.Column != "state" {
					return "", nil, errors.New("team_fact_current_normalizer_invalid")
				}
				mapped := "CASE"
				for _, mapping := range field.StringMappings {
					eq, e := teamFactExactEqual(db, expression, "?", true)
					if e != nil {
						return "", nil, e
					}
					mapped += " WHEN " + eq + " THEN ?"
					args = append(args, mapping[0], mapping[1])
				}
				expressions[i] = mapped + " ELSE " + expression + " END"
			default:
				return "", nil, errors.New("team_fact_current_normalizer_unknown")
			}
		}
		pair, err := teamFactExactEqual(db, expressions[0], expressions[1], kind == reflect.String)
		if err != nil {
			return "", nil, err
		}
		pairs = append(pairs, pair)
	}
	if len(pairs) == 0 {
		return "", nil, errors.New("team_fact_current_columns_empty")
	}
	return strings.Join(pairs, " AND "), args, nil
}

func teamFactCellRepairProof(ctx context.Context, db *gorm.DB, p model.TeamProject, cut model.TeamProjectFactCapture) (bool, model.TeamDocument, error) {
	var failures []model.TeamProjectFactCaptureSource
	if err := db.WithContext(ctx).Where("capture_id = ? AND failure_code = ?", cut.ID, "team_fact_page_original_cell_capacity").Limit(2).Find(&failures).Error; err != nil {
		return false, "", err
	}
	if len(failures) != 1 {
		return false, "", errors.New("team_fact_current_failure_detail_missing")
	}
	source := failures[0]
	var detail TeamProjectFactSourceFailureDetail
	if common.DecodeJsonStrict([]byte(source.FailureDetailJSON), &detail) != nil || detail.Schema != "team-project-fact-source-failure/v1" || detail.CaptureID != cut.ID || detail.SourceKind != source.SourceKind || detail.SourceID == "" || detail.Code != source.FailureCode || detail.CanonicalPolicy != TeamProjectFactCanonicalSchema || detail.Condition != "measured_bytes>cell_limit" || detail.OriginalSHA256State != "not_computed_length_gate" || detail.CellLimit != teamFactPageCellLimit || detail.MeasuredBytes <= detail.CellLimit || detail.SourceRevision != source.Revision || detail.LastTextID != source.LastTextID || detail.LastNumericID != source.LastNumericID || detail.ProcessedRows != source.ProcessedRows || detail.ExpectedRows != source.ExpectedRows {
		return false, "", errors.New("team_fact_current_failure_detail_invalid")
	}
	var spec model.TeamProjectFactSourceSpec
	for _, candidate := range model.TeamProjectFactSourceSpecs() {
		if candidate.Kind == source.SourceKind {
			spec = candidate
			break
		}
	}
	if spec.Kind == "" {
		return false, "", errors.New("team_fact_current_failure_source_unknown")
	}
	types, err := teamFactPageTypes(spec)
	if err != nil {
		return false, "", err
	}
	columns := []string{}
	found := false
	for _, field := range TeamProjectFactCanonicalColumns(spec) {
		if types[field.Column] == reflect.String {
			columns = append(columns, field.Column)
			if field.Column == detail.Column {
				found = true
			}
		}
	}
	if !found {
		return false, "", errors.New("team_fact_current_failure_column_invalid")
	}
	key := any(detail.SourceID)
	if spec.IDNumeric {
		n, e := strconv.ParseInt(detail.SourceID, 10, 64)
		if e != nil || strconv.FormatInt(n, 10) != detail.SourceID {
			return false, "", errors.New("team_fact_current_failure_key_invalid")
		}
		key = n
	}
	length := func(expression string) string {
		if db.Dialector.Name() == "sqlite" {
			return "LENGTH(CAST(" + expression + " AS BLOB))"
		}
		return "OCTET_LENGTH(" + expression + ")"
	}
	var original sql.NullInt64
	if err = db.WithContext(ctx).Table(spec.StagingTable).Select(length(teamFactMustQuote(db, detail.Column))).Where("capture_id = ? AND id = ?", cut.ID, key).Row().Scan(&original); err != nil {
		return false, "", errors.New("team_fact_current_failed_original_missing")
	}
	if !original.Valid || original.Int64 != detail.MeasuredBytes {
		return false, "", errors.New("team_fact_current_failed_original_changed")
	}
	from, args, err := teamFactCurrentSourceSelection(db, spec, p)
	if err != nil {
		return false, "", err
	}
	measure := []string{}
	values := make([]sql.NullInt64, len(columns))
	dest := make([]any, len(columns))
	for i, column := range columns {
		measure = append(measure, length("s."+teamFactMustQuote(db, column)))
		dest[i] = &values[i]
	}
	id := teamFactMustQuote(db, "id")
	exact, err := teamFactExactEqual(db, "s."+id, "?", !spec.IDNumeric)
	if err != nil {
		return false, "", err
	}
	args = append(args, key, key)
	query := "SELECT " + strings.Join(measure, ",") + from + " AND s." + id + " = ? AND " + exact
	err = db.WithContext(ctx).Raw(query, args...).Row().Scan(dest...)
	removed := errors.Is(err, sql.ErrNoRows)
	if err != nil && !removed {
		return false, "", &teamFactCopyStageError{Source: spec.Kind, Stage: "repair_measure", Cause: err}
	}
	var total, newBytes int64
	if !removed {
		for i, value := range values {
			if value.Valid {
				if value.Int64 < 0 || value.Int64 > teamFactPageCellLimit {
					return false, "", nil
				}
				total += value.Int64
			}
			if columns[i] == detail.Column {
				newBytes = value.Int64
			}
		}
		if total > teamFactPageRowLimit {
			return false, "", nil
		}
	}
	proof, err := common.Marshal(map[string]any{"schema": "team-project-fact-supersession/v1", "reason": "failed_cell_source_removed_or_within_capacity", "predecessor_capture_id": cut.ID, "failure": detail, "source_removed": removed, "current_cell_bytes": newBytes, "current_row_string_bytes": total, "canonical_policy": TeamProjectFactCanonicalSchema, "archive_predecessor_required": true})
	return true, model.TeamDocument(proof), err
}
