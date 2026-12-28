package dto

import (
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/pkg/contextcompact"
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"
)

type OpenAIResponsesCompactionRequest struct {
	Model              string          `json:"model"`
	Input              json.RawMessage `json:"input,omitempty"`
	Instructions       json.RawMessage `json:"instructions,omitempty"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
	// Internal plan budget, never accepted from or forwarded to a provider.
	SummaryOutputBudget *uint `json:"-"`
}

func (r *OpenAIResponsesCompactionRequest) GetTokenCountMeta() *types.TokenCountMeta {
	var parts []string
	if len(r.Instructions) > 0 {
		parts = append(parts, string(r.Instructions))
	}
	if len(r.Input) > 0 {
		parts = append(parts, string(r.Input))
	}
	meta := &types.TokenCountMeta{
		CombineText: strings.Join(parts, "\n"),
	}
	if contextcompact.SupportsModel(r.Model) || r.SummaryOutputBudget != nil {
		meta.MaxTokens = 4096
		if r.SummaryOutputBudget != nil {
			meta.MaxTokens = int(*r.SummaryOutputBudget)
		}
	}
	return meta
}

func (r *OpenAIResponsesCompactionRequest) IsStream(c *gin.Context) bool {
	return false
}

func (r *OpenAIResponsesCompactionRequest) SetModelName(modelName string) {
	if modelName != "" {
		r.Model = modelName
	}
}
