package relay

import (
	"encoding/json"
	"errors"
	"net/http"
	"regexp"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const clientToolArchiveOfferKey = "client_tool_archive_offer_v1"
const clientToolArchiveCommitKey = "client_tool_archive_commit_v1"

type clientToolArchiveIntent struct {
	Mode       string                                    `json:"mode"`
	Nonce      string                                    `json:"nonce"`
	BaseSHA256 string                                    `json:"base_sha256,omitempty"`
	Receipts   []contextcompact.ClientToolArchiveReceipt `json:"receipts,omitempty"`
}

// All projected records already have an authenticated original-path/digest
// acknowledgement. This performs no model call, disk read or tool execution;
// current calls and unacknowledged results remain byte-identical.
func tryPublishClientToolResultFIFO(c *gin.Context, info *relaycommon.RelayInfo, state *clientHistoryAdmission, cycle contextcompact.ClientCycle, key []byte) (bool, *types.NewAPIError) {
	projected, changed, err := cycle.WithBoundedArchivedResults()
	if err != nil || !changed {
		return false, nil
	}
	packet, err := sealClientHistoryPacket(info.UserId, key, projected)
	if err != nil {
		return false, nil
	}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID})
	if err = clientHistoryPublicationError(c, state, info.UserId, projected.Scope, metadata, err); err != nil {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_history_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if err = service.SettleClientHistoryParent(c, info); err != nil {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_tool_archive_settlement_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	c.Header("X-AiOpenTool-History-Cycle", projected.ID)
	c.Header("X-AiOpenTool-History-Common", projected.Common.Status)
	c.Header("X-AiOpenTool-History-Native", projected.Native.Status)
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	c.Header("X-AiOpenTool-Compaction-Recovery", "tool-results-fifo")
	return true, publishClientHistory(c, info, packet, map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}, projected)
}

var clientToolArchiveNonce = regexp.MustCompile(`^[a-zA-Z0-9_-]{16,80}$`)

func readClientToolArchiveIntent(c *gin.Context, request *dto.OpenAIResponsesRequest) *clientToolArchiveIntent {
	if request == nil {
		return nil
	}
	raw := request.ClientMetadata
	// /responses/compact has a deliberately minimal DTO. Read this negotiated
	// client-only extension from canonical BodyStorage, never add it to the
	// provider compact DTO or forward local archive paths to a summary model.
	if len(raw) == 0 {
		storage, err := common.GetBodyStorage(c)
		if err != nil || storage.Size() > clientHistoryInputMaxBytes {
			return nil
		}
		data, err := storage.Bytes()
		if err != nil {
			return nil
		}
		var envelope struct {
			ClientMetadata json.RawMessage `json:"client_metadata"`
		}
		if common.Unmarshal(data, &envelope) != nil {
			return nil
		}
		raw = envelope.ClientMetadata
	}
	if len(raw) > 128<<10 {
		return nil
	}
	var metadata map[string]json.RawMessage
	if common.Unmarshal(raw, &metadata) != nil {
		return nil
	}
	var intent clientToolArchiveIntent
	if common.DecodeJsonStrict(metadata["aiot_tool_archive"], &intent) != nil || !clientToolArchiveNonce.MatchString(intent.Nonce) {
		return nil
	}
	if intent.Mode != "offer_v1" && intent.Mode != "commit_v1" {
		return nil
	}
	return &intent
}

// Runs only after normal authenticated client-history admission. This is a
// deterministic archive acknowledgement, never another paid summary attempt.
func tryClientToolArchiveCommit(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest, state *clientHistoryAdmission) (bool, *types.NewAPIError) {
	intent := readClientToolArchiveIntent(c, request)
	if intent == nil {
		return false, nil
	}
	if intent.Mode == "offer_v1" {
		// GPT uses the real synchronous native compaction path. Do not start a
		// client archive negotiation that can masquerade as its final result.
		if !clientHistoryNativeRoute(info, request).GPT {
			c.Set(clientToolArchiveOfferKey, intent.Nonce)
		}
		return false, nil
	}
	fail := func() (bool, *types.NewAPIError) {
		return true, types.NewErrorWithStatusCode(errors.New("client tool archive acknowledgement does not match the authenticated history"), types.ErrorCode("context_tool_archive_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	_, items, inputErr := clientHistoryInputDigest(state.input)
	if inputErr != nil || len(items) != 1 || !contextcompact.IsClientCycle(items[0]) {
		return fail()
	}
	sealed, _ := items[0]["encrypted_content"].(string)
	if intent.BaseSHA256 != model.PoolStageDigest([]byte(sealed)) {
		return fail()
	}
	cycle, carried, err := state.view.CarriedCycle()
	if err != nil || !carried {
		return fail()
	}
	projected, err := cycle.WithArchivedTools(intent.Receipts)
	if clientHistoryNativeRoute(info, request).GPT && (err == nil || errors.Is(err, contextcompact.ErrClientCommonNoReduction)) {
		// Accept a valid acknowledgement from an in-flight older client, then
		// continue the native writer on the immutable authenticated source. Do
		// not change its source digest or return the pending native lane as done.
		c.Set(clientToolArchiveCommitKey, map[string]any{"version": 1, "nonce": intent.Nonce, "base_sha256": intent.BaseSHA256})
		return false, nil
	}
	if err != nil {
		if errors.Is(err, contextcompact.ErrClientCommonNoReduction) {
			// Valid disk acknowledgements do not guarantee a smaller wire
			// representation. Use the authenticated readable cycle for the
			// existing local trim; do not retry summaries or trim an opaque
			// packet in place of the user's current instructions and receipts.
			metadata, metadataErr := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID})
			if clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, metadata, metadataErr) != nil {
				return fail()
			}
			key, keyErr := model.GetOrCreateContextCompactionKey(c.Request.Context())
			if keyErr != nil {
				return fail()
			}
			derived := *request
			derived.Input, keyErr = common.Marshal(cycle.Common.Items)
			if keyErr != nil {
				return fail()
			}
			if settleErr := service.SettleClientHistoryParent(c, info); settleErr != nil {
				return true, types.NewErrorWithStatusCode(settleErr, types.ErrorCode("context_tool_archive_settlement_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
			}
			return true, publishTrimmedContext(c, info, &derived, key, nil, "context_tool_archive_no_reduction", err)
		}
		return fail()
	}
	key, err := model.GetOrCreateContextCompactionKey(c.Request.Context())
	if err != nil {
		return fail()
	}
	packet, err := sealClientHistoryPacket(info.UserId, key, projected)
	if err != nil {
		return fail()
	}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID})
	if clientHistoryPublicationError(c, state, info.UserId, projected.Scope, metadata, err) != nil {
		return fail()
	}
	if settleErr := service.SettleClientHistoryParent(c, info); settleErr != nil {
		return true, types.NewErrorWithStatusCode(settleErr, types.ErrorCode("context_tool_archive_settlement_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	c.Set(clientToolArchiveCommitKey, map[string]any{"version": 1, "nonce": intent.Nonce, "base_sha256": intent.BaseSHA256})
	c.Header("X-AiOpenTool-History-Cycle", projected.ID)
	c.Header("X-AiOpenTool-History-Common", projected.Common.Status)
	c.Header("X-AiOpenTool-History-Native", projected.Native.Status)
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	return true, publishClientHistory(c, info, packet, nil, projected)
}

func addClientToolArchiveOffer(c *gin.Context, response map[string]any, cycle contextcompact.ClientCycle, packet contextcompact.Object) {
	if ack, ok := c.Get(clientToolArchiveCommitKey); ok {
		response["aiot_tool_archive_commit"] = ack
		return
	}
	nonce := c.GetString(clientToolArchiveOfferKey)
	if nonce == "" {
		return
	}
	offers := cycle.ToolArchiveOffers()
	if len(offers) == 0 {
		return
	}
	// Optional originals must not make an otherwise deliverable compact packet
	// exceed the PC bridge's 17 MiB response bound. Leave headroom for framing.
	base, err := common.Marshal(response)
	if err != nil {
		return
	}
	remaining := (16 << 20) - len(base) - 2048
	bounded := make([]contextcompact.ClientToolArchiveOffer, 0, len(offers))
	for _, offer := range offers {
		cost := len(offer.Data) + 256
		if cost > remaining {
			break
		}
		remaining -= cost
		bounded = append(bounded, offer)
	}
	if len(bounded) == 0 {
		return
	}
	sealed, _ := packet["encrypted_content"].(string)
	response["aiot_tool_archive"] = map[string]any{"version": 1, "nonce": nonce, "base_sha256": model.PoolStageDigest([]byte(sealed)), "records": bounded}
}

// Unresolved native lanes remain unresolved, with the same cycle and ledger
// identity. This does not adopt opaque state, grant a retry or claim a summary
// succeeded. Clients without archive negotiation keep their existing path.
func tryPublishClientToolArchive(c *gin.Context, info *relaycommon.RelayInfo, state *clientHistoryAdmission, cycle contextcompact.ClientCycle, packet contextcompact.Object) (bool, *types.NewAPIError) {
	if c.GetString(clientToolArchiveOfferKey) == "" {
		return false, nil
	}
	offers := cycle.ToolArchiveOffers()
	if len(offers) == 0 {
		return false, nil
	}
	raw, err := common.Marshal(packet)
	if err != nil || len(raw)+len(offers[0].Data)+4096 > 16<<20 {
		return false, nil // No usable offer fits the existing client response bound.
	}
	metadata, err := model.NewClientHistoryMetadataStore(model.DB, nil).Read(c.Request.Context(), model.ContextSummaryScope{OwnerUserID: state.ownerID, SessionID: state.sessionID})
	if err = clientHistoryPublicationError(c, state, info.UserId, cycle.Scope, metadata, err); err != nil {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_client_history_invalid"), http.StatusBadRequest, types.ErrOptionWithSkipRetry())
	}
	if err = service.SettleClientHistoryParent(c, info); err != nil {
		return true, types.NewErrorWithStatusCode(err, types.ErrorCode("context_tool_archive_settlement_failed"), http.StatusBadGateway, types.ErrOptionWithSkipRetry())
	}
	c.Header("X-AiOpenTool-History-Cycle", cycle.ID)
	c.Header("X-AiOpenTool-History-Common", cycle.Common.Status)
	c.Header("X-AiOpenTool-History-Native", cycle.Native.Status)
	c.Header("X-AiOpenTool-History-Commit", "uncommitted")
	return true, publishClientHistory(c, info, packet, map[string]any{"input_tokens": 0, "output_tokens": 0, "total_tokens": 0}, cycle)
}
