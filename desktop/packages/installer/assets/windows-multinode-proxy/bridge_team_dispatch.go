package main

import (
	"context"
	"errors"
	"net/http"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
)

const bridgeTeamDispatchCapability = "team-dispatch/v1"
const bridgeTeamDispatchPayloadLimit = 1024

// The independent fourteen-field dispatch schema never extends method 82.
// Exact int64 selectors stay in protobuf; only New API authorizes business work.
func decodeBridgeTeamDispatch(payload []byte) (string, error) {
	invalid := errors.New("team_dispatch_invalid")
	if len(payload) > bridgeTeamDispatchPayloadLimit {
		return "", invalid
	}
	var version, runVersion, workerEpoch, taskRevision, afterEventID, limit, observedEventID uint64
	var action, run, dispatch, task, session, workspace, ack string
	seen := map[protowire.Number]bool{}
	valid := true
	err := consumeProtoFields(payload, func(number protowire.Number, kind protowire.Type, value []byte, integer uint64) {
		expected := protowire.BytesType
		if number == 1 || number >= 8 && number <= 12 || number == 14 {
			expected = protowire.VarintType
		}
		if number < 1 || number > 14 || kind != expected || seen[number] {
			valid = false
			return
		}
		seen[number] = true
		switch number {
		case 1:
			version = integer
		case 2:
			action = string(value)
		case 3:
			run = string(value)
		case 4:
			dispatch = string(value)
		case 5:
			task = string(value)
		case 6:
			session = string(value)
		case 7:
			workspace = string(value)
		case 8:
			runVersion = integer
		case 9:
			workerEpoch = integer
		case 10:
			taskRevision = integer
		case 11:
			afterEventID = integer
		case 12:
			limit = integer
		case 13:
			ack = string(value)
		case 14:
			observedEventID = integer
		}
	})
	if err != nil || !valid || version != 1 || !bridgeTeamID.MatchString(run) || !bridgeTeamVisualIdempotencyKey.MatchString(session) || !bridgeTeamVisualIdempotencyKey.MatchString(workspace) {
		return "", invalid
	}
	for _, value := range []uint64{runVersion, workerEpoch, taskRevision, afterEventID, observedEventID} {
		if value > 1<<63-1 {
			return "", invalid
		}
	}
	switch action {
	case "watch":
		valid = dispatch == "" && task == "" && ack == "" && taskRevision == 0 && observedEventID == 0 && limit <= 100
	case "status", "ack":
		valid = bridgeTeamID.MatchString(dispatch) && bridgeTeamID.MatchString(task) && taskRevision > 0 && afterEventID == 0 && limit == 0
		if action == "status" {
			valid = valid && ack == "" && observedEventID == 0
		} else {
			valid = valid && bridgeTeamVisualIdempotencyKey.MatchString(ack) && observedEventID > 0
		}
	default:
		valid = false
	}
	if !valid {
		return "", invalid
	}
	return action, nil
}

func (c *bridgeBusinessClient) serveTeamDispatch(parent context.Context, writer http.ResponseWriter, payload []byte) error {
	if !c.config.TeamContextEnabled || !c.config.TeamDispatchEnabled {
		return errors.New("team_dispatch_disabled")
	}
	if _, err := decodeBridgeTeamDispatch(payload); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	connection, err := c.ensureConnection(ctx)
	if err != nil {
		return err
	}
	if !connection.teamContextNegotiated || !connection.teamDispatchNegotiated {
		return errors.New("team_dispatch_protocol_not_negotiated")
	}
	// Dispatch observers share ordinary control capacity. The run_cancel slot
	// and all physical model slots remain available independently.
	select {
	case connection.teamControlSlots <- struct{}{}:
		defer func() { <-connection.teamControlSlots }()
	default:
		return errors.New("team_control_busy")
	}
	id, err := bridgeUUID()
	if err != nil {
		return err
	}
	pending := connection.register(id)
	defer connection.unregister(id)
	if err = connection.sendContext(ctx, id, bridgeMethodTeamDispatch, payload, false); err != nil {
		return err
	}
	err = serveBridgeTeamJSONResponse(ctx, writer, pending.channel, bridgeMethodTeamDispatch, bridgeTeamControlBodyLimit)
	if ctx.Err() != nil {
		cancelID, _ := bridgeUUID()
		cancelCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = connection.sendContext(cancelCtx, cancelID, bridgeMethodTeamDispatchCancel, appendProtoString(nil, 1, id), false)
	}
	return err
}
