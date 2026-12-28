package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type TeamProjectRecordAdvance struct {
	CaptureID                                               string
	Stage                                                   string
	FactPages, IndexPages, PreparationSteps, PublishedSteps int64
	Verified                                                bool
}

func recordProjectScope(ctx context.Context, s TeamProjectArchiveService, userID int, projectID string) (*model.TeamProject, model.TeamProjectRepositoryBinding, error) {
	p, err := (TeamDashboardService{DB: s.DB, Now: s.Now}).project(ctx, userID, projectID)
	if err != nil {
		return nil, model.TeamProjectRepositoryBinding{}, err
	}
	if !p.AIEnabled {
		return nil, model.TeamProjectRepositoryBinding{}, errors.New("team_records_not_enabled")
	}
	b, err := teamFactCurrentBinding(ctx, s.DB, *p, nil)
	if err != nil {
		return nil, b, err
	}
	if b.ID == "" {
		return nil, b, errors.New("team_records_repository_required")
	}
	_, _, err = s.preparationScope(ctx, s.DB, model.TeamProjectProgressSnapshot{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: b.ID, BindingRevision: b.Revision})
	return p, b, err
}

func teamRecordSafeError(err error) string {
	if err == nil {
		return ""
	}
	if code := teamRecordProtocolErrorCode(err); code != "" {
		return code
	}
	return "team_records" + teamFactSQLFailureClass(err)
}

// Command diagnostics may follow a protocol code. Retain only the validated
// code; command text, private values and stderr never enter durable status.
func teamRecordProtocolErrorCode(err error) string {
	if err == nil {
		return ""
	}
	code, _, _ := strings.Cut(err.Error(), ":")
	if len(code) > 5 && strings.HasPrefix(code, "team_") && teamExecutionIndexSafeCode.MatchString(code) {
		return code
	}
	return ""
}

func recordGitQuery(db *gorm.DB, p model.TeamProject, b model.TeamProjectRepositoryBinding, cut string) *gorm.DB {
	return db.Where("owner_key = ? AND project_id = ? AND capture_id = ? AND binding_id = ? AND binding_revision = ?", p.OwnerKey, p.ID, cut, b.ID, b.Revision)
}

// The current cut is pinned through publication. Observing a newer task
// version cannot continually replace a ready-but-unpublished predecessor.
func (s TeamProjectArchiveService) currentRecordCut(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding) (*TeamProjectFactCurrentResult, error) {
	facts := TeamProjectFactCaptureService{DB: s.DB, Now: s.Now}
	var head model.TeamProjectFactCaptureHead
	err := s.DB.WithContext(ctx).First(&head, "scope_key = ?", teamScopeKey("project-fact-current/v1", p.OwnerKey, p.ID, p.UserID, p.AnswerUserID)).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if err == nil && head.ActiveCaptureID != "" {
		var cut model.TeamProjectFactCapture
		if err = s.DB.WithContext(ctx).First(&cut, "id = ? AND owner_key = ? AND project_id = ?", head.ActiveCaptureID, p.OwnerKey, p.ID).Error; err != nil {
			return nil, err
		}
		if cut.State == "ready" && !cut.CancelRequested && cut.BindingID == b.ID && cut.BindingRevision == b.Revision {
			var publication model.TeamProjectExecutionGit
			err = recordGitQuery(s.DB.WithContext(ctx), p, b, cut.ID).First(&publication).Error
			if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
			if errors.Is(err, gorm.ErrRecordNotFound) || publication.State != "verified" {
				if err = VerifyTeamProjectFactReady(ctx, s.DB, cut); err != nil {
					return nil, err
				}
				return &TeamProjectFactCurrentResult{Capture: &cut, Reused: true, CheckCode: "publication_pending", ResumeState: "ready"}, nil
			}
		}
	}
	return facts.EnsureCurrent(ctx, p.UserID, p.ID)
}

// AdvanceProjectRecords is the bounded consumer used by the existing
// scheduler. Its counters are diagnostics; persisted capture/index/Git rows
// remain authoritative after a scheduler process restart.
func (s TeamProjectArchiveService) AdvanceProjectRecords(ctx context.Context, userID int, projectID, worker string) (*TeamProjectRecordAdvance, error) {
	out := &TeamProjectRecordAdvance{Stage: "capture"}
	if s.DB == nil || worker == "" || len(worker) > 128 {
		return out, errors.New("team_records_worker_required")
	}
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return out, err
	}
	current, err := s.currentRecordCut(ctx, *p, b)
	if err != nil {
		return out, err
	}
	if current.Capture == nil {
		return out, errors.New("team_records_" + current.ResumeState)
	}
	cut := current.Capture
	return s.advanceRecordCut(ctx, *p, b, cut, worker, true)
}

// Observation is independent of archival success. The maintenance queue
// retains every ready predecessor, so a failed old upload cannot pin live data.
func (s TeamProjectArchiveService) advanceCurrentRecordCapture(ctx context.Context, userID int, projectID, worker string) (*TeamProjectRecordAdvance, error) {
	p, b, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, err
	}
	current, err := (TeamProjectFactCaptureService{DB: s.DB, Now: s.Now}).EnsureCurrent(ctx, userID, projectID)
	if err != nil {
		return nil, err
	}
	if current.Capture == nil {
		return nil, errors.New("team_records_" + current.ResumeState)
	}
	return s.advanceRecordCut(ctx, *p, b, current.Capture, worker, false)
}

func (s TeamProjectArchiveService) advanceRecordCut(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding, cut *model.TeamProjectFactCapture, worker string, publish bool) (*TeamProjectRecordAdvance, error) {
	out := &TeamProjectRecordAdvance{Stage: "capture"}
	userID, projectID := p.UserID, p.ID
	out.CaptureID = cut.ID
	window, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for n := 0; n < 32; n++ {
		if window.Err() != nil {
			return out, nil
		}
		if end, ok := window.Deadline(); ok && time.Until(end) < 2*time.Second {
			return out, nil
		}
		if cut.State != "ready" {
			out.Stage = "paging"
			resume := &TeamProjectFactCurrentResult{Capture: cut}
			teamFactCurrentResume(resume, s.now())
			if !resume.CanAdvancePages {
				return out, errors.New("team_records_" + resume.ResumeState)
			}
			before, err := recordFactCounts(window, s.DB, cut.ID)
			if err != nil {
				return out, err
			}
			cut, err = (TeamProjectFactPageService{DB: s.DB, Now: s.Now}).Advance(window, userID, projectID, cut.ID, 128)
			if err != nil {
				return out, err
			}
			after, e := recordFactCounts(window, s.DB, cut.ID)
			if e != nil {
				return out, e
			}
			out.FactPages += after.Pages - before.Pages
			continue
		}
		if !publish {
			out.Stage = "facts_ready"
			return out, nil
		}
		var index model.TeamProjectExecutionIndex
		err := s.DB.WithContext(window).First(&index, "capture_id = ?", cut.ID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return out, err
		}
		if errors.Is(err, gorm.ErrRecordNotFound) || index.State != "indexed" {
			out.Stage = "execution_index"
			before := index.PageCount
			next, e := s.AdvanceExecutionIndex(window, userID, projectID, cut.ID, worker)
			if e != nil {
				return out, e
			}
			out.IndexPages += next.PageCount - before
			if next.PageCount == before && next.State == index.State {
				return out, nil
			}
			continue
		}
		out.Stage = "publishing"
		before, err := s.recordPublicationToken(window, p, b, cut.ID)
		if err != nil {
			return out, err
		}
		publication, e := s.AdvanceExecutionGit(window, userID, projectID, cut.ID, worker)
		// A persisted retry deadline is a wait, not a new failed attempt.
		// Preserve the failure in the publication row and stop this tick.
		if e != nil && e.Error() == "team_execution_git_not_due" {
			return out, nil
		}
		if e != nil {
			return out, e
		}
		after, err := s.recordPublicationToken(window, p, b, cut.ID)
		if err != nil {
			return out, err
		}
		out.PublishedSteps += after.steps - before.steps
		if after.page == before.page && (after.preparation != before.preparation || after.revision != before.revision) {
			out.PreparationSteps++
		}
		if publication.State == "verified" {
			out.Stage = "verified"
			out.Verified = true
			return out, nil
		}
		if before == after {
			return out, nil
		}
		// A Git publication consumes its own bounded network window. Do not
		// start a second one using the first operation's leftover deadline.
		// The saved receipt/cursor is the next invocation's starting point.
		if out.PublishedSteps >= 1 {
			return out, nil
		}
	}
	return out, nil
}

type recordPublicationToken struct {
	steps, page, revision int64
	preparation           string
}

func (s TeamProjectArchiveService) recordPublicationToken(ctx context.Context, p model.TeamProject, b model.TeamProjectRepositoryBinding, cut string) (recordPublicationToken, error) {
	var token recordPublicationToken
	var h model.TeamProjectExecutionGit
	err := recordGitQuery(s.DB.WithContext(ctx), p, b, cut).First(&h).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return token, err
	}
	page := int64(1)
	if h.ID != "" {
		token.steps = h.StepCount
		page = h.NextPage
	}
	var prepared model.TeamProjectExecutionArchivePage
	err = s.DB.WithContext(ctx).Select("id,revision,state").Where("source_key = ?", teamScopeKey(teamExecutionArchiveSchema, p.OwnerKey, p.ID, cut, page, b.ID, b.Revision)).First(&prepared).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return token, err
	}
	token.page = page
	token.preparation = prepared.ID
	token.revision = prepared.Revision
	return token, nil
}

type teamRecordFactCounts struct {
	Pages int64
	Rows  int64 `gorm:"column:record_rows"`
}

func recordFactCounts(ctx context.Context, db *gorm.DB, cut string) (teamRecordFactCounts, error) {
	var counts teamRecordFactCounts
	err := db.WithContext(ctx).Model(&model.TeamProjectFactCaptureSource{}).Select("COALESCE(SUM(page_count),0) AS pages, COALESCE(SUM(processed_rows),0) AS record_rows").Where("capture_id = ?", cut).Scan(&counts).Error
	return counts, err
}
