package service

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func teamCommandRuntimeCandidateFixture() (dto.TeamCommandRuntimeCandidate, time.Time) {
	now := time.UnixMilli(1800000000000)
	return dto.TeamCommandRuntimeCandidate{
		Runtime: dto.TeamCommandTestRuntime{
			Platform: "windows", CandidateID: "synthetic-command-runtime-windows", NodeVersion: "v22.0.0",
			NodeSHA256: strings.Repeat("a", 64), RunnerSHA256: strings.Repeat("b", 64), WorkerSHA256: strings.Repeat("c", 64), IsolationEvidenceDigest: strings.Repeat("d", 64),
		},
		RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: now.Add(time.Hour).UnixMilli(),
	}, now
}

func writeTeamCommandRuntimeCandidatesFixture(t *testing.T, raw []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "synthetic-runtime-candidates.json")
	require.NoError(t, os.WriteFile(path, raw, 0600))
	t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", path)
	return path
}

func requireTeamCommandRuntimeCandidateUnavailable(t *testing.T, runtime dto.TeamCommandTestRuntime, now time.Time) {
	t.Helper()
	candidate, digest, err := loadTeamCommandRuntimeCandidate(runtime, now)
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_command_runtime_candidate_unavailable", protocol.Code)
	assert.Equal(t, 409, protocol.HTTPStatus)
	assert.False(t, protocol.Retryable)
	assert.Nil(t, candidate)
	assert.Empty(t, digest)
}

func TestTeamCommandRuntimeCandidateLoadsExactAuthority(t *testing.T) {
	for _, platform := range []string{"windows", "linux"} {
		t.Run(platform, func(t *testing.T) {
			expected, now := teamCommandRuntimeCandidateFixture()
			expected.Runtime.Platform = platform
			raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{expected}})
			require.NoError(t, err)
			raw = append([]byte(" \n"), append(raw, '\n')...)
			path := writeTeamCommandRuntimeCandidatesFixture(t, raw)
			before, err := os.Stat(path)
			require.NoError(t, err)
			candidate, digest, err := loadTeamCommandRuntimeCandidate(expected.Runtime, now)
			require.NoError(t, err)
			require.NotNil(t, candidate)
			assert.Equal(t, expected, *candidate)
			sum := sha256.Sum256(raw)
			assert.Equal(t, hex.EncodeToString(sum[:]), digest)
			after, err := os.Stat(path)
			require.NoError(t, err)
			assert.True(t, os.SameFile(before, after))
			assert.Equal(t, before.ModTime(), after.ModTime())
			unchanged, err := os.ReadFile(path)
			require.NoError(t, err)
			assert.Equal(t, raw, unchanged)
		})
	}
}

func TestTeamCommandRuntimeCandidateRequiresExplicitRegularFile(t *testing.T) {
	expected, now := teamCommandRuntimeCandidateFixture()
	for _, input := range []string{"", "synthetic-runtime-candidates.json", ".", "../synthetic-runtime-candidates.json"} {
		t.Run(fmt.Sprintf("relative-%q", input), func(t *testing.T) {
			t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", input)
			requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
		})
	}
	t.Run("missing", func(t *testing.T) {
		t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", filepath.Join(t.TempDir(), "missing.json"))
		requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
	})
	t.Run("directory", func(t *testing.T) {
		t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", t.TempDir())
		requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
	})
	t.Run("empty", func(t *testing.T) {
		writeTeamCommandRuntimeCandidatesFixture(t, nil)
		requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
	})
	t.Run("symlink", func(t *testing.T) {
		raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{expected}})
		require.NoError(t, err)
		path := writeTeamCommandRuntimeCandidatesFixture(t, raw)
		link := filepath.Join(filepath.Dir(path), "candidate-link.json")
		if err := os.Symlink(path, link); err != nil {
			t.Skipf("symlink creation is unavailable: %v", err)
		}
		t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", link)
		requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
	})
}

func TestTeamCommandRuntimeCandidateFileSizeBoundary(t *testing.T) {
	expected, now := teamCommandRuntimeCandidateFixture()
	raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{expected}})
	require.NoError(t, err)
	for _, size := range []int{64 * 1024, 64*1024 + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			padded := append(append([]byte(nil), raw...), []byte(strings.Repeat(" ", size-len(raw)))...)
			writeTeamCommandRuntimeCandidatesFixture(t, padded)
			if size > 64*1024 {
				requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
				return
			}
			candidate, _, err := loadTeamCommandRuntimeCandidate(expected.Runtime, now)
			require.NoError(t, err)
			require.NotNil(t, candidate)
			assert.Equal(t, expected, *candidate)
		})
	}
}

func TestTeamCommandRuntimeCandidateRejectsInvalidJSON(t *testing.T) {
	expected, now := teamCommandRuntimeCandidateFixture()
	encoded, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{expected}})
	require.NoError(t, err)
	raw := string(encoded)
	cases := map[string]string{
		"malformed":                raw[:len(raw)-1],
		"null":                     "null",
		"wrong_schema":             strings.Replace(raw, dto.TeamCommandRuntimeCandidatesSchema, "team-command-runtime-candidates/v2", 1),
		"unknown_root":             strings.Replace(raw, `{"schema":`, `{"untrusted":true,"schema":`, 1),
		"unknown_candidate":        strings.Replace(raw, `"runner_profile":`, `"untrusted":true,"runner_profile":`, 1),
		"unknown_runtime":          strings.Replace(raw, `"node_version":`, `"untrusted":true,"node_version":`, 1),
		"case_alias_root":          strings.Replace(raw, `"schema":`, `"Schema":`, 1),
		"case_alias_candidate":     strings.Replace(raw, `"runner_profile":`, `"Runner_Profile":`, 1),
		"case_alias_runtime":       strings.Replace(raw, `"node_version":`, `"Node_Version":`, 1),
		"case_duplicate_root":      strings.Replace(raw, `{"schema":`, `{"Schema":"ignored","schema":`, 1),
		"case_duplicate_candidate": strings.Replace(raw, `"runner_profile":`, `"Runner_Profile":"ignored","runner_profile":`, 1),
		"case_duplicate_runtime":   strings.Replace(raw, `"node_version":`, `"Node_Version":"ignored","node_version":`, 1),
		"duplicate_root":           strings.Replace(raw, `{"schema":`, `{"schema":"ignored","schema":`, 1),
		"duplicate_candidate":      strings.Replace(raw, `"runner_profile":`, `"runner_profile":"ignored","runner_profile":`, 1),
		"duplicate_runtime":        strings.Replace(raw, `"node_version":`, `"node_version":"ignored","node_version":`, 1),
		"trailing_object":          raw + "{}",
		"trailing_null":            raw + "null",
		"trailing_garbage":         raw + "garbage",
		"string_expiry":            strings.Replace(raw, fmt.Sprint(expected.ValidUntilMS), `"`+fmt.Sprint(expected.ValidUntilMS)+`"`, 1),
		"fractional_expiry":        strings.Replace(raw, fmt.Sprint(expected.ValidUntilMS), fmt.Sprint(expected.ValidUntilMS)+".5", 1),
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			writeTeamCommandRuntimeCandidatesFixture(t, []byte(input))
			requireTeamCommandRuntimeCandidateUnavailable(t, expected.Runtime, now)
		})
	}
}

func TestTeamCommandRuntimeCandidateRejectsInvalidIdentities(t *testing.T) {
	cases := map[string]func(*dto.TeamCommandRuntimeCandidate){
		"platform":                 func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.Platform = "darwin" },
		"candidate_id":             func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.CandidateID = "../candidate" },
		"empty_candidate_id":       func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.CandidateID = "" },
		"version_range":            func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "^22.0.0" },
		"version_latest":           func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "latest" },
		"version_incomplete":       func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "v22.0" },
		"version_leading_zero":     func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "v022.0.0" },
		"version_build":            func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "v22.0.0+build" },
		"version_prerelease_empty": func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeVersion = "v22.0.0-rc..1" },
		"node_digest":              func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.NodeSHA256 = strings.Repeat("A", 64) },
		"runner_digest":            func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.RunnerSHA256 = strings.Repeat("g", 64) },
		"worker_digest":            func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.WorkerSHA256 = " " + c.Runtime.WorkerSHA256 },
		"isolation_digest":         func(c *dto.TeamCommandRuntimeCandidate) { c.Runtime.IsolationEvidenceDigest = "" },
		"runner_profile":           func(c *dto.TeamCommandRuntimeCandidate) { c.RunnerProfile = "untrusted/v1" },
		"zero_expiry":              func(c *dto.TeamCommandRuntimeCandidate) { c.ValidUntilMS = 0 },
		"negative_expiry":          func(c *dto.TeamCommandRuntimeCandidate) { c.ValidUntilMS = -1 },
		"unsafe_expiry":            func(c *dto.TeamCommandRuntimeCandidate) { c.ValidUntilMS = 9007199254740992 },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			entry, now := teamCommandRuntimeCandidateFixture()
			mutate(&entry)
			raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{entry}})
			require.NoError(t, err)
			writeTeamCommandRuntimeCandidatesFixture(t, raw)
			requireTeamCommandRuntimeCandidateUnavailable(t, entry.Runtime, now)
		})
	}
}

func TestTeamCommandRuntimeCandidateRequiresEveryTupleField(t *testing.T) {
	cases := map[string]func(*dto.TeamCommandTestRuntime){
		"platform":         func(r *dto.TeamCommandTestRuntime) { r.Platform = "linux" },
		"candidate_id":     func(r *dto.TeamCommandTestRuntime) { r.CandidateID = "other-synthetic-candidate" },
		"node_version":     func(r *dto.TeamCommandTestRuntime) { r.NodeVersion = "v22.0.1" },
		"node_digest":      func(r *dto.TeamCommandTestRuntime) { r.NodeSHA256 = strings.Repeat("e", 64) },
		"runner_digest":    func(r *dto.TeamCommandTestRuntime) { r.RunnerSHA256 = strings.Repeat("e", 64) },
		"worker_digest":    func(r *dto.TeamCommandTestRuntime) { r.WorkerSHA256 = strings.Repeat("e", 64) },
		"isolation_digest": func(r *dto.TeamCommandTestRuntime) { r.IsolationEvidenceDigest = strings.Repeat("e", 64) },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			entry, now := teamCommandRuntimeCandidateFixture()
			raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{entry}})
			require.NoError(t, err)
			writeTeamCommandRuntimeCandidatesFixture(t, raw)
			claim := entry.Runtime
			mutate(&claim)
			requireTeamCommandRuntimeCandidateUnavailable(t, claim, now)
		})
	}
}

func TestTeamCommandRuntimeCandidateCatalogueLimitsAndExpiry(t *testing.T) {
	entry, now := teamCommandRuntimeCandidateFixture()
	for _, count := range []int{0, 1, 32, 33} {
		t.Run(fmt.Sprintf("count-%d", count), func(t *testing.T) {
			entries := make([]dto.TeamCommandRuntimeCandidate, count)
			for index := range entries {
				entries[index] = entry
				entries[index].Runtime.CandidateID = fmt.Sprintf("synthetic-candidate-%d", index)
			}
			raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: entries})
			require.NoError(t, err)
			writeTeamCommandRuntimeCandidatesFixture(t, raw)
			claim := entry.Runtime
			claim.CandidateID = "synthetic-candidate-0"
			if count == 0 || count > 32 {
				requireTeamCommandRuntimeCandidateUnavailable(t, claim, now)
				return
			}
			candidate, _, err := loadTeamCommandRuntimeCandidate(claim, now)
			require.NoError(t, err)
			require.NotNil(t, candidate)
			assert.Equal(t, entries[0], *candidate)
		})
	}
	for _, expiry := range []int64{now.UnixMilli() - 1, now.UnixMilli(), now.UnixMilli() + 1, 9007199254740991} {
		t.Run(fmt.Sprintf("expiry-%d", expiry), func(t *testing.T) {
			selected := entry
			selected.ValidUntilMS = expiry
			raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{selected}})
			require.NoError(t, err)
			writeTeamCommandRuntimeCandidatesFixture(t, raw)
			if expiry <= now.UnixMilli() {
				requireTeamCommandRuntimeCandidateUnavailable(t, selected.Runtime, now)
				return
			}
			candidate, _, err := loadTeamCommandRuntimeCandidate(selected.Runtime, now)
			require.NoError(t, err)
			require.NotNil(t, candidate)
			assert.Equal(t, expiry, candidate.ValidUntilMS)
		})
	}
	t.Run("duplicate_candidate_id", func(t *testing.T) {
		other := entry
		other.Runtime.Platform = "linux"
		raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{entry, other}})
		require.NoError(t, err)
		writeTeamCommandRuntimeCandidatesFixture(t, raw)
		requireTeamCommandRuntimeCandidateUnavailable(t, entry.Runtime, now)
	})
	t.Run("invalid_unrelated_candidate", func(t *testing.T) {
		other := entry
		other.Runtime.CandidateID = "other-synthetic-candidate"
		other.RunnerProfile = "untrusted/v1"
		raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{entry, other}})
		require.NoError(t, err)
		writeTeamCommandRuntimeCandidatesFixture(t, raw)
		requireTeamCommandRuntimeCandidateUnavailable(t, entry.Runtime, now)
	})
	t.Run("expired_unrelated_candidate", func(t *testing.T) {
		other := entry
		other.Runtime.CandidateID = "other-synthetic-candidate"
		other.ValidUntilMS = now.UnixMilli() - 1
		raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{entry, other}})
		require.NoError(t, err)
		writeTeamCommandRuntimeCandidatesFixture(t, raw)
		candidate, _, err := loadTeamCommandRuntimeCandidate(entry.Runtime, now)
		require.NoError(t, err)
		require.NotNil(t, candidate)
		assert.Equal(t, entry, *candidate)
	})
}
