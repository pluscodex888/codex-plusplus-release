package config

// CodexEgressConfig controls final-hop HTTP/SSE only. No field changes account
// selection, request payloads, websocket sessions or credential refresh traffic.
type CodexEgressConfig struct {
	ConnectionMode string `yaml:"connection-mode,omitempty" json:"connection-mode,omitempty"`
	Engine         string `yaml:"engine,omitempty" json:"engine,omitempty"`
	NativeLibrary  string `yaml:"native-library,omitempty" json:"native-library,omitempty"`
	Profile        string `yaml:"profile,omitempty" json:"profile,omitempty"`
}
