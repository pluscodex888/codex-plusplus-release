package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func teamContextFixture(t *testing.T) (TeamContextService, TeamOwner, dto.TeamContextEnvelope) {
	t.Helper()
	// Only the explicitly registered SQL integration test can supply a database.
	// Environment variables never change ordinary fixtures away from SQLite.
	db := teamImageSelfSQLFixtureDB(t)
	if db == nil {
		var err error
		db, err = gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
		require.NoError(t, err)
	}
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.Team{}, &model.TeamProject{}, &model.TeamWorkspaceBinding{}, &model.TeamContextReceipt{}))
	require.NoError(t, db.Create(&model.Team{ID: 11, UserID: 1, TemplateID: 1, TemplateKey: "small_elite"}).Error)
	require.NoError(t, db.Create(&model.Team{ID: 12, UserID: 2, TemplateID: 1, TemplateKey: "small_elite"}).Error)
	handoff := `{"schema_version":1,"project_key":"project-key","state_epoch":"state1","revision":1,"goal":"保留工具上下文"}`
	digest, err := TeamHandoffDigest([]byte(handoff))
	require.NoError(t, err)
	handoff = strings.TrimSuffix(handoff, "}") + `,"payload_digest":"` + digest + `"}`
	capabilities := json.RawMessage(`{"tools":["exec","apply_patch"],"cancel":true}`)
	capDigest, err := TeamJSONDigest(capabilities)
	require.NoError(t, err)
	e := dto.TeamContextEnvelope{ProtocolVersion: 1, ClientInstanceID: "client1", WorkspaceID: "workspace1", WorkspaceEpoch: "epoch1", ProjectKey: "project-key", TeamID: "11", SessionID: "session1", BranchID: "main", ClientTurnID: "turn1", IdempotencyKey: "idem1", History: dto.TeamContextHistory{Mode: "full", Items: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"start"}`)}}, Handoff: dto.TeamContextHandoff{Epoch: "state1", Revision: 1, Content: handoff, PayloadDigest: digest, FileDigest: TeamBytesDigest([]byte(handoff))}, WorkspaceManifest: json.RawMessage(`{"files":[]}`), ToolsCapabilities: capabilities, CapabilitiesDigest: capDigest, CurrentGoal: "finish"}
	return TeamContextService{DB: db}, TeamOwner{UserID: 1, AnswerUserID: "answer-owner1"}, e
}

func encodeTeamContext(t *testing.T, e dto.TeamContextEnvelope) []byte {
	t.Helper()
	b, err := common.Marshal(e)
	require.NoError(t, err)
	return b
}

func requireTeamContextError(t *testing.T, err error, code string) {
	t.Helper()
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, code, protocol.Code)
}

func TestTeamContextLongHistoryPreservesOrderedToolsAndIdempotency(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	e.History.Items = nil
	for i := 0; i < 300; i++ {
		e.History.Items = append(e.History.Items, json.RawMessage(`{"type":"message","role":"user","content":"context"}`))
	}
	e.History.Items = append(e.History.Items, json.RawMessage(`{"type":"function_call","id":"fc_X","call_id":"call_provider:odd.1","name":"exec","arguments":"{\"cmd\":\"echo 黄鹂\"}","status":"completed","reasoning_content":"keep"}`), json.RawMessage(`{"type":"function_call_output","id":"out_X","call_id":"call_provider:odd.1","output":"黄鹂"}`))
	first, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	replay, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	assert.Equal(t, first, replay)
	record, err := s.Read(context.Background(), owner, first.ContextReceiptID)
	require.NoError(t, err)
	var items []json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(record.HistoryJSON), &items))
	assert.Equal(t, e.History.Items, items)
	e.ProjectID = first.ProjectID
	e.BaseContextReceiptID = first.ContextReceiptID
	e.BaseDigest = first.Digest
	e.ClientTurnID = "turn2"
	e.IdempotencyKey = "idem2"
	e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: first.SnapshotID, Items: []json.RawMessage{json.RawMessage(`{"type":"message","role":"assistant","status":"completed","content":"next"}`)}}
	next, err := s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	assert.EqualValues(t, 2, next.ContextRevision)
	record, err = s.Read(context.Background(), owner, next.ContextReceiptID)
	require.NoError(t, err)
	var nextItems []json.RawMessage
	require.NoError(t, common.Unmarshal([]byte(record.HistoryJSON), &nextItems))
	require.Len(t, nextItems, 303)
	assert.Equal(t, items, nextItems[:302])
	e.CurrentGoal = "different"
	_, err = s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_idempotency_conflict")
}

func TestTeamContextCarriesVersionedObjectivesAcrossDeltaWithoutClearing(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	objectives := dto.TeamObjectiveContext{SchemaVersion: 1, Revision: 1, LongTerm: "ship the product safely", MidTerm: "finish the current integration", ShortTerm: "reproduce and fix the failing request", DocumentRefs: []string{"goals.md"}}
	withoutDigest := objectives
	withoutDigest.Digest = ""
	body, err := common.Marshal(withoutDigest)
	require.NoError(t, err)
	objectives.Digest, err = TeamJSONDigest(body)
	require.NoError(t, err)
	e.Objectives = objectives
	first, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	e.ProjectID = first.ProjectID
	e.BaseContextReceiptID = first.ContextReceiptID
	e.BaseDigest = first.Digest
	e.ClientTurnID = "turn2"
	e.IdempotencyKey = "idem2"
	e.Objectives = dto.TeamObjectiveContext{}
	e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: first.SnapshotID, Items: []json.RawMessage{json.RawMessage(`{"type":"message","role":"user","content":"continue"}`)}}
	second, err := s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	record, err := s.Read(context.Background(), owner, second.ContextReceiptID)
	require.NoError(t, err)
	var stored dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(record.EnvelopeJSON), &stored))
	assert.Equal(t, objectives, stored.Objectives)
}

func TestTeamContextRejectsRealByteOverflowWithoutTruncation(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	item, err := common.Marshal(map[string]any{"type": "message", "role": "user", "content": strings.Repeat("黄", dto.TeamHistoryByteBudget/3+1)})
	require.NoError(t, err)
	e.History.Items = []json.RawMessage{item}
	_, err = s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_history_too_large")
	assert.NotContains(t, err.Error(), "黄")
	var n int64
	require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Count(&n).Error)
	assert.Zero(t, n)
}

func TestTeamContextOwnerSessionAndWorkspaceCAS(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	first, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	_, err = s.Read(context.Background(), TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}, first.SnapshotID)
	requireTeamContextError(t, err, "team_context_not_found")
	_, err = s.Read(context.Background(), TeamOwner{UserID: 1, AnswerUserID: "changed-answer"}, first.SnapshotID)
	requireTeamContextError(t, err, "team_context_not_found")
	e.ProjectID = first.ProjectID
	e.WorkspaceID = "copied-workspace"
	e.IdempotencyKey = "copied"
	_, err = s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_workspace_mismatch")
	e.WorkspaceID = "workspace1"
	e.ProjectID = first.ProjectID
	e.IdempotencyKey = "idem2"
	e.ClientTurnID = "turn2"
	e.BaseContextReceiptID = first.ContextReceiptID
	e.BaseDigest = first.Digest
	e.SessionID = "other-session"
	e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: first.SnapshotID}
	_, err = s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_context_conflict")
	e.SessionID = "session1"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: first.SnapshotID}
	second, err := s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	e.IdempotencyKey = "stale"
	e.ClientTurnID = "turn3"
	_, err = s.Submit(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_context_conflict")
	var binding model.TeamWorkspaceBinding
	require.NoError(t, s.DB.First(&binding).Error)
	assert.Equal(t, second.SnapshotID, binding.LatestReceiptID)
}

func TestTeamContextIncompleteHistoryDoesNotAdvanceCommittedState(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	first, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	e.ProjectID = first.ProjectID
	e.BaseContextReceiptID = first.SnapshotID
	e.BaseDigest = first.Digest
	e.IdempotencyKey = "bad"
	e.ClientTurnID = "badturn"
	for _, item := range []string{`{"type":"message","role":"assistant","status":"in_progress"}`, `{"type":"function_call","call_id":"pending","name":"exec"}`, `{"type":"function_call_output","call_id":"missing","output":"do not commit"}`} {
		e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: first.SnapshotID, Items: []json.RawMessage{json.RawMessage(item)}}
		_, err = s.Submit(context.Background(), owner, encodeTeamContext(t, e))
		require.Error(t, err)
	}
	var n int64
	require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Count(&n).Error)
	assert.EqualValues(t, 1, n)
	var binding model.TeamWorkspaceBinding
	require.NoError(t, s.DB.First(&binding).Error)
	assert.Equal(t, first.SnapshotID, binding.LatestReceiptID)
}

func TestTeamContextManualEditAndAmbiguousJSONRejected(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	e.Handoff.Content = strings.Replace(e.Handoff.Content, "保留", "手改", 1)
	_, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, e))
	requireTeamContextError(t, err, "team_context_invalid")
	_, err = s.Submit(context.Background(), owner, []byte(`{"protocol_version":1,"protocol_version":1}`))
	requireTeamContextError(t, err, "team_context_invalid")
	_, err = TeamJSONDigest([]byte(`{"a":1,"a":2}`))
	require.Error(t, err)
	first, err := TeamJSONDigest([]byte(`{"z":1.0,"a":"<黄鹂>","b":[2,1]}`))
	require.NoError(t, err)
	second, err := TeamJSONDigest([]byte(`{"b":[2,1],"a":"\u003c黄鹂\u003e","z":1}`))
	require.NoError(t, err)
	assert.Equal(t, first, second)
}
