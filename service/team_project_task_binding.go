package service

import (
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamProjectTaskLineageInstruction = `Task continuity policy team-task-lineage/v1: when replacing an existing assignment of the same unfinished work, set replaces_task_id to its exact recorded task_id; when splitting unfinished parent work, set parent_task_id and decomposition_reason. Use only existing accepted tasks from the same project/run. Never fabricate IDs or reset elapsed time, result anchors, failed attempts or budgets by creating a new task key. The server derives lineage/timing, and accepted context_continuation reassignments retain their original source identities. File inputs bind only actually loaded exact document versions; a path or planned reference does not prove that a model consumed a document.`

// Called only inside the accepted plan transaction, after the client's exact
// receipt/ACK and run version have been checked. It grants no new execution.
func bindTeamAcceptedProjectInputsTx(tx *gorm.DB, run model.TeamRun, envelope dto.TeamContextEnvelope, plan dto.TeamPlan, tasks []model.TeamTask) error {
	files := map[string]dto.TeamContextFile{}
	for _, file := range append(append([]dto.TeamContextFile{}, envelope.Constraints...), envelope.FileContext...) {
		if file.State == "loaded" && file.Digest == TeamBytesDigest([]byte(file.Body)) {
			files[file.Path] = file
		}
	}
	hasDocuments := tx.Migrator().HasTable(&model.TeamProjectDocumentVersion{})
	replacementClaims := map[string]bool{}
	continuationReplacements := map[string]string{}
	if plan.ContextContinuation != nil {
		for _, replacement := range plan.ContextContinuation.Reassignments {
			continuationReplacements[replacement.TaskKey] = replacement.SourceTaskID
		}
	}
	for i, spec := range plan.Tasks {
		if source := continuationReplacements[spec.TaskKey]; source != "" {
			if spec.ReplacesTaskID != "" && spec.ReplacesTaskID != source {
				return teamProtocolError("team_task_lineage_invalid", 422, "replacement disagrees with accepted continuation source")
			}
			spec.ReplacesTaskID = source
		}
		task := &tasks[i]
		task.TaskLineageID, task.RootTaskID = task.ID, task.ID
		task.ParentTaskID, task.ReplacesTaskID, task.DecompositionReason = spec.ParentTaskID, spec.ReplacesTaskID, spec.DecompositionReason
		for _, relation := range []struct {
			id          string
			replacement bool
		}{{spec.ParentTaskID, false}, {spec.ReplacesTaskID, true}} {
			if relation.id == "" {
				continue
			}
			var previous model.TeamTask
			ownedRuns := tx.Model(&model.TeamRun{}).Select("id").Where("owner_key = ? AND project_id = ? AND user_id = ? AND answer_user_id = ?", run.OwnerKey, run.ProjectID, run.UserID, run.AnswerUserID)
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id IN (?)", relation.id, ownedRuns).First(&previous).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return teamProtocolError("team_task_lineage_invalid", 422, "task lineage must reference an accepted task in this owned project")
			}
			if err != nil {
				return err
			}
			if previous.RunID != run.ID || previous.PlanVersion >= run.Version {
				return teamProtocolError("team_task_lineage_invalid", 422, "task lineage requires a preceding accepted plan in this run")
			}
			if previous.RootTaskID != "" {
				task.RootTaskID = previous.RootTaskID
			} else {
				task.RootTaskID = previous.ID
			}
			if !relation.replacement {
				continue
			}
			if replacementClaims[previous.ID] {
				return teamProtocolError("team_task_lineage_invalid", 422, "one prior task cannot have two replacement owners")
			}
			replacementClaims[previous.ID] = true
			var claimed int64
			if err = tx.Model(&model.TeamTask{}).Where("run_id = ? AND replaces_task_id = ?", run.ID, previous.ID).Count(&claimed).Error; err != nil {
				return err
			}
			if claimed != 0 {
				return teamProtocolError("team_task_lineage_invalid", 409, "prior task already has a recorded replacement")
			}
			task.TaskLineageID = previous.TaskLineageID
			if task.TaskLineageID == "" {
				task.TaskLineageID = previous.ID
			}
			task.FirstStartedAt, task.LastQualifyingResultAt, task.ResultAnchor = previous.FirstStartedAt, previous.LastQualifyingResultAt, previous.ResultAnchor
			task.AttemptCount, task.ActiveDurationMS, task.ExplicitPauseDurationMS = previous.AttemptCount, previous.ActiveDurationMS, previous.ExplicitPauseDurationMS
			task.TimingStatus, task.TimingSourceCursor, task.ResultReviewDueAt = previous.TimingStatus, previous.TimingSourceCursor, previous.ResultReviewDueAt
		}
		versions := []string{}
		seen := map[string]bool{}
		missing := false
		for _, ref := range spec.InputRefs {
			if !strings.HasPrefix(ref, "file:") {
				continue
			}
			path := strings.TrimPrefix(ref, "file:")
			file, ok := files[path]
			if !hasDocuments || !ok {
				missing = true
				continue
			}
			var document model.TeamProjectDocumentVersion
			err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("owner_key = ? AND project_id = ? AND logical_path = ? AND content_sha256 = ? AND bytes = ? AND received_at > 0", run.OwnerKey, run.ProjectID, path, file.Digest, len([]byte(file.Body))).Order("revision DESC, id DESC").First(&document).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				missing = true
				continue
			}
			if err != nil {
				return err
			}
			var original []byte
			if document.Content != nil {
				var decodeErr error
				original, decodeErr = TeamProjectDocumentBytes(document)
				if decodeErr != nil {
					return teamProtocolError("team_document_integrity_failed", 409, "accepted file differs from its stored document version")
				}
			} else if document.ContentEncoding == "object-v1" && document.Bytes <= dto.TeamContextByteBudget {
				// Keep the existing context budget. A large original merely saved
				// on the server does not prove a task received its full contents.
				store, loadErr := ConfiguredTeamProjectBlobStore(tx)
				if loadErr != nil {
					return loadErr
				}
				stream, openErr := store.OpenStream(tx.Statement.Context, run.OwnerKey, run.ProjectID, document.ObjectRef, 0, -1)
				if openErr != nil {
					return teamProtocolError("team_document_body_unavailable", 409, "accepted document original needs controlled recovery")
				}
				var readErr error
				original, readErr = io.ReadAll(io.LimitReader(stream, dto.TeamContextByteBudget+1))
				_ = stream.Close()
				if readErr != nil || stream.Bytes != document.Bytes || stream.PlainSHA256 != document.ContentSHA256 {
					return teamProtocolError("team_document_integrity_failed", 409, "accepted file differs from its stored document version")
				}
			} else {
				// A path/reference alone is not evidence of accepted input use.
				missing = true
				continue
			}
			if int64(len(original)) != document.Bytes || TeamBytesDigest(original) != file.Digest || string(original) != file.Body {
				return teamProtocolError("team_document_integrity_failed", 409, "accepted file differs from its stored document version")
			}
			if !seen[document.ID] {
				versions = append(versions, document.ID)
				seen[document.ID] = true
			}
			adopted := []string{}
			if document.AdoptedTaskIDsJSON != "" && common.Unmarshal([]byte(document.AdoptedTaskIDsJSON), &adopted) != nil {
				return teamProtocolError("team_document_adoption_invalid", 409, "document adoption index needs reconciliation")
			}
			if !containsTeamString(adopted, task.ID) {
				adopted = append(adopted, task.ID)
				sort.Strings(adopted)
				body, err := common.Marshal(adopted)
				if err != nil {
					return err
				}
				if err = tx.Model(&model.TeamProjectDocumentVersion{}).Where("id = ? AND owner_key = ? AND project_id = ?", document.ID, run.OwnerKey, run.ProjectID).Update("adopted_task_ids_json", model.TeamDocument(body)).Error; err != nil {
					return err
				}
			}
		}
		sort.Strings(versions)
		body, err := common.Marshal(versions)
		if err != nil {
			return err
		}
		task.DocumentVersionIDsJSON = model.TeamDocument(body)
		task.DocumentBindingStatus = "accepted_inputs_bound"
		if missing {
			task.DocumentBindingStatus = "document_versions_missing"
		}
	}
	return nil
}
