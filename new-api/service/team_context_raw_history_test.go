package service

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
)

func rawHistoryEnvelopeFixture(t *testing.T, e dto.TeamContextEnvelope, items string) []byte {
	t.Helper()
	e.History.Items = nil
	encoded := encodeTeamContext(t, e)
	require.Equal(t, 1, bytes.Count(encoded, []byte(`"items":null`)))
	return bytes.Replace(encoded, []byte(`"items":null`), []byte(`"items":`+items), 1)
}

func TestTeamContextRawHistoryAdoptDeltaNone(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	firstRaw := `[ { "type":"message", "role":"user", "content":"<>&\u0061", "opaque":9007199254740993 } ]`
	first, err := s.Adopt(t.Context(), owner, rawHistoryEnvelopeFixture(t, e, firstRaw))
	require.NoError(t, err)
	stored, err := s.Read(t.Context(), owner, first.SnapshotID)
	require.NoError(t, err)
	require.Equal(t, firstRaw, string(stored.HistoryJSON))
	require.Equal(t, len(firstRaw), stored.HistoryBytes)
	require.NoError(t, json.Unmarshal([]byte(stored.EnvelopeJSON), &e))
	e.BaseContextReceiptID = first.ContextReceiptID
	e.BaseDigest = first.Digest
	e.IdempotencyKey = "raw-none"
	e.ClientTurnID = "none-turn"
	e.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: first.SnapshotID}
	none, err := s.Submit(t.Context(), owner, encodeTeamContext(t, e))
	require.NoError(t, err)
	noChange, err := s.Read(t.Context(), owner, none.SnapshotID)
	require.NoError(t, err)
	require.Equal(t, firstRaw, string(noChange.HistoryJSON))
	deltaRaw := "[\n {\"type\":\"message\",\"role\":\"user\",\"content\":\"追加🧭\",\"opaque\":1.2300}\n]"
	e.BaseContextReceiptID = none.ContextReceiptID
	e.BaseDigest = none.Digest
	e.IdempotencyKey = "raw-delta"
	e.ClientTurnID = "delta-turn"
	e.History = dto.TeamContextHistory{Mode: "delta", BaseSnapshotID: none.SnapshotID}
	delta, err := s.Submit(t.Context(), owner, rawHistoryEnvelopeFixture(t, e, deltaRaw))
	require.NoError(t, err)
	merged, err := s.Read(t.Context(), owner, delta.SnapshotID)
	require.NoError(t, err)
	expected := "[" + firstRaw[1:len(firstRaw)-1] + "," + deltaRaw[1:len(deltaRaw)-1] + "]"
	require.Equal(t, expected, string(merged.HistoryJSON))
	snapshot, err := s.ReadSnapshot(t.Context(), owner, delta.SnapshotID)
	require.NoError(t, err)
	require.Equal(t, expected, string(snapshot.History))
	require.Equal(t, TeamBytesDigest([]byte(expected)), snapshot.HistoryDigest)
	// A mirror edit cannot hide behind an unchanged semantic JSON digest.
	corrupt := merged
	corrupt.HistoryJSON = model.TeamDocument(strings.Replace(expected, " {", "{", 1))
	corrupt.HistoryBytes = len(corrupt.HistoryJSON)
	requireTeamContextError(t, verifyTeamContextMirror(*corrupt), "team_context_integrity_error")
}

func TestTeamContextRawWhitespaceCountsTowardBudget(t *testing.T) {
	s, owner, e := teamContextFixture(t)
	raw := "[" + strings.Repeat(" ", dto.TeamHistoryByteBudget) + "]"
	_, err := s.Adopt(t.Context(), owner, rawHistoryEnvelopeFixture(t, e, raw))
	requireTeamContextError(t, err, "team_history_too_large")
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamProject{}).Count(&count).Error)
	require.Zero(t, count)
}
