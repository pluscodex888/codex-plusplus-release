package service

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const teamCommandRuntimeCandidatesFileLimit = 64 * 1024

var teamCommandRuntimeNodeVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(?:-(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*)(?:\.(?:0|[1-9][0-9]*|[0-9]*[A-Za-z-][0-9A-Za-z-]*))*)?$`)

type teamCommandRuntimeCandidatesFile struct {
	Schema     string                            `json:"schema"`
	Candidates []dto.TeamCommandRuntimeCandidate `json:"candidates"`
}

// The configured file is the authority, not a client runtime claim or a PATH
// lookup. Invalid or absent authority only disables command-test admission.
func loadTeamCommandRuntimeCandidate(runtime dto.TeamCommandTestRuntime, now time.Time) (candidate *dto.TeamCommandRuntimeCandidate, fileSHA256 string, err error) {
	unavailable := teamProtocolError("team_command_runtime_candidate_unavailable", 409, "trusted command runtime candidate is unavailable")
	path := os.Getenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE")
	if !filepath.IsAbs(path) || path != strings.TrimSpace(path) {
		return nil, "", unavailable
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Size() < 1 || before.Size() > teamCommandRuntimeCandidatesFileLimit {
		return nil, "", unavailable
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", unavailable
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(before, opened) || before.Size() != opened.Size() || !before.ModTime().Equal(opened.ModTime()) {
		return nil, "", unavailable
	}
	raw, err := io.ReadAll(io.LimitReader(file, teamCommandRuntimeCandidatesFileLimit+1))
	if err != nil || len(raw) > teamCommandRuntimeCandidatesFileLimit || int64(len(raw)) != opened.Size() {
		return nil, "", unavailable
	}
	after, err := file.Stat()
	if err != nil || !after.Mode().IsRegular() || !os.SameFile(opened, after) || opened.Size() != after.Size() || !opened.ModTime().Equal(after.ModTime()) {
		return nil, "", unavailable
	}
	current, err := os.Lstat(path)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(after, current) || after.Size() != current.Size() || !after.ModTime().Equal(current.ModTime()) {
		return nil, "", unavailable
	}
	var catalogue teamCommandRuntimeCandidatesFile
	if common.DecodeJsonStrict(raw, &catalogue) != nil || !teamCommandRuntimeCandidateFieldsExact(raw) || catalogue.Schema != dto.TeamCommandRuntimeCandidatesSchema || len(catalogue.Candidates) < 1 || len(catalogue.Candidates) > 32 {
		return nil, "", unavailable
	}
	seen := make(map[string]bool, len(catalogue.Candidates))
	for _, entry := range catalogue.Candidates {
		identity := entry.Runtime
		if identity.Platform != "windows" && identity.Platform != "linux" || !validTeamIdentifier(identity.CandidateID) || seen[identity.CandidateID] ||
			len(identity.NodeVersion) > 128 || !teamCommandRuntimeNodeVersion.MatchString(identity.NodeVersion) ||
			entry.RunnerProfile != dto.TeamCommandTestProfile || entry.ValidUntilMS < 1 || entry.ValidUntilMS > 9007199254740991 {
			return nil, "", unavailable
		}
		for _, digest := range []string{identity.NodeSHA256, identity.RunnerSHA256, identity.WorkerSHA256, identity.IsolationEvidenceDigest} {
			if len(digest) != 64 || !teamSHA256Digest(digest) {
				return nil, "", unavailable
			}
		}
		seen[identity.CandidateID] = true
		if identity == runtime {
			copy := entry
			candidate = &copy
		}
	}
	if candidate == nil || candidate.ValidUntilMS <= now.UnixMilli() {
		return nil, "", unavailable
	}
	return candidate, TeamBytesDigest(raw), nil
}

// The standard decoder accepts case-insensitive struct-field aliases. Authority
// documents use only their exact wire names, including at every nested level.
func teamCommandRuntimeCandidateFieldsExact(raw []byte) bool {
	var root map[string]json.RawMessage
	if common.Unmarshal(raw, &root) != nil || len(root) != 2 || root["schema"] == nil || root["candidates"] == nil {
		return false
	}
	var entries []map[string]json.RawMessage
	if common.Unmarshal(root["candidates"], &entries) != nil {
		return false
	}
	for _, entry := range entries {
		if len(entry) != 3 || entry["runtime"] == nil || entry["runner_profile"] == nil || entry["valid_until_ms"] == nil {
			return false
		}
		var runtime map[string]json.RawMessage
		if common.Unmarshal(entry["runtime"], &runtime) != nil || len(runtime) != 7 {
			return false
		}
		for _, name := range []string{"platform", "candidate_id", "node_version", "node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest"} {
			if runtime[name] == nil {
				return false
			}
		}
	}
	return true
}
