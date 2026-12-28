package service

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The command uses the same closed Git configuration/environment as the small
// transport. Only this child process is canceled when the consumer stops.
func (s *teamGitSession) consume(consume func(io.Reader) error, command ...string) error {
	return s.consumeMode(consume, true, command...)
}
func (s *teamGitSession) consumeComplete(consume func(io.Reader) error, command ...string) error {
	return s.consumeMode(consume, false, command...)
}
func (s *teamGitSession) consumeMode(consume func(io.Reader) error, allowEarlyStop bool, command ...string) error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	if err := teamGitDirectory(s.repository.CacheRoot, false); err != nil {
		return err
	}
	if err := teamGitCacheSafe(s.directory); err != nil {
		return err
	}
	b, e := os.ReadFile(filepath.Join(s.directory, "config"))
	if e != nil || string(b) != s.configuration {
		return errors.New("team_git_cache_config_changed")
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, s.repository.GitExecutable, s.args(command...)...)
	cmd.Dir = s.repository.CacheRoot
	cmd.WaitDelay = time.Second
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		k = strings.ToUpper(k)
		if strings.HasPrefix(k, "GIT_") || k == "SSH_ASKPASS" || k == "SSH_ASKPASS_REQUIRE" {
			continue
		}
		cmd.Env = append(cmd.Env, v)
	}
	cmd.Env = append(cmd.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_SYSTEM="+os.DevNull, "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_PROTOCOL=version=2", "GIT_SSH_VARIANT=ssh", "GIT_CEILING_DIRECTORIES="+s.repository.CacheRoot)
	teamGitConfigureProcess(cmd)
	stderr := &teamGitOutput{limit: 1 << 20}
	cmd.Stderr = stderr
	pipe, e := cmd.StdoutPipe()
	if e != nil {
		return errors.New("team_git_stream_pipe_failed")
	}
	if e = cmd.Start(); e != nil {
		return errors.New("team_git_stream_start_failed")
	}
	guardDone := make(chan struct{})
	guardResult := make(chan error, 1)
	go func() {
		t := time.NewTicker(200 * time.Millisecond)
		defer t.Stop()
		for {
			select {
			case <-guardDone:
				guardResult <- nil
				return
			case <-t.C:
				if e := teamGitCacheSafe(s.directory); e != nil {
					cancel()
					guardResult <- e
					return
				}
			}
		}
	}()
	consumeErr := consume(pipe)
	if allowEarlyStop || consumeErr != nil {
		cancel()
		_ = pipe.Close()
	}
	waitErr := cmd.Wait()
	close(guardDone)
	guardErr := <-guardResult
	if consumeErr != nil {
		return consumeErr
	}
	if s.ctx.Err() != nil {
		return s.ctx.Err()
	}
	if guardErr != nil {
		return guardErr
	}
	if stderr.exceeded {
		return errors.New("team_git_stream_stderr_capacity")
	}
	// A bounded consumer deliberately stops before EOF; the fixed source is
	// verified upon sealing. Cancellation here cannot turn a consumer error green.
	if waitErr != nil && (!allowEarlyStop || ctx.Err() == nil) {
		return fmt.Errorf("team_git_stream_failed: stderr_sha256=%s", teamGitSHA(stderr.Bytes()))
	}
	return nil
}

func (s *teamGitSession) objectSize(oid string) (int64, error) {
	if !teamGitOID(oid) {
		return 0, errors.New("team_git_object_invalid")
	}
	b, _, e := s.run(nil, 256, "cat-file", "-s", oid)
	if e != nil {
		return 0, e
	}
	n, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	if e != nil || n < 0 {
		return 0, errors.New("team_git_object_size_invalid")
	}
	return n, nil
}

func (s *TeamProjectBlobStore) ReceiveGit(ctx context.Context, repo TeamProjectGitRepository, source TeamProjectBlobSource, maxChunks int) (*TeamProjectBlobReceipt, error) {
	if _, _, err := teamGitInventoryScope(repo); err != nil {
		return nil, err
	}
	if !teamGitOID(source.Commit) || !teamGitPath(source.Path) || !teamGitOID(source.BlobOID) {
		return nil, errors.New("team_blob_git_source_invalid")
	}
	if reason := teamGitDocumentProtection(source.Path); reason != "" {
		return nil, errors.New(reason)
	}
	if !teamGitIsDocument(source.Path, append(append([]string{}, repo.ExcludePrefixes...), repo.ExcludePrefix)) {
		return nil, errors.New("team_blob_git_document_excluded")
	}
	// New streamed project originals are always encrypted. This is not a
	// heuristic based on which chunk happened to contain a recognizable secret.
	source.Protected = true
	if s.codec == nil {
		return nil, errors.New("team_blob_keyring_unconfigured")
	}
	g, closeGit, e := teamGitOpen(ctx, repo)
	if e != nil {
		return nil, e
	}
	defer closeGit()
	commit, e := g.fetch(source.Commit)
	if e != nil {
		return nil, e
	}
	if commit != source.Commit {
		return nil, errors.New("team_blob_git_commit_mismatch")
	}
	b, _, e := g.run(nil, 16<<10, "ls-tree", "-z", "--full-tree", source.Commit, "--", source.Path)
	if e != nil {
		return nil, e
	}
	records := strings.Split(string(b), "\x00")
	if len(records) != 2 || records[1] != "" {
		return nil, errors.New("team_blob_git_path_not_unique")
	}
	head, name, ok := strings.Cut(records[0], "\t")
	fields := strings.Fields(head)
	if !ok || name != source.Path || len(fields) != 3 || fields[1] != "blob" || fields[2] != source.BlobOID || (fields[0] != "100644" && fields[0] != "100755") {
		return nil, errors.New("team_blob_git_identity_mismatch")
	}
	size, e := g.objectSize(source.BlobOID)
	if e != nil {
		return nil, e
	}
	if source.Bytes >= 0 && source.Bytes != size {
		return nil, errors.New("team_blob_git_size_mismatch")
	}
	source.Bytes = size
	source.ObjectFormat = g.format
	if size > s.config.MaxObjectBytes {
		return nil, errors.New("team_blob_source_or_capacity_invalid")
	}
	var result *TeamProjectBlobReceipt
	e = g.consume(func(reader io.Reader) error {
		var readErr error
		result, readErr = s.Receive(g.ctx, source, reader, maxChunks)
		return readErr
	}, "cat-file", "blob", source.BlobOID)
	return result, e
}

func teamGitRawTreeOID(raw []byte, format string) string {
	h := teamBlobHash(format)
	fmt.Fprintf(h, "tree %d\x00", len(raw))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

// This reads a single file selected by a server-verified archive receipt. It
// accepts no local path or provider URL and never enumerates project documents.
// The caller still authenticates the project/snapshot/binding receipt first.
func ReadTeamProjectGitArchiveFile(ctx context.Context, repo TeamProjectGitRepository, commit, relativePath, expectedSHA string, expectedBytes int64) ([]byte, error) {
	if !teamGitOID(commit) || !teamGitPath(relativePath) || !teamGitPath(repo.ExcludePrefix) || !strings.HasPrefix(relativePath, repo.ExcludePrefix+"/") || len(expectedSHA) != 64 || !teamGitOID(expectedSHA) || expectedBytes < 0 || expectedBytes > 8<<20 {
		return nil, errors.New("team_git_archive_file_scope_invalid")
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
	if exact != commit {
		return nil, errors.New("team_git_archive_commit_mismatch")
	}
	meta, _, e := g.run(nil, 16<<10, "ls-tree", "-z", "--full-tree", commit, "--", relativePath)
	if e != nil {
		return nil, e
	}
	records := strings.Split(string(meta), "\x00")
	if len(records) != 2 || records[1] != "" {
		return nil, errors.New("team_git_archive_file_missing")
	}
	header, name, ok := strings.Cut(records[0], "\t")
	fields := strings.Fields(header)
	if !ok || name != relativePath || len(fields) != 3 || fields[0] != "100644" || fields[1] != "blob" || !teamGitOID(fields[2]) {
		return nil, errors.New("team_git_archive_file_identity_invalid")
	}
	size, e := g.objectSize(fields[2])
	if e != nil {
		return nil, e
	}
	if size != expectedBytes {
		return nil, errors.New("team_git_archive_file_size_mismatch")
	}
	body, _, e := g.run(nil, 8<<20, "cat-file", "blob", fields[2])
	if e != nil {
		return nil, e
	}
	if int64(len(body)) != expectedBytes || teamGitSHA(body) != expectedSHA || teamGitBlobOID(body, g.format) != fields[2] {
		return nil, errors.New("team_git_archive_file_digest_mismatch")
	}
	return body, nil
}
