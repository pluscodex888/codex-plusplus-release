package service

import (
	"encoding/base64"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Evaluate all files and checks. A caller's boolean never authorizes acceptance.
func evaluateTeamTaskFileVerification(spec teamTaskFileSpec, sources []teamTaskFileSource, files []teamTaskFileObservation) ([]teamTaskFileCheckResult, string, error) {
	if len(files) != len(spec.Files) || len(sources) != len(spec.Files) {
		return nil, "", teamTaskFileInvalid()
	}
	data := map[string][]byte{}
	present := map[string]bool{}
	sourceMatches := map[string]bool{}
	total := 0
	for i, file := range files {
		if file.FileID != spec.Files[i].FileID || file.Path != spec.Files[i].Path || sources[i].FileID != file.FileID || sources[i].Path != file.Path {
			return nil, "", teamTaskFileInvalid()
		}
		switch file.State {
		case "loaded":
			if file.RawBase64 == nil || file.ByteCount == nil || file.SHA256 == nil || file.ErrorCode != nil || *file.ByteCount < 0 || *file.ByteCount > teamTaskFileLimit || len(*file.RawBase64) > base64.StdEncoding.EncodedLen(teamTaskFileLimit) {
				return nil, "", teamTaskFileInvalid()
			}
			raw, err := base64.StdEncoding.Strict().DecodeString(*file.RawBase64)
			if err != nil || base64.StdEncoding.EncodeToString(raw) != *file.RawBase64 || int64(len(raw)) != *file.ByteCount || TeamBytesDigest(raw) != *file.SHA256 {
				return nil, "", teamTaskFileInvalid()
			}
			total += len(raw)
			if total > teamTaskFileTotalLimit {
				return nil, "", teamTaskFileInvalid()
			}
			data[file.FileID], present[file.FileID], sourceMatches[file.FileID] = raw, true, *file.SHA256 == sources[i].SourceSHA256
		case "missing", "too_large":
			if file.RawBase64 != nil || file.ByteCount != nil || file.SHA256 != nil || file.ErrorCode == nil || *file.ErrorCode != "file_"+file.State {
				return nil, "", teamTaskFileInvalid()
			}
		default:
			return nil, "", teamTaskFileInvalid()
		}
	}
	status := "pass"
	results := make([]teamTaskFileCheckResult, 0, len(spec.Checks))
	for _, check := range spec.Checks {
		raw := data[check.FileID]
		pass := present[check.FileID] && sourceMatches[check.FileID]
		switch check.Kind {
		case "sha256":
			pass = pass && TeamBytesDigest(raw) == *check.ExpectedSHA256
		case "utf8_exact":
			pass = pass && utf8.Valid(raw) && string(raw) == *check.ExpectedText
		case "utf8_contains":
			pass = pass && utf8.Valid(raw) && strings.Contains(string(raw), *check.ExpectedText)
		default:
			return nil, "", teamTaskFileInvalid()
		}
		outcome := "pass"
		if !pass {
			outcome, status = "fail", "fail"
		}
		results = append(results, teamTaskFileCheckResult{CheckID: check.CheckID, Status: outcome})
	}
	return results, status, nil
}

func validateTeamTaskFileOperation(tx *gorm.DB, op model.TeamToolOperation, raw []byte, state string) (*teamTaskFileFacts, error) {
	binding, policy, spec, _, err := readTeamTaskFileOperation(tx, op)
	if err != nil {
		return nil, err
	}
	if len(raw) > teamTaskFileResultLimit {
		return nil, teamTaskFileInvalid()
	}
	if state != "completed" {
		if !teamStringContains([]string{"failed", "unknown", "canceled"}, state) {
			return nil, teamTaskFileInvalid()
		}
		var failure struct {
			Success   *bool  `json:"success"`
			ErrorCode string `json:"error_code"`
		}
		if decodeTeamTaskFileJSON(raw, &failure) != nil || failure.Success == nil || *failure.Success || !teamStringContains([]string{"canceled", "root_changed", "file_changed", "read_failed", "budget_exceeded", "execution_unknown"}, failure.ErrorCode) {
			return nil, teamTaskFileInvalid()
		}
		return nil, nil
	}
	return validateTeamTaskFileFacts(*binding, *policy, *spec, op.VerificationBindingDigest, raw)
}

func validateTeamTaskFileFacts(binding teamTaskFileBinding, policy teamTaskFilePolicy, spec teamTaskFileSpec, bindingDigest string, raw []byte) (*teamTaskFileFacts, error) {
	var result struct {
		Success bool              `json:"success"`
		Facts   teamTaskFileFacts `json:"facts"`
	}
	if len(raw) > teamTaskFileResultLimit || decodeTeamTaskFileJSON(raw, &result) != nil || !result.Success {
		return nil, teamTaskFileInvalid()
	}
	facts := result.Facts
	if facts.Schema != "team-task-file-verification/v1" || facts.OperationID != binding.OperationID || facts.BindingDigest != bindingDigest || facts.PolicyDigest != binding.PolicyDigest || facts.SpecSHA256 != policy.Spec.SHA256 {
		return nil, teamTaskFileInvalid()
	}
	checks, status, err := evaluateTeamTaskFileVerification(spec, binding.Files, facts.Files)
	if err != nil {
		return nil, err
	}
	if status != facts.Status || len(checks) != len(facts.Checks) {
		return nil, teamTaskFileInvalid()
	}
	for i := range checks {
		if checks[i] != facts.Checks[i] {
			return nil, teamTaskFileInvalid()
		}
	}
	return &facts, nil
}

func deriveTeamTaskFileAcceptance(tx *gorm.DB, op model.TeamToolOperation, targetTaskID string) (string, []string, error) {
	if op.State != "completed" {
		return "", nil, nil
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return "", nil, teamTaskFileInvalid()
	}
	facts, err := validateTeamTaskFileOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil {
		return "", nil, err
	}
	var binding teamTaskFileBinding
	if common.Unmarshal([]byte(*op.VerificationBindingJSON), &binding) != nil {
		return "", nil, teamTaskFileInvalid()
	}
	coverage := []teamTaskFileAuthority{}
	if targetTaskID == binding.Target.TaskID {
		coverage = binding.SourceCoverage
	} else if targetTaskID == binding.TaskID {
		coverage = binding.ReviewerCoverage
	}
	ids := []string{}
	status := "pass"
	byCheck := map[string]string{}
	for _, check := range facts.Checks {
		byCheck[check.CheckID] = check.Status
	}
	for _, rule := range coverage {
		if rule.TaskID != targetTaskID {
			return "", nil, teamTaskFileInvalid()
		}
		for _, id := range rule.CheckIDs {
			if byCheck[id] != "pass" {
				status = "fail"
			}
		}
		ids = append(ids, rule.AcceptanceID)
	}
	if len(ids) == 0 {
		return "", nil, nil
	}
	return status, ids, nil
}

// Existing untyped execution records retain their historical interpretation.
// Only this new tool derives task-qualified authority at each acceptance point.
func teamTaskFileFactForTarget(tx *gorm.DB, fact TeamRoleEvidenceFact, target string) (TeamRoleEvidenceFact, error) {
	if !fact.TaskFileVerification {
		return fact, nil
	}
	if fact.Kind != "tool_result" || !strings.HasPrefix(fact.Ref, "operation:") {
		return fact, teamTaskFileInvalid()
	}
	var op model.TeamToolOperation
	if err := tx.Where("id = ? AND task_id = ?", strings.TrimPrefix(fact.Ref, "operation:"), fact.TaskID).First(&op).Error; err != nil {
		return fact, err
	}
	if op.ToolName != teamTaskFileTool {
		return fact, nil
	}
	if fact.Digest != op.ResultDigest {
		return fact, teamTaskFileInvalid()
	}
	var err error
	fact.TestOutcome, fact.AcceptanceIDs, err = deriveTeamTaskFileAcceptance(tx, op, target)
	return fact, err
}
