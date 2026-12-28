package controller

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const agentAccountingImportMaximumEnvelopeBytes = 2 * 1024 * 1024

type agentAccountingArtifactRequest struct {
	ContentType     string `json:"content_type"`
	ContentEncoding string `json:"content_encoding"`
	Data            string `json:"data"`
}

func decodeAgentAccountingArtifact(raw json.RawMessage) (model.AgentPaymentReportArtifactInput, error) {
	if len(raw) == 0 || common.ValidateJSONNoDuplicateObjectKeys(raw) != nil {
		return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact is invalid")
	}
	var fields map[string]json.RawMessage
	if err := common.Unmarshal(raw, &fields); err != nil || fields == nil || len(fields) != 3 {
		return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact fields are invalid")
	}
	for _, name := range []string{"content_type", "content_encoding", "data"} {
		if _, ok := fields[name]; !ok {
			return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact fields are invalid")
		}
	}
	var request agentAccountingArtifactRequest
	if err := common.Unmarshal(raw, &request); err != nil {
		return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact field types are invalid")
	}
	contentType := strings.ToLower(strings.TrimSpace(request.ContentType))
	encoding := strings.ToLower(strings.TrimSpace(request.ContentEncoding))
	if encoding != "base64" || request.Data == "" || strings.IndexAny(request.Data, " \t\r\n") >= 0 ||
		base64.StdEncoding.DecodedLen(len(request.Data)) > model.AgentAccountingArtifactMaximumDecodedBytes {
		return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact encoding or size is invalid")
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(request.Data)
	if err != nil || len(decoded) == 0 || len(decoded) > model.AgentAccountingArtifactMaximumDecodedBytes {
		return model.AgentPaymentReportArtifactInput{}, errors.New("accounting artifact base64 is invalid")
	}
	return model.AgentPaymentReportArtifactInput{
		ContentType: contentType, TransportEncoding: encoding, Bytes: decoded,
	}, nil
}
