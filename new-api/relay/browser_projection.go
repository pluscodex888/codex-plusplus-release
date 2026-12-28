package relay

import (
	appconstant "github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/responsescompat"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// projectBrowserForInfo keeps product-only browser guidance on non-Codex
// channels. The official GPT body is projected with the official structural
// form, which removes relay-owned declarations without adding a Codexpp
// marker to tool descriptions.
func projectBrowserForInfo(body []byte, info *relaycommon.RelayInfo) []byte {
	if info != nil && info.ApiType == appconstant.APITypeCodex {
		return responsescompat.ProjectOfficialBrowser(body)
	}
	return responsescompat.ProjectBrowser(body)
}
