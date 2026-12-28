package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func authorityTestBinding() teamCommandAuthorityBinding {
	return teamCommandAuthorityBinding{strings.Repeat("a", 64), "v24.18.0", strings.Repeat("b", 64), strings.Repeat("c", 64)}
}

func authorityTestDeclaration() map[string]any {
	binding := authorityTestBinding()
	return map[string]any{
		"schema": "team-command-runtime-authority/v1", "status": "released", "runner_profile": "node-json-function/v1", "maintenance_protocol": "inhibit-owner-cas/v1",
		"resource_set_sha256": binding.resourceSetSHA256, "valid_until_ms": int64(2000000000000),
		"runtime": map[string]any{"platform": "windows", "candidate_id": "offline.fixture:v1", "node_version": binding.nodeVersion,
			"node_sha256": binding.nodeSHA256, "worker_sha256": binding.workerSHA256,
			"runner_sha256": strings.Repeat("d", 64), "isolation_evidence_digest": strings.Repeat("e", 64)},
	}
}

func authorityTestBytes(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestTeamCommandAuthorityValidation(t *testing.T) {
	for _, status := range []string{"released", "disabled"} {
		t.Run(status, func(t *testing.T) {
			data := authorityTestBytes(t, authorityTestDeclaration())
			if status == "disabled" {
				data = []byte(disabledTeamCommandAuthority)
			}
			actual, err := validateTeamCommandAuthority(data, authorityTestBinding(), 1900000000000)
			if err != nil || actual != status {
				t.Fatalf("status=%q err=%v", actual, err)
			}
		})
	}
	cases := map[string]func(map[string]any){
		"pending":             func(v map[string]any) { v["status"] = "pending" },
		"legacy_maintenance":  func(v map[string]any) { delete(v, "maintenance_protocol") },
		"unknown_maintenance": func(v map[string]any) { v["maintenance_protocol"] = "future" },
		"schema":              func(v map[string]any) { v["schema"] = "other" },
		"unknown":             func(v map[string]any) { v["extra"] = true },
		"missing":             func(v map[string]any) { delete(v, "runner_profile") },
		"profile":             func(v map[string]any) { v["runner_profile"] = "shell" },
		"expiry_equal":        func(v map[string]any) { v["valid_until_ms"] = int64(1900000000000) },
		"expiry_past":         func(v map[string]any) { v["valid_until_ms"] = 1 },
		"expiry_fraction":     func(v map[string]any) { v["valid_until_ms"] = 1999999999999.5 },
		"expiry_unsafe":       func(v map[string]any) { v["valid_until_ms"] = int64(9007199254740992) },
		"expiry_string":       func(v map[string]any) { v["valid_until_ms"] = "2000000000000" },
		"resource_set":        func(v map[string]any) { v["resource_set_sha256"] = strings.Repeat("f", 64) },
		"runtime_missing":     func(v map[string]any) { delete(v["runtime"].(map[string]any), "worker_sha256") },
		"runtime_extra":       func(v map[string]any) { v["runtime"].(map[string]any)["extra"] = true },
		"platform":            func(v map[string]any) { v["runtime"].(map[string]any)["platform"] = "linux" },
		"candidate":           func(v map[string]any) { v["runtime"].(map[string]any)["candidate_id"] = "../../path" },
		"candidate_long":      func(v map[string]any) { v["runtime"].(map[string]any)["candidate_id"] = strings.Repeat("a", 129) },
		"node_version":        func(v map[string]any) { v["runtime"].(map[string]any)["node_version"] = "v024.18.0" },
		"node_tuple":          func(v map[string]any) { v["runtime"].(map[string]any)["node_sha256"] = strings.Repeat("a", 64) },
		"worker_tuple":        func(v map[string]any) { v["runtime"].(map[string]any)["worker_sha256"] = strings.Repeat("a", 64) },
		"runner_digest":       func(v map[string]any) { v["runtime"].(map[string]any)["runner_sha256"] = strings.Repeat("D", 64) },
		"evidence_digest":     func(v map[string]any) { v["runtime"].(map[string]any)["isolation_evidence_digest"] = "bad" },
		"disabled_extra":      func(v map[string]any) { v["status"] = "disabled" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			value := authorityTestDeclaration()
			mutate(value)
			if _, err := validateTeamCommandAuthority(authorityTestBytes(t, value), authorityTestBinding(), 1900000000000); err == nil {
				t.Fatal("invalid declaration accepted")
			}
		})
	}
	valid := authorityTestBytes(t, authorityTestDeclaration())
	for name, data := range map[string][]byte{
		"missing_bytes": nil, "oversize": bytes.Repeat([]byte{' '}, teamCommandAuthorityMaxBytes+1),
		"utf8": {0xff}, "array": []byte(`[]`), "null": []byte(`null`), "trailing": append(append([]byte{}, valid...), []byte(`{}`)...),
		"duplicate":         []byte(strings.Replace(string(valid), `"status":"released"`, `"status":"released","status":"released"`, 1)),
		"escaped_duplicate": []byte(strings.Replace(string(valid), `"status":"released"`, `"status":"released","sta\u0074us":"released"`, 1)),
		"nested_duplicate":  []byte(strings.Replace(string(valid), `"platform":"windows"`, `"platform":"windows","platform":"windows"`, 1)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := validateTeamCommandAuthority(data, authorityTestBinding(), 1900000000000); err == nil {
				t.Fatal("invalid raw JSON accepted")
			}
		})
	}
}

func authorityTestOperations() teamCommandAuthorityFileOperations {
	return teamCommandAuthorityFileOperations{func(string) error { return nil }, func(string) error { return nil }, os.Rename}
}

func TestTeamCommandAuthorityAtomicPublication(t *testing.T) {
	root := t.TempDir()
	target := filepath.Join(root, teamCommandAuthorityFileName)
	data := authorityTestBytes(t, authorityTestDeclaration())
	operations := authorityTestOperations()
	if err := publishTeamCommandAuthority(root, []byte(disabledTeamCommandAuthority), operations); err != nil {
		t.Fatal(err)
	}
	operations.replaceAtomic = func(from, to string) error {
		if filepath.Dir(from) != root || to != target {
			t.Fatal("publication escaped fixed root")
		}
		current, _ := os.ReadFile(target)
		if string(current) != disabledTeamCommandAuthority {
			t.Fatal("old authority changed before atomic replace")
		}
		return os.Rename(from, to)
	}
	if err := publishTeamCommandAuthority(root, data, operations); err != nil {
		t.Fatal(err)
	}
	current, err := os.ReadFile(target)
	if err != nil || !bytes.Equal(current, data) {
		t.Fatalf("readback err=%v", err)
	}
	operations.replaceAtomic = func(string, string) error { t.Fatal("same bytes should reuse existing file"); return nil }
	if err := publishTeamCommandAuthority(root, data, operations); err != nil {
		t.Fatal(err)
	}
	operations = authorityTestOperations()
	if err := publishTeamCommandAuthority(root, []byte(disabledTeamCommandAuthority), operations); err != nil {
		t.Fatal(err)
	}
	current, _ = os.ReadFile(target)
	if string(current) != disabledTeamCommandAuthority {
		t.Fatal("revocation did not replace release")
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatal("temporary files leaked")
	}
}

func TestTeamCommandAuthorityPublicationFailures(t *testing.T) {
	for _, kind := range []string{"path", "root_acl", "temporary_acl", "replace", "readback", "target_acl"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, teamCommandAuthorityFileName)
			if err := os.WriteFile(target, []byte(disabledTeamCommandAuthority), 0600); err != nil {
				t.Fatal(err)
			}
			operations := authorityTestOperations()
			denied := errors.New("offline fixture denied")
			if kind == "path" {
				operations.validatePath = func(string) error { return denied }
			}
			operations.verifyProtection = func(path string) error {
				if kind == "root_acl" && path == root || kind == "temporary_acl" && strings.HasPrefix(filepath.Base(path), ".team-command-authority-") || kind == "target_acl" && path == target {
					return denied
				}
				return nil
			}
			if kind == "replace" {
				operations.replaceAtomic = func(string, string) error { return denied }
			}
			if kind == "readback" {
				operations.replaceAtomic = func(from, to string) error { return os.WriteFile(to, []byte("wrong"), 0600) }
			}
			if err := publishTeamCommandAuthority(root, authorityTestBytes(t, authorityTestDeclaration()), operations); err == nil {
				t.Fatal("failure accepted")
			}
			current, err := os.ReadFile(target)
			if kind == "readback" || kind == "target_acl" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("failed new publication remains available")
				}
			} else if err != nil || string(current) != disabledTeamCommandAuthority {
				t.Fatal("failed atomic publication changed disabled predecessor")
			}
			entries, _ := os.ReadDir(root)
			for _, entry := range entries {
				if entry.Name() != teamCommandAuthorityFileName {
					t.Fatal("temporary file leaked")
				}
			}
		})
	}
}

func TestTeamCommandAuthorityProofBindsRawBytes(t *testing.T) {
	a := teamCommandAuthorityProof([]byte(disabledTeamCommandAuthority), "disabled")
	b := teamCommandAuthorityProof([]byte(strings.TrimSpace(disabledTeamCommandAuthority)), "disabled")
	if a == b || !strings.HasPrefix(a, "team command authority ok: status=disabled sha=") || strings.Contains(a, "\n") {
		t.Fatal("proof did not bind exact metadata bytes")
	}
}
