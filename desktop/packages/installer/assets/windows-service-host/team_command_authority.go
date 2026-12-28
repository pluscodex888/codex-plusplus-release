package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"unicode/utf8"
)

const teamCommandAuthorityFileName = "team-command-runtime-authority.json"
const embeddedTeamCommandAuthorityPath = "embedded/" + teamCommandAuthorityFileName
const teamCommandAuthorityMaxBytes = 32 * 1024
const disabledTeamCommandAuthority = "{\"schema\":\"team-command-runtime-authority/v1\",\"status\":\"disabled\"}\n"

// The binding is derived from the existing verified embedded resource manifest.
// It does not approve a tuple on the independently configured New API server.
type teamCommandAuthorityBinding struct {
	resourceSetSHA256 string
	nodeVersion       string
	nodeSHA256        string
	workerSHA256      string
}

var teamCommandAuthoritySHA = regexp.MustCompile(`^[0-9a-f]{64}$`)
var teamCommandAuthorityCandidate = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
var teamCommandAuthorityNodeVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func teamCommandAuthorityObject(decoder *json.Decoder, depth int) (map[string]any, error) {
	if depth > 1 {
		return nil, errors.New("team command authority nesting is invalid")
	}
	value := make(map[string]any)
	for decoder.More() {
		keyToken, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		key, ok := keyToken.(string)
		if !ok {
			return nil, errors.New("team command authority key is invalid")
		}
		if _, exists := value[key]; exists {
			return nil, errors.New("team command authority duplicate key")
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		if delimiter, nested := token.(json.Delim); nested {
			if delimiter != '{' {
				return nil, errors.New("team command authority value is invalid")
			}
			token, err = teamCommandAuthorityObject(decoder, depth+1)
			if err != nil {
				return nil, err
			}
		}
		value[key] = token
	}
	end, err := decoder.Token()
	if err != nil || end != json.Delim('}') {
		return nil, errors.New("team command authority object is incomplete")
	}
	return value, nil
}

func teamCommandAuthorityExact(value map[string]any, keys ...string) bool {
	if len(value) != len(keys) {
		return false
	}
	for _, key := range keys {
		if _, exists := value[key]; !exists {
			return false
		}
	}
	return true
}

func validateTeamCommandAuthority(data []byte, binding teamCommandAuthorityBinding, nowMillis int64) (string, error) {
	invalid := errors.New("team command runtime authority is invalid or unavailable")
	if len(data) == 0 || len(data) > teamCommandAuthorityMaxBytes || !utf8.Valid(data) {
		return "", invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	first, err := decoder.Token()
	if err != nil || first != json.Delim('{') {
		return "", invalid
	}
	value, err := teamCommandAuthorityObject(decoder, 0)
	if err != nil {
		return "", invalid
	}
	if _, err := decoder.Token(); err != io.EOF || value["schema"] != "team-command-runtime-authority/v1" {
		return "", invalid
	}
	if value["status"] == "disabled" && teamCommandAuthorityExact(value, "schema", "status") {
		return "disabled", nil
	}
	if !teamCommandAuthorityExact(value, "schema", "status", "runtime", "runner_profile", "resource_set_sha256", "valid_until_ms", "maintenance_protocol") ||
		value["maintenance_protocol"] != "inhibit-owner-cas/v1" ||
		value["status"] != "released" || value["runner_profile"] != "node-json-function/v1" {
		return "", invalid
	}
	expiry, ok := value["valid_until_ms"].(json.Number)
	if !ok {
		return "", invalid
	}
	until, err := expiry.Int64()
	if err != nil || until <= nowMillis || until > 9007199254740991 {
		return "", invalid
	}
	tuple, ok := value["runtime"].(map[string]any)
	if !ok || !teamCommandAuthorityExact(tuple, "platform", "candidate_id", "node_version", "node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest") || tuple["platform"] != "windows" {
		return "", invalid
	}
	text := func(key string) string { result, _ := tuple[key].(string); return result }
	if !teamCommandAuthorityCandidate.MatchString(text("candidate_id")) || !teamCommandAuthorityNodeVersion.MatchString(text("node_version")) {
		return "", invalid
	}
	for _, key := range []string{"node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest"} {
		if !teamCommandAuthoritySHA.MatchString(text(key)) {
			return "", invalid
		}
	}
	if !teamCommandAuthoritySHA.MatchString(binding.resourceSetSHA256) || value["resource_set_sha256"] != binding.resourceSetSHA256 ||
		text("node_version") != binding.nodeVersion || text("node_sha256") != binding.nodeSHA256 || text("worker_sha256") != binding.workerSHA256 {
		return "", invalid
	}
	return "released", nil
}

func teamCommandAuthorityProof(data []byte, status string) string {
	digest := sha256.Sum256(data)
	return fmt.Sprintf("team command authority ok: status=%s sha=%s", status, hex.EncodeToString(digest[:]))
}

type teamCommandAuthorityFileOperations struct {
	validatePath     func(string) error
	verifyProtection func(string) error
	replaceAtomic    func(string, string) error
}

func readTeamCommandAuthorityFile(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("team command authority target is not a bounded regular file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && int64(len(data)) > limit {
		err = errors.New("team command authority file exceeds the size bound")
	}
	return data, err
}

// Only the fixed optional command declaration is touched. The caller handles
// failures as command-capability diagnostics, never as ordinary service gates.
func publishTeamCommandAuthority(root string, data []byte, operations teamCommandAuthorityFileOperations) error {
	if !filepath.IsAbs(root) || filepath.Clean(root) != root || len(data) == 0 || len(data) > teamCommandAuthorityMaxBytes ||
		operations.validatePath == nil || operations.verifyProtection == nil || operations.replaceAtomic == nil {
		return errors.New("team command authority publication is unavailable")
	}
	target := filepath.Join(root, teamCommandAuthorityFileName)
	for _, path := range []string{root, target} {
		if err := operations.validatePath(path); err != nil {
			return err
		}
	}
	if err := operations.verifyProtection(root); err != nil {
		return err
	}
	read := func() ([]byte, error) { return readTeamCommandAuthorityFile(target, teamCommandAuthorityMaxBytes) }
	if existing, err := read(); err == nil && bytes.Equal(existing, data) {
		return operations.verifyProtection(target)
	}
	temporary, err := os.CreateTemp(root, ".team-command-authority-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := operations.verifyProtection(temporaryPath); err != nil {
		return err
	}
	if err := operations.validatePath(target); err != nil {
		return err
	}
	if err := operations.replaceAtomic(temporaryPath, target); err != nil {
		return err
	}
	written, err := read()
	if err == nil && !bytes.Equal(written, data) {
		err = errors.New("team command authority readback mismatch")
	}
	if err == nil {
		err = operations.verifyProtection(target)
	}
	if err != nil {
		// Do not leave a newly released declaration after failed readback/ACL.
		if pathErr := operations.validatePath(target); pathErr == nil {
			if removeErr := os.Remove(target); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return fmt.Errorf("%w; authority revocation failed: %v", err, removeErr)
			}
		}
	}
	return err
}
