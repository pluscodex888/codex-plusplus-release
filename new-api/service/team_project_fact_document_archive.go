package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/model"
)

// A document reference in a fact segment is not proof of its external bytes.
// This private result is ready for the unified publisher only when sealed.
type teamFactDocumentPrepared struct {
	VersionID string
	State     string
	NextChunk int64
	Archive   TeamProjectBlobArchive
}

func (s TeamProjectArchiveService) prepareFactDocumentOriginal(ctx context.Context, userID int, projectID, cutID string, pageNo int64, ordinal int) (*teamFactDocumentPrepared, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	p, binding, err := recordProjectScope(ctx, s, userID, projectID)
	if err != nil {
		return nil, err
	}
	reader := TeamProjectFactPageService{DB: s.DB, Now: s.Now}
	segment, err := reader.readOriginalSegmentRows(ctx, userID, projectID, cutID, "document_versions", pageNo, ordinal, 1)
	if err != nil {
		return nil, err
	}
	if len(segment.Rows) == 0 {
		return nil, errors.New("team_fact_document_original_missing")
	}
	row := segment.Rows[0]
	fields := map[string]teamFactOriginalField{}
	for _, f := range row.Fields {
		fields[f.Column] = f
	}
	for _, name := range []string{"owner_key", "project_id", "bytes", "received_at", "content_sha256", "availability", "content_encoding"} {
		f, ok := fields[name]
		if !ok || f.Null {
			return nil, errors.New("team_fact_document_metadata_missing")
		}
	}
	if string(fields["owner_key"].Value) != p.OwnerKey || string(fields["project_id"].Value) != p.ID {
		return nil, model.ErrTeamNotFound
	}
	if string(fields["availability"].Value) != "received" {
		return nil, errors.New("team_fact_document_original_unavailable")
	}
	size, err := strconv.ParseInt(fields["bytes"].Scalar, 10, 64)
	if err != nil || size < 0 {
		return nil, errors.New("team_fact_document_size_invalid")
	}
	received, err := strconv.ParseInt(fields["received_at"].Scalar, 10, 64)
	if err != nil || received <= 0 {
		return nil, errors.New("team_fact_document_original_unavailable")
	}
	sha := string(fields["content_sha256"].Value)
	if len(sha) != 64 || !teamGitOID(sha) {
		return nil, errors.New("team_fact_document_hash_invalid")
	}
	store, err := s.objectStore(s.DB)
	if err != nil {
		return nil, err
	}
	var input io.Reader
	if string(fields["content_encoding"].Value) == "object-v1" {
		ref := fields["object_ref"]
		if ref.Null || !teamBlobValidID(string(ref.Value)) {
			return nil, errors.New("team_fact_document_object_missing")
		}
		stream, e := store.OpenStream(ctx, p.OwnerKey, p.ID, string(ref.Value), 0, -1)
		if e != nil {
			return nil, e
		}
		defer stream.Close()
		if stream.Bytes != size || stream.PlainSHA256 != sha {
			return nil, errors.New("team_fact_document_object_mismatch")
		}
		// Already encrypted originals can be reused without copying/re-encrypting
		// large documents. PrepareArchive authenticates the original manifest and
		// stored chunk hashes; ownership and fixed source hash were checked above.
		if stream.Encoding == "encrypted-chunks-v1" {
			session, e := store.PrepareArchive(ctx, p.OwnerKey, p.ID, string(ref.Value))
			if e != nil {
				return nil, e
			}
			if _, e = reader.scope(ctx, s.DB, userID, projectID, cutID); e != nil {
				return nil, e
			}
			return &teamFactDocumentPrepared{VersionID: row.ID, State: "sealed", Archive: session.Descriptor}, nil
		}
		input = stream
	} else {
		content := fields["content"]
		if content.Null {
			return nil, errors.New("team_fact_document_original_missing")
		}
		text := model.TeamDocument(content.Value)
		body, e := TeamProjectDocumentBytes(model.TeamProjectDocumentVersion{Content: &text, ContentEncoding: string(fields["content_encoding"].Value), ContentSHA256: sha, Bytes: size})
		if e != nil {
			return nil, e
		}
		input = bytes.NewReader(body)
	}
	source := TeamProjectBlobSource{OwnerKey: p.OwnerKey, ProjectID: p.ID, BindingID: binding.ID, BindingRevision: binding.Revision, Kind: "project_fact_document_original", ID: teamScopeKey(teamFactOriginalSchema, cutID, row.ID), Version: sha, ExpectedSHA256: sha, Bytes: size, Protected: true}
	receipt, err := store.Receive(ctx, source, input, 2)
	if err != nil {
		return nil, err
	}
	if receipt == nil || receipt.Encoding != "encrypted-chunks-v1" {
		return nil, errors.New("team_fact_document_encryption_required")
	}
	if _, err = reader.scope(ctx, s.DB, userID, projectID, cutID); err != nil {
		return nil, err
	}
	result := &teamFactDocumentPrepared{VersionID: row.ID, State: receipt.State, NextChunk: receipt.NextChunk}
	if receipt.State != "sealed" {
		return result, nil
	}
	if receipt.PlainSHA256 != sha || receipt.Bytes != size {
		return nil, errors.New("team_fact_document_object_mismatch")
	}
	session, err := store.PrepareArchive(ctx, p.OwnerKey, p.ID, receipt.ObjectRef)
	if err != nil {
		return nil, err
	}
	result.Archive = session.Descriptor
	return result, nil
}
