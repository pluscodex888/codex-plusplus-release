package service

import (
	"context"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamLoopGitFeedLimit = 256 << 10

type TeamLoopGitFeed struct {
	SchemaVersion string                   `json:"schema_version"`
	ProjectID     string                   `json:"project_id"`
	WorkflowKey   string                   `json:"workflow_key"`
	Input         TeamLoopObservationInput `json:"input"`
}

type TeamLoopGitFeedFile struct {
	Commit, BlobOID, ObjectFormat string
	Body                          []byte
}

type TeamLoopGitFeedResult struct {
	State           string `json:"state"`
	SourceGitCommit string `json:"source_git_commit,omitempty"`
	ContentSHA256   string `json:"content_sha256,omitempty"`
	WorkflowID      string `json:"workflow_id,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Reused          bool   `json:"reused"`
}

func teamLoopGitFeedPath(projectID string) string {
	return "docs/team-observations/" + projectID + "/pending.json"
}

// Read exactly one owned feed. No recursive document enumeration or latest-HEAD
// acceptance dependency. The transport retains its registered remote safeguards.
func ReadTeamLoopGitFeed(ctx context.Context, repo TeamProjectGitRepository, projectID string) (*TeamLoopGitFeedFile, error) {
	if !validTeamIdentifier(projectID) || !validTeamDocumentPath(teamLoopGitFeedPath(projectID)) {
		return nil, errors.New("team_loop_git_project_invalid")
	}
	g, closeGit, err := teamGitOpen(ctx, repo)
	if err != nil {
		return nil, err
	}
	defer closeGit()
	return readTeamLoopGitFeedSession(g, projectID)
}

func readTeamLoopGitFeedSession(g *teamGitSession, projectID string) (*TeamLoopGitFeedFile, error) {
	// Opening already resolved the authorized branch under the cache lock.
	// Freeze that exact input instead of making a second network lookup.
	if g.openedRemoteTip == "" {
		return nil, nil
	}
	commit, err := g.fetch(g.openedRemoteTip)
	if err != nil || commit == "" {
		return nil, err
	}
	name := teamLoopGitFeedPath(projectID)
	raw, _, err := g.run(nil, 16<<10, "ls-tree", "-z", "--full-tree", commit, "--", name)
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	records := strings.Split(string(raw), "\x00")
	if len(records) != 2 || records[1] != "" {
		return nil, errors.New("team_loop_git_file_invalid")
	}
	header, actual, ok := strings.Cut(records[0], "\t")
	fields := strings.Fields(header)
	if !ok || actual != name || len(fields) != 3 || fields[0] != "100644" || fields[1] != "blob" || !teamGitOID(fields[2]) {
		return nil, errors.New("team_loop_git_file_invalid")
	}
	size, err := g.objectSize(fields[2])
	if err != nil {
		return nil, err
	}
	if size <= 0 || size > teamLoopGitFeedLimit {
		return nil, errors.New("team_loop_git_file_limit")
	}
	body, _, err := g.run(nil, teamLoopGitFeedLimit, "cat-file", "blob", fields[2])
	if err != nil {
		return nil, err
	}
	if int64(len(body)) != size || teamGitBlobOID(body, g.format) != fields[2] {
		return nil, errors.New("team_loop_git_file_integrity")
	}
	return &TeamLoopGitFeedFile{Commit: commit, BlobOID: fields[2], ObjectFormat: g.format, Body: body}, nil
}

// ImportLoopObservationFeed is independent of the full document inventory.
// It projects owned facts only. It does not authorize a model/tool or start a run.
func (s TeamProjectDocumentImportService) ImportLoopObservationFeed(ctx context.Context, userID int, projectID string) (*TeamLoopGitFeedResult, error) {
	if s.DB == nil || !validTeamIdentifier(projectID) || !validTeamDocumentPath(teamLoopGitFeedPath(projectID)) {
		return nil, model.ErrTeamNotFound
	}
	var project model.TeamProject
	if err := s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", projectID, userID).First(&project).Error; err != nil {
		return nil, model.ErrTeamNotFound
	}
	if !project.AIEnabled || project.AssistantResidentEnabled != nil && !*project.AssistantResidentEnabled {
		return &TeamLoopGitFeedResult{State: "paused"}, nil
	}
	var binding model.TeamProjectRepositoryBinding
	if err := s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", project.RepositoryBindingID, project.OwnerKey, project.ID).First(&binding).Error; err != nil {
		return nil, err
	}
	p, b, err := teamProjectImportBinding(s.DB.WithContext(ctx), userID, projectID, binding.Revision)
	if err != nil {
		return nil, err
	}
	entry, allowed := s.Registry.ForUser(userID, b.RepositoryID)
	if !allowed || entry.Remote != b.NormalizedRemote || entry.Branch != b.Branch || entry.EvidencePrefix != b.EvidencePrefix {
		return nil, errors.New("team_loop_git_registry_changed")
	}
	repo := TeamProjectGitRepository{RepositoryID: entry.ID, Remote: entry.Remote, Branch: entry.Branch, CacheRoot: entry.CacheRoot, GitExecutable: entry.GitExecutable, CredentialHelper: entry.CredentialHelper, ExcludePrefix: entry.EvidencePrefix}
	reader := s.ReadLoopFeed
	if reader == nil {
		reader = ReadTeamLoopGitFeed
	}
	file, err := reader(ctx, repo, p.ID)
	if err != nil {
		return nil, err
	}
	if file == nil {
		return &TeamLoopGitFeedResult{State: "not_configured"}, nil
	}
	if !teamGitOID(file.Commit) || (file.ObjectFormat != "sha1" && file.ObjectFormat != "sha256") || len(file.Body) == 0 || len(file.Body) > teamLoopGitFeedLimit || teamGitBlobOID(file.Body, file.ObjectFormat) != file.BlobOID {
		return nil, errors.New("team_loop_git_file_integrity")
	}
	digest := TeamBytesDigest(file.Body)
	key := teamScopeKey("loop-git-feed/v1", b.ID, b.Revision, digest)
	result := &TeamLoopGitFeedResult{State: "accepted", SourceGitCommit: file.Commit, ContentSHA256: digest}
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var guard model.TeamProject
		if e := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND user_id = ?", p.ID, userID).First(&guard).Error; e != nil {
			return e
		}
		locked, current, e := teamProjectImportBinding(tx, userID, p.ID, b.Revision)
		if e != nil {
			return e
		}
		if current.ID != b.ID || current.NormalizedRemote != b.NormalizedRemote || current.Branch != b.Branch {
			return errors.New("team_loop_git_binding_changed")
		}
		if !locked.AIEnabled || locked.AssistantResidentEnabled != nil && !*locked.AssistantResidentEnabled {
			result.State = "paused"
			return nil
		}
		var prior model.TeamProjectDocumentVersion
		e = tx.Where("owner_key = ? AND project_id = ? AND source_kind = ? AND source_id = ?", p.OwnerKey, p.ID, "loop_git_feed_receipt", key).First(&prior).Error
		if e == nil {
			raw, e := TeamProjectDocumentBytes(prior)
			if e != nil {
				return e
			}
			if e = common.DecodeJsonStrict(raw, result); e != nil {
				return e
			}
			if result.ContentSHA256 != digest {
				return errors.New("team_loop_git_receipt_mismatch")
			}
			result.Reused = true
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var feed TeamLoopGitFeed
		if common.ValidateJSONNoDuplicateObjectKeys(file.Body) != nil || common.DecodeJsonStrict(file.Body, &feed) != nil || feed.SchemaVersion != "team.loop.git-feed.v1" || feed.ProjectID != p.ID {
			result.State, result.Reason = "rejected", "team_loop_git_payload_invalid"
		} else {
			result.WorkflowID, e = (TeamLoopObservationService{DB: tx}).Record(ctx, userID, p.ID, feed.WorkflowKey, feed.Input, s.now())
			if e != nil {
				var protocol *dto.TeamProtocolError
				if !errors.As(e, &protocol) || (protocol.HTTPStatus != 400 && protocol.HTTPStatus != 409) {
					return e
				}
				result.State, result.Reason = "rejected", protocol.Code
			}
		}
		if _, e = s.storeGitDocument(tx, locked, current, teamLoopGitFeedPath(p.ID), "workflow_observations", "git_document_blob", file.BlobOID, file.BlobOID, file.Commit, file.Body, true); e != nil {
			return e
		}
		raw, e := common.Marshal(result)
		if e != nil {
			return e
		}
		_, e = s.storeGitDocument(tx, locked, current, "docs/team-observation-receipts/"+key+".json", "workflow_observation_receipt", "loop_git_feed_receipt", key, digest, file.Commit, raw, false)
		return e
	})
	return result, err
}
