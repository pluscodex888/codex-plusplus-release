package service

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const TeamPlannerBridgePreCreateSource = "verified_historical_bridge_precreate"

// TeamPlannerBridgePreCreateProof is produced only by a trusted maintenance
// adapter that verified the complete closed ledger and pinned bridge source.
// A local send intent has been consumed; it must not be erased or confused
// with the earlier reject-before-local-send boundary. This is not an API DTO.
type TeamPlannerBridgePreCreateProof struct {
	Schema                string `json:"schema"`
	RunID                 string `json:"run_id"`
	AttemptID             string `json:"attempt_id"`
	OwnerKey              string `json:"owner_key"`
	ClaimID               string `json:"claim_id"`
	RunVersion            int64  `json:"run_version"`
	WorkerEpoch           int64  `json:"worker_epoch"`
	RequestDigest         string `json:"request_digest"`
	WireDigest            string `json:"wire_digest"`
	WireProtocol          string `json:"wire_protocol"`
	SentAt                int64  `json:"sent_at"`
	ClosedAt              int64  `json:"closed_at"`
	TerminalAt            int64  `json:"terminal_at"`
	LocalIntentDigest     string `json:"local_intent_digest"`
	ProviderWireDigest    string `json:"provider_wire_digest"`
	LedgerDigest          string `json:"ledger_digest"`
	ClosureDigest         string `json:"closure_digest"`
	ObserverDigest        string `json:"observer_digest"`
	RuntimeDigest         string `json:"runtime_digest"`
	TerminalDigest        string `json:"terminal_digest"`
	ConsumedIntentsBefore int64  `json:"consumed_intents_before"`
	ConsumedIntentsAfter  int64  `json:"consumed_intents_after"`
	OwnerExited           bool   `json:"owner_exited"`
	AuthorityRevoked      bool   `json:"authority_revoked"`
	Stage                 string `json:"stage"`
	OriginPhase           string `json:"origin_phase"`
	RequestCreated        *bool  `json:"request_created"`
	SocketSendObserved    *bool  `json:"socket_send_observed"`
	SocketSendCount       *int64 `json:"socket_send_count"`
	FirstStatusObserved   *bool  `json:"first_status_observed"`
	ResponseBytesObserved *int64 `json:"response_bytes_observed"`
}

func decodePlannerBridgePreCreate(e TeamPlannerUnsentEvidence) (*TeamPlannerBridgePreCreateProof, error) {
	var p TeamPlannerBridgePreCreateProof
	if common.DecodeJsonStrict([]byte(e.Provenance), &p) != nil || p.Schema != "team-planner-bridge-precreate/v1" ||
		e.Source != TeamPlannerBridgePreCreateSource || e.RejectionCode != "bridge_request_not_created" ||
		p.Stage != "forward_failed" || !p.OwnerExited || !p.AuthorityRevoked ||
		p.RequestCreated == nil || *p.RequestCreated || p.SocketSendObserved == nil || *p.SocketSendObserved ||
		p.SocketSendCount == nil || *p.SocketSendCount != 0 || p.FirstStatusObserved == nil || *p.FirstStatusObserved ||
		p.ResponseBytesObserved == nil || *p.ResponseBytesObserved != 0 ||
		p.SentAt <= 0 || p.TerminalAt < p.SentAt || p.ClosedAt < p.TerminalAt || e.ObservedAt < p.ClosedAt ||
		p.ConsumedIntentsBefore < 0 || p.ConsumedIntentsAfter <= p.ConsumedIntentsBefore || p.ConsumedIntentsAfter-p.ConsumedIntentsBefore != 1 ||
		p.ObserverDigest != e.BoundaryDigest {
		return nil, teamPlannerUnsentInvalid()
	}
	switch p.OriginPhase {
	case "session", "ticket", "websocket", "hello":
	default:
		return nil, teamPlannerUnsentInvalid()
	}
	for _, digest := range []string{p.RequestDigest, p.WireDigest, p.LocalIntentDigest, p.ProviderWireDigest,
		p.LedgerDigest, p.ClosureDigest, p.ObserverDigest, p.RuntimeDigest, p.TerminalDigest} {
		if !validPlannerProofDigest(digest) {
			return nil, teamPlannerUnsentInvalid()
		}
	}
	return &p, nil
}

// ValidateTeamPlannerBridgePreCreateEvidence binds the retained boundary proof
// to the exact original attempt. It does not authenticate caller-supplied
// evidence: the trusted adapter must verify the referenced source and receipts.
func ValidateTeamPlannerBridgePreCreateEvidence(e TeamPlannerUnsentEvidence, a model.TeamPlannerAttempt, sentAt int64) error {
	if err := validatePlannerUnsentEvidence(e); err != nil {
		return err
	}
	p, err := decodePlannerBridgePreCreate(e)
	if err != nil {
		return err
	}
	if p.RunID != a.RunID || p.AttemptID != a.ID || p.OwnerKey != a.OwnerKey || p.ClaimID != a.ClaimID ||
		p.RunVersion != a.RunVersion || p.WorkerEpoch != a.WorkerEpoch || p.RequestDigest != a.RequestDigest ||
		p.WireDigest != a.WireDigest || p.WireProtocol != a.WireProtocol || p.SentAt != sentAt {
		return teamPlannerUnsentInvalid()
	}
	return nil
}

func plannerUnsentHistorical(source string) bool {
	return source == "verified_historical_transport" || source == TeamPlannerBridgePreCreateSource
}

func plannerUnsentBoundaryIdentity(e TeamPlannerUnsentEvidence, a model.TeamPlannerAttempt, sentAt int64) error {
	if e.Source == TeamPlannerBridgePreCreateSource {
		return ValidateTeamPlannerBridgePreCreateEvidence(e, a, sentAt)
	}
	return nil
}
