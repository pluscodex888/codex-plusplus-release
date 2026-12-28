package responsescompat

import (
	"bytes"
	"github.com/QuantumNous/new-api/common"
)

// ProjectHistoryForGPT is the shared direct/compact destination conversion.
// Tool identity auditing remains in the existing normalizeResponsesToolIDs boundary.
func ProjectHistoryForGPT(body []byte, models ...string) ([]byte, error) {
	if responsesHistoryTargetFamily(models) != "gpt" {
		return body, nil
	}
	var err error
	body, err = ProjectExecHistoryForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, err = ProjectSystemRolesForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, err = ProjectPlaintextReasoningForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	beforeFiles := body
	body, err = ProjectTextFilesForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(beforeFiles, body) {
		if err := common.ValidateJSONNoDuplicateObjectKeys(beforeFiles); err != nil {
			return nil, err
		}
	}
	body, err = ProjectCustomImagesForGPT(body, models...)
	if err != nil {
		return nil, err
	}
	body, _, err = ProjectLegacyCustomItemIDs(body)
	return body, err
}
