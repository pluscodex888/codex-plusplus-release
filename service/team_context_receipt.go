package service

import (
	"context"
	"encoding/json"

	"github.com/QuantumNous/new-api/dto"
)

// ReadSnapshot reuses the owner-scoped, integrity-checked receipt read. It
// returns the exact stored history bytes, not a reconstruction from map/float
// values, and does not create a run, advance a binding, or acknowledge import.
func (s TeamContextService) ReadSnapshot(ctx context.Context, owner TeamOwner, receiptID string) (*dto.TeamContextReceiptSnapshot, error) {
	record, err := s.Read(ctx, owner, receiptID)
	if err != nil {
		return nil, err
	}
	history := []byte(record.HistoryJSON)
	if len(history) > dto.TeamHistoryByteBudget {
		return nil, teamProtocolError("team_history_too_large", 413, "team history exceeds the byte budget")
	}
	return &dto.TeamContextReceiptSnapshot{
		TeamContextReceipt: dto.TeamContextReceipt{
			ProjectID: record.ProjectID, ContextReceiptID: record.ID, SnapshotID: record.ID,
			ContextRevision: record.ContextRevision, Digest: record.Digest,
			WorkspaceEpoch: record.WorkspaceEpoch, HistoryBytes: record.HistoryBytes,
		},
		HistoryDigest: TeamBytesDigest(history),
		History:       json.RawMessage(history),
	}, nil
}
