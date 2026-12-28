package service

import (
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
)

const (
	teamVisualManifestLimit = teamImageVerificationSpecLimit
	teamVisualDecisionLimit = teamTaskFileSpecLimit
	teamVisualUserTextLimit = 8000
	teamVisualSafeInteger   = 9007199254740991
)

// This deliberately contains no Approved, Accepted or CanExecute field. Both
// digests describe input only, even when the requested decision is "approve".
type TeamVisualDesignContractEvidence struct {
	RawSHA256  string `json:"raw_sha256"`
	Digest     string `json:"digest"`
	ProofState string `json:"proof_state"`
}

func teamVisualDesignInvalid() error {
	return teamProtocolError("team_visual_design_invalid", 422, "visual design input is incomplete or does not match its declared scope")
}

// Exact recursive shape rejects Go's case-insensitive field aliases, omitted
// required fields and nulls. No DTO fields in this v1 contract are optional.
// JCS rejects unpaired escaped surrogates before Go could replace them.
func decodeTeamVisualDesign(raw []byte, limit int, out any) (*TeamVisualDesignContractEvidence, error) {
	if len(raw) == 0 || len(raw) > limit || !utf8.Valid(raw) {
		return nil, teamVisualDesignInvalid()
	}
	digest, err := TeamJSONDigest(raw)
	if err != nil || common.DecodeJsonStrict(raw, out) != nil {
		return nil, teamVisualDesignInvalid()
	}
	expectedRaw, err := common.Marshal(out)
	if err != nil {
		return nil, teamVisualDesignInvalid()
	}
	var supplied, expected any
	if common.Unmarshal(raw, &supplied) != nil || common.Unmarshal(expectedRaw, &expected) != nil || !teamVisualDesignExactShape(supplied, expected) {
		return nil, teamVisualDesignInvalid()
	}
	return &TeamVisualDesignContractEvidence{RawSHA256: TeamBytesDigest(raw), Digest: digest, ProofState: "requires_trusted_source"}, nil
}

func teamVisualDesignExactShape(value, expected any) bool {
	if value == nil || expected == nil {
		return false
	}
	switch v := value.(type) {
	case map[string]any:
		e, ok := expected.(map[string]any)
		if !ok || len(v) != len(e) {
			return false
		}
		for key, item := range v {
			target, exists := e[key]
			if !exists || !teamVisualDesignExactShape(item, target) {
				return false
			}
		}
	case []any:
		e, ok := expected.([]any)
		if !ok || len(v) != len(e) {
			return false
		}
		for i := range v {
			if !teamVisualDesignExactShape(v[i], e[i]) {
				return false
			}
		}
	}
	return true
}

func validTeamVisualDesignScope(scope dto.TeamVisualDesignScope) bool {
	teamID, err := strconv.ParseInt(scope.TeamID, 10, 64)
	if err != nil || teamID < 1 || teamID > teamVisualSafeInteger || strconv.FormatInt(teamID, 10) != scope.TeamID || scope.UserID <= 0 || int64(scope.UserID) > math.MaxInt32 || scope.TemplateKey != model.TeamTemplateHeavy || !teamSHA256Digest(scope.ConfigSnapshotDigest) {
		return false
	}
	for _, id := range []string{scope.AnswerUserID, scope.SessionID, scope.ClientInstanceID, scope.WorkspaceID, scope.WorkspaceEpoch} {
		if !validTeamIdentifier(id) {
			return false
		}
	}
	return teamDocumentRegistryControlID(scope.ProjectID) && teamDocumentRegistryControlID(scope.RunID)
}

func teamVisualDesignIDs(ids []string, maximum int) (map[string]bool, bool) {
	if len(ids) == 0 || len(ids) > maximum {
		return nil, false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !validTeamIdentifier(id) || seen[id] {
			return nil, false
		}
		seen[id] = true
	}
	return seen, true
}

func validTeamVisualDesignText(text string, limit int) bool {
	if len(text) == 0 || len(text) > limit || !utf8.ValidString(text) || strings.TrimSpace(text) == "" {
		return false
	}
	visible := false
	for _, r := range text {
		if unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' {
			return false
		}
		if !unicode.IsSpace(r) && !unicode.IsControl(r) && !unicode.Is(unicode.Cf, r) {
			visible = true
		}
	}
	return visible
}

func validTeamVisualDesignDocument(ref dto.TeamVisualDesignDocumentRef) bool {
	return strings.HasPrefix(ref.Ref, "file:") && validTeamVerificationPath(strings.TrimPrefix(ref.Ref, "file:")) && teamSHA256Digest(ref.SHA256)
}

func validTeamVisualDesignArtifact(ref string) bool {
	if strings.HasPrefix(ref, "image-artifact:") {
		return teamDocumentRegistryControlID(strings.TrimPrefix(ref, "image-artifact:"))
	}
	if strings.HasPrefix(ref, "artifact:") {
		parts := strings.SplitN(strings.TrimPrefix(ref, "artifact:"), ":", 2)
		return len(parts) == 2 && teamDocumentRegistryControlID(parts[0]) && validTeamVerificationPath(parts[1])
	}
	return false
}

// ValidateTeamVisualDesignManifest is pure structural validation against a
// caller-supplied expected scope. It does not authenticate that scope, load any
// artifact/document or prove that a design was displayed or approved.
func ValidateTeamVisualDesignManifest(raw []byte, expectedScope dto.TeamVisualDesignScope) (*dto.TeamVisualDesignManifest, *TeamVisualDesignContractEvidence, error) {
	var manifest dto.TeamVisualDesignManifest
	proof, err := decodeTeamVisualDesign(raw, teamVisualManifestLimit, &manifest)
	if err != nil {
		return nil, nil, err
	}
	if manifest.Schema != dto.TeamVisualDesignManifestSchema || !validTeamVisualDesignScope(expectedScope) || manifest.Scope != expectedScope || !teamDocumentRegistryControlID(manifest.InputSnapshotID) || !teamSHA256Digest(manifest.GoalAnchorDigest) {
		return nil, nil, teamVisualDesignInvalid()
	}
	if err := validateTeamVisualDesignContent(manifest); err != nil {
		return nil, nil, err
	}
	return &manifest, proof, nil
}

// Drafts and bound manifests share the same complete image/state content
// contract. Identity is checked separately, never synthesized for a draft.
func validateTeamVisualDesignContent(manifest dto.TeamVisualDesignManifest) error {
	if !validTeamIdentifier(manifest.BaselineID) || manifest.Revision < 1 || manifest.Revision > teamVisualSafeInteger {
		return teamVisualDesignInvalid()
	}
	requirements, ok := teamVisualDesignIDs(manifest.RequirementIDs, teamImageVerificationCheckLimit)
	if !ok || len(manifest.Images) == 0 || len(manifest.Images) > teamImageVerificationAssetLimit || len(manifest.States) == 0 || len(manifest.States) > teamImageVerificationAssetLimit {
		return teamVisualDesignInvalid()
	}
	images, artifacts := map[string]bool{}, map[string]bool{}
	var totalPixels int64
	for _, image := range manifest.Images {
		artifactKey := strings.ToLower(image.ArtifactRef)
		if !validTeamIdentifier(image.ImageID) || images[image.ImageID] || artifacts[artifactKey] || !validTeamVisualDesignArtifact(image.ArtifactRef) || !teamSHA256Digest(image.SHA256) || image.WidthPX < 1 || image.WidthPX > 16384 || image.HeightPX < 1 || image.HeightPX > 16384 || image.WidthPX*image.HeightPX > 64*1024*1024 {
			return teamVisualDesignInvalid()
		}
		totalPixels += image.WidthPX * image.HeightPX
		if totalPixels > teamImageVerificationTotalPixels {
			return teamVisualDesignInvalid()
		}
		images[image.ImageID], artifacts[artifactKey] = true, true
	}
	states, usedImages, covered := map[string]bool{}, map[string]bool{}, map[string]bool{}
	documents := map[string]dto.TeamVisualDesignDocumentRef{}
	for _, state := range manifest.States {
		ids, valid := teamVisualDesignIDs(state.RequirementIDs, teamImageVerificationCheckLimit)
		if !valid || !validTeamIdentifier(state.StateID) || states[state.StateID] || !validTeamIdentifier(state.PageID) || !images[state.ReferenceImageID] || !validTeamVisualDesignDocument(state.DataFixture) || !validTeamVisualDesignDocument(state.DataLayoutContract) || !validTeamVisualDesignDocument(state.LayerSpecification) {
			return teamVisualDesignInvalid()
		}
		for id := range ids {
			if !requirements[id] {
				return teamVisualDesignInvalid()
			}
			covered[id] = true
		}
		e := state.Environment
		if !validTeamVisualDesignDocument(e.Document) || !teamSHA256Digest(e.FontSetSHA256) || e.ViewportWidth < 1 || e.ViewportWidth > 16384 || e.ViewportHeight < 1 || e.ViewportHeight > 16384 || math.IsNaN(e.DPR) || math.IsInf(e.DPR, 0) || e.DPR < 0.1 || e.DPR > 8 || math.IsNaN(e.Zoom) || math.IsInf(e.Zoom, 0) || e.Zoom < 0.1 || e.Zoom > 8 || e.ColorProfile != "srgb" {
			return teamVisualDesignInvalid()
		}
		for _, document := range []dto.TeamVisualDesignDocumentRef{e.Document, state.DataFixture, state.DataLayoutContract, state.LayerSpecification} {
			key := strings.ToLower(document.Ref)
			if original, exists := documents[key]; exists && original != document {
				return teamVisualDesignInvalid()
			}
			documents[key] = document
		}
		for _, text := range []string{e.OSBuild, e.BrowserBuild, e.Locale, e.Theme} {
			if !validTeamVisualDesignText(text, 256) {
				return teamVisualDesignInvalid()
			}
		}
		states[state.StateID], usedImages[state.ReferenceImageID] = true, true
	}
	if len(covered) != len(requirements) || len(usedImages) != len(images) {
		return teamVisualDesignInvalid()
	}
	return nil
}

// ValidateTeamVisualDesignDecision binds the proposed decision to a freshly
// parsed complete manifest and selected state/requirement union. It deliberately
// does not interpret user text, resolve display receipts, check event ordering,
// persist decisions, grant permission or generate visual acceptance facts.
func ValidateTeamVisualDesignDecision(raw, manifestRaw []byte, expectedScope dto.TeamVisualDesignScope) (*dto.TeamVisualDesignDecision, *TeamVisualDesignContractEvidence, error) {
	manifest, manifestProof, err := ValidateTeamVisualDesignManifest(manifestRaw, expectedScope)
	if err != nil {
		return nil, nil, err
	}
	var decision dto.TeamVisualDesignDecision
	proof, err := decodeTeamVisualDesign(raw, teamVisualDecisionLimit, &decision)
	if err != nil {
		return nil, nil, err
	}
	if decision.Schema != dto.TeamVisualDesignDecisionSchema || decision.Scope != expectedScope || !teamDocumentRegistryControlID(decision.CandidateID) || decision.BaselineID != manifest.BaselineID || decision.Revision != manifest.Revision || decision.ManifestDigest != manifestProof.Digest || !teamStringContains([]string{"approve", "reject", "revoke"}, decision.Decision) || decision.ExpectedDecisionVersion < 0 || decision.ExpectedDecisionVersion > teamVisualSafeInteger || !validTeamIdentifier(decision.IdempotencyKey) {
		return nil, nil, teamVisualDesignInvalid()
	}
	selected, valid := teamVisualDesignIDs(decision.StateIDs, teamImageVerificationAssetLimit)
	requirements, validRequirements := teamVisualDesignIDs(decision.RequirementIDs, teamImageVerificationCheckLimit)
	if !valid || !validRequirements {
		return nil, nil, teamVisualDesignInvalid()
	}
	covered, matched := map[string]bool{}, 0
	for _, state := range manifest.States {
		if selected[state.StateID] {
			matched++
			for _, id := range state.RequirementIDs {
				covered[id] = true
			}
		}
	}
	if matched != len(selected) || len(requirements) != len(covered) {
		return nil, nil, teamVisualDesignInvalid()
	}
	for id := range requirements {
		if !covered[id] {
			return nil, nil, teamVisualDesignInvalid()
		}
	}
	event := decision.SourceEvent
	if !validTeamIdentifier(event.EventID) || !validTeamIdentifier(event.ClientTurnID) || !teamDocumentRegistryControlID(event.DisplayReceiptID) || !validTeamVisualDesignText(event.InputText, teamVisualUserTextLimit) || event.InputSHA256 != TeamBytesDigest([]byte(event.InputText)) || event.DisplayedManifestDigest != manifestProof.Digest {
		return nil, nil, teamVisualDesignInvalid()
	}
	return &decision, proof, nil
}
