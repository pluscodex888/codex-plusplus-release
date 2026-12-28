package service

import "github.com/QuantumNous/new-api/common"

func validateTeamVisualPixelObservation(f teamVisualPixelFileObservation, path, sha string, size int64) bool {
	if f.Path != path || f.ExpectedSHA256 != sha {
		return false
	}
	if f.Observed != nil && (!teamVisualPixelSHA(f.Observed.SHA256) || f.Observed.SizeBytes < 0 || f.Observed.SizeBytes > teamVisualPixelFileLimit) {
		return false
	}
	if f.Status == "ready" {
		return f.ReasonCode == "ok" && f.Observed != nil && f.Observed.SHA256 == sha && f.Observed.SizeBytes == size
	}
	if f.Status == "blocked" {
		switch f.ReasonCode {
		case "asset_changed":
			return f.Observed == nil || f.Observed.SHA256 != sha || f.Observed.SizeBytes != size
		case "asset_missing", "access_denied", "image_budget_exceeded":
			return f.Observed == nil
		}
	}
	return f.Status == "inconclusive" && (f.ReasonCode == "source_changed" || f.ReasonCode == "read_failed" || f.ReasonCode == "not_checked") && f.Observed == nil
}

// Mathematical consistency is checked against authenticated producer records;
// NA does not read the PNGs and does not claim to recompute their pixels.
func parseTeamVisualPixelResult(raw []byte, b teamVisualPixelBinding, digest string) (*teamVisualPixelFacts, error) {
	invalid := teamVisualPixelError("result_invalid")
	var result teamVisualPixelResult
	if decodeTeamVisualPixelJSON(raw, teamVisualPixelResultLimit, &result) != nil || !result.Success {
		return nil, invalid
	}
	f := result.Facts
	if f.Schema != "team-visual-pixel-comparison/v1" || f.BindingDigest != digest || f.DecoderProfile != teamVisualPixelProfile ||
		!validateTeamVisualPixelObservation(f.Reference, b.Reference.Path, b.Reference.SHA256, b.Reference.SizeBytes) ||
		!validateTeamVisualPixelObservation(f.Actual, b.Actual.Path, b.Actual.SHA256, b.Actual.SizeBytes) {
		return nil, invalid
	}
	for _, status := range []string{"blocked", "inconclusive"} {
		for _, file := range []teamVisualPixelFileObservation{f.Reference, f.Actual} {
			if file.Status == status {
				if file.ReasonCode == "not_checked" || f.Status != status || f.ReasonCode != file.ReasonCode || f.Comparison != nil {
					return nil, invalid
				}
				return &f, nil
			}
		}
	}
	if f.Comparison == nil {
		if f.Status == "inconclusive" && f.ReasonCode == "invalid_or_unsupported_png" || f.Status == "blocked" && (f.ReasonCode == "dimensions_mismatch" || f.ReasonCode == "image_budget_exceeded") {
			return &f, nil
		}
		return nil, invalid
	}
	c := f.Comparison
	if c.Schema != "team-visual-pixels/v1" || c.ReferenceSHA256 != b.Reference.SHA256 || c.ActualSHA256 != b.Actual.SHA256 || !teamVisualPixelSHA(c.ReferencePixelsSHA256) || !teamVisualPixelSHA(c.ActualPixelsSHA256) ||
		c.Width != b.Reference.Width || c.Height != b.Reference.Height || c.ComparedPixels != c.Width*c.Height || c.DiffPixels < 0 || c.DiffPixels > c.ComparedPixels || len(c.RowDiffPixels) != int(c.Height) || c.MaxDelta < 0 || c.MaxDelta > 255 || len(c.Spans) > 4096 {
		return nil, invalid
	}
	var total int64
	for _, n := range c.RowDiffPixels {
		if n < 0 || n > c.Width {
			return nil, invalid
		}
		total += n
	}
	if total != c.DiffPixels || (c.DiffPixels == 0) != (c.MaxDelta == 0) || c.Equal != (c.DiffPixels == 0) || c.Equal != (c.ReferencePixelsSHA256 == c.ActualPixelsSHA256) {
		return nil, invalid
	}
	if c.Equal {
		if f.Status != "equal" || f.ReasonCode != "ok" || len(c.Spans) != 0 || c.SpansTruncated {
			return nil, invalid
		}
	} else if f.Status != "different" || f.ReasonCode != "pixels_differ" {
		return nil, invalid
	}
	rows := make([]int64, c.Height)
	for i, span := range c.Spans {
		if span.Y < 0 || span.Y >= c.Height || span.StartX < 0 || span.EndX < span.StartX || span.EndX >= c.Width {
			return nil, invalid
		}
		if i > 0 {
			prior := c.Spans[i-1]
			if span.Y < prior.Y || span.Y == prior.Y && span.StartX <= prior.EndX+1 {
				return nil, invalid
			}
		}
		rows[span.Y] += span.EndX - span.StartX + 1
	}
	if c.SpansTruncated && len(c.Spans) != 4096 {
		return nil, invalid
	}
	for i, n := range rows {
		if n > c.RowDiffPixels[i] || !c.SpansTruncated && n != c.RowDiffPixels[i] {
			return nil, invalid
		}
	}
	return &f, nil
}

func canonicalTeamVisualPixelBinding(binding teamVisualPixelBinding) ([]byte, error) {
	raw, err := common.Marshal(binding)
	if err != nil {
		return nil, err
	}
	return canonicalTeamVisualPixelJSON(raw)
}
