package service

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/levelwire"
	"github.com/gin-gonic/gin"
)

const TimedPoolContextKey = "timed_pool_day"

func PrepareTimedPoolRequest(c *gin.Context) error {
	day, err := model.ActiveTimedPoolPass(common.GetContextKeyInt(c, constant.ContextKeyUserId), time.Now())
	if err != nil {
		return errors.New("timed pool entitlement lookup failed")
	}
	if day != nil {
		c.Set(TimedPoolContextKey, day)
		c.Set("timed_pool_grant", fmt.Sprintf("timed:%d:%d", day.StartsAt, day.EndsAt))
	}
	return nil
}

func TimedPoolChannel(c *gin.Context, modelName string) (*model.Channel, bool, error) {
	value, exists := c.Get(TimedPoolContextKey)
	if !exists {
		return nil, false, nil
	}
	day, ok := value.(*model.TimedPoolDay)
	if !ok || day == nil || time.Now().Unix() < day.StartsAt || time.Now().Unix() >= day.EndsAt {
		return nil, true, errors.New("today's timed pool has closed")
	}
	// Async task adaptors settle later through separate billing paths. Only
	// synchronous CLI protocols are admitted to this free request contract.
	if c.Request == nil || c.Request.Method != http.MethodPost || !timedPoolRequestPath(c.Request.URL.Path) {
		return nil, true, errors.New("request protocol is not supported by the timed pool")
	}
	channel, err := model.GetChannelById(day.ChannelID, true)
	if err != nil || channel.Status != common.ChannelStatusEnabled {
		return nil, true, errors.New("timed pool channel unavailable")
	}
	if err := ValidateTimedPoolChannel(channel); err != nil {
		return nil, true, err
	}
	for _, name := range channel.GetModels() {
		if name == modelName {
			return channel, true, nil
		}
	}
	return nil, true, errors.New("model is not available in today's timed pool")
}

func timedPoolRequestPath(path string) bool {
	switch path {
	case "/v1/chat/completions", "/v1/completions", "/v1/responses", "/v1/responses/compact", "/v1/messages", "/v1/images/generations", "/v1/images/edits", "/pg/chat/completions":
		return true
	default:
		return false
	}
}

func ValidateTimedPoolSigning() error {
	if _, err := levelwire.LoadKey(); err != nil {
		return errors.New("timed pool requires configured signed routing identity")
	}
	return nil
}

func ValidateTimedPoolChannel(channel *model.Channel) error {
	if channel == nil || channel.Type != 1 {
		return errors.New("timed pool requires an OpenAI-compatible CLI channel")
	}
	base := strings.TrimSpace(os.Getenv("CLI_PROXY_API_INTERNAL_URL"))
	if base == "" {
		base = "http://cli-proxy-api:8317"
	}
	want, err := url.Parse(base)
	if err != nil || want.Host == "" || channel == nil || channel.BaseURL == nil {
		return errors.New("CLI pool channel is not configured")
	}
	actual, err := url.Parse(*channel.BaseURL)
	if err != nil || actual.Scheme != want.Scheme || !strings.EqualFold(actual.Host, want.Host) {
		return errors.New("timed pool must use the configured internal CLI channel")
	}
	return nil
}

func StartTimedPoolSchedule() {
	go func() {
		for {
			if err := model.SyncTimedPoolDays(time.Now()); err != nil {
				common.SysError("timed pool daily schedule unavailable: " + err.Error())
			}
			time.Sleep(time.Minute)
		}
	}()
}
