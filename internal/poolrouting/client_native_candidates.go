package poolrouting

const ManifestNativeCandidatesHeader = "X-Aiopentool-Client-Native-Candidates"
const ManifestNativeCandidatesV2 = "v2"

type ClientNativeCandidatesCapability struct {
	Version         int      `json:"version"`
	RuntimeRevision string   `json:"runtime_revision"`
	MaxCandidates   int      `json:"max_candidates"`
	MaxBodyBytes    int      `json:"max_body_bytes"`
	Paths           []string `json:"paths"`
}
