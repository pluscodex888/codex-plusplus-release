package service

import (
	"math"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const teamAssetManifestSchema = "team-asset-manifest/v1"

const teamAssetManifestInstruction = "If the frozen schema includes asset_manifest, use team-asset-manifest/v1 for processed image resources. Lead-art delivery of completed crop/resize artifacts requires the complete declared resource manifest. Copy exact artifact_ref, operation_ref, path, output digest/dimensions and source_ref=file:<original-relative-path>, source_digest from acknowledged image facts; cite that operation in evidence. Logical size times scale must equal actual pixel size and any @Nx filename suffix must match scale. Theme, state, usage and license are metadata claims; write unknown rather than inventing them. The manifest is not independent visual acceptance. Ordinary main-program image tools remain independently usable; a supplied manifest is still strictly checked. If the frozen schema omits the field, do not add it.\n\n"

var teamAssetScaleSuffix = regexp.MustCompile(`@([0-9]+(?:\.[0-9]+)?)x$`)

func teamRoleMayExportAssets(bundle TeamRoleBundle) bool {
	return (bundle.RoleSnapshot.RoleKey == model.TeamRoleLeadArt || bundle.RoleSnapshot.RoleKey == model.TeamRoleMainProgram) &&
		(teamStringContains(bundle.AllowedTools, "crop_image") || teamStringContains(bundle.AllowedTools, "resize_image")) &&
		bundle.Purpose != teamDesignDocumentPurpose && bundle.Purpose != teamInitialDecomposition
}

// Only the actual frozen schema can enable a new requirement. Recomputing the
// current schema here would retroactively change historical task contracts.
func teamAssetManifestEnabled(bundle TeamRoleBundle) bool {
	properties, ok := bundle.RoleResultJSONSchema["properties"].(map[string]any)
	return ok && properties["asset_manifest"] != nil && teamRoleMayExportAssets(bundle)
}

func validateTeamAssetManifest(bundle TeamRoleBundle, result dto.TeamRoleResult, trusted map[string]TeamRoleEvidenceFact, evidence map[string]bool) error {
	// Preserve the existing bounded report-correction path. A new rejection code
	// would leave a known-invalid report outside the client's recovery protocol.
	invalid := teamProtocolError("team_role_evidence_required", 422, "asset manifest must match delivered image artifacts, original sources, dimensions and scale; correct metadata using existing tool evidence only")
	enabled := teamAssetManifestEnabled(bundle)
	if result.AssetManifest == nil && !enabled {
		return nil // Historical frozen bundles stay usable without new fields.
	}
	if !enabled {
		return invalid
	}
	images := map[string]teamImageOperationFacts{}
	for ref, fact := range trusted {
		if fact.Kind != "artifact" || fact.State != "completed" || len(fact.ImageFacts) == 0 {
			continue
		}
		var image teamImageOperationFacts
		if common.DecodeJsonStrict(fact.ImageFacts, &image) == nil && image.Schema == "team-image-operation/v1" && isTeamImageTransform(image.Operation) && image.Output != nil {
			images[ref] = image
		}
	}
	manifest := result.AssetManifest
	if manifest == nil {
		if result.Outcome == "delivered" && len(images) != 0 &&
			(bundle.RoleSnapshot.RoleKey == model.TeamRoleLeadArt || bundle.Responsibility.ActingFor == model.TeamRoleLeadArt) {
			return invalid
		}
		return nil
	}
	if manifest.Schema != teamAssetManifestSchema || len(manifest.Assets) == 0 || len(manifest.Assets) > 128 {
		return invalid
	}
	deliveries := map[string]bool{}
	for _, deliverable := range result.Deliverables {
		if _, ok := images[deliverable.ArtifactRef]; ok {
			if deliveries[deliverable.ArtifactRef] {
				return invalid
			}
			deliveries[deliverable.ArtifactRef] = true
		}
	}
	if len(deliveries) != len(manifest.Assets) {
		return invalid
	}
	var specified map[string]string
	if teamAssetManifestSpecLinked(bundle) {
		var present bool
		var err error
		specified, present, err = teamAssetManifestSpecAssets(bundle)
		if err != nil || !present {
			return invalid
		}
	}
	ids, paths, refs := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, asset := range manifest.Assets {
		if specified != nil && specified[asset.AssetID] != asset.Path {
			return invalid
		}
		image, exists := images[asset.ArtifactRef]
		if !exists || !deliveries[asset.ArtifactRef] || !validTeamIdentifier(asset.AssetID) || ids[asset.AssetID] || paths[strings.ToLower(asset.Path)] || refs[asset.ArtifactRef] {
			return invalid
		}
		out := image.Output
		parts := strings.SplitN(asset.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" || asset.OperationRef != "operation:"+parts[1] || parts[2] != out.Path || !evidence[asset.OperationRef] {
			return invalid
		}
		op, ok := trusted[asset.OperationRef]
		if !ok || op.Kind != "tool_result" || op.State != "completed" || !teamAssetManifestFactsEqual(op.ImageFacts, trusted[asset.ArtifactRef].ImageFacts) {
			return invalid
		}
		if !validTeamImageOperationPath(asset.Path) || asset.Path != out.Path || asset.Digest != out.SHA256 || asset.Digest != trusted[asset.ArtifactRef].Digest ||
			asset.Format != "png" || out.MimeType != "image/png" || strings.ToLower(path.Ext(asset.Path)) != ".png" || asset.Width != out.Width || asset.Height != out.Height ||
			asset.Width <= 0 || asset.Height <= 0 || asset.Width > teamImageOperationSideLimit || asset.Height > teamImageOperationSideLimit ||
			asset.SourceRef != "file:"+image.Source.Path || asset.SourceDigest != image.Source.SHA256 || asset.SourceDigest != out.SourceSHA256 || asset.SourceDigest == "" {
			return invalid
		}
		for _, n := range []float64{asset.Scale, asset.LogicalWidth, asset.LogicalHeight} {
			if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n > teamImageOperationSideLimit {
				return invalid
			}
		}
		if math.Abs(asset.LogicalWidth*asset.Scale-float64(asset.Width)) > 1e-6 || math.Abs(asset.LogicalHeight*asset.Scale-float64(asset.Height)) > 1e-6 {
			return invalid
		}
		stem := strings.TrimSuffix(path.Base(asset.Path), path.Ext(asset.Path))
		if match := teamAssetScaleSuffix.FindStringSubmatch(stem); match != nil {
			scale, err := strconv.ParseFloat(match[1], 64)
			if err != nil || scale != asset.Scale {
				return invalid
			}
		}
		for _, text := range []string{asset.Theme, asset.State, asset.Usage, asset.License} {
			if strings.TrimSpace(text) == "" || len(text) > 2048 || !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
				return invalid
			}
		}
		ids[asset.AssetID], paths[strings.ToLower(asset.Path)], refs[asset.ArtifactRef] = true, true, true
	}
	return nil
}

// The actual frozen enum is the opt-in. Old schemas are never regenerated to
// retroactively impose a new requirement on previously accepted task inputs.
func teamAssetManifestSpecLinked(bundle TeamRoleBundle) bool {
	var value any = bundle.RoleResultJSONSchema
	for _, key := range []string{"properties", "asset_manifest", "properties", "assets", "items", "properties", "asset_id"} {
		object, ok := value.(map[string]any)
		if !ok {
			return false
		}
		value = object[key]
	}
	object, ok := value.(map[string]any)
	if !ok {
		return false
	}
	_, present := object["enum"]
	return present
}

func teamAssetManifestSpecAssets(bundle TeamRoleBundle) (map[string]string, bool, error) {
	assets, paths := map[string]string{}, map[string]string{}
	present := false
	for _, input := range bundle.Inputs {
		if !strings.HasPrefix(input.Key, "image_self_policy_") {
			continue
		}
		present = true
		policy, _, err := parseTeamImageSelfPolicy([]byte(input.Body))
		if err != nil {
			return nil, true, err
		}
		request, err := common.Marshal(teamImageSelfArgs{Mode: "self", SpecPath: policy.Spec.Path, SpecSHA256: policy.Spec.SHA256, PolicyDigest: input.Digest})
		if err != nil {
			return nil, true, err
		}
		_, spec, err := selectTeamImageSelfPolicy(bundle, request)
		if err != nil {
			return nil, true, err
		}
		for _, asset := range spec.AssetList {
			oldPath, hasID := assets[asset.AssetID]
			oldID, hasPath := paths[strings.ToLower(asset.Path)]
			if hasID && oldPath != asset.Path || hasPath && oldID != asset.AssetID {
				return nil, true, teamImageSelfPolicyInvalid()
			}
			assets[asset.AssetID], paths[strings.ToLower(asset.Path)] = asset.Path, asset.AssetID
		}
	}
	return assets, present, nil
}

func constrainTeamAssetManifestSpec(schema map[string]any, bundle TeamRoleBundle) {
	assets, present, err := teamAssetManifestSpecAssets(bundle)
	if !present {
		return
	}
	ids, paths := []string{}, []string{}
	if err == nil {
		for id, path := range assets {
			ids, paths = append(ids, id), append(paths, path)
		}
	} else {
		// An empty enum rejects the entire client format, even needs_input.
		// Empty identifiers are never valid delivered assets, but this standard
		// nonempty enum keeps the optional-manifest recovery report usable.
		ids, paths = []string{""}, []string{""}
	}
	sort.Strings(ids)
	sort.Strings(paths)
	properties := schema["properties"].(map[string]any)["assets"].(map[string]any)["items"].(map[string]any)["properties"].(map[string]any)
	// Malformed policy cannot silently become an unconstrained manifest. An
	// honest needs_input report without a manifest remains independently usable.
	properties["asset_id"].(map[string]any)["enum"] = ids
	properties["path"].(map[string]any)["enum"] = paths
}

func teamAssetManifestFactsEqual(a, b []byte) bool {
	left, err := TeamJSONDigest(a)
	if err != nil {
		return false
	}
	right, err := TeamJSONDigest(b)
	return err == nil && left == right
}
