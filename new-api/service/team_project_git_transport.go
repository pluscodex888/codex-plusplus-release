package service

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Values come from the server repository registry, never a request's URL/path.
type TeamProjectGitRepository struct {
	RepositoryID, Remote, Branch, CacheRoot, GitExecutable string
	CredentialHelper                                       string
	ExcludePrefix                                          string
	ExcludePrefixes                                        []string
	AllowLocalRemote                                       bool // Isolated tests only; production defaults to false.
}

type TeamProjectGitFile struct {
	Path, SHA256 string
	Content      []byte
}
type TeamProjectGitArchiveInput struct {
	DataVersion string
	Files       []TeamProjectGitFile
}
type TeamProjectGitReceipt struct {
	Commit, ObjectFormat, RemoteRef, RemoteCommit string
	Files                                         map[string]string
	VerifiedAt                                    int64
	Reused                                        bool
}
type TeamProjectGitDocumentEntry struct {
	Path, BlobOID     string
	Bytes             int64
	Content           []byte
	UnavailableReason string
}
type TeamProjectGitDocumentPage struct {
	Commit, ObjectFormat, TreeDigest, NextCursor string
	Entries                                      []TeamProjectGitDocumentEntry
}

const (
	teamGitFileLimit    = 8 << 20
	teamGitArchiveLimit = 64 << 20
	teamGitTreeLimit    = 16 << 20
	teamGitCacheLimit   = 256 << 20
)

type teamGitSession struct {
	repository                              TeamProjectGitRepository
	directory, hooks, format, configuration string
	ctx                                     context.Context
	openedRemoteTip                         string
}
type teamGitEntry struct {
	mode, kind, oid, name string
	size                  int64
}
type teamGitOutput struct {
	bytes.Buffer
	limit    int
	exceeded bool
}

func (b *teamGitOutput) Write(p []byte) (int, error) {
	if len(p) > b.limit-b.Len() {
		b.exceeded = true
		return 0, errors.New("team_git_output_limit")
	}
	return b.Buffer.Write(p)
}

func teamGitSHA(body []byte) string { sum := sha256.Sum256(body); return hex.EncodeToString(sum[:]) }
func teamGitBlobOID(body []byte, format string) string {
	header := []byte(fmt.Sprintf("blob %d\x00", len(body)))
	if format == "sha256" {
		h := sha256.New()
		h.Write(header)
		h.Write(body)
		return hex.EncodeToString(h.Sum(nil))
	}
	h := sha1.New()
	h.Write(header)
	h.Write(body)
	return hex.EncodeToString(h.Sum(nil))
}
func teamGitOID(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil && s == strings.ToLower(s)
}

func teamGitPath(s string) bool {
	if s == "" || len(s) > 1024 || !utf8.ValidString(s) || path.IsAbs(s) || path.Clean(s) != s || strings.ContainsAny(s, "\\\x00\r\n\t<>:\"|?*") {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, part := range strings.Split(s, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
	}
	return true
}

func teamGitReparse(info os.FileInfo) bool {
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true
	}
	// FileAttributes exists on Windows' FileInfo.Sys; reflection keeps this
	// check portable without following a junction before opening a directory.
	v := reflect.ValueOf(info.Sys())
	if v.IsValid() && v.Kind() == reflect.Pointer && !v.IsNil() {
		v = v.Elem()
	}
	if v.IsValid() && v.Kind() == reflect.Struct {
		a := v.FieldByName("FileAttributes")
		if a.IsValid() && a.CanUint() && a.Uint()&0x400 != 0 {
			return true
		}
	}
	return false
}

func teamGitDirectory(full string, create bool) error {
	if !filepath.IsAbs(full) || strings.HasPrefix(full, `\\`) {
		return errors.New("team_git_cache_path_invalid")
	}
	full = filepath.Clean(full)
	volume := filepath.VolumeName(full)
	current := volume + string(filepath.Separator)
	rel := strings.TrimPrefix(full, current)
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		current = filepath.Join(current, part)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) && create {
			err = os.Mkdir(current, 0700)
			if err != nil && !os.IsExist(err) {
				return errors.New("team_git_cache_create_failed")
			}
			info, err = os.Lstat(current)
		}
		if err != nil || !info.IsDir() || teamGitReparse(info) {
			return errors.New("team_git_cache_reparse_or_unavailable")
		}
	}
	return nil
}

func teamGitValidateRepository(repo TeamProjectGitRepository) error {
	if repo.RepositoryID == "" || len(repo.RepositoryID) > 256 || repo.CacheRoot == "" || filepath.Dir(filepath.Clean(repo.CacheRoot)) == filepath.Clean(repo.CacheRoot) || !filepath.IsAbs(repo.GitExecutable) {
		return errors.New("team_git_registry_invalid")
	}
	if repo.Branch == "" || len(repo.Branch) > 256 || strings.HasPrefix(repo.Branch, "-") || strings.ContainsAny(repo.Branch, "\x00\r\n") {
		return errors.New("team_git_branch_invalid")
	}
	if strings.ContainsAny(repo.Remote, "\x00\r\n\t") || strings.HasPrefix(repo.Remote, "-") {
		return errors.New("team_git_remote_invalid")
	}
	if repo.AllowLocalRemote && filepath.IsAbs(repo.Remote) {
		return teamGitDirectory(repo.Remote, false)
	}
	if strings.Contains(repo.Remote, "://") {
		u, err := url.Parse(repo.Remote)
		if err != nil || (u.Scheme != "https" && u.Scheme != "ssh") || u.Hostname() == "" || strings.HasPrefix(u.Hostname(), "-") || u.RawQuery != "" || u.Fragment != "" || u.Path == "" {
			return errors.New("team_git_remote_invalid")
		}
		if u.User != nil {
			_, hasPassword := u.User.Password()
			if u.Scheme != "ssh" || hasPassword || !teamGitSSHUser(u.User.Username()) {
				return errors.New("team_git_remote_credentials_forbidden")
			}
		}
		if u.Scheme == "https" && repo.CredentialHelper == "" {
			return errors.New("team_git_https_credentials_unconfigured")
		}
		return nil
	}
	at := strings.IndexByte(repo.Remote, '@')
	colon := strings.IndexByte(repo.Remote, ':')
	if at <= 0 || colon <= at+1 || colon == len(repo.Remote)-1 || !teamGitSSHUser(repo.Remote[:at]) || strings.ContainsAny(repo.Remote[at+1:colon], " /\\") || strings.HasPrefix(repo.Remote[at+1:], "-") {
		return errors.New("team_git_remote_invalid")
	}
	return nil
}

func teamGitSSHUser(s string) bool {
	if s == "" || strings.HasPrefix(s, "-") {
		return false
	}
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '.') {
			return false
		}
	}
	return true
}

func (s *teamGitSession) args(command ...string) []string {
	args := []string{"--no-optional-locks", "--literal-pathspecs", "-c", "core.hooksPath=" + s.hooks, "-c", "core.attributesFile=" + os.DevNull, "-c", "core.autocrlf=false", "-c", "core.fsmonitor=false", "-c", "credential.helper=", "-c", "protocol.allow=never", "-c", "protocol.https.allow=always", "-c", "protocol.ssh.allow=always", "-c", "http.followRedirects=false", "-c", "submodule.recurse=false", "-c", "fetch.recurseSubmodules=false", "-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "transfer.fsckObjects=true", "-c", "fetch.fsckObjects=true", "-c", "pack.threads=1"}
	if s.repository.AllowLocalRemote {
		args = append(args, "-c", "protocol.file.allow=always")
	}
	if s.repository.CredentialHelper != "" {
		helper := strings.ReplaceAll(filepath.ToSlash(s.repository.CredentialHelper), " ", `\ `)
		args = append(args, "-c", "credential.helper="+helper, "-c", "credential.useHttpPath=true")
	}
	if s.directory != "" {
		args = append(args, "--git-dir="+s.directory)
	}
	return append(args, command...)
}

func (s *teamGitSession) run(input []byte, outputLimit int, command ...string) ([]byte, int, error) {
	if err := s.ctx.Err(); err != nil {
		return nil, -1, err
	}
	if err := teamGitDirectory(s.repository.CacheRoot, false); err != nil {
		return nil, -1, err
	}
	if s.directory != "" {
		if err := teamGitCacheSafe(s.directory); err != nil {
			return nil, -1, err
		}
	}
	if s.directory != "" {
		body, err := os.ReadFile(filepath.Join(s.directory, "config"))
		if err != nil || string(body) != s.configuration {
			return nil, -1, errors.New("team_git_cache_config_changed")
		}
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.repository.GitExecutable, s.args(command...)...)
	cmd.Dir = s.repository.CacheRoot
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = time.Second
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		upper := strings.ToUpper(key)
		if strings.HasPrefix(upper, "GIT_") || upper == "SSH_ASKPASS" || upper == "SSH_ASKPASS_REQUIRE" {
			continue
		}
		cmd.Env = append(cmd.Env, entry)
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_PROTOCOL=version=2", "GIT_SSH_VARIANT=ssh", "GIT_CEILING_DIRECTORIES="+s.repository.CacheRoot)
	teamGitConfigureProcess(cmd)
	stdout := &teamGitOutput{limit: outputLimit}
	stderr := &teamGitOutput{limit: 1 << 20}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		return nil, -1, errors.New("team_git_start_failed")
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	var guardErr error
	for {
		select {
		case err := <-done:
			if guardErr != nil {
				return nil, -1, guardErr
			}
			if s.ctx.Err() != nil {
				return nil, -1, s.ctx.Err()
			}
			if stdout.exceeded || stderr.exceeded {
				return nil, -1, errors.New("team_git_output_limit")
			}
			if err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					return stdout.Bytes(), exit.ExitCode(), fmt.Errorf("team_git_command_failed: op=%s exit=%d stderr_sha256=%s", command[0], exit.ExitCode(), teamGitSHA(stderr.Bytes()))
				}
				return nil, -1, errors.New("team_git_command_failed")
			}
			return stdout.Bytes(), 0, nil
		case <-ticker.C:
			if s.directory != "" && guardErr == nil {
				if err := teamGitCacheSafe(s.directory); err != nil {
					guardErr = err
					cancel()
				}
			}
		}
	}
}

func teamGitCacheSafe(root string) error {
	if err := teamGitDirectory(root, false); err != nil {
		return err
	}
	var total int64
	files := 0
	err := filepath.WalkDir(root, func(name string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			if os.IsNotExist(walkErr) {
				return nil
			}
			return walkErr
		}
		info, e := entry.Info()
		if e != nil {
			if os.IsNotExist(e) {
				return nil
			}
			return e
		}
		if teamGitReparse(info) {
			return errors.New("team_git_cache_reparse_forbidden")
		}
		if !info.IsDir() {
			total += info.Size()
			files++
		}
		if total > teamGitCacheLimit || files > 20000 {
			return errors.New("team_git_cache_capacity_exceeded")
		}
		return nil
	})
	if err != nil {
		return errors.New("team_git_cache_unsafe_or_capacity_exceeded")
	}
	return nil
}

func teamGitOpen(parent context.Context, repo TeamProjectGitRepository) (*teamGitSession, func() error, error) {
	if err := parent.Err(); err != nil {
		return nil, nil, err
	}
	if err := teamGitValidateRepository(repo); err != nil {
		return nil, nil, err
	}
	helperDigest, err := teamGitCredentialHelper(repo.CredentialHelper)
	if err != nil {
		return nil, nil, err
	}
	if err := teamGitDirectory(repo.CacheRoot, true); err != nil {
		return nil, nil, err
	}
	if _, err := os.Lstat(filepath.Join(repo.CacheRoot, ".git")); !os.IsNotExist(err) {
		return nil, nil, errors.New("team_git_cache_must_be_independent")
	}
	info, err := os.Lstat(repo.GitExecutable)
	if err != nil || !info.Mode().IsRegular() || teamGitReparse(info) {
		return nil, nil, errors.New("team_git_executable_invalid")
	}
	ctx, cancel := context.WithTimeout(parent, 58*time.Second)
	key := teamGitSHA([]byte("transport/v2\x00" + repo.RepositoryID + "\x00" + repo.Remote + "\x00" + repo.Branch + "\x00" + repo.CredentialHelper + "\x00" + helperDigest))
	root, err := os.OpenRoot(repo.CacheRoot)
	if err != nil {
		cancel()
		return nil, nil, errors.New("team_git_cache_open_failed")
	}
	lockName := key + ".lock"
	if info, e := root.Lstat(lockName); e == nil && teamGitReparse(info) {
		root.Close()
		cancel()
		return nil, nil, errors.New("team_git_lock_reparse_forbidden")
	}
	lock, err := root.OpenFile(lockName, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		root.Close()
		cancel()
		return nil, nil, errors.New("team_git_lock_open_failed")
	}
	unlock, err := teamGitLock(ctx, lock)
	if err != nil {
		lock.Close()
		root.Close()
		cancel()
		return nil, nil, err
	}
	closeSession := func() error {
		unlockErr := unlock()
		lockErr := lock.Close()
		rootErr := root.Close()
		cancel()
		if unlockErr != nil || lockErr != nil || rootErr != nil {
			return errors.New("team_git_lock_close_failed")
		}
		return nil
	}
	fail := func(e error) (*teamGitSession, func() error, error) { _ = closeSession(); return nil, nil, e }
	hooks := key + ".disabled-hooks"
	if err = root.Mkdir(hooks, 0700); err != nil && !os.IsExist(err) {
		return fail(errors.New("team_git_hooks_directory_failed"))
	}
	if err = teamGitDirectory(filepath.Join(repo.CacheRoot, hooks), false); err != nil {
		return fail(err)
	}
	entries, err := os.ReadDir(filepath.Join(repo.CacheRoot, hooks))
	if err != nil || len(entries) != 0 {
		return fail(errors.New("team_git_hooks_directory_not_empty"))
	}
	s := &teamGitSession{repository: repo, hooks: filepath.Join(repo.CacheRoot, hooks), ctx: ctx}
	if _, _, err = s.run(nil, 4096, "check-ref-format", "refs/heads/"+repo.Branch); err != nil {
		return fail(errors.New("team_git_branch_invalid"))
	}
	tip, err := s.remoteTip()
	if err != nil {
		return fail(err)
	}
	s.openedRemoteTip = tip
	s.format = "sha1"
	if len(tip) == 64 {
		s.format = "sha256"
	}
	directory := key + ".git"
	full := filepath.Join(repo.CacheRoot, directory)
	_, statErr := root.Lstat(directory)
	if os.IsNotExist(statErr) {
		if _, _, err = s.run(nil, 4096, "init", "--bare", "--template=", "--object-format="+s.format, full); err != nil {
			return fail(err)
		}
	} else if statErr != nil {
		return fail(errors.New("team_git_cache_unavailable"))
	}
	if err = teamGitCacheSafe(full); err != nil {
		return fail(err)
	}
	s.configuration = "[core]\n\trepositoryformatversion = 1\n\tfilemode = false\n\tbare = true\n\tlogallrefupdates = false\n"
	if s.format == "sha256" {
		s.configuration = "[core]\n\trepositoryformatversion = 1\n\tfilemode = false\n\tbare = true\n\tlogallrefupdates = false\n[extensions]\n\tobjectformat = sha256\n"
	}
	// Configure the sole promisor remote up front. Git's filtered fetch would
	// otherwise rewrite config after our first operation and invalidate itself.
	s.configuration += "[remote \"team-project-source\"]\n\turl = " + strconv.Quote(repo.Remote) + "\n\tpromisor = true\n\tpartialclonefilter = blob:none\n"
	s.configuration += "[teamProjectTransport]\n\thelperIdentity = " + helperDigest + "\n"
	if os.IsNotExist(statErr) {
		config, e := root.OpenFile(filepath.Join(directory, "config"), os.O_WRONLY|os.O_TRUNC, 0600)
		if e != nil {
			return fail(errors.New("team_git_cache_config_failed"))
		}
		_, writeErr := io.WriteString(config, s.configuration)
		closeErr := config.Close()
		if writeErr != nil || closeErr != nil {
			return fail(errors.New("team_git_cache_config_failed"))
		}
	}
	s.directory = full
	if _, _, err = s.run(nil, 4096, "rev-parse", "--is-bare-repository"); err != nil {
		return fail(err)
	}
	return s, closeSession, nil
}

func (s *teamGitSession) remoteTip() (string, error) {
	body, code, err := s.run(nil, 4096, "ls-remote", "--exit-code", "--heads", s.repository.Remote, "refs/heads/"+s.repository.Branch)
	if code == 2 {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(body))
	if len(fields) != 2 || !teamGitOID(fields[0]) || fields[1] != "refs/heads/"+s.repository.Branch {
		return "", errors.New("team_git_remote_ref_invalid")
	}
	return fields[0], nil
}

func (s *teamGitSession) fetch(commit string) (string, error) {
	ref := "refs/heads/" + s.repository.Branch
	if commit != "" {
		if !teamGitOID(commit) {
			return "", errors.New("team_git_commit_invalid")
		}
		ref = commit
	} else {
		tip, err := s.remoteTip()
		if err != nil {
			return "", err
		}
		if tip == "" {
			return "", nil
		}
	}
	if _, _, err := s.run(nil, 4096, "fetch", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--depth=1", "--filter=blob:none", "team-project-source", "+"+ref+":refs/team-project/remote"); err != nil {
		return "", err
	}
	body, _, err := s.run(nil, 4096, "rev-parse", "--verify", "refs/team-project/remote^{commit}")
	if err != nil {
		return "", err
	}
	oid := strings.TrimSpace(string(body))
	if !teamGitOID(oid) || (commit != "" && oid != commit) {
		return "", errors.New("team_git_fetched_commit_mismatch")
	}
	return oid, nil
}

func teamGitCredentialHelper(filename string) (string, error) {
	if filename == "" {
		return "none", nil
	}
	clean := filepath.ToSlash(filename)
	if !filepath.IsAbs(filename) || strings.ContainsAny(clean, "\x00\r\n\t!\"'$;&|<>`(){}[]*?%^#") {
		return "", errors.New("team_git_credential_helper_invalid")
	}
	if err := teamGitDirectory(filepath.Dir(filename), false); err != nil {
		return "", errors.New("team_git_credential_helper_invalid")
	}
	info, err := os.Lstat(filename)
	if err != nil || !info.Mode().IsRegular() || teamGitReparse(info) || info.Size() > 32<<20 {
		return "", errors.New("team_git_credential_helper_invalid")
	}
	body, err := os.ReadFile(filename)
	if err != nil {
		return "", errors.New("team_git_credential_helper_unavailable")
	}
	if !(len(body) >= 2 && string(body[:2]) == "MZ") && !(len(body) >= 4 && string(body[:4]) == "\x7fELF") {
		return "", errors.New("team_git_credential_helper_must_be_native_binary")
	}
	return teamGitSHA(body), nil
}

func (s *teamGitSession) tree(commit, prefix string) ([]teamGitEntry, error) {
	args := []string{"ls-tree", "-r", "-l", "-z", "--full-tree", commit}
	if prefix != "" {
		args = append(args, "--", prefix)
	}
	body, _, err := s.run(nil, teamGitTreeLimit, args...)
	if err != nil {
		return nil, err
	}
	items := []teamGitEntry{}
	for _, line := range bytes.Split(body, []byte{0}) {
		if len(line) == 0 {
			continue
		}
		header, name, ok := bytes.Cut(line, []byte{'\t'})
		fields := strings.Fields(string(header))
		if !ok || len(fields) != 4 || !teamGitOID(fields[2]) {
			return nil, errors.New("team_git_tree_invalid")
		}
		size := int64(-1)
		if fields[3] != "-" {
			size, err = strconv.ParseInt(fields[3], 10, 64)
			if err != nil || size < 0 {
				return nil, errors.New("team_git_tree_invalid")
			}
		}
		items = append(items, teamGitEntry{fields[0], fields[1], fields[2], string(name), size})
		if len(items) > 100000 {
			return nil, errors.New("team_git_tree_entry_limit")
		}
	}
	return items, nil
}

func teamGitValidateInput(input TeamProjectGitArchiveInput) (string, error) {
	if input.DataVersion == "" || len(input.DataVersion) > 256 || !teamGitPath(input.DataVersion) || strings.Contains(input.DataVersion, "/") || len(input.Files) == 0 || len(input.Files) > 2048 {
		return "", errors.New("team_git_archive_input_invalid")
	}
	root := ""
	seen := map[string]bool{}
	total := 0
	for _, file := range input.Files {
		if !teamGitPath(file.Path) || len(file.Content) > teamGitFileLimit || file.SHA256 != teamGitSHA(file.Content) || seen[strings.ToLower(file.Path)] {
			return "", errors.New("team_git_archive_file_invalid")
		}
		seen[strings.ToLower(file.Path)] = true
		total += len(file.Content)
		if total > teamGitArchiveLimit {
			return "", errors.New("team_git_archive_capacity_exceeded")
		}
		if path.Base(file.Path) == "manifest.json" {
			if root != "" {
				return "", errors.New("team_git_archive_root_ambiguous")
			}
			root = path.Dir(file.Path)
		}
	}
	if root == "" || root == "." || path.Base(root) != input.DataVersion {
		return "", errors.New("team_git_archive_root_invalid")
	}
	for _, file := range input.Files {
		if !strings.HasPrefix(file.Path, root+"/") {
			return "", errors.New("team_git_archive_file_outside_snapshot")
		}
	}
	return root, nil
}

func (s *teamGitSession) verify(commit, root string, files []TeamProjectGitFile) (bool, error) {
	if commit == "" {
		return false, nil
	}
	items, err := s.tree(commit, root)
	if err != nil {
		return false, err
	}
	if len(items) == 0 {
		return false, nil
	}
	expected := map[string]TeamProjectGitFile{}
	for _, file := range files {
		expected[file.Path] = file
	}
	if len(items) != len(files) {
		return false, errors.New("team_git_snapshot_conflict")
	}
	for _, item := range items {
		file, ok := expected[item.name]
		if !ok || item.kind != "blob" || item.mode != "100644" || item.size != int64(len(file.Content)) {
			return false, errors.New("team_git_snapshot_conflict")
		}
		body, _, e := s.run(nil, teamGitFileLimit, "cat-file", "blob", item.oid)
		if e != nil {
			return false, e
		}
		if !bytes.Equal(body, file.Content) || teamGitSHA(body) != file.SHA256 {
			return false, errors.New("team_git_snapshot_conflict")
		}
	}
	return true, nil
}

func (s *teamGitSession) checkAncestors(commit, root string) error {
	if commit == "" {
		return nil
	}
	parts := strings.Split(root, "/")
	for i := 1; i <= len(parts); i++ {
		prefix := strings.Join(parts[:i], "/")
		body, _, err := s.run(nil, 16384, "ls-tree", "-z", commit, "--", prefix)
		if err != nil {
			return err
		}
		if len(body) == 0 {
			continue
		}
		header, _, ok := bytes.Cut(body, []byte{'\t'})
		fields := strings.Fields(string(header))
		if !ok || len(fields) != 3 || fields[0] != "040000" || fields[1] != "tree" {
			return errors.New("team_git_snapshot_ancestor_conflict")
		}
	}
	return nil
}

func teamGitQuotedPath(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, b := range []byte(value) {
		if b == '"' || b == '\\' {
			out.WriteByte('\\')
			out.WriteByte(b)
		} else if b < 32 || b >= 127 {
			fmt.Fprintf(&out, "\\%03o", b)
		} else {
			out.WriteByte(b)
		}
	}
	out.WriteByte('"')
	return out.String()
}

// Archive creates no working tree and never force-pushes. A retry first checks
// the immutable snapshot prefix on the remote, including every blob byte.
func ArchiveTeamProjectSnapshotGit(ctx context.Context, repo TeamProjectGitRepository, input TeamProjectGitArchiveInput) (receipt *TeamProjectGitReceipt, err error) {
	root, err := teamGitValidateInput(input)
	if err != nil {
		return nil, err
	}
	s, closeSession, err := teamGitOpen(ctx, repo)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := closeSession(); err == nil && e != nil {
			receipt = nil
			err = e
		}
	}()
	tip, err := s.fetch("")
	if err != nil {
		return nil, err
	}
	matched, err := s.verify(tip, root, input.Files)
	if err != nil {
		return nil, err
	}
	reused := matched
	if !matched {
		if err = s.checkAncestors(tip, root); err != nil {
			return nil, err
		}
		var stream bytes.Buffer
		message := "Archive project snapshot " + input.DataVersion
		// Reset only our disposable local candidate ref; remote refs are never
		// deleted, and no worktree/source/evidence file is removed.
		stream.WriteString("reset refs/heads/team-project-candidate\n\n")
		fmt.Fprintf(&stream, "commit refs/heads/team-project-candidate\ncommitter Team project archive <archive@localhost.invalid> %d +0000\ndata %d\n%s\n", time.Now().Unix(), len(message), message)
		if tip != "" {
			fmt.Fprintf(&stream, "from %s\n", tip)
		}
		files := append([]TeamProjectGitFile{}, input.Files...)
		sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
		for _, file := range files {
			fmt.Fprintf(&stream, "M 100644 inline %s\ndata %d\n", teamGitQuotedPath(file.Path), len(file.Content))
			stream.Write(file.Content)
			stream.WriteByte('\n')
		}
		stream.WriteString("\ndone\n")
		// A previous unpublished candidate may be a sibling of this one.
		// Reset in the stream alone does not override fast-import's ref update
		// check. Replace only this disposable, exclusively locked local ref;
		// the remote push below remains an ordinary fast-forward push.
		if _, _, err = s.run(stream.Bytes(), 4096, "fast-import", "--quiet", "--done", "--force"); err != nil {
			return nil, err
		}
		candidate, _, e := s.run(nil, 4096, "rev-parse", "--verify", "refs/heads/team-project-candidate^{commit}")
		if e != nil {
			return nil, e
		}
		oid := strings.TrimSpace(string(candidate))
		if !teamGitOID(oid) {
			return nil, errors.New("team_git_candidate_invalid")
		}
		_, _, pushErr := s.run(nil, 1<<20, "push", "--porcelain", "--no-verify", repo.Remote, oid+":refs/heads/"+repo.Branch)
		// Do not infer not-sent from a push error: reconcile before returning.
		tip, err = s.fetch("")
		if err != nil {
			return nil, errors.New("team_git_remote_verification_pending")
		}
		matched, err = s.verify(tip, root, input.Files)
		if err != nil {
			return nil, err
		}
		if !matched {
			if pushErr != nil {
				return nil, errors.New("team_git_push_not_verified")
			}
			return nil, errors.New("team_git_remote_bytes_missing")
		}
		if pushErr != nil {
			reused = true
		}
	}
	digests := make(map[string]string, len(input.Files))
	for _, file := range input.Files {
		digests[file.Path] = file.SHA256
	}
	return &TeamProjectGitReceipt{Commit: tip, ObjectFormat: s.format, RemoteRef: "refs/heads/" + repo.Branch, RemoteCommit: tip, Files: digests, VerifiedAt: time.Now().Unix(), Reused: reused}, nil
}

func teamGitIsDocument(name string, excludes []string) bool {
	for _, exclude := range excludes {
		if strings.EqualFold(name, exclude) || strings.HasPrefix(strings.ToLower(name), strings.ToLower(exclude)+"/") {
			return false
		}
	}
	switch strings.ToLower(path.Base(name)) {
	case ".git", ".gitignore", ".gitattributes", ".gitmodules", ".gitkeep":
		return false
	}
	documentDirectory := false
	for _, segment := range strings.Split(path.Dir(name), "/") {
		if strings.EqualFold(segment, ".git") {
			return false
		}
		switch strings.ToLower(segment) {
		case "docs", "doc", "documents", "文档":
			documentDirectory = true
		}
	}
	// A document directory declares its inventory independently of parsers.
	// Unknown extensions and extensionless documents must not disappear.
	if documentDirectory {
		return true
	}
	ext := strings.ToLower(path.Ext(name))
	switch ext {
	case ".md", ".mdx", ".markdown", ".txt", ".rst", ".adoc", ".pdf", ".rtf", ".doc", ".docx", ".docm", ".dot", ".dotx", ".dotm", ".odt", ".odm", ".ott",
		".xls", ".xlsx", ".xlsm", ".xlsb", ".xlt", ".xltx", ".xltm", ".ods", ".ots", ".csv", ".tsv",
		".ppt", ".pptx", ".pptm", ".pps", ".ppsx", ".ppsm", ".pot", ".potx", ".potm", ".odp", ".otp", ".odg", ".otg", ".pages", ".numbers", ".keynote":
		return true
	}
	return false
}

func teamGitDocumentProtection(name string) string {
	segments := strings.Split(strings.ToLower(name), "/")
	base := segments[len(segments)-1]
	ext := path.Ext(base)
	stem := strings.TrimSuffix(base, ext)
	for _, segment := range segments[:len(segments)-1] {
		switch segment {
		case ".ssh", ".aws", ".azure", ".gnupg", "credentials", "secrets", ".secrets":
			return "git_document_credentials_protected"
		case ".codex", ".claude":
			if base == "auth.json" || base == "auth.json.bak" || base == ".credentials.json" {
				return "git_document_credentials_protected"
			}
		}
	}
	if base == ".env" || strings.HasPrefix(base, ".env.") || base == ".netrc" || base == ".npmrc" || base == ".pypirc" || base == ".git-credentials" || base == "id_rsa" || base == "id_ed25519" || base == "id_ecdsa" || base == "id_dsa" {
		return "git_document_credentials_protected"
	}
	switch stem {
	case "credentials", "credential", "secrets", "secret", "passwords", "password", "tokens", "token", "service-account", "service_account":
		return "git_document_credentials_protected"
	}
	switch ext {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx":
		return "git_document_credentials_protected"
	}
	for i, segment := range segments[:len(segments)-1] {
		switch segment {
		case ".cache", "__pycache__", ".pytest_cache", "node_modules", ".next", ".nuxt", ".turbo", "runtime-state", "run-state", "session-store":
			return "git_document_runtime_cache_excluded"
		case ".codex", ".claude":
			if i+1 < len(segments)-1 {
				switch segments[i+1] {
				case "sessions", "archived_sessions", "logs", "log", "cache", "state", "tmp":
					return "git_document_runtime_cache_excluded"
				}
			}
			if base == "history.jsonl" || base == "session_index.jsonl" {
				return "git_document_runtime_cache_excluded"
			}
		}
	}
	if base == ".ds_store" || base == "thumbs.db" || base == "desktop.ini" {
		return "git_document_runtime_cache_excluded"
	}
	switch ext {
	case ".db", ".sqlite", ".sqlite3", ".db-wal", ".db-shm", ".sqlite-wal", ".sqlite-shm", ".sqlite3-wal", ".sqlite3-shm":
		return "git_document_database_protected"
	case ".exe", ".dll", ".so", ".dylib", ".com", ".msi", ".msp", ".scr", ".bat", ".cmd", ".ps1", ".psm1", ".sh", ".bash", ".zsh", ".fish", ".js", ".mjs", ".cjs", ".vbs", ".wsf", ".jar":
		return "git_document_executable_excluded"
	}
	return ""
}

// ReadTeamProjectGitDocumentPage imports an exact Git tree, not an arbitrary
// server directory. The archive prefix is mandatory to prevent self-ingestion.
func ReadTeamProjectGitDocumentPage(ctx context.Context, repo TeamProjectGitRepository, commit, cursor string, limit int) (page *TeamProjectGitDocumentPage, err error) {
	excludes := append([]string{}, repo.ExcludePrefixes...)
	if repo.ExcludePrefix != "" {
		excludes = append(excludes, repo.ExcludePrefix)
	}
	if len(excludes) == 0 || len(excludes) > 101 {
		return nil, errors.New("team_git_document_archive_exclusion_required")
	}
	seenPrefixes := map[string]bool{}
	normalized := []string{}
	for _, prefix := range excludes {
		if !teamGitPath(prefix) {
			return nil, errors.New("team_git_document_archive_exclusion_required")
		}
		if !seenPrefixes[strings.ToLower(prefix)] {
			seenPrefixes[strings.ToLower(prefix)] = true
			normalized = append(normalized, prefix)
		}
	}
	sort.Strings(normalized)
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, errors.New("team_git_document_page_limit")
	}
	if cursor != "" && commit == "" {
		return nil, errors.New("team_git_document_fixed_commit_required")
	}
	s, closeSession, err := teamGitOpen(ctx, repo)
	if err != nil {
		return nil, err
	}
	defer func() {
		if e := closeSession(); err == nil && e != nil {
			page = nil
			err = e
		}
	}()
	commit, err = s.fetch(commit)
	if err != nil {
		return nil, err
	}
	if commit == "" {
		return nil, errors.New("team_git_document_repository_empty")
	}
	tree, err := s.tree(commit, "")
	if err != nil {
		return nil, err
	}
	items := []teamGitEntry{}
	var metadata bytes.Buffer
	for _, item := range tree {
		if teamGitIsDocument(item.name, normalized) {
			items = append(items, item)
		}
	}
	sort.Slice(items, func(i, j int) bool { return items[i].name < items[j].name })
	for _, item := range items {
		if teamGitDocumentProtection(item.name) == "git_document_credentials_protected" {
			fmt.Fprintf(&metadata, "%s\x00git_document_credentials_protected\n", item.name)
			continue
		}
		fmt.Fprintf(&metadata, "%s\x00%s\x00%s\x00%d\n", item.name, item.oid, item.mode, item.size)
	}
	// Commit and the archive tree must not affect document identity: otherwise
	// archiving this inventory would create an endless import/archive loop.
	digest := teamGitSHA(metadata.Bytes())
	scope := teamGitSHA([]byte("repository-documents-recursive/v3\x00" + repo.RepositoryID + "\x00" + repo.Remote + "\x00" + repo.Branch + "\x00" + strings.Join(normalized, "\x00")))
	offset := 0
	if cursor != "" {
		raw, e := base64.RawURLEncoding.DecodeString(cursor)
		if e != nil || len(raw) > 512 {
			return nil, errors.New("team_git_document_cursor_invalid")
		}
		parts := strings.Split(string(raw), "|")
		if len(parts) != 4 || parts[0] != commit || parts[1] != scope || parts[2] != digest {
			return nil, errors.New("team_git_document_cursor_scope_changed")
		}
		offset, e = strconv.Atoi(parts[3])
		if e != nil || offset < 0 || offset > len(items) {
			return nil, errors.New("team_git_document_cursor_invalid")
		}
	}
	page = &TeamProjectGitDocumentPage{Commit: commit, ObjectFormat: s.format, TreeDigest: digest, Entries: []TeamProjectGitDocumentEntry{}}
	bytesRead := int64(0)
	index := offset
	for index < len(items) && len(page.Entries) < limit {
		item := items[index]
		entry := TeamProjectGitDocumentEntry{Path: item.name, BlobOID: item.oid, Bytes: item.size}
		protection := teamGitDocumentProtection(item.name)
		switch {
		case protection != "":
			entry.UnavailableReason = protection
			if protection == "git_document_credentials_protected" {
				entry.BlobOID = ""
				entry.Bytes = -1 // Deliberately undisclosed, not a zero-byte secret.
			}
		case !teamGitPath(item.name):
			entry.UnavailableReason = "unsafe_project_document_path"
		case item.kind != "blob" || (item.mode != "100644" && item.mode != "100755"):
			entry.UnavailableReason = "git_document_not_regular"
		case item.size > teamGitFileLimit:
			entry.UnavailableReason = "git_document_exceeds_8mib"
		case item.size < 0:
			entry.UnavailableReason = "git_document_size_unknown"
		default:
			if bytesRead+item.size > 32<<20 {
				page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(commit + "|" + scope + "|" + digest + "|" + strconv.Itoa(index)))
				return page, nil
			}
			body, _, e := s.run(nil, teamGitFileLimit, "cat-file", "blob", item.oid)
			if e != nil {
				return nil, e
			}
			if int64(len(body)) != item.size || teamGitBlobOID(body, s.format) != item.oid {
				return nil, errors.New("team_git_document_blob_mismatch")
			}
			entry.Content = body
			bytesRead += item.size
		}
		page.Entries = append(page.Entries, entry)
		index++
	}
	if index < len(items) {
		page.NextCursor = base64.RawURLEncoding.EncodeToString([]byte(commit + "|" + scope + "|" + digest + "|" + strconv.Itoa(index)))
	}
	return page, nil
}
