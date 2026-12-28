package service

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamGitInventoryFrame struct {
	Tree, Path string
	Offset     int64
}
type teamGitInventoryState struct {
	Frames   []teamGitInventoryFrame
	Excludes []string
}

func teamGitInventoryScope(repo TeamProjectGitRepository) (string, []string, error) {
	excludes := append([]string{}, repo.ExcludePrefixes...)
	if repo.ExcludePrefix != "" {
		excludes = append(excludes, repo.ExcludePrefix)
	}
	if len(excludes) == 0 || len(excludes) > 101 {
		return "", nil, errors.New("team_git_document_archive_exclusion_required")
	}
	unique := map[string]bool{}
	normalized := []string{}
	for _, p := range excludes {
		if !teamGitPath(p) {
			return "", nil, errors.New("team_git_document_archive_exclusion_required")
		}
		p = strings.ToLower(p)
		if !unique[p] {
			unique[p] = true
			normalized = append(normalized, p)
		}
	}
	sort.Strings(normalized)
	b, _ := common.Marshal(struct {
		RepositoryID, Remote, Branch, Policy string
		Excludes                             []string
	}{repo.RepositoryID, repo.Remote, repo.Branch, TeamProjectGitInventoryPolicy, normalized})
	return teamGitSHA(b), normalized, nil
}
func teamInventoryRef(row *model.TeamProjectGitInventory) *TeamProjectGitInventoryRef {
	observed := row.ObservedCommit
	if observed == "" {
		observed = row.Commit
	}
	return &TeamProjectGitInventoryRef{Ref: row.ID, Commit: row.Commit, ObservedCommit: observed, ObjectFormat: row.ObjectFormat, Policy: row.Policy, TreeDigest: row.TreeDigest, RecordCount: row.RecordCount, PageCount: row.PageCount, DiscoveryComplete: row.Complete}
}
func (s *TeamProjectBlobStore) BeginGitInventory(ctx context.Context, repo TeamProjectGitRepository, owner, project, commit string) (*TeamProjectGitInventoryRef, error) {
	if owner == "" || project == "" || (commit != "" && !teamGitOID(commit)) {
		return nil, errors.New("team_git_inventory_scope_invalid")
	}
	scope, excludes, e := teamGitInventoryScope(repo)
	if e != nil {
		return nil, e
	}
	g, closeGit, e := teamGitOpen(ctx, repo)
	if e != nil {
		return nil, e
	}
	defer closeGit()
	exact, e := g.fetch(commit)
	if e != nil {
		return nil, e
	}
	tree, _, e := g.run(nil, 256, "rev-parse", "--verify", exact+"^{tree}")
	if e != nil {
		return nil, e
	}
	oid := strings.TrimSpace(string(tree))
	if !teamGitOID(oid) {
		return nil, errors.New("team_git_inventory_root_invalid")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return nil, e
	}
	defer unlock()
	key := teamGitSHA([]byte(owner + "\x00" + project + "\x00" + scope + "\x00" + exact))
	var row model.TeamProjectGitInventory
	e = s.db.WithContext(ctx).Where("scope_key = ?", key).First(&row).Error
	if e == nil {
		return teamInventoryRef(&row), nil
	}
	if !errors.Is(e, gorm.ErrRecordNotFound) {
		return nil, e
	}
	// An explicit commit request keeps that exact source. Branch observation
	// may reuse a prior complete inventory only after a real, complete Git diff.
	if commit == "" {
		prior, reuseErr := s.reuseGitInventory(ctx, g, owner, project, scope, exact, excludes)
		if reuseErr != nil {
			return nil, reuseErr
		}
		if prior != nil {
			return teamInventoryRef(prior), nil
		}
	}
	id, e := teamBlobID()
	if e != nil {
		return nil, e
	}
	state, _ := common.Marshal(teamGitInventoryState{Frames: []teamGitInventoryFrame{{Tree: oid}}, Excludes: excludes})
	now := time.Now().Unix()
	row = model.TeamProjectGitInventory{ID: id, ScopeKey: key, OwnerKey: owner, ProjectID: project, Commit: exact, ObservedCommit: exact, ObjectFormat: g.format, Policy: TeamProjectGitInventoryPolicy, RepositoryScope: scope, StateJSON: model.TeamDocument(state), TreeDigest: teamGitSHA([]byte(TeamProjectGitInventoryPolicy)), Revision: 1, CreatedAt: now, UpdatedAt: now}
	if e = s.db.WithContext(ctx).Create(&row).Error; e != nil {
		return nil, e
	}
	return teamInventoryRef(&row), nil
}
func (s *TeamProjectBlobStore) inventory(ctx context.Context, owner, project, ref string) (*model.TeamProjectGitInventory, error) {
	return readTeamProjectGitInventory(ctx, s.db, owner, project, ref)
}

func readTeamProjectGitInventory(ctx context.Context, db *gorm.DB, owner, project, ref string) (*model.TeamProjectGitInventory, error) {
	if db == nil {
		return nil, errors.New("team_git_inventory_database_required")
	}
	if !teamBlobValidID(ref) {
		return nil, errors.New("team_git_inventory_reference_invalid")
	}
	var row model.TeamProjectGitInventory
	e := db.WithContext(ctx).Where("id = ? AND owner_key = ? AND project_id = ?", ref, owner, project).First(&row).Error
	if e != nil {
		return nil, e
	}
	if row.Policy != TeamProjectGitInventoryPolicy {
		return nil, errors.New("team_git_inventory_policy_mismatch")
	}
	return &row, nil
}

// Each immutable tree object is spooled at most once. Pages seek its binary
// byte offset, so resuming a huge flat directory does not replay its prefix.
// Only a process interrupted while first receiving this *one tree* may reread
// that tree's cached prefix; all completed parent/child tree spools are reused.
func (s *TeamProjectBlobStore) treeSpool(ctx context.Context, g *teamGitSession, inv *model.TeamProjectGitInventory, oid string) (string, error) {
	if !teamGitOID(oid) {
		return "", errors.New("team_git_tree_oid_invalid")
	}
	dir := filepath.Join(s.config.Root, "inventory", inv.ID, "trees")
	if e := teamGitDirectory(dir, true); e != nil {
		return "", e
	}
	filename := oid + ".tree"
	full := filepath.Join(dir, filename)
	var row model.TeamProjectGitTreeSpool
	id := inv.ID + "-" + oid
	e := s.db.WithContext(ctx).Where("id = ?", id).First(&row).Error
	if e == nil && row.Complete {
		info, err := os.Lstat(full)
		if err != nil || !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() != row.Bytes {
			return "", errors.New("team_git_inventory_spool_unavailable")
		}
		return full, nil
	}
	if errors.Is(e, gorm.ErrRecordNotFound) {
		size, err := g.objectSize(oid)
		if err != nil {
			return "", err
		}
		if size > 64<<20 {
			return "", errors.New("team_git_directory_spool_capacity")
		}
		if e = s.space(ctx, size); e != nil {
			return "", e
		}
		if e = s.quota(ctx, inv.OwnerKey, inv.ProjectID, size); e != nil {
			return "", e
		}
		row = model.TeamProjectGitTreeSpool{ID: id, InventoryID: inv.ID, TreeOID: oid, Bytes: size, CreatedAt: time.Now().Unix()}
		if e = s.db.WithContext(ctx).Create(&row).Error; e != nil {
			return "", e
		}
	} else if e != nil {
		return "", e
	}
	// A crash can leave the final immutable tree before its DB receipt. Verify
	// that exact object and repair only the missing receipt, never overwrite it.
	if info, err := os.Lstat(full); err == nil {
		if !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() != row.Bytes {
			return "", errors.New("team_git_inventory_final_conflict")
		}
		f, err := os.Open(full)
		if err != nil {
			return "", err
		}
		h := teamBlobHash(inv.ObjectFormat)
		fmt.Fprintf(h, "tree %d\x00", row.Bytes)
		sha := sha256.New()
		n, copyErr := io.CopyBuffer(io.MultiWriter(h, sha), io.LimitReader(f, row.Bytes+1), make([]byte, 64<<10))
		_ = f.Close()
		if copyErr != nil || n != row.Bytes || hex.EncodeToString(h.Sum(nil)) != oid {
			return "", errors.New("team_git_inventory_final_oid_mismatch")
		}
		u := s.db.WithContext(ctx).Model(&model.TeamProjectGitTreeSpool{}).Where("id = ? AND complete = ?", row.ID, false).Updates(map[string]any{"complete": true, "sha256": hex.EncodeToString(sha.Sum(nil))})
		if u.Error != nil {
			return "", u.Error
		}
		return full, nil
	} else if !os.IsNotExist(err) {
		return "", err
	}
	r, e := os.OpenRoot(dir)
	if e != nil {
		return "", e
	}
	defer r.Close()
	pending := filename + ".pending"
	if info, checkErr := r.Lstat(pending); checkErr == nil && (!info.Mode().IsRegular() || teamGitReparse(info)) {
		return "", errors.New("team_git_inventory_partial_unsafe")
	} else if checkErr != nil && !os.IsNotExist(checkErr) {
		return "", checkErr
	}
	f, e := r.OpenFile(pending, os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return "", e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil || !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() > row.Bytes {
		return "", errors.New("team_git_inventory_partial_conflict")
	}
	previous := info.Size()
	gitHash := teamBlobHash(inv.ObjectFormat)
	fmt.Fprintf(gitHash, "tree %d\x00", row.Bytes)
	sha := sha256.New()
	var copied int64
	e = g.consume(func(input io.Reader) error {
		buf := make([]byte, 64<<10)
		old := make([]byte, len(buf))
		for copied < row.Bytes {
			n := int64(len(buf))
			if left := row.Bytes - copied; left < n {
				n = left
			}
			if _, err := io.ReadFull(input, buf[:n]); err != nil {
				return err
			}
			gitHash.Write(buf[:n])
			sha.Write(buf[:n])
			prefix := previous - copied
			if prefix < 0 {
				prefix = 0
			}
			if prefix > n {
				prefix = n
			}
			if prefix > 0 {
				if _, err := io.ReadFull(f, old[:prefix]); err != nil {
					return err
				}
				if !bytesEqual(old[:prefix], buf[:prefix]) {
					return errors.New("team_git_inventory_partial_conflict")
				}
			}
			if prefix < n {
				if _, err := f.Write(buf[prefix:n]); err != nil {
					return err
				}
			}
			copied += n
		}
		var extra [1]byte
		n, err := input.Read(extra[:])
		if n != 0 || !errors.Is(err, io.EOF) {
			return errors.New("team_git_inventory_tree_length_invalid")
		}
		return nil
	}, "cat-file", "tree", oid)
	if e != nil {
		return "", e
	}
	if hex.EncodeToString(gitHash.Sum(nil)) != oid {
		return "", errors.New("team_git_inventory_tree_oid_mismatch")
	}
	if e = f.Sync(); e != nil {
		return "", e
	}
	if e = f.Close(); e != nil {
		return "", e
	}
	if old, e := os.Lstat(full); e == nil {
		if !old.Mode().IsRegular() || teamGitReparse(old) || old.Size() != row.Bytes {
			return "", errors.New("team_git_inventory_final_conflict")
		}
		return "", errors.New("team_git_inventory_unreceipted_final")
	} else if !os.IsNotExist(e) {
		return "", e
	}
	if e = r.Rename(pending, filename); e != nil {
		return "", e
	}
	if df, e := r.Open("."); e == nil {
		_ = df.Sync()
		_ = df.Close()
	}
	u := s.db.WithContext(ctx).Model(&model.TeamProjectGitTreeSpool{}).Where("id = ? AND complete = ?", row.ID, false).Updates(map[string]any{"complete": true, "sha256": hex.EncodeToString(sha.Sum(nil))})
	if u.Error != nil {
		return "", u.Error
	}
	return full, nil
}
func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func teamGitTreeNext(filename string, offset int64, format string) (mode, name, oid string, next int64, err error) {
	f, e := os.Open(filename)
	if e != nil {
		return "", "", "", 0, e
	}
	defer f.Close()
	if _, e = f.Seek(offset, io.SeekStart); e != nil {
		return "", "", "", 0, e
	}
	reader := bufio.NewReaderSize(f, 4096)
	head, e := reader.ReadSlice(0)
	if errors.Is(e, io.EOF) && len(head) == 0 {
		return "", "", "", offset, io.EOF
	}
	if e != nil || len(head) > 2048 {
		return "", "", "", 0, errors.New("team_git_tree_entry_invalid")
	}
	mode, name, ok := strings.Cut(string(head[:len(head)-1]), " ")
	if !ok || name == "" || strings.ContainsAny(name, "/\\") {
		return "", "", "", 0, errors.New("team_git_tree_entry_invalid")
	}
	n := 20
	if format == "sha256" {
		n = 32
	}
	id := make([]byte, n)
	if _, e = io.ReadFull(reader, id); e != nil {
		return "", "", "", 0, e
	}
	return mode, name, hex.EncodeToString(id), offset + int64(len(head)+n), nil
}
func teamGitInventoryExcluded(name string, excludes []string) bool {
	for _, p := range excludes {
		if strings.EqualFold(name, p) || strings.HasPrefix(strings.ToLower(name), strings.ToLower(p)+"/") {
			return true
		}
	}
	return name == ".git" || strings.HasPrefix(name, ".git/")
}
func (s *TeamProjectBlobStore) AdvanceGitInventory(ctx context.Context, repo TeamProjectGitRepository, owner, project, ref string) (*TeamProjectGitInventoryRef, error) {
	row, e := s.inventory(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	scope, _, e := teamGitInventoryScope(repo)
	if e != nil {
		return nil, e
	}
	if scope != row.RepositoryScope {
		return nil, errors.New("team_git_inventory_repository_changed")
	}
	if row.Complete {
		return teamInventoryRef(row), nil
	}
	g, closeGit, e := teamGitOpen(ctx, repo)
	if e != nil {
		return nil, e
	}
	defer closeGit()
	if _, e = g.fetch(row.Commit); e != nil {
		return nil, e
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return nil, e
	}
	defer unlock()
	row, e = s.inventory(ctx, owner, project, ref)
	if e != nil {
		return nil, e
	}
	if row.Complete {
		return teamInventoryRef(row), nil
	}
	var state teamGitInventoryState
	if common.Unmarshal([]byte(row.StateJSON), &state) != nil || len(state.Frames) > 256 {
		return nil, errors.New("team_git_inventory_checkpoint_invalid")
	}
	page := TeamProjectGitInventoryPageData{Schema: "team-project-git-inventory-page/v1", Policy: row.Policy, InventoryRef: row.ID, Commit: row.Commit, ParentDigest: row.TreeDigest, Ordinal: row.PageCount, Start: row.RecordCount, Entries: []TeamProjectGitDocumentEntry{}}
	digest := row.TreeDigest
	steps := 0
	// Discovery is a resumable slice, not an all-or-nothing 256-document job.
	// Leave time for its durable page and the caller's collection checkpoint.
	workDeadline := time.Now().Add(4 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Add(-2*time.Second).Before(workDeadline) {
		workDeadline = deadline.Add(-2 * time.Second)
	}
	workCtx, cancelWork := context.WithDeadline(ctx, workDeadline)
	defer cancelWork()
	transportCtx := g.ctx
	g.ctx = workCtx
	defer func() { g.ctx = transportCtx }()
	for len(state.Frames) > 0 && len(page.Entries) < 256 && steps < 4096 {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		if e = workCtx.Err(); e != nil {
			if steps > 0 {
				break
			}
			return nil, e
		}
		i := len(state.Frames) - 1
		frame := state.Frames[i]
		filename, e := s.treeSpool(workCtx, g, row, frame.Tree)
		if e != nil {
			// This frame's offset has not advanced. A soft deadline may save
			// earlier steps; cancellation and integrity errors must still fail.
			if errors.Is(e, context.DeadlineExceeded) && workCtx.Err() != nil && ctx.Err() == nil && steps > 0 {
				break
			}
			return nil, e
		}
		mode, name, oid, next, e := teamGitTreeNext(filename, frame.Offset, row.ObjectFormat)
		if errors.Is(e, io.EOF) {
			steps++
			state.Frames = state.Frames[:i]
			continue
		}
		if e != nil {
			return nil, e
		}
		steps++
		state.Frames[i].Offset = next
		full := path.Join(frame.Path, name)
		if teamGitInventoryExcluded(full, state.Excludes) {
			continue
		}
		if mode == "40000" {
			if len(state.Frames) >= 256 {
				return nil, errors.New("team_git_inventory_depth_capacity")
			}
			state.Frames = append(state.Frames, teamGitInventoryFrame{Tree: oid, Path: full})
			continue
		}
		if !teamGitIsDocument(full, state.Excludes) {
			continue
		}
		entry := TeamProjectGitDocumentEntry{Path: full, BlobOID: oid, Bytes: -1}
		if !teamGitPath(full) {
			entry.BlobOID = ""
			entry.UnavailableReason = "git_document_path_unsupported"
		} else if reason := teamGitDocumentProtection(full); reason != "" {
			entry.UnavailableReason = reason
			if reason == "git_document_credentials_protected" {
				entry.BlobOID = ""
			}
		} else if mode != "100644" && mode != "100755" {
			entry.UnavailableReason = "git_document_non_regular"
		}
		canonical, _ := common.Marshal(struct{ Path, Mode, BlobOID, Reason string }{entry.Path, mode, entry.BlobOID, entry.UnavailableReason})
		digest = teamGitSHA(append([]byte(digest+"\x00"), canonical...))
		page.Entries = append(page.Entries, entry)
	}
	complete := len(state.Frames) == 0
	page.Count = int64(len(page.Entries))
	page.TreeDigest = digest
	page.DiscoveryComplete = complete
	if !complete {
		page.NextCursor = strconv.FormatInt(row.PageCount+1, 10)
	}
	pageBytes, _ := common.Marshal(page)
	page.PageDigest = teamGitSHA(pageBytes)
	pageBytes, _ = common.Marshal(page)
	if len(pageBytes) > 1<<20 {
		return nil, errors.New("team_git_inventory_page_capacity")
	}
	stateBytes, _ := common.Marshal(state)
	e = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		p := model.TeamProjectGitInventoryPage{ID: fmt.Sprintf("%s-%08d", row.ID, row.PageCount), InventoryID: row.ID, Ordinal: row.PageCount, PageJSON: model.TeamDocument(pageBytes), SHA256: teamGitSHA(pageBytes), CreatedAt: time.Now().Unix()}
		if e := tx.Create(&p).Error; e != nil {
			return e
		}
		u := tx.Model(&model.TeamProjectGitInventory{}).Where("id = ? AND revision = ?", row.ID, row.Revision).Updates(map[string]any{"state_json": model.TeamDocument(stateBytes), "tree_digest": digest, "record_count": row.RecordCount + page.Count, "page_count": row.PageCount + 1, "complete": complete, "revision": row.Revision + 1, "updated_at": time.Now().Unix()})
		if u.Error != nil {
			return u.Error
		}
		if u.RowsAffected != 1 {
			return errors.New("team_git_inventory_cas_conflict")
		}
		return nil
	})
	if e != nil {
		return nil, e
	}
	row.TreeDigest = digest
	row.RecordCount += page.Count
	row.PageCount++
	row.Complete = complete
	return teamInventoryRef(row), nil
}
func (s *TeamProjectBlobStore) ReadGitInventoryPage(ctx context.Context, owner, project, ref, cursor string) (*TeamProjectGitInventoryPageData, error) {
	return readTeamProjectGitInventoryPage(ctx, s.db, owner, project, ref, cursor)
}

// Read only the already-persisted page on the caller's exact database handle.
// This function never constructs an object store, loads keys, acquires a file
// lock, or touches the Git cache/filesystem. It is safe inside the F1 snapshot
// transaction and retains all existing scope, cursor and byte-digest checks.
func readTeamProjectGitInventoryPage(ctx context.Context, db *gorm.DB, owner, project, ref, cursor string) (*TeamProjectGitInventoryPageData, error) {
	row, e := readTeamProjectGitInventory(ctx, db, owner, project, ref)
	if e != nil {
		return nil, e
	}
	ordinal := int64(0)
	if cursor != "" {
		ordinal, e = strconv.ParseInt(cursor, 10, 64)
		if e != nil || ordinal < 0 || strconv.FormatInt(ordinal, 10) != cursor {
			return nil, errors.New("team_git_inventory_cursor_invalid")
		}
	}
	if ordinal >= row.PageCount {
		if !row.Complete {
			return nil, errors.New("team_git_inventory_page_pending")
		}
		return nil, io.EOF
	}
	var p model.TeamProjectGitInventoryPage
	if e = db.WithContext(ctx).Where("inventory_id = ? AND ordinal = ?", ref, ordinal).First(&p).Error; e != nil {
		return nil, e
	}
	if teamGitSHA([]byte(p.PageJSON)) != p.SHA256 {
		return nil, errors.New("team_git_inventory_page_corrupt")
	}
	var page TeamProjectGitInventoryPageData
	if common.Unmarshal([]byte(p.PageJSON), &page) != nil || page.InventoryRef != ref || page.Ordinal != ordinal || page.Commit != row.Commit || page.Count != int64(len(page.Entries)) {
		return nil, errors.New("team_git_inventory_page_identity_invalid")
	}
	digest := page.PageDigest
	page.PageDigest = ""
	b, _ := common.Marshal(page)
	if teamGitSHA(b) != digest {
		return nil, errors.New("team_git_inventory_page_digest_invalid")
	}
	page.PageDigest = digest
	return &page, nil
}
