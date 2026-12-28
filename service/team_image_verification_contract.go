package service

import (
	"bytes"
	"encoding/json"
	"math/big"
	"strconv"
	"strings"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
)

const (
	teamImageVerificationTool        = "verify_image_assets"
	teamImageVerificationSpecLimit   = 64 * 1024
	teamImageVerificationResultLimit = 256 * 1024
	teamImageVerificationAssetLimit  = 32
	teamImageVerificationCheckLimit  = 128
	teamImageVerificationTotalBytes  = 256 * 1024 * 1024
	teamImageVerificationTotalPixels = 64 * 1024 * 1024
)

type teamImageVerificationArgs struct {
	SpecPath     string `json:"spec_path"`
	SpecSHA256   string `json:"spec_sha256"`
	SubmissionID string `json:"submission_id"`
}
type teamImageVerificationAsset struct {
	AssetID string `json:"asset_id"`
	Path    string `json:"path"`
}
type teamImageVerificationCheck struct {
	CheckID  string          `json:"check_id"`
	AssetID  string          `json:"asset_id"`
	Kind     string          `json:"kind"`
	Expected json.RawMessage `json:"expected"`
}
type teamImageVerificationCoverage struct {
	AcceptanceID string   `json:"acceptance_id"`
	Kind         string   `json:"kind"`
	CheckIDs     []string `json:"check_ids"`
}
type teamImageVerificationSpec struct {
	Schema      string                          `json:"schema"`
	AssetList   []teamImageVerificationAsset    `json:"asset_list"`
	Checks      []teamImageVerificationCheck    `json:"checks"`
	Coverage    []teamImageVerificationCoverage `json:"coverage"`
	VisualScope *dto.TeamVisualProtectionScope  `json:"visual_scope,omitempty"`
}
type teamImageVerificationOrigin struct {
	InputKey         string `json:"input_key"`
	InputRef         string `json:"input_ref"`
	ContextReceiptID string `json:"context_receipt_id"`
}
type teamImageVerificationSpecFile struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Body   string `json:"body"`
}
type teamImageVerificationTarget struct {
	TaskID             string `json:"task_id"`
	SubmissionID       string `json:"submission_id"`
	ResultDigest       string `json:"result_digest"`
	SourceBundleDigest string `json:"source_bundle_digest"`
}
type teamImageVerificationArtifact struct {
	AssetID     string `json:"asset_id"`
	Path        string `json:"path"`
	SHA256      string `json:"sha256"`
	EvidenceRef string `json:"evidence_ref"`
}
type teamImageVerificationBinding struct {
	Schema          string                          `json:"schema"`
	Authority       string                          `json:"authority"`
	Mode            string                          `json:"mode"`
	RunID           string                          `json:"run_id"`
	TaskID          string                          `json:"task_id"`
	PlanVersion     int64                           `json:"plan_version"`
	WorkspaceEpoch  string                          `json:"workspace_epoch"`
	InputSnapshotID string                          `json:"input_snapshot_id"`
	SpecOrigin      teamImageVerificationOrigin     `json:"spec_origin"`
	Spec            teamImageVerificationSpecFile   `json:"spec"`
	Target          teamImageVerificationTarget     `json:"target"`
	CoverageIDs     []string                        `json:"coverage_ids"`
	Artifacts       []teamImageVerificationArtifact `json:"artifacts"`
}
type teamImageVerificationFileResult struct {
	AssetID    string          `json:"asset_id"`
	Path       string          `json:"path"`
	Status     string          `json:"status"`
	ReasonCode string          `json:"reason_code"`
	Observed   json.RawMessage `json:"observed"`
}
type teamImageVerificationCheckResult struct {
	CheckID    string          `json:"check_id"`
	AssetID    string          `json:"asset_id"`
	Kind       string          `json:"kind"`
	Expected   json.RawMessage `json:"expected"`
	Actual     json.RawMessage `json:"actual"`
	Status     string          `json:"status"`
	ReasonCode string          `json:"reason_code"`
}
type teamImageVerificationFacts struct {
	Schema        string                             `json:"schema"`
	BindingDigest string                             `json:"binding_digest"`
	SpecPath      string                             `json:"spec_path"`
	SpecSHA256    string                             `json:"spec_sha256"`
	SubmissionID  string                             `json:"submission_id"`
	CoverageIDs   []string                           `json:"coverage_ids"`
	Files         []teamImageVerificationFileResult  `json:"files"`
	Checks        []teamImageVerificationCheckResult `json:"checks"`
	Status        string                             `json:"status"`
}

func teamImageVerificationInvalid() error {
	return teamProtocolError("team_image_verification_invalid", 409, "image verification does not match its frozen specification")
}

// JSON numeric syntax does not change the mathematical integer contract. Keep
// original bytes for SHA; normalize only the independent validation view.
func normalizeTeamVerificationJSON(raw []byte) ([]byte, error) {
	if !json.Valid(raw) || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return nil, teamImageVerificationInvalid()
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var value any
	if decoder.Decode(&value) != nil {
		return nil, teamImageVerificationInvalid()
	}
	var walk func(any) (any, bool)
	walk = func(v any) (any, bool) {
		switch x := v.(type) {
		case json.Number:
			if len(x) > 128 {
				return nil, false
			}
			if i := strings.IndexAny(string(x), "eE"); i >= 0 {
				exponent, err := strconv.ParseInt(string(x)[i+1:], 10, 16)
				if err != nil || exponent < -64 || exponent > 64 {
					return nil, false
				}
			}
			n, ok := new(big.Rat).SetString(string(x))
			if !ok || !n.IsInt() || !n.Num().IsInt64() || n.Num().Int64() > 9007199254740991 || n.Num().Int64() < -9007199254740991 {
				return nil, false
			}
			return json.Number(n.Num().String()), true
		case map[string]any:
			for k, item := range x {
				normalized, ok := walk(item)
				if !ok {
					return nil, false
				}
				x[k] = normalized
			}
		case []any:
			for i, item := range x {
				normalized, ok := walk(item)
				if !ok {
					return nil, false
				}
				x[i] = normalized
			}
		}
		return v, true
	}
	normalized, ok := walk(value)
	if !ok {
		return nil, teamImageVerificationInvalid()
	}
	return common.Marshal(normalized)
}

func decodeTeamVerificationJSON(raw []byte, out any) error {
	normalized, err := normalizeTeamVerificationJSON(raw)
	if err != nil {
		return err
	}
	if common.DecodeJsonStrict(normalized, out) != nil {
		return teamImageVerificationInvalid()
	}
	return nil
}

// New verification tools use the common Windows/Linux safe subset. Do not
// retroactively change the accepted paths of older tools.
func validTeamVerificationPath(p string) bool {
	if !validTeamImageOperationPath(p) || strings.ContainsAny(p, "<>\"|") {
		return false
	}
	for _, ch := range p {
		if unicode.IsControl(ch) {
			return false
		}
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return false
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}

func parseTeamImageVerificationArgs(raw []byte) (*teamImageVerificationArgs, error) {
	var a teamImageVerificationArgs
	if decodeTeamVerificationJSON(raw, &a) != nil || !validTeamVerificationPath(a.SpecPath) || !teamSHA256Digest(a.SpecSHA256) || !validTeamIdentifier(a.SubmissionID) {
		return nil, teamImageVerificationInvalid()
	}
	return &a, nil
}

func teamVerificationRuleValue(kind string, raw []byte) (map[string]any, error) {
	normalized, err := normalizeTeamVerificationJSON(raw)
	if err != nil {
		return nil, err
	}
	var v map[string]any
	if common.Unmarshal(normalized, &v) != nil || v == nil {
		return nil, teamImageVerificationInvalid()
	}
	integer := func(key string, max int64) bool { n, ok := v[key].(float64); return ok && n >= 1 && n <= float64(max) }
	ok := false
	switch kind {
	case "dimensions":
		ok = len(v) == 2 && integer("width", 16384) && integer("height", 16384) && v["width"].(float64)*v["height"].(float64) <= 16*1024*1024
	case "mime":
		ok = len(v) == 1 && (v["mime_type"] == "image/png" || v["mime_type"] == "image/jpeg")
	case "max_bytes":
		ok = len(v) == 1 && integer("max_bytes", 64*1024*1024)
	case "alpha":
		ok = len(v) == 1 && (v["mode"] == "opaque" || v["mode"] == "has_transparency")
	}
	if !ok {
		return nil, teamImageVerificationInvalid()
	}
	return v, nil
}

func parseTeamImageVerificationSpec(raw []byte) (*teamImageVerificationSpec, error) {
	var s teamImageVerificationSpec
	if len(raw) > teamImageVerificationSpecLimit || decodeTeamVerificationJSON(raw, &s) != nil || len(s.AssetList) == 0 || len(s.AssetList) > teamImageVerificationAssetLimit || len(s.Checks) == 0 || len(s.Checks) > teamImageVerificationCheckLimit || len(s.Coverage) == 0 || len(s.Coverage) > teamImageVerificationCheckLimit {
		return nil, teamImageVerificationInvalid()
	}
	if err := validateTeamVisualSpecVersion(raw, &s); err != nil {
		return nil, err
	}
	assets, paths, checks, usedAssets, coverageIDs, coveredChecks := map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, a := range s.AssetList {
		key := strings.ToLower(a.Path)
		if !validTeamIdentifier(a.AssetID) || !validTeamVerificationPath(a.Path) || assets[a.AssetID] || paths[key] {
			return nil, teamImageVerificationInvalid()
		}
		assets[a.AssetID], paths[key] = true, true
	}
	for _, c := range s.Checks {
		if !validTeamIdentifier(c.CheckID) || checks[c.CheckID] || !assets[c.AssetID] {
			return nil, teamImageVerificationInvalid()
		}
		if _, err := teamVerificationRuleValue(c.Kind, c.Expected); err != nil {
			return nil, err
		}
		checks[c.CheckID], usedAssets[c.AssetID] = true, true
	}
	for _, c := range s.Coverage {
		if !validTeamIdentifier(c.AcceptanceID) || coverageIDs[c.AcceptanceID] || c.Kind != "machine_image_v1" || len(c.CheckIDs) == 0 || len(c.CheckIDs) > teamImageVerificationCheckLimit {
			return nil, teamImageVerificationInvalid()
		}
		coverageIDs[c.AcceptanceID] = true
		seen := map[string]bool{}
		for _, id := range c.CheckIDs {
			if !checks[id] || seen[id] {
				return nil, teamImageVerificationInvalid()
			}
			seen[id], coveredChecks[id] = true, true
		}
	}
	if len(usedAssets) != len(assets) || len(coveredChecks) != len(checks) {
		return nil, teamImageVerificationInvalid()
	}
	return &s, nil
}

func parseTeamImageVerificationBinding(raw []byte) (*teamImageVerificationBinding, *teamImageVerificationSpec, error) {
	var b teamImageVerificationBinding
	if decodeTeamVerificationJSON(raw, &b) != nil || b.Schema != "team-image-verification-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "review" || !validTeamIdentifier(b.RunID) || !validTeamIdentifier(b.TaskID) || b.PlanVersion < 1 || !validTeamIdentifier(b.WorkspaceEpoch) || !validTeamIdentifier(b.InputSnapshotID) || !validTeamIdentifier(b.SpecOrigin.ContextReceiptID) || !teamStringContains([]string{"asset_specification", "visual_specification", "asset_manifest"}, b.SpecOrigin.InputKey) || !validTeamVerificationPath(b.Spec.Path) || b.SpecOrigin.InputRef != "file:"+b.Spec.Path || b.Spec.SHA256 != TeamBytesDigest([]byte(b.Spec.Body)) || !validTeamIdentifier(b.Target.TaskID) || !validTeamIdentifier(b.Target.SubmissionID) || !teamSHA256Digest(b.Target.ResultDigest) || !teamSHA256Digest(b.Target.SourceBundleDigest) {
		return nil, nil, teamImageVerificationInvalid()
	}
	s, err := parseTeamImageVerificationSpec([]byte(b.Spec.Body))
	if err != nil {
		return nil, nil, err
	}
	if len(b.Artifacts) != len(s.AssetList) || len(b.CoverageIDs) != len(s.Coverage) {
		return nil, nil, teamImageVerificationInvalid()
	}
	for i, a := range s.AssetList {
		artifact := b.Artifacts[i]
		if artifact.AssetID != a.AssetID || artifact.Path != a.Path || !teamSHA256Digest(artifact.SHA256) || artifact.EvidenceRef == "" {
			return nil, nil, teamImageVerificationInvalid()
		}
	}
	for i, c := range s.Coverage {
		if c.AcceptanceID != b.CoverageIDs[i] {
			return nil, nil, teamImageVerificationInvalid()
		}
	}
	return &b, s, nil
}

func teamVerificationReasonStatus(reason string) string {
	switch reason {
	case "ok":
		return "pass"
	case "rule_mismatch":
		return "fail"
	case "spec_missing", "spec_changed", "asset_missing", "asset_changed", "access_denied", "budget_exceeded":
		return "blocked"
	case "unsupported_format", "decode_failed", "source_changed", "not_checked":
		return "inconclusive"
	}
	return ""
}

func teamVerificationAggregate(current, next string) string {
	rank := map[string]int{"pass": 0, "inconclusive": 1, "blocked": 2, "fail": 3}
	if rank[next] > rank[current] {
		return next
	}
	return current
}

func equalTeamVerificationJSON(a, b []byte) bool {
	x, err := normalizeTeamVerificationJSON(a)
	if err != nil {
		return false
	}
	y, err := normalizeTeamVerificationJSON(b)
	return err == nil && bytes.Equal(x, y)
}

// This validates/recomputes evidence, not semantic task acceptance.
// This fact validator does not synthesize TestOutcome. A separate authority
// check must match the accepted plan's typed machine-only rules first.
func validateTeamImageVerificationFacts(bindingRaw, raw []byte) (json.RawMessage, error) {
	invalid := teamImageVerificationInvalid()
	b, spec, err := parseTeamImageVerificationBinding(bindingRaw)
	if err != nil {
		return nil, err
	}
	var result struct {
		Success bool            `json:"success"`
		Facts   json.RawMessage `json:"facts"`
	}
	if len(raw) > teamImageVerificationResultLimit || decodeTeamVerificationJSON(raw, &result) != nil || !result.Success {
		return nil, invalid
	}
	var f teamImageVerificationFacts
	if decodeTeamVerificationJSON(result.Facts, &f) != nil || f.Schema != "team-image-verification/v1" || f.BindingDigest != TeamBytesDigest(bindingRaw) || f.SpecPath != b.Spec.Path || f.SpecSHA256 != b.Spec.SHA256 || f.SubmissionID != b.Target.SubmissionID || len(f.CoverageIDs) != len(b.CoverageIDs) || len(f.Files) != len(spec.AssetList) || len(f.Checks) != len(spec.Checks) {
		return nil, invalid
	}
	for i, id := range b.CoverageIDs {
		if f.CoverageIDs[i] != id {
			return nil, invalid
		}
	}
	if err = validateTeamImageMeasurements(spec, b.Artifacts, f.Files, f.Checks, f.Status); err != nil {
		return nil, err
	}
	return append(json.RawMessage(nil), result.Facts...), nil
}

// The measurement calculation has no submission or role authority. Review and
// self-check validate their distinct frozen contracts before sharing it.
func validateTeamImageMeasurements(spec *teamImageVerificationSpec, artifacts []teamImageVerificationArtifact, fileResults []teamImageVerificationFileResult, checkResults []teamImageVerificationCheckResult, status string) error {
	invalid := teamImageVerificationInvalid()
	if spec == nil || len(artifacts) != len(spec.AssetList) || len(fileResults) != len(spec.AssetList) || len(checkResults) != len(spec.Checks) {
		return invalid
	}
	files := map[string]teamImageVerificationFileResult{}
	measured := map[string]teamImageOperationFile{}
	var totalBytes, totalPixels int64
	aggregate := "pass"
	globalSpecReason := ""
	for i, file := range fileResults {
		a := spec.AssetList[i]
		if file.AssetID != a.AssetID || file.Path != a.Path || teamVerificationReasonStatus(file.ReasonCode) == "" || teamVerificationReasonStatus(file.ReasonCode) != file.Status || file.Status == "fail" || len(file.Observed) == 0 {
			return invalid
		}
		if file.ReasonCode == "spec_missing" || file.ReasonCode == "spec_changed" {
			if globalSpecReason != "" && globalSpecReason != file.ReasonCode {
				return invalid
			}
			globalSpecReason = file.ReasonCode
		}
		if !bytes.Equal(bytes.TrimSpace(file.Observed), []byte("null")) {
			var observed teamImageOperationFile
			normalized, e := normalizeTeamVerificationJSON(file.Observed)
			if e != nil || common.DecodeJsonStrict(normalized, &observed) != nil || !validateTeamImageOperationFile(normalized, observed, false) || observed.Path != a.Path || file.Status != "pass" && file.ReasonCode != "asset_changed" {
				return invalid
			}
			if (observed.SHA256 == artifacts[i].SHA256) != (file.Status == "pass") {
				return invalid
			}
			measured[file.AssetID] = observed
			totalBytes += observed.SizeBytes
			totalPixels += int64(observed.Width) * int64(observed.Height)
		} else if file.Status == "pass" {
			return invalid
		}
		files[file.AssetID] = file
		aggregate = teamVerificationAggregate(aggregate, file.Status)
	}
	if totalBytes > teamImageVerificationTotalBytes || totalPixels > teamImageVerificationTotalPixels {
		return invalid
	}
	if globalSpecReason != "" {
		for _, file := range fileResults {
			if file.ReasonCode != globalSpecReason {
				return invalid
			}
		}
	}
	for i, check := range checkResults {
		c := spec.Checks[i]
		file := files[c.AssetID]
		if check.CheckID != c.CheckID || check.AssetID != c.AssetID || check.Kind != c.Kind || !equalTeamVerificationJSON(check.Expected, c.Expected) || len(check.Actual) == 0 {
			return invalid
		}
		status, reason := file.Status, file.ReasonCode
		if status == "pass" {
			observed := measured[c.AssetID]
			actual := map[string]any{}
			switch c.Kind {
			case "dimensions":
				actual["width"], actual["height"] = observed.Width, observed.Height
			case "mime":
				actual["mime_type"] = observed.MimeType
			case "max_bytes":
				actual["max_bytes"] = observed.SizeBytes
			case "alpha":
				mode := "opaque"
				if observed.HasTransparency {
					mode = "has_transparency"
				}
				actual["mode"] = mode
			}
			actualRaw, _ := common.Marshal(actual)
			if !equalTeamVerificationJSON(actualRaw, check.Actual) {
				return invalid
			}
			passed := equalTeamVerificationJSON(actualRaw, c.Expected)
			if c.Kind == "max_bytes" {
				expected, _ := teamVerificationRuleValue(c.Kind, c.Expected)
				passed = observed.SizeBytes <= int64(expected["max_bytes"].(float64))
			}
			if !passed {
				status, reason = "fail", "rule_mismatch"
			}
		} else if !bytes.Equal(bytes.TrimSpace(check.Actual), []byte("null")) {
			return invalid
		}
		if check.Status != status || check.ReasonCode != reason {
			return invalid
		}
		aggregate = teamVerificationAggregate(aggregate, status)
	}
	if status != aggregate {
		return invalid
	}
	return nil
}
