package service

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/model"
)

// Normalize only proven EOF transitions. This does not create/read live facts.
func (s TeamProjectArchiveService) recordGitNormalizeCursor(ctx context.Context, h model.TeamProjectRecordGit, c recordGitCursor) (recordGitCursor, error) {
	if c.Stage == "facts" && c.Source == len(model.TeamProjectFactSourceSpecs()) {
		if c.Page != 0 || c.Ordinal != 0 {
			return c, errors.New("team_record_git_coverage_invalid")
		}
		c = recordGitCursor{Stage: "documents"}
	}
	if c.Stage != "documents" {
		return c, nil
	}
	var source model.TeamProjectFactCaptureSource
	if err := s.DB.WithContext(ctx).First(&source, "capture_id = ? AND source_kind = ?", h.CaptureID, "document_versions").Error; err != nil {
		return c, err
	}
	for n := 0; n < 2; n++ {
		if c.Page == source.PageCount && c.Ordinal == 0 {
			return recordGitCursor{Stage: "audit"}, nil
		}
		if c.Page < 0 || c.Page >= source.PageCount {
			return c, errors.New("team_record_git_coverage_invalid")
		}
		var stored model.TeamProjectFactPage
		if err := s.DB.WithContext(ctx).First(&stored, "capture_id = ? AND page_kind = ? AND page_no = ?", h.CaptureID, "document_versions", c.Page).Error; err != nil {
			return c, err
		}
		page, err := teamFactPageDecode(stored)
		if err != nil {
			return c, err
		}
		if c.Ordinal < 0 || c.Ordinal > len(page.Entries) {
			return c, errors.New("team_record_git_coverage_invalid")
		}
		if c.Ordinal < len(page.Entries) {
			return c, nil
		}
		c.Page++
		c.Ordinal = 0
	}
	return c, errors.New("team_record_git_unexpected_empty_pages")
}

func (s TeamProjectArchiveService) recordGitCoverage(ctx context.Context, h model.TeamProjectRecordGit, step model.TeamProjectRecordGitStep, plan recordGitPlan, branch string) error {
	m := plan.Manifest
	expected := recordGitCursor{Stage: "facts"}
	if step.Sequence > 1 {
		var previous model.TeamProjectRecordGitStep
		if err := s.DB.WithContext(ctx).First(&previous, "head_id = ? AND sequence = ?", h.ID, step.Sequence-1).Error; err != nil {
			return err
		}
		prior, _, err := recordGitReadStep(previous, branch)
		if err != nil {
			return err
		}
		p := prior.Manifest
		if p.EndFile < p.TotalFiles {
			if m.StartFile != p.EndFile || m.TotalFiles != p.TotalFiles || m.ObjectRef != p.ObjectRef || m.Before != p.Before || m.After != p.After || m.Kind != p.Kind || plan.RecoverySHA256 != prior.RecoverySHA256 {
				return errors.New("team_record_git_object_parts_incomplete")
			}
			return nil
		}
		expected, err = s.recordGitNormalizeCursor(ctx, h, p.After)
		if err != nil {
			return err
		}
	}
	if m.StartFile != 0 || m.Before != expected || m.Kind != expected.Stage {
		return errors.New("team_record_git_coverage_incomplete")
	}
	if m.Kind == "documents" {
		after := m.Before
		after.Ordinal++
		if m.After != after {
			return errors.New("team_record_git_document_coverage_invalid")
		}
		return nil
	}
	if m.Kind != "facts" {
		return errors.New("team_record_git_coverage_invalid")
	}
	specs := model.TeamProjectFactSourceSpecs()
	if m.Before.Source < 0 || m.Before.Source >= len(specs) {
		return errors.New("team_record_git_coverage_invalid")
	}
	var source model.TeamProjectFactCaptureSource
	if err := s.DB.WithContext(ctx).First(&source, "capture_id = ? AND source_kind = ?", h.CaptureID, specs[m.Before.Source].Kind).Error; err != nil {
		return err
	}
	var stored model.TeamProjectFactPage
	if err := s.DB.WithContext(ctx).First(&stored, "capture_id = ? AND page_kind = ? AND page_no = ?", h.CaptureID, source.SourceKind, m.Before.Page).Error; err != nil {
		return err
	}
	page, err := teamFactPageDecode(stored)
	if err != nil {
		return err
	}
	if source.State != "complete" || m.Before.Page < 0 || m.Before.Page >= source.PageCount || m.Before.Ordinal < 0 || m.Before.Ordinal > len(page.Entries) || (m.Before.Ordinal == len(page.Entries) && len(page.Entries) > 0) {
		return errors.New("team_record_git_coverage_invalid")
	}
	if m.After.Stage != m.Before.Stage {
		return errors.New("team_record_git_coverage_invalid")
	}
	if m.After.Source == m.Before.Source && m.After.Page == m.Before.Page {
		if m.After.Ordinal <= m.Before.Ordinal || m.After.Ordinal >= len(page.Entries) {
			return errors.New("team_record_git_segment_coverage_invalid")
		}
		return nil
	}
	after := m.Before
	after.Page++
	after.Ordinal = 0
	if after.Page == source.PageCount {
		after.Source++
		after.Page = 0
	}
	if m.After != after {
		return errors.New("team_record_git_page_coverage_invalid")
	}
	return nil
}
