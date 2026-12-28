package relay

import (
	"errors"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/pkg/contextsummary"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

const contextSummaryOrdinaryChannelKey = "context_summary_verified_ordinary_channel"

// This is a server-created routing intent, never a request/header capability.
// Controller admission is repeated after canonical checkpoint expansion. A
// later loss of selection must fail instead of using this channel for native
// compaction that it never advertised.
type contextSummaryOrdinaryChannel struct{ model string }

// PrepareContextSummaryChannelSelection runs after authentication and before
// the distributor's compact-only model suffix lookup. Only an owned, current,
// verified source selection can use an ordinary channel for negotiated v2.
// It does not dispatch generation, bill a request or alter its canonical body.
func PrepareContextSummaryChannelSelection(c *gin.Context) (string, error) {
	if c == nil || c.Request == nil {
		return "", nil
	}
	delete(c.Keys, contextSummaryOrdinaryChannelKey)
	if name, handled, err := prepareClientCommonOnlySelection(c); handled {
		return name, err
	}
	if c.Request.Method != http.MethodPost || c.Request.URL.Path != "/v1/responses/compact" ||
		c.GetHeader(contextSummaryAcceptHeader) != contextsummary.SchemaVersion ||
		common.GetContextKeyInt(c, constant.ContextKeyUserId) <= 0 {
		return "", nil
	}
	// Before channel selection, aliases do not yet reveal their actual model.
	// Native-primary policy must preserve the distributor's compact capability
	// lookup for all aliases. Its existing mapped non-GPT fallback still chooses
	// ordinary channels where compatibility compression is appropriate.
	if gptNativePrimaryEnabled() {
		return "", nil
	}
	request, err := helper.GetAndValidateRequest(c, types.RelayFormatOpenAIResponsesCompaction)
	if err != nil {
		return "", err
	}
	if err = PrepareContextSummaryAdmission(c, request, common.GetContextKeyInt(c, constant.ContextKeyUserId), c.GetString(common.RequestIdKey)); err != nil {
		return "", err
	}
	if !verifiedContextSummaryChannelSelection(c) {
		// A prior owned v1 checkpoint has no v2 lineage binding. Its readable
		// history is normally expanded by the controller, which runs after
		// distribution. Preview that same authenticated expansion without
		// replacing the caller's body or DTO, then verify current sources.
		// Unknown/provider-owned ciphertext still cannot pass the full plan.
		compact, ok := request.(*dto.OpenAIResponsesCompactionRequest)
		if !ok || compact == nil {
			return "", errors.New("context_summary_compact_request_invalid")
		}
		var items []contextcompact.Object
		if err = common.DecodeJsonStrict(compact.Input, &items); err != nil {
			return "", err
		}
		owned := false
		for _, item := range items {
			owned = owned || contextcompact.IsOwned(item)
		}
		if owned {
			storage, err := common.GetBodyStorage(c)
			if err != nil {
				return "", err
			}
			raw, err := storage.Bytes()
			if err != nil {
				return "", err
			}
			projected, changed, err := expandContextCompaction(c, common.GetContextKeyInt(c, constant.ContextKeyUserId), raw)
			if err != nil {
				return "", err
			}
			if changed {
				preview := &dto.OpenAIResponsesCompactionRequest{}
				if err = common.Unmarshal(projected, preview); err != nil {
					return "", err
				}
				if err = PrepareContextSummaryAdmission(c, preview, common.GetContextKeyInt(c, constant.ContextKeyUserId), c.GetString(common.RequestIdKey)); err != nil {
					return "", err
				}
			}
		}
	}
	if !verifiedContextSummaryChannelSelection(c) {
		return "", nil
	}
	compact, ok := request.(*dto.OpenAIResponsesCompactionRequest)
	if !ok || compact == nil {
		return "", errors.New("context_summary_compact_request_invalid")
	}
	name := strings.TrimSuffix(compact.Model, ratio_setting.CompactModelSuffix)
	if name == "" {
		return "", errors.New("context_summary_compact_model_invalid")
	}
	c.Set(contextSummaryOrdinaryChannelKey, contextSummaryOrdinaryChannel{model: name})
	return name, nil
}

func verifiedContextSummaryChannelSelection(c *gin.Context) bool {
	if !hasContextSummaryV2Selection(c) {
		return false
	}
	value, ok := c.Get(contextSummaryAdmissionKey)
	admission, valid := value.(*contextSummaryAdmission)
	if !ok || !valid || admission == nil || admission.scope.OwnerUserID != common.GetContextKeyInt(c, constant.ContextKeyUserId) ||
		admission.scope.SessionID != contextSummarySessionID(c) || admission.snapshotReadError != nil ||
		admission.sourceError != nil || admission.snapshot == nil {
		return false
	}
	value, _ = c.Get(contextSummaryV2SelectionKey)
	selection, ok := value.(ContextSummaryV2Selection)
	if !ok {
		return false
	}
	_, err := planContextSummaryV2(admission.input, admission.scope.OwnerUserID, selection)
	return err == nil
}

// Recheck the controller's latest source admission before mapping/dispatch.
// Returning the original ordinary model also keeps its billing identity; the
// mapped request.Model remains the selected channel's actual upstream model.
func contextSummaryOrdinaryChannelModel(c *gin.Context, info *relaycommon.RelayInfo) (string, error) {
	value, exists := c.Get(contextSummaryOrdinaryChannelKey)
	if !exists {
		return "", nil
	}
	intent, ok := value.(contextSummaryOrdinaryChannel)
	if !ok || info == nil || info.RelayMode != relayconstant.RelayModeResponsesCompact ||
		info.OriginModelName != intent.model || !verifiedContextSummaryChannelSelection(c) {
		return "", errors.New("context_summary_channel_selection_changed")
	}
	return intent.model, nil
}
