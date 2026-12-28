// Complete read-only measurements; contract aligned to Linux c25ad788.
package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"os"
)

type imageVerificationRead func(string, int64) ([]byte, []byte, error)

type imageAssetMeasurementInput struct {
	SpecPath, SpecBody, SpecSHA256 string
	Artifacts                      []imageAssetMeasurementSource
}
type imageAssetMeasurementSource struct{ AssetID, SHA256 string }
type imageAssetMeasurements struct {
	Files  []imageVerificationFileResult
	Checks []imageVerificationCheckResult
	Status string
}

func measureImageVerification(ctx context.Context, s imageVerificationSelected, read imageVerificationRead, check func() error) (imageVerificationFacts, error) {
	b := s.binding
	input := imageAssetMeasurementInput{SpecPath: b.Spec.Path, SpecBody: b.Spec.Body, SpecSHA256: b.Spec.SHA256}
	for _, a := range b.Artifacts {
		input.Artifacts = append(input.Artifacts, imageAssetMeasurementSource{a.AssetID, a.SHA256})
	}
	measured, err := measureImageAssets(ctx, s.spec, input, read, check)
	return imageVerificationFacts{Schema: "team-image-verification/v1", BindingDigest: s.digest, SpecPath: b.Spec.Path, SpecSHA256: b.Spec.SHA256, SubmissionID: b.Target.SubmissionID, CoverageIDs: append([]string(nil), b.CoverageIDs...), Files: measured.Files, Checks: measured.Checks, Status: measured.Status}, err
}

// Measurement contains no review target, submission, or authorization. Callers
// separately validate their frozen review/self contract before reaching it.
func measureImageAssets(ctx context.Context, spec imageVerificationSpec, input imageAssetMeasurementInput, read imageVerificationRead, check func() error) (imageAssetMeasurements, error) {
	f := imageAssetMeasurements{Files: []imageVerificationFileResult{}, Checks: []imageVerificationCheckResult{}, Status: "pass"}

	for _, a := range spec.Assets {
		f.Files = append(f.Files, imageVerificationFileResult{AssetID: a.AssetID, Path: a.Path, Status: "inconclusive", Reason: "not_checked"})
	}
	finish := func() imageAssetMeasurements {
		f.Checks = []imageVerificationCheckResult{}
		f.Status = "pass"
		for _, r := range spec.Checks {
			for _, file := range f.Files {
				if file.AssetID == r.AssetID {
					c := imageVerificationCompare(r, file)
					f.Checks = append(f.Checks, c)
					f.Status = imageVerificationWorse(f.Status, c.Status)
					break
				}
			}
		}
		return f
	}
	all := func(status, reason string) {
		for i := range f.Files {
			f.Files[i].Status = status
			f.Files[i].Reason = reason
			f.Files[i].Observed = nil
		}
	}
	if err := check(); err != nil {
		return f, err
	}
	raw, proof, err := read(input.SpecPath, ImageVerificationSpecBudget)
	if err != nil {
		if e := check(); e != nil {
			return f, e
		}
		status, reason := imageVerificationReadError(err, true)
		all(status, reason)
		return finish(), nil
	}
	if len(raw) > ImageVerificationSpecBudget {
		all("blocked", "budget_exceeded")
		return finish(), nil
	}
	if teamNativeDigest(raw) != input.SpecSHA256 || !bytes.Equal(raw, []byte(input.SpecBody)) {
		all("blocked", "spec_changed")
		return finish(), nil
	}
	proofs := make(map[string][]byte)
	measuredSHA := make(map[string]string)
	bytesUsed, pixelsUsed := int64(0), int64(0)
	for i, a := range spec.Assets {
		if err = check(); err != nil {
			return f, err
		}
		file := &f.Files[i]
		remaining := min(int64(teamImageFileLimit), imageVerificationTotalBytes-bytesUsed)
		if remaining <= 0 {
			file.Status, file.Reason = "blocked", "budget_exceeded"
			continue
		}
		data, p, readErr := read(a.Path, remaining)
		if readErr != nil {
			if e := check(); e != nil {
				return f, e
			}
			file.Status, file.Reason = imageVerificationReadError(readErr, false)
			continue
		}
		bytesUsed += int64(len(data))
		if len(data) > teamImageFileLimit || bytesUsed > imageVerificationTotalBytes {
			file.Status, file.Reason = "blocked", "budget_exceeded"
			continue
		}
		sha := ""
		for _, artifact := range input.Artifacts {
			if artifact.AssetID == a.AssetID {
				sha = artifact.SHA256
				break
			}
		}
		if teamNativeDigest(data) != sha {
			file.Status, file.Reason = "blocked", "asset_changed"
			continue
		}
		if imageVerificationAnimated(data) {
			file.Status, file.Reason = "inconclusive", "unsupported_format"
			continue
		}
		cfg, format, cfgErr := image.DecodeConfig(bytes.NewReader(data))
		if cfgErr != nil {
			file.Status, file.Reason = "inconclusive", "decode_failed"
			if errors.Is(cfgErr, image.ErrFormat) {
				file.Reason = "unsupported_format"
			}
			continue
		}
		if format != "png" && format != "jpeg" {
			file.Status, file.Reason = "inconclusive", "unsupported_format"
			continue
		}
		pixels := int64(cfg.Width) * int64(cfg.Height)
		if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > teamVerificationSideBudget || cfg.Height > teamVerificationSideBudget || pixels > teamImagePixelLimit || pixelsUsed+pixels > imageVerificationTotalPixels {
			file.Status, file.Reason = "blocked", "budget_exceeded"
			continue
		}
		pixelsUsed += pixels
		_, observed, decodeErr := decodeTeamImage(data, a.Path)
		if decodeErr != nil {
			file.Status, file.Reason = "inconclusive", "decode_failed"
			continue
		}
		if e := check(); e != nil {
			return f, e
		}
		file.Status, file.Reason, file.Observed = "pass", "ok", &observed
		proofs[a.Path], measuredSHA[a.Path] = bytes.Clone(p), sha
	}
	// Every measured source is checked again after the full set. A writer
	// changing any prior item cannot leave a mixed-version passing report.
	for i := range f.Files {
		file := &f.Files[i]
		if file.Status != "pass" {
			continue
		}
		again, p, e := read(file.Path, int64(file.Observed.Size))
		if e != nil || teamNativeDigest(again) != measuredSHA[file.Path] || !bytes.Equal(p, proofs[file.Path]) {
			file.Status, file.Reason, file.Observed = "inconclusive", "source_changed", nil
		}
	}
	again, current, e := read(input.SpecPath, ImageVerificationSpecBudget)
	if e != nil || teamNativeDigest(again) != input.SpecSHA256 || !bytes.Equal(current, proof) {
		all("blocked", "spec_changed")
	}
	if err = check(); err != nil {
		return f, err
	}
	return finish(), nil
}

func imageVerificationReadError(err error, spec bool) (string, string) {
	if errors.Is(err, errTeamVerificationBudget) {
		return "blocked", "budget_exceeded"
	}
	if errors.Is(err, os.ErrNotExist) {
		if spec {
			return "blocked", "spec_missing"
		}
		return "blocked", "asset_missing"
	}
	if errors.Is(err, errTeamVerificationChanged) {
		return "inconclusive", "source_changed"
	}
	return "blocked", "access_denied"
}
func imageVerificationAnimated(raw []byte) bool {
	if !bytes.HasPrefix(raw, []byte("\x89PNG\r\n\x1a\n")) {
		return false
	}
	for pos := 8; pos+12 <= len(raw); {
		n := uint64(binary.BigEndian.Uint32(raw[pos : pos+4]))
		if n > uint64(len(raw)-pos-12) {
			return false
		}
		if string(raw[pos+4:pos+8]) == "acTL" {
			return true
		}
		pos += int(n) + 12
	}
	return false
}
