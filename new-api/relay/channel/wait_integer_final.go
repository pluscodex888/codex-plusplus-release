package channel

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/requesttrace"
	"github.com/QuantumNous/new-api/pkg/waitcompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const waitFinalPlanKey = "__aiot_wait_request_final_plan"
const waitFinalSendCountKey = "__aiot_wait_request_final_send_count"

type waitFinalPlan struct {
	info    *relaycommon.RelayInfo
	plan    *waitcompat.RequestPlan
	mapping *waitcompat.ConvertedNames
	format  waitcompat.WireFormat
	reason  string
}

// BindWaitRequestConversion runs on the real converter's output before any
// channel override. Native plain names are identity-preserving; namespace wire
// names require the actual codec's advertised catalog. No spelling is guessed.
func BindWaitRequestConversion(c *gin.Context, info *relaycommon.RelayInfo, converted any, body []byte) {
	if !waitRequestEligible(c, info) {
		return
	}
	value, _ := c.Get(waitFinalPlanKey)
	state, _ := value.(*waitFinalPlan)
	if state == nil || state.info != info || state.plan == nil {
		return
	}
	state.mapping = nil
	switch converted.(type) {
	case dto.OpenAIResponsesRequest, *dto.OpenAIResponsesRequest:
		state.format = waitcompat.WireResponses
	case dto.GeneralOpenAIRequest, *dto.GeneralOpenAIRequest:
		state.format = waitcompat.WireChat
	case dto.GeminiChatRequest, *dto.GeminiChatRequest:
		state.format = waitcompat.WireGemini
	default:
		state.format, state.reason = "", "unsupported_converter_type"
		return
	}
	if state.format == waitcompat.WireResponses && info.GLMToolCodec == nil {
		state.reason = ""
		return
	}
	entries := state.plan.DeclaredNames()
	for index := range entries {
		entry := &entries[index]
		if info.GLMToolCodec != nil {
			var exists bool
			entry.WireName, exists = info.GLMToolCodec.AdvertisedFunctionWireName(entry.Namespace, entry.Name)
			if !exists {
				state.reason = "converter_mapping_missing"
				return
			}
		} else if entry.Namespace == "" {
			entry.WireName = entry.Name
		} else {
			state.reason = "converter_mapping_missing"
			return
		}
	}
	state.mapping, state.reason = waitcompat.BindConvertedNames(c.Request.Context(), info.UserId, state.plan, state.format, body, entries)
	if state.mapping != nil {
		state.reason = ""
	}
}

func withWaitRequestFinalSendObserver(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request) *http.Request {
	if !waitRequestEligible(c, info) || req == nil {
		return req
	}
	return req.WithContext(requesttrace.WithBeforeAttempt(req.Context(), func(actual *http.Request, attemptID string) {
		observeWaitRequestFinalSend(c, info, actual, attemptID)
	}))
}

// observeWaitRequestFinalSend is called at each actual existing RoundTrip.
// Only an independent immutable body cursor is read: a non-replayable reader is
// unproven and still delivered. This observation cannot introduce a send/retry.
func observeWaitRequestFinalSend(c *gin.Context, info *relaycommon.RelayInfo, req *http.Request, attemptID string) {
	if !waitRequestEligible(c, info) || req == nil {
		return
	}
	sequence := c.GetInt(waitFinalSendCountKey) + 1
	c.Set(waitFinalSendCountKey, sequence)
	fields := map[string]any{"owner": "newapi_normal", "direction": "request", "state": "unproven", "schema_checked": false, "dispatch_sequence": sequence}
	fields["attempt_id"] = attemptID
	if req.URL != nil {
		target := sha256.Sum256([]byte(req.Method + "\n" + req.URL.String()))
		fields["target_sha256"] = hex.EncodeToString(target[:])
		fields["internal_cli_hop"] = isInternalCLIProxyTarget(req.URL.String())
	}
	if info.ChannelMeta != nil {
		fields["channel_id"] = strconv.Itoa(info.ChannelId)
	}
	defer func() { requesttrace.Get(req.Context()).Event("wait_integer_request_final_wire", fields) }()
	if isServerAssistantRawEnvelopeRequest(req) {
		fields["reason"] = "assistant_raw_receiver_owns_final_schema"
		return
	}
	value, _ := c.Get(waitFinalPlanKey)
	state, _ := value.(*waitFinalPlan)
	if state == nil || state.info != info || state.plan == nil {
		fields["reason"] = "request_plan_unavailable"
		if state != nil && state.info == info {
			fields["reason"] = state.reason
		}
		return
	}
	if state.reason != "" && state.reason != "schema_checked" && state.reason != "schema_projected" {
		fields["reason"] = state.reason
		return
	}
	if req.GetBody == nil {
		fields["reason"] = "final_body_not_independently_readable"
		return
	}
	cursor, err := req.GetBody()
	if err != nil || cursor == nil {
		fields["reason"] = "final_body_open_failed"
		return
	}
	defer cursor.Close()
	body, err := io.ReadAll(io.LimitReader(cursor, (16<<20)+1))
	if err != nil {
		fields["reason"] = "final_body_read_failed"
		return
	}
	if len(body) > 16<<20 {
		fields["reason"] = "final_body_too_large"
		return
	}
	check := waitcompat.CheckFinalSchema(req.Context(), info.UserId, state.plan, body, state.format, state.mapping)
	fields["reason"], fields["schema_checked"] = check.Reason, check.Checked
	fields["source_sha256"], fields["wire_sha256"], fields["wire_format"] = check.SourceSHA256, check.WireSHA256, check.Format
	fields["declarations"], fields["fields"] = check.Declarations, check.Fields
	if check.Checked {
		fields["state"] = "schema_checked_at_send"
	}
}
