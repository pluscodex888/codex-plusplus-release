package service

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// A test-only frozen design input. It is never derived from an observed page.
func pageResourceFrozenReference(t *testing.T, width, height int, layout teamVisualPixelSpecFile) []byte {
	t.Helper()
	dir := filepath.Join("..", "..", "..", "..", "tools", "team-visual", "testdata", "page-reference-v1")
	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	require.NoError(t, err)
	var manifest struct {
		Width, Height int
		LayoutSHA     string `json:"layout_sha256"`
		ReferenceSHA  string `json:"reference_sha256"`
	}
	require.NoError(t, common.Unmarshal(raw, &manifest))
	require.Equal(t, width, manifest.Width)
	require.Equal(t, height, manifest.Height)
	require.Equal(t, manifest.LayoutSHA, layout.SHA256)
	require.Equal(t, manifest.LayoutSHA, TeamBytesDigest([]byte(layout.Body)))
	reference, err := os.ReadFile(filepath.Join(dir, "reference.png"))
	require.NoError(t, err)
	require.Equal(t, manifest.ReferenceSHA, TeamBytesDigest(reference))
	decoded, err := png.DecodeConfig(bytes.NewReader(reference))
	require.NoError(t, err)
	require.Equal(t, width, decoded.Width)
	require.Equal(t, height, decoded.Height)
	return reference
}

func TestTeamPageReviewReferenceFrozenBeforeCandidate(t *testing.T) {
	f, _, _, _ := newTeamPageResourceIntegrationFixture(t, func(spec *teamRuntimeCaptureSpec) {
		spec.Viewport.WidthCSS, spec.Viewport.HeightCSS = 64, 48
	})
	var candidate model.TeamVisualDesignCandidate
	require.NoError(t, f.s.DB.First(&candidate, "id = ?", f.visual.candidate.CandidateID).Error)
	var frozen dto.TeamVisualDesignManifest
	require.NoError(t, common.Unmarshal([]byte(candidate.ManifestJSON), &frozen))
	require.Equal(t, "27e8aa262d4d2ac256ad6add9d8e29c529f9a34f1ec3304706cbc10aef07b75e", frozen.Images[0].SHA256)
	require.Equal(t, frozen.Images[0].SHA256, TeamBytesDigest(f.referencePNG))
	require.Equal(t, TeamBytesDigest([]byte(teamPageResourceLayout)), frozen.States[0].DataLayoutContract.SHA256)
	// Exact landmark assertions describe the original frozen layout, independent
	// of any screenshot/rendering implementation; no browser or model is run.
	image, err := png.Decode(bytes.NewReader(f.referencePNG))
	require.NoError(t, err)
	for _, tc := range []struct {
		x, y    int
		r, g, b uint32
	}{
		{0, 0, 255, 255, 255}, {8, 8, 200, 0, 0}, {19, 8, 200, 0, 0},
		{20, 8, 50, 0, 100}, {35, 15, 100, 0, 100}, {36, 15, 200, 0, 0},
		{20, 16, 100, 0, 0}, {55, 19, 100, 0, 0}, {56, 19, 255, 255, 255},
	} {
		r, g, b, a := image.At(tc.x, tc.y).RGBA()
		require.Equal(t, []uint32{tc.r * 257, tc.g * 257, tc.b * 257, 65535}, []uint32{r, g, b, a})
	}
}
