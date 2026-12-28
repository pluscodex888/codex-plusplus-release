package relayclient

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strconv"
)

const maxTeamReadResponseBytes = 1 << 20

var ErrTeamReadResponseTooLarge = errors.New("team read response exceeds transport budget")

// TeamRead is a fixed read-only transport allowlist. Authorization and team
// ownership remain in New API; no caller URL, identity or credential is used.
// Unlike the model JSON helper it preserves non-2xx status and body verbatim.
func (c *Client) TeamRead(ctx context.Context, baseURL, apiKey, resource string, teamID uint64) (int, []byte, error) {
	path, ok := teamReadPath(resource, teamID)
	if !ok {
		return 0, nil, errors.New("invalid team read resource")
	}
	request, err := c.request(ctx, http.MethodGet, relayAPIEndpoint(baseURL, path), apiKey, nil)
	if err != nil {
		return 0, nil, err
	}
	request.Header.Set("Accept", "application/json")
	response, err := c.httpClient.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxTeamReadResponseBytes+1))
	if err != nil {
		return 0, nil, err
	}
	if len(body) > maxTeamReadResponseBytes {
		return 0, nil, ErrTeamReadResponseTooLarge
	}
	return response.StatusCode, body, nil
}

func teamReadPath(resource string, teamID uint64) (string, bool) {
	const base = "team/bridge/v1/"
	switch resource {
	case "capabilities", "instances":
		return base + resource, teamID == 0
	case "instance":
		if teamID == 0 || teamID > math.MaxInt64 {
			return "", false
		}
		return base + "instances/" + strconv.FormatUint(teamID, 10), true
	default:
		return "", false
	}
}
