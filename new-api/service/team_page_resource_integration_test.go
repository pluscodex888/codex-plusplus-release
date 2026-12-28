package service

import (
	"bytes"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Test project specification, not a new production schema or acceptance gate.
// The three layer entries are in back-to-front order. Clip dimensions belong
// to their containing boxes and do not change the source image dimensions.
const teamPageResourceLayout = `{"viewport":[64,48],"layers":[
{"path":"assets/red-strip.png","x":8,"y":8,"width":24,"height":12,"clip_width":24,"clip_height":12},
{"path":"assets/red-strip.png","x":32,"y":8,"width":24,"height":12,"clip_width":24,"clip_height":12},
{"path":"assets/blue-square.png","x":20,"y":8,"width":24,"height":24,"clip_width":16,"clip_height":8}
]}`

func newTeamPageResourceIntegrationFixture(t *testing.T, configure func(*teamRuntimeCaptureSpec)) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	return newTeamPageResourceReviewFixture(t, configure, false, false)
}

func newTeamPageResourceReviewFixture(t *testing.T, configure func(*teamRuntimeCaptureSpec), review, shift bool) (*visualCompositionServiceFixture, *TeamRoleBundle, *dto.TeamExecutionGrant, TeamRoleInput) {
	t.Helper()
	layout := &teamVisualPixelSpecFile{Path: "docs/page-layout.json", Body: teamPageResourceLayout, SHA256: TeamBytesDigest([]byte(teamPageResourceLayout))}
	files := []teamVisualPixelSpecFile{
		{Path: "web/candidate/index.html", Body: `<!doctype html><html><head><link rel="stylesheet" href="/main.css"></head><body><div class="left" data-team-visual-id="left"><img src="/red.png" alt=""></div><div class="right" data-team-visual-id="right"><img src="/red.png" alt=""></div><div class="clip" data-team-visual-id="clip"><img src="/blue.png" alt=""></div></body></html>`},
		{Path: "web/candidate/main.css", Body: `html,body{margin:0;width:64px;height:48px;background:white;overflow:hidden}div{position:absolute;top:8px;height:12px;z-index:1}img{display:block;image-rendering:pixelated;width:24px;height:12px}.left{left:8px;width:24px}.right{left:32px;width:24px}.clip{left:20px;width:16px;height:8px;overflow:hidden;z-index:2}.clip img{width:24px;height:24px}`},
	}
	if shift {
		files[1].Body = strings.Replace(files[1].Body, ".left{left:8px", ".left{left:9px", 1)
	}
	manifest := teamRuntimeCaptureManifest{Schema: "team-runtime-candidate/v1", EntryResourceID: "entry"}
	for i := range files {
		files[i].SHA256 = TeamBytesDigest([]byte(files[i].Body))
		manifest.Resources = append(manifest.Resources, teamRuntimeCaptureResource{ID: []string{"entry", "style"}[i], Path: files[i].Path, RequestPath: []string{"/index.html", "/main.css"}[i], Kind: []string{"document", "stylesheet"}[i], MimeType: []string{"text/html", "text/css"}[i], SHA256: files[i].SHA256, SizeBytes: int64(len(files[i].Body)), Required: true})
	}
	for i, path := range []string{"red-strip.png", "blue-square.png"} {
		body := compositionServicePNG(t, path)
		manifest.Resources = append(manifest.Resources, teamRuntimeCaptureResource{ID: []string{"red", "blue"}[i], Path: "assets/" + path, RequestPath: []string{"/red.png", "/blue.png"}[i], Kind: "image", MimeType: "image/png", SHA256: TeamBytesDigest(body), SizeBytes: int64(len(body)), Required: true})
	}
	f, bundle, grant, input := newRuntimePageCaptureServiceFixtureWithPageReview(t, 64, 48, files, manifest, layout, review, func(spec *teamRuntimeCaptureSpec) {
		configure(spec)
		spec.Observations = []teamRuntimeCaptureObservation{{ID: "left", TestID: "left"}, {ID: "right", TestID: "right"}, {ID: "clip", TestID: "clip"}}
	})
	var stored model.TeamVisualDesignCandidate
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.visual.candidate.CandidateID).Error)
	var frozen dto.TeamVisualDesignManifest
	require.NoError(t, common.Unmarshal([]byte(stored.ManifestJSON), &frozen))
	require.Equal(t, dto.TeamVisualDesignDocumentRef{Ref: "file:" + layout.Path, SHA256: layout.SHA256}, frozen.States[0].DataLayoutContract)
	return f, bundle, grant, input
}

func TestTeamRuntimeCaptureImageSourceBoundaries(t *testing.T) {
	f, bundle, _, input := newTeamPageResourceIntegrationFixture(t, func(spec *teamRuntimeCaptureSpec) {
		spec.Viewport.WidthCSS, spec.Viewport.HeightCSS = 64, 48
	})
	capture, err := parseTeamRuntimePageCaptureBinding([]byte(input.Body))
	require.NoError(t, err)
	selected, _, err := selectTeamRuntimeCandidateBinding(*bundle, mustImageEvidenceJSON(t, teamRuntimeCandidateArgs{BindingDigest: capture.CandidateBindingSHA256}))
	require.NoError(t, err)
	var binding teamRuntimeCandidateBinding
	require.NoError(t, common.Unmarshal([]byte(selected.Body), &binding))
	manifest, err := parseTeamRuntimeCaptureManifest([]byte(binding.Manifest.Body))
	require.NoError(t, err)
	run, err := f.s.Read(t.Context(), f.owner, f.runID)
	require.NoError(t, err)
	task := f.task(t, "capture")
	var plan dto.TeamPlannedTask
	require.NoError(t, common.Unmarshal([]byte(task.Specification), &plan))
	var report dto.TeamRoleResult
	require.NoError(t, common.Unmarshal([]byte(f.source.ResultJSON), &report))
	resource := manifest.Resources[2]
	cases := []struct {
		name   string
		mutate func(*gorm.DB, *teamRuntimeCaptureResource, *teamRuntimeCandidateBinding, *dto.TeamPlannedTask)
	}{
		{"valid", nil},
		{"digest", func(_ *gorm.DB, r *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			r.SHA256 = TeamBytesDigest([]byte("wrong"))
		}},
		{"size", func(_ *gorm.DB, r *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			r.SizeBytes++
		}},
		{"mime", func(_ *gorm.DB, r *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			r.MimeType = "image/jpeg"
		}},
		{"path", func(_ *gorm.DB, r *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			r.Path = "assets/absent.png"
		}},
		{"source_bundle", func(_ *gorm.DB, _ *teamRuntimeCaptureResource, b *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			b.Source.SourceBundleDigest = TeamBytesDigest([]byte("wrong"))
		}},
		{"not_bound", func(_ *gorm.DB, _ *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, p *dto.TeamPlannedTask) {
			p.InputRefs = nil
		}},
		{"failed_operation", func(tx *gorm.DB, _ *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceOps[0].ID).UpdateColumn("state", "failed").Error)
		}},
		{"foreign_operation", func(tx *gorm.DB, _ *teamRuntimeCaptureResource, _ *teamRuntimeCandidateBinding, _ *dto.TeamPlannedTask) {
			require.NoError(t, tx.Model(&model.TeamToolOperation{}).Where("id = ?", f.sourceOps[0].ID).UpdateColumn("task_id", "foreign-task").Error)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tx := f.s.DB.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			r, b, p := resource, binding, plan
			if tc.mutate != nil {
				tc.mutate(tx, &r, &b, &p)
			}
			err := validateTeamRuntimePageCaptureImageSource(tx, *run, task, p, bundle.ReviewTargets, b, report, r, true)
			if tc.name == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestTeamRuntimeCaptureInheritedImageSource(t *testing.T) {
	f := imageOperationDownstream(t, true, true)
	bundle, err := f.s.PrepareRoleBundleFromPlan(t.Context(), f.owner, f.consumer.RunID, f.consumer.ID, "page-author-inputs", time.Now().Unix()+600)
	require.NoError(t, err)
	grant, err := f.s.IssueGrant(t.Context(), f.owner, f.consumer.RunID, f.consumer.ID, "client1")
	require.NoError(t, err)
	page := `<html><body><img src="/crop.png" alt=""></body></html>`
	op, err := f.s.AdmitToolOperation(t.Context(), f.owner, grant.GrantID, grant.Token, "client1", "page-write", "write_file", mustImageEvidenceJSON(t, map[string]any{"path": "web/page.html", "content": page}))
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(t.Context(), f.owner, op.ID, "client1", mustImageEvidenceJSON(t, map[string]any{"success": true, "exit_code": 0, "contentItems": []any{}, "artifacts": []any{map[string]any{"path": "web/page.html", "digest": TeamBytesDigest([]byte(page)), "state": "completed"}}}), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: grant.TaskID, RoleKey: grant.RoleKey, ContractVersion: bundle.Contract.ContractVersion, InputSnapshotID: bundle.InputSnapshotID, ActivityKind: bundle.ActivityKind, Outcome: "delivered", Summary: "Page author consumed accepted original image; deterministic service fixture, no browser", NextRecipient: model.TeamRoleRegressionTesting, Deliverables: []dto.TeamRoleDeliverable{}, Evidence: []dto.TeamRoleEvidence{}}
	result.Deliverables = []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":web/page.html", Digest: TeamBytesDigest([]byte(page)), Status: "draft", AcceptanceIDs: bundle.AcceptanceIDs}}
	result.Evidence = []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}
	raw := mustImageEvidenceJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, grant, "page-author-report", raw)
	proposal, err := f.s.SubmitRoleResult(t.Context(), f.owner, f.consumer.RunID, TeamRoleSubmitRequest{GrantID: grant.GrantID, GrantToken: grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw})
	require.NoError(t, err)
	commitTeamRoleCandidate(t, f.s, TeamContextService{DB: f.s.DB}, f.owner, proposal)
	run, err := f.s.Read(t.Context(), f.owner, f.consumer.RunID)
	require.NoError(t, err)
	author, submission, frozen, err := readTeamVisualPixelSource(f.s.DB, *run, f.consumer.ID)
	require.NoError(t, err)
	var facts teamImageOperationFacts
	require.NoError(t, common.Unmarshal(f.facts, &facts))
	require.NotNil(t, facts.Output)
	binding := teamRuntimeCandidateBinding{Source: teamRuntimeCandidateSource{TaskID: author.ID, SubmissionID: submission.ID, ResultDigest: submission.ResultDigest, SourceBundleDigest: frozen.Digest}}
	resource := teamRuntimeCaptureResource{ID: "inherited-image", Path: facts.Output.Path, Kind: "image", MimeType: facts.Output.MimeType, SHA256: facts.Output.SHA256, SizeBytes: facts.Output.SizeBytes}
	for _, mode := range []string{"valid", "dependency_removed", "not_accepted", "wrong_size", "wrong_hash"} {
		t.Run(mode, func(t *testing.T) {
			tx := f.s.DB.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			r := resource
			switch mode {
			case "dependency_removed":
				require.NoError(t, tx.Where("task_id = ? AND depends_on_id = ?", author.ID, f.source.ID).Delete(&model.TeamTaskDependency{}).Error)
			case "not_accepted":
				require.NoError(t, tx.Model(&model.TeamTask{}).Where("id = ?", f.source.ID).UpdateColumn("state", "handed_off").Error)
			case "wrong_size":
				r.SizeBytes++
			case "wrong_hash":
				r.SHA256 = TeamBytesDigest([]byte("wrong"))
			}
			err := validateTeamRuntimePageCaptureImageSource(tx, *run, model.TeamTask{}, dto.TeamPlannedTask{}, nil, binding, result, r, true)
			if mode == "valid" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func verifyTeamPageResourceIntegration(t *testing.T, f *visualCompositionServiceFixture, root, evidence string, actualPNG, nativeRaw []byte, manifest teamRuntimeCaptureManifest) {
	t.Helper()
	// Preserve real observations before any assertion, so a mismatch never
	// requires rerunning the browser just to obtain the failed screenshot.
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "PAGE.png"), actualPNG, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "NATIVE-RESULT.json"), nativeRaw, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "FROZEN-LAYOUT.json"), []byte(teamPageResourceLayout), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "RESOURCE-MANIFEST.json"), mustImageEvidenceJSON(t, manifest), 0600))
	var stored model.TeamVisualDesignCandidate
	require.NoError(t, f.s.DB.First(&stored, "id = ?", f.visual.candidate.CandidateID).Error)
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "FROZEN-CANDIDATE.json"), []byte(stored.ManifestJSON), 0600))
	var layout struct {
		Viewport []int `json:"viewport"`
		Layers   []struct {
			Path       string `json:"path"`
			X          int    `json:"x"`
			Y          int    `json:"y"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			ClipWidth  int    `json:"clip_width"`
			ClipHeight int    `json:"clip_height"`
		} `json:"layers"`
	}
	require.NoError(t, common.Unmarshal([]byte(teamPageResourceLayout), &layout))
	var frozen dto.TeamVisualDesignManifest
	require.NoError(t, common.Unmarshal([]byte(stored.ManifestJSON), &frozen))
	for _, state := range frozen.States {
		require.Equal(t, int64(layout.Viewport[0]), state.Environment.ViewportWidth)
		require.Equal(t, int64(layout.Viewport[1]), state.Environment.ViewportHeight)
		require.Equal(t, TeamBytesDigest([]byte(teamPageResourceLayout)), state.DataLayoutContract.SHA256)
	}
	actual, err := png.Decode(bytes.NewReader(actualPNG))
	require.NoError(t, err)
	width, height := layout.Viewport[0], layout.Viewport[1]
	expected := make([]color.NRGBA, width*height)
	for i := range expected {
		expected[i] = color.NRGBA{255, 255, 255, 255}
	}
	for _, layer := range layout.Layers {
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(layer.Path)))
		require.NoError(t, err)
		var matching *teamRuntimeCaptureResource
		for i := range manifest.Resources {
			if manifest.Resources[i].Path == layer.Path {
				matching = &manifest.Resources[i]
				break
			}
		}
		require.NotNil(t, matching)
		require.Equal(t, matching.SHA256, TeamBytesDigest(body), "input resource mutated")
		resource, err := png.Decode(bytes.NewReader(body))
		require.NoError(t, err)
		for y := 0; y < layer.ClipHeight; y++ {
			for x := 0; x < layer.ClipWidth; x++ {
				pixel := color.NRGBAModel.Convert(resource.At(x*resource.Bounds().Dx()/layer.Width, y*resource.Bounds().Dy()/layer.Height)).(color.NRGBA)
				index := (layer.Y+y)*width + layer.X + x
				prior := expected[index]
				blend := func(src, dst uint8) uint8 {
					return uint8((int(src)*int(pixel.A) + int(dst)*(255-int(pixel.A)) + 127) / 255)
				}
				expected[index] = color.NRGBA{blend(pixel.R, prior.R), blend(pixel.G, prior.G), blend(pixel.B, prior.B), 255}
			}
		}
	}
	mismatch := 0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			if color.NRGBAModel.Convert(actual.At(x, y)).(color.NRGBA) != expected[y*width+x] {
				mismatch++
			}
		}
	}
	report := map[string]any{"checked_pixels": width * height, "mismatched_pixels": mismatch, "layout_sha256": TeamBytesDigest([]byte(teamPageResourceLayout)), "actual_png_sha256": TeamBytesDigest(actualPNG), "model_requests": 0, "source_images": "existing deterministic fixture bytes; source-operation records are setup fixtures, no crop replay", "page_execution": "actual installed renderer and real service Record/ACK", "business_acceptance": false}
	require.NoError(t, os.WriteFile(filepath.Join(evidence, "PIXEL-REVIEW.json"), mustImageEvidenceJSON(t, report), 0600))
	require.Zero(t, mismatch, "page differs from frozen layer order, scaling, seams or clipping")
}
