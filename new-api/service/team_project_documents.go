package service

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"mime"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const TeamProjectInlineDocumentLimit = 1024 * 1024
const TeamProjectStoredDocumentLimit = 8 * 1024 * 1024

// Receiving a document is a fact, not proof that a task adopted it or that it
// reached Git. The expected version makes interrupted uploads safely replayable.
type TeamProjectDocumentInput struct {
	DocumentID       string  `json:"document_id,omitempty"`
	LogicalPath      string  `json:"logical_path"`
	Kind             string  `json:"kind"`
	ExpectedRevision int64   `json:"expected_revision"`
	Content          *string `json:"content"`
	ContentBase64    *string `json:"content_base64,omitempty"`
	ContentType      string  `json:"content_type,omitempty"`
	ContentSHA256    string  `json:"content_sha256"`
	SourceGitCommit  string  `json:"source_git_commit,omitempty"`
}

type TeamProjectDocumentService struct {
	DB  *gorm.DB
	Now func() time.Time
}

func (s TeamProjectDocumentService) now() int64 {
	if s.Now != nil {
		return s.Now().Unix()
	}
	return time.Now().Unix()
}

func validTeamDocumentPath(value string) bool {
	if value == "" || len(value) > 1024 || !utf8.ValidString(value) || path.IsAbs(value) || path.Clean(value) != value || strings.ContainsAny(value, "\\:\x00\r\n") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, ".env") {
			return false
		}
	}
	return true
}

func validTeamSourceGitOID(value string) bool {
	if value == "" {
		return true
	}
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	for _, c := range value {
		if !strings.ContainsRune("0123456789abcdef", c) {
			return false
		}
	}
	return true
}

// TeamProjectDocumentBytes decodes storage and validates the original bytes.
// Encoding is a storage fact, never permission to interpret or execute content.
func TeamProjectDocumentBytes(row model.TeamProjectDocumentVersion) ([]byte, error) {
	if row.Content == nil || row.Bytes < 0 || row.Bytes > TeamProjectStoredDocumentLimit {
		return nil, errors.New("team_document_body_unavailable")
	}
	var body []byte
	switch row.ContentEncoding {
	case "", "utf8":
		body = []byte(*row.Content)
	case "base64":
		if len(*row.Content) > base64.StdEncoding.EncodedLen(TeamProjectStoredDocumentLimit) {
			return nil, errors.New("team_document_body_too_large")
		}
		var err error
		body, err = base64.StdEncoding.Strict().DecodeString(string(*row.Content))
		if err != nil {
			return nil, errors.New("team_document_encoding_invalid")
		}
	default:
		return nil, errors.New("team_document_encoding_invalid")
	}
	if int64(len(body)) != row.Bytes || TeamBytesDigest(body) != row.ContentSHA256 {
		return nil, errors.New("team_document_integrity_failed")
	}
	return body, nil
}

// ReceiveInline never opens a client path, executes Git or changes a task.
// Text or base64 transport carries actual bytes; an absent body is not received.
func (s TeamProjectDocumentService) ReceiveInline(ctx context.Context, userID int, projectID string, input TeamProjectDocumentInput) (*model.TeamProjectDocumentVersion, error) {
	if s.DB == nil || userID <= 0 || projectID == "" {
		return nil, teamProtocolError("team_project_not_found", 404, "project not found")
	}
	if !validTeamDocumentPath(input.LogicalPath) || input.Kind == "" || len(input.Kind) > 64 || input.ExpectedRevision < 0 || input.ExpectedRevision == int64(^uint64(0)>>1) || (input.Content == nil) == (input.ContentBase64 == nil) || !validTeamSourceGitOID(input.SourceGitCommit) {
		return nil, teamProtocolError("team_document_invalid", 400, "invalid document content, path or revision")
	}
	var original []byte
	encoding := "utf8"
	stored := ""
	if input.Content != nil {
		if !utf8.ValidString(*input.Content) || len(*input.Content) > TeamProjectInlineDocumentLimit {
			return nil, teamProtocolError("team_document_invalid", 400, "invalid inline text")
		}
		original = []byte(*input.Content)
		stored = *input.Content
	} else {
		if len(*input.ContentBase64) > base64.StdEncoding.EncodedLen(TeamProjectStoredDocumentLimit) {
			return nil, teamProtocolError("team_document_too_large", 413, "document exceeds controlled intake limit")
		}
		var err error
		original, err = base64.StdEncoding.Strict().DecodeString(*input.ContentBase64)
		if err != nil || len(original) > TeamProjectStoredDocumentLimit || base64.StdEncoding.EncodeToString(original) != *input.ContentBase64 {
			return nil, teamProtocolError("team_document_invalid", 400, "invalid encoded document")
		}
		encoding = "base64"
		stored = *input.ContentBase64
	}
	if TeamBytesDigest(original) != input.ContentSHA256 {
		return nil, teamProtocolError("team_document_invalid", 400, "document digest differs from received bytes")
	}
	contentType := input.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
		if encoding == "utf8" {
			contentType = "text/plain; charset=utf-8"
		}
	}
	if _, _, err := mime.ParseMediaType(contentType); err != nil || len(contentType) > 128 || strings.ContainsAny(contentType, "\r\n") {
		return nil, teamProtocolError("team_document_invalid", 400, "invalid content type")
	}
	var result model.TeamProjectDocumentVersion
	err := s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var project model.TeamProject
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", projectID, userID).First(&project).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return teamProtocolError("team_project_not_found", 404, "project not found")
		} else if err != nil {
			return err
		}
		documentID := input.DocumentID
		if documentID == "" {
			documentID = teamScopeKey("team-project-document/v1", project.OwnerKey, project.ID, input.LogicalPath)
		}
		if len(documentID) > 64 {
			return teamProtocolError("team_document_invalid", 400, "invalid document identity")
		}
		query := tx.Where("owner_key = ? AND project_id = ? AND document_id = ?", project.OwnerKey, project.ID, documentID)
		var previous model.TeamProjectDocumentVersion
		err := query.Order("revision DESC").First(&previous).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if input.DocumentID != "" && previous.ID == "" {
			return teamProtocolError("team_document_not_found", 404, "document not found")
		}
		// Match the original accepted version even after a later revision exists.
		// This is an idempotent upload result, not a claim that it is latest.
		var replay model.TeamProjectDocumentVersion
		err = tx.Where("owner_key = ? AND project_id = ? AND document_id = ? AND revision = ?", project.OwnerKey, project.ID, documentID, input.ExpectedRevision+1).First(&replay).Error
		if err == nil {
			replayed, decodeErr := TeamProjectDocumentBytes(replay)
			if decodeErr == nil && bytes.Equal(replayed, original) && replay.LogicalPath == input.LogicalPath && replay.Kind == input.Kind && replay.SourceGitCommit == input.SourceGitCommit && replay.ContentType == contentType {
				result = replay
				return nil
			}
			return teamProtocolError("team_document_revision_conflict", 409, "document revision already has different content")
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if previous.Revision != input.ExpectedRevision {
			return teamProtocolError("team_document_revision_conflict", 409, "document changed; read the current revision")
		}
		body := model.TeamDocument(stored)
		result = model.TeamProjectDocumentVersion{
			ID: common.GetUUID(), OwnerKey: project.OwnerKey, ProjectID: project.ID, DocumentID: documentID,
			Revision: input.ExpectedRevision + 1, LogicalPath: input.LogicalPath, Kind: input.Kind,
			PreviousVersionID: previous.ID, ContentSHA256: input.ContentSHA256, Bytes: int64(len(original)),
			ContentType: contentType, ContentEncoding: encoding, Content: &body, Availability: "received",
			ReceivedAt: s.now(), CreatedAt: s.now(), SourceKind: "authenticated_document_upload",
			// Reported source identity remains distinct from verified ArchiveGitCommit.
			SourceGitCommit: input.SourceGitCommit, AdoptedTaskIDsJSON: model.TeamDocument("[]"),
		}
		if project.RepositoryBindingID != "" {
			var binding model.TeamProjectRepositoryBinding
			if err := tx.Where("id = ? AND owner_key = ? AND project_id = ?", project.RepositoryBindingID, project.OwnerKey, project.ID).First(&binding).Error; err != nil {
				return err
			}
			result.BindingID, result.BindingRevision = binding.ID, binding.Revision
		}
		return tx.Create(&result).Error
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
