package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/egress"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
	log "github.com/sirupsen/logrus"
)

// One bounded record per physical attempt. Never log payloads, raw upstream
// errors, auth IDs, endpoint credentials, or tool arguments here.
func (m *Manager) logPoolObservation(ctx context.Context, stage poolrouting.Stage, requested string, selected *Auth, scope *poolLeafScope, result PoolLeafResult) {
	p := result.Completion
	reason := ""
	switch {
	case result.Outcome.Err != nil:
		reason = "upstream_request_failed"
	case !p.Complete || p.Failed:
		reason = "native_completion_unconfirmed"
	case p.CredentialID != selected.ID || p.UpstreamModel != stage.UpstreamModel ||
		(stage.Pool == poolrouting.Virtual && (p.ProviderID != stage.ProviderID || p.Fingerprint != scope.fingerprint)):
		reason = "native_binding_mismatch"
	}
	if reason == "" {
		return
	}
	requestID := ""
	if ingress, ok := ctx.Value(poolIngressKey{}).(*poolIngress); ok {
		requestID = ingress.claims.RequestID
		requested = ingress.claims.RequestedModel
	}
	status := 0
	var upstream ce.StatusError
	if errors.As(result.Outcome.Err, &upstream) {
		status = upstream.StatusCode()
	}
	transportKind, transportName, transportCode := "", "", 0
	var transport *egress.Failure
	if errors.As(result.Outcome.Err, &transport) {
		transportKind, transportName, transportCode = transport.Category, transport.Name, transport.Code
	}
	log.WithFields(log.Fields{
		"event":           "pool_observation_anomaly",
		"request_id":      poolObservationValue(requestID),
		"provider_id":     poolObservationValue(stage.ProviderID),
		"requested_model": poolObservationValue(requested),
		"actual_model":    poolObservationValue(stage.ActualModel),
		"upstream_model":  poolObservationValue(stage.UpstreamModel),
		"protocol":        poolObservationValue(selected.Attributes["pool_wire_protocol"]),
		"reason_code":     reason,
		"upstream_status": status,
		"transport_kind":  poolObservationValue(transportKind),
		"transport_name":  poolObservationValue(transportName),
		"transport_code":  transportCode,
		"request_failed":  result.Outcome.Err != nil,
		"observer_blocks": false,
	}).Warn("pool_observation_anomaly")
}

func poolObservationValue(value string) string {
	value = strings.Map(func(r rune) rune {
		if r < 32 || r == 127 {
			return -1
		}
		return r
	}, value)
	runes := []rune(value)
	if len(runes) > 256 {
		return string(runes[:256])
	}
	return value
}
