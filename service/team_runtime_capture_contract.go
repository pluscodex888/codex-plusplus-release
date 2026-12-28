package service

// teamRuntimeCaptureDocumentPair is the parsed, declaration-only boundary
// between the capture specification and the candidate resource manifest.
//
// Keeping this check separate from operation admission is intentional: these
// documents can be validated without granting a tool, starting a browser, or
// changing the ordinary model request path. Execution still has to verify
// physical bytes and the authenticated write authority at its own boundary.
type teamRuntimeCaptureDocumentPair struct {
	Spec     *teamRuntimeCaptureSpec
	Manifest *teamRuntimeCaptureManifest
}

// parseTeamRuntimeCaptureDocumentPair parses both documents and verifies that
// the candidate inputs cannot overwrite the declared manifest or either output
// artifact. The existing document parsers remain the authority for version,
// integer-token, size, path, and duplicate-ID checks.
func parseTeamRuntimeCaptureDocumentPair(specRaw, manifestRaw []byte) (*teamRuntimeCaptureDocumentPair, error) {
	spec, err := parseTeamRuntimeCaptureSpec(specRaw)
	if err != nil {
		return nil, err
	}
	manifest, err := parseTeamRuntimeCaptureManifest(manifestRaw)
	if err != nil {
		return nil, err
	}
	for _, resource := range manifest.Resources {
		if resource.Path == spec.Candidate.ManifestPath || resource.Path == spec.Output.PNGPath || resource.Path == spec.Output.EvidencePath {
			return nil, teamRuntimeCaptureDocumentInvalid()
		}
	}
	return &teamRuntimeCaptureDocumentPair{Spec: spec, Manifest: manifest}, nil
}
