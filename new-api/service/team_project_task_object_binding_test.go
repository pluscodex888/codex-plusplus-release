package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamProjectAcceptedPlanBindsVerifiedEncryptedDocument(t *testing.T) {
	file := dto.TeamContextFile{Path: "docs/object-design.md", State: "loaded", Body: "Accepted encrypted design\r\n"}
	file.Digest = TeamBytesDigest([]byte(file.Body))
	s, contexts, owner, envelope, receipt := teamRunFixture(t, func(e *dto.TeamContextEnvelope) { e.FileContext = append(e.FileContext, file) })
	require.NoError(t, s.DB.AutoMigrate(&model.TeamProjectDocumentVersion{}, &model.TeamProjectBlobObject{}, &model.TeamProjectBlobChunk{}, &model.TeamProjectGitInventory{}, &model.TeamProjectGitInventoryPage{}, &model.TeamProjectGitTreeSpool{}))
	root, err := os.MkdirTemp(os.TempDir(), "team-document-adoption-r481-")
	require.NoError(t, err)
	t.Logf("retained_runtime=%s creator=service/team_project_task_object_binding_test.go", root)
	key := bytes.Repeat([]byte{41}, 32)
	keyPath := filepath.Join(root, "synthetic-key")
	require.NoError(t, os.WriteFile(keyPath, key, 0600))
	keyID := TeamBytesDigest(key)
	keyring, err := common.Marshal(map[string]any{"schema": "team.project.object.keyring.v1", "active_key_id": keyID, "keys": map[string]string{keyID: keyPath}})
	require.NoError(t, err)
	keyringPath := filepath.Join(root, "keyring.json")
	require.NoError(t, os.WriteFile(keyringPath, keyring, 0600))
	config, err := common.Marshal(map[string]any{"schema": "team.project.object.store.v1", "root": filepath.Join(root, "objects"), "max_object_bytes": 8 << 20, "project_quota_bytes": 16 << 20, "total_quota_bytes": 32 << 20, "reserve_bytes": 64 << 20})
	require.NoError(t, err)
	configPath := filepath.Join(root, "store.json")
	require.NoError(t, os.WriteFile(configPath, config, 0600))
	t.Setenv("TEAM_PROJECT_OBJECT_STORE_CONFIG", configPath)
	t.Setenv("TEAM_PROJECT_OBJECT_KEYRING_FILE", keyringPath)
	store, err := ConfiguredTeamProjectBlobStore(s.DB)
	require.NoError(t, err)
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	object, err := store.Receive(context.Background(), TeamProjectBlobSource{OwnerKey: ownerKey, ProjectID: receipt.ProjectID, BindingID: "synthetic-binding", BindingRevision: 1, Kind: "project_document", ID: "object-design", Version: "v1", Bytes: int64(len(file.Body)), ExpectedSHA256: file.Digest, Protected: true}, bytes.NewBufferString(file.Body), 1)
	require.NoError(t, err)
	require.Equal(t, "sealed", object.State)
	doc := model.TeamProjectDocumentVersion{ID: "encrypted-design-v1", DocumentID: "encrypted-design", OwnerKey: ownerKey, ProjectID: receipt.ProjectID, LogicalPath: file.Path, Revision: 1, ContentEncoding: "object-v1", ObjectRef: object.ObjectRef, ContentSHA256: file.Digest, Bytes: int64(len(file.Body)), ReceivedAt: time.Now().Unix(), Availability: "received"}
	require.NoError(t, s.DB.Create(&doc).Error)
	run, _ := startTeamRun(t, s, owner, receipt)
	plan := simpleTeamPlan(receipt.SnapshotID)
	plan.Tasks[0].InputRefs = append(plan.Tasks[0].InputRefs, "file:"+file.Path)
	candidate, err := s.ProposePlan(context.Background(), owner, run.RunID, run.Version, plan)
	require.NoError(t, err)
	envelope.BaseContextReceiptID, envelope.BaseDigest, envelope.IdempotencyKey = receipt.SnapshotID, receipt.Digest, "encrypted-document-plan-commit"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	envelope.Handoff = dto.TeamContextHandoff{Epoch: envelope.Handoff.Epoch, Revision: envelope.Handoff.Revision + 1, Content: string(candidate.Content), PayloadDigest: candidate.PayloadDigest, FileDigest: candidate.FileDigest}
	committed, err := contexts.Submit(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	require.NoError(t, s.AcceptPlan(context.Background(), owner, run.RunID, candidate.ID, candidate.CommitID, committed.SnapshotID))
	var task model.TeamTask
	require.NoError(t, s.DB.Where("run_id = ? AND task_key = ?", run.RunID, "code").First(&task).Error)
	assert.JSONEq(t, `["encrypted-design-v1"]`, string(task.DocumentVersionIDsJSON))
	assert.Equal(t, "accepted_inputs_bound", task.DocumentBindingStatus)
	require.NoError(t, s.DB.First(&doc, "id = ?", doc.ID).Error)
	assert.Contains(t, string(doc.AdoptedTaskIDsJSON), task.ID)
	// A second plan that names a file but did not load it must not inherit the
	// first task's adoption merely because the encrypted original exists.
	var storedRun model.TeamRun
	require.NoError(t, s.DB.First(&storedRun, "id = ?", run.RunID).Error)
	unchecked := []model.TeamTask{{ID: "unloaded-task"}}
	err = bindTeamAcceptedProjectInputsTx(s.DB, storedRun, dto.TeamContextEnvelope{}, dto.TeamPlan{Tasks: []dto.TeamPlannedTask{{InputRefs: []string{"file:" + file.Path}}}}, unchecked)
	require.NoError(t, err)
	assert.Equal(t, "document_versions_missing", unchecked[0].DocumentBindingStatus)
	assert.JSONEq(t, `[]`, string(unchecked[0].DocumentVersionIDsJSON))
}
