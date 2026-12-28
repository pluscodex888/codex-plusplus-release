package poolrouting

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

const ManifestClaudeProviderTypesHeader = "X-Aiopentool-Claude-Provider-Types"
const ManifestClaudeProviderTypesV1 = "v1"
const ClaudeProviderTypesMaxRoutes = 8192
const ClaudeProviderTypesMaxTargets = 32768

// This optional signed directory describes configured routing identities. It
// is not a capability probe or permission to invoke/replay a request. Empty
// pool/provider identifies an ordinary direct model, including every candidate.
type ClaudeProviderTypes struct {
	Version         int                   `json:"version"`
	RuntimeRevision string                `json:"runtime_revision"`
	Routes          []ClaudeProviderRoute `json:"routes"`
}

type ClaudeProviderRoute struct {
	Pool     Pool                   `json:"pool"`
	Provider string                 `json:"provider"`
	Model    string                 `json:"model"`
	Targets  []ClaudeProviderTarget `json:"targets"`
}

type ClaudeProviderTarget struct {
	ProviderID    string `json:"provider_id"`
	UpstreamModel string `json:"upstream_model"`
	ProviderType  string `json:"provider_type"`
}

// A malformed optional directory is unknown to its consumer. It must not
// invalidate the otherwise signed manifest or block ordinary model requests.
func ParseClaudeProviderTypes(raw []byte, revision string) (*ClaudeProviderTypes, error) {
	bad := errors.New("pool routing: invalid Claude provider type directory")
	if len(raw) == 0 || len(raw) > 768<<10 || revision == "" {
		return nil, bad
	}
	var value ClaudeProviderTypes
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&value) != nil || decoder.Decode(new(any)) != io.EOF || value.Version != 1 ||
		value.RuntimeRevision != revision || len(value.Routes) > ClaudeProviderTypesMaxRoutes {
		return nil, bad
	}
	canonical, err := json.Marshal(value)
	if err != nil || !bytes.Equal(canonical, raw) {
		return nil, bad
	}
	clean := func(s string) bool {
		return s != "" && len(s) <= 512 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n")
	}
	seen := map[[3]string]bool{}
	count := 0
	for _, route := range value.Routes {
		key := [3]string{string(route.Pool), route.Provider, route.Model}
		if seen[key] || !clean(route.Model) || (route.Pool == "" && route.Provider != "") ||
			(route.Pool != "" && route.Pool != Owned && route.Pool != Virtual) ||
			(route.Pool == Owned && !clean(route.Provider)) || (route.Provider != "" && !clean(route.Provider)) || len(route.Targets) == 0 {
			return nil, bad
		}
		seen[key] = true
		targets := map[[2]string]bool{}
		for _, target := range route.Targets {
			id := [2]string{target.ProviderID, target.UpstreamModel}
			count++
			if count > ClaudeProviderTypesMaxTargets || targets[id] || !clean(target.ProviderID) || !clean(target.UpstreamModel) ||
				(target.ProviderType != "official" && target.ProviderType != "kiro" && target.ProviderType != "unknown") {
				return nil, bad
			}
			targets[id] = true
		}
	}
	return &value, nil
}
