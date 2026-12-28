package openai

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"net/http"
)

func clientHistoryResponseBody(info *relaycommon.RelayInfo, body []byte) []byte {
	if info == nil || info.ClientHistoryResponse == nil {
		return body
	}
	output, _ := info.ClientHistoryResponse.Transform(body, false)
	if len(output) == 1 && len(output[0]) > 0 {
		return output[0]
	}
	if held, ok := info.ClientHistoryResponse.(interface{ AwaitingSettlement() bool }); ok && held.AwaitingSettlement() {
		return nil
	}
	return body
}

// Publish the held ordinary output through the same stream serializer. The
// host has already completed optional compaction and real settlement checks.
func PublishClientHistoryResponse(c *gin.Context, events [][]byte, stream bool) {
	if len(events) == 0 || c == nil || c.Writer == nil {
		return
	}
	if stream {
		_ = sendClientHistoryResponseEvents(c, events)
		return
	}
	if len(events) == 1 {
		c.Writer.Header().Del("Content-Length")
		c.Data(http.StatusOK, "application/json", types.RedactQuotaErrorJSON(events[0]))
	}
}

func sendClientHistoryResponseEvents(c *gin.Context, events [][]byte) error {
	for _, event := range events {
		var kind struct {
			Type string `json:"type"`
		}
		if err := common.Unmarshal(event, &kind); err != nil {
			return err
		}
		if err := sendResponsesStreamData(c, dto.ResponsesStreamResponse{Type: kind.Type}, string(event)); err != nil {
			return err
		}
	}
	return nil
}

func sendClientHistoryResponsesStreamData(c *gin.Context, info *relaycommon.RelayInfo, response dto.ResponsesStreamResponse, data string) error {
	if info == nil || info.ClientHistoryResponse == nil {
		return sendResponsesStreamData(c, response, data)
	}
	events, _ := info.ClientHistoryResponse.Transform([]byte(data), true)
	return sendClientHistoryResponseEvents(c, events)
}

func finishClientHistoryResponse(c *gin.Context, info *relaycommon.RelayInfo) {
	if info != nil && info.ClientHistoryResponse != nil {
		_ = sendClientHistoryResponseEvents(c, info.ClientHistoryResponse.Finish())
	}
}
