package main

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/chacha20poly1305"
	"google.golang.org/protobuf/encoding/protowire"
)

const (
	bridgeProtocolVersion = 2

	bridgeMethodHello                      = 1
	bridgeMethodHeartbeat                  = 2
	bridgeMethodAck                        = 3
	bridgeMethodTicket                     = 4
	bridgeMethodContextAppend              = 11
	bridgeMethodContextCommit              = 12
	bridgeMethodContextClose               = 13
	bridgeMethodModelList                  = 20
	bridgeMethodResponses                  = 21
	bridgeMethodChatCompletions            = 22
	bridgeMethodCancel                     = 23
	bridgeMethodResponsesCompact           = 24
	bridgeMethodContextSummaryStatus       = 25
	bridgeMethodContextSummaryCapabilities = 26
	bridgeMethodCheckpointImport           = 27
	bridgeMethodCheckpointImportReceipt    = 28
	bridgeMethodImageGenerations           = 30
	bridgeMethodImageQueueGet              = 31
	bridgeMethodImageDeliveryProfile       = 32
	bridgeMethodNoticeSubscribe            = 40
	bridgeMethodDeviceRewardClaim          = 50
	bridgeMethodTerminalRoute              = 60
	bridgeMethodRoutingCapabilities        = 70
	bridgeMethodRoutingLevel               = 71
	bridgeMethodRoutingChannels            = 72
	bridgeMethodRoutingRegister            = 73
	bridgeMethodRoutingOptions             = 74
	bridgeMethodRoutingAdmissions          = 75
	bridgeMethodRoutingRestore             = 76
	bridgeMethodRoutingEvents              = 77
	bridgeMethodTeamControl                = 82
	bridgeMethodTeamControlCancel          = 83
	bridgeMethodTeamDispatch               = 84
	bridgeMethodTeamDispatchCancel         = 85
	bridgeMethodTeamRead                   = 80
	bridgeMethodTeamReadCancel             = 81

	bridgeTerminalRouteWireVersion = 1
	bridgeTerminalRouteCapability  = "terminal-opaque-tunnel/v1"
	bridgeImageDeliveryCapability  = "image-delivery-v1"
)

type bridgeSessionMaterial struct {
	ID                        string
	ExpiresAtMS               int64
	HTTPRequest               []byte
	HTTPResponse              []byte
	WSC2S                     []byte
	WSS2C                     []byte
	Sign                      []byte
	TerminalControlAuthorized bool
	TerminalControlStatus     string
}

func (s *bridgeSessionMaterial) clear() {
	if s == nil {
		return
	}
	clearBytes(s.HTTPRequest)
	clearBytes(s.HTTPResponse)
	clearBytes(s.WSC2S)
	clearBytes(s.WSS2C)
	clearBytes(s.Sign)
	s.HTTPRequest = nil
	s.HTTPResponse = nil
	s.WSC2S = nil
	s.WSS2C = nil
	s.Sign = nil
	s.TerminalControlAuthorized = false
	s.ID = ""
	s.ExpiresAtMS = 0
}

type bridgeEncryptedFrame struct {
	ProtocolVersion uint64
	SessionID       string
	ConnectionID    string
	RequestID       string
	Method          uint64
	Sequence        uint64
	AckSequence     uint64
	TimestampMS     int64
	Nonce           []byte
	Ciphertext      []byte
	Signature       []byte
	Final           bool
}

func appendProtoVarint(dst []byte, number protowire.Number, value uint64) []byte {
	dst = protowire.AppendTag(dst, number, protowire.VarintType)
	return protowire.AppendVarint(dst, value)
}

func appendProtoString(dst []byte, number protowire.Number, value string) []byte {
	if value == "" {
		return dst
	}
	dst = protowire.AppendTag(dst, number, protowire.BytesType)
	return protowire.AppendString(dst, value)
}

func appendProtoBytes(dst []byte, number protowire.Number, value []byte) []byte {
	if len(value) == 0 {
		return dst
	}
	dst = protowire.AppendTag(dst, number, protowire.BytesType)
	return protowire.AppendBytes(dst, value)
}

func encodeBridgeFrame(frame bridgeEncryptedFrame) []byte {
	var encoded []byte
	encoded = appendProtoVarint(encoded, 1, frame.ProtocolVersion)
	encoded = appendProtoString(encoded, 2, frame.SessionID)
	encoded = appendProtoString(encoded, 3, frame.ConnectionID)
	encoded = appendProtoString(encoded, 4, frame.RequestID)
	encoded = appendProtoVarint(encoded, 5, frame.Method)
	encoded = appendProtoVarint(encoded, 6, frame.Sequence)
	if frame.AckSequence > 0 {
		encoded = appendProtoVarint(encoded, 7, frame.AckSequence)
	}
	encoded = appendProtoVarint(encoded, 8, uint64(frame.TimestampMS))
	encoded = appendProtoBytes(encoded, 9, frame.Nonce)
	encoded = appendProtoBytes(encoded, 10, frame.Ciphertext)
	encoded = appendProtoBytes(encoded, 11, frame.Signature)
	if frame.Final {
		encoded = appendProtoVarint(encoded, 12, 1)
	}
	return encoded
}

// These helpers measure protobuf wire bytes, not source characters or WebSocket
// framing bytes. The gateway applies max_frame_bytes to the encoded protobuf
// message; ChaCha20-Poly1305 adds a fixed authentication tag to its plaintext.
func bridgeProtoVarintSize(number protowire.Number, value uint64) uint64 {
	return uint64(protowire.SizeTag(number) + protowire.SizeVarint(value))
}

func bridgeProtoBytesSize(number protowire.Number, size uint64) uint64 {
	if size == 0 {
		return 0
	}
	return uint64(protowire.SizeTag(number)+protowire.SizeVarint(size)) + size
}

func bridgeFrameEncodedSize(sessionID, connectionID, requestID string, method, sequence, ack, timestamp, plaintextBytes uint64) uint64 {
	size := bridgeProtoVarintSize(1, bridgeProtocolVersion) +
		bridgeProtoBytesSize(2, uint64(len(sessionID))) +
		bridgeProtoBytesSize(3, uint64(len(connectionID))) +
		bridgeProtoBytesSize(4, uint64(len(requestID))) +
		bridgeProtoVarintSize(5, method) + bridgeProtoVarintSize(6, sequence) +
		bridgeProtoVarintSize(8, timestamp) +
		bridgeProtoBytesSize(9, chacha20poly1305.NonceSize) +
		bridgeProtoBytesSize(10, plaintextBytes+chacha20poly1305.Overhead) +
		bridgeProtoBytesSize(11, sha256.Size) + bridgeProtoVarintSize(12, 1)
	if ack > 0 {
		size += bridgeProtoVarintSize(7, ack)
	}
	return size
}

func bridgeContextAppendEncodedSize(contextID string, revision, contentBytes uint64, idempotencyKey string, replace bool) uint64 {
	size := bridgeProtoBytesSize(1, uint64(len(contextID))) +
		bridgeProtoBytesSize(3, contentBytes) + bridgeProtoBytesSize(4, sha256.Size) +
		bridgeProtoBytesSize(5, uint64(len(idempotencyKey)))
	if revision > 0 {
		size += bridgeProtoVarintSize(2, revision)
	}
	if replace {
		size += bridgeProtoVarintSize(6, 1)
	}
	return size
}

func decodeBridgeFrame(encoded []byte) (bridgeEncryptedFrame, error) {
	var frame bridgeEncryptedFrame
	for len(encoded) > 0 {
		number, kind, n := protowire.ConsumeTag(encoded)
		if n < 0 {
			return frame, protowire.ParseError(n)
		}
		encoded = encoded[n:]
		switch {
		case kind == protowire.VarintType:
			value, consumed := protowire.ConsumeVarint(encoded)
			if consumed < 0 {
				return frame, protowire.ParseError(consumed)
			}
			switch number {
			case 1:
				frame.ProtocolVersion = value
			case 5:
				frame.Method = value
			case 6:
				frame.Sequence = value
			case 7:
				frame.AckSequence = value
			case 8:
				frame.TimestampMS = int64(value)
			case 12:
				frame.Final = value != 0
			}
			encoded = encoded[consumed:]
		case kind == protowire.BytesType:
			value, consumed := protowire.ConsumeBytes(encoded)
			if consumed < 0 {
				return frame, protowire.ParseError(consumed)
			}
			switch number {
			case 2:
				frame.SessionID = string(value)
			case 3:
				frame.ConnectionID = string(value)
			case 4:
				frame.RequestID = string(value)
			case 9:
				frame.Nonce = append([]byte(nil), value...)
			case 10:
				frame.Ciphertext = append([]byte(nil), value...)
			case 11:
				frame.Signature = append([]byte(nil), value...)
			}
			encoded = encoded[consumed:]
		default:
			consumed := protowire.ConsumeFieldValue(number, kind, encoded)
			if consumed < 0 {
				return frame, protowire.ParseError(consumed)
			}
			encoded = encoded[consumed:]
		}
	}
	if frame.ProtocolVersion != bridgeProtocolVersion || frame.SessionID == "" || frame.RequestID == "" || frame.Method == 0 || frame.Sequence == 0 {
		return frame, errors.New("bridge_frame_invalid")
	}
	return frame, nil
}

func bridgeAAD(sessionID, connectionID, requestID string, method, sequence uint64, direction string) []byte {
	var result []byte
	for _, field := range []string{sessionID, connectionID, requestID} {
		value := []byte(field)
		size := make([]byte, 4)
		binary.BigEndian.PutUint32(size, uint32(len(value)))
		result = append(result, size...)
		result = append(result, value...)
	}
	methodBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(methodBytes, uint32(method))
	result = append(result, methodBytes...)
	sequenceBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(sequenceBytes, sequence)
	result = append(result, sequenceBytes...)
	directionBytes := []byte(direction)
	directionSize := make([]byte, 4)
	binary.BigEndian.PutUint32(directionSize, uint32(len(directionBytes)))
	result = append(result, directionSize...)
	result = append(result, directionBytes...)
	return result
}

func sealBridgeFrame(session *bridgeSessionMaterial, connectionID, requestID string, method, sequence, ack uint64, plain []byte, direction string, key []byte) (bridgeEncryptedFrame, error) {
	if session == nil || len(key) != chacha20poly1305.KeySize || len(session.Sign) != sha256.Size {
		return bridgeEncryptedFrame{}, errors.New("bridge_session_material_invalid")
	}
	nonce := make([]byte, chacha20poly1305.NonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return bridgeEncryptedFrame{}, errors.New("bridge_nonce_failed")
	}
	aad := bridgeAAD(session.ID, connectionID, requestID, method, sequence, direction)
	cipher, err := chacha20poly1305.New(key)
	if err != nil {
		return bridgeEncryptedFrame{}, errors.New("bridge_cipher_unavailable")
	}
	ciphertext := cipher.Seal(nil, nonce, plain, aad)
	mac := hmac.New(sha256.New, session.Sign)
	mac.Write(aad)
	mac.Write(nonce)
	mac.Write(ciphertext)
	return bridgeEncryptedFrame{
		ProtocolVersion: bridgeProtocolVersion,
		SessionID:       session.ID,
		ConnectionID:    connectionID,
		RequestID:       requestID,
		Method:          method,
		Sequence:        sequence,
		AckSequence:     ack,
		TimestampMS:     time.Now().UnixMilli(),
		Nonce:           nonce,
		Ciphertext:      ciphertext,
		Signature:       mac.Sum(nil),
		Final:           true,
	}, nil
}

func openBridgeFrame(session *bridgeSessionMaterial, frame bridgeEncryptedFrame, direction string, key []byte) ([]byte, error) {
	if session == nil || frame.SessionID != session.ID || len(key) != chacha20poly1305.KeySize {
		return nil, errors.New("bridge_session_mismatch")
	}
	aad := bridgeAAD(session.ID, frame.ConnectionID, frame.RequestID, frame.Method, frame.Sequence, direction)
	mac := hmac.New(sha256.New, session.Sign)
	mac.Write(aad)
	mac.Write(frame.Nonce)
	mac.Write(frame.Ciphertext)
	if !hmac.Equal(mac.Sum(nil), frame.Signature) {
		return nil, errors.New("bridge_signature_mismatch")
	}
	cipher, err := chacha20poly1305.New(key)
	if err != nil {
		return nil, errors.New("bridge_cipher_unavailable")
	}
	plain, err := cipher.Open(nil, frame.Nonce, frame.Ciphertext, aad)
	if err != nil {
		return nil, errors.New("bridge_decrypt_failed")
	}
	return plain, nil
}

func bridgeUUID() (string, error) {
	value := make([]byte, 16)
	if _, err := rand.Read(value); err != nil {
		return "", err
	}
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		value[0:4], value[4:6], value[6:8], value[8:10], value[10:16]), nil
}

func encodeClientHello(
	clientVersion,
	platform,
	deviceID string,
	terminalControlAuthorized bool,
	teamContextEnabled ...bool,
) []byte {
	var encoded []byte
	encoded = appendProtoString(encoded, 1, clientVersion)
	encoded = appendProtoString(encoded, 2, platform)
	encoded = appendProtoString(encoded, 3, deviceID)
	encoded = appendProtoString(encoded, 4, bridgeImageDeliveryCapability)
	encoded = appendProtoString(encoded, 4, bridgeCheckpointImportTransportCapability)
	encoded = appendProtoString(encoded, 4, bridgeModelIdentityTransport)
	encoded = appendProtoString(encoded, 4, bridgeClientHistoryCapability)
	encoded = appendProtoString(encoded, 4, bridgeTeamProjectMetadataCapability)
	if len(teamContextEnabled) > 2 && teamContextEnabled[2] {
		encoded = appendProtoString(encoded, 4, bridgeTeamResultRecoveryCapability)
	}
	if len(teamContextEnabled) > 0 && teamContextEnabled[0] {
		encoded = appendProtoString(encoded, 4, bridgeTeamContextCapability)
		encoded = appendProtoString(encoded, 4, "team-read/v1")
		encoded = appendProtoString(encoded, 4, bridgeTeamHandoffACKRecoveryCapability)
		encoded = appendProtoString(encoded, 4, bridgeTeamHandoffACKValidationCapability)
		encoded = appendProtoString(encoded, 4, bridgeTeamTaskBudgetRecoveryCapability)
		if len(teamContextEnabled) > 1 && teamContextEnabled[1] {
			encoded = appendProtoString(encoded, 4, bridgeTeamDispatchCapability)
		}
	}
	if terminalControlAuthorized {
		encoded = appendProtoString(encoded, 4, bridgeTerminalRouteCapability)
		encoded = appendProtoVarint(encoded, 5, bridgeTerminalRouteWireVersion)
	}
	return encoded
}

type bridgeServerHello struct {
	ConnectionID             string
	HeartbeatSeconds         uint64
	MaxConcurrentStreams     uint64
	MaxFrameBytes            uint64
	MaxContextBytes          uint64
	TerminalRouteWireVersion uint64
	Capabilities             []string
}

func decodeServerHello(encoded []byte) (bridgeServerHello, error) {
	var hello bridgeServerHello
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, varintValue uint64) {
		switch number {
		case 1:
			hello.ConnectionID = string(bytesValue)
		case 3:
			hello.HeartbeatSeconds = varintValue
		case 4:
			hello.MaxConcurrentStreams = varintValue
		case 5:
			hello.MaxFrameBytes = varintValue
		case 6:
			hello.MaxContextBytes = varintValue
		case 7:
			hello.Capabilities = append(hello.Capabilities, string(bytesValue))
		case 8:
			hello.TerminalRouteWireVersion = varintValue
		}
	})
	if err != nil || hello.ConnectionID == "" {
		return hello, errors.New("bridge_server_hello_invalid")
	}
	return hello, nil
}

func encodeTerminalControlOpaquePayload(opaque []byte) []byte {
	return appendProtoBytes(nil, 1, opaque)
}

func decodeTerminalControlOpaquePayload(encoded []byte) ([]byte, error) {
	var opaque []byte
	seen := false
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, _ uint64) {
		if number == 1 && kind == protowire.BytesType && !seen {
			opaque = append([]byte(nil), bytesValue...)
			seen = true
		}
	})
	if err != nil || !seen || len(opaque) == 0 || len(opaque) > bridgeDefaultMaxFrameBytes {
		clearBytes(opaque)
		return nil, errors.New("bridge_terminal_route_payload_invalid")
	}
	return opaque, nil
}

func decodeBridgeTicket(encoded []byte) (string, int64, string, error) {
	var ticket, path string
	var expires uint64
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, varintValue uint64) {
		switch number {
		case 1:
			ticket = string(bytesValue)
		case 2:
			expires = varintValue
		case 3:
			path = string(bytesValue)
		}
	})
	if err != nil || ticket == "" {
		return "", 0, "", errors.New("bridge_ticket_invalid")
	}
	return ticket, int64(expires), path, nil
}

func encodeModelRequest(conversationID string, revision uint64, body []byte, idempotencyKey string, resumeFrom uint64, imageDeliveryAccept []string) []byte {
	var encoded []byte
	encoded = appendProtoString(encoded, 1, conversationID)
	if revision > 0 {
		encoded = appendProtoVarint(encoded, 2, revision)
	}
	encoded = appendProtoBytes(encoded, 4, body)
	encoded = appendProtoString(encoded, 5, idempotencyKey)
	if resumeFrom > 0 {
		encoded = appendProtoVarint(encoded, 6, resumeFrom)
	}
	for _, capability := range imageDeliveryAccept {
		encoded = appendProtoString(encoded, 7, capability)
	}
	return encoded
}

func encodeContextAppend(conversationID string, revision uint64, content []byte, idempotencyKey string, replace bool) []byte {
	var encoded []byte
	encoded = appendProtoString(encoded, 1, conversationID)
	if revision > 0 {
		encoded = appendProtoVarint(encoded, 2, revision)
	}
	encoded = appendProtoBytes(encoded, 3, content)
	hash := sha256.Sum256(content)
	encoded = appendProtoBytes(encoded, 4, hash[:])
	encoded = appendProtoString(encoded, 5, idempotencyKey)
	if replace {
		encoded = appendProtoVarint(encoded, 6, 1)
	}
	return encoded
}

func encodeContextClose(conversationID string) []byte {
	return appendProtoString(nil, 1, conversationID)
}

func encodeCancelRequest(requestID string) []byte {
	return appendProtoString(nil, 1, requestID)
}

type bridgeContextState struct {
	ConversationID string
	Revision       uint64
	ContentSHA256  []byte
}

func decodeContextState(encoded []byte) (bridgeContextState, error) {
	var state bridgeContextState
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, varintValue uint64) {
		if number == 1 {
			state.ConversationID = string(bytesValue)
		} else if number == 2 {
			state.Revision = varintValue
		} else if number == 3 {
			state.ContentSHA256 = append([]byte(nil), bytesValue...)
		}
	})
	return state, err
}

type bridgeStreamEvent struct {
	ClientHistory          *bridgeClientHistoryReceipt
	ClientHistoryInvalid   bool
	ContextSummaryProtocol string
	ContextSummaryJob      string
	ContextSummaryState    string
	EventType              string
	EventIndex             uint64
	Data                   []byte
	UpstreamStatus         int
	ErrorCode              string
	ImageDelivery          *bridgeImageDeliverySelection
	TeamModelStepID        string
}

type bridgeImageDeliverySelection struct {
	FinalMode      string
	PartialMode    string
	Protocol       string
	DomainRevision uint64
}

func decodeImageDeliverySelection(encoded []byte) (*bridgeImageDeliverySelection, error) {
	selection := &bridgeImageDeliverySelection{}
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, varintValue uint64) {
		switch number {
		case 1:
			selection.FinalMode = string(bytesValue)
		case 2:
			selection.PartialMode = string(bytesValue)
		case 3:
			selection.Protocol = string(bytesValue)
		case 4:
			selection.DomainRevision = varintValue
		}
	})
	if err != nil || !validBridgeImageDeliverySelection(selection) {
		return nil, errors.New("image_delivery_protocol_mismatch")
	}
	return selection, nil
}

func validBridgeImageDeliverySelection(selection *bridgeImageDeliverySelection) bool {
	if selection == nil || (selection.PartialMode != "inline_b64" && selection.PartialMode != "none") {
		return false
	}
	if selection.FinalMode == "cdn_asset" {
		return selection.Protocol == "asset-id-v1" && selection.DomainRevision > 0
	}
	return (selection.FinalMode == "inline_b64" || selection.FinalMode == "direct_url") &&
		selection.Protocol == "openai-images-v1" && selection.DomainRevision == 0
}

func sameBridgeImageDeliverySelection(left, right *bridgeImageDeliverySelection) bool {
	return left != nil && right != nil &&
		left.FinalMode == right.FinalMode &&
		left.PartialMode == right.PartialMode &&
		left.Protocol == right.Protocol &&
		left.DomainRevision == right.DomainRevision
}

func decodeStreamEvent(encoded []byte) (bridgeStreamEvent, error) {
	var event bridgeStreamEvent
	var imageDeliveryErr error
	err := consumeProtoFields(encoded, func(number protowire.Number, kind protowire.Type, bytesValue []byte, varintValue uint64) {
		switch number {
		case 3:
			event.EventIndex = varintValue
		case 4:
			event.EventType = string(bytesValue)
		case 5:
			event.Data = append([]byte(nil), bytesValue...)
		case 6:
			event.UpstreamStatus = int(int32(varintValue))
		case 7:
			event.ErrorCode = string(bytesValue)
		case 8:
			selection, selectionErr := decodeImageDeliverySelection(bytesValue)
			if selectionErr != nil {
				imageDeliveryErr = selectionErr
				return
			}
			event.ImageDelivery = selection
		case 9:
			if kind != protowire.BytesType || event.TeamModelStepID != "" || !bridgeTeamID.MatchString(string(bytesValue)) {
				imageDeliveryErr = errors.New("team_model_step_invalid")
				return
			}
			event.TeamModelStepID = string(bytesValue)
		case 10:
			event.ContextSummaryProtocol = string(bytesValue)
		case 11:
			event.ContextSummaryJob = string(bytesValue)
		case 12:
			event.ContextSummaryState = string(bytesValue)
		case 13:
			if kind != protowire.BytesType || event.ClientHistory != nil || event.ClientHistoryInvalid {
				event.ClientHistoryInvalid = true
				return
			}
			var receiptErr error
			event.ClientHistory, receiptErr = decodeBridgeClientHistoryReceipt(bytesValue)
			event.ClientHistoryInvalid = receiptErr != nil
		}
	})
	if err == nil && imageDeliveryErr != nil {
		err = imageDeliveryErr
	}
	if event.UpstreamStatus == 0 {
		event.UpstreamStatus = 200
	}
	return event, err
}

func consumeProtoFields(encoded []byte, consume func(protowire.Number, protowire.Type, []byte, uint64)) error {
	for len(encoded) > 0 {
		number, kind, n := protowire.ConsumeTag(encoded)
		if n < 0 {
			return protowire.ParseError(n)
		}
		encoded = encoded[n:]
		switch kind {
		case protowire.VarintType:
			value, consumed := protowire.ConsumeVarint(encoded)
			if consumed < 0 {
				return protowire.ParseError(consumed)
			}
			consume(number, kind, nil, value)
			encoded = encoded[consumed:]
		case protowire.BytesType:
			value, consumed := protowire.ConsumeBytes(encoded)
			if consumed < 0 {
				return protowire.ParseError(consumed)
			}
			consume(number, kind, value, 0)
			encoded = encoded[consumed:]
		default:
			consumed := protowire.ConsumeFieldValue(number, kind, encoded)
			if consumed < 0 {
				return protowire.ParseError(consumed)
			}
			encoded = encoded[consumed:]
		}
	}
	return nil
}

func bytesEqual(a, b []byte) bool {
	return bytes.Equal(a, b)
}
