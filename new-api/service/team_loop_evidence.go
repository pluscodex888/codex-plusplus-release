package service

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Existing document capture/archival owns the Git receipt. Caller-supplied
// source commits inside observations remain claims, never archive proof.
type teamLoopEvidence struct {
	MaintenanceSource  *teamLoopMaintenanceSource       `json:"maintenance_source,omitempty"`
	Followup           *teamLoopFollowupResult          `json:"followup,omitempty"`
	Schema             string                           `json:"schema"`
	ProjectID          string                           `json:"project_id"`
	WorkflowID         string                           `json:"workflow_id"`
	WorkflowKey        string                           `json:"workflow_key"`
	Observation        *model.TeamLoopObservationRecord `json:"observation,omitempty"`
	Check              *model.TeamLoopCheckReceipt      `json:"check,omitempty"`
	InputDocumentIDs   []string                         `json:"input_document_ids,omitempty"`
	Event              *model.TeamRunEvent              `json:"event,omitempty"`
	Source             *teamLoopEventSource             `json:"source,omitempty"`
	CollectionFailure  *teamLoopCollectionFailure       `json:"collection_failure,omitempty"`
	PatrolResult       *teamLoopPatrolResult            `json:"patrol_result,omitempty"`
	ExecutionAuthority bool                             `json:"execution_authority"`
}

func teamLoopEvidenceID(kind, id string) string {
	return teamScopeKey("team-loop-evidence/v1", kind, id)
}

// The caller owns the transaction with the observation/check and due cursor.
// Immutable evidence enters the existing document_versions fact source; adding
// a new fact-source schema would invalidate unrelated frozen captures.
func storeTeamLoopEvidence(tx *gorm.DB, p model.TeamProject, kind, id string, evidence teamLoopEvidence, at int64) error {
	raw, err := common.Marshal(evidence)
	if err != nil {
		return err
	}
	if len(raw) > TeamProjectStoredDocumentLimit {
		return errors.New("team_loop_evidence_too_large")
	}
	key := teamLoopEvidenceID(kind, id)
	content := model.TeamDocument(raw)
	doc := model.TeamProjectDocumentVersion{
		ID: key, OwnerKey: p.OwnerKey, ProjectID: p.ID, DocumentID: key, Revision: 1,
		LogicalPath: "docs/team-loop/" + evidence.WorkflowID + "/" + kind + "/" + id + ".json",
		Kind:        "assistant_loop_evidence", ContentSHA256: TeamBytesDigest(raw), Bytes: int64(len(raw)),
		ContentType: "application/json", ContentEncoding: "utf8", Content: &content,
		Availability: "received", ReceivedAt: at, CreatedAt: at,
		SourceKind: "server_loop_" + kind, SourceID: id, SourceVersion: evidence.Schema,
		AdoptedTaskIDsJSON: "[]",
	}
	if err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&doc).Error; err != nil {
		return err
	}
	var existing model.TeamProjectDocumentVersion
	if err = tx.Where("id = ? AND owner_key = ? AND project_id = ?", key, p.OwnerKey, p.ID).First(&existing).Error; err != nil {
		return err
	}
	body, err := TeamProjectDocumentBytes(existing)
	if err != nil {
		return err
	}
	if string(body) != string(raw) || existing.SourceKind != doc.SourceKind || existing.SourceID != id {
		return errors.New("team_loop_evidence_conflict")
	}
	return nil
}
