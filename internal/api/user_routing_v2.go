package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/levelwire"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
)

func writeUserRouting(c *gin.Context, data any, err error) {
	status := http.StatusOK
	var failure *auth.RoutingError
	if err != nil {
		failure = auth.RoutingHTTPError(err)
		status = failure.Status
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(status, gin.H{"success": err == nil, "request_id": "req_" + uuid.NewString(), "api_version": "user-routing/v2", "data": data, "error": failure})
}

func decodeUserRouting(body []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return &auth.RoutingError{Status: 400, Code: "INVALID_REQUEST", Message: "Invalid routing request"}
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return &auth.RoutingError{Status: 400, Code: "INVALID_REQUEST", Message: "Expected one JSON object"}
	}
	return nil
}

func (s *Server) userRoutingV2(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, (512<<10)+1))
	if err != nil || len(body) > 512<<10 {
		writeUserRouting(c, nil, &auth.RoutingError{Status: 413, Code: "REQUEST_TOO_LARGE", Message: "Routing request too large"})
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	if err = levelwire.VerifyRequestBinding(c.Request, body); err != nil {
		writeUserRouting(c, nil, &auth.RoutingError{Status: 401, Code: "ROUTING_SIGNATURE_REQUIRED", Message: "Signed routing request required"})
		return
	}
	if !levelwire.Authenticate(c) {
		return
	}
	if !c.GetBool(levelwire.VerifiedContextKey) {
		writeUserRouting(c, nil, &auth.RoutingError{Status: 401, Code: "AUTH_REQUIRED", Message: "Authentication required"})
		return
	}
	if s.handlers == nil || s.handlers.AuthManager == nil {
		writeUserRouting(c, nil, &auth.RoutingError{Status: 503, Code: "ROUTING_STATUS_UNAVAILABLE", Message: "Routing service unavailable", Retryable: true})
		return
	}
	manager := s.handlers.AuthManager
	principal := auth.RoutingPrincipal{UserID: c.GetHeader("X-Answer-User-ID"), Level: c.GetHeader("X-Answer-User-Level"),
		SourceID: c.GetHeader("X-Answer-Routing-Source-ID"), Group: c.GetHeader("X-AIO-Credential-Group"),
		Email: strings.TrimSpace(c.GetHeader("X-Answer-Registered-Email")), SnapshotFresh: !c.GetBool("routing_level_expired")}
	now := time.Now().UTC()
	operation := strings.TrimPrefix(c.Param("operation"), "/")
	if strings.HasPrefix(operation, "admin/") && c.GetHeader("X-Answer-Routing-Admin") != "true" {
		writeUserRouting(c, nil, &auth.RoutingError{Status: 403, Code: "ADMIN_REQUIRED", Message: "Configuration administrator required"})
		return
	}
	switch {
	case operation == "capabilities" && c.Request.Method == http.MethodGet:
		data, err := manager.RoutingCapabilities(principal, now)
		writeUserRouting(c, data, err)
	case operation == "me/level" && c.Request.Method == http.MethodGet:
		data, err := manager.RoutingCapabilities(principal, now)
		if err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		policy, err := manager.UserRoutingPolicyStatus()
		if err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		data["policy"], data["counting_mode"] = policy.EffectivePolicy, "distinct_vip_session"
		data["level"], data["expired"], data["stale"] = principal.Level, !principal.SnapshotFresh, c.GetHeader("X-Answer-User-Level-Stale") == "true"
		data["business_date"], data["input_version"] = c.GetHeader("X-Answer-User-Level-Business-Date"), c.GetHeader("X-Answer-User-Level-Input-Version")
		data["score"], _ = strconv.Atoi(c.GetHeader("X-Answer-User-Level-Score"))
		computed, _ := strconv.ParseInt(c.GetHeader("X-Answer-User-Level-Computed-At"), 10, 64)
		if computed > 0 {
			data["computed_at"] = time.Unix(computed, 0).UTC()
		} else {
			data["computed_at"] = nil
			data["business_date"] = nil
			data["input_version"] = nil
		}
		writeUserRouting(c, data, nil)
	case operation == "channels" && c.Request.Method == http.MethodGet:
		data, err := manager.RoutingCatalog(now)
		writeUserRouting(c, data, err)
	case operation == "sessions/register" && c.Request.Method == http.MethodPost:
		var request auth.RoutingRegistrationRequest
		if err := decodeUserRouting(body, &request); err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		if request.SessionID != c.GetHeader("Session_id") {
			writeUserRouting(c, nil, &auth.RoutingError{Status: 400, Code: "SESSION_ID_MISMATCH", Message: "Session identity mismatch"})
			return
		}
		data, created, err := manager.RegisterRoutingSession(principal, request, now)
		if err == nil && created {
			c.Header("Cache-Control", "no-store")
			c.JSON(201, gin.H{"success": true, "request_id": "req_" + uuid.NewString(), "api_version": "user-routing/v2", "data": data, "error": nil})
			return
		}
		writeUserRouting(c, data, err)
	case operation == "sessions/restore" && c.Request.Method == http.MethodPost:
		var request struct {
			SessionIDs []string `json:"session_ids"`
		}
		if err := decodeUserRouting(body, &request); err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		data, err := manager.RestoreRoutingSessions(principal, request.SessionIDs, now)
		writeUserRouting(c, data, err)
	case operation == "events" && c.Request.Method == http.MethodGet:
		limit := 200
		if value, ok := c.GetQuery("limit"); ok {
			parsed, err := strconv.Atoi(value)
			if err != nil {
				writeUserRouting(c, nil, &auth.RoutingError{Status: 400, Code: "INVALID_EVENT_LIMIT", Message: "Invalid event limit"})
				return
			}
			limit = parsed
		}
		data, err := manager.RoutingEvents(principal, c.Query("cursor"), limit, now)
		writeUserRouting(c, data, err)
	case strings.HasPrefix(operation, "sessions/"):
		parts := strings.Split(operation, "/")
		if len(parts) != 3 || parts[1] != c.GetHeader("Session_id") {
			writeUserRouting(c, nil, &auth.RoutingError{Status: 400, Code: "SESSION_ID_MISMATCH", Message: "Session identity mismatch"})
			return
		}
		if parts[2] == "options" && c.Request.Method == http.MethodGet {
			data, err := manager.RoutingSessionOptionsContext(c.Request.Context(), principal, parts[1], now)
			writeUserRouting(c, data, err)
			return
		}
		if parts[2] == "status" && c.Request.Method == http.MethodGet {
			data, err := manager.SessionChannelStatusContext(c.Request.Context(), principal, parts[1], now)
			writeUserRouting(c, data, err)
			return
		}
		if parts[2] == "entries" && c.Request.Method == http.MethodPost {
			var request auth.RoutingAdmissionRequest
			if err := decodeUserRouting(body, &request); err != nil {
				writeUserRouting(c, nil, err)
				return
			}
			data, err := manager.EnterSessionChannel(principal, parts[1], c.GetHeader("Idempotency-Key"), request, now)
			writeUserRouting(c, data, err)
			return
		}
		if parts[2] == "admissions" && c.Request.Method == http.MethodPost {
			var request auth.RoutingAdmissionRequest
			if err := decodeUserRouting(body, &request); err != nil {
				writeUserRouting(c, nil, err)
				return
			}
			data, err := manager.AdmitRoutingSession(principal, parts[1], c.GetHeader("Idempotency-Key"), request, now)
			writeUserRouting(c, data, err)
			return
		}
		writeUserRouting(c, nil, &auth.RoutingError{Status: 404, Code: "ROUTING_OPERATION_NOT_FOUND", Message: "Unknown routing operation"})
	case operation == "admin/policy" && c.Request.Method == http.MethodGet:
		data, err := manager.UserRoutingPolicyStatus()
		writeUserRouting(c, data, err)
	case operation == "admin/policy" && c.Request.Method == http.MethodPut:
		var request struct {
			auth.UserRoutingPolicy
			Enabled               *bool  `json:"enable_user_level_rate_limit"`
			ExpectedPolicyVersion string `json:"expected_policy_version"`
		}
		if err := decodeUserRouting(body, &request); err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		if request.Enabled == nil {
			writeUserRouting(c, nil, &auth.RoutingError{Status: 422, Code: "INVALID_POLICY", Message: "Explicit enable_user_level_rate_limit is required"})
			return
		}
		request.UserRoutingPolicy.Enabled = *request.Enabled
		data, err := manager.SetUserRoutingPolicy(request.UserRoutingPolicy, request.ExpectedPolicyVersion, principal.UserID)
		writeUserRouting(c, data, err)
	case operation == "admin/catalog" && c.Request.Method == http.MethodGet:
		data, err := manager.RoutingCatalogConfiguration(now)
		writeUserRouting(c, auth.RoutingCatalogAdminStatus(data), err)
	case operation == "admin/catalog" && c.Request.Method == http.MethodPut || operation == "admin/catalog/preview" && c.Request.Method == http.MethodPost:
		var request struct {
			auth.RoutingCatalog
			ExpectedCatalogVersion string `json:"expected_catalog_version"`
		}
		if err := decodeUserRouting(body, &request); err != nil {
			writeUserRouting(c, nil, err)
			return
		}
		data, err := manager.SetRoutingCatalog(request.RoutingCatalog, request.ExpectedCatalogVersion, strings.HasSuffix(operation, "/preview"), now, principal.UserID)
		writeUserRouting(c, auth.RoutingCatalogAdminStatus(data), err)
	default:
		writeUserRouting(c, nil, &auth.RoutingError{Status: 404, Code: "ROUTING_OPERATION_NOT_FOUND", Message: "Unknown routing operation"})
	}
}
