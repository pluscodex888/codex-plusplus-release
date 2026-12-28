package middleware

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Installed after real TokenAuth and before distribution/audit. Ordinary
// requests retain their exact cached body and the existing Relay behavior.
func TeamRoleRelay() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method != http.MethodPost || (c.Request.URL.Path != "/v1/responses" && c.Request.URL.Path != "/v1/images/generations" && c.Request.URL.Path != "/v1/images/edits" && c.ContentType() != "application/json") {
			c.Next()
			return
		}
		storage, err := common.GetBodyStorage(c)
		if err != nil {
			rejectUnreadTeamModelBody(c, err)
			return
		}
		raw, err := storage.Bytes()
		if err != nil {
			rejectUnreadTeamModelBody(c, err)
			return
		}
		raw, err = consumeGLMOfficialRoute(c, raw)
		if err != nil {
			rejectGLMOfficialRouteError(c, err)
			return
		}
		if !service.HasTeamRoleRelayMetadata(raw) {
			c.Next()
			return
		}
		meta, sanitized, decodeErr := service.DecodeTeamRoleRelayMetadata(raw)
		// Destroy every reusable raw-body cache, including a possible disk spool,
		// before rejecting or entering any request audit/conversion logger.
		if len(sanitized) == 0 {
			sanitized = []byte(`{}`)
		}
		if err = replaceTeamRoleBody(c, sanitized); err != nil {
			teamRoleRelayError(c, err)
			return
		}
		if decodeErr != nil {
			teamRoleRelayError(c, decodeErr)
			return
		}
		imagePath := c.Request.URL.Path == "/v1/images/generations" || c.Request.URL.Path == "/v1/images/edits"
		if c.Request.URL.Path != "/v1/responses" && !imagePath {
			teamRoleRelayError(c, &dto.TeamProtocolError{Code: "team_model_protocol_required", Message: "team role grants require the Responses endpoint", HTTPStatus: 400})
			return
		}
		if !common.GetEnvOrDefaultBool("TEAM_EXECUTION_ENABLED", false) || !common.GetEnvOrDefaultBool("TEAM_ROLE_RELAY_ENABLED", false) {
			teamRoleRelayError(c, &dto.TeamProtocolError{Code: "team_execution_disabled", Message: "team role execution is disabled", HTTPStatus: 503})
			return
		}
		owner := service.TeamOwner{UserID: c.GetInt("id"), AnswerUserID: common.GetContextKeyString(c, constant.ContextKeyAnswerUserID)}
		s := service.TeamRunService{DB: model.DB}
		authorized, err := s.AuthorizeRoleRelay(c.Request.Context(), owner, meta, sanitized)
		if err != nil {
			teamRoleRelayError(c, err)
			return
		}
		if err = service.ValidateTeamModelToken(c, authorized.Task.Model); err != nil {
			teamRoleRelayError(c, err)
			return
		}
		if err = replaceTeamRoleBody(c, authorized.Request); err != nil {
			teamRoleRelayError(c, err)
			return
		}
		observer := &service.TeamRoleRelay{Service: s, Authorization: authorized}
		ctx, release := service.RegisterTeamAuthorizedRoleRelayRequest(c.Request.Context(), observer)
		defer release()
		c.Request = c.Request.WithContext(service.WithTeamRoleRelay(ctx, observer))
		// Stable financial identity contains no bearer or grant token. The
		// durable claim prevents a retry from pre-consuming under this ID again.
		identity, _ := common.Marshal([]any{owner.UserID, owner.AnswerUserID, meta.RunID, meta.ModelStepIdempotencyKey})
		c.Set(common.RequestIdKey, "team-role-"+service.TeamBytesDigest(identity))
		writer := &teamRoleResponseWriter{ResponseWriter: c.Writer, observer: observer, stream: authorized.Stream, image: authorized.Task.RoleKey == model.TeamRoleArt}
		c.Writer = writer
		defer func() {
			if !authorized.Stream && writer.Status() >= 200 && writer.Status() < 300 && !writer.overflow {
				if writer.image {
					observer.ObserveImageResponse(writer.body)
				} else {
					observer.ObserveResponse(writer.body)
				}
			}
			finishCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := observer.Finish(finishCtx); err != nil {
				common.SysError("team model observer reconciliation failed step=" + observer.Step.ID)
			}
		}()
		c.Next()
	}
}

func rejectUnreadTeamModelBody(c *gin.Context, err error) {
	// Before the body is available there is no trusted team marker. Keep the
	// existing getModelFromRequest -> Distribute read-error contract.
	message := i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": err.Error()})
	abortWithOpenAiMessage(c, http.StatusBadRequest, i18n.T(c, i18n.MsgDistributorInvalidRequest, map[string]any{"Error": message}))
}

func replaceTeamRoleBody(c *gin.Context, raw []byte) error {
	common.CleanupBodyStorage(c)
	c.Set(common.KeyRequestBody, nil)
	c.Set(gin.BodyBytesKey, nil)
	storage, err := common.CreateBodyStorage(raw)
	if err != nil {
		return err
	}
	c.Set(common.KeyBodyStorage, storage)
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	c.Request.ContentLength = int64(len(raw))
	return nil
}

func teamRoleRelayError(c *gin.Context, err error) {
	var protocol *dto.TeamProtocolError
	if !errors.As(err, &protocol) {
		protocol = &dto.TeamProtocolError{Code: "team_state_unavailable", Message: "team execution state is unavailable", HTTPStatus: 503}
	}
	c.Header("X-Should-Retry", "false")
	c.AbortWithStatusJSON(protocol.HTTPStatus, gin.H{"error": gin.H{"code": protocol.Code, "message": protocol.Message, "request_id": c.GetString(common.RequestIdKey), "retryable": false}})
}

// The observer forwards every byte unchanged, including tool arguments and
// outputs. Its bounded frame buffer is evidence storage, not a history cache.
type teamRoleResponseWriter struct {
	gin.ResponseWriter
	observer      *service.TeamRoleRelay
	stream        bool
	body          []byte
	line          []byte
	data          []byte
	overflow      bool
	frameOverflow bool
	image         bool
	imageComplete []byte
	imageDone     bool
}

func (w *teamRoleResponseWriter) Write(raw []byte) (int, error) {
	if w.stream {
		w.observeSSE(raw)
	} else if !w.overflow {
		if len(w.body)+len(raw) > dto.TeamContextByteBudget {
			w.overflow = true
			w.body = nil
		} else {
			w.body = append(w.body, raw...)
		}
	}
	return w.ResponseWriter.Write(raw)
}
func (w *teamRoleResponseWriter) WriteString(raw string) (int, error) { return w.Write([]byte(raw)) }
func (w *teamRoleResponseWriter) observeSSE(raw []byte) {
	for len(raw) > 0 {
		end := bytes.IndexByte(raw, '\n')
		if end < 0 {
			end = len(raw)
		}
		if !w.frameOverflow {
			if len(w.line)+len(w.data)+end > dto.TeamContextByteBudget {
				w.frameOverflow = true
				w.line = nil
				w.data = nil
				w.observer.ObserveResponse(nil)
			} else {
				w.line = append(w.line, raw[:end]...)
			}
		}
		if end == len(raw) {
			return
		}
		raw = raw[end+1:]
		line := strings.TrimSuffix(string(w.line), "\r")
		w.line = nil
		if line == "" {
			if !w.frameOverflow {
				kind := gjson.GetBytes(w.data, "type").String()
				if kind == "response.completed" {
					w.observer.ObserveResponse([]byte(gjson.GetBytes(w.data, "response").Raw))
				} else if w.image && kind == "image_generation.completed" {
					w.imageComplete = append(w.imageComplete[:0], w.data...)
				} else if w.image && string(bytes.TrimSpace(w.data)) == "[DONE]" && len(w.imageComplete) > 0 {
					w.observer.ObserveImageResponse(w.imageComplete)
					w.imageDone = true
				}
			}
			w.data = nil
			w.frameOverflow = false
			continue
		}
		if !w.frameOverflow && strings.HasPrefix(line, "data:") {
			data := strings.TrimPrefix(line, "data:")
			data = strings.TrimPrefix(data, " ")
			if len(w.data) > 0 {
				w.data = append(w.data, '\n')
			}
			w.data = append(w.data, data...)
		}
	}
}
