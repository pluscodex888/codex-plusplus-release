package common

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	rootcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
)

// LogConversionTrace records one protocol conversion boundary. The complete
// business JSON is kept in the record so a failed request can be replayed;
// credential fields are replaced before it reaches the application log.
// Successful records are debug level, while failures are always error level.
func LogConversionTrace(ctx context.Context, stage string, info *RelayInfo, direction string, sequence int, before, after []byte, conversionErr error) {
	line := FormatConversionTrace(stage, info, direction, sequence, before, after, conversionErr)
	if conversionErr != nil {
		logger.LogError(ctx, line)
		return
	}
	logger.LogDebug(ctx, "%s", line)
}

// FormatConversionTrace returns the deterministic text representation used by
// LogConversionTrace. It includes size and SHA-256 for every payload, allowing
// an authorized external capture to identify exact bytes; malformed/binary
// payloads are never copied into the application log.
func FormatConversionTrace(stage string, info *RelayInfo, direction string, sequence int, before, after []byte, conversionErr error) string {
	provider, model, path, relayFormat, stream := traceProviderAndModel(info)
	parts := []string{
		"conversion_trace",
		"stage=" + strconv.Quote(strings.TrimSpace(stage)),
		"direction=" + strconv.Quote(strings.TrimSpace(direction)),
		"provider=" + strconv.Quote(provider),
		"model=" + strconv.Quote(model),
		"path=" + strconv.Quote(path),
		"relay_format=" + strconv.Quote(relayFormat),
		fmt.Sprintf("stream=%t", stream),
		fmt.Sprintf("sequence=%d", sequence),
		"before=" + tracePayloadText(before),
		"after=" + tracePayloadText(after),
	}
	if conversionErr != nil {
		parts = append(parts, "error="+strconv.Quote(conversionErr.Error()))
	}
	return strings.Join(parts, " ")
}

func traceProviderAndModel(info *RelayInfo) (string, string, string, string, bool) {
	if info == nil {
		return "", "", "", "", false
	}
	model := strings.TrimSpace(info.UpstreamModelName)
	if model == "" {
		model = strings.TrimSpace(info.OriginModelName)
	}
	provider := ""
	if info.ChannelMeta != nil {
		provider = fmt.Sprintf("channel_type_%d", info.ChannelMeta.ChannelType)
	}
	return provider, model, strings.TrimSpace(info.RequestURLPath), string(info.RelayFormat), info.IsStream
}

func tracePayloadText(data []byte) string {
	if len(data) == 0 {
		return "absent"
	}
	digest := sha256.Sum256(data)
	identity := fmt.Sprintf("size=%d sha256=%s", len(data), hex.EncodeToString(digest[:]))
	var value any
	if err := rootcommon.Unmarshal(data, &value); err != nil {
		return "non_json_" + identity
	}
	clean := sanitizeTraceValue(value)
	jsonData, err := rootcommon.Marshal(clean)
	if err != nil {
		return "json_unavailable_" + identity
	}
	// Keep the payload and byte identity together. The payload is JSON and can
	// be copied directly into a replay fixture after removing the log prefix.
	return "json_" + identity + "=" + string(jsonData)
}

func sanitizeTraceValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(typed))
		for key, item := range typed {
			if isSensitiveTraceKey(key) {
				clean[key] = "<omitted-secret>"
				continue
			}
			clean[key] = sanitizeTraceValue(item)
		}
		return clean
	case []any:
		clean := make([]any, len(typed))
		for i, item := range typed {
			clean[i] = sanitizeTraceValue(item)
		}
		return clean
	default:
		return value
	}
}

func isSensitiveTraceKey(key string) bool {
	normalized := strings.ToLower(strings.NewReplacer("-", "", "_", "", ".", "").Replace(strings.TrimSpace(key)))
	if strings.HasSuffix(normalized, "apikey") || strings.HasSuffix(normalized, "secret") ||
		strings.Contains(normalized, "authorization") || strings.Contains(normalized, "authtoken") ||
		strings.Contains(normalized, "accesstoken") || strings.Contains(normalized, "refreshtoken") ||
		strings.Contains(normalized, "credential") {
		return true
	}
	switch normalized {
	case "authorization", "accesstoken", "refreshtoken", "token", "cookie", "setcookie",
		"password", "passwd", "signature", "privatekey", "secretkey", "bearer":
		return true
	default:
		return false
	}
}
