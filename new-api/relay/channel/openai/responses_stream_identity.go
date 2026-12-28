package openai

import (
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/types"
)

// responsesStreamIdentityGuard keeps one physical Responses attempt from
// mixing response/output-item identities. A replacement attempt is started by
// the controller and therefore gets a fresh guard; seeing a second identity
// inside one provider stream means the reset boundary was lost.
type responsesStreamIdentityGuard struct {
	created    bool
	responseID string
	itemsByPos map[int]string
	callsByPos map[int]string
}

func (g *responsesStreamIdentityGuard) observe(event dto.ResponsesStreamResponse) *types.NewAPIError {
	if g.itemsByPos == nil {
		g.itemsByPos = make(map[int]string)
		g.callsByPos = make(map[int]string)
	}
	if event.Type == "response.created" {
		if g.created {
			return g.conflict("response.created repeated within one stream")
		}
		g.created = true
	}
	if event.Response != nil {
		if event.Response.ID != "" {
			if g.responseID != "" && g.responseID != event.Response.ID {
				return g.conflict("response id changed within one stream")
			}
			g.responseID = event.Response.ID
		}
	}

	if event.OutputIndex != nil && event.ItemID != "" {
		if err := g.bind(*event.OutputIndex, event.ItemID, ""); err != nil {
			return err
		}
	}
	if event.OutputIndex != nil && event.Item != nil {
		if err := g.bind(*event.OutputIndex, event.Item.ID, event.Item.CallId); err != nil {
			return err
		}
	}
	if event.Response != nil && len(event.Response.Output) > 0 {
		for index, item := range event.Response.Output {
			if item.ID == "" && item.CallId == "" {
				continue
			}
			if err := g.bind(index, item.ID, item.CallId); err != nil {
				return err
			}
		}
	}
	return nil
}

func (g *responsesStreamIdentityGuard) bind(index int, itemID, callID string) *types.NewAPIError {
	if itemID != "" {
		if previous := g.itemsByPos[index]; previous != "" && previous != itemID {
			return g.conflict(fmt.Sprintf("output index %d changed item id", index))
		}
		g.itemsByPos[index] = itemID
	}
	if callID != "" {
		if previous := g.callsByPos[index]; previous != "" && previous != callID {
			return g.conflict(fmt.Sprintf("output index %d changed call id", index))
		}
		g.callsByPos[index] = callID
	}
	return nil
}

func (g *responsesStreamIdentityGuard) conflict(reason string) *types.NewAPIError {
	return types.WithOpenAIError(types.OpenAIError{
		Type:    "upstream_protocol_error",
		Code:    "upstream_response_identity_conflict",
		Message: reason,
	}, http.StatusBadGateway)
}

func responsesIdentityFailureEvent(ctx *responsesFailureContext, apiErr *types.NewAPIError) []byte {
	if apiErr == nil {
		return nil
	}
	payload, err := common.Marshal(map[string]any{
		"type":  "error",
		"error": apiErr.ToOpenAIError(),
	})
	if err != nil {
		return nil
	}
	failed, err := ctx.failedEvent(payload)
	if err != nil {
		return nil
	}
	return failed
}
