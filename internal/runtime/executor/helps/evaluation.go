package helps

import (
	"context"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/usage"
	"github.com/tidwall/sjson"
)

// ApplyEvaluationParameters is the last authority for evaluated Codex payloads,
// after client translation and administrator payload rules have both run.
func ApplyEvaluationParameters(ctx context.Context, body []byte) []byte {
	p, ok := usage.EvaluationParametersFromContext(ctx)
	if !ok {
		return body
	}
	body, _ = sjson.SetBytes(body, "model", p.Model)
	body, _ = sjson.SetBytes(body, "reasoning.effort", p.Reasoning)
	return body
}
