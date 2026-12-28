package poolwire

// This separate negotiation header leaves model_capacity.v1 negotiation intact.
const ManifestNativeCandidatesHeader = "X-Aiopentool-Client-Native-Candidates"
const ManifestNativeCandidatesV2 = "v2"

// Optional signed capability. Missing/invalid metadata disables only the new
// writer; it must not invalidate a usable core Pool routing directory.
type ClientNativeCandidatesCapability struct {
	Version         int      `json:"version"`
	RuntimeRevision string   `json:"runtime_revision"`
	MaxCandidates   int      `json:"max_candidates"`
	MaxBodyBytes    int      `json:"max_body_bytes"`
	Paths           []string `json:"paths"`
}
