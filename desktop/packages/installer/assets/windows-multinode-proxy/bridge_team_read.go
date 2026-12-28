package main

import (
	"context"
	"errors"
	"google.golang.org/protobuf/encoding/protowire"
	"net/http"
	"time"
)

func validateBridgeTeamRead(payload []byte) error {
	var version, id uint64
	var resource string
	valid := len(payload) <= 1024
	seen := map[protowire.Number]bool{}
	err := consumeProtoFields(payload, func(number protowire.Number, kind protowire.Type, value []byte, integer uint64) {
		expected := protowire.VarintType
		if number == 2 {
			expected = protowire.BytesType
		}
		if number < 1 || number > 3 || kind != expected || seen[number] {
			valid = false
			return
		}
		seen[number] = true
		switch number {
		case 1:
			version = integer
		case 2:
			resource = string(value)
		case 3:
			id = integer
		}
	})
	switch resource {
	case "capabilities", "instances":
		valid = valid && id == 0
	case "instance":
		valid = valid && id > 0 && id <= 1<<63-1
	default:
		valid = false
	}
	if err != nil || !valid || version != 1 {
		return errors.New("team_read_invalid")
	}
	return nil
}

func (c *bridgeBusinessClient) serveTeamRead(parent context.Context, writer http.ResponseWriter, payload []byte) error {
	if !c.config.TeamContextEnabled {
		return errors.New("team_context_disabled")
	}
	if err := validateBridgeTeamRead(payload); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 15*time.Second)
	defer cancel()
	connection, err := c.ensureConnection(ctx)
	if err != nil {
		return err
	}
	if !connection.teamReadNegotiated {
		return errors.New("team_read_protocol_not_negotiated")
	}
	select {
	case connection.teamReadSlots <- struct{}{}:
		defer func() { <-connection.teamReadSlots }()
	default:
		return errors.New("team_read_busy")
	}
	id, err := bridgeUUID()
	if err != nil {
		return err
	}
	pending := connection.register(id)
	defer connection.unregister(id)
	if err = connection.sendContext(ctx, id, bridgeMethodTeamRead, payload, false); err != nil {
		return err
	}
	err = serveBridgeTeamControlResponse(ctx, writer, pending.channel, true)
	if ctx.Err() != nil {
		cancelID, _ := bridgeUUID()
		cancelCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		_ = connection.sendContext(cancelCtx, cancelID, bridgeMethodTeamReadCancel, appendProtoString(nil, 1, id), false)
	}
	return err
}
