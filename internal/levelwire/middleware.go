package levelwire

import (
	"errors"
	"github.com/gin-gonic/gin"
	log "github.com/sirupsen/logrus"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

var replayMu sync.Mutex
var replayNonces = map[string]int64{}

const VerifiedContextKey = "verified_routing_identity"

// Authenticate is run for each data-plane request before trusted metadata is built.
func Authenticate(c *gin.Context) bool {
	if c.GetBool(VerifiedContextKey) {
		return true
	}
	if c.GetHeader(SignatureHeader) == "" {
		if level := c.GetHeader("X-Answer-User-Level"); level == "C" || level == "D" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "USER_LEVEL_SIGNATURE_REQUIRED"})
			return false
		}
		Clear(c.Request.Header)
		return true
	}
	key, err := LoadKey()
	if err == nil {
		err = Verify(c.Request.Header, key, time.Now())
	}
	if err == nil {
		if method := c.GetHeader("X-Answer-Level-Method"); method != "" && (method != c.Request.Method || c.GetHeader("X-Answer-Level-Path") != c.Request.URL.EscapedPath()) {
			err = errors.New("routing identity target mismatch")
		}
	}
	if err == nil {
		timestamp, _ := strconv.ParseInt(c.GetHeader(TimestampHeader), 10, 64)
		nonce := c.GetHeader(NonceHeader)
		accepted := false
		if consumer, exists := c.Get("routing_nonce_consumer"); exists {
			accepted = consumer.(func(string, int64) bool)(nonce, timestamp+61)
		} else {
			replayMu.Lock()
			for key, expiry := range replayNonces {
				if expiry < time.Now().Unix() {
					delete(replayNonces, key)
				}
			}
			_, exists := replayNonces[nonce]
			if !exists {
				replayNonces[nonce] = timestamp + 61
				accepted = true
			}
			replayMu.Unlock()
		}
		if !accepted {
			err = errors.New("routing identity replay or nonce store unavailable")
		}
	}
	if err != nil {
		log.WithField("reason", err.Error()).Warn("user_level_assertion_rejected")
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "USER_LEVEL_SIGNATURE_INVALID"})
		return false
	}
	level := strings.TrimSpace(c.GetHeader("X-Answer-User-Level"))
	if level != "A" && level != "C" && level != "D" {
		log.Warn("unknown_user_level_fallback")
		c.Request.Header.Set("X-Answer-User-Level", "A")
	}
	computed, err := strconv.ParseInt(c.GetHeader("X-Answer-User-Level-Computed-At"), 10, 64)
	expired := err != nil || computed > time.Now().Unix()+60 || time.Now().Unix()-computed > 26*3600 || c.GetHeader("X-Answer-User-Level-Expired") == "true"
	c.Set("routing_level_expired", expired)
	if expired {
		c.Request.Header.Set("X-Answer-User-Level", "A")
		c.Header("X-Answer-Routing-Reason", "USER_LEVEL_SNAPSHOT_EXPIRED")
	}
	c.Set(VerifiedContextKey, true)
	return true
}
