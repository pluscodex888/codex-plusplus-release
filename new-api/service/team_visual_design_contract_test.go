package service

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

// Identities, images and documents here are synthetic contract inputs. There
// is no database, image/display execution, user authentication or authorization.
func visualDesignFixture(t *testing.T) (dto.TeamVisualDesignManifest, dto.TeamVisualDesignDecision, []byte) {
	t.Helper()
	doc := func(name string) dto.TeamVisualDesignDocumentRef {
		return dto.TeamVisualDesignDocumentRef{Ref: "file:" + name, SHA256: TeamBytesDigest([]byte(name))}
	}
	scope := dto.TeamVisualDesignScope{UserID: 1, AnswerUserID: "answer-user-1", TeamID: "11", TemplateKey: "heavy", ConfigSnapshotDigest: TeamBytesDigest([]byte("frozen-config")), ProjectID: strings.Repeat("1", 32), RunID: strings.Repeat("2", 32), SessionID: "native-session", ClientInstanceID: "client-1", WorkspaceID: "workspace-1", WorkspaceEpoch: "epoch-1"}
	manifest := dto.TeamVisualDesignManifest{Schema: dto.TeamVisualDesignManifestSchema, Scope: scope, BaselineID: "checkout-design", Revision: 1, InputSnapshotID: strings.Repeat("3", 32), GoalAnchorDigest: TeamBytesDigest([]byte("original-goal")), RequirementIDs: []string{"checkout-default", "checkout-error"}, Images: []dto.TeamVisualDesignImage{}, States: []dto.TeamVisualDesignState{}}
	for i, id := range []string{"default", "error"} {
		imageID := "image-" + id
		ref := "image-artifact:" + strings.Repeat(fmt.Sprint(i+4), 32)
		if i == 1 {
			ref = "artifact:" + strings.Repeat("5", 32) + ":design/error.png"
		}
		manifest.Images = append(manifest.Images, dto.TeamVisualDesignImage{ImageID: imageID, ArtifactRef: ref, SHA256: TeamBytesDigest([]byte(imageID)), WidthPX: 1280, HeightPX: 720})
		manifest.States = append(manifest.States, dto.TeamVisualDesignState{StateID: id, PageID: "checkout", RequirementIDs: []string{manifest.RequirementIDs[i]}, ReferenceImageID: imageID,
			Environment: dto.TeamVisualDesignEnvironment{Document: doc("environment.json"), OSBuild: "FixtureOS build 1", BrowserBuild: "FixtureBrowser build 2 🚀", FontSetSHA256: TeamBytesDigest([]byte("font-set")), ViewportWidth: 1280, ViewportHeight: 720, DPR: 1, Zoom: 1, ColorProfile: "srgb", Locale: "zh-CN", Theme: "light"}, DataFixture: doc(id + "-data.json"), DataLayoutContract: doc("data-layout.json"), LayerSpecification: doc("layers.json")})
	}
	raw := visualDesignJSON(t, manifest)
	digest, err := TeamJSONDigest(raw)
	require.NoError(t, err)
	text := "\ufeff确认默认状态的这版图。\r\n中文 🚀"
	decision := dto.TeamVisualDesignDecision{Schema: dto.TeamVisualDesignDecisionSchema, Scope: scope, CandidateID: strings.Repeat("6", 32), BaselineID: manifest.BaselineID, Revision: manifest.Revision, ManifestDigest: digest, Decision: "approve", StateIDs: []string{"default"}, RequirementIDs: []string{"checkout-default"}, ExpectedDecisionVersion: 0, IdempotencyKey: "decision-key-1", SourceEvent: dto.TeamVisualDesignUserEvent{EventID: "native-user-event-1", ClientTurnID: "native-turn-1", InputText: text, InputSHA256: TeamBytesDigest([]byte(text)), DisplayReceiptID: strings.Repeat("7", 32), DisplayedManifestDigest: digest}}
	return manifest, decision, raw
}

func visualDesignJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func TestTeamVisualDesignContractValidInputsRemainUnverified(t *testing.T) {
	manifest, decision, raw := visualDesignFixture(t)
	parsed, evidence, err := ValidateTeamVisualDesignManifest(raw, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, manifest, *parsed)
	require.Equal(t, TeamBytesDigest(raw), evidence.RawSHA256)
	require.Equal(t, "requires_trusted_source", evidence.ProofState)
	for _, action := range []string{"approve", "reject", "revoke"} {
		t.Run(action, func(t *testing.T) {
			decision.Decision = action
			// Correct syntax is intentionally not a semantic user decision. The
			// next layer must resolve this exact event and displayed design.
			decision.SourceEvent.InputText = "This is fixture data, not an authenticated user approval."
			decision.SourceEvent.InputSHA256 = TeamBytesDigest([]byte(decision.SourceEvent.InputText))
			body := visualDesignJSON(t, decision)
			got, proof, err := ValidateTeamVisualDesignDecision(body, raw, manifest.Scope)
			require.NoError(t, err)
			require.Equal(t, decision, *got)
			require.Equal(t, "requires_trusted_source", proof.ProofState)
			require.Equal(t, TeamBytesDigest(body), proof.RawSHA256)
			var fields map[string]any
			require.NoError(t, common.Unmarshal(visualDesignJSON(t, proof), &fields))
			require.Len(t, fields, 3)
			require.NotContains(t, fields, "approved")
			require.NotContains(t, fields, "can_execute")
		})
	}
}

func TestTeamVisualDesignContractExpectedScopeIsNotPayloadAuthority(t *testing.T) {
	changes := map[string]func(*dto.TeamVisualDesignScope){
		"user":        func(s *dto.TeamVisualDesignScope) { s.UserID++ },
		"answer_user": func(s *dto.TeamVisualDesignScope) { s.AnswerUserID += "-other" },
		"team":        func(s *dto.TeamVisualDesignScope) { s.TeamID = "12" },
		"template":    func(s *dto.TeamVisualDesignScope) { s.TemplateKey = "small_elite" },
		"config":      func(s *dto.TeamVisualDesignScope) { s.ConfigSnapshotDigest = strings.Repeat("a", 64) },
		"project":     func(s *dto.TeamVisualDesignScope) { s.ProjectID = strings.Repeat("a", 32) },
		"run":         func(s *dto.TeamVisualDesignScope) { s.RunID = strings.Repeat("a", 32) },
		"session":     func(s *dto.TeamVisualDesignScope) { s.SessionID += "-other" },
		"client":      func(s *dto.TeamVisualDesignScope) { s.ClientInstanceID += "-other" },
		"workspace":   func(s *dto.TeamVisualDesignScope) { s.WorkspaceID += "-other" },
		"epoch":       func(s *dto.TeamVisualDesignScope) { s.WorkspaceEpoch += "-other" },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			manifest, decision, raw := visualDesignFixture(t)
			expected := manifest.Scope
			change(&manifest.Scope)
			_, proof, err := ValidateTeamVisualDesignManifest(visualDesignJSON(t, manifest), expected)
			requireTeamContextError(t, err, "team_visual_design_invalid")
			require.Nil(t, proof)
			change(&decision.Scope)
			_, proof, err = ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, expected)
			requireTeamContextError(t, err, "team_visual_design_invalid")
			require.Nil(t, proof)
		})
	}
	manifest, _, raw := visualDesignFixture(t)
	manifest.Scope.TemplateKey = "medium"
	_, _, err := ValidateTeamVisualDesignManifest(visualDesignJSON(t, manifest), manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
	_, _, err = ValidateTeamVisualDesignManifest(raw, dto.TeamVisualDesignScope{})
	requireTeamContextError(t, err, "team_visual_design_invalid")
}

func TestTeamVisualDesignContractManifestCompleteness(t *testing.T) {
	cases := map[string]func(*dto.TeamVisualDesignManifest){
		"missing_reference_image": func(m *dto.TeamVisualDesignManifest) { m.Images = m.Images[:1] },
		"uncovered_image":         func(m *dto.TeamVisualDesignManifest) { m.States[1].ReferenceImageID = m.States[0].ReferenceImageID },
		"duplicate_artifact":      func(m *dto.TeamVisualDesignManifest) { m.Images[1].ArtifactRef = m.Images[0].ArtifactRef },
		"case_ambiguous_artifact": func(m *dto.TeamVisualDesignManifest) {
			m.Images[0].ArtifactRef = "artifact:" + strings.Repeat("5", 32) + ":design/ERROR.png"
		},
		"url_is_not_artifact": func(m *dto.TeamVisualDesignManifest) { m.Images[0].ArtifactRef = "https://example.invalid/image.png" },
		"unsafe_artifact_path": func(m *dto.TeamVisualDesignManifest) {
			m.Images[0].ArtifactRef = "artifact:" + strings.Repeat("a", 32) + ":../image.png"
		},
		"duplicate_state":        func(m *dto.TeamVisualDesignManifest) { m.States[1].StateID = m.States[0].StateID },
		"uncovered_requirement":  func(m *dto.TeamVisualDesignManifest) { m.RequirementIDs = append(m.RequirementIDs, "uncovered") },
		"undeclared_requirement": func(m *dto.TeamVisualDesignManifest) { m.States[0].RequirementIDs = []string{"unknown"} },
		"duplicate_requirement": func(m *dto.TeamVisualDesignManifest) {
			m.RequirementIDs = append(m.RequirementIDs, m.RequirementIDs[0])
		},
		"empty_page":                     func(m *dto.TeamVisualDesignManifest) { m.States[0].PageID = "" },
		"empty_os_build":                 func(m *dto.TeamVisualDesignManifest) { m.States[0].Environment.OSBuild = " \r\n" },
		"empty_visible_font_environment": func(m *dto.TeamVisualDesignManifest) { m.States[0].Environment.BrowserBuild = "\ufeff\u200b" },
		"font_digest":                    func(m *dto.TeamVisualDesignManifest) { m.States[0].Environment.FontSetSHA256 = "missing" },
		"layout_missing":                 func(m *dto.TeamVisualDesignManifest) { m.States[0].DataLayoutContract.Ref = "" },
		"unsafe_document":                func(m *dto.TeamVisualDesignManifest) { m.States[0].DataFixture.Ref = "file:../private.json" },
		"conflicting_document_bytes":     func(m *dto.TeamVisualDesignManifest) { m.States[1].LayerSpecification.SHA256 = strings.Repeat("a", 64) },
		"case_ambiguous_document":        func(m *dto.TeamVisualDesignManifest) { m.States[1].LayerSpecification.Ref = "file:LAYERS.json" },
		"unsupported_color_profile":      func(m *dto.TeamVisualDesignManifest) { m.States[0].Environment.ColorProfile = "display-p3" },
		"zero_dpr":                       func(m *dto.TeamVisualDesignManifest) { m.States[0].Environment.DPR = 0 },
		"revision_not_js_safe":           func(m *dto.TeamVisualDesignManifest) { m.Revision = 9007199254740992 },
		"zero_dimensions":                func(m *dto.TeamVisualDesignManifest) { m.Images[0].WidthPX = 0 },
		"total_pixel_budget": func(m *dto.TeamVisualDesignManifest) {
			for i := range m.Images {
				m.Images[i].WidthPX, m.Images[i].HeightPX = 8192, 8192
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			manifest, _, _ := visualDesignFixture(t)
			change(&manifest)
			_, proof, err := ValidateTeamVisualDesignManifest(visualDesignJSON(t, manifest), manifest.Scope)
			requireTeamContextError(t, err, "team_visual_design_invalid")
			require.Nil(t, proof)
		})
	}
}

func TestTeamVisualDesignContractDecisionBindsExactVersionScopeAndInput(t *testing.T) {
	cases := map[string]func(*dto.TeamVisualDesignDecision){
		"late_revision":             func(d *dto.TeamVisualDesignDecision) { d.Revision++ },
		"different_baseline":        func(d *dto.TeamVisualDesignDecision) { d.BaselineID += "-other" },
		"changed_manifest":          func(d *dto.TeamVisualDesignDecision) { d.ManifestDigest = strings.Repeat("a", 64) },
		"wrong_displayed_design":    func(d *dto.TeamVisualDesignDecision) { d.SourceEvent.DisplayedManifestDigest = strings.Repeat("b", 64) },
		"unshown_state":             func(d *dto.TeamVisualDesignDecision) { d.StateIDs = []string{"not-in-manifest"} },
		"partial_requirement_union": func(d *dto.TeamVisualDesignDecision) { d.StateIDs = []string{"default", "error"} },
		"extra_requirement":         func(d *dto.TeamVisualDesignDecision) { d.RequirementIDs = append(d.RequirementIDs, "checkout-error") },
		"duplicate_state":           func(d *dto.TeamVisualDesignDecision) { d.StateIDs = append(d.StateIDs, d.StateIDs[0]) },
		"missing_original_event":    func(d *dto.TeamVisualDesignDecision) { d.SourceEvent.EventID = "" },
		"missing_display_receipt":   func(d *dto.TeamVisualDesignDecision) { d.SourceEvent.DisplayReceiptID = "" },
		"changed_user_text":         func(d *dto.TeamVisualDesignDecision) { d.SourceEvent.InputText += " modified" },
		"empty_user_text": func(d *dto.TeamVisualDesignDecision) {
			d.SourceEvent.InputText = "\ufeff \t"
			d.SourceEvent.InputSHA256 = TeamBytesDigest([]byte(d.SourceEvent.InputText))
		},
		"control_in_user_text": func(d *dto.TeamVisualDesignDecision) {
			d.SourceEvent.InputText = "confirm\x00"
			d.SourceEvent.InputSHA256 = TeamBytesDigest([]byte(d.SourceEvent.InputText))
		},
		"unknown_action":       func(d *dto.TeamVisualDesignDecision) { d.Decision = "ready_for_dev" },
		"negative_cas_version": func(d *dto.TeamVisualDesignDecision) { d.ExpectedDecisionVersion = -1 },
		"missing_idempotency":  func(d *dto.TeamVisualDesignDecision) { d.IdempotencyKey = "" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			manifest, decision, raw := visualDesignFixture(t)
			change(&decision)
			_, proof, err := ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
			requireTeamContextError(t, err, "team_visual_design_invalid")
			require.Nil(t, proof)
		})
	}
}

func TestTeamVisualDesignContractExactJSONAndUnicode(t *testing.T) {
	manifest, decision, raw := visualDesignFixture(t)
	decisionRaw := visualDesignJSON(t, decision)
	cases := map[string]struct {
		raw      []byte
		decision bool
	}{
		"duplicate_root":       {bytes.Replace(raw, []byte(`"revision":1`), []byte(`"revision":1,"revision":1`), 1), false},
		"escaped_duplicate":    {bytes.Replace(raw, []byte(`"revision":1`), []byte(`"revision":1,"\u0072evision":1`), 1), false},
		"case_alias":           {bytes.Replace(raw, []byte(`"browser_build"`), []byte(`"Browser_Build"`), 1), false},
		"nested_unknown":       {bytes.Replace(raw, []byte(`"os_build":`), []byte(`"user_approved":true,"os_build":`), 1), false},
		"null_array":           {bytes.Replace(raw, []byte(`"requirement_ids":["checkout-default","checkout-error"]`), []byte(`"requirement_ids":null`), 1), false},
		"fractional_revision":  {bytes.Replace(raw, []byte(`"revision":1`), []byte(`"revision":1.0`), 1), false},
		"missing_zero_version": {bytes.Replace(decisionRaw, []byte(`"expected_decision_version":0,`), nil, 1), true},
		"null_zero_version":    {bytes.Replace(decisionRaw, []byte(`"expected_decision_version":0`), []byte(`"expected_decision_version":null`), 1), true},
		"surrogate":            {bytes.Replace(raw, []byte(`FixtureOS build 1`), []byte(`\uD800`), 1), false},
		"invalid_utf8":         {bytes.Replace(raw, []byte(`FixtureOS build 1`), []byte{0xff}, 1), false},
		"json_bom":             {append([]byte{0xef, 0xbb, 0xbf}, raw...), false},
		"extra_value":          {append(bytes.Clone(raw), []byte(` {}`)...), false},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			var err error
			if test.decision {
				_, _, err = ValidateTeamVisualDesignDecision(test.raw, raw, manifest.Scope)
			} else {
				_, _, err = ValidateTeamVisualDesignManifest(test.raw, manifest.Scope)
			}
			requireTeamContextError(t, err, "team_visual_design_invalid")
		})
	}
	_, proof, err := ValidateTeamVisualDesignManifest(raw, manifest.Scope)
	require.NoError(t, err)
	escaped := bytes.ReplaceAll(raw, []byte("🚀"), []byte(`\ud83d\ude80`))
	_, escapedProof, err := ValidateTeamVisualDesignManifest(escaped, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, proof.Digest, escapedProof.Digest)
	require.NotEqual(t, proof.RawSHA256, escapedProof.RawSHA256)
	got, _, err := ValidateTeamVisualDesignDecision(decisionRaw, escaped, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, decision.SourceEvent.InputText, got.SourceEvent.InputText, "BOM, CRLF and astral text are preserved, not normalized")
}

func TestTeamVisualDesignContractBudgetsRejectInsteadOfTruncating(t *testing.T) {
	manifest, decision, raw := visualDesignFixture(t)
	padded := append(bytes.Clone(raw), bytes.Repeat([]byte(" "), teamVisualManifestLimit-len(raw))...)
	got, _, err := ValidateTeamVisualDesignManifest(padded, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, manifest, *got)
	_, _, err = ValidateTeamVisualDesignManifest(append(padded, ' '), manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
	decision.SourceEvent.InputText = strings.Repeat("中", 2666) + "ab" // exactly 8000 UTF-8 bytes
	decision.SourceEvent.InputSHA256 = TeamBytesDigest([]byte(decision.SourceEvent.InputText))
	body := visualDesignJSON(t, decision)
	body = append(body, bytes.Repeat([]byte(" "), teamVisualDecisionLimit-len(body))...)
	d, _, err := ValidateTeamVisualDesignDecision(body, raw, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, decision.SourceEvent.InputText, d.SourceEvent.InputText)
	_, _, err = ValidateTeamVisualDesignDecision(append(body, ' '), raw, manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
	decision.SourceEvent.InputText += "中"
	decision.SourceEvent.InputSHA256 = TeamBytesDigest([]byte(decision.SourceEvent.InputText))
	_, _, err = ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
	manifest, _, _ = visualDesignFixture(t)
	baseImage, baseState := manifest.Images[0], manifest.States[0]
	manifest.Images, manifest.States, manifest.RequirementIDs = nil, nil, nil
	for i := 0; i < 32; i++ {
		image, state := baseImage, baseState
		image.ImageID, image.ArtifactRef = fmt.Sprintf("image-%d", i), fmt.Sprintf("image-artifact:%032x", i+1)
		state.StateID, state.ReferenceImageID, state.RequirementIDs = fmt.Sprintf("state-%d", i), image.ImageID, nil
		for j := 0; j < 4; j++ {
			id := fmt.Sprintf("req-%d-%d", i, j)
			manifest.RequirementIDs = append(manifest.RequirementIDs, id)
			state.RequirementIDs = append(state.RequirementIDs, id)
		}
		manifest.Images, manifest.States = append(manifest.Images, image), append(manifest.States, state)
	}
	_, _, err = ValidateTeamVisualDesignManifest(visualDesignJSON(t, manifest), manifest.Scope)
	require.NoError(t, err)
	manifest.Images = append(manifest.Images, baseImage)
	_, _, err = ValidateTeamVisualDesignManifest(visualDesignJSON(t, manifest), manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
}

func TestTeamVisualDesignContractDigestsDoNotEnforceEventOrdering(t *testing.T) {
	manifest, decision, raw := visualDesignFixture(t)
	_, first, err := ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
	require.NoError(t, err)
	_, same, err := ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, first, same)
	decision.Decision = "revoke"
	_, changed, err := ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
	require.NoError(t, err)
	require.NotEqual(t, first.Digest, changed.Digest, "future persistence must reject changed input under the same idempotency key")
	decision.Decision = "approve"
	decision.ExpectedDecisionVersion = 0
	_, late, err := ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), raw, manifest.Scope)
	require.NoError(t, err)
	require.Equal(t, "requires_trusted_source", late.ProofState, "without durable ordering this is not a re-approval or permission")
	manifest.States[0].DataFixture.SHA256 = strings.Repeat("c", 64)
	_, _, err = ValidateTeamVisualDesignDecision(visualDesignJSON(t, decision), visualDesignJSON(t, manifest), manifest.Scope)
	requireTeamContextError(t, err, "team_visual_design_invalid")
}
