package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTeamContextReceiptSnapshotAtByteBudgetDoesNotDoubleEncodeHistory(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	content := strings.Repeat("&", dto.TeamHistoryByteBudget/6-50)
	item, err := common.Marshal(map[string]string{"type": "message", "role": "user", "content": content})
	require.NoError(t, err)
	// Add ASCII padding after accounting for the JSON array's two brackets.
	content += strings.Repeat("x", dto.TeamHistoryByteBudget-len(item)-2)
	item, err = common.Marshal(map[string]string{"type": "message", "role": "user", "content": content})
	require.NoError(t, err)
	envelope.History.Items = []json.RawMessage{item}
	accepted, err := s.Adopt(t.Context(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	snapshot, err := s.ReadSnapshot(t.Context(), owner, accepted.SnapshotID)
	require.NoError(t, err)
	assert.Equal(t, dto.TeamHistoryByteBudget, len(snapshot.History))
	wire, err := common.Marshal(snapshot)
	require.NoError(t, err)
	assert.Less(t, len(wire), dto.TeamContextByteBudget)
	var fields map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(wire, &fields))
	assert.Equal(t, snapshot.History, fields["history"])
	assert.Equal(t, TeamBytesDigest(fields["history"]), snapshot.HistoryDigest)
}

func TestTeamContextReceiptSnapshotPreservesStoredBytesWithoutExecution(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	// RawMessage retains this provider integer beyond JavaScript's safe integer
	// range. Decode into any/map and marshal would silently change its bytes.
	envelope.History.Items = []json.RawMessage{
		json.RawMessage(`{ "type":"message", "role":"user", "content":"<>&\u2028\u2029黄鹂\\quoted\"", "opaque":{"counter":9007199254740993,"decimal":1.2300,"token":"\u0061"} }`),
		json.RawMessage(`{"type":"custom_tool_call","id":"ctc_original","call_id":"call:original.1","name":"exec","input":"echo <ok>"}`),
		json.RawMessage(`{"type":"custom_tool_call_output","id":"ctco_original","call_id":"call:original.1","output":"<ok>&done","opaque":{"n":9007199254740995}}`),
	}
	accepted, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	stored, err := s.Read(context.Background(), owner, accepted.SnapshotID)
	require.NoError(t, err)
	var bindingBefore model.TeamWorkspaceBinding
	require.NoError(t, s.DB.First(&bindingBefore).Error)

	snapshot, err := s.ReadSnapshot(context.Background(), owner, accepted.SnapshotID)
	require.NoError(t, err)
	assert.Equal(t, *accepted, snapshot.TeamContextReceipt)
	assert.Equal(t, string(stored.HistoryJSON), string(snapshot.History))
	assert.Equal(t, TeamBytesDigest([]byte(stored.HistoryJSON)), snapshot.HistoryDigest)
	assert.Contains(t, string(snapshot.History), `9007199254740993`)
	assert.Contains(t, string(snapshot.History), `9007199254740995`)
	assert.Contains(t, string(snapshot.History), `1.2300`)
	assert.Contains(t, string(snapshot.History), `\u003c\u003e\u0026`)
	assert.Contains(t, string(snapshot.History), `"token":"\u0061"`)
	// The response encoder must not alter already committed raw JSON bytes.
	wire, err := common.Marshal(snapshot)
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, common.Unmarshal(wire, &fields))
	assert.Equal(t, []byte(stored.HistoryJSON), []byte(fields["history"]))
	assert.Len(t, fields, 9)
	assert.Less(t, len(wire), dto.TeamContextByteBudget)

	again, err := s.ReadSnapshot(context.Background(), owner, accepted.SnapshotID)
	require.NoError(t, err)
	assert.Equal(t, snapshot, again)
	var bindingAfter model.TeamWorkspaceBinding
	require.NoError(t, s.DB.First(&bindingAfter).Error)
	assert.Equal(t, bindingBefore, bindingAfter)
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, s.DB.Migrator().HasTable(&model.TeamPlannerAttempt{}))
}

func TestTeamContextReceiptSnapshotOwnerAndMissingIsolation(t *testing.T) {
	s, owner, envelope := teamContextFixture(t)
	accepted, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
	require.NoError(t, err)
	for _, tc := range []struct {
		name, id, code string
		owner          TeamOwner
	}{
		{"no user", accepted.SnapshotID, "team_auth_required", TeamOwner{AnswerUserID: owner.AnswerUserID}},
		{"no Answer identity", accepted.SnapshotID, "team_auth_required", TeamOwner{UserID: owner.UserID}},
		{"different New API user", accepted.SnapshotID, "team_context_not_found", TeamOwner{UserID: 2, AnswerUserID: owner.AnswerUserID}},
		{"different Answer user", accepted.SnapshotID, "team_context_not_found", TeamOwner{UserID: owner.UserID, AnswerUserID: "another-answer"}},
		{"missing", common.GetUUID(), "team_context_not_found", owner},
	} {
		t.Run(tc.name, func(t *testing.T) {
			value, err := s.ReadSnapshot(context.Background(), tc.owner, tc.id)
			requireTeamContextError(t, err, tc.code)
			assert.Nil(t, value)
			assert.NotContains(t, err.Error(), "start")
		})
	}
}

func TestTeamContextReceiptSnapshotRejectsCorruptMirror(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit map[string]any
	}{
		{"envelope", map[string]any{"envelope_json": `{"history":{"items":[]}}`}},
		{"history", map[string]any{"history_json": `[]`}},
		{"size", map[string]any{"history_bytes": 2}},
		{"digest", map[string]any{"digest": "changed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, owner, envelope := teamContextFixture(t)
			accepted, err := s.Adopt(context.Background(), owner, encodeTeamContext(t, envelope))
			require.NoError(t, err)
			require.NoError(t, s.DB.Model(&model.TeamContextReceipt{}).Where("id = ?", accepted.SnapshotID).Updates(tc.edit).Error)
			value, err := s.ReadSnapshot(context.Background(), owner, accepted.SnapshotID)
			requireTeamContextError(t, err, "team_context_integrity_error")
			assert.Nil(t, value)
		})
	}
}
