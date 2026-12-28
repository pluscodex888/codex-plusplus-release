package server

import (
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"
)

var errTeamOwnerScope = errors.New("team_owner_scope_invalid")

// Only successful method-80 capabilities are enriched. Ownership comes from
// New API's authenticated UserCache and must match the Answer bootstrap session.
func bindTeamOwnerScope(body []byte, relayBaseURL, answerUserID string) ([]byte, error) {
	var envelope, data map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope["data"], &data) != nil || data == nil {
		return nil, errTeamOwnerScope
	}
	var owner struct {
		AnswerUserID string `json:"answer_user_id"`
		RelayUserID  string `json:"relay_user_id"`
	}
	if json.Unmarshal(data["owner_scope"], &owner) != nil || answerUserID == "" || owner.AnswerUserID != answerUserID || len(answerUserID) > 256 || !utf8.ValidString(answerUserID) || strings.ContainsAny(answerUserID, "\x00\r\n") {
		return nil, errTeamOwnerScope
	}
	relayID, err := strconv.ParseInt(owner.RelayUserID, 10, 64)
	if err != nil || relayID <= 0 || strconv.FormatInt(relayID, 10) != owner.RelayUserID {
		return nil, errTeamOwnerScope
	}
	authority, err := teamRelayAuthority(relayBaseURL)
	if err != nil {
		return nil, err
	}
	scope, _ := json.Marshal(map[string]string{"authority": authority, "answer_user_id": owner.AnswerUserID, "relay_user_id": owner.RelayUserID})
	data["owner_scope"] = scope
	envelope["data"], _ = json.Marshal(data)
	result, err := json.Marshal(envelope)
	if err != nil || len(result) > 1<<20 {
		return nil, errTeamOwnerScope
	}
	return result, nil
}

func teamRelayAuthority(base string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.Opaque != "" {
		return "", errTeamOwnerScope
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "443" && u.Scheme == "https" || port == "80" && u.Scheme == "http" {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	u.Host = host
	u.User = nil
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	u.RawFragment = ""
	u.RawPath = ""
	u.Path = path.Clean("/" + strings.Trim(u.Path, "/"))
	if u.Path == "/" {
		u.Path = ""
	}
	return u.String(), nil
}
