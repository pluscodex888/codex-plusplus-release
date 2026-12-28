package poolwire

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// Capacity observations are an optional extension, never routing authority.
const ManifestExtensionsHeader = "X-Aiopentool-Manifest-Extensions"
const ManifestModelCapacityV1 = "model_capacity.v1"
const ModelCapacitySourceRegistry = "registry_configured"
const ModelCapacityMaxBytes = 64 << 10
const ModelCapacityMaxEntries = 256
const ModelCapacityMaxPlanStages = 1024
const ModelCapacityAggregationVersion = 2

// ModelCapacityEntry covers all candidate registrations observed for an exact
// physical stage. Input limits are minima; output limits are maxima. A field is
// zero if any candidate lacks that field. Output values do not prove transport
// enforcement or include an inferred reasoning/tokenizer contract.
type ModelCapacityEntry struct {
	Pool                  Pool   `json:"pool"`
	Provider              string `json:"provider"`
	Model                 string `json:"model"`
	UpstreamModel         string `json:"upstream_model"`
	Executor              string `json:"executor"`
	RegistryModel         string `json:"registry_model"`
	CandidateCount        int    `json:"candidate_count"`
	ContextLength         int64  `json:"context_length"`
	InputTokenLimit       int64  `json:"input_token_limit"`
	KnownInputTokenLimit  int64  `json:"known_input_token_limit,omitempty"`
	OutputTokenLimit      int64  `json:"output_token_limit"`
	KnownOutputTokenLimit int64  `json:"known_output_token_limit,omitempty"`
	MaxCompletionTokens   int64  `json:"max_completion_tokens"`
}

type ModelCapacityProjection struct {
	Version            int                  `json:"version"`
	AggregationVersion int                  `json:"aggregation_version,omitempty"`
	Source             string               `json:"source"`
	RuntimeRevision    string               `json:"runtime_revision"`
	Revision           string               `json:"revision"`
	Entries            []ModelCapacityEntry `json:"entries"`
	Plans              []ModelCapacityPlan  `json:"plans,omitempty"`
}

// ModelCapacityStage records membership even when its capacity is unknown.
type ModelCapacityStage struct {
	Pool          Pool   `json:"pool"`
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	UpstreamModel string `json:"upstream_model"`
}

// Stages is the conservative configured chain plus the owned entry that an
// existing user isolation decision may select. It grants no fallback permission.
type ModelCapacityPlan struct {
	Pool     Pool                 `json:"pool"`
	Provider string               `json:"provider"`
	Model    string               `json:"model"`
	Stages   []ModelCapacityStage `json:"stages"`
}

func capacityIdentity(e ModelCapacityEntry) [4]string {
	return [4]string{string(e.Pool), e.Provider, e.Model, e.UpstreamModel}
}

func capacityIdentifier(value string) bool {
	if value == "" || len(value) > 512 || strings.TrimSpace(value) != value {
		return false
	}
	for _, r := range value {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

func validModelCapacity(p ModelCapacityProjection, runtimeRevision string) bool {
	if p.AggregationVersion != 0 && p.AggregationVersion != ModelCapacityAggregationVersion {
		return false
	}
	if p.Version != 1 || p.Source != ModelCapacitySourceRegistry || !capacityIdentifier(p.RuntimeRevision) || p.RuntimeRevision != runtimeRevision || len(p.Entries) == 0 || len(p.Entries) > ModelCapacityMaxEntries {
		return false
	}
	seen := make(map[[4]string]bool, len(p.Entries))
	for _, e := range p.Entries {
		key := capacityIdentity(e)
		if (e.Pool != Owned && e.Pool != Virtual) || !capacityIdentifier(e.Provider) || !capacityIdentifier(e.Model) || !capacityIdentifier(e.UpstreamModel) || !capacityIdentifier(e.Executor) || !capacityIdentifier(e.RegistryModel) || e.CandidateCount < 1 || e.CandidateCount > 4096 || seen[key] || e.ContextLength < 0 || e.InputTokenLimit < 0 || e.OutputTokenLimit < 0 || e.MaxCompletionTokens < 0 {
			return false
		}
		seen[key] = true
		if e.KnownInputTokenLimit < 0 || e.KnownOutputTokenLimit < 0 || e.InputTokenLimit > 0 && e.KnownInputTokenLimit > 0 && e.InputTokenLimit != e.KnownInputTokenLimit || e.OutputTokenLimit > 0 && e.KnownOutputTokenLimit > 0 && e.OutputTokenLimit != e.KnownOutputTokenLimit {
			return false
		}
	}
	if len(p.Plans) > ModelCapacityMaxEntries {
		return false
	}
	planKeys, stageCount := map[[3]string]bool{}, 0
	for _, plan := range p.Plans {
		key := [3]string{string(plan.Pool), plan.Provider, plan.Model}
		if (plan.Pool != Owned && plan.Pool != Virtual) || !capacityIdentifier(plan.Model) || (plan.Pool == Owned && !capacityIdentifier(plan.Provider)) || (plan.Provider != "" && !capacityIdentifier(plan.Provider)) || len(plan.Stages) == 0 || len(plan.Stages) > ModelCapacityMaxEntries || planKeys[key] {
			return false
		}
		planKeys[key] = true
		stageCount += len(plan.Stages)
		if stageCount > ModelCapacityMaxPlanStages {
			return false
		}
		stages := map[[4]string]bool{}
		for _, stage := range plan.Stages {
			identity := [4]string{string(stage.Pool), stage.Provider, stage.Model, stage.UpstreamModel}
			if (stage.Pool != Owned && stage.Pool != Virtual) || !capacityIdentifier(stage.Provider) || !capacityIdentifier(stage.Model) || !capacityIdentifier(stage.UpstreamModel) || stages[identity] {
				return false
			}
			stages[identity] = true
		}
	}
	return true
}

func modelCapacityRevision(p ModelCapacityProjection) string {
	p.Revision = ""
	raw, err := common.Marshal(p)
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// EncodeModelCapacityProjection returns nil when the optional observation cannot
// be represented within its bound. It never rejects the routing manifest.
func EncodeModelCapacityProjection(runtimeRevision string, entries []ModelCapacityEntry, plans ...ModelCapacityPlan) json.RawMessage {
	p := ModelCapacityProjection{Version: 1, AggregationVersion: ModelCapacityAggregationVersion, Source: ModelCapacitySourceRegistry, RuntimeRevision: runtimeRevision, Entries: append([]ModelCapacityEntry(nil), entries...)}
	for _, plan := range plans {
		plan.Stages = append([]ModelCapacityStage(nil), plan.Stages...)
		p.Plans = append(p.Plans, plan)
	}
	sort.Slice(p.Plans, func(i, j int) bool {
		a, b := p.Plans[i], p.Plans[j]
		if a.Pool != b.Pool {
			return a.Pool < b.Pool
		}
		if a.Provider != b.Provider {
			return a.Provider < b.Provider
		}
		return a.Model < b.Model
	})
	sort.Slice(p.Entries, func(i, j int) bool {
		a, b := capacityIdentity(p.Entries[i]), capacityIdentity(p.Entries[j])
		for k := range a {
			if a[k] != b[k] {
				return a[k] < b[k]
			}
		}
		return false
	})
	if !validModelCapacity(p, runtimeRevision) {
		return nil
	}
	p.Revision = modelCapacityRevision(p)
	raw, err := common.Marshal(p)
	if err != nil || len(raw) > ModelCapacityMaxBytes {
		return nil
	}
	return raw
}

// ParseModelCapacityProjection is separate from manifest authentication. An
// unsupported, missing or invalid extension becomes unknown; it cannot make a
// correctly authenticated routing manifest unavailable.
func ParseModelCapacityProjection(raw json.RawMessage, runtimeRevision string) (ModelCapacityProjection, bool) {
	var p ModelCapacityProjection
	if len(raw) == 0 || len(raw) > ModelCapacityMaxBytes || common.Unmarshal(raw, &p) != nil || !validModelCapacity(p, runtimeRevision) {
		return ModelCapacityProjection{}, false
	}
	canonical, err := common.Marshal(p)
	if err != nil || string(canonical) != string(raw) || p.Revision == "" || p.Revision != modelCapacityRevision(p) {
		return ModelCapacityProjection{}, false
	}
	return p, true
}
