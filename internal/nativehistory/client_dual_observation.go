package nativehistory

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"

	log "github.com/sirupsen/logrus"
	"github.com/tidwall/gjson"
)

// This replaces protected text with bounded fingerprints, never raw history,
// headers, signatures, tool names, call IDs, arguments or results.
type clientDualWireObservation struct {
	Schema              string              `json:"schema"`
	Protected           bool                `json:"protected"`
	Complete            bool                `json:"complete"`
	Bytes               int                 `json:"bytes"`
	BodySHA256          string              `json:"body_sha256"`
	CompactionRequested bool                `json:"compaction_requested"`
	CompactionBeta      bool                `json:"compaction_beta"`
	CommonSummaryV2     bool                `json:"common_summary_v2"`
	NativeBlocks        []map[string]string `json:"native_blocks"`
	ToolCalls           []map[string]string `json:"tool_calls"`
	ToolResults         []map[string]string `json:"tool_results"`
}

func clientDualCanonicalHash(raw string) string {
	var value any
	decoder := json.NewDecoder(bytes.NewBufferString(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return ""
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if encoder.Encode(value) != nil {
		return ""
	}
	return Digest(bytes.TrimSuffix(out.Bytes(), []byte{'\n'}))
}

func clientDualObserveBody(body []byte, headers http.Header) clientDualWireObservation {
	o := clientDualWireObservation{Schema: "aiot.native-wire-proof.v1", Protected: true, Bytes: len(body), BodySHA256: Digest(body), NativeBlocks: []map[string]string{}, ToolCalls: []map[string]string{}, ToolResults: []map[string]string{}}
	if len(body) == 0 || len(body) > MaxBodyBytes || !gjson.ValidBytes(body) {
		return o
	}
	root := gjson.ParseBytes(body)
	if !root.IsObject() {
		return o
	}
	o.Complete = true
	o.CompactionRequested = root.Get("compaction.type").String() == "summarize"
	o.CommonSummaryV2 = bytes.Contains(body, []byte("aiot.context-summary.v2"))
	for _, value := range headers.Values("Anthropic-Beta") {
		for _, token := range bytes.Split([]byte(value), []byte{','}) {
			if string(bytes.TrimSpace(token)) == "compact-2026-09-04" {
				o.CompactionBeta = true
			}
		}
	}
	appendBounded := func(target *[]map[string]string, value map[string]string) {
		if len(*target) >= 128 {
			o.Complete = false
			return
		}
		*target = append(*target, value)
	}
	block := func(item gjson.Result) {
		switch item.Get("type").String() {
		case "compaction":
			if item.Get("content").Type != gjson.String || item.Get("signature").Type != gjson.String {
				o.Complete = false
				return
			}
			appendBounded(&o.NativeBlocks, map[string]string{"content_sha256": Digest([]byte(item.Get("content").String())), "signature_sha256": Digest([]byte(item.Get("signature").String()))})
		case "tool_use":
			appendBounded(&o.ToolCalls, map[string]string{"call_id_sha256": Digest([]byte(item.Get("id").String())), "arguments_sha256": clientDualCanonicalHash(item.Get("input").Raw)})
		case "tool_result":
			content := item.Get("content")
			text := content.String()
			if content.IsArray() {
				text = ""
				for _, part := range content.Array() {
					if part.Get("type").String() != "text" {
						o.Complete = false
					}
					text += part.Get("text").String()
				}
			}
			appendBounded(&o.ToolResults, map[string]string{"call_id_sha256": Digest([]byte(item.Get("tool_use_id").String())), "result_sha256": Digest([]byte(text))})
		}
	}
	for _, message := range root.Get("messages").Array() {
		for _, item := range message.Get("content").Array() {
			block(item)
		}
		for _, call := range message.Get("tool_calls").Array() {
			appendBounded(&o.ToolCalls, map[string]string{"call_id_sha256": Digest([]byte(call.Get("id").String())), "arguments_sha256": clientDualCanonicalHash(call.Get("function.arguments").String())})
		}
		if message.Get("role").String() == "tool" {
			appendBounded(&o.ToolResults, map[string]string{"call_id_sha256": Digest([]byte(message.Get("tool_call_id").String())), "result_sha256": Digest([]byte(message.Get("content").String()))})
		}
	}
	for _, item := range root.Get("output").Array() {
		block(item)
	}
	return o
}

func ClientDualProtectedRequestObservation(ctx context.Context, body []byte, headers http.Header) []byte {
	if !HasClientDualAttempt(ctx) {
		return nil
	}
	out, err := json.Marshal(clientDualObserveBody(body, headers))
	if err != nil {
		return nil
	}
	a, _ := ctx.Value(clientDualAttemptKey{}).(*ClientDualAttempt)
	if a != nil && a.verified != nil {
		event := struct {
			RequestID   string          `json:"request_id"`
			Observation json.RawMessage `json:"observation"`
		}{a.verified.claims.RequestID, out}
		if raw, err := json.Marshal(event); err == nil {
			log.Info("client_dual_request_proof ", string(raw))
		}
	}
	return out
}

// Called only after successful existing final-domain/output attestation. No
// logging failure can alter the model result, billing or attestation decision.
func observeClientDualClaudeTerminal(final *ClientDualFinal, output []byte) {
	if final == nil || final.meta.EndpointFamily != ClientDualClaudeFamily {
		return
	}
	usage := gjson.GetBytes(output, "usage")
	iterations := []map[string]any{}
	for i, item := range usage.Get("iterations").Array() {
		if i >= 256 {
			return
		}
		row := map[string]any{}
		for _, field := range []string{"input_tokens", "output_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
			value := item.Get(field)
			if value.Exists() {
				if value.Type != gjson.Number || value.Int() < 0 {
					return
				}
				row[field] = value.Int()
			}
		}
		iterations = append(iterations, row)
	}
	event := struct {
		Schema     string                    `json:"schema"`
		Final      ClientDualFinalMetadata   `json:"final"`
		Output     clientDualWireObservation `json:"output"`
		Iterations []map[string]any          `json:"iterations"`
	}{"aiot.native-terminal-proof.v1", final.Metadata(), clientDualObserveBody(output, nil), iterations}
	if raw, err := json.Marshal(event); err == nil {
		log.Info("client_dual_terminal_proof ", string(raw))
	}
}
