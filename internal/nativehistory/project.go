package nativehistory

import (
	"github.com/router-for-me/CLIProxyAPI/v7/internal/claudeprotocol"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/signature"
	"github.com/tidwall/gjson"
	"net/http"
	"strings"
)

// ErrUnavailable is local history recovery failure, not an upstream rejection.
// Retrying another credential or model cannot reconstruct this missing source.
var ErrUnavailable = &UnavailableError{}

type UnavailableError struct{}

func (*UnavailableError) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"context_compaction_history_unavailable","message":"The client-owned checkpoint requires its matching authenticated readable history; original history is preserved. Restore that history before retrying."}}`
}
func (*UnavailableError) StatusCode() int { return http.StatusBadRequest }
func (*UnavailableError) NoReplay() bool  { return true }

// ErrContractMismatch is an input/provenance conflict discovered after the
// portable input was authenticated. It cannot be repaired by another credential
// or destination and must never be degraded as merely unavailable history.
var ErrContractMismatch = &ContractMismatchError{}

type ContractMismatchError struct{}

func (*ContractMismatchError) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"native_history_contract_mismatch","message":"native history no longer matches the authenticated input"}}`
}
func (*ContractMismatchError) StatusCode() int { return http.StatusBadRequest }
func (*ContractMismatchError) NoReplay() bool  { return true }

// This is the existing multipart request-part budget, not an expansion of
// signed history envelopes. Report actual capacity separately from provenance.
const maxProjectionBodyBytes = 128 << 20

var ErrProjectionTooLarge = &ProjectionTooLargeError{}

type ProjectionTooLargeError struct{}

func (*ProjectionTooLargeError) Error() string {
	return `{"error":{"type":"invalid_request_error","code":"context_history_projection_too_large","message":"History projection request exceeds the 128 MiB request-part limit"}}`
}
func (*ProjectionTooLargeError) StatusCode() int { return http.StatusRequestEntityTooLarge }
func (*ProjectionTooLargeError) NoReplay() bool  { return true }

func ValidateClaudeCompactionInput(source string, body []byte) error {
	if source != "openai-response" && source != "codex" {
		return nil
	}
	if claudeprotocol.ValidateCompactionInput(body) != nil {
		return ErrContractMismatch
	}
	return nil
}

// HasClientOwnedCompaction only identifies the two established desktop formats.
// Unknown/native provider tokens retain their existing validation contracts.
func HasClientOwnedCompaction(body []byte) bool {
	for _, item := range gjson.GetBytes(body, "input").Array() {
		if item.Get("type").String() != "compaction" {
			continue
		}
		content := item.Get("encrypted_content").String()
		if strings.HasPrefix(content, "codexpp_compact_v1.") || strings.HasPrefix(content, "codexpp_compact_v2.") {
			return true
		}
	}
	return false
}

// NeedsProjection uses the physical executor, not the public requested alias.
// Each native protocol keeps only its own compatible checkpoints/signatures.
// Foreign opaque state requires the authenticated readable projection.
func NeedsProjection(provider, source, destination string, body []byte) bool {
	if source != "openai-response" && source != "codex" {
		return false
	}
	provider = strings.ToLower(strings.TrimSpace(provider))

	for _, item := range gjson.GetBytes(body, "input").Array() {
		kind := item.Get("type").String()
		if provider == "codex" && (kind == "compaction" || kind == "reasoning") {
			opaque := item.Get("encrypted_content").String()
			if opaque == "" {
				opaque = item.Get("encrypted_reasoning").String()
			}
			if opaque != "" && signature.DecideSignatureCompatibility(signature.SignatureProviderGPT, opaque, signature.SignatureBlockKindGPTReasoning).Compatible {
				continue
			}
			if kind == "compaction" || opaque != "" {
				return true
			}
		}
		if kind == "compaction" {
			if destination == "claude" && provider == "claude" && claudeprotocol.IsCompactionBlock(item) {
				continue
			}
			if provider == "xai" {
				if _, err := signature.InspectGrokEncryptedContent(item.Get("encrypted_content").String()); err == nil {
					continue
				}
			}
			return true
		}
		if kind != "reasoning" {
			continue
		}
		opaque := item.Get("encrypted_content").String()
		if opaque == "" {
			opaque = item.Get("encrypted_reasoning").String()
		}
		if opaque == "" {
			continue
		}
		if provider == "xai" {
			if _, err := signature.InspectGrokEncryptedContent(opaque); err == nil {
				continue
			}
		}
		if destination == "gemini" {
			if signature.DecideSignatureCompatibility(signature.SignatureProviderGemini, opaque, signature.SignatureBlockKindGeminiModelPart).Compatible {
				continue
			}
		}
		return true
	}
	return false
}
