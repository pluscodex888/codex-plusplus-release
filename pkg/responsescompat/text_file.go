package responsescompat

import "github.com/QuantumNous/new-api/pkg/filecompat"

func ProjectTextFilesForGPT(body []byte, models ...string) ([]byte, error) {
	if !filecompat.IsGPTTarget(models...) {
		return body, nil
	}
	return filecompat.ProjectResponses(body)
}
