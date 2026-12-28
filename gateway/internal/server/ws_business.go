package server

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"answergata/internal/relayclient"
	"answergata/internal/store"
	bridgev2 "answergata/proto/bridge/v2"
	"google.golang.org/protobuf/proto"
)

var imageQueueIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[1-8][0-9a-fA-F]{3}-[89abAB][0-9a-fA-F]{3}-[0-9a-fA-F]{12}$`)
var errBusinessPayloadInvalid = errors.New("business payload invalid")

type imageQueueRequest struct {
	QueueID string `json:"queue_id"`
}

type deviceRewardRequest struct {
	DeviceCode            string          `json:"device_code"`
	DeviceToken           string          `json:"device_token"`
	DeviceAttestation     json.RawMessage `json:"device_attestation"`
	GenerationID          string          `json:"generation_id"`
	SessionGeneration     uint64          `json:"session_generation"`
	AttestationGeneration uint64          `json:"attestation_generation"`
}

func (c *wsClient) handleBusinessJSON(frame *bridgev2.EncryptedFrame, payload []byte) {
	request := &bridgev2.ModelRequest{}
	if proto.Unmarshal(payload, request) != nil || len(request.GetRequestBody()) > c.server.cfg.MaxFrameBytes {
		_ = c.sendBusinessError(frame, "BRIDGE_PAYLOAD_INVALID")
		return
	}
	if frame.GetMethod() == bridgev2.Method_IMAGE_DELIVERY_PROFILE && !c.imageDeliveryNegotiated {
		_ = c.sendBusinessError(frame, "BRIDGE_PAYLOAD_INVALID")
		return
	}
	imageDeliveryAccept, ok := c.validImageDeliveryAccept(frame.GetMethod(), request.GetImageDeliveryAccept())
	if !ok {
		_ = c.sendBusinessError(frame, "BRIDGE_PAYLOAD_INVALID")
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), businessTimeout(frame.GetMethod()))
	defer cancel()
	ctx = relayclient.WithRequestID(ctx, frame.GetRequestId())
	ctx = relayclient.WithAnswerSessionID(ctx, c.session.ID)
	ctx = relayclient.WithRegisteredEmail(ctx, c.session.UserEmail)
	status, body, responseHeaders, err := c.server.executeBusiness(ctx, c.session, frame.GetMethod(), request, imageDeliveryAccept)
	if err != nil {
		if errors.Is(err, errBusinessPayloadInvalid) {
			_ = c.sendBusinessError(frame, "BRIDGE_PAYLOAD_INVALID")
			return
		}
		c.server.log.Warn("business upstream failed", "request_id", frame.GetRequestId(), "method", frame.GetMethod().String(), "error", err)
		_ = c.sendBusinessError(frame, "BRIDGE_UPSTREAM_UNAVAILABLE")
		return
	}
	selection := imageDeliverySelectionFromHeaders(responseHeaders)
	if len(imageDeliveryAccept) > 0 && status >= http.StatusOK && status < http.StatusMultipleChoices && selection == nil {
		_ = c.sendBusinessError(frame, "BRIDGE_IMAGE_DELIVERY_PROTOCOL_MISMATCH")
		return
	}
	_ = c.sendChunkedJSONResponse(frame, status, body, selection)
}

func (c *wsClient) sendChunkedJSONResponse(frame *bridgev2.EncryptedFrame, status int, body []byte, selection *bridgev2.ImageDeliverySelection) error {
	events := chunkedJSONResponseEvents(status, body, selection, c.server.cfg.MaxFrameBytes)
	for index, event := range events {
		if err := c.send(frame.GetRequestId(), frame.GetMethod(), event, index == len(events)-1); err != nil {
			return err
		}
	}
	return nil
}

func chunkedJSONResponseEvents(status int, body []byte, selection *bridgev2.ImageDeliverySelection, maxFrameBytes int) []*bridgev2.StreamEvent {
	chunks := splitStreamEventData(body, maxFrameBytes)
	if len(chunks) == 0 {
		chunks = [][]byte{nil}
	}
	events := make([]*bridgev2.StreamEvent, 0, len(chunks))
	for index, chunk := range chunks {
		var eventSelection *bridgev2.ImageDeliverySelection
		if index == 0 {
			eventSelection = selection
		}
		events = append(events, &bridgev2.StreamEvent{
			EventType:      "json",
			Data:           append([]byte(nil), chunk...),
			UpstreamStatus: int32(status),
			ImageDelivery:  eventSelection,
		})
	}
	return events
}

func (s *Server) executeBusiness(ctx context.Context, session store.Session, method bridgev2.Method, request *bridgev2.ModelRequest, imageDeliveryAccept []string) (int, []byte, http.Header, error) {
	switch method {
	case bridgev2.Method_USER_ROUTING_CAPABILITIES, bridgev2.Method_USER_ROUTING_LEVEL, bridgev2.Method_USER_ROUTING_CHANNELS, bridgev2.Method_USER_ROUTING_REGISTER, bridgev2.Method_USER_ROUTING_OPTIONS, bridgev2.Method_USER_ROUTING_ADMISSIONS, bridgev2.Method_USER_ROUTING_RESTORE, bridgev2.Method_USER_ROUTING_EVENTS:
		status, body, err := s.executeUserRouting(ctx, session, method, request)
		return status, body, nil, err
	case bridgev2.Method_IMAGE_GENERATIONS:
		if !json.Valid(request.GetRequestBody()) || !imageQueueIDPattern.MatchString(request.GetIdempotencyKey()) {
			return 0, nil, nil, errBusinessPayloadInvalid
		}
		return s.relay.ImageGenerations(ctx, session.RelayAPIBaseURL, session.RelayAPIKey, request.GetIdempotencyKey(), request.GetRequestBody(), imageDeliveryAccept)
	case bridgev2.Method_IMAGE_QUEUE_GET:
		var input imageQueueRequest
		if !decodeStrictJSON(request.GetRequestBody(), &input) || !imageQueueIDPattern.MatchString(input.QueueID) {
			return 0, nil, nil, errBusinessPayloadInvalid
		}
		status, body, err := s.relay.ImageQueue(ctx, session.RelayAPIBaseURL, session.RelayAPIKey, input.QueueID)
		return status, body, nil, err
	case bridgev2.Method_IMAGE_DELIVERY_PROFILE:
		if !emptyJSONObject(request.GetRequestBody()) {
			return 0, nil, nil, errBusinessPayloadInvalid
		}
		status, body, err := s.relay.ImageDeliveryProfile(ctx, session.RelayAPIBaseURL, session.RelayAPIKey)
		return status, body, nil, err
	case bridgev2.Method_NOTICE_SUBSCRIBE:
		if len(request.GetRequestBody()) > 0 && strings.TrimSpace(string(request.GetRequestBody())) != "{}" {
			return 0, nil, nil, errBusinessPayloadInvalid
		}
		status, body, err := s.relay.Notice(ctx, session.RelayAPIBaseURL)
		return status, body, nil, err
	case bridgev2.Method_DEVICE_REWARD_CLAIM:
		var input deviceRewardRequest
		if !decodeStrictJSON(request.GetRequestBody(), &input) || !validDeviceRewardRequest(input) {
			return 0, nil, nil, errBusinessPayloadInvalid
		}
		status, body, ticket, err := s.answer.DeviceRewardTicket(ctx, input.DeviceToken, input.DeviceCode, session.RelayAPIKey, input.DeviceAttestation, session.ClientIP)
		if err != nil || status < http.StatusOK || status >= http.StatusMultipleChoices {
			s.log.Info("device reward claim completed", "generation_id", input.GenerationID, "session_generation", input.SessionGeneration, "attestation_generation", input.AttestationGeneration, "stage", "ticket", "status", status)
			return status, body, nil, err
		}
		status, body, err = s.relay.ClaimDeviceReward(ctx, session.RelayAPIBaseURL, session.RelayAPIKey, ticket.RewardTicket, ticket.DeviceCluster)
		s.log.Info("device reward claim completed", "generation_id", input.GenerationID, "session_generation", input.SessionGeneration, "attestation_generation", input.AttestationGeneration, "stage", "claim", "status", status)
		return status, body, nil, err
	default:
		return 0, nil, nil, errors.New("method not allowed")
	}
}

func emptyJSONObject(body []byte) bool {
	trimmed := strings.TrimSpace(string(body))
	return trimmed == "" || trimmed == "{}"
}

func (c *wsClient) validImageDeliveryAccept(method bridgev2.Method, requested []string) ([]string, bool) {
	if len(requested) == 0 {
		return nil, true
	}
	if !c.imageDeliveryNegotiated || method != bridgev2.Method_IMAGE_GENERATIONS || len(requested) > 3 {
		return nil, false
	}
	allowed := map[string]bool{"inline_b64": true, "direct_url": true, "cdn_asset_v1": true}
	seen := make(map[string]bool, len(requested))
	result := make([]string, 0, len(requested))
	for _, capability := range requested {
		capability = strings.TrimSpace(capability)
		if !allowed[capability] || seen[capability] {
			return nil, false
		}
		seen[capability] = true
		result = append(result, capability)
	}
	return result, true
}

func imageDeliverySelectionFromHeaders(headers http.Header) *bridgev2.ImageDeliverySelection {
	if len(headers) == 0 {
		return nil
	}
	finalMode := strings.TrimSpace(headers.Get("X-AIO-Image-Delivery-Selected"))
	partialMode := strings.TrimSpace(headers.Get("X-AIO-Image-Partial-Delivery-Selected"))
	protocol := strings.TrimSpace(headers.Get("X-AIO-Image-Delivery-Protocol"))
	if finalMode != "inline_b64" && finalMode != "direct_url" && finalMode != "cdn_asset" {
		return nil
	}
	if partialMode != "none" && partialMode != "inline_b64" {
		return nil
	}
	if protocol != "openai-images-v1" && protocol != "asset-id-v1" {
		return nil
	}
	selection := &bridgev2.ImageDeliverySelection{FinalMode: finalMode, PartialMode: partialMode, Protocol: protocol}
	if finalMode == "cdn_asset" {
		revision, err := strconv.ParseUint(strings.TrimSpace(headers.Get("X-AIO-Image-Domain-Revision")), 10, 64)
		if err != nil || revision == 0 || protocol != "asset-id-v1" {
			return nil
		}
		selection.DomainRevision = revision
	} else if protocol != "openai-images-v1" {
		return nil
	}
	return selection
}

func (c *wsClient) sendBusinessError(frame *bridgev2.EncryptedFrame, code string) error {
	return c.send(frame.GetRequestId(), frame.GetMethod(), &bridgev2.StreamEvent{EventType: "error", ErrorCode: code}, true)
}

func businessTimeout(method bridgev2.Method) time.Duration {
	if method == bridgev2.Method_IMAGE_GENERATIONS {
		return 10 * time.Minute
	}
	return 30 * time.Second
}

func decodeStrictJSON(body []byte, target any) bool {
	if len(body) == 0 || !json.Valid(body) {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	return decoder.Decode(&struct{}{}) == io.EOF
}

func validDeviceRewardRequest(input deviceRewardRequest) bool {
	if len(input.DeviceCode) != 64 || len(input.DeviceToken) < 8 || len(input.DeviceToken) > 4096 || len(input.DeviceAttestation) == 0 || len(input.DeviceAttestation) > 128<<10 {
		return false
	}
	if _, err := hex.DecodeString(input.DeviceCode); err != nil || !json.Valid(input.DeviceAttestation) {
		return false
	}
	// Generation metadata is optional for compatibility with older desktop
	// clients. Upgraded clients must send the complete tuple so a request can
	// be correlated and fenced without exposing device credentials.
	hasGenerationMetadata := input.GenerationID != "" || input.SessionGeneration != 0 || input.AttestationGeneration != 0
	if !hasGenerationMetadata {
		return true
	}
	if len(input.GenerationID) != 64 || input.SessionGeneration == 0 || input.AttestationGeneration == 0 {
		return false
	}
	_, err := hex.DecodeString(input.GenerationID)
	return err == nil
}
