package service

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

// Server integration fixtures use actual service lifecycle and database rows.
// File bytes and model terminal replies here are synthetic inputs, not proof
// of a client's filesystem/installed host. Those have separate client tests.
func registryHandoffFixture(t *testing.T, withEvidence bool) (contextOutputFixture, *model.TeamHandoffCandidate, TeamRoleSubmitRequest) {
	t.Helper()
	f := newContextOutputFixture(t, "write_file")
	op, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "registry-write", f.tool, f.request)
	require.NoError(t, err)
	require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
	require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
	result := dto.TeamRoleResult{SchemaVersion: 1, TaskID: f.task.ID, RoleKey: f.task.RoleKey, ContractVersion: f.bundle.Contract.ContractVersion, InputSnapshotID: f.bundle.InputSnapshotID, ActivityKind: f.bundle.ActivityKind, Outcome: "delivered", Summary: "Specification draft", Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body), Status: "draft", AcceptanceIDs: []string{"spec-draft"}}}, NextRecipient: model.TeamRoleRegressionTesting}
	if withEvidence {
		result.Evidence = []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}
	}
	raw := registryTestJSON(t, result)
	step := teamCompletedJSONStep(t, f.s, f.owner, f.grant, "registry-result", raw)
	request := TeamRoleSubmitRequest{GrantID: f.grant.GrantID, GrantToken: f.grant.Token, ClientInstanceID: "client1", ModelStepID: step.ID, Result: raw}
	candidate, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.task.RunID, request)
	require.NoError(t, err)
	return f, candidate, request
}

func registryCandidateEnvelope(t *testing.T, f contextOutputFixture, candidate *model.TeamHandoffCandidate) dto.TeamContextEnvelope {
	t.Helper()
	base, err := f.contexts.Read(context.Background(), f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &e))
	e.BaseContextReceiptID, e.BaseDigest = base.ID, base.Digest
	e.IdempotencyKey = "registry-commit-" + candidate.ID
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: base.ID}
	e.Handoff = dto.TeamContextHandoff{Epoch: e.Handoff.Epoch, Revision: e.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	e.FileContext = append(e.FileContext, dto.TeamContextFile{Path: "docs/image-spec.json", Scope: "project", State: "loaded", Body: string(f.body), Digest: TeamBytesDigest(f.body)})
	return e
}

func TestTeamDocumentRegistryHandoffRequiresNewFileReadback(t *testing.T) {
	for _, kind := range []string{"missing", "changed", "not_loaded", "wrong_scope", "other_user", "capabilities_changed"} {
		t.Run(kind, func(t *testing.T) {
			f, candidate, _ := registryHandoffFixture(t, true)
			e := registryCandidateEnvelope(t, f, candidate)
			last := len(e.FileContext) - 1
			switch kind {
			case "missing":
				e.FileContext = e.FileContext[:last]
			case "changed":
				e.FileContext[last].Body += " "
				e.FileContext[last].Digest = TeamBytesDigest([]byte(e.FileContext[last].Body))
			case "not_loaded":
				e.FileContext[last].State, e.FileContext[last].Body, e.FileContext[last].Digest = "not_loaded", "", ""
			case "wrong_scope":
				e.FileContext[last].Scope = "other"
			case "capabilities_changed":
				e.ToolsCapabilities = []byte(`{"tools":[]}`)
				e.CapabilitiesDigest, _ = TeamJSONDigest(e.ToolsCapabilities)
			}
			receipt, err := f.contexts.Submit(context.Background(), f.owner, encodeTeamContext(t, e))
			if kind != "other_user" {
				require.Error(t, err, "invalid candidate readback must not publish a usable context receipt")
			} else {
				require.NoError(t, err)
			}
			owner := f.owner
			if kind == "other_user" {
				owner.AnswerUserID += "-other"
			}
			if receipt != nil {
				err = f.s.AcceptHandoff(context.Background(), owner, f.task.RunID, candidate.ID, candidate.CommitID, receipt.SnapshotID)
				require.Error(t, err)
			}
			var source model.TeamTask
			require.NoError(t, f.s.DB.First(&source, "id = ?", f.task.ID).Error)
			require.Equal(t, "awaiting_client_commit", source.State)
			var stored model.TeamHandoffCandidate
			require.NoError(t, f.s.DB.First(&stored, "id = ?", candidate.ID).Error)
			require.Equal(t, "proposed", stored.State)
			run, err := f.s.Read(context.Background(), f.owner, f.task.RunID)
			require.NoError(t, err)
			require.Equal(t, candidate.BaseReceiptID, run.InputSnapshotID)
		})
	}
}

func TestTeamDocumentRegistryMissingEvidenceRetainsOwnedWork(t *testing.T) {
	f, candidate, request := registryHandoffFixture(t, false)
	require.NotContains(t, string(candidate.Content), "document_registry")
	commitTeamRoleCandidate(t, f.s, f.contexts, f.owner, candidate)
	var task model.TeamTask
	require.NoError(t, f.s.DB.First(&task, "id = ?", f.task.ID).Error)
	require.Equal(t, "blocked", task.State)
	var gaps []model.TeamGap
	require.NoError(t, f.s.DB.Where("task_id = ?", f.task.ID).Find(&gaps).Error)
	require.Len(t, gaps, 1)
	require.Equal(t, f.task.RoleKey, gaps[0].ResolutionOwner)
	require.Equal(t, model.TeamRoleAssistant, gaps[0].CoordinatorRole)
	require.NotEmpty(t, gaps[0].NextAction)
	require.NotEmpty(t, gaps[0].ResumeCondition)
	replay, err := f.s.SubmitRoleResult(context.Background(), f.owner, f.task.RunID, request)
	require.NoError(t, err)
	require.Equal(t, candidate.ID, replay.ID)
	var count int64
	require.NoError(t, f.s.DB.Model(&model.TeamGap{}).Where("task_id = ?", f.task.ID).Count(&count).Error)
	require.EqualValues(t, 1, count)
}

func TestTeamDocumentRegistrySourceTamperingAndScopeRejected(t *testing.T) {
	f, candidate, request := registryHandoffFixture(t, true)
	var result dto.TeamRoleResult
	require.NoError(t, common.Unmarshal(request.Result, &result))
	digest, err := TeamJSONDigest(request.Result)
	require.NoError(t, err)
	base, err := f.contexts.Read(context.Background(), f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var e dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &e))
	run, err := f.s.Read(context.Background(), f.owner, f.task.RunID)
	require.NoError(t, err)
	require.NoError(t, f.s.DB.First(&f.task, "id = ?", f.task.ID).Error)
	for _, kind := range []string{"other_user", "other_project", "role_digest", "operation_digest"} {
		t.Run(kind, func(t *testing.T) {
			owner, context, d := f.owner, e, digest
			switch kind {
			case "other_user":
				owner.UserID++
			case "other_project":
				context.ProjectID += "other"
			case "role_digest":
				d = strings.Repeat("9", 64)
			case "operation_digest":
				_, registry, err := teamDocumentRegistryFromHandoff([]byte(candidate.Content))
				require.NoError(t, err)
				require.NoError(t, f.s.DB.Model(&model.TeamToolOperation{}).Where("id = ?", registry.Entries[0].Source.OperationID).Update("result_digest", strings.Repeat("8", 64)).Error)
			}
			_, _, err := prepareTeamDocumentRegistry(f.s.DB, owner, *run, f.task, *f.bundle, result, d, context)
			require.Error(t, err)
		})
	}
}

func TestTeamDocumentRegistrySubsequentFixedWriteKeepsFirstOrigin(t *testing.T) {
	f := newContextOutputFixture(t, "write_file")
	run, err := f.s.Read(context.Background(), f.owner, f.task.RunID)
	require.NoError(t, err)
	base, err := f.contexts.Read(context.Background(), f.owner, run.InputSnapshotID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	var first []byte
	for i, suffix := range []string{"", "\n"} {
		f.body = append(verificationGolden(t, "spec"), []byte(suffix)...)
		request := registryTestJSON(t, map[string]any{"path": "docs/image-spec.json", "content": string(f.body)})
		op, err := f.s.AdmitToolOperation(context.Background(), f.owner, f.grant.GrantID, f.grant.Token, "client1", "revision"+strconv.Itoa(i), f.tool, request)
		require.NoError(t, err)
		require.NoError(t, f.s.RecordToolResult(context.Background(), f.owner, op.ID, "client1", contextOutputResult(t, f), "completed"))
		require.NoError(t, f.s.DB.First(op, "id = ?", op.ID).Error)
		result := dto.TeamRoleResult{TaskID: f.task.ID, Deliverables: []dto.TeamRoleDeliverable{{ArtifactRef: "artifact:" + op.ID + ":docs/image-spec.json", Digest: TeamBytesDigest(f.body)}}, Evidence: []dto.TeamRoleEvidence{{Source: "tool_journal", Version: op.ResultDigest, ActualResultRef: "operation:" + op.ID}}}
		digest, err := TeamJSONDigest(registryTestJSON(t, result))
		require.NoError(t, err)
		registry, gaps, err := prepareTeamDocumentRegistry(f.s.DB, f.owner, *run, f.task, *f.bundle, result, digest, envelope)
		require.NoError(t, err)
		require.Empty(t, gaps)
		if i == 0 {
			first = append([]byte(nil), registry...)
			var handoff map[string]any
			require.NoError(t, common.Unmarshal([]byte(envelope.Handoff.Content), &handoff))
			handoff["document_registry"] = json.RawMessage(registry)
			envelope.Handoff.Content = string(registryTestJSON(t, handoff))
		} else {
			require.Equal(t, first, []byte(registry), "new operation keeps the original registry provenance, including the old SHA")
		}
	}
}

func TestTeamDocumentRegistryProducerCapacityKeepsOwnedDelivery(t *testing.T) {
	f, candidate, request := registryHandoffFixture(t, true)
	base, err := f.contexts.Read(context.Background(), f.owner, candidate.BaseReceiptID)
	require.NoError(t, err)
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(base.EnvelopeJSON), &envelope))
	var document map[string]json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(envelope.Handoff.Content), &document))
	// Budget fixture: valid serialized prior metadata, not 64 executed clients.
	entry, _ := registryTestEntry(t)
	entries := []teamContextDocumentRegistryEntry{}
	for i := 0; i < teamDocumentRegistryEntryLimit; i++ {
		copy := entry
		copy.Path = "docs/old-spec-" + strconv.Itoa(i) + ".json"
		entries = append(entries, copy)
	}
	original, err := mergeTeamContextDocumentRegistry(nil, entries)
	require.NoError(t, err)
	document["document_registry"] = original
	envelope.Handoff.Content = string(registryTestJSON(t, document))
	run, err := f.s.Read(context.Background(), f.owner, f.task.RunID)
	require.NoError(t, err)
	var result dto.TeamRoleResult
	require.NoError(t, common.Unmarshal(request.Result, &result))
	digest, err := TeamJSONDigest(request.Result)
	require.NoError(t, err)
	registry, gaps, err := prepareTeamDocumentRegistry(f.s.DB, f.owner, *run, f.task, *f.bundle, result, digest, envelope)
	require.NoError(t, err, "capacity cannot discard the completed role report")
	require.Equal(t, []byte(original), []byte(registry), "no eviction or truncated prior registry")
	require.Len(t, gaps, 1)
	require.Equal(t, f.task.RoleKey, gaps[0].ResolutionOwner)
	require.Equal(t, "docs/image-spec.json", gaps[0].MissingItem)
	require.Contains(t, gaps[0].Impact, "capacity")
}
