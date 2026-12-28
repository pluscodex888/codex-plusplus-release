package service

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Private preparation receipt. Publication must persist its exact descriptor
// before a send, including the recovery-envelope version. It is not a Git
// receipt and must never mark project or task acceptance complete.
type teamFactOriginalPrepared struct {
	CaptureID, SourceKind  string
	PageNo                 int64
	PageDigest, PageSHA256 string
	Start, Next            int
	PageComplete           bool
	Archive                TeamProjectBlobArchive
}

func (s TeamProjectArchiveService) prepareFactOriginalSegment(ctx context.Context, userID int, projectID, cutID, sourceKind string, page int64, start int) (*teamFactOriginalPrepared, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	p, binding, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, err
	}
	reader := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	segment, err := reader.readOriginalSegment(ctx, userID, projectID, cutID, sourceKind, page, start)
	if err != nil {
		return nil, err
	}
	body, err := common.Marshal(segment)
	if err != nil {
		return nil, err
	}
	// Base64 plus typed-field metadata. The largest allowed single row is
	// bounded before loading; segment count has no project-wide ceiling.
	if len(body) > 24<<20 {
		return nil, errors.New("team_fact_original_encoded_capacity")
	}
	sha := TeamBytesDigest(body)
	source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: binding.ID, BindingRevision: binding.Revision, Kind: "project_fact_original_segment", ID: teamScopeKey(teamFactOriginalSchema, cutID, sourceKind, page, start), Version: sha, ExpectedSHA256: sha, Bytes: int64(len(body)), Protected: true}
	store, err := s.objectStore(s.DB)
	if err != nil {
		return nil, err
	}
	// Receive commits stable source/envelope/chunk identities independently;
	// retry recovers that same object after a lost caller receipt.
	if _, _, err = s.preparationScope(ctx, s.DB, model.TeamProjectProgressSnapshot{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: binding.ID, BindingRevision: binding.Revision}); err != nil {
		return nil, err
	}
	receipt, err := store.Receive(ctx, source, bytes.NewReader(body), 6)
	if err != nil {
		return nil, err
	}
	if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != sha || receipt.Bytes != int64(len(body)) {
		return nil, errors.New("team_fact_original_preparation_pending")
	}
	session, err := store.PrepareArchiveVersion(ctx, p.OwnerKey, p.ID, receipt.ObjectRef, "")
	if err != nil {
		return nil, err
	}
	if session.Descriptor.Encoding != "encrypted-chunks-v1" {
		return nil, errors.New("team_fact_original_encryption_required")
	}
	// A canceled/rebound cut is retained privately, never returned as usable.
	if _, err = reader.scope(ctx, s.DB, userID, projectID, cutID); err != nil {
		return nil, err
	}
	if _, _, err = s.preparationScope(ctx, s.DB, model.TeamProjectProgressSnapshot{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: binding.ID, BindingRevision: binding.Revision}); err != nil {
		return nil, err
	}
	return &teamFactOriginalPrepared{CaptureID: cutID, SourceKind: sourceKind, PageNo: page, PageDigest: segment.PageDigest, PageSHA256: segment.PageSHA256, Start: start, Next: segment.Next, PageComplete: segment.PageComplete, Archive: session.Descriptor}, nil
}
