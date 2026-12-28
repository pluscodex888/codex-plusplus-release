package contextcompact

// A summary capture is a derivative of the exact ready common result, not a
// recovered copy of the original source. This binding is process-local and can
// only be made by the typed constructor below; no client JSON flag grants it.
type clientNativeSummarySource struct {
	cycleID, sourceSHA, commonOutputSHA, inputSHA string
}

// PrepareClientNativeSummaryCapture permits standalone native backfill from a
// ready common window whose original source has already been replaced. The
// caller must authenticate the client packet and hold the existing cycle's
// native invocation lease. This API neither starts another cycle nor grants a
// retry of an unknown dispatch. It never consults a server history mirror.
func PrepareClientNativeSummaryCapture(cycle ClientCycle, request ClientNativeRequest, route ClientNativeRoute) (*ClientNativeCapture, error) {
	if cycle.Validate() != nil || cycle.Common.Status != "ready" || cycle.Accepted != nil ||
		(cycle.Native.Status != "pending" && cycle.Native.Status != "unknown") || !request.Standalone {
		return nil, ErrClientCycleConflict
	}
	capture, err := PrepareClientNativeCapture(request, route, cycle.Common.Items)
	if err != nil {
		return nil, err
	}
	if capture == nil || capture.mode != ClientNativeStandalone ||
		!compactionInputMatchesCommon(capture.input, cycle.Common.Items) ||
		clientWindowDigest(capture.readable) != cycle.Common.OutputSHA256 {
		return nil, ErrClientCycleConflict
	}
	capture.summary = &clientNativeSummarySource{cycleID: cycle.ID, sourceSHA: cycle.SourceSHA256,
		commonOutputSHA: cycle.Common.OutputSHA256, inputSHA: clientWindowDigest(capture.input)}
	return capture, nil
}

func compactionInputMatchesCommon(input, commonItems []Object) bool {
	return compactionInputDigestMatchesCommon(clientWindowDigest(input), commonItems)
}

// The only accepted wire variants are the exact authenticated readable view
// and its fixed media projection. A caller-supplied digest is not authority.
func compactionInputDigestMatchesCommon(inputSHA string, commonItems []Object) bool {
	if inputSHA == clientWindowDigest(commonItems) {
		return true
	}
	projected, err := ProjectCompactionInput(commonItems)
	return err == nil && inputSHA == clientWindowDigest(projected)
}

func (capture *ClientNativeCapture) matchesCycleSource(cycle ClientCycle, quality string) bool {
	if capture.inline != nil {
		return capture.summary == nil && capture.mode == ClientNativeInline &&
			capture.inline.cycleID == cycle.ID && capture.inline.sourceSHA == cycle.SourceSHA256 &&
			clientWindowDigest(capture.readable) == cycle.SourceSHA256
	}
	if capture.summary == nil {
		return clientWindowDigest(capture.readable) == cycle.SourceSHA256
	}
	bound := capture.summary
	return capture.mode == ClientNativeStandalone && quality == "summary_only" && cycle.Common.Status == "ready" &&
		bound.cycleID == cycle.ID && bound.sourceSHA == cycle.SourceSHA256 && bound.commonOutputSHA == cycle.Common.OutputSHA256 &&
		clientWindowDigest(capture.input) == bound.inputSHA && clientWindowDigest(capture.readable) == bound.commonOutputSHA
}
