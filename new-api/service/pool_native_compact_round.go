package service

import (
	"strings"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
)

// BeginPoolNativeCompactRound reuses authenticated admission, not the parent's
// transaction. A persisted native-cycle invocation supplies the distinct ID.
// It works while the parent is pending, settled, or a verified summary reuse.
// The usual outbound digest, proposal, reserve and signed receipt gates remain
// responsible for dispatch and settlement of this independent transaction.
func BeginPoolNativeCompactRound(parent, next *relaycommon.RelayInfo) (bool, error) {
	if !IsPoolStageRelay(parent) {
		return false, nil
	}
	if next == nil || next == parent || next.Billing != nil || next.Request == nil ||
		next.RequestId == "" || next.RequestId == parent.RequestId || strings.TrimSpace(next.RequestId) != next.RequestId || len(next.RequestId) > 128 ||
		next.UserId != parent.UserId || next.TokenId != parent.TokenId || next.RelayMode != relayconstant.RelayModeResponsesCompact || next.IsStream {
		return true, model.ErrPoolStageConflict
	}
	return beginPoolContextSummaryRound(parent, next, false)
}
