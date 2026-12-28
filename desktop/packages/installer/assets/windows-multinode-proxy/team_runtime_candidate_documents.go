package main

import (
	"reflect"
	"strconv"
	"strings"
	"unicode/utf8"
)

const RuntimeCaptureSpecBudget = 16384
const RuntimeCandidateManifestBudget = 65536
const RuntimeCaptureSpecRegistrationCapabilityJSON = `{"schema":"team-runtime-capture-spec-registration/v1","kind":"runtime_capture_spec","spec_schema":"team-runtime-capture-spec/v1","max_spec_bytes":16384}`

// Unlike the older image codecs, this document protocol requires integer
// lexical tokens. Never canonicalize first: that would erase 1.0, 1e0 or -0.
type runtimeCaptureInteger int64

func (n *runtimeCaptureInteger) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || len(raw) > 16 || len(raw) > 1 && raw[0] == '0' {
		return errRuntimeCandidate
	}
	for _, b := range raw {
		if b < '0' || b > '9' {
			return errRuntimeCandidate
		}
	}
	v, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || v > 9007199254740991 {
		return errRuntimeCandidate
	}
	*n = runtimeCaptureInteger(v)
	return nil
}

type runtimeCaptureSpec struct {
	Schema    string `json:"schema"`
	Reference struct {
		SourceRunID string `json:"source_run_id"`
		CandidateID string `json:"candidate_id"`
		StateID     string `json:"state_id"`
	} `json:"reference"`
	Candidate struct {
		SourceTaskKey string `json:"source_task_key"`
		ManifestPath  string `json:"manifest_path"`
	} `json:"candidate"`
	EnvironmentProfileID string `json:"environment_profile_id"`
	Viewport             struct {
		WidthCSS  runtimeCaptureInteger `json:"width_css"`
		HeightCSS runtimeCaptureInteger `json:"height_css"`
		DPR       runtimeCaptureInteger `json:"dpr"`
	} `json:"viewport"`
	Observations []struct {
		ID           string `json:"id"`
		TestID       string `json:"test_id"`
		ExpectedText string `json:"expected_text"`
	} `json:"observations"`
	Output struct {
		PNGPath      string `json:"png_path"`
		EvidencePath string `json:"evidence_path"`
	} `json:"output"`
}

type runtimeCandidateResource struct {
	ID          string                `json:"id"`
	Path        string                `json:"path"`
	RequestPath string                `json:"request_path"`
	Kind        string                `json:"kind"`
	MimeType    string                `json:"mime_type"`
	SHA256      string                `json:"sha256"`
	SizeBytes   runtimeCaptureInteger `json:"size_bytes"`
	Required    bool                  `json:"required"`
}

type runtimeCandidateManifest struct {
	Schema          string                     `json:"schema"`
	EntryResourceID string                     `json:"entry_resource_id"`
	Resources       []runtimeCandidateResource `json:"resources"`
}

func decodeRuntimeCaptureDocument(raw []byte, out any, budget int) error {
	if len(raw) == 0 || len(raw) > budget || !utf8.Valid(raw) || candidateJSONValid(raw) != nil || !teamFixedWriteUnicode(raw) || candidateKeys(raw, reflect.TypeOf(out).Elem()) != nil || decodeTeamVerificationStrict(raw, out) != nil {
		return errRuntimeCandidate
	}
	return nil
}

func parseRuntimeCaptureSpec(raw []byte) (runtimeCaptureSpec, error) {
	var s runtimeCaptureSpec
	if decodeRuntimeCaptureDocument(raw, &s, RuntimeCaptureSpecBudget) != nil || s.Schema != "team-runtime-capture-spec/v1" || !candidateControlID(s.Reference.SourceRunID) || !candidateControlID(s.Reference.CandidateID) || !candidateIdentifier(s.Reference.StateID) || !candidateIdentifier(s.Candidate.SourceTaskKey) || !candidateIdentifier(s.EnvironmentProfileID) || !pixelPath(s.Candidate.ManifestPath) || !strings.HasSuffix(s.Candidate.ManifestPath, ".json") || !pixelPath(s.Output.PNGPath) || !strings.HasSuffix(s.Output.PNGPath, ".png") || !pixelPath(s.Output.EvidencePath) || !strings.HasSuffix(s.Output.EvidencePath, ".json") || s.Output.PNGPath == s.Output.EvidencePath || s.Output.EvidencePath == s.Candidate.ManifestPath || len(s.Observations) > 128 {
		return runtimeCaptureSpec{}, errRuntimeCandidate
	}
	v := s.Viewport
	if v.WidthCSS < 1 || v.WidthCSS > 4096 || v.HeightCSS < 1 || v.HeightCSS > 4096 || v.DPR < 1 || v.DPR > 3 {
		return runtimeCaptureSpec{}, errRuntimeCandidate
	}
	// All factors have been bounded before multiplication.
	w, h := int64(v.WidthCSS*v.DPR), int64(v.HeightCSS*v.DPR)
	if w > 8192 || h > 8192 || w*h > 16777216 {
		return runtimeCaptureSpec{}, errRuntimeCandidate
	}
	ids, tests := map[string]bool{}, map[string]bool{}
	for _, o := range s.Observations {
		if !runtimeObservationID(o.ID) || !runtimeObservationID(o.TestID) || ids[o.ID] || tests[o.TestID] || len(o.ExpectedText) > 4096 {
			return runtimeCaptureSpec{}, errRuntimeCandidate
		}
		for _, c := range o.ExpectedText {
			if c < 32 && c != '\t' && c != '\n' && c != '\r' || c >= 127 && c <= 159 {
				return runtimeCaptureSpec{}, errRuntimeCandidate
			}
		}
		ids[o.ID], tests[o.TestID] = true, true
	}
	return s, nil
}

func runtimeObservationID(v string) bool {
	if !candidateIdentifier(v) {
		return false
	}
	return !strings.ContainsAny(v, ".:")
}

func runtimeRequestPath(v string) bool {
	if len(v) < 2 || len(v) > 512 || v[0] != '/' {
		return false
	}
	for _, b := range []byte(v[1:]) {
		if !(b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || strings.ContainsRune("._~/-", rune(b))) {
			return false
		}
	}
	for _, part := range strings.Split(v[1:], "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func runtimeResourceMIME(kind, mime string) bool {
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

func parseRuntimeCandidateManifest(raw []byte) (runtimeCandidateManifest, error) {
	var m runtimeCandidateManifest
	if decodeRuntimeCaptureDocument(raw, &m, RuntimeCandidateManifestBudget) != nil || m.Schema != "team-runtime-candidate/v1" || !candidateIdentifier(m.EntryResourceID) || len(m.Resources) < 1 || len(m.Resources) > 128 {
		return runtimeCandidateManifest{}, errRuntimeCandidate
	}
	ids, paths, routes := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var total int64
	documents := 0
	for _, r := range m.Resources {
		if !candidateIdentifier(r.ID) || ids[r.ID] || !pixelPath(r.Path) || paths[r.Path] || !runtimeRequestPath(r.RequestPath) || routes[r.RequestPath] || !runtimeResourceMIME(r.Kind, r.MimeType) || !teamImageOperationKey(r.SHA256) || r.SizeBytes < 1 || r.SizeBytes > 16777216 || int64(r.SizeBytes) > 134217728-total {
			return runtimeCandidateManifest{}, errRuntimeCandidate
		}
		total += int64(r.SizeBytes)
		ids[r.ID], paths[r.Path], routes[r.RequestPath] = true, true, true
		if r.Kind == "document" {
			documents++
			if r.ID != m.EntryResourceID || !r.Required {
				return runtimeCandidateManifest{}, errRuntimeCandidate
			}
		}
	}
	if documents != 1 {
		return runtimeCandidateManifest{}, errRuntimeCandidate
	}
	return m, nil
}

// This establishes only document consistency, not file/build provenance,
// physical path identity, browser availability or permission to execute.
func parseRuntimeCapturePair(specRaw, manifestRaw []byte) (runtimeCaptureSpec, runtimeCandidateManifest, error) {
	s, err := parseRuntimeCaptureSpec(specRaw)
	if err != nil {
		return runtimeCaptureSpec{}, runtimeCandidateManifest{}, err
	}
	m, err := parseRuntimeCandidateManifest(manifestRaw)
	if err != nil {
		return runtimeCaptureSpec{}, runtimeCandidateManifest{}, err
	}
	for _, r := range m.Resources {
		if r.Path == s.Output.PNGPath || r.Path == s.Output.EvidencePath || r.Path == s.Candidate.ManifestPath {
			return runtimeCaptureSpec{}, runtimeCandidateManifest{}, errRuntimeCandidate
		}
	}
	return s, m, nil
}
