package server

import "encoding/json"

// This marker cannot authorize model execution. It only narrows retries after
// the connection has already negotiated the team-context protocol.
func teamModelSingleAttempt(body []byte, negotiated bool) bool {
	if !negotiated {
		return false
	}
	var value struct {
		Metadata map[string]json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal(body, &value) != nil {
		return false
	}
	marker, exists := value.Metadata["aiopentool_team"]
	return exists && len(marker) > 0 && string(marker) != "null"
}
