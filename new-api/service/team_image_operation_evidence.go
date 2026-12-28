package service

import (
	"encoding/json"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const teamImageOperationSideLimit = 16384

type teamImageOperationRect struct {
	X      int `json:"x"`
	Y      int `json:"y"`
	Width  int `json:"width"`
	Height int `json:"height"`
}
type teamImageOperationResize struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Filter string `json:"filter"`
}

type teamImageOperationArgs struct {
	Path           string                    `json:"path"`
	ExpectedSHA256 string                    `json:"expected_sha256,omitempty"`
	SourceSHA256   string                    `json:"source_sha256,omitempty"`
	OutputPath     string                    `json:"output_path,omitempty"`
	Rect           *teamImageOperationRect   `json:"rect,omitempty"`
	Resize         *teamImageOperationResize `json:"resize,omitempty"`
}

type teamImageOperationFile struct {
	Path            string                    `json:"path"`
	SHA256          string                    `json:"sha256"`
	MimeType        string                    `json:"mime_type"`
	SizeBytes       int64                     `json:"size_bytes"`
	Width           int                       `json:"width"`
	Height          int                       `json:"height"`
	HasTransparency bool                      `json:"has_transparency"`
	AlphaMin        int                       `json:"alpha_min"`
	AlphaMax        int                       `json:"alpha_max"`
	ColorSpace      string                    `json:"color_space"`
	SourceSHA256    string                    `json:"source_sha256,omitempty"`
	Rect            *teamImageOperationRect   `json:"rect,omitempty"`
	Resize          *teamImageOperationResize `json:"resize,omitempty"`
}

type teamImageOperationPreview struct {
	SHA256       string `json:"sha256"`
	MimeType     string `json:"mime_type"`
	SizeBytes    int64  `json:"size_bytes"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	SourceSHA256 string `json:"source_sha256"`
	Transform    string `json:"transform"`
}

type teamImageOperationFacts struct {
	Schema    string                    `json:"schema"`
	Operation string                    `json:"operation"`
	Source    teamImageOperationFile    `json:"source"`
	Preview   teamImageOperationPreview `json:"preview"`
	Output    *teamImageOperationFile   `json:"output,omitempty"`
}

func isTeamImageOperation(tool string) bool {
	return tool == "inspect_image" || isTeamImageTransform(tool)
}
func isTeamImageTransform(tool string) bool { return tool == "crop_image" || tool == "resize_image" }
func validTeamImageOperationResize(r *teamImageOperationResize) bool {
	return r != nil && r.Width > 0 && r.Height > 0 && r.Width <= teamImageOperationSideLimit && r.Height <= teamImageOperationSideLimit && int64(r.Width)*int64(r.Height) <= 16*1024*1024 && (r.Filter == "nearest" || r.Filter == "bilinear")
}

// Physical identity, links and actual filesystem access remain checked by the
// owned client. The server also rejects lexical escapes and out-of-grant writes.
func validTeamImageOperationPath(value string) bool {
	if value == "" || len(value) > 4096 || !utf8.ValidString(value) || path.IsAbs(value) || path.Clean(value) != value || strings.ContainsAny(value, "\\:\x00*?") {
		return false
	}
	for _, part := range strings.Split(value, "/") {
		if part == "." || part == ".." || strings.EqualFold(part, ".git") || strings.EqualFold(part, ".aiopentool") || strings.HasPrefix(strings.ToLower(part), ".team-new-") {
			return false
		}
	}
	return true
}

func teamImageObjectFields(raw []byte, required, optional []string) (map[string]json.RawMessage, bool) {
	var fields map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &fields) != nil || fields == nil {
		return nil, false
	}
	for _, key := range required {
		if len(fields[key]) == 0 || string(fields[key]) == "null" {
			return nil, false
		}
	}
	for key, value := range fields {
		if !teamStringContains(required, key) && !teamStringContains(optional, key) || string(value) == "null" {
			return nil, false
		}
	}
	return fields, true
}

func parseTeamImageOperationArgs(tool string, raw []byte) (*teamImageOperationArgs, error) {
	invalid := teamProtocolError("team_image_operation_invalid", 400, "image operation parameters are invalid")
	var args teamImageOperationArgs
	if common.DecodeJsonStrict(raw, &args) != nil || !validTeamImageOperationPath(args.Path) {
		return nil, invalid
	}
	if tool == "inspect_image" {
		fields, ok := teamImageObjectFields(raw, []string{"path"}, []string{"expected_sha256"})
		if !ok || len(fields["expected_sha256"]) != 0 && !teamSHA256Digest(args.ExpectedSHA256) {
			return nil, invalid
		}
		return &args, nil
	}
	if !isTeamImageTransform(tool) {
		return nil, invalid
	}
	if tool == "resize_image" {
		fields, ok := teamImageObjectFields(raw, []string{"path", "source_sha256", "output_path", "resize"}, nil)
		if !ok || !teamSHA256Digest(args.SourceSHA256) || !validTeamImageOperationPath(args.OutputPath) || strings.EqualFold(args.OutputPath, args.Path) || !strings.HasSuffix(args.OutputPath, ".png") || !validTeamImageOperationResize(args.Resize) {
			return nil, invalid
		}
		if _, ok = teamImageObjectFields(fields["resize"], []string{"width", "height", "filter"}, nil); !ok {
			return nil, invalid
		}
		return &args, nil
	}
	fields, ok := teamImageObjectFields(raw, []string{"path", "source_sha256", "output_path", "rect"}, nil)
	if !ok || !teamSHA256Digest(args.SourceSHA256) || !validTeamImageOperationPath(args.OutputPath) || args.OutputPath == args.Path || !strings.HasSuffix(args.OutputPath, ".png") || args.Rect == nil {
		return nil, invalid
	}
	if _, ok = teamImageObjectFields(fields["rect"], []string{"x", "y", "width", "height"}, nil); !ok {
		return nil, invalid
	}
	r := args.Rect
	if r.X < 0 || r.Y < 0 || r.Width < 1 || r.Height < 1 || r.X > teamImageOperationSideLimit || r.Y > teamImageOperationSideLimit || r.Width > teamImageOperationSideLimit || r.Height > teamImageOperationSideLimit {
		return nil, invalid
	}
	return &args, nil
}

func validateTeamImageOperationAdmission(tool string, raw []byte, writePaths []string) error {
	args, err := parseTeamImageOperationArgs(tool, raw)
	if err != nil || tool == "inspect_image" {
		return err
	}
	for _, root := range writePaths {
		if validTeamImageOperationPath(root) && (args.OutputPath == root || strings.HasPrefix(args.OutputPath, root+"/")) {
			return nil
		}
	}
	return teamProtocolError("team_tool_denied", 403, "image output is outside the execution grant")
}

func validateTeamImageOperationFile(raw []byte, file teamImageOperationFile, output bool) bool {
	required := []string{"path", "sha256", "mime_type", "size_bytes", "width", "height", "has_transparency", "alpha_min", "alpha_max", "color_space"}
	if output {
		required = append(required, "source_sha256")
		if file.Resize != nil {
			required = append(required, "resize")
		} else {
			required = append(required, "rect")
		}
	}
	fields, ok := teamImageObjectFields(raw, required, nil)
	if !ok || !validTeamImageOperationPath(file.Path) || !teamSHA256Digest(file.SHA256) || file.SizeBytes < 1 || file.SizeBytes > 64*1024*1024 || file.Width < 1 || file.Height < 1 || file.Width > teamImageOperationSideLimit || file.Height > teamImageOperationSideLimit || int64(file.Width)*int64(file.Height) > 16*1024*1024 || file.MimeType != "image/png" && file.MimeType != "image/jpeg" || file.AlphaMin < 0 || file.AlphaMax > 255 || file.AlphaMin > file.AlphaMax || file.HasTransparency != (file.AlphaMin < 255) || file.ColorSpace != "unknown" {
		return false
	}
	if file.MimeType == "image/jpeg" && (file.AlphaMin != 255 || file.AlphaMax != 255) {
		return false
	}
	if output {
		if file.Resize != nil {
			_, ok = teamImageObjectFields(fields["resize"], []string{"width", "height", "filter"}, nil)
			ok = ok && validTeamImageOperationResize(file.Resize)
		} else {
			_, ok = teamImageObjectFields(fields["rect"], []string{"x", "y", "width", "height"}, nil)
		}
	}
	return ok
}

// Successful metadata is authenticated journal evidence, not a claim that a
// visual specification passed. Never synthesize test_outcome/acceptance_ids.
func validateTeamImageOperationResult(op model.TeamToolOperation, raw []byte, state string) (json.RawMessage, error) {
	invalid := teamProtocolError("team_image_operation_evidence_invalid", 409, "image operation facts do not match the admitted work")
	if op.RequestJSON == nil {
		return nil, invalid
	}
	request := []byte(*op.RequestJSON)
	digest, err := TeamJSONDigest(request)
	if err != nil || digest != op.RequestDigest {
		return nil, invalid
	}
	args, err := parseTeamImageOperationArgs(op.ToolName, request)
	if err != nil {
		return nil, invalid
	}
	var result struct {
		Success   bool            `json:"success"`
		Facts     json.RawMessage `json:"facts"`
		Artifacts []struct {
			Path   string `json:"path"`
			Digest string `json:"digest"`
			State  string `json:"state"`
		} `json:"artifacts"`
	}
	if state != "completed" {
		// Failed/unknown clients have different diagnostic payloads. Preserve
		// them, but do not let their top-level evidence claim a completed asset.
		var fields map[string]json.RawMessage
		if common.DecodeJsonStrict(raw, &fields) != nil || fields == nil || common.Unmarshal(raw, &result) != nil || result.Success || len(result.Facts) > 0 || len(result.Artifacts) > 0 || len(fields["test_outcome"]) > 0 || len(fields["acceptance_ids"]) > 0 {
			return nil, invalid
		}
		return nil, nil
	}
	if common.DecodeJsonStrict(raw, &result) != nil || !result.Success {
		return nil, invalid
	}
	var facts teamImageOperationFacts
	if common.DecodeJsonStrict(result.Facts, &facts) != nil || facts.Schema != "team-image-operation/v1" || facts.Operation != op.ToolName {
		return nil, invalid
	}
	fields, ok := teamImageObjectFields(result.Facts, []string{"schema", "operation", "source", "preview"}, []string{"output"})
	if !ok || !validateTeamImageOperationFile(fields["source"], facts.Source, false) || facts.Source.Path != args.Path || args.ExpectedSHA256 != "" && facts.Source.SHA256 != args.ExpectedSHA256 || args.SourceSHA256 != "" && facts.Source.SHA256 != args.SourceSHA256 {
		return nil, invalid
	}
	previewSource := facts.Source
	if isTeamImageTransform(op.ToolName) {
		out := facts.Output
		if out == nil || !validateTeamImageOperationFile(fields["output"], *out, true) || out.Path != args.OutputPath || out.MimeType != "image/png" || out.SourceSHA256 != facts.Source.SHA256 || len(result.Artifacts) != 1 {
			return nil, invalid
		}
		if op.ToolName == "crop_image" {
			if out.Resize != nil || out.Rect == nil || *out.Rect != *args.Rect || out.Width != args.Rect.Width || out.Height != args.Rect.Height || args.Rect.X+args.Rect.Width > facts.Source.Width || args.Rect.Y+args.Rect.Height > facts.Source.Height {
				return nil, invalid
			}
		} else if out.Rect != nil || out.Resize == nil || *out.Resize != *args.Resize || out.Width != args.Resize.Width || out.Height != args.Resize.Height {
			return nil, invalid
		}
		artifact := result.Artifacts[0]
		if artifact.Path != out.Path || artifact.Digest != out.SHA256 || artifact.State != "completed" {
			return nil, invalid
		}
		previewSource = *out
	} else if facts.Output != nil || len(result.Artifacts) != 0 {
		return nil, invalid
	}
	p := facts.Preview
	if _, ok = teamImageObjectFields(fields["preview"], []string{"sha256", "mime_type", "size_bytes", "width", "height", "source_sha256", "transform"}, nil); !ok {
		return nil, invalid
	}
	w, h, side := previewSource.Width, previewSource.Height, max(previewSource.Width, previewSource.Height)
	if side > 256 {
		w, h = max(1, w*256/side), max(1, h*256/side)
	}
	if !teamSHA256Digest(p.SHA256) || p.SourceSHA256 != previewSource.SHA256 || p.MimeType != "image/png" || p.Transform != "nearest-neighbor-fit-256/v1" || p.SizeBytes < 24 || p.SizeBytes > 384*1024 || p.Width != w || p.Height != h {
		return nil, invalid
	}
	return append(json.RawMessage(nil), result.Facts...), nil
}
