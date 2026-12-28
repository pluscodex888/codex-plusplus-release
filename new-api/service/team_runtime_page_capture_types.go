package service

// The runtime page capture wire types are deliberately separate from the
// document-registration and read-only candidate-collection contracts.  A
// capture is a protected write operation and its result is accepted only
// after the outer operation/Begin layer has supplied the expected identity.

type teamRuntimePageCaptureCapability struct {
	Schema           string `json:"schema"`
	Mode             string `json:"mode"`
	ReadOnly         bool   `json:"read_only"`
	MaxBindingBytes  int64  `json:"max_binding_bytes"`
	MaxResultBytes   int64  `json:"max_result_bytes"`
	MaxResources     int64  `json:"max_resources"`
	MaxPNGBytes      int64  `json:"max_png_bytes"`
	MaxEvidenceBytes int64  `json:"max_evidence_bytes"`
}

type teamRuntimePageCaptureArgs struct {
	BindingDigest string `json:"binding_digest"`
}

type teamRuntimePageCaptureExecution struct {
	OperationID         string `json:"operation_id"`
	GrantID             string `json:"grant_id"`
	VisualBindingDigest string `json:"visual_binding_digest"`
	StartID             string `json:"start_id"`
}

type teamRuntimePageCaptureEnvironment struct {
	ProfileID     string `json:"profile_id"`
	Browser       string `json:"browser"`
	BrowserSHA256 string `json:"browser_sha256"`
	Runner        string `json:"runner"`
	RunnerSHA256  string `json:"runner_sha256"`
	FontSetSHA256 string `json:"font_set_sha256"`
	OS            string `json:"os"`
	RenderBackend string `json:"render_backend"`
	CDPProtocol   string `json:"cdp_protocol"`
	Locale        string `json:"locale"`
	Timezone      string `json:"timezone"`
	ColorScheme   string `json:"color_scheme"`
	WidthCSS      int64  `json:"width_css"`
	HeightCSS     int64  `json:"height_css"`
	DPR           int64  `json:"dpr"`
}

type teamRuntimePageCaptureScreenshot struct {
	Path       string `json:"path"`
	RawSHA256  string `json:"raw_sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Width      int64  `json:"width"`
	Height     int64  `json:"height"`
	RGBASHA256 string `json:"rgba_sha256"`
}

type teamRuntimePageCaptureEvidence struct {
	Path      string `json:"path"`
	RawSHA256 string `json:"raw_sha256"`
	SizeBytes int64  `json:"size_bytes"`
}

type teamRuntimePageCaptureCoverage struct {
	Capture  string `json:"capture"`
	Layout   string `json:"layout"`
	Contrast string `json:"contrast"`
	Function string `json:"function"`
}

type teamRuntimePageCaptureFacts struct {
	Schema        string                             `json:"schema"`
	BindingDigest string                             `json:"binding_digest"`
	Scope         teamVisualPixelScope               `json:"scope"`
	Execution     teamRuntimePageCaptureExecution    `json:"execution"`
	Environment   *teamRuntimePageCaptureEnvironment `json:"environment"`
	Status        string                             `json:"status"`
	ReasonCode    string                             `json:"reason_code"`
	Screenshot    *teamRuntimePageCaptureScreenshot  `json:"screenshot"`
	Evidence      *teamRuntimePageCaptureEvidence    `json:"evidence"`
	Coverage      teamRuntimePageCaptureCoverage     `json:"coverage"`
}

type teamRuntimePageCaptureArtifact struct {
	Path   string `json:"path"`
	Digest string `json:"digest"`
	State  string `json:"state"`
}

type teamRuntimePageCaptureResult struct {
	Success   bool                             `json:"success"`
	Facts     teamRuntimePageCaptureFacts      `json:"facts"`
	Artifacts []teamRuntimePageCaptureArtifact `json:"artifacts"`
}
