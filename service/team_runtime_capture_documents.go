package service

import (
	"strings"
)

const (
	teamRuntimeCaptureSpecKind      = "runtime_capture_spec"
	teamRuntimeCaptureSpecLimit     = 16384
	teamRuntimeCaptureManifestLimit = 65536
)

// These are document declarations, not browser capability or execution grants.
type teamRuntimeCaptureSpec struct {
	Schema               string                               `json:"schema"`
	Reference            teamVisualCompositionRecipeReference `json:"reference"`
	Candidate            teamRuntimeCaptureCandidate          `json:"candidate"`
	EnvironmentProfileID string                               `json:"environment_profile_id"`
	Viewport             teamRuntimeCaptureViewport           `json:"viewport"`
	Observations         []teamRuntimeCaptureObservation      `json:"observations"`
	Output               teamRuntimeCaptureOutput             `json:"output"`
}

type teamRuntimeCaptureCandidate struct {
	SourceTaskKey string `json:"source_task_key"`
	ManifestPath  string `json:"manifest_path"`
}

type teamRuntimeCaptureViewport struct {
	WidthCSS  int64 `json:"width_css"`
	HeightCSS int64 `json:"height_css"`
	DPR       int64 `json:"dpr"`
}

type teamRuntimeCaptureObservation struct {
	ID           string `json:"id"`
	TestID       string `json:"test_id"`
	ExpectedText string `json:"expected_text"`
}

type teamRuntimeCaptureOutput struct {
	PNGPath      string `json:"png_path"`
	EvidencePath string `json:"evidence_path"`
}

type teamRuntimeCaptureManifest struct {
	Schema          string                       `json:"schema"`
	EntryResourceID string                       `json:"entry_resource_id"`
	Resources       []teamRuntimeCaptureResource `json:"resources"`
}

type teamRuntimeCaptureResource struct {
	ID          string `json:"id"`
	Path        string `json:"path"`
	RequestPath string `json:"request_path"`
	Kind        string `json:"kind"`
	MimeType    string `json:"mime_type"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Required    bool   `json:"required"`
}

func teamRuntimeCaptureDocumentInvalid() error {
	return teamProtocolError("team_runtime_capture_document_invalid", 422, "runtime capture document does not match its versioned contract")
}

// Unlike the older image specification, this new contract requires decimal
// integer tokens. Validate before the old shared mathematical normalization.
// String contents are untouched; full JSON validity is checked by the decoder.
func teamRuntimeCaptureIntegerTokens(raw []byte) bool {
	quoted := false
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if quoted {
			if c == '\\' {
				i++
			} else if c == '"' {
				quoted = false
			}
			continue
		}
		if c == '"' {
			quoted = true
			continue
		}
		if c == '-' {
			return false // All numeric fields in these documents are nonnegative.
		}
		if c < '0' || c > '9' {
			continue
		}
		start := i
		for i+1 < len(raw) && raw[i+1] >= '0' && raw[i+1] <= '9' {
			i++
		}
		if c == '0' && i != start || i+1 < len(raw) && !strings.ContainsRune(" \t\r\n,}]", rune(raw[i+1])) {
			return false
		}
	}
	return !quoted
}

func parseTeamRuntimeCaptureSpec(raw []byte) (*teamRuntimeCaptureSpec, error) {
	invalid := teamRuntimeCaptureDocumentInvalid()
	var spec teamRuntimeCaptureSpec
	if len(raw) > teamRuntimeCaptureSpecLimit || !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamVisualCompositionJSON(raw, teamRuntimeCaptureSpecLimit, &spec) != nil {
		return nil, invalid
	}
	r, v, out := spec.Reference, spec.Viewport, spec.Output
	if spec.Schema != "team-runtime-capture-spec/v1" || !teamVisualPixelID(r.SourceRunID) || !teamVisualPixelID(r.CandidateID) || !validTeamIdentifier(r.StateID) || !validTeamIdentifier(spec.Candidate.SourceTaskKey) || !validTeamIdentifier(spec.EnvironmentProfileID) ||
		!teamVisualPixelPath(spec.Candidate.ManifestPath) || !strings.HasSuffix(spec.Candidate.ManifestPath, ".json") ||
		v.WidthCSS < 1 || v.WidthCSS > 4096 || v.HeightCSS < 1 || v.HeightCSS > 4096 || v.DPR < 1 || v.DPR > 3 || !teamVisualCompositionDimensions(v.WidthCSS*v.DPR, v.HeightCSS*v.DPR) ||
		!teamVisualCompositionPNGPath(out.PNGPath) || !teamVisualPixelPath(out.EvidencePath) || !strings.HasSuffix(out.EvidencePath, ".json") || out.PNGPath == out.EvidencePath || out.EvidencePath == spec.Candidate.ManifestPath || len(spec.Observations) > 128 {
		return nil, invalid
	}
	ids, testIDs := map[string]bool{}, map[string]bool{}
	for _, observation := range spec.Observations {
		if !validTeamIdentifier(observation.ID) || strings.ContainsAny(observation.ID, ".:") || !validTeamIdentifier(observation.TestID) || strings.ContainsAny(observation.TestID, ".:") || ids[observation.ID] || testIDs[observation.TestID] || len(observation.ExpectedText) > 4096 {
			return nil, invalid
		}
		for _, c := range observation.ExpectedText {
			if c < 32 && c != '\t' && c != '\r' && c != '\n' || c >= 127 && c <= 159 {
				return nil, invalid
			}
		}
		ids[observation.ID], testIDs[observation.TestID] = true, true
	}
	return &spec, nil
}

func parseTeamRuntimeCaptureManifest(raw []byte) (*teamRuntimeCaptureManifest, error) {
	invalid := teamRuntimeCaptureDocumentInvalid()
	var manifest teamRuntimeCaptureManifest
	if len(raw) > teamRuntimeCaptureManifestLimit || !teamRuntimeCaptureIntegerTokens(raw) || decodeTeamVisualCompositionJSON(raw, teamRuntimeCaptureManifestLimit, &manifest) != nil || manifest.Schema != "team-runtime-candidate/v1" || !validTeamIdentifier(manifest.EntryResourceID) || len(manifest.Resources) < 1 || len(manifest.Resources) > 128 {
		return nil, invalid
	}
	ids, paths, routes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var total int64
	documents := 0
	for _, resource := range manifest.Resources {
		if !validTeamIdentifier(resource.ID) || !teamVisualPixelPath(resource.Path) || !teamRuntimeCaptureRequestPath(resource.RequestPath) || ids[resource.ID] || paths[resource.Path] || routes[resource.RequestPath] || !teamVisualPixelSHA(resource.SHA256) || resource.SizeBytes < 1 || resource.SizeBytes > 16777216 || !teamRuntimeCaptureResourceMIME(resource.Kind, resource.MimeType) {
			return nil, invalid
		}
		total += resource.SizeBytes // Each term and the item count were bounded.
		if total > 134217728 {
			return nil, invalid
		}
		if resource.Kind == "document" {
			documents++
			if resource.ID != manifest.EntryResourceID || !resource.Required {
				return nil, invalid
			}
		}
		ids[resource.ID], paths[resource.Path], routes[resource.RequestPath] = true, true, true
	}
	if documents != 1 {
		return nil, invalid
	}
	return &manifest, nil
}

func teamRuntimeCaptureRequestPath(path string) bool {
	if len(path) < 2 || len(path) > 512 || path[0] != '/' {
		return false
	}
	for _, part := range strings.Split(path[1:], "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, c := range part {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("._~-", c)) {
				return false
			}
		}
	}
	return true
}

func teamRuntimeCaptureResourceMIME(kind, mime string) bool {
	switch kind {
	case "document":
		return mime == "text/html"
	case "script":
		return mime == "text/javascript" || mime == "application/javascript"
	case "stylesheet":
		return mime == "text/css"
	case "image":
		return mime == "image/png" || mime == "image/jpeg" || mime == "image/webp"
	case "font":
		return mime == "font/woff2" || mime == "font/woff" || mime == "font/ttf" || mime == "font/otf"
	case "fixture":
		return mime == "application/json"
	}
	return false
}

// Pairing validates declarations only. Real execution must additionally pin
// physical identities, bytes, build provenance and current write authority.
func validateTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw []byte) error {
	_, err := parseTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw)
	return err
}
