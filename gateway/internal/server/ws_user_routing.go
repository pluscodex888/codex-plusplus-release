package server

import (
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"answergata/internal/answerclient"
	"answergata/internal/relayclient"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
)

type routingBridgeInput struct {
	SessionID string            `json:"session_id"`
	Query     map[string]string `json:"query"`
	Payload   json.RawMessage   `json:"payload"`
}

func routingBridgeCall(session store.Session, method bridgev2.Method, request *bridgev2.ModelRequest) (answerclient.UserRoutingCall, bool) {
	var input routingBridgeInput
	var call answerclient.UserRoutingCall
	if len(request.GetRequestBody()) > 512<<10 || !decodeStrictJSON(request.GetRequestBody(), &input) {
		return call, false
	}
	operations := map[bridgev2.Method]string{
		bridgev2.Method_USER_ROUTING_CAPABILITIES: "capabilities", bridgev2.Method_USER_ROUTING_LEVEL: "me/level", bridgev2.Method_USER_ROUTING_CHANNELS: "channels",
		bridgev2.Method_USER_ROUTING_REGISTER: "register", bridgev2.Method_USER_ROUTING_OPTIONS: "options", bridgev2.Method_USER_ROUTING_ADMISSIONS: "admissions",
		bridgev2.Method_USER_ROUTING_RESTORE: "restore", bridgev2.Method_USER_ROUTING_EVENTS: "events",
	}
	operation, ok := operations[method]
	if !ok || session.UserID == "" {
		return call, false
	}
	verb := "GET"
	if operation == "register" || operation == "admissions" || operation == "restore" {
		verb = "POST"
	}
	if verb == "GET" && len(input.Payload) > 0 && string(input.Payload) != "null" {
		return call, false
	}
	if verb == "POST" && !json.Valid(input.Payload) {
		return call, false
	}
	if operation == "options" || operation == "register" || operation == "admissions" {
		if len(input.SessionID) < 1 || len(input.SessionID) > 128 || !utf8.ValidString(input.SessionID) || strings.ContainsAny(input.SessionID, "/\\?#\x00\r\n") {
			return call, false
		}
	}
	for key := range input.Query {
		if operation != "events" || key != "cursor" && key != "limit" {
			return call, false
		}
	}
	call = answerclient.UserRoutingCall{ExternalUserID: session.UserID, Operation: operation, Method: verb, SessionID: input.SessionID, SourceID: "managed-relay", Query: input.Query, Payload: input.Payload, IdempotencyKey: request.GetIdempotencyKey()}
	return call, true
}

func (s *Server) executeUserRouting(ctx context.Context, session store.Session, method bridgev2.Method, request *bridgev2.ModelRequest) (int, []byte, error) {
	call, ok := routingBridgeCall(session, method, request)
	if !ok {
		return 0, nil, errBusinessPayloadInvalid
	}
	if call.Method == "GET" || call.Operation == "restore" {
		operation := call.Operation
		if operation == "options" {
			operation = "status"
		}
		return s.relay.RoutingQuery(ctx, session.RelayAPIBaseURL, session.RelayAPIKey, relayclient.RoutingQuery{
			Operation: operation, SessionID: call.SessionID, Query: call.Query, Payload: call.Payload,
		})
	}
	return s.answer.UserRouting(ctx, call)
}
