package service

import (
	"bufio"
	"context"
	"errors"
	"io"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func teamGitDiscoveryIdentity(name, mode, oid string, excludes []string) string {
	if mode == "000000" || teamGitInventoryExcluded(name, excludes) || !teamGitIsDocument(name, excludes) {
		return ""
	}
	reason := ""
	if !teamGitPath(name) {
		oid = ""
		reason = "git_document_path_unsupported"
	} else if reason = teamGitDocumentProtection(name); reason != "" {
		if reason == "git_document_credentials_protected" {
			oid = ""
		}
	} else if mode != "100644" && mode != "100755" {
		reason = "git_document_non_regular"
	}
	b, _ := common.Marshal(struct{ Path, Mode, BlobOID, Reason string }{name, mode, oid, reason})
	return string(b)
}
func teamGitInventoryObservationProof(row *model.TeamProjectGitInventory, observed string) string {
	b, _ := common.Marshal([]any{"team-git-discovery-equivalent/v1", row.ID, row.Commit, observed, row.RepositoryScope, row.Policy, row.TreeDigest})
	return teamGitSHA(b)
}
func (s *TeamProjectBlobStore) reuseGitInventory(ctx context.Context, g *teamGitSession, owner, project, scope, observed string, excludes []string) (*model.TeamProjectGitInventory, error) {
	var prior model.TeamProjectGitInventory
	e := s.db.WithContext(ctx).Where("owner_key = ? AND project_id = ? AND repository_scope = ? AND policy = ? AND complete = ?", owner, project, scope, TeamProjectGitInventoryPolicy, true).Order("created_at DESC,id DESC").First(&prior).Error
	if errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if e != nil {
		return nil, e
	}
	if prior.ObservedCommit == observed && prior.ObservedProofSHA256 == teamGitInventoryObservationProof(&prior, observed) {
		return &prior, nil
	}
	if _, _, e = g.run(nil, 256, "cat-file", "-e", prior.Commit+"^{commit}"); e != nil {
		if _, e = g.fetch(prior.Commit); e != nil {
			return nil, e
		}
	}
	changed, e := g.discoveryChanged(prior.Commit, observed, excludes)
	if e != nil {
		return nil, e
	}
	if changed {
		return nil, nil
	}
	proof := teamGitInventoryObservationProof(&prior, observed)
	u := s.db.WithContext(ctx).Model(&model.TeamProjectGitInventory{}).Where("id = ? AND revision = ? AND complete = ?", prior.ID, prior.Revision, true).Updates(map[string]any{"observed_commit": observed, "observed_proof_sha256": proof, "revision": prior.Revision + 1})
	if u.Error != nil {
		return nil, u.Error
	}
	if u.RowsAffected != 1 {
		return nil, errors.New("team_git_inventory_observation_conflict")
	}
	prior.ObservedCommit = observed
	prior.ObservedProofSHA256 = proof
	prior.Revision++
	return &prior, nil
}
func (g *teamGitSession) discoveryChanged(before, after string, excludes []string) (bool, error) {
	if !teamGitOID(before) || !teamGitOID(after) {
		return false, errors.New("team_git_discovery_diff_commit_invalid")
	}
	changed := false
	// Constructed literal exclusions are trusted registry paths. Disabling
	// global literal mode here permits only these explicit, literal pathspecs;
	// no request supplies a Git option or a shell expression.
	args := []string{"--no-literal-pathspecs", "diff-tree", "-r", "--raw", "-z", "--no-abbrev", "--no-renames", "--no-ext-diff", "--no-textconv", "--no-commit-id", before, after, "--", "."}
	for _, prefix := range excludes {
		if !teamGitPath(prefix) {
			return false, errors.New("team_git_discovery_diff_scope_invalid")
		}
		args = append(args, ":(exclude,icase,literal)"+prefix)
	}
	e := g.consumeComplete(func(input io.Reader) error {
		reader := bufio.NewReaderSize(input, 16<<10)
		var total int64
		for {
			header, err := reader.ReadSlice(0)
			total += int64(len(header))
			if errors.Is(err, io.EOF) && len(header) == 0 {
				return nil
			}
			if err != nil {
				return errors.New("team_git_discovery_diff_incomplete")
			}
			if total > 16<<20 {
				return errors.New("team_git_discovery_diff_capacity")
			}
			meta := strings.Fields(strings.TrimSuffix(string(header), "\x00"))
			if len(meta) != 5 || len(meta[0]) != 7 || meta[0][0] != ':' || len(meta[1]) != 6 || !teamGitOID(meta[2]) || !teamGitOID(meta[3]) || len(meta[4]) != 1 || !strings.Contains("ACDMTUXB", meta[4]) {
				return errors.New("team_git_discovery_diff_invalid")
			}
			name, err := reader.ReadSlice(0)
			total += int64(len(name))
			if err != nil || len(name) < 2 {
				return errors.New("team_git_discovery_diff_incomplete")
			}
			if total > 16<<20 {
				return errors.New("team_git_discovery_diff_capacity")
			}
			relative := string(name[:len(name)-1])
			if teamGitDiscoveryIdentity(relative, meta[0][1:], meta[2], excludes) != teamGitDiscoveryIdentity(relative, meta[1], meta[3], excludes) {
				changed = true
			}
		}
	}, args...)
	return changed, e
}
