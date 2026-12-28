package relay

import (
	"encoding/json"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// Every early conversion uses the readable client window. Only the final HTTP
// boundary may replace it with a native window, after the actual credential
// domain is known. The callback never changes admission or its common fallback.
func installClientNativeSelection(c *gin.Context, info *relaycommon.RelayInfo, request *dto.OpenAIResponsesRequest) {
	if c == nil || c.GetBool(contextCompactionPrivateRound) || c.GetBool(contextCompactionNativeRound) {
		return // An independently admitted child owns its capture-only state.
	}
	// Eligibility may change on the same Gin retry (including an admin toggle).
	// Clear its previous physical target callback before any ordinary early exit.
	service.ClearClientHistoryNativeCredentials(c)
	service.ClearClientHistoryPoolNative(c)
	state := clientHistoryState(c)
	if state == nil || state.err != nil || info == nil || c.Request == nil ||
		!clientHistoryNativeRoute(info, request).GPT && !clientHistoryClaudeNativeRoute(info, request) {
		return
	}
	domain, available := state.view.NativeDomain()
	inline := clientInlineState(c, info)
	if len(state.view.NativeDomains()) == 0 && inline == nil && clientRebindHostState(c, info) == nil {
		return
	}
	readable, err := state.view.History(false, false)
	if err != nil {
		return
	}
	var native []contextcompact.Object
	if available {
		native, err = state.view.History(true, true)
		if err != nil {
			return
		}
	}
	installClientPoolNativeSelection(c, info, readable, native, domain)
	if clientHistoryClaudeRoute(info, request) {
		// Claude uses the remote pool's signed final gateway credential domain.
		// Do not turn its configured channel into a direct account authority.
		return
	}
	key, err := model.LoadContextCompactionKey(c.Request.Context())
	if err != nil {
		return // Optional cache selection never replaces the readable fallback.
	}
	// A retry gets a fresh callback over the same immutable admitted view, not
	// over the last physical request's possibly native input.
	_ = service.InstallClientHistoryNativeCredentials(c, service.ClientHistoryNativeCredentialSpec{
		RequestID: info.RequestId, OwnerID: state.ownerID,
		SessionSHA256: model.PoolStageDigest([]byte(state.sessionID)), Branch: contextSummaryBranch,
		Epoch: state.epoch, Key: key, MaxBytes: clientHistoryInputMaxBytes,
		Observe: func(evidence service.ClientHistoryNativeEvidence, finalJSON []byte) {
			observeClientInlineDelivery(c, info, evidence, finalJSON)
			observeClientRebindDelivery(c, info, evidence, finalJSON)
		},
		Project: func(actualDomain string, finalJSON []byte) []byte {
			selected, matched, readErr := state.view.HistoryForNativeDomain(actualDomain)
			if readErr != nil || !matched {
				return nil
			}
			return projectClientNativeWindow(c, info, finalJSON, readable, selected)
		},
	})
}

// Apply the same provider input normalization to both alternatives. An
// unexpected final input edit is a cache miss, never authority to overwrite it.
// Only input is replaced; actual model, instructions, tools and other fields
// remain exactly as chosen by the normal request path.
func projectClientNativeWindow(c *gin.Context, info *relaycommon.RelayInfo, finalJSON []byte, readable, native []contextcompact.Object) []byte {
	var final map[string]json.RawMessage
	if common.DecodeJsonStrict(finalJSON, &final) != nil {
		return nil
	}
	finalDigest, _, err := clientHistoryInputDigest(final["input"])
	if err != nil {
		return nil
	}
	prepare := func(items []contextcompact.Object) ([]byte, string, error) {
		input, err := common.Marshal(items)
		if err != nil {
			return nil, "", err
		}
		body := make(map[string]json.RawMessage, len(final))
		for name, value := range final {
			body[name] = value
		}
		body["input"] = input
		raw, err := common.Marshal(body)
		if err != nil {
			return nil, "", err
		}
		// The alternate is not a new admissible client representation.
		copyContext := c.Copy()
		clearPrivateHistoryContext(copyContext)
		for _, normalize := range []func(*gin.Context, *relaycommon.RelayInfo, []byte) ([]byte, error){stripInternalResponsesItems, normalizeResponsesToolIDs, stripCodexResponsesMetadata} {
			raw, err = normalize(copyContext, info, raw)
			if err != nil {
				return nil, "", err
			}
		}
		if info.GLMToolCodec != nil {
			raw, err = info.GLMToolCodec.ProjectHistory(raw)
			if err != nil {
				return nil, "", err
			}
		}
		var projected map[string]json.RawMessage
		if err = common.DecodeJsonStrict(raw, &projected); err != nil {
			return nil, "", err
		}
		digest, _, err := clientHistoryInputDigest(projected["input"])
		return projected["input"], digest, err
	}
	_, expected, err := prepare(readable)
	if err != nil || expected != finalDigest {
		return nil
	}
	input, _, err := prepare(native)
	if err != nil {
		return nil
	}
	final["input"] = input
	encoded, err := common.Marshal(final)
	if err != nil || len(encoded) > clientHistoryInputMaxBytes {
		return nil
	}
	return encoded
}
