package service

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/gowebpki/jcs"
)

const (
	teamVisualPixelTool         = "compare_image_pixels"
	teamVisualPixelSpecKey      = "visual_comparison_spec"
	teamVisualPixelProfile      = "png-rgba8-straight-srgb/v1"
	teamVisualPixelRule         = "visual_rgba_exact_v1"
	teamVisualPixelCheck        = "full_rgba_equal"
	teamVisualPixelInputPrefix  = "visual_pixel_binding_"
	teamVisualPixelSpecLimit    = 16384
	teamVisualPixelBindingLimit = 32768
	teamVisualPixelResultLimit  = 262144
	teamVisualPixelFileLimit    = 67108864
	teamVisualPixelCountLimit   = 16777216
)

func teamVisualPixelError(kind string) error {
	status := 409
	if kind == "spec_invalid" {
		status = 422
	}
	if kind == "request_invalid" || kind == "result_invalid" {
		status = 400
	}
	return teamProtocolError("team_visual_pixel_"+kind, status, "pixel comparison does not match its frozen inputs")
}

// Check the raw number tokens before JCS/float conversion. Only this tool uses
// the nullable, exact wire shape; existing image decoders remain unchanged.
func decodeTeamVisualPixelJSON(raw []byte, limit int, out any) error {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return teamVisualPixelError("binding_invalid")
	}
	normalized, err := normalizeTeamVerificationJSON(raw)
	if err != nil {
		return err
	}
	if _, err = TeamJSONDigest(raw); err != nil {
		return err
	}
	if !teamVisualPixelShape(normalized, reflect.TypeOf(out).Elem()) {
		return teamVisualPixelError("binding_invalid")
	}
	return common.DecodeJsonStrict(normalized, out)
}

func teamVisualPixelShape(raw json.RawMessage, typ reflect.Type) bool {
	if typ.Kind() == reflect.Pointer {
		return string(raw) == "null" || teamVisualPixelShape(raw, typ.Elem())
	}
	if string(raw) == "null" {
		return false
	}
	switch typ.Kind() {
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if common.Unmarshal(raw, &fields) != nil || len(fields) != typ.NumField() {
			return false
		}
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			value, ok := fields[field.Tag.Get("json")]
			if !ok || !teamVisualPixelShape(value, field.Type) {
				return false
			}
		}
	case reflect.Slice:
		var items []json.RawMessage
		if common.Unmarshal(raw, &items) != nil || items == nil {
			return false
		}
		for _, item := range items {
			if !teamVisualPixelShape(item, typ.Elem()) {
				return false
			}
		}
	}
	return true
}

func teamVisualPixelPath(value string) bool {
	if value == "" || len(value) > 512 || !utf8.ValidString(value) || strings.ContainsAny(value, "\\:<>\"|*?") {
		return false
	}
	for _, r := range value {
		if r < 32 || r >= 127 && r <= 159 {
			return false
		}
	}
	for _, p := range strings.Split(value, "/") {
		lower := strings.ToLower(p)
		if p == "" || p == "." || p == ".." || strings.HasSuffix(p, ".") || strings.HasSuffix(p, " ") || lower == ".git" || lower == ".aiopentool" || strings.HasPrefix(lower, ".team-") {
			return false
		}
		base := strings.ToUpper(strings.SplitN(p, ".", 2)[0])
		if base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9' {
			return false
		}
	}
	return true
}

func teamVisualPixelID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}

func teamVisualPixelPositive(n int64) bool { return n > 0 && n <= teamVisualSafeInteger }
func teamVisualPixelSHA(value string) bool {
	return len(value) == 64 && value == strings.ToLower(value) && teamSHA256Digest(value)
}
func teamVisualPixelArtifact(ref string) bool {
	return ref != "" && len(ref) <= 1024 && utf8.ValidString(ref)
}

func canonicalTeamVisualPixelJSON(raw []byte) ([]byte, error) { return jcs.Transform(raw) }

func hasTeamVisualPixelCapability(raw json.RawMessage) bool {
	var caps map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &caps) != nil {
		return false
	}
	var tools []string
	if common.Unmarshal(caps["tools"], &tools) != nil || !teamStringContains(tools, teamVisualPixelTool) {
		return false
	}
	var c teamVisualPixelCapability
	if decodeTeamVisualPixelJSON(caps["visual_pixel_comparison"], 4096, &c) != nil {
		return false
	}
	return c == (teamVisualPixelCapability{Schema: "team-visual-pixel-comparison/v1", Mode: "review", ReadOnly: true, DecoderProfile: teamVisualPixelProfile,
		MaxSpecBytes: teamVisualPixelSpecLimit, MaxBindings: 8, MaxFileBytes: teamVisualPixelFileLimit, MaxTotalFileBytes: 2 * teamVisualPixelFileLimit,
		MaxPixels: teamVisualPixelCountLimit, MaxSide: 8192, MaxSpans: 4096, MaxResultBytes: teamVisualPixelResultLimit})
}

func parseTeamVisualPixelSpec(raw []byte) (*teamVisualPixelSpec, error) {
	var s teamVisualPixelSpec
	if decodeTeamVisualPixelJSON(raw, teamVisualPixelSpecLimit, &s) != nil || s.Schema != "team-visual-pixel-spec/v1" || s.DecoderProfile != teamVisualPixelProfile ||
		!teamVisualPixelID(s.Reference.SourceRunID) || !teamVisualPixelID(s.Reference.CandidateID) || !validTeamIdentifier(s.Reference.StateID) ||
		!validTeamIdentifier(s.Actual.SourceTaskKey) || !teamVisualPixelPath(s.Actual.Path) {
		return nil, teamVisualPixelError("spec_invalid")
	}
	return &s, nil
}

func parseTeamVisualPixelBinding(raw []byte) (*teamVisualPixelBinding, error) {
	invalid := teamVisualPixelError("binding_invalid")
	var b teamVisualPixelBinding
	if decodeTeamVisualPixelJSON(raw, teamVisualPixelBindingLimit, &b) != nil || b.Schema != "team-visual-pixel-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "review" || b.DecoderProfile != teamVisualPixelProfile {
		return nil, invalid
	}
	s := b.Scope
	teamID, err := strconv.ParseInt(s.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != s.TeamID || !teamVisualPixelSHA(s.OwnerKey) || !teamVisualPixelSHA(s.BindingID) ||
		!teamVisualPixelID(s.ProjectID) || !teamVisualPixelID(s.RunID) || !teamVisualPixelID(s.TaskID) || !teamVisualPixelID(s.InputSnapshotID) ||
		!teamVisualPixelPositive(s.PlanVersion) || !teamVisualPixelPositive(s.WorkerEpoch) || !validTeamIdentifier(s.SessionID) || !validTeamIdentifier(s.ClientInstanceID) || !validTeamIdentifier(s.WorkspaceID) || !validTeamIdentifier(s.WorkspaceEpoch) ||
		(s.RoleKey != "lead_art" && s.RoleKey != "regression_testing") {
		return nil, invalid
	}
	p, err := parseTeamVisualPixelSpec([]byte(b.Spec.Body))
	if err != nil || !teamVisualPixelPath(b.Spec.Path) || b.Spec.SHA256 != TeamBytesDigest([]byte(b.Spec.Body)) || b.SpecOrigin.InputKey != teamVisualPixelSpecKey || b.SpecOrigin.InputRef != "file:"+b.Spec.Path || !teamVisualPixelID(b.SpecOrigin.ContextReceiptID) || !teamVisualPixelSHA(b.SpecOrigin.SourceBundleDigest) {
		return nil, invalid
	}
	r, a := b.Reference, b.Actual
	if !teamVisualPixelID(r.SourceRunID) || !teamVisualPixelID(r.CandidateID) || !validTeamIdentifier(r.BaselineID) || !teamVisualPixelPositive(r.Revision) ||
		!teamVisualPixelSHA(r.ManifestRawSHA256) || !teamVisualPixelSHA(r.ManifestDigest) || !validTeamIdentifier(r.StateID) || !validTeamIdentifier(r.ReferenceImageID) ||
		!teamVisualPixelSHA(r.EnvironmentDigest) || !teamVisualPixelSHA(r.DataFixtureSHA256) || !teamVisualPixelSHA(r.SourceDigest) || !teamVisualPixelArtifact(r.ArtifactRef) ||
		!teamVisualPixelPath(r.Path) || !teamVisualPixelSHA(r.SHA256) || r.SizeBytes < 1 || r.SizeBytes > teamVisualPixelFileLimit || r.MimeType != "image/png" || r.Width < 1 || r.Width > 8192 || r.Height < 1 || r.Height > 8192 || r.Width*r.Height > teamVisualPixelCountLimit {
		return nil, invalid
	}
	if !teamVisualPixelID(a.TaskID) || !validTeamIdentifier(a.TaskKey) || !validTeamIdentifier(a.RoleKey) || !teamVisualPixelPositive(a.PlanVersion) || !teamVisualPixelPositive(a.WorkerEpoch) ||
		!teamVisualPixelID(a.InputSnapshotID) || !teamVisualPixelID(a.SubmissionID) || !teamVisualPixelSHA(a.ResultDigest) || !validTeamIdentifier(a.AcceptanceOwner) ||
		!teamVisualPixelArtifact(a.ArtifactRef) || !teamVisualPixelPath(a.Path) || !teamVisualPixelSHA(a.SHA256) || a.SizeBytes < 1 || a.SizeBytes > teamVisualPixelFileLimit || a.MimeType != "image/png" || a.TaskID == s.TaskID || a.RoleKey == s.RoleKey {
		return nil, invalid
	}
	if p.Reference.SourceRunID != r.SourceRunID || p.Reference.CandidateID != r.CandidateID || p.Reference.StateID != r.StateID || p.Actual.SourceTaskKey != a.TaskKey || p.Actual.Path != a.Path {
		return nil, invalid
	}
	if s.RoleKey == "lead_art" {
		if a.Access != "accepted_dependency" || b.ReviewTarget != nil || b.ReplayOrigin != nil || len(b.AcceptanceRules) != 0 {
			return nil, invalid
		}
	} else {
		t := b.ReviewTarget
		if t == nil || !teamVisualPixelID(t.TaskID) || !teamVisualPixelID(t.SubmissionID) || !validTeamIdentifier(t.RoleKey) || !teamVisualPixelSHA(t.ResultDigest) || !teamVisualPixelSHA(t.SourceBundleDigest) || t.TaskID == s.TaskID || t.RoleKey == s.RoleKey {
			return nil, invalid
		}
		if b.ReplayOrigin == nil {
			if a.Access != "assigned_review" || a.TaskID != t.TaskID || a.RoleKey != t.RoleKey || a.SubmissionID != t.SubmissionID || a.ResultDigest != t.ResultDigest || b.SpecOrigin.SourceBundleDigest != t.SourceBundleDigest || a.AcceptanceOwner != s.RoleKey {
				return nil, invalid
			}
		} else {
			if a.Access != "assigned_review" || t.RoleKey != "lead_art" || t.TaskID == a.TaskID || !teamVisualPixelID(b.ReplayOrigin.OperationID) || !teamVisualPixelSHA(b.ReplayOrigin.BindingDigest) || !teamVisualPixelSHA(b.ReplayOrigin.ResultDigest) {
				return nil, invalid
			}
		}
	}
	if len(b.AcceptanceRules) > 1 || b.SpecOrigin.ContextReceiptID != a.InputSnapshotID {
		return nil, invalid
	}
	previous := ""
	for _, rule := range b.AcceptanceRules {
		if !validTeamIdentifier(rule.AcceptanceID) || rule.AcceptanceID <= previous || rule.Kind != teamVisualPixelRule || rule.SpecRef != b.SpecOrigin.InputRef || rule.SpecSHA256 != b.Spec.SHA256 || len(rule.CheckIDs) != 1 || rule.CheckIDs[0] != teamVisualPixelCheck {
			return nil, invalid
		}
		previous = rule.AcceptanceID
	}
	canonical, err := jcs.Transform(raw)
	if err != nil || string(canonical) != string(raw) {
		return nil, invalid
	}
	return &b, nil
}
