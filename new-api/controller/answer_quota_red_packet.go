package controller

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const answerQuotaRedPacketAudience = "answer-quota-red-packet-v1"

type answerQuotaRedPacketCreditRequest struct {
	ExternalUserID string `json:"external_user_id"`
	RelayUserID    int    `json:"relay_user_id"`
	SourceType     string `json:"source_type"`
	SourceKey      string `json:"source_key"`
	Quota          int    `json:"quota"`
	TTLSeconds     int64  `json:"ttl_seconds"`
}

type answerQuotaRedPacketBalanceBatchRequest struct {
	ExternalUserIDs []string `json:"external_user_ids"`
}

func AnswerQuotaRedPacketCredit(c *gin.Context) {
	body, ok := readAndVerifyAnswerQuotaRedPacket(c)
	if !ok {
		return
	}
	var req answerQuotaRedPacketCreditRequest
	if !decodeStrictAnswerQuotaRedPacket(body, &req) ||
		req.SourceType != model.QuotaRedPacketSourceType {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid_request"})
		return
	}
	ledger, err := model.CreditAnswerQuotaRedPacket(model.AnswerQuotaRedPacketCreditInput{
		ExternalUserID: req.ExternalUserID, RelayUserID: req.RelayUserID,
		SourceKey: req.SourceKey, Quota: req.Quota, TTLSeconds: req.TTLSeconds,
	})
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"success": true, "data": ledger})
	case errors.Is(err, model.ErrQuotaRedPacketIdempotencyConflict):
		c.JSON(http.StatusConflict, gin.H{"success": false, "error": "idempotency_conflict"})
	case errors.Is(err, model.ErrQuotaRedPacketInvalid):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "credit_rejected"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "temporarily_unavailable"})
	}
}

func AnswerQuotaRedPacketBalanceBatch(c *gin.Context) {
	body, ok := readAndVerifyAnswerQuotaRedPacket(c)
	if !ok {
		return
	}
	var req answerQuotaRedPacketBalanceBatchRequest
	if !decodeStrictAnswerQuotaRedPacket(body, &req) ||
		len(req.ExternalUserIDs) == 0 || len(req.ExternalUserIDs) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid_request"})
		return
	}
	items, err := model.GetAnswerQuotaRedPacketBalances(req.ExternalUserIDs)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "temporarily_unavailable"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{"items": items}})
}

func AnswerQuotaRedPacketLedger(c *gin.Context) {
	body, ok := readAndVerifyAnswerQuotaRedPacket(c)
	if !ok {
		return
	}
	if len(body) != 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid_request"})
		return
	}
	ledger, err := model.GetAnswerQuotaRedPacketLedger(c.Param("source_key"))
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"success": true, "data": ledger})
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "error": "not_found"})
	default:
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "temporarily_unavailable"})
	}
}

func readAndVerifyAnswerQuotaRedPacket(c *gin.Context) ([]byte, bool) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 256*1024))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "error": "invalid_request"})
		return nil, false
	}
	if !verifyAnswerQuotaRedPacketSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "error": "invalid_internal_signature"})
		return nil, false
	}
	return body, true
}

func decodeStrictAnswerQuotaRedPacket(body []byte, target any) bool {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if decoder.Decode(target) != nil {
		return false
	}
	return decoder.Decode(&struct{}{}) == io.EOF
}

func verifyAnswerQuotaRedPacketSignature(c *gin.Context, body []byte) bool {
	secret := answerInternalSecret()
	timestamp := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Timestamp"))
	nonce := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Nonce"))
	audience := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Audience"))
	signature := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Signature"))
	if secret == "" || timestamp == "" || nonce == "" || signature == "" ||
		audience != answerQuotaRedPacketAudience {
		return false
	}
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	if delta := time.Since(time.Unix(unix, 0)); delta > answerInternalSignatureTolerance ||
		delta < -answerInternalSignatureTolerance {
		return false
	}
	expected := answerQuotaRedPacketSignature(
		c.Request.Method, c.Request.URL.Path, timestamp, nonce, audience, body, secret,
	)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return false
	}
	nonceDigest := sha256.Sum256([]byte(audience + ":" + timestamp + ":" + nonce))
	nonceKey := hex.EncodeToString(nonceDigest[:])
	if common.RedisEnabled {
		if common.RDB == nil {
			return false
		}
		used, redisErr := common.RDB.SetNX(
			c, "answer:quota-red-packet:nonce:"+nonceKey, "1", answerInternalSignatureTolerance,
		).Result()
		if redisErr != nil {
			return false
		}
		return used
	}
	return useAnswerInternalLocalNonce("quota-red-packet:"+nonceKey, time.Now())
}

func answerQuotaRedPacketSignature(
	method, path, timestamp, nonce, audience string,
	body []byte,
	secret string,
) string {
	bodySum := sha256.Sum256(body)
	payload := fmt.Sprintf(
		"%s\n%s\n%s\n%s\n%s\n%s",
		method, path, timestamp, nonce, audience, hex.EncodeToString(bodySum[:]),
	)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
