package controller

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const answerInternalSignatureTolerance = 5 * time.Minute

var answerInternalLocalNonces = struct {
	sync.Mutex
	items map[string]time.Time
}{items: make(map[string]time.Time)}

type answerProvisionDefaultTokenRequest struct {
	ExternalUserID string `json:"external_user_id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
	Email          string `json:"email"`
	Status         int    `json:"status"`
	Role           int    `json:"role"`
	Group          string `json:"group"`
	UserQuota      int    `json:"user_quota"`
	TokenName      string `json:"token_name"`
	TokenQuota     int    `json:"token_quota"`
	TokenUnlimited bool   `json:"token_unlimited"`
	ClientIP       string `json:"client_ip"`
}

type answerRelayBalanceRequest answerProvisionDefaultTokenRequest

type answerWelfareCreditRequest struct {
	ExternalUserID string `json:"external_user_id"`
	Username       string `json:"username"`
	DisplayName    string `json:"display_name"`
	Email          string `json:"email"`
	Status         int    `json:"status"`
	Role           int    `json:"role"`
	Group          string `json:"group"`
	TokenName      string `json:"token_name"`
	TokenQuota     int    `json:"token_quota"`
	TokenUnlimited bool   `json:"token_unlimited"`
	BizKey         string `json:"biz_key"`
	Quota          int    `json:"quota"`
	WelfareAmount  int64  `json:"welfare_amount"`
	Description    string `json:"description"`
	ClientIP       string `json:"client_ip"`
}

type answerWelfareLedgerRequest struct {
	answerProvisionDefaultTokenRequest
	Page     int `json:"page"`
	PageSize int `json:"page_size"`
}

type answerWelfareRedemptionRequest struct {
	answerProvisionDefaultTokenRequest
	Code string `json:"code"`
}

func AnswerProvisionDefaultToken(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, 64*1024))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}

	req := answerProvisionDefaultTokenRequest{}
	if err := common.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}

	credential, err := model.EnsureAnswerProvisionDefaultCredential(model.AnswerProvisionInput{
		ExternalUserID: req.ExternalUserID,
		Username:       req.Username,
		DisplayName:    req.DisplayName,
		Email:          req.Email,
		Status:         req.Status,
		Role:           req.Role,
		Group:          req.Group,
		UserQuota:      req.UserQuota,
		TokenName:      req.TokenName,
		TokenQuota:     req.TokenQuota,
		TokenUnlimited: req.TokenUnlimited,
		ClientIP:       answerProvisionClientIP(req.ClientIP, c),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": credential})
}

func AnswerRelayBalance(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}

	req := answerRelayBalanceRequest{}
	if err := common.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	balance, err := model.GetAnswerRelayBalance(model.AnswerProvisionInput{
		ExternalUserID: req.ExternalUserID,
		Username:       req.Username,
		DisplayName:    req.DisplayName,
		Email:          req.Email,
		Status:         req.Status,
		Role:           req.Role,
		Group:          req.Group,
		TokenName:      req.TokenName,
		TokenQuota:     req.TokenQuota,
		TokenUnlimited: req.TokenUnlimited,
		ClientIP:       answerProvisionClientIP(req.ClientIP, c),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": balance})
}

func AnswerWelfareCredit(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}

	req := answerWelfareCreditRequest{}
	if err := common.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	balance, err := model.CreditAnswerWelfareQuota(model.AnswerWelfareCreditInput{
		Provision: model.AnswerProvisionInput{
			ExternalUserID: req.ExternalUserID,
			Username:       req.Username,
			DisplayName:    req.DisplayName,
			Email:          req.Email,
			Status:         req.Status,
			Role:           req.Role,
			Group:          req.Group,
			TokenName:      req.TokenName,
			TokenQuota:     req.TokenQuota,
			TokenUnlimited: req.TokenUnlimited,
			ClientIP:       answerProvisionClientIP(req.ClientIP, c),
		},
		BizKey:        req.BizKey,
		Quota:         req.Quota,
		WelfareAmount: req.WelfareAmount,
		Description:   req.Description,
		CallerIP:      c.ClientIP(),
	})
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": balance})
}

func AnswerWelfareRedeem(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}
	req := answerWelfareRedemptionRequest{}
	if err := common.Unmarshal(body, &req); err != nil || strings.TrimSpace(req.Code) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	result, err := model.RedeemAnswerWelfareCode(model.AnswerWelfareRedemptionInput{
		Provision: model.AnswerProvisionInput{
			ExternalUserID: req.ExternalUserID,
			Username:       req.Username,
			DisplayName:    req.DisplayName,
			Email:          req.Email,
			Status:         req.Status,
			Role:           req.Role,
			Group:          req.Group,
			TokenName:      req.TokenName,
			TokenQuota:     req.TokenQuota,
			TokenUnlimited: req.TokenUnlimited,
			ClientIP:       answerProvisionClientIP(req.ClientIP, c),
		},
		Code: req.Code,
	})
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": result})
}

func AnswerWelfareLedgers(c *gin.Context) {
	body, err := readAnswerInternalBody(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "failed to read request body"})
		return
	}
	if !verifyAnswerInternalSignature(c, body) {
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "message": "invalid internal signature"})
		return
	}
	req := answerWelfareLedgerRequest{}
	if err := common.Unmarshal(body, &req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid request body"})
		return
	}
	result, err := model.GetAnswerWelfareLedgers(model.AnswerProvisionInput{
		ExternalUserID: req.ExternalUserID,
		Username:       req.Username,
		DisplayName:    req.DisplayName,
		Email:          req.Email,
		Status:         req.Status,
		Role:           req.Role,
		Group:          req.Group,
		TokenName:      req.TokenName,
		TokenQuota:     req.TokenQuota,
		TokenUnlimited: req.TokenUnlimited,
		ClientIP:       answerProvisionClientIP(req.ClientIP, c),
	}, req.Page, req.PageSize)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": result})
}

func readAnswerInternalBody(c *gin.Context) ([]byte, error) {
	return io.ReadAll(io.LimitReader(c.Request.Body, 64*1024))
}

func answerProvisionClientIP(raw string, c *gin.Context) string {
	if ip := strings.TrimSpace(raw); ip != "" {
		return ip
	}
	return ""
}

func verifyAnswerInternalSignature(c *gin.Context, body []byte) bool {
	secret := answerInternalSecret()
	if secret == "" {
		return false
	}
	timestamp := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Timestamp"))
	nonce := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Nonce"))
	signature := strings.TrimSpace(c.GetHeader("X-Answer-Internal-Signature"))
	if timestamp == "" || nonce == "" || signature == "" {
		return false
	}
	unix, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return false
	}
	if delta := time.Since(time.Unix(unix, 0)); delta > answerInternalSignatureTolerance || delta < -answerInternalSignatureTolerance {
		return false
	}
	expected := answerInternalSignature(c.Request.Method, c.Request.URL.Path, timestamp, nonce, body, secret)
	if !hmac.Equal([]byte(expected), []byte(signature)) {
		return false
	}
	nonceDigest := sha256.Sum256([]byte(timestamp + ":" + nonce))
	nonceKey := hex.EncodeToString(nonceDigest[:])
	if common.RedisEnabled && common.RDB != nil {
		used, err := common.RDB.SetNX(c, "answer:internal:nonce:"+nonceKey, "1", answerInternalSignatureTolerance).Result()
		if err == nil {
			return used
		}
	}
	return useAnswerInternalLocalNonce(nonceKey, time.Now())
}

func useAnswerInternalLocalNonce(key string, now time.Time) bool {
	answerInternalLocalNonces.Lock()
	defer answerInternalLocalNonces.Unlock()
	for nonceKey, expiresAt := range answerInternalLocalNonces.items {
		if !expiresAt.After(now) {
			delete(answerInternalLocalNonces.items, nonceKey)
		}
	}
	if expiresAt, exists := answerInternalLocalNonces.items[key]; exists && expiresAt.After(now) {
		return false
	}
	answerInternalLocalNonces.items[key] = now.Add(answerInternalSignatureTolerance)
	return true
}

func answerInternalSecret() string {
	for _, key := range []string{
		"ANSWER_INTERNAL_PROVISION_SECRET",
		"ANSWER_RELAY_PROVISION_SECRET",
		"NEW_API_ANSWER_INTERNAL_SECRET",
	} {
		if value := strings.TrimSpace(os.Getenv(key)); value != "" {
			return value
		}
	}
	return ""
}

func answerInternalSignature(method string, path string, timestamp string, nonce string, body []byte, secret string) string {
	bodySum := sha256.Sum256(body)
	payload := fmt.Sprintf("%s\n%s\n%s\n%s\n%s", method, path, timestamp, nonce, hex.EncodeToString(bodySum[:]))
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
