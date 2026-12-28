package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

type deviceRewardRequest struct {
	DeviceHash string `json:"device_hash"`
	Ticket     string `json:"reward_ticket"`
	Timestamp  int64  `json:"timestamp"`
	Nonce      string `json:"nonce"`
	Signature  string `json:"signature"`
}

type deviceRewardTicket struct {
	Version       int            `json:"v"`
	TicketID      string         `json:"jti"`
	SubjectUserID int            `json:"uid"`
	AttemptID     string         `json:"attempt_id"`
	DeviceCluster string         `json:"device_cluster"`
	Risk          string         `json:"risk"`
	ClientIP      string         `json:"client_ip,omitempty"`
	IssuedAt      int64          `json:"iat"`
	ExpiresAt     int64          `json:"exp"`
	DeviceInfo    map[string]any `json:"device_info,omitempty"`
}

func ClaimDeviceReward(c *gin.Context) {
	attempt := &model.DeviceRewardAttempt{
		RequestId: c.GetString(common.RequestIdKey), UserId: c.GetInt("id"), TokenId: c.GetInt("token_id"),
		Outcome: "processing", GatewayIP: strings.TrimSpace(c.ClientIP()),
	}
	if attempt.RequestId == "" {
		attempt.RequestId = common.NewRequestId()
	}
	if err := model.CreateDeviceRewardAttempt(attempt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "failed to record device reward request"})
		return
	}
	req := deviceRewardRequest{}
	if err := common.DecodeJson(c.Request.Body, &req); err != nil {
		finishDeviceRewardAttempt(c, attempt, http.StatusBadRequest, "rejected", "invalid_request", nil)
		return
	}
	attempt.NonceHash = rewardValueSHA256(req.Nonce)
	if delta := time.Now().Unix() - req.Timestamp; delta > 300 || delta < -300 {
		finishDeviceRewardAttempt(c, attempt, http.StatusUnauthorized, "rejected", "request_expired", nil)
		return
	}
	ticket, err := verifyDeviceRewardTicket(req.Ticket, c.GetInt("id"), time.Now())
	if err != nil {
		finishDeviceRewardAttempt(c, attempt, http.StatusUnauthorized, "rejected", "invalid_ticket", nil)
		return
	}
	if strings.TrimSpace(ticket.ClientIP) == "" {
		// Version 1 tickets did not carry Answer's resolved client address. Keep
		// rolling deployments functional, while version 2 remains the source of
		// truth for the original client IP.
		ticket.ClientIP = strings.TrimSpace(c.ClientIP())
	}
	attempt.AnswerAttemptId = ticket.AttemptID
	attempt.TicketId = ticket.TicketID
	attempt.DeviceHash = ticket.DeviceCluster
	attempt.Risk = ticket.Risk
	attempt.ClientIP = ticket.ClientIP
	if deviceInfo, marshalErr := common.Marshal(ticket.DeviceInfo); marshalErr == nil {
		attempt.DeviceInfo = string(deviceInfo)
	} else {
		finishDeviceRewardAttempt(c, attempt, http.StatusInternalServerError, "failed", "device_info_encode", nil)
		return
	}
	deviceHash := ticket.DeviceCluster
	nonce := strings.TrimSpace(req.Nonce)
	if !strings.EqualFold(strings.TrimSpace(req.DeviceHash), deviceHash) {
		finishDeviceRewardAttempt(c, attempt, http.StatusBadRequest, "rejected", "device_hash_mismatch", nil)
		return
	}
	tokenKey := c.GetString("token_key")
	material := fmt.Sprintf("%d\n%s\n%s", req.Timestamp, nonce, deviceHash)
	signature := strings.ToLower(strings.TrimSpace(req.Signature))
	validSignature := false
	for _, signingKey := range []string{tokenKey, "sk-" + tokenKey} {
		mac := hmac.New(sha256.New, []byte(signingKey))
		_, _ = mac.Write([]byte(material))
		if hmac.Equal([]byte(hex.EncodeToString(mac.Sum(nil))), []byte(signature)) {
			validSignature = true
			break
		}
	}
	if len(deviceHash) != 64 || nonce == "" || !validSignature {
		finishDeviceRewardAttempt(c, attempt, http.StatusUnauthorized, "rejected", "invalid_signature", nil)
		return
	}
	binding, alreadyBound, err := model.BindTrustedDevice(
		c.GetInt("id"), c.GetInt("token_id"), deviceHash, ticket.TicketID,
		ticket.ClientIP, attempt.GatewayIP, attempt.DeviceInfo,
	)
	if err != nil {
		status := http.StatusInternalServerError
		reasonCode := "binding_failed"
		if errors.Is(err, model.ErrDeviceClaimed) {
			status = http.StatusConflict
			reasonCode = "device_claimed"
		}
		finishDeviceRewardAttempt(c, attempt, status, "rejected", reasonCode, nil)
		return
	}
	attempt.BindingRecorded = true
	attempt.DeviceBindingId = binding.Id
	attempt.AlreadyBound = alreadyBound
	grant, alreadyGranted, err := model.GrantDeviceReward(
		c.GetInt("id"), c.GetInt("token_id"), deviceHash, nonce, ticket.TicketID,
		ticket.ClientIP, attempt.GatewayIP, attempt.DeviceInfo,
	)
	if err != nil {
		status := http.StatusBadRequest
		reasonCode := "claim_failed"
		if errors.Is(err, model.ErrRewardDisabled) {
			status = http.StatusForbidden
			reasonCode = "reward_disabled"
		}
		if errors.Is(err, model.ErrRewardReplay) {
			status = http.StatusConflict
			reasonCode = "nonce_replay"
		}
		if errors.Is(err, model.ErrDeviceClaimed) {
			status = http.StatusConflict
			reasonCode = "device_claimed"
		}
		if errors.Is(err, model.ErrRewardDailyLimit) {
			status = http.StatusOK
			reasonCode = "daily_limit"
		}
		if errors.Is(err, model.ErrRewardDisabled) {
			status = http.StatusOK
		}
		if status == http.StatusOK {
			finishDeviceRewardAttempt(c, attempt, status, "binding_recorded", reasonCode, gin.H{
				"binding": binding, "binding_recorded": true, "already_bound": alreadyBound,
				"reward_granted": false, "already_granted": false, "reward_reason": reasonCode,
			})
			return
		}
		finishDeviceRewardAttempt(c, attempt, status, "rejected", reasonCode, nil)
		return
	}
	attempt.RewardGrantId = grant.Id
	attempt.RewardGranted = !alreadyGranted
	attempt.AlreadyGranted = alreadyGranted
	outcome := "reward_granted"
	if alreadyGranted {
		outcome = "already_granted"
	}
	finishDeviceRewardAttempt(c, attempt, http.StatusOK, outcome, "", gin.H{
		// Keep the original response fields at data.* for deployed desktop
		// clients, while also returning the richer idempotency/audit envelope.
		"id": grant.Id, "user_id": grant.UserId, "reward_type": grant.RewardType,
		"device_hash": grant.DeviceHash, "amount": grant.Amount, "quota": grant.Quota,
		"status": grant.Status, "biz_key": grant.BizKey, "ticket_id": grant.TicketId,
		"client_ip": grant.ClientIP, "gateway_ip": grant.GatewayIP,
		"device_info": grant.DeviceInfo, "created_at": grant.CreatedAt,
		"grant": grant, "binding": binding, "reward_granted": !alreadyGranted, "already_granted": alreadyGranted,
		"binding_recorded": true, "already_bound": alreadyBound,
	})
}

func finishDeviceRewardAttempt(c *gin.Context, attempt *model.DeviceRewardAttempt, status int, outcome, reasonCode string, data any) {
	attempt.HTTPStatus = status
	attempt.Outcome = outcome
	attempt.Reason = reasonCode
	if err := model.UpdateDeviceRewardAttempt(attempt); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "failed to finalize device reward audit"})
		return
	}
	if status != http.StatusOK {
		c.JSON(status, gin.H{"success": false, "message": reasonCode})
		return
	}
	c.JSON(status, gin.H{"success": true, "message": "", "data": data})
}

func rewardValueSHA256(value string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(value)))
	return hex.EncodeToString(digest[:])
}

func verifyDeviceRewardTicket(raw string, userID int, now time.Time) (*deviceRewardTicket, error) {
	secret := strings.TrimSpace(os.Getenv("DEVICE_REWARD_TICKET_SECRET"))
	parts := strings.Split(strings.TrimSpace(raw), ".")
	if secret == "" || len(parts) != 2 {
		return nil, errors.New("invalid ticket")
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(parts[0]))
	expected := hex.EncodeToString(mac.Sum(nil))
	if !hmac.Equal([]byte(expected), []byte(strings.ToLower(parts[1]))) {
		return nil, errors.New("invalid ticket signature")
	}
	var ticket deviceRewardTicket
	if err = common.Unmarshal(payload, &ticket); err != nil {
		return nil, err
	}
	if (ticket.Version != 1 && ticket.Version != 2) || ticket.SubjectUserID != userID || ticket.Risk != "trusted" ||
		len(ticket.TicketID) < 24 || len(ticket.DeviceCluster) != 64 || ticket.ExpiresAt < now.Unix() ||
		ticket.IssuedAt > now.Add(time.Minute).Unix() || ticket.ExpiresAt-ticket.IssuedAt > 10*60 {
		return nil, errors.New("invalid ticket claims")
	}
	if ticket.Version == 2 {
		if len(ticket.AttemptID) != 32 || net.ParseIP(strings.TrimSpace(ticket.ClientIP)) == nil {
			return nil, errors.New("invalid ticket audit claims")
		}
		if _, err = hex.DecodeString(ticket.AttemptID); err != nil {
			return nil, err
		}
		ticket.ClientIP = net.ParseIP(strings.TrimSpace(ticket.ClientIP)).String()
	} else {
		ticket.AttemptID = ""
		ticket.ClientIP = ""
	}
	if _, err = hex.DecodeString(ticket.DeviceCluster); err != nil {
		return nil, err
	}
	return &ticket, nil
}

func GetRewardSettings(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"new_user_reward_enabled": common.NewUserRewardEnabled,
		"new_user_reward_amount":  common.NewUserRewardAmount,
		"device_reward_enabled":   common.DeviceRewardEnabled,
		"device_reward_amount":    common.DeviceRewardAmount,
		"daily_limit":             common.RewardDailyLimit,
	}})
}

func GetDeviceRewardIdentity(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"user_id":     c.GetInt("id"),
		"is_admin":    c.GetBool("is_admin"),
		"user_group":  c.GetString("user_group"),
		"token_group": c.GetString("token_group"),
	}})
}

func GetRewardStats(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "30"))
	stats, err := model.GetRewardStats(days)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": stats})
}

func GetRewardGrants(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	startAt, _ := strconv.ParseInt(c.Query("start_at"), 10, 64)
	endAt, _ := strconv.ParseInt(c.Query("end_at"), 10, 64)
	result, err := model.GetRewardGrants(page, pageSize, c.Query("reward_type"), startAt, endAt)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}

func GetDeviceRewardAttempts(c *gin.Context) {
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("page_size", "50"))
	userID, _ := strconv.Atoi(c.Query("user_id"))
	startAt, _ := strconv.ParseInt(c.Query("start_at"), 10, 64)
	endAt, _ := strconv.ParseInt(c.Query("end_at"), 10, 64)
	result, err := model.GetDeviceRewardAttempts(page, pageSize, userID, c.Query("outcome"), c.Query("reason"), startAt, endAt)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
