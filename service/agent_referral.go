package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const agentReferralPath = "/api/internal/v1/referrals/profile"

type AgentReferralProfile struct {
	AccountID       string `json:"account_id"`
	AgentCode       string `json:"agent_code"`
	ShareURL        string `json:"share_url"`
	InviteCount     int    `json:"invite_count"`
	ParentAccountID string `json:"parent_account_id"`
	BindingID       string `json:"binding_id"`
	BoundAt         int64  `json:"bound_at"`
}

func GetAgentReferralProfile(ctx context.Context, userID int) (*AgentReferralProfile, error) {
	user, err := model.GetUserById(userID, false)
	if err != nil {
		return nil, err
	}
	accountID := model.AgentReferralAccountID(user)
	config, enabled, err := agentRedemptionBindingConfigFromEnvironment()
	if err != nil {
		return nil, err
	}
	if !enabled {
		return nil, errors.New("agent referral connection is unavailable")
	}
	return fetchAgentReferralProfile(ctx, config, accountID)
}

func fetchAgentReferralProfile(ctx context.Context, config agentRedemptionBindingConfig, accountID string) (*AgentReferralProfile, error) {
	if err := validateAgentRedemptionBindingConfig(&config); err != nil {
		return nil, err
	}
	endpoint, _ := url.Parse(config.Endpoint)
	endpoint.Path = agentReferralPath
	body, err := common.Marshal(map[string]string{"account_id": accountID})
	if err != nil {
		return nil, err
	}
	nonce, err := common.GenerateRandomCharsKey(32)
	if err != nil {
		return nil, err
	}
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	ctx, cancel := context.WithTimeout(ctx, config.Timeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-App-Id", config.AppID)
	request.Header.Set("X-Key-Version", config.KeyVersion)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Nonce", nonce)
	request.Header.Set("X-Signature", signAgentEventRequest(http.MethodPost, agentReferralPath, timestamp, nonce, body, config.HMACKey))
	response, err := agentEventHTTPClient(config.Client, config.Timeout).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	data, err := io.ReadAll(io.LimitReader(response.Body, agentRedemptionBindingBodyLimit+1))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("agent referral endpoint HTTP %d", response.StatusCode)
	}
	var result AgentReferralProfile
	if len(data) > agentRedemptionBindingBodyLimit || common.Unmarshal(data, &result) != nil || result.AccountID != accountID || result.AgentCode == "" || result.InviteCount < 0 {
		return nil, errors.New("agent referral profile identity is invalid")
	}
	if result.ShareURL != "" {
		link, err := url.Parse(result.ShareURL)
		if err != nil || link.Scheme != "https" || link.Host == "" || link.User != nil || link.Fragment != "" || link.Path != "/s/"+result.AgentCode {
			return nil, errors.New("agent referral share URL is invalid")
		}
	}
	if result.ParentAccountID != "" && (strings.TrimSpace(result.ParentAccountID) != result.ParentAccountID || result.ParentAccountID == accountID || result.BindingID == "" || result.BoundAt <= 0) {
		return nil, errors.New("agent referral permanent binding is invalid")
	}
	if result.ParentAccountID == "" && (result.BindingID != "" || result.BoundAt != 0) {
		return nil, errors.New("agent referral binding is incomplete")
	}
	return &result, nil
}
