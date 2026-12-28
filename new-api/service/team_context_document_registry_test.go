package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/stretchr/testify/require"
)

func registryTestEntry(t *testing.T) (teamContextDocumentRegistryEntry, []byte) {
	t.Helper()
	spec := verificationGolden(t, "spec")
	return teamContextDocumentRegistryEntry{Path: "docs/asset-checks.json", Kind: "image_verification_spec", SHA256: TeamBytesDigest(spec), Source: teamContextDocumentRegistrySource{
		RunID: strings.Repeat("1", 32), TaskID: strings.Repeat("2", 32), PlanVersion: 1, GrantID: strings.Repeat("3", 32), WorkerEpoch: 1, OperationID: strings.Repeat("4", 32),
		OperationResultDigest: strings.Repeat("5", 64), RoleResultDigest: strings.Repeat("6", 64), BundleDigest: strings.Repeat("7", 64),
	}}, spec
}

func registryTestJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := common.Marshal(value)
	require.NoError(t, err)
	return raw
}

func TestTeamDocumentRegistryStrictSourceAndPathContract(t *testing.T) {
	entry, _ := registryTestEntry(t)
	raw := registryTestJSON(t, teamContextDocumentRegistry{Schema: "document_registry/v1", Entries: []teamContextDocumentRegistryEntry{entry}})
	parsed, err := parseTeamContextDocumentRegistry(raw)
	require.NoError(t, err)
	require.Equal(t, entry, parsed.Entries[0])
	for name, change := range map[string]func(*teamContextDocumentRegistryEntry){
		"traversal":      func(e *teamContextDocumentRegistryEntry) { e.Path = "../private.json" },
		"protocol":       func(e *teamContextDocumentRegistryEntry) { e.Path = ".aiopentool/context.json" },
		"drive":          func(e *teamContextDocumentRegistryEntry) { e.Path = "C:/x.json" },
		"kind":           func(e *teamContextDocumentRegistryEntry) { e.Kind = "user_approved" },
		"extension":      func(e *teamContextDocumentRegistryEntry) { e.Path = "docs/asset-checks.md" },
		"source_id":      func(e *teamContextDocumentRegistryEntry) { e.Source.TaskID = "invented" },
		"zero_epoch":     func(e *teamContextDocumentRegistryEntry) { e.Source.WorkerEpoch = 0 },
		"unsafe_version": func(e *teamContextDocumentRegistryEntry) { e.Source.PlanVersion = 9007199254740992 },
		"missing_result": func(e *teamContextDocumentRegistryEntry) { e.Source.RoleResultDigest = "" },
	} {
		t.Run(name, func(t *testing.T) {
			changed := entry
			change(&changed)
			_, err := parseTeamContextDocumentRegistry(registryTestJSON(t, teamContextDocumentRegistry{Schema: "document_registry/v1", Entries: []teamContextDocumentRegistryEntry{changed}}))
			require.Error(t, err)
		})
	}
	for _, bad := range [][]byte{
		[]byte(`null`), []byte(`{"schema":"document_registry/v1","entries":null}`),
		[]byte(`{"schema":"document_registry/v1","entries":[],"entries":[]}`),
		[]byte(`{"schema":"document_registry/v1","entries":[],"approved":true}`),
		[]byte(strings.Replace(string(raw), `"plan_version":1`, `"plan_version":1.00000000000000001`, 1)),
		[]byte(strings.Replace(string(raw), `"plan_version":1`, `"plan_version":1e999999999`, 1)),
		[]byte(strings.Repeat(" ", teamDocumentRegistryLimit) + string(raw)),
	} {
		_, err := parseTeamContextDocumentRegistry(bad)
		require.Error(t, err)
	}
	_, err = parseTeamContextDocumentRegistry([]byte(strings.Replace(string(raw), `"plan_version":1`, `"plan_version":1e0`, 1)))
	require.NoError(t, err)
	variant := entry
	variant.Path = "DOCS/asset-checks.json"
	_, err = parseTeamContextDocumentRegistry(registryTestJSON(t, teamContextDocumentRegistry{Schema: "document_registry/v1", Entries: []teamContextDocumentRegistryEntry{entry, variant}}))
	require.Error(t, err)
}

func TestTeamDocumentRegistryMergePreservesOldBytesAndConflicts(t *testing.T) {
	entry, _ := registryTestEntry(t)
	original, err := mergeTeamContextDocumentRegistry(nil, []teamContextDocumentRegistryEntry{entry})
	require.NoError(t, err)
	padded := append([]byte(" \n"), original...)
	same, err := mergeTeamContextDocumentRegistry(padded, []teamContextDocumentRegistryEntry{entry})
	require.NoError(t, err)
	require.Equal(t, padded, []byte(same))
	none, err := mergeTeamContextDocumentRegistry(nil, nil)
	require.NoError(t, err)
	require.Nil(t, none)
	changed := entry
	changed.Source.OperationID = strings.Repeat("8", 32)
	_, err = mergeTeamContextDocumentRegistry(original, []teamContextDocumentRegistryEntry{changed})
	require.Error(t, err, "same bytes from another operation cannot replace old provenance")
	changed = entry
	changed.Path = "docs/second.json"
	merged, err := mergeTeamContextDocumentRegistry(original, []teamContextDocumentRegistryEntry{changed})
	require.NoError(t, err)
	registry, err := parseTeamContextDocumentRegistry(merged)
	require.NoError(t, err)
	require.Equal(t, []teamContextDocumentRegistryEntry{entry, changed}, registry.Entries)
	entries := []teamContextDocumentRegistryEntry{}
	for i := 0; i <= teamDocumentRegistryEntryLimit; i++ {
		copy := entry
		copy.Path = fmt.Sprintf("docs/spec-%d.json", i)
		entries = append(entries, copy)
	}
	_, err = mergeTeamContextDocumentRegistry(nil, entries)
	require.Error(t, err)
}

func TestTeamDocumentRegistryReadbackRequiresActualBody(t *testing.T) {
	entry, spec := registryTestEntry(t)
	raw, err := mergeTeamContextDocumentRegistry(nil, []teamContextDocumentRegistryEntry{entry})
	require.NoError(t, err)
	handoff := registryTestJSON(t, map[string]json.RawMessage{"document_registry": raw})
	e := dto.TeamContextEnvelope{Handoff: dto.TeamContextHandoff{Content: string(handoff)}, FileContext: []dto.TeamContextFile{{Path: entry.Path, Scope: "project", State: "loaded", Body: string(spec), Digest: entry.SHA256}}}
	require.NoError(t, validateTeamDocumentRegistryReadback([]byte(`{}`), handoff, e))
	for _, bad := range []string{"missing", "not_loaded", "body_changed", "scope", "duplicate", "case", "constraint", "registry_removed", "registry_added"} {
		t.Run(bad, func(t *testing.T) {
			copy := e
			copy.FileContext = append([]dto.TeamContextFile{}, e.FileContext...)
			candidate := handoff
			switch bad {
			case "missing":
				copy.FileContext = nil
			case "not_loaded":
				copy.FileContext[0].State = "not_loaded"
			case "body_changed":
				copy.FileContext[0].Body += " "
			case "scope":
				copy.FileContext[0].Scope = "other"
			case "duplicate":
				copy.FileContext = append(copy.FileContext, copy.FileContext[0])
			case "case":
				copy.FileContext[0].Path = "DOCS/asset-checks.json"
			case "constraint":
				copy.Constraints = copy.FileContext
				copy.FileContext = nil
			case "registry_removed":
				copy.Handoff.Content = `{}`
			case "registry_added":
				candidate = []byte(`{}`)
			}
			require.Error(t, validateTeamDocumentRegistryReadback([]byte(`{}`), candidate, copy))
		})
	}
}

func TestTeamDocumentRegistryLeavesObjectivesAndLegacyHandoffUntouched(t *testing.T) {
	entry, _ := registryTestEntry(t)
	e := dto.TeamContextEnvelope{ProjectID: "project", ProjectKey: "workspace", CurrentGoal: "Preserve the original project", Objectives: dto.TeamObjectiveContext{LongTerm: "original", MidTerm: "milestone", ShortTerm: "specification"}}
	before, err := teamGoalAnchorDigest(e)
	require.NoError(t, err)
	registry, err := mergeTeamContextDocumentRegistry(nil, []teamContextDocumentRegistryEntry{entry})
	require.NoError(t, err)
	e.Handoff.Content = string(registryTestJSON(t, map[string]json.RawMessage{"document_registry": registry}))
	after, err := teamGoalAnchorDigest(e)
	require.NoError(t, err)
	require.Equal(t, before, after)
	legacy := []byte(`{"arbitrary_legacy_field":{"value":1.5}}`)
	raw, parsed, err := teamDocumentRegistryFromHandoff(legacy)
	require.NoError(t, err)
	require.Nil(t, raw)
	require.Nil(t, parsed)
	require.NoError(t, validateTeamDocumentRegistryReadback(legacy, legacy, dto.TeamContextEnvelope{Handoff: dto.TeamContextHandoff{Content: string(legacy)}}))
}

func TestTeamDocumentRegistryOldProvenanceDoesNotLockFreshFiles(t *testing.T) {
	entry, _ := registryTestEntry(t)
	raw, err := mergeTeamContextDocumentRegistry(nil, []teamContextDocumentRegistryEntry{entry})
	require.NoError(t, err)
	base := registryTestJSON(t, map[string]json.RawMessage{"document_registry": raw})
	for _, files := range [][]dto.TeamContextFile{
		{{Path: entry.Path, Scope: "project", State: "loaded", Body: "local change", Digest: TeamBytesDigest([]byte("local change"))}},
		{{Path: entry.Path, Scope: "project", State: "not_loaded"}},
	} {
		require.NoError(t, validateTeamDocumentRegistryReadback(base, base, dto.TeamContextEnvelope{Handoff: dto.TeamContextHandoff{Content: string(base)}, FileContext: files}))
	}
	require.Error(t, validateTeamDocumentRegistryReadback(base, []byte(`{}`), dto.TeamContextEnvelope{Handoff: dto.TeamContextHandoff{Content: `{}`}}))
	changed := entry
	changed.SHA256 = TeamBytesDigest([]byte("new bytes"))
	changedRaw, err := mergeTeamContextDocumentRegistry(nil, []teamContextDocumentRegistryEntry{changed})
	require.NoError(t, err)
	candidate := registryTestJSON(t, map[string]json.RawMessage{"document_registry": changedRaw})
	_, err = teamDocumentRegistryAdditions(base, candidate)
	require.Error(t, err, "a local edit cannot silently rewrite historical source evidence")
}
