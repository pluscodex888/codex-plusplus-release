package responsescompat

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
	"strconv"
)

// ProjectSystemRolesForGPT changes only the target role; instruction text stays raw.
func ProjectSystemRolesForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	validated := false
	for i, item := range gjson.GetBytes(body, "input").Array() {
		if (item.Get("type").String() != "message" && item.Get("type").Exists()) || item.Get("role").String() != "system" {
			continue
		}
		if !validated {
			if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
				return nil, err
			}
			validated = true
		}
		var err error
		body, err = sjson.SetBytes(body, "input."+strconv.Itoa(i)+".role", "developer")
		if err != nil {
			return nil, err
		}
	}
	return body, nil
}
