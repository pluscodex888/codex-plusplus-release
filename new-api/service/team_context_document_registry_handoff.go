package service

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

// Called under the authenticated run lock, after prepared bundle, grant and
// evidence versions have been revalidated. A role can cite a deliverable but
// cannot supply registry fields or promote a read/exec artifact into a write.
func prepareTeamDocumentRegistry(tx *gorm.DB, owner TeamOwner, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, result dto.TeamRoleResult, resultDigest string, envelope dto.TeamContextEnvelope) (json.RawMessage, []TeamRegisteredGap, error) {
	if len(task.Specification) == 0 {
		return nil, nil, nil
	}
	var spec dto.TeamPlannedTask
	if common.Unmarshal([]byte(task.Specification), &spec) != nil {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	if len(spec.ContextOutputs) == 0 {
		return nil, nil, nil
	}
	if run.OwnerKey != teamScopeKey(owner.UserID, owner.AnswerUserID) || task.RunID != run.ID || bundle.RunID != run.ID || bundle.TaskID != task.ID || task.PlanVersion != run.Version || bundle.WorkspaceEpoch != run.WorkspaceEpoch || bundle.ProjectID != run.ProjectID || envelope.ProjectID != run.ProjectID || result.TaskID != task.ID {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	raw, err := common.Marshal(result)
	if err != nil {
		return nil, nil, err
	}
	computed, err := TeamJSONDigest(raw)
	if err != nil || computed != resultDigest {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	original, priorRegistry, err := teamDocumentRegistryFromHandoff([]byte(envelope.Handoff.Content))
	if err != nil {
		return nil, nil, err
	}
	entries := []teamContextDocumentRegistryEntry{}
	registered := map[string]bool{}
	capacityGaps := map[string]bool{}
	priorPaths := map[string]teamContextDocumentRegistryEntry{}
	if priorRegistry != nil {
		for _, entry := range priorRegistry.Entries {
			priorPaths[strings.ToLower(entry.Path)] = entry
		}
	}
	for _, delivery := range result.Deliverables {
		parts := strings.SplitN(delivery.ArtifactRef, ":", 3)
		if len(parts) != 3 || parts[0] != "artifact" {
			continue
		}
		declaration := teamContextOutputPath(spec, parts[2])
		if declaration == nil {
			continue
		}
		if parts[2] != declaration.Path || registered[declaration.Path] || !teamDocumentRegistryControlID(parts[1]) {
			return nil, nil, teamDocumentRegistryInvalid()
		}
		artifact, op, err := verifiedTeamContextOutputDelivery(tx, run, task, *declaration, parts[1], delivery, result.Evidence)
		if err != nil {
			return nil, nil, err
		}
		if artifact == nil {
			continue
		} // Owned recovery below; do not invent evidence.
		if prior, exists := priorPaths[strings.ToLower(artifact.Path)]; exists {
			if prior.Path != artifact.Path || prior.Kind != artifact.Kind {
				return nil, nil, teamDocumentRegistryInvalid()
			}
			// Subsequent legitimate revisions are recorded by their own operation
			// and role submission. They do not replace the first registration.
			registered[declaration.Path] = true
			continue
		}
		entry := teamContextDocumentRegistryEntry{Path: artifact.Path, Kind: artifact.Kind, SHA256: artifact.Digest, Source: teamContextDocumentRegistrySource{
			RunID: run.ID, TaskID: task.ID, PlanVersion: task.PlanVersion, GrantID: op.GrantID, WorkerEpoch: task.WorkerEpoch, OperationID: op.ID,
			OperationResultDigest: op.ResultDigest, RoleResultDigest: resultDigest, BundleDigest: bundle.Digest,
		}}
		projected := teamContextDocumentRegistry{Schema: "document_registry/v1", Entries: []teamContextDocumentRegistryEntry{}}
		if priorRegistry != nil {
			projected.Entries = append(projected.Entries, priorRegistry.Entries...)
		}
		projected.Entries = append(projected.Entries, entries...)
		projected.Entries = append(projected.Entries, entry)
		body, err := common.Marshal(projected)
		if err != nil {
			return nil, nil, err
		}
		if len(projected.Entries) > teamDocumentRegistryEntryLimit || len(body) > teamDocumentRegistryLimit {
			capacityGaps[declaration.Path] = true
			continue // Preserve the report and original registry; do not evict.
		}
		registered[declaration.Path] = true
		entries = append(entries, entry)
	}
	gaps := []TeamRegisteredGap{}
	for _, output := range spec.ContextOutputs {
		if !registered[output.Path] {
			gap := TeamRegisteredGap{GapKey: "context_document:" + TeamBytesDigest([]byte(output.Path)), Kind: "context_document", MissingItem: output.Path,
				Impact: "declared specification has no complete fixed-write delivery evidence", AffectedTaskID: task.ID, ResolutionOwner: task.RoleKey, Coordinator: model.TeamRoleAssistant,
				NextAction: "recover or complete the declared fixed write and submit its matching deliverable and operation evidence", ResumeCondition: "document registered and read back from the client workspace", State: "open"}
			if capacityGaps[output.Path] {
				gap.Impact = "document registration capacity exhausted; completed write evidence remains recorded"
				gap.NextAction = "coordinate a supported registry capacity change without removing prior provenance, then recover the recorded delivery"
			}
			gaps = append(gaps, gap)
		}
	}
	merged, err := mergeTeamContextDocumentRegistry(original, entries)
	return merged, gaps, err
}

// Reused at the role submission and the actual ACK. The registry records the
// first origin only; later same-path revisions must still use their own exact
// completed fixed-write operation, delivery digest and evidence reference.
func verifiedTeamContextOutputDelivery(tx *gorm.DB, run model.TeamRun, task model.TeamTask, declaration dto.TeamContextOutput, operationID string, delivery dto.TeamRoleDeliverable, evidence []dto.TeamRoleEvidence) (*teamContextOutputArtifact, *model.TeamToolOperation, error) {
	var op model.TeamToolOperation
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ?", operationID, run.ID, task.ID, "completed").First(&op).Error; err != nil {
		return nil, nil, err
	}
	actualDigest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || actualDigest != op.ResultDigest {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	artifact, err := validateTeamContextOutputOperation(tx, op, []byte(op.ResultJSON), op.State)
	if err != nil || artifact == nil || artifact.Path != declaration.Path || artifact.Kind != declaration.Kind || artifact.Digest != delivery.Digest {
		return nil, nil, teamDocumentRegistryInvalid()
	}
	for _, item := range evidence {
		if item.Source == "tool_journal" && item.Version == op.ResultDigest && item.ActualResultRef == "operation:"+op.ID {
			return artifact, &op, nil
		}
	}
	return nil, nil, nil // Missing evidence remains owned work, never inferred.
}
