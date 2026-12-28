package service

import (
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
)

const (
	teamTaskFileTool        = "verify_task_files"
	teamTaskFileSpecLimit   = 32768
	teamTaskFileLimit       = 65536
	teamTaskFileTotalLimit  = 131072
	teamTaskFileResultLimit = 262144
)

type teamTaskFile struct {
	FileID string `json:"file_id"`
	Path   string `json:"path"`
}
type teamTaskFileCheck struct {
	CheckID        string  `json:"check_id"`
	FileID         string  `json:"file_id"`
	Kind           string  `json:"kind"`
	ExpectedSHA256 *string `json:"expected_sha256,omitempty"`
	ExpectedText   *string `json:"expected_text,omitempty"`
}
type teamTaskFileCoverage struct {
	CoverageID string   `json:"coverage_id"`
	CheckIDs   []string `json:"check_ids"`
}
type teamTaskFileSpec struct {
	Schema   string                 `json:"schema"`
	Files    []teamTaskFile         `json:"files"`
	Checks   []teamTaskFileCheck    `json:"checks"`
	Coverage []teamTaskFileCoverage `json:"coverage"`
}
type teamTaskFileAuthority struct {
	TaskID       string   `json:"task_id"`
	AcceptanceID string   `json:"acceptance_id"`
	CoverageID   string   `json:"coverage_id"`
	CheckIDs     []string `json:"check_ids"`
}
type teamTaskFileSource struct {
	FileID            string `json:"file_id"`
	Path              string `json:"path"`
	SourceArtifactRef string `json:"source_artifact_ref"`
	SourceOperationID string `json:"source_operation_id"`
	SourceSHA256      string `json:"source_sha256"`
}
type teamTaskFilePolicy struct {
	Schema           string                        `json:"schema"`
	Authority        string                        `json:"authority"`
	Mode             string                        `json:"mode"`
	ProjectID        string                        `json:"project_id"`
	RunID            string                        `json:"run_id"`
	TaskID           string                        `json:"task_id"`
	PlanVersion      int64                         `json:"plan_version"`
	WorkspaceEpoch   string                        `json:"workspace_epoch"`
	InputSnapshotID  string                        `json:"input_snapshot_id"`
	SpecOrigin       teamImageVerificationOrigin   `json:"spec_origin"`
	Spec             teamImageVerificationSpecFile `json:"spec"`
	Target           teamImageVerificationTarget   `json:"target"`
	Files            []teamTaskFileSource          `json:"files"`
	SourceCoverage   []teamTaskFileAuthority       `json:"source_coverage"`
	ReviewerCoverage []teamTaskFileAuthority       `json:"reviewer_coverage"`
}
type teamTaskFileArgs struct {
	PolicyDigest string `json:"policy_digest"`
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	SubmissionID string `json:"submission_id"`
}
type teamTaskFileBinding struct {
	Schema           string                      `json:"schema"`
	OperationID      string                      `json:"operation_id"`
	OperationKey     string                      `json:"operation_key"`
	GrantID          string                      `json:"grant_id"`
	ProjectID        string                      `json:"project_id"`
	RunID            string                      `json:"run_id"`
	TaskID           string                      `json:"task_id"`
	ClientInstanceID string                      `json:"client_instance_id"`
	WorkspaceID      string                      `json:"workspace_id"`
	WorkspaceEpoch   string                      `json:"workspace_epoch"`
	PlanVersion      int64                       `json:"plan_version"`
	WorkerEpoch      int64                       `json:"worker_epoch"`
	InputSnapshotID  string                      `json:"input_snapshot_id"`
	BundleDigest     string                      `json:"bundle_digest"`
	PolicyDigest     string                      `json:"policy_digest"`
	SpecSHA256       string                      `json:"spec_sha256"`
	Target           teamImageVerificationTarget `json:"target"`
	Files            []teamTaskFileSource        `json:"files"`
	SourceCoverage   []teamTaskFileAuthority     `json:"source_coverage"`
	ReviewerCoverage []teamTaskFileAuthority     `json:"reviewer_coverage"`
}
type teamTaskFileObservation struct {
	FileID    string  `json:"file_id"`
	Path      string  `json:"path"`
	State     string  `json:"state"`
	RawBase64 *string `json:"raw_base64,omitempty"`
	ByteCount *int64  `json:"byte_count,omitempty"`
	SHA256    *string `json:"sha256,omitempty"`
	ErrorCode *string `json:"error_code,omitempty"`
}
type teamTaskFileCheckResult struct {
	CheckID string `json:"check_id"`
	Status  string `json:"status"`
}
type teamTaskFileFacts struct {
	Schema        string                    `json:"schema"`
	OperationID   string                    `json:"operation_id"`
	BindingDigest string                    `json:"binding_digest"`
	PolicyDigest  string                    `json:"policy_digest"`
	SpecSHA256    string                    `json:"spec_sha256"`
	Files         []teamTaskFileObservation `json:"files"`
	Checks        []teamTaskFileCheckResult `json:"checks"`
	Status        string                    `json:"status"`
}

func teamTaskFileInvalid() error {
	return teamProtocolError("team_task_file_invalid", 409, "fixed file verification does not match its frozen authority")
}

// Standard Go struct decoding accepts case aliases. Compare the supplied keys
// with the exact serialized shape as well; no null or duplicate representation
// may gain different meaning on the two clients. Numeric validation is shared.
func decodeTeamTaskFileJSON(raw []byte, out any) error {
	if _, err := TeamJSONDigest(raw); err != nil {
		return teamTaskFileInvalid()
	}
	if !utf8.Valid(raw) || decodeTeamVerificationJSON(raw, out) != nil {
		return teamTaskFileInvalid()
	}
	canonical, err := common.Marshal(out)
	if err != nil {
		return err
	}
	var supplied, expected any
	if common.Unmarshal(raw, &supplied) != nil || common.Unmarshal(canonical, &expected) != nil || !teamTaskFileJSONShape(supplied, expected) {
		return teamTaskFileInvalid()
	}
	return nil
}

func teamTaskFileJSONShape(value, expected any) bool {
	if value == nil {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		e, ok := expected.(map[string]any)
		if !ok {
			return false
		}
		for key, item := range v {
			target, exists := e[key]
			if !exists || !teamTaskFileJSONShape(item, target) {
				return false
			}
		}
	case []any:
		e, ok := expected.([]any)
		if !ok || len(e) != len(v) {
			return false
		}
		for i := range v {
			if !teamTaskFileJSONShape(v[i], e[i]) {
				return false
			}
		}
	}
	return true
}

func parseTeamTaskFileSpec(raw []byte) (*teamTaskFileSpec, error) {
	var spec teamTaskFileSpec
	if len(raw) > teamTaskFileSpecLimit || decodeTeamTaskFileJSON(raw, &spec) != nil || spec.Schema != "team-task-file-spec/v1" || len(spec.Files) < 1 || len(spec.Files) > 8 || len(spec.Checks) < 1 || len(spec.Checks) > 32 || len(spec.Coverage) < 1 || len(spec.Coverage) > 32 {
		return nil, teamTaskFileInvalid()
	}
	files, paths, checks, coverage := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	usedFiles := map[string]bool{}
	for _, file := range spec.Files {
		if !validTeamIdentifier(file.FileID) || !validTeamVerificationPath(file.Path) || files[file.FileID] || paths[strings.ToLower(file.Path)] {
			return nil, teamTaskFileInvalid()
		}
		files[file.FileID], paths[strings.ToLower(file.Path)] = true, true
	}
	for _, check := range spec.Checks {
		if !validTeamIdentifier(check.CheckID) || checks[check.CheckID] || !files[check.FileID] {
			return nil, teamTaskFileInvalid()
		}
		checks[check.CheckID] = true
		usedFiles[check.FileID] = true
		switch check.Kind {
		case "sha256":
			if check.ExpectedSHA256 == nil || !teamSHA256Digest(*check.ExpectedSHA256) || check.ExpectedText != nil {
				return nil, teamTaskFileInvalid()
			}
		case "utf8_exact", "utf8_contains":
			if check.ExpectedText == nil || check.ExpectedSHA256 != nil || !utf8.ValidString(*check.ExpectedText) || len(*check.ExpectedText) > teamTaskFileSpecLimit || check.Kind == "utf8_contains" && *check.ExpectedText == "" {
				return nil, teamTaskFileInvalid()
			}
		default:
			return nil, teamTaskFileInvalid()
		}
	}
	if len(usedFiles) != len(files) {
		return nil, teamTaskFileInvalid()
	}
	for _, item := range spec.Coverage {
		if !validTeamIdentifier(item.CoverageID) || coverage[item.CoverageID] || len(item.CheckIDs) < 1 || len(item.CheckIDs) > 32 {
			return nil, teamTaskFileInvalid()
		}
		coverage[item.CoverageID] = true
		seen := map[string]bool{}
		for _, id := range item.CheckIDs {
			if !checks[id] || seen[id] {
				return nil, teamTaskFileInvalid()
			}
			seen[id] = true
		}
	}
	return &spec, nil
}

func parseTeamTaskFileArgs(raw []byte) (*teamTaskFileArgs, error) {
	var args teamTaskFileArgs
	if len(raw) > 4096 || decodeTeamTaskFileJSON(raw, &args) != nil || !teamSHA256Digest(args.PolicyDigest) || !teamSHA256Digest(args.SpecSHA256) || !validTeamVerificationPath(args.SpecPath) || !strings.HasSuffix(args.SpecPath, ".json") || !teamDocumentRegistryControlID(args.SubmissionID) {
		return nil, teamTaskFileInvalid()
	}
	return &args, nil
}

func hasTeamTaskFileCapability(raw []byte) bool {
	var fields map[string]json.RawMessage
	if common.ValidateJSONNoDuplicateObjectKeys(raw) != nil || common.Unmarshal(raw, &fields) != nil {
		return false
	}
	var c struct {
		Schema            string   `json:"schema"`
		Policy            string   `json:"policy"`
		ReadOnly          bool     `json:"read_only"`
		Kinds             []string `json:"kinds"`
		MaxSpecBytes      int      `json:"max_spec_bytes"`
		MaxFiles          int      `json:"max_files"`
		MaxChecks         int      `json:"max_checks"`
		MaxFileBytes      int      `json:"max_file_bytes"`
		MaxTotalFileBytes int      `json:"max_total_file_bytes"`
		MaxResultBytes    int      `json:"max_result_bytes"`
	}
	return decodeTeamTaskFileJSON(fields["task_file_verification"], &c) == nil && c.Schema == "team-task-file-verification/v1" && c.Policy == "team-task-file-policy/v1" && c.ReadOnly && sameTeamImageCheckSet(c.Kinds, []string{"sha256", "utf8_exact", "utf8_contains"}) && c.MaxSpecBytes == teamTaskFileSpecLimit && c.MaxFiles == 8 && c.MaxChecks == 32 && c.MaxFileBytes == teamTaskFileLimit && c.MaxTotalFileBytes == teamTaskFileTotalLimit && c.MaxResultBytes == teamTaskFileResultLimit
}
