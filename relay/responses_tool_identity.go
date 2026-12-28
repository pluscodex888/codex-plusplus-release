package relay

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// normalizeResponsesToolIDs is the shared audit boundary for converted and
// passthrough requests. JSON encoding keeps even malformed IDs on one log line.
func normalizeResponsesToolIDs(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if deferNativeHistoryToCPA(c, info, body) {
		return body, nil
	}
	// Repair legacy custom item IDs and their references together, before the
	// generic ID normalizer changes the source spelling needed for the mapping.
	legacy, legacyRepairs, err := responsescompat.ProjectLegacyCustomItemIDs(body)
	if err != nil {
		return nil, err
	}
	normalized, repairs, err := responsescompat.NormalizeRequestToolIDsWithAudit(legacy)
	for _, repair := range legacyRepairs {
		repairs = append(repairs, responsescompat.ToolIDRepair{Index: repair.Index, Type: repair.Type, Field: "id", Original: repair.Original, Normalized: repair.Normalized, Reason: "legacy_custom_item_reference"})
	}
	if err == nil {
		err = bindClientHistoryWireTransform(c, info, body, normalized)
	}
	if err != nil || len(repairs) == 0 {
		return normalized, err
	}
	record := map[string]any{
		"event":   "responses_tool_id_repaired",
		"repairs": repairs,
	}
	if info != nil {
		record["request_id"] = info.RequestId
		record["model"] = info.OriginModelName
		if info.ChannelMeta != nil {
			record["channel_id"] = info.ChannelId
		}
	}
	encoded, marshalErr := common.Marshal(record)
	if marshalErr == nil {
		logger.LogWarn(c, string(encoded))
	}
	logConversionTrace(c, "responses.request.tool_id_repair", info, "canonical_to_provider", 0, body, normalized, nil)
	return normalized, nil
}

// stripInternalResponsesItems is the provider boundary for raw passthrough
// requests. Team-owned requests already remove these items before forwarding;
// this second boundary protects ordinary direct model requests as well.
func stripInternalResponsesItems(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	if deferNativeHistoryToCPA(c, info, body) {
		return body, nil
	}
	normalized, removals, err := responsescompat.StripInternalResponsesItemsWithAudit(body)
	if err == nil {
		err = bindClientHistoryWireTransform(c, info, body, normalized)
	}
	if err != nil || len(removals) == 0 {
		return normalized, err
	}
	record := map[string]any{
		"event":    "responses_internal_items_removed",
		"removals": removals,
	}
	if info != nil {
		record["request_id"] = info.RequestId
		record["model"] = info.OriginModelName
		if info.ChannelMeta != nil {
			record["channel_id"] = info.ChannelId
		}
	}
	if encoded, marshalErr := common.Marshal(record); marshalErr == nil {
		logger.LogWarn(c, string(encoded))
	}
	logConversionTrace(c, "responses.request.internal_items_removed", info, "canonical_to_provider", 0, body, normalized, nil)
	return normalized, nil
}

// Project only the provider-facing copy, including passthrough and restored
// history. Native channels identify the provider even for custom model aliases.
func stripCodexResponsesMetadata(c *gin.Context, info *relaycommon.RelayInfo, body []byte) ([]byte, error) {
	var stripErr error
	body, stripErr = stripContinuationFitMetadata(body)
	if stripErr != nil {
		return nil, stripErr
	}
	if deferNativeHistoryToCPA(c, info, body) {
		return body, nil
	}
	if info == nil {
		return body, nil
	}
	models := responseTargetModels(info, body)
	normalized, removals, err := responsescompat.StripCodexHistoryMetadataWithAudit(body, models...)
	if err == nil {
		normalized, err = responsescompat.ProjectExecHistoryForGPT(normalized, models...)
	}
	if err == nil && info.ChannelMeta != nil && info.ApiType == constant.APITypeCodex {
		normalized, err = responsescompat.ProjectSystemRolesForGPT(normalized, models...)
	}
	if err == nil {
		normalized, err = responsescompat.ProjectPlaintextReasoningForGPT(normalized, models...)
	}
	if err == nil {
		normalized, err = responsescompat.ProjectTextFilesForGPT(normalized, models...)
	}
	if err == nil {
		normalized, err = responsescompat.ProjectCustomImagesForGPT(normalized, models...)
	}
	if err == nil {
		err = bindClientHistoryWireTransform(c, info, body, normalized)
	}
	if err != nil || len(removals) == 0 {
		return normalized, err
	}
	record := map[string]any{
		"event": "responses_codex_metadata_removed", "removals": removals,
		"request_id": info.RequestId, "model": info.OriginModelName,
	}
	if info.ChannelMeta != nil {
		record["channel_id"] = info.ChannelId
	}
	if encoded, marshalErr := common.Marshal(record); marshalErr == nil {
		logger.LogWarn(c, string(encoded))
	}
	return normalized, nil
}
