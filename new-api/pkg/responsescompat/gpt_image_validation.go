package responsescompat

import "github.com/QuantumNous/new-api/common"

func validateImageProjectionJSON(body []byte) error {
	return common.ValidateJSONNoDuplicateObjectKeys(body)
}
