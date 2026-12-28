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
	teamVisualCompositionTool         = "compose_image_assets"
	teamVisualCompositionRecipeKey    = "visual_composition_recipe"
	teamVisualCompositionInputPrefix  = "visual_composition_binding_"
	teamVisualCompositionProfile      = "rgba8-source-over-half-up/v1"
	teamVisualCompositionRecipeLimit  = 32768
	teamVisualCompositionBindingLimit = 131072
	teamVisualCompositionResultLimit  = 131072
)

func teamVisualCompositionError(kind string) error {
	status := 409
	if kind == "recipe_invalid" {
		status = 422
	}
	if kind == "request_invalid" || kind == "result_invalid" {
		status = 400
	}
	return teamProtocolError("team_visual_composition_"+kind, status, "composition does not match its frozen sources and write authority")
}

func decodeTeamVisualCompositionJSON(raw []byte, limit int, out any) error {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return teamVisualCompositionError("binding_invalid")
	}
	normalized, err := normalizeTeamVerificationJSON(raw)
	if err != nil {
		return err
	}
	if _, err = TeamJSONDigest(raw); err != nil {
		return err
	}
	if !teamVisualCompositionShape(normalized, reflect.TypeOf(out).Elem()) {
		return teamVisualCompositionError("binding_invalid")
	}
	return common.DecodeJsonStrict(normalized, out)
}

func teamVisualCompositionShape(raw json.RawMessage, typ reflect.Type) bool {
	if typ == reflect.TypeOf(json.RawMessage{}) {
		return string(raw) != "null"
	}
	if typ.Kind() == reflect.Pointer {
		return string(raw) == "null" || teamVisualCompositionShape(raw, typ.Elem())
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
			f := typ.Field(i)
			v, ok := fields[f.Tag.Get("json")]
			if !ok || !teamVisualCompositionShape(v, f.Type) {
				return false
			}
		}
	case reflect.Slice:
		var values []json.RawMessage
		if common.Unmarshal(raw, &values) != nil || values == nil {
			return false
		}
		for _, v := range values {
			if !teamVisualCompositionShape(v, typ.Elem()) {
				return false
			}
		}
	}
	return true
}

func teamVisualCompositionPNGPath(path string) bool {
	return teamVisualPixelPath(path) && strings.HasSuffix(path, ".png")
}
func teamVisualCompositionDimensions(w, h int64) bool {
	return w > 0 && h > 0 && w <= 8192 && h <= 8192 && w*h <= teamVisualPixelCountLimit
}
func teamVisualCompositionPlacement(x, y, opacity int64, clip teamVisualCompositionRect, canvas teamVisualCompositionCanvas) bool {
	return x >= -8192 && x <= 8192 && y >= -8192 && y <= 8192 && opacity >= 0 && opacity <= 255 && clip.X >= 0 && clip.Y >= 0 && clip.Width > 0 && clip.Height > 0 && clip.X <= canvas.Width && clip.Y <= canvas.Height && clip.Width <= canvas.Width-clip.X && clip.Height <= canvas.Height-clip.Y
}

func parseTeamVisualCompositionRecipe(raw []byte) (*teamVisualCompositionRecipe, error) {
	invalid := teamVisualCompositionError("recipe_invalid")
	var p teamVisualCompositionRecipe
	if decodeTeamVisualCompositionJSON(raw, teamVisualCompositionRecipeLimit, &p) != nil || p.Schema != "team-visual-asset-composition-spec/v1" || !teamVisualPixelID(p.Reference.SourceRunID) || !teamVisualPixelID(p.Reference.CandidateID) || !validTeamIdentifier(p.Reference.StateID) || !teamVisualCompositionDimensions(p.Canvas.Width, p.Canvas.Height) || len(p.Canvas.BackgroundRGBA) != 4 || !teamVisualCompositionPNGPath(p.OutputPath) || len(p.Layers) < 1 || len(p.Layers) > 32 {
		return nil, invalid
	}
	for _, c := range p.Canvas.BackgroundRGBA {
		if c < 0 || c > 255 {
			return nil, invalid
		}
	}
	ids := map[string]bool{}
	for _, layer := range p.Layers {
		if !validTeamIdentifier(layer.LayerID) || ids[layer.LayerID] || !validTeamIdentifier(layer.SourceTaskKey) || !teamVisualCompositionPNGPath(layer.Path) || strings.EqualFold(layer.Path, p.OutputPath) || !teamVisualCompositionPlacement(layer.X, layer.Y, layer.Opacity, layer.Clip, p.Canvas) {
			return nil, invalid
		}
		ids[layer.LayerID] = true
	}
	return &p, nil
}

func hasTeamVisualCompositionCapability(raw []byte) bool {
	var caps map[string]json.RawMessage
	if common.DecodeJsonStrict(raw, &caps) != nil {
		return false
	}
	var tools []string
	var c teamVisualCompositionCapability
	if common.Unmarshal(caps["tools"], &tools) != nil || !teamStringContains(tools, teamVisualCompositionTool) || decodeTeamVisualCompositionJSON(caps["visual_asset_composition"], 4096, &c) != nil {
		return false
	}
	return c == (teamVisualCompositionCapability{Schema: "team-visual-asset-composition/v1", Mode: "compose", ReadOnly: false, DecoderProfile: teamVisualPixelProfile, CompositionProfile: teamVisualCompositionProfile, RequiresVisualOperationBegin: true, MaxSpecBytes: 32768, MaxBindingBytes: 131072, MaxResultBytes: 131072, MaxBindings: 1, MaxLayers: 32, MaxSide: 8192, MaxPixels: 16777216, MaxFileBytes: 67108864, MaxTotalFileBytes: 268435456, MaxTotalSourcePixels: 67108864, MaxOutputBytes: 67108864}) && teamVisualBeginTools(raw)[teamVisualCompositionTool]
}

func validateTeamVisualCompositionProducer(raw json.RawMessage, artifact string) bool {
	var header struct {
		Kind string `json:"kind"`
	}
	if common.Unmarshal(raw, &header) != nil {
		return false
	}
	switch header.Kind {
	case "image_operation":
		var p teamVisualCompositionImageOperationProducer
		if decodeTeamVisualCompositionJSON(raw, 4096, &p) != nil || !isTeamImageTransform(p.ToolName) || !teamVisualPixelID(p.OperationID) || !teamVisualPixelID(p.GrantID) || !teamVisualPixelSHA(p.RequestDigest) || !teamVisualPixelSHA(p.ResultDigest) {
			return false
		}
		return strings.HasPrefix(artifact, "artifact:"+p.OperationID+":")
	case "image_manifest":
		var p teamVisualCompositionImageManifestProducer
		return decodeTeamVisualCompositionJSON(raw, 4096, &p) == nil && teamVisualPixelID(p.ImageArtifactID) && teamVisualPixelID(p.GrantID) && teamVisualPixelID(p.ModelStepID) && teamVisualPixelSHA(p.ResponseDigest) && validTeamIdentifier(p.LocalCommitID) && artifact == "image-artifact:"+p.ImageArtifactID
	}
	return false
}

func parseTeamVisualCompositionBinding(raw []byte) (*teamVisualCompositionBinding, error) {
	invalid := teamVisualCompositionError("binding_invalid")
	var b teamVisualCompositionBinding
	if decodeTeamVisualCompositionJSON(raw, teamVisualCompositionBindingLimit, &b) != nil || b.Schema != "team-visual-asset-composition-binding/v1" || b.Authority != "delegated_plan" || b.Mode != "compose" || b.DecoderProfile != teamVisualPixelProfile || b.CompositionProfile != teamVisualCompositionProfile {
		return nil, invalid
	}
	s := b.Scope
	teamID, err := strconv.ParseInt(s.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != s.TeamID || !teamVisualPixelSHA(s.OwnerKey) || !teamVisualPixelSHA(s.BindingID) || !teamVisualPixelID(s.ProjectID) || !teamVisualPixelID(s.RunID) || !teamVisualPixelID(s.TaskID) || !teamVisualPixelID(s.InputSnapshotID) || !teamVisualPixelPositive(s.PlanVersion) || !teamVisualPixelPositive(s.WorkerEpoch) || !validTeamIdentifier(s.SessionID) || !validTeamIdentifier(s.ClientInstanceID) || !validTeamIdentifier(s.WorkspaceID) || !validTeamIdentifier(s.WorkspaceEpoch) || s.RoleKey != "lead_art" {
		return nil, invalid
	}
	p, err := parseTeamVisualCompositionRecipe([]byte(b.Recipe.Body))
	if err != nil || !teamVisualPixelPath(b.Recipe.Path) || !strings.HasSuffix(b.Recipe.Path, ".json") || b.Recipe.SHA256 != TeamBytesDigest([]byte(b.Recipe.Body)) || b.RecipeOrigin.InputKey != teamVisualCompositionRecipeKey || b.RecipeOrigin.InputRef != "file:"+b.Recipe.Path || b.RecipeOrigin.ContextReceiptID != s.InputSnapshotID || !teamVisualPixelSHA(b.RecipeOrigin.ContextDigest) || !reflect.DeepEqual(p.Canvas, b.Canvas) || p.OutputPath != b.OutputPath || len(p.Layers) != len(b.Layers) {
		return nil, invalid
	}
	r := b.Reference
	if b.Canvas.Width != r.Width || b.Canvas.Height != r.Height {
		return nil, invalid
	}
	if !teamVisualPixelID(r.SourceRunID) || !teamVisualPixelID(r.CandidateID) || !validTeamIdentifier(r.BaselineID) || !teamVisualPixelPositive(r.Revision) || !teamVisualPixelSHA(r.ManifestRawSHA256) || !teamVisualPixelSHA(r.ManifestDigest) || !validTeamIdentifier(r.StateID) || !validTeamIdentifier(r.ReferenceImageID) || !teamVisualPixelSHA(r.EnvironmentDigest) || !teamVisualPixelSHA(r.DataFixtureSHA256) || !teamVisualPixelSHA(r.SourceDigest) || !teamVisualPixelArtifact(r.ArtifactRef) || !teamVisualPixelPath(r.Path) || !teamVisualPixelSHA(r.SHA256) || r.SizeBytes < 1 || r.SizeBytes > teamVisualPixelFileLimit || r.MimeType != "image/png" || !teamVisualCompositionDimensions(r.Width, r.Height) || p.Reference.SourceRunID != r.SourceRunID || p.Reference.CandidateID != r.CandidateID || p.Reference.StateID != r.StateID || strings.EqualFold(r.Path, b.OutputPath) {
		return nil, invalid
	}
	var bytes, pixels int64
	for i, layer := range b.Layers {
		declared := p.Layers[i]
		source := layer.Source
		o := source.Origin
		if layer.Index != int64(i) || layer.LayerID != declared.LayerID || source.Path != declared.Path || o.TaskKey != declared.SourceTaskKey || layer.X != declared.X || layer.Y != declared.Y || layer.Opacity != declared.Opacity || layer.Clip != declared.Clip || !teamVisualPixelSHA(source.SHA256) || source.SizeBytes < 1 || source.SizeBytes > teamVisualPixelFileLimit || source.MimeType != "image/png" || !teamVisualCompositionDimensions(source.Width, source.Height) {
			return nil, invalid
		}
		if o.RunID != s.RunID || o.TaskID == s.TaskID || !teamVisualPixelID(o.TaskID) || !validTeamIdentifier(o.RoleKey) || !teamVisualPixelPositive(o.PlanVersion) || !teamVisualPixelPositive(o.WorkerEpoch) || !teamVisualPixelID(o.InputSnapshotID) || !teamVisualPixelID(o.SubmissionID) || !teamVisualPixelSHA(o.ResultDigest) || !teamVisualPixelSHA(o.SourceBundleDigest) || !validTeamIdentifier(o.AcceptanceOwner) || !teamVisualPixelArtifact(o.ArtifactRef) || !validateTeamVisualCompositionProducer(o.Producer, o.ArtifactRef) {
			return nil, invalid
		}
		if o.Access != "accepted_dependency" && (o.Access != "assigned_review" || o.AcceptanceOwner != s.RoleKey) {
			return nil, invalid
		}
		if strings.HasPrefix(o.ArtifactRef, "artifact:") && !strings.HasSuffix(o.ArtifactRef, ":"+source.Path) {
			return nil, invalid
		}
		bytes += source.SizeBytes
		pixels += source.Width * source.Height
		if bytes > 268435456 || pixels > 67108864 {
			return nil, invalid
		}
	}
	canonical, err := jcs.Transform(raw)
	if err != nil || string(canonical) != string(raw) {
		return nil, invalid
	}
	return &b, nil
}

func teamVisualCompositionCoverage(layer teamVisualCompositionBoundLayer, canvas teamVisualCompositionCanvas) teamVisualCompositionRect {
	x0 := max(int64(0), max(layer.X, layer.Clip.X))
	y0 := max(int64(0), max(layer.Y, layer.Clip.Y))
	x1 := min(canvas.Width, min(layer.X+layer.Source.Width, layer.Clip.X+layer.Clip.Width))
	y1 := min(canvas.Height, min(layer.Y+layer.Source.Height, layer.Clip.Y+layer.Clip.Height))
	if x1 <= x0 || y1 <= y0 {
		return teamVisualCompositionRect{}
	}
	return teamVisualCompositionRect{X: x0, Y: y0, Width: x1 - x0, Height: y1 - y0}
}

func parseTeamVisualCompositionResult(raw []byte, b teamVisualCompositionBinding, digest string) (*teamVisualCompositionFacts, error) {
	invalid := teamVisualCompositionError("result_invalid")
	var result teamVisualCompositionResult
	if decodeTeamVisualCompositionJSON(raw, teamVisualCompositionResultLimit, &result) != nil {
		return nil, invalid
	}
	f := result.Facts
	e := f.Execution
	if f.Schema != "team-visual-asset-composition-result/v1" || f.ToolName != teamVisualCompositionTool || !teamVisualPixelSHA(digest) || f.BindingDigest != digest || f.RecipeSHA256 != b.Recipe.SHA256 || f.Scope != b.Scope || !teamVisualPixelID(e.OperationID) || !teamVisualPixelID(e.GrantID) || !teamVisualPixelID(e.StartID) || !teamVisualPixelSHA(e.VisualBindingDigest) || len(f.Files) != len(b.Layers) {
		return nil, invalid
	}
	allVerified := true
	for i, file := range f.Files {
		layer := b.Layers[i]
		if file.Index != int64(i) || file.LayerID != layer.LayerID || file.Path != layer.Source.Path || file.ExpectedSHA256 != layer.Source.SHA256 {
			return nil, invalid
		}
		if file.Observed != nil && (!teamVisualPixelSHA(file.Observed.SHA256) || file.Observed.SizeBytes < 1 || file.Observed.SizeBytes > teamVisualPixelFileLimit) {
			return nil, invalid
		}
		switch file.Status {
		case "verified":
			if file.ReasonCode != "none" || file.Observed == nil || file.Observed.SHA256 != layer.Source.SHA256 || file.Observed.SizeBytes != layer.Source.SizeBytes {
				return nil, invalid
			}
		case "unavailable":
			if file.Observed != nil || !teamStringContains([]string{"not_found", "not_regular", "path_changed", "unsupported_png", "budget_exceeded", "canceled", "read_failed"}, file.ReasonCode) {
				return nil, invalid
			}
			allVerified = false
		case "not_read":
			if file.Observed != nil || file.ReasonCode != "not_attempted" {
				return nil, invalid
			}
			allVerified = false
		case "mismatch":
			if !teamStringContains([]string{"sha_mismatch", "size_mismatch", "dimensions_mismatch"}, file.ReasonCode) {
				return nil, invalid
			}
			if file.ReasonCode == "sha_mismatch" && (file.Observed == nil || file.Observed.SHA256 == layer.Source.SHA256) {
				return nil, invalid
			}
			if file.ReasonCode == "size_mismatch" && (file.Observed == nil || file.Observed.SizeBytes == layer.Source.SizeBytes) {
				return nil, invalid
			}
			allVerified = false
		default:
			return nil, invalid
		}
	}
	if f.Status == "blocked" {
		if result.Success || f.Composition != nil || len(result.Artifacts) != 0 || !teamStringContains([]string{"source_unavailable", "source_changed", "unsupported_png", "budget_exceeded", "write_failed", "output_conflict"}, f.ReasonCode) {
			return nil, invalid
		}
		return &f, nil
	}
	c := f.Composition
	if f.Status != "completed" || !result.Success || !allVerified || f.ReasonCode != "none" || c == nil || c.Schema != "team-visual-composition-pixels/v1" || c.Profile != teamVisualCompositionProfile || !teamVisualPixelSHA(c.PNGSHA256) || !teamVisualPixelSHA(c.RGBASHA256) || c.PNGSize < 1 || c.PNGSize > teamVisualPixelFileLimit || c.Width != b.Canvas.Width || c.Height != b.Canvas.Height || len(c.Layers) != len(b.Layers) || len(result.Artifacts) != 1 {
		return nil, invalid
	}
	a := result.Artifacts[0]
	if a.Path != b.OutputPath || a.Digest != c.PNGSHA256 || a.State != "completed" {
		return nil, invalid
	}
	for i, fact := range c.Layers {
		layer := b.Layers[i]
		coverage := teamVisualCompositionCoverage(layer, b.Canvas)
		if fact.Index != int64(i) || fact.SourceSHA256 != layer.Source.SHA256 || fact.SourceSize != layer.Source.SizeBytes || fact.SourceWidth != layer.Source.Width || fact.SourceHeight != layer.Source.Height || fact.X != layer.X || fact.Y != layer.Y || fact.Opacity != layer.Opacity || fact.Clip != layer.Clip || fact.Coverage != coverage || fact.SampledPixels != coverage.Width*coverage.Height {
			return nil, invalid
		}
	}
	return &f, nil
}
