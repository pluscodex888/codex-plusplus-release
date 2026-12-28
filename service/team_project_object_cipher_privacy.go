package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"regexp"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// This bounded scanner spans arbitrary Reader/chunk boundaries. A negative
// result is not a credential grant. Unknown/oversized quoted material is
// conservatively protected rather than treated as proof of safe publication.
type teamObjectProtectionScanner struct {
	tail                                    []byte
	quoted, escaped, afterString, protected bool
	quotedBytes                             []byte
	key                                     string
}

func teamObjectSecretField(key string) bool {
	n := strings.ToLower(strings.NewReplacer("_", "", "-", "", " ", "").Replace(key))
	return strings.Contains(n, "password") || strings.Contains(n, "passwd") || strings.Contains(n, "secret") || n == "token" || strings.HasSuffix(n, "accesstoken") || strings.HasSuffix(n, "refreshtoken") || strings.Contains(n, "apikey") || strings.Contains(n, "privatekey") || n == "authorization" || n == "cookie" || n == "setcookie"
}

func (s *teamObjectProtectionScanner) write(part []byte) {
	for len(part) > 0 {
		n := len(part)
		if n > 8192 {
			n = 8192
		}
		p := part[:n]
		part = part[n:]
		window := make([]byte, 0, len(s.tail)+len(p))
		window = append(window, s.tail...)
		window = append(window, p...)
		if teamProjectArchiveSecret.Match(window) || teamExecutionCredentialShape.Match(window) {
			s.protected = true
		}
		if len(window) > 8192 {
			window = window[len(window)-8192:]
		}
		s.tail = append(s.tail[:0], window...)
		for _, c := range p {
			if s.quoted {
				if len(s.quotedBytes) < 4096 {
					s.quotedBytes = append(s.quotedBytes, c)
				} else {
					s.protected = true
				}
				if s.escaped {
					s.escaped = false
					continue
				}
				if c == '\\' {
					s.escaped = true
					continue
				}
				if c == '"' {
					s.quoted = false
					s.afterString = true
					s.key = ""
					if len(s.quotedBytes) < 4096 {
						if common.Unmarshal(s.quotedBytes, &s.key) != nil {
							s.protected = true
						}
						if teamProjectArchiveSecret.MatchString(s.key) || teamExecutionCredentialShape.MatchString(s.key) {
							s.protected = true
						}
					}
					s.quotedBytes = s.quotedBytes[:0]
				}
				continue
			}
			if s.afterString {
				if c == ' ' || c == '\n' || c == '\r' || c == '\t' {
					continue
				}
				if c == ':' && teamObjectSecretField(s.key) {
					s.protected = true
				}
				s.afterString = false
				s.key = ""
			}
			if c == '"' {
				s.quoted = true
				s.quotedBytes = append(s.quotedBytes[:0], c)
			}
		}
	}
}

func TeamProjectObjectRequiresProtection(ctx context.Context, reader io.Reader) (bool, error) {
	if reader == nil {
		return false, errors.New("team_object_protection_source_unavailable")
	}
	s := teamObjectProtectionScanner{}
	buffer := make([]byte, 32<<10)
	emptyReads := 0
	for {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		n, err := reader.Read(buffer)
		if n > 0 {
			s.write(buffer[:n])
			emptyReads = 0
		} else if err == nil {
			emptyReads++
			if emptyReads > 8 {
				return false, io.ErrNoProgress
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return s.protected || s.quoted, nil
			}
			return false, errors.New("team_object_protection_source_read_failed")
		}
	}
}

var teamObjectBareFingerprint = regexp.MustCompile(`(?i)(?:^|[^a-f0-9])[a-f0-9]{64}(?:$|[^a-f0-9])`)

// This is an index, intentionally not a partially redacted copy of the source
// projection. ResultDigest, SourceWatermark, SourceVersion, goals and any other
// plaintext-derived fields belong only in its referenced encrypted original.
func TeamProjectProtectedArchiveProjection(projectID, opaqueVersion, projectionObjectRef string) ([]byte, error) {
	if !validTeamIdentifier(projectID) || !validTeamIdentifier(opaqueVersion) || teamObjectBareFingerprint.MatchString(opaqueVersion) || !teamBlobValidID(projectionObjectRef) {
		return nil, errors.New("team_protected_projection_reference_invalid")
	}
	return common.Marshal(map[string]any{"schema": "team.project.protected-index.v1", "project_id": projectID, "data_version": opaqueVersion, "protected_projection_object_ref": projectionObjectRef, "encoding": "encrypted-chunks-v1", "original_projection": "inside_authenticated_object"})
}

// The caller supplies an authenticated project/binding and an opaque archive
// alias. Full payload bytes remain recoverable; only its encrypted object is
// published. A key/storage failure never returns a plain fallback index.
func SealTeamProjectProtectedProjection(ctx context.Context, store *TeamProjectBlobStore, source TeamProjectBlobSource, payload []byte, opaqueVersion string) (*TeamProjectBlobReceipt, []byte, error) {
	if store == nil || len(payload) == 0 || len(payload) > 32*TeamProjectBlobChunkBytes || (source.Kind != "project_progress_snapshot" && source.Kind != "project_archive_manifest") {
		return nil, nil, errors.New("team_protected_projection_invalid")
	}
	if source.Bytes != int64(len(payload)) || (source.ExpectedSHA256 != "" && source.ExpectedSHA256 != TeamBytesDigest(payload)) {
		return nil, nil, errors.New("team_protected_projection_source_mismatch")
	}
	if !validTeamIdentifier(opaqueVersion) || teamObjectBareFingerprint.MatchString(opaqueVersion) {
		return nil, nil, errors.New("team_protected_projection_reference_invalid")
	}
	source.Protected = true
	source.ExpectedSHA256 = TeamBytesDigest(payload)
	receipt, err := store.Receive(ctx, source, bytes.NewReader(payload), 32)
	if err != nil {
		return receipt, nil, err
	}
	if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != source.ExpectedSHA256 {
		return receipt, nil, errors.New("team_protected_projection_pending")
	}
	index, err := TeamProjectProtectedArchiveProjection(source.ProjectID, opaqueVersion, receipt.ObjectRef)
	return receipt, index, err
}

// The legacy plaintext reader deliberately cannot read these originals. This
// adapter carries exact bytes directly from the scoped source into the owned
// encrypted sink; it never returns a plaintext fallback to archive callers.
func SealTeamProjectProtectedExecutionEvidence(ctx context.Context, db *gorm.DB, project model.TeamProject, descriptor TeamProjectExecutionEvidenceDescriptor, store *TeamProjectBlobStore, source TeamProjectBlobSource) (*TeamProjectBlobReceipt, error) {
	if store == nil || source.OwnerKey != project.OwnerKey || source.ProjectID != project.ID || source.Kind != "execution_original" || source.ID != descriptor.EvidenceID || source.Version != descriptor.SourceVersion || source.Bytes != descriptor.Bytes || (source.ExpectedSHA256 != "" && source.ExpectedSHA256 != descriptor.OriginalSHA256) {
		return nil, errors.New("team_protected_execution_binding_invalid")
	}
	original, err := readTeamProjectExecutionEvidence(ctx, db, project, descriptor, true)
	if err != nil {
		return nil, err
	}
	source.Protected = true
	source.ExpectedSHA256 = descriptor.OriginalSHA256
	receipt, err := store.Receive(ctx, source, bytes.NewReader(original), 4)
	if err != nil {
		return receipt, err
	}
	if receipt == nil || receipt.State != "sealed" || receipt.Encoding != "encrypted-chunks-v1" || receipt.PlainSHA256 != descriptor.OriginalSHA256 {
		return receipt, errors.New("team_protected_execution_pending")
	}
	return receipt, nil
}
