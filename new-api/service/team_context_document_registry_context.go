package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// This check runs in the receipt/CAS transaction. A syntactically valid local
// HANDOFF cannot manufacture server provenance or commit an unread new file.
// It deliberately does not pin later local file bytes to historical writes.
func validateTeamDocumentRegistryContext(tx *gorm.DB, owner TeamOwner, bindingID string, binding model.TeamWorkspaceBinding, e dto.TeamContextEnvelope, newBinding, adopting bool) error {
	_, incoming, err := teamDocumentRegistryFromHandoff([]byte(e.Handoff.Content))
	if err != nil {
		return err
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	if newBinding {
		if incoming == nil || len(incoming.Entries) == 0 {
			return nil
		}
		cache := teamDocumentRegistryOriginCache{receipts: map[string]*teamDocumentRegistryOriginReceipt{}}
		for _, entry := range incoming.Entries {
			if err := validateTeamDocumentRegistryOrigin(tx, ownerKey, e, entry, adopting, &cache); err != nil {
				return err
			}
		}
		return nil
	}
	var base model.TeamContextReceipt
	if err := tx.Where("id = ? AND owner_key = ? AND binding_id = ?", binding.LatestReceiptID, ownerKey, bindingID).First(&base).Error; err != nil {
		return err
	}
	if err := verifyTeamContextMirror(base); err != nil {
		return err
	}
	var original dto.TeamContextEnvelope
	if common.Unmarshal([]byte(base.EnvelopeJSON), &original) != nil {
		return teamDocumentRegistryInvalid()
	}
	additions, err := teamDocumentRegistryAdditions([]byte(original.Handoff.Content), []byte(e.Handoff.Content))
	if err != nil || len(additions) == 0 {
		return err
	}
	source := additions[0].Source
	for _, addition := range additions[1:] {
		if addition.Source.RunID != source.RunID || addition.Source.TaskID != source.TaskID || addition.Source.RoleResultDigest != source.RoleResultDigest {
			return teamDocumentRegistryInvalid()
		}
	}
	var candidates []model.TeamHandoffCandidate
	if err := tx.Where("run_id = ? AND task_id = ? AND base_receipt_id = ? AND kind = ? AND state = ? AND file_digest = ?", source.RunID, source.TaskID, base.ID, "role_result", "proposed", e.Handoff.FileDigest).Find(&candidates).Error; err != nil {
		return err
	}
	if len(candidates) != 1 {
		return teamDocumentRegistryInvalid()
	}
	candidate := candidates[0]
	var run model.TeamRun
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", candidate.RunID, ownerKey).First(&run).Error; err != nil {
		return teamDocumentRegistryInvalid()
	}
	// Re-read after the same run lock used by handoff ACK/cancellation.
	if err := tx.Where("id = ? AND state = ?", candidate.ID, "proposed").First(&candidate).Error; err != nil {
		return teamDocumentRegistryInvalid()
	}
	if run.State != "running" || run.Version != candidate.RunVersion || run.InputSnapshotID != base.ID || run.BindingID != bindingID ||
		run.ProjectID != e.ProjectID || run.ClientInstanceID != e.ClientInstanceID || run.WorkspaceID != e.WorkspaceID || run.WorkspaceEpoch != e.WorkspaceEpoch || run.SessionID != e.SessionID ||
		string(candidate.Content) != e.Handoff.Content || candidate.PayloadDigest != e.Handoff.PayloadDigest || candidate.BaseReceiptID != e.BaseContextReceiptID {
		return teamDocumentRegistryInvalid()
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("candidate_id = ? AND run_id = ? AND task_id = ? AND result_digest = ? AND state = ?", candidate.ID, run.ID, candidate.TaskID, source.RoleResultDigest, "proposed").First(&submission).Error; err != nil {
		return teamDocumentRegistryInvalid()
	}
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ? AND plan_version = ? AND worker_epoch = ? AND state = ?", candidate.TaskID, run.ID, run.Version, run.WorkerEpoch, "awaiting_client_commit").First(&task).Error; err != nil {
		return teamDocumentRegistryInvalid()
	}
	if len(e.History.Items) < len(original.History.Items) {
		return teamDocumentRegistryInvalid()
	}
	before, err := common.Marshal([]any{original.History.Items, original.Constraints, original.ToolsCapabilities, original.Objectives, original.CurrentGoal})
	if err != nil {
		return err
	}
	after, err := common.Marshal([]any{e.History.Items[:len(original.History.Items)], e.Constraints, e.ToolsCapabilities, e.Objectives, e.CurrentGoal})
	if err != nil {
		return err
	}
	beforeDigest, beforeErr := TeamJSONDigest(before)
	afterDigest, afterErr := TeamJSONDigest(after)
	if beforeErr != nil || afterErr != nil || beforeDigest != afterDigest {
		return teamDocumentRegistryInvalid()
	}
	return validateTeamDocumentRegistryReadback([]byte(original.Handoff.Content), []byte(candidate.Content), e)
}

// A new session may retain the exact historical entry of the same physical
// project. Explicit Adopt may also retain a known same-owner origin from the
// copied project. Neither case turns that old origin into new write evidence.
func validateTeamDocumentRegistryOrigin(tx *gorm.DB, ownerKey string, e dto.TeamContextEnvelope, entry teamContextDocumentRegistryEntry, adopting bool, cache *teamDocumentRegistryOriginCache) error {
	denied := teamProtocolError("team_document_registry_rebind_required", 409, "document origin could not be verified; restore its accepted handoff receipt before adopting this project")
	source := entry.Source
	var run model.TeamRun
	if err := tx.Where("id = ? AND owner_key = ?", source.RunID, ownerKey).First(&run).Error; err != nil {
		return denied
	}
	samePhysicalOrigin := run.ProjectID == e.ProjectID && run.ClientInstanceID == e.ClientInstanceID && run.WorkspaceID == e.WorkspaceID && run.WorkspaceEpoch == e.WorkspaceEpoch
	var project model.TeamProject
	if err := tx.Where("id = ? AND owner_key = ? AND project_key = ?", run.ProjectID, ownerKey, e.ProjectKey).First(&project).Error; err != nil {
		return denied
	}
	var submission model.TeamRoleSubmission
	if err := tx.Where("run_id = ? AND task_id = ? AND result_digest = ? AND state IN ?", run.ID, source.TaskID, source.RoleResultDigest, []string{"locally_committed", "accepted", "needs_revision", teamVisualHandoffCommitted}).First(&submission).Error; err != nil {
		return denied
	}
	var candidate model.TeamHandoffCandidate
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND run_version = ? AND kind = ? AND state IN ?", submission.CandidateID, run.ID, source.TaskID, source.PlanVersion, "role_result", []string{"accepted", teamVisualHandoffCommitted}).First(&candidate).Error; err != nil {
		return denied
	}
	// A saved withdrawn document is readable provenance, never acceptance or
	// write authorization. Require the durable exact-grant recovery record.
	if candidate.State == teamVisualHandoffCommitted {
		grant, err := teamVisualHandoffGrant(tx, run, candidate, false)
		if err != nil || submission.State != teamVisualHandoffCommitted || candidate.VisualRecoveredAt <= 0 || candidate.VisualRecoveryGrantID != grant.ID || candidate.VisualRecoveryDecisionID == "" || !teamSHA256Digest(candidate.VisualRecoveryDigest) {
			return denied
		}
		decision, err := teamVisualGrantRevocation(tx, run, grant.ID, false)
		if err != nil || decision != candidate.VisualRecoveryDecisionID {
			return denied
		}
	}
	var bundle model.TeamRoleBundleRecord
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND digest = ?", submission.BundleID, run.ID, source.TaskID, source.BundleDigest).First(&bundle).Error; err != nil {
		return denied
	}
	var operation model.TeamToolOperation
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ? AND result_digest = ? AND state = ?", source.OperationID, run.ID, source.TaskID, source.GrantID, source.OperationResultDigest, "completed").First(&operation).Error; err != nil {
		return denied
	}
	var task model.TeamTask
	if err := tx.Where("id = ? AND run_id = ? AND plan_version = ? AND worker_epoch = ?", source.TaskID, run.ID, source.PlanVersion, source.WorkerEpoch).First(&task).Error; err != nil {
		return denied
	}
	accepted, err := cache.read(tx, candidate.CommittedReceiptID, ownerKey, run.BindingID, run.ProjectID)
	if err != nil {
		return denied
	}
	if accepted.envelope.Handoff.Content != string(candidate.Content) || accepted.envelope.Handoff.FileDigest != candidate.FileDigest || accepted.envelope.Handoff.PayloadDigest != candidate.PayloadDigest {
		return denied
	}
	if accepted.registry == nil {
		return denied
	}
	for _, prior := range accepted.registry.Entries {
		if prior == entry {
			if adopting || samePhysicalOrigin {
				return nil
			}
			// After an explicit adoption the original source remains unchanged.
			// A later session may use the destination project's committed copy
			// as its physical-scope bridge; ordinary Submit cannot create one.
			if cache.physicalEntries == nil {
				cache.physicalEntries = map[teamContextDocumentRegistryEntry]bool{}
				var bindings []model.TeamWorkspaceBinding
				if err := tx.Where("owner_key = ? AND project_id = ? AND client_instance_id = ? AND workspace_id = ? AND workspace_epoch = ?", ownerKey, e.ProjectID, e.ClientInstanceID, e.WorkspaceID, e.WorkspaceEpoch).Find(&bindings).Error; err != nil {
					return err
				}
				for _, binding := range bindings {
					local, err := cache.read(tx, binding.LatestReceiptID, ownerKey, binding.ID, e.ProjectID)
					if err != nil || local.registry == nil {
						continue
					}
					for _, copied := range local.registry.Entries {
						cache.physicalEntries[copied] = true
					}
				}
			}
			if cache.physicalEntries[entry] {
				return nil
			}
			return denied
		}
	}
	return denied
}

// A registry can contain many entries from one original handoff. Verify the
// potentially 2 MiB receipt once per transaction, not once per entry.
type teamDocumentRegistryOriginReceipt struct {
	record   model.TeamContextReceipt
	envelope dto.TeamContextEnvelope
	registry *teamContextDocumentRegistry
}

type teamDocumentRegistryOriginCache struct {
	receipts        map[string]*teamDocumentRegistryOriginReceipt
	physicalEntries map[teamContextDocumentRegistryEntry]bool
}

func (cache *teamDocumentRegistryOriginCache) read(tx *gorm.DB, id, ownerKey, bindingID, projectID string) (*teamDocumentRegistryOriginReceipt, error) {
	if cached := cache.receipts[id]; cached != nil {
		if cached.record.OwnerKey != ownerKey || cached.record.BindingID != bindingID || cached.record.ProjectID != projectID {
			return nil, teamDocumentRegistryInvalid()
		}
		return cached, nil
	}
	accepted := &teamDocumentRegistryOriginReceipt{}
	if err := tx.Where("id = ? AND owner_key = ? AND binding_id = ? AND project_id = ?", id, ownerKey, bindingID, projectID).First(&accepted.record).Error; err != nil {
		return nil, err
	}
	if err := verifyTeamContextMirror(accepted.record); err != nil {
		return nil, err
	}
	if common.Unmarshal([]byte(accepted.record.EnvelopeJSON), &accepted.envelope) != nil {
		return nil, teamDocumentRegistryInvalid()
	}
	_, registry, err := teamDocumentRegistryFromHandoff([]byte(accepted.envelope.Handoff.Content))
	if err != nil {
		return nil, err
	}
	accepted.registry = registry
	cache.receipts[id] = accepted
	return accepted, nil
}
