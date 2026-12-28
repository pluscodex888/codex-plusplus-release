package service

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

const EnterpriseInternalCanonicalVersion = "enterprise-internal-v1"

type enterpriseInternalCredential struct {
	BaseURL, AppID, KeyVersion string
	ConnectAddress             string
	Key                        []byte
}

type EnterpriseProviderSnapshot struct {
	ServiceProviderID         string `json:"service_provider_id"`
	ProviderType              string `json:"provider_type"`
	EnterpriseServiceEligible bool   `json:"enterprise_service_eligible"`
	QualificationStatus       string `json:"qualification_status"`
	ServiceProviderStatus     string `json:"service_provider_status"`
	QualificationVersion      int64  `json:"qualification_version"`
	DisplayNameMasked         string `json:"display_name_masked"`
}

type EnterpriseMemberContextSnapshot struct {
	AnswerAccountID         string  `json:"answer_account_id"`
	MembershipStatus        string  `json:"membership_status"`
	EnterpriseID            *string `json:"enterprise_id"`
	AggregateRevision       int64   `json:"aggregate_revision"`
	CommittedSourceSequence int64   `json:"committed_source_sequence"`
	ObservedGeneration      string  `json:"observed_generation"`
	EventStream             string  `json:"event_stream"`
	AsOf                    string  `json:"as_of"`
}

// EnterpriseFinancialAdjustmentDecisionSnapshot is the exact quota-v2 fact
// returned by enterprise-service before Relay is allowed to touch the wallet.
// Keep this schema strict: adding a field requires a coordinated contract
// release on both sides.
type EnterpriseFinancialAdjustmentDecisionSnapshot struct {
	DecisionID                      string `json:"decision_id"`
	AdjustmentID                    string `json:"adjustment_id"`
	State                           string `json:"state"`
	DecisionVersion                 int64  `json:"decision_version"`
	StateVersion                    int64  `json:"state_version"`
	OperationType                   string `json:"operation_type"`
	OperationDigest                 string `json:"operation_digest"`
	EnterpriseID                    string `json:"enterprise_id"`
	EnterpriseStatus                string `json:"enterprise_status"`
	CNYAmountDelta                  string `json:"cny_amount_delta"`
	AdjustmentType                  string `json:"adjustment_type"`
	ReasonCode                      string `json:"reason_code"`
	CaseID                          string `json:"case_id"`
	SourceReference                 string `json:"source_reference"`
	EvidenceID                      string `json:"evidence_id"`
	ExpectedWalletRevision          int64  `json:"expected_wallet_revision"`
	Currency                        string `json:"currency,omitempty"`
	RawQuotaRateNumeratorSnapshot   string `json:"raw_quota_rate_numerator_snapshot,omitempty"`
	RawQuotaRateDenominatorSnapshot string `json:"raw_quota_rate_denominator_snapshot,omitempty"`
	ConversionRoundingMode          string `json:"conversion_rounding_mode,omitempty"`
	QuotaConversionPolicyVersion    int64  `json:"quota_conversion_policy_version,omitempty"`
	MakerAccountReference           string `json:"maker_account_reference"`
	CheckerAccountReference         string `json:"checker_account_reference"`
	ExecutionStatus                 string `json:"execution_status"`
}

type EnterpriseAssociationSummary struct {
	EnterpriseID      string  `json:"enterprise_id"`
	DisplayName       *string `json:"display_name"`
	DisplayNameMasked *string `json:"display_name_masked"`
}

type EnterpriseAssociationSnapshot struct {
	SchemaVersion            int                           `json:"schema_version"`
	FeatureAvailable         bool                          `json:"feature_available"`
	State                    string                        `json:"state"`
	ApplicationID            *string                       `json:"application_id"`
	ApplicationVersion       *int64                        `json:"application_version"`
	MembershipID             *string                       `json:"membership_id"`
	MembershipVersion        *int64                        `json:"membership_version"`
	Enterprise               *EnterpriseAssociationSummary `json:"enterprise"`
	AppliedAt                *string                       `json:"applied_at"`
	ExpiresAt                *string                       `json:"expires_at"`
	RemainingSeconds         *int64                        `json:"remaining_seconds"`
	ReviewedAt               *string                       `json:"reviewed_at"`
	JoinedAt                 *string                       `json:"joined_at"`
	CanStartNewApplication   bool                          `json:"can_start_new_application"`
	CanWithdraw              bool                          `json:"can_withdraw"`
	CanReapplySameEnterprise bool                          `json:"can_reapply_same_enterprise"`
	SameEnterpriseRetryAfter *string                       `json:"same_enterprise_retry_after"`
	AssociationRevision      int64                         `json:"association_revision"`
	ServerTime               string                        `json:"server_time"`
}

type EnterpriseAssociationContext struct {
	AnswerAccountID        string
	AnswerAuthVersion      int64
	AnswerSecurityRevision int64
	ClientIP               string
	RequestID              string
}

type EnterpriseAssociationUpstreamError struct {
	Status             int
	Code               string
	CurrentAssociation *EnterpriseAssociationSnapshot
}

func (err *EnterpriseAssociationUpstreamError) Error() string { return err.Code }

const enterpriseEmployeeQuotaPath = "/api/internal/v1/enterprise/employee-quota-requests"

type EnterpriseEmployeeQuotaRequest struct {
	RequestID            string  `json:"request_id"`
	QuotaSchemaVersion   int     `json:"quota_schema_version"`
	TransferID           string  `json:"transfer_id"`
	EnterpriseID         string  `json:"enterprise_id"`
	MemberID             string  `json:"member_id"`
	AnswerAccountID      string  `json:"answer_account_id"`
	AnswerAccountDisplay string  `json:"answer_account_display"`
	DepartmentIDSnapshot string  `json:"department_id_snapshot,omitempty"`
	Currency             string  `json:"currency"`
	CNYAmount            string  `json:"cny_amount"`
	Reason               string  `json:"reason"`
	ClientRequestID      string  `json:"client_request_id"`
	State                string  `json:"state"`
	StateVersion         int64   `json:"state_version"`
	PolicyVersion        int64   `json:"policy_version"`
	PolicyTimezone       string  `json:"policy_timezone"`
	DailyPeriodKey       string  `json:"daily_period_key"`
	WeeklyPeriodKey      string  `json:"weekly_period_key"`
	ExpiresAt            *string `json:"expires_at,omitempty"`
	CreatedAt            string  `json:"created_at"`
	UpdatedAt            string  `json:"updated_at"`
	ApprovedBy           string  `json:"approved_by,omitempty"`
	FailureReasonCode    string  `json:"failure_reason_code,omitempty"`
}

type EnterpriseEmployeeQuotaCreateResult struct {
	Currency                 string                         `json:"currency"`
	RequestedCNYAmount       string                         `json:"requested_cny_amount"`
	QuotaRequest             EnterpriseEmployeeQuotaRequest `json:"quota_request"`
	DailyRemainingCNYAmount  *string                        `json:"daily_remaining_cny_amount,omitempty"`
	WeeklyRemainingCNYAmount *string                        `json:"weekly_remaining_cny_amount,omitempty"`
	ApprovalMode             string                         `json:"approval_mode"`
}

type EnterpriseEmployeeQuotaUpstreamError struct {
	Status int
	Code   string
}

func (err *EnterpriseEmployeeQuotaUpstreamError) Error() string { return err.Code }

func enterprisePrefixConfigured(prefix string) bool {
	for _, suffix := range []string{"_BASE_URL", "_APP_ID", "_KEY_VERSION", "_HMAC_KEY_BASE64", "_HMAC_KEY_FILE"} {
		if strings.TrimSpace(os.Getenv(prefix+suffix)) != "" {
			return true
		}
	}
	return false
}

func ValidateEnterpriseInternalConfiguration() error {
	prefixes := []struct {
		name string
		base bool
	}{{"RELAY_ENTERPRISE_INBOUND", false}, {"RELAY_ENTERPRISE_ADJUSTMENT_INBOUND", false},
		{"RELAY_ENTERPRISE_DECISION_QUERY", true}, {"RELAY_AGENT_ENTERPRISE_VERIFY", true},
		{"RELAY_ENTERPRISE_EVENTS", true}, {"RELAY_AGENT_ENTERPRISE_EVENTS", true}, {"RELAY_ENTERPRISE_BFF", true},
		{"RELAY_ENTERPRISE_EMPLOYEE_QUOTA", true}}
	enabled := false
	for _, item := range prefixes {
		enabled = enabled || enterprisePrefixConfigured(item.name)
	}
	if !enabled {
		return nil
	}
	identities := make(map[string]string)
	keyFingerprints := make(map[[sha256.Size]byte]string)
	for _, item := range prefixes {
		credential, err := loadEnterpriseCredential(item.name, item.base)
		if err != nil {
			return err
		}
		if credential == nil {
			return fmt.Errorf("%s is required when enterprise relay integration is enabled", item.name)
		}
		switch item.name {
		case "RELAY_ENTERPRISE_ADJUSTMENT_INBOUND":
			if credential.AppID != "enterprise-wallet-adjustment-executor" || credential.KeyVersion != "wallet-adjustment-v1" {
				return fmt.Errorf("%s must use the frozen wallet adjustment executor identity", item.name)
			}
		case "RELAY_ENTERPRISE_DECISION_QUERY":
			if credential.AppID != "relay-enterprise-adjustment-verifier" || credential.KeyVersion != "adjustment-v1" {
				return fmt.Errorf("%s must use the frozen financial decision verifier identity", item.name)
			}
		case "RELAY_ENTERPRISE_EMPLOYEE_QUOTA":
			if credential.AppID != "relay-enterprise-employee-quota" || credential.KeyVersion != "employee-quota-v1" {
				return fmt.Errorf("%s must use the frozen employee quota identity", item.name)
			}
		}
		identity := credential.AppID + "\x00" + credential.KeyVersion
		if previous, exists := identities[identity]; exists {
			return fmt.Errorf("%s and %s must use distinct HMAC identities", previous, item.name)
		}
		identities[identity] = item.name
		fingerprint := sha256.Sum256(credential.Key)
		for index := range credential.Key {
			credential.Key[index] = 0
		}
		if previous, exists := keyFingerprints[fingerprint]; exists {
			return fmt.Errorf("%s and %s must use distinct HMAC key material", previous, item.name)
		}
		keyFingerprints[fingerprint] = item.name
	}
	if strconv.IntSize < 64 {
		return fmt.Errorf("enterprise quota integration requires a 64-bit Relay runtime")
	}
	return nil
}

func loadEnterpriseCredential(prefix string, requireBaseURL bool) (*enterpriseInternalCredential, error) {
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv(prefix+"_BASE_URL")), "/")
	appID := strings.TrimSpace(os.Getenv(prefix + "_APP_ID"))
	version := strings.TrimSpace(os.Getenv(prefix + "_KEY_VERSION"))
	encoded := strings.TrimSpace(os.Getenv(prefix + "_HMAC_KEY_BASE64"))
	if file := strings.TrimSpace(os.Getenv(prefix + "_HMAC_KEY_FILE")); file != "" {
		if encoded != "" {
			return nil, fmt.Errorf("%s HMAC key has multiple sources", prefix)
		}
		content, err := os.ReadFile(file)
		if err != nil || len(content) > 8192 {
			return nil, fmt.Errorf("%s HMAC key file is unavailable", prefix)
		}
		encoded = strings.TrimSpace(string(content))
	}
	if appID == "" && version == "" && encoded == "" && (!requireBaseURL || baseURL == "") {
		return nil, nil
	}
	if appID == "" || version == "" || encoded == "" {
		return nil, fmt.Errorf("%s enterprise HMAC configuration is incomplete", prefix)
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) < 32 || len(key) > 4096 {
		return nil, fmt.Errorf("%s HMAC key must decode to 32-4096 bytes", prefix)
	}
	if requireBaseURL {
		parsed, err := url.Parse(baseURL)
		allowHTTP := strings.EqualFold(strings.TrimSpace(os.Getenv(prefix+"_ALLOW_INSECURE")), "true") && common.DebugEnabled
		if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && !(allowHTTP && parsed.Scheme == "http")) || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("%s base URL must be HTTPS", prefix)
		}
	}
	connectAddress := strings.TrimSpace(os.Getenv(prefix + "_CONNECT_ADDRESS"))
	if connectAddress != "" {
		transport, err := enterprisePinnedTransport(baseURL, connectAddress)
		if err != nil {
			return nil, err
		}
		transport.CloseIdleConnections()
	}
	return &enterpriseInternalCredential{BaseURL: baseURL, AppID: appID, KeyVersion: version, Key: key, ConnectAddress: connectAddress}, nil
}

func enterpriseCanonicalRequest(method, escapedPath, rawQuery, timestamp, nonce string, body []byte, appID, keyVersion, quotaSchema string) (string, error) {
	path, err := enterpriseNormalizePath(escapedPath)
	if err != nil {
		return "", err
	}
	query, err := enterpriseCanonicalQuery(rawQuery)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(body)
	return strings.Join([]string{EnterpriseInternalCanonicalVersion, strings.ToUpper(method), path, query, timestamp, nonce,
		hex.EncodeToString(hash[:]), appID, keyVersion, quotaSchema}, "\n"), nil
}

func enterpriseNormalizePath(path string) (string, error) {
	if path == "" || path[0] != '/' || strings.Contains(path, "\\") || strings.Contains(path, "//") {
		return "", fmt.Errorf("ambiguous path")
	}
	lower := strings.ToLower(path)
	if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") {
		return "", fmt.Errorf("encoded slash is forbidden")
	}
	decoded, err := url.PathUnescape(path)
	if err != nil || !utf8.ValidString(decoded) {
		return "", fmt.Errorf("invalid path")
	}
	for _, segment := range strings.Split(decoded, "/") {
		if segment == "." || segment == ".." {
			return "", fmt.Errorf("dot segment is forbidden")
		}
	}
	return path, nil
}

func enterpriseCanonicalQuery(raw string) (string, error) {
	if raw == "" {
		return "", nil
	}
	if len(raw) > 4096 || strings.Contains(raw, ";") {
		return "", fmt.Errorf("query too large or ambiguous")
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		return "", err
	}
	type pair struct{ key, value string }
	pairs := make([]pair, 0)
	for key, entries := range values {
		if !utf8.ValidString(key) || len(key) > 256 || containsEnterpriseControl(key) {
			return "", fmt.Errorf("invalid query key")
		}
		for _, value := range entries {
			if !utf8.ValidString(value) || len(value) > 256 || containsEnterpriseControl(value) {
				return "", fmt.Errorf("invalid query value")
			}
			pairs = append(pairs, pair{enterpriseEscape(key), enterpriseEscape(value)})
			if len(pairs) > 64 {
				return "", fmt.Errorf("too many query pairs")
			}
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].key == pairs[j].key {
			return pairs[i].value < pairs[j].value
		}
		return pairs[i].key < pairs[j].key
	})
	parts := make([]string, len(pairs))
	for index, item := range pairs {
		parts[index] = item.key + "=" + item.value
	}
	return strings.Join(parts, "&"), nil
}

func enterpriseEscape(value string) string {
	return strings.ReplaceAll(url.QueryEscape(value), "+", "%20")
}
func containsEnterpriseControl(value string) bool {
	for _, character := range value {
		if character < 0x20 || character == 0x7f {
			return true
		}
	}
	return false
}

func validEnterpriseRequestID(value string) bool {
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, character := range value {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' || character >= '0' && character <= '9' || character == '-' || character == '_' || character == '.' || character == ':') {
			return false
		}
	}
	return true
}

func singleEnterpriseHeader(header http.Header, name string, optional bool) (string, error) {
	values := header.Values(name)
	if optional && len(values) == 0 {
		return "", nil
	}
	if len(values) != 1 || values[0] == "" || strings.TrimSpace(values[0]) != values[0] || strings.Contains(values[0], ",") {
		return "", fmt.Errorf("%s is missing or repeated", name)
	}
	return values[0], nil
}

func verifyEnterpriseInternalRequest(request *http.Request, body []byte, quotaRequired bool, prefix string) (string, string, error) {
	credential, err := loadEnterpriseCredential(prefix, false)
	if err != nil {
		return "", "", err
	}
	if credential == nil {
		return "", "", fmt.Errorf("enterprise inbound HMAC is disabled")
	}
	requestID, err := singleEnterpriseHeader(request.Header, "X-Request-ID", false)
	if err != nil || !validEnterpriseRequestID(requestID) {
		return "", "", fmt.Errorf("invalid X-Request-ID")
	}
	appID, err := singleEnterpriseHeader(request.Header, "X-App-Id", false)
	if err != nil {
		return "", "", err
	}
	keyVersion, err := singleEnterpriseHeader(request.Header, "X-Key-Version", false)
	if err != nil {
		return "", "", err
	}
	timestampText, err := singleEnterpriseHeader(request.Header, "X-Timestamp", false)
	if err != nil {
		return "", "", err
	}
	nonce, err := singleEnterpriseHeader(request.Header, "X-Nonce", false)
	if err != nil {
		return "", "", err
	}
	signature, err := singleEnterpriseHeader(request.Header, "X-Signature", false)
	if err != nil {
		return "", "", err
	}
	quotaSchema, err := singleEnterpriseHeader(request.Header, "X-Quota-Schema-Version", !quotaRequired)
	if err != nil {
		return "", "", err
	}
	if quotaRequired && quotaSchema != strconv.Itoa(model.EnterpriseQuotaSchemaVersion) {
		return "", "", fmt.Errorf("quota schema version %d is required", model.EnterpriseQuotaSchemaVersion)
	}
	if appID != credential.AppID || keyVersion != credential.KeyVersion {
		return "", "", fmt.Errorf("unknown enterprise internal caller")
	}
	timestampSeconds, err := strconv.ParseInt(timestampText, 10, 64)
	if err != nil || strconv.FormatInt(timestampSeconds, 10) != timestampText || time.Since(time.Unix(timestampSeconds, 0)).Abs() > 60*time.Second {
		return "", "", fmt.Errorf("signed timestamp is outside the allowed window")
	}
	nonceBytes, err := base64.RawURLEncoding.DecodeString(nonce)
	if err != nil || len(nonceBytes) != 18 || len(nonce) != 24 || base64.RawURLEncoding.EncodeToString(nonceBytes) != nonce {
		return "", "", fmt.Errorf("invalid nonce")
	}
	provided, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || len(provided) != sha256.Size || base64.RawURLEncoding.EncodeToString(provided) != signature {
		return "", "", fmt.Errorf("invalid signature")
	}
	canonical, err := enterpriseCanonicalRequest(request.Method, request.URL.EscapedPath(), request.URL.RawQuery, timestampText, nonce, body, appID, keyVersion, quotaSchema)
	if err != nil {
		return "", "", err
	}
	mac := hmac.New(sha256.New, credential.Key)
	_, _ = mac.Write([]byte(canonical))
	if !hmac.Equal(provided, mac.Sum(nil)) {
		return "", "", fmt.Errorf("signature mismatch")
	}
	used, err := model.ConsumeEnterpriseInternalNonce(appID, keyVersion, nonce, time.Now().UTC().Add(2*time.Minute))
	if err != nil {
		return "", "", err
	}
	if !used {
		return "", "", fmt.Errorf("nonce replay")
	}
	return requestID, appID, nil
}

func VerifyEnterpriseInternalRequest(request *http.Request, body []byte, quotaRequired bool) (string, string, error) {
	return verifyEnterpriseInternalRequest(request, body, quotaRequired, "RELAY_ENTERPRISE_INBOUND")
}

// VerifyEnterpriseWalletAdjustmentRequest deliberately uses a route-specific
// identity. The ordinary enterprise integration identity cannot execute or
// query manual wallet adjustments.
func VerifyEnterpriseWalletAdjustmentRequest(request *http.Request, body []byte, quotaRequired bool) (string, string, error) {
	return verifyEnterpriseInternalRequest(request, body, quotaRequired, "RELAY_ENTERPRISE_ADJUSTMENT_INBOUND")
}

// EnterpriseAdjustmentIdempotencyScope binds the HTTP replay key to the
// authenticated actor and canonical request target. It intentionally excludes
// body-controlled tenant identifiers such as enterprise_id.
func EnterpriseAdjustmentIdempotencyScope(request *http.Request, callerAppID, key string) (string, error) {
	path, err := enterpriseNormalizePath(request.URL.EscapedPath())
	if err != nil {
		return "", err
	}
	query, err := enterpriseCanonicalQuery(request.URL.RawQuery)
	if err != nil {
		return "", err
	}
	value := strings.Join([]string{callerAppID, strings.ToUpper(request.Method), path, query, key}, "\n")
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:]), nil
}

func signEnterpriseRequest(request *http.Request, body []byte, credential *enterpriseInternalCredential, quotaSchema string) error {
	nonceBytes := make([]byte, 18)
	if _, err := rand.Read(nonceBytes); err != nil {
		return err
	}
	nonce := base64.RawURLEncoding.EncodeToString(nonceBytes)
	timestamp := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	canonical, err := enterpriseCanonicalRequest(request.Method, request.URL.EscapedPath(), request.URL.RawQuery, timestamp, nonce, body, credential.AppID, credential.KeyVersion, quotaSchema)
	if err != nil {
		return err
	}
	mac := hmac.New(sha256.New, credential.Key)
	_, _ = mac.Write([]byte(canonical))
	request.Header.Set("X-Request-ID", fmt.Sprintf("req_%d", time.Now().UnixNano()))
	request.Header.Set("X-App-Id", credential.AppID)
	request.Header.Set("X-Key-Version", credential.KeyVersion)
	request.Header.Set("X-Timestamp", timestamp)
	request.Header.Set("X-Nonce", nonce)
	request.Header.Set("X-Signature", base64.RawURLEncoding.EncodeToString(mac.Sum(nil)))
	if quotaSchema != "" {
		request.Header.Set("X-Quota-Schema-Version", quotaSchema)
	}
	return nil
}

var enterpriseDecisionQueryHTTPClient = &http.Client{Timeout: 5 * time.Second}

func QueryEnterpriseFinancialAdjustmentDecision(ctx context.Context, decisionID string) (*EnterpriseFinancialAdjustmentDecisionSnapshot, error) {
	if !validEnterpriseReference(decisionID, 64) {
		return nil, fmt.Errorf("financial adjustment decision id is invalid")
	}
	credential, err := loadEnterpriseCredential("RELAY_ENTERPRISE_DECISION_QUERY", true)
	if err != nil || credential == nil {
		return nil, fmt.Errorf("enterprise decision query is not configured")
	}
	path := "/api/internal/v1/financial-adjustment-decisions/" + url.PathEscape(decisionID)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, credential.BaseURL+path, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if err := signEnterpriseRequest(request, nil, credential, strconv.Itoa(model.EnterpriseQuotaSchemaVersion)); err != nil {
		return nil, err
	}
	response, err := enterpriseDecisionQueryHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(body) == 0 || len(body) > 1<<20 {
		return nil, fmt.Errorf("enterprise decision response body is invalid")
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("enterprise decision query returned status %d", response.StatusCode)
	}
	if values := response.Header.Values("X-Quota-Schema-Version"); len(values) != 1 || values[0] != strconv.Itoa(model.EnterpriseQuotaSchemaVersion) {
		return nil, fmt.Errorf("enterprise decision response quota schema is invalid")
	}
	if !enterpriseHeaderContainsToken(response.Header.Values("Vary"), "X-Quota-Schema-Version") {
		return nil, fmt.Errorf("enterprise decision response vary contract is invalid")
	}
	if !enterpriseHeaderContainsToken(response.Header.Values("Cache-Control"), "no-store") {
		return nil, fmt.Errorf("enterprise decision response cache policy is invalid")
	}
	mediaType, _, mediaTypeErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if mediaTypeErr != nil || !strings.EqualFold(mediaType, "application/json") {
		return nil, fmt.Errorf("enterprise decision response content type is invalid")
	}
	var envelope struct {
		RequestID  string                                        `json:"request_id"`
		Code       string                                        `json:"code"`
		Message    string                                        `json:"message"`
		Data       EnterpriseFinancialAdjustmentDecisionSnapshot `json:"data"`
		ServerTime string                                        `json:"server_time"`
	}
	if err := common.DecodeJsonStrict(body, &envelope); err != nil {
		return nil, fmt.Errorf("enterprise decision response schema is invalid: %w", err)
	}
	if !validEnterpriseRequestID(envelope.RequestID) || envelope.Code != "OK" || envelope.Message != "" {
		return nil, fmt.Errorf("enterprise decision response envelope is invalid")
	}
	if _, err := time.Parse(time.RFC3339Nano, envelope.ServerTime); err != nil {
		return nil, fmt.Errorf("enterprise decision server_time is invalid")
	}
	if envelope.Data.DecisionID != decisionID || !validEnterpriseFinancialAdjustmentDecision(envelope.Data) {
		return nil, fmt.Errorf("enterprise decision fact is invalid")
	}
	return &envelope.Data, nil
}

func enterpriseHeaderContainsToken(values []string, expected string) bool {
	for _, value := range values {
		for _, token := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(token), expected) {
				return true
			}
		}
	}
	return false
}

func validEnterpriseFinancialAdjustmentDecision(value EnterpriseFinancialAdjustmentDecisionSnapshot) bool {
	if !validEnterpriseReference(value.DecisionID, 64) || !validEnterpriseReference(value.AdjustmentID, 64) ||
		!validEnterpriseReference(value.EnterpriseID, 64) || !validEnterpriseReference(value.CaseID, 64) ||
		!validEnterpriseReference(value.SourceReference, 256) || !validEnterpriseReference(value.EvidenceID, 128) ||
		value.DecisionVersion <= 0 || value.StateVersion <= 0 || value.StateVersion < value.DecisionVersion ||
		value.OperationType != "ENTERPRISE_WALLET_LEDGER_ADJUSTMENT" || !validEnterpriseSHA256(value.OperationDigest) ||
		value.ExpectedWalletRevision <= 0 || value.MakerAccountReference == value.CheckerAccountReference ||
		!validEnterpriseAccountReference(value.MakerAccountReference) || !validEnterpriseAccountReference(value.CheckerAccountReference) {
		return false
	}
	if _, err := parseEnterpriseSignedInt64(value.CNYAmountDelta); err != nil {
		return false
	}
	switch value.State {
	case "PENDING_SECOND_APPROVAL", "EXECUTING", "EXECUTED", "REJECTED", "CANCELLED", "FAILED_FINAL":
	default:
		return false
	}
	switch value.EnterpriseStatus {
	case "ACTIVE", "SUSPENDED", "CLOSING", "CLOSED", "DRAFT":
	default:
		return false
	}
	executionStatusMatchesState := false
	switch value.State {
	case "PENDING_SECOND_APPROVAL":
		executionStatusMatchesState = value.ExecutionStatus == ""
	case "EXECUTING":
		executionStatusMatchesState = value.ExecutionStatus == "PROCESSING"
	case "EXECUTED":
		executionStatusMatchesState = value.ExecutionStatus == "SUCCEEDED"
	case "REJECTED":
		executionStatusMatchesState = value.ExecutionStatus == "REJECTED"
	case "CANCELLED":
		executionStatusMatchesState = value.ExecutionStatus == "CANCELLED"
	case "FAILED_FINAL":
		executionStatusMatchesState = value.ExecutionStatus == "REJECTED" || value.ExecutionStatus == "FAILED_FINAL"
	}
	if !executionStatusMatchesState {
		return false
	}
	switch value.ReasonCode {
	case "RECONCILIATION_CORRECTION", "LEDGER_OMISSION_CORRECTION", "LEDGER_DUPLICATION_CORRECTION", "MIGRATION_CORRECTION", "INCIDENT_RECOVERY":
	default:
		return false
	}
	delta, _ := parseEnterpriseSignedInt64(value.CNYAmountDelta)
	if delta > 0 {
		if value.AdjustmentType != "CREDIT_UNITS_GRANT" || value.Currency != model.EnterpriseCurrency ||
			value.QuotaConversionPolicyVersion != model.EnterpriseConversionPolicyVersion ||
			value.ConversionRoundingMode != model.EnterpriseConversionRoundingMode {
			return false
		}
		numerator, numeratorErr := parseEnterprisePositiveInt64(value.RawQuotaRateNumeratorSnapshot)
		denominator, denominatorErr := parseEnterprisePositiveInt64(value.RawQuotaRateDenominatorSnapshot)
		return numeratorErr == nil && denominatorErr == nil &&
			numerator == model.EnterpriseRawQuotaRateNumeratorSnapshot &&
			denominator == model.EnterpriseRawQuotaRateDenominatorSnapshot
	}
	return delta < 0 && value.AdjustmentType == "CREDIT_UNITS_DEBIT" &&
		value.Currency == "" && value.RawQuotaRateNumeratorSnapshot == "" && value.RawQuotaRateDenominatorSnapshot == "" &&
		value.ConversionRoundingMode == "" && value.QuotaConversionPolicyVersion == 0
}

func parseEnterpriseSignedInt64(value string) (int64, error) {
	if value == "" || value[0] == '+' || value == "-0" || (len(value) > 1 && value[0] == '0') {
		return 0, fmt.Errorf("invalid signed int64")
	}
	parsed, err := strconv.ParseInt(value, 10, 64)
	if err != nil || strconv.FormatInt(parsed, 10) != value {
		return 0, fmt.Errorf("invalid signed int64")
	}
	return parsed, nil
}

func parseEnterprisePositiveInt64(value string) (int64, error) {
	parsed, err := parseEnterpriseSignedInt64(value)
	if err != nil || parsed <= 0 {
		return 0, fmt.Errorf("invalid positive int64")
	}
	return parsed, nil
}

func validEnterpriseReference(value string, maximum int) bool {
	return value != "" && len(value) <= maximum && strings.TrimSpace(value) == value &&
		!strings.ContainsAny(value, "\r\n\x00")
}

func validEnterpriseSHA256(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && len(decoded) == sha256.Size
}

func validEnterpriseAccountReference(value string) bool {
	return strings.HasPrefix(value, "sha256:") && validEnterpriseSHA256(strings.TrimPrefix(value, "sha256:"))
}

func ForwardEnterpriseAssociation(ctx context.Context, path, idempotencyKey string,
	identity EnterpriseAssociationContext, payload map[string]any) (*EnterpriseAssociationSnapshot, error) {
	credential, err := loadEnterpriseCredential("RELAY_ENTERPRISE_BFF", true)
	if err != nil || credential == nil {
		return nil, fmt.Errorf("enterprise association BFF is not configured")
	}
	if identity.AnswerAccountID == "" || identity.AnswerAuthVersion <= 0 || identity.AnswerSecurityRevision < 0 ||
		identity.ClientIP == "" || !validEnterpriseRequestID(identity.RequestID) {
		return nil, fmt.Errorf("enterprise association identity context is invalid")
	}
	requestBody := map[string]any{
		"answer_account_id": identity.AnswerAccountID, "answer_account_status": "active",
		"answer_auth_version": identity.AnswerAuthVersion, "answer_security_revision": identity.AnswerSecurityRevision,
		"request_source": "relay_web", "client_ip": identity.ClientIP, "request_id": identity.RequestID,
	}
	for key, value := range payload {
		if _, reserved := requestBody[key]; reserved {
			return nil, fmt.Errorf("enterprise association payload contains a reserved field")
		}
		requestBody[key] = value
	}
	body, err := common.Marshal(requestBody)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, credential.BaseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	if idempotencyKey != "" {
		request.Header.Set("Idempotency-Key", idempotencyKey)
	}
	if err := signEnterpriseRequest(request, body, credential, ""); err != nil {
		return nil, err
	}
	request.Header.Set("X-Request-ID", identity.RequestID)
	response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if err != nil || len(responseBody) == 0 || len(responseBody) > 1<<20 ||
		!strings.HasPrefix(strings.ToLower(response.Header.Get("Content-Type")), "application/json") {
		return nil, fmt.Errorf("enterprise association response is invalid")
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(responseBody); err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, decodeEnterpriseAssociationError(response.StatusCode, responseBody)
	}
	var snapshot EnterpriseAssociationSnapshot
	if err := common.DecodeJsonStrict(responseBody, &snapshot); err != nil || !validEnterpriseAssociationSnapshot(snapshot) {
		return nil, fmt.Errorf("enterprise association snapshot is invalid")
	}
	return &snapshot, nil
}

func decodeEnterpriseAssociationError(status int, body []byte) error {
	var envelope struct {
		Code string `json:"code"`
		Data *struct {
			CurrentAssociation *EnterpriseAssociationSnapshot `json:"current_association"`
		} `json:"data"`
		FieldErrors []any  `json:"field_errors"`
		Message     string `json:"message"`
		RequestID   string `json:"request_id"`
		ServerTime  string `json:"server_time"`
	}
	if err := common.DecodeJsonStrict(body, &envelope); err != nil || envelope.Code == "" {
		return fmt.Errorf("enterprise association error response is invalid")
	}
	upstream := &EnterpriseAssociationUpstreamError{Status: status, Code: envelope.Code}
	if envelope.Data != nil && envelope.Data.CurrentAssociation != nil {
		if !validEnterpriseAssociationSnapshot(*envelope.Data.CurrentAssociation) {
			return fmt.Errorf("enterprise association conflict snapshot is invalid")
		}
		upstream.CurrentAssociation = envelope.Data.CurrentAssociation
	}
	return upstream
}

func validEnterpriseAssociationSnapshot(snapshot EnterpriseAssociationSnapshot) bool {
	if snapshot.SchemaVersion != 2 || !snapshot.FeatureAvailable || snapshot.AssociationRevision < 0 {
		return false
	}
	if _, err := time.Parse(time.RFC3339Nano, snapshot.ServerTime); err != nil {
		return false
	}
	switch snapshot.State {
	case "none", "pending", "approved", "owner", "rejected", "expired", "withdrawn", "blocked":
	default:
		return false
	}
	if snapshot.Enterprise != nil && snapshot.Enterprise.EnterpriseID == "" {
		return false
	}
	for _, value := range []*string{snapshot.AppliedAt, snapshot.ExpiresAt, snapshot.ReviewedAt,
		snapshot.JoinedAt, snapshot.SameEnterpriseRetryAfter} {
		if value != nil {
			if _, err := time.Parse(time.RFC3339Nano, *value); err != nil {
				return false
			}
		}
	}
	return true
}

var enterpriseEmployeeQuotaHTTPClient = &http.Client{Timeout: 10 * time.Second}

func CreateEnterpriseEmployeeQuotaRequest(ctx context.Context, answerAccountID, clientRequestID, cnyAmount, reason string) (*EnterpriseEmployeeQuotaCreateResult, error) {
	if !validEnterpriseReference(answerAccountID, 128) || !validEnterprisePrintableID(clientRequestID) {
		return nil, fmt.Errorf("enterprise employee quota identity is invalid")
	}
	if _, err := parseEnterprisePositiveInt64(cnyAmount); err != nil || !validEnterpriseReason(reason) {
		return nil, fmt.Errorf("enterprise employee quota request is invalid")
	}
	credential, err := enterpriseEmployeeQuotaCredential()
	if err != nil {
		return nil, err
	}
	body, err := common.Marshal(struct {
		RequestID       string `json:"request_id"`
		AnswerAccountID string `json:"answer_account_id"`
		CNYAmount       string `json:"cny_amount"`
		Reason          string `json:"reason"`
	}{RequestID: clientRequestID, AnswerAccountID: answerAccountID, CNYAmount: cnyAmount, Reason: reason})
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, credential.BaseURL+enterpriseEmployeeQuotaPath, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", clientRequestID)
	if err := signEnterpriseRequest(request, body, credential, strconv.Itoa(model.EnterpriseQuotaSchemaVersion)); err != nil {
		return nil, err
	}
	responseBody, err := executeEnterpriseEmployeeQuotaRequest(request, http.StatusCreated)
	if err != nil {
		return nil, err
	}
	var result EnterpriseEmployeeQuotaCreateResult
	if err := decodeEnterpriseEmployeeQuotaSuccess(responseBody, &result); err != nil {
		return nil, err
	}
	if result.Currency != model.EnterpriseCurrency || result.RequestedCNYAmount != cnyAmount ||
		!validEnterpriseEmployeeQuotaRemaining(result.DailyRemainingCNYAmount) ||
		!validEnterpriseEmployeeQuotaRemaining(result.WeeklyRemainingCNYAmount) ||
		!validEnterpriseEmployeeApprovalMode(result.ApprovalMode) ||
		!validEnterpriseEmployeeQuotaRequest(result.QuotaRequest, answerAccountID, clientRequestID) ||
		result.QuotaRequest.CNYAmount != cnyAmount {
		return nil, fmt.Errorf("enterprise employee quota create result is invalid")
	}
	return &result, nil
}

func ListEnterpriseEmployeeQuotaRequests(ctx context.Context, answerAccountID string) ([]EnterpriseEmployeeQuotaRequest, error) {
	if !validEnterpriseReference(answerAccountID, 128) {
		return nil, fmt.Errorf("enterprise employee quota identity is invalid")
	}
	credential, err := enterpriseEmployeeQuotaCredential()
	if err != nil {
		return nil, err
	}
	target, err := url.Parse(credential.BaseURL + enterpriseEmployeeQuotaPath)
	if err != nil {
		return nil, err
	}
	query := url.Values{}
	query.Set("answer_account_id", answerAccountID)
	target.RawQuery = query.Encode()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	if err := signEnterpriseRequest(request, nil, credential, strconv.Itoa(model.EnterpriseQuotaSchemaVersion)); err != nil {
		return nil, err
	}
	responseBody, err := executeEnterpriseEmployeeQuotaRequest(request, http.StatusOK)
	if err != nil {
		return nil, err
	}
	var result struct {
		Items []EnterpriseEmployeeQuotaRequest `json:"items"`
	}
	if err := decodeEnterpriseEmployeeQuotaSuccess(responseBody, &result); err != nil {
		return nil, err
	}
	if result.Items == nil {
		return nil, fmt.Errorf("enterprise employee quota list result is invalid")
	}
	for _, item := range result.Items {
		if !validEnterpriseEmployeeQuotaRequest(item, answerAccountID, "") {
			return nil, fmt.Errorf("enterprise employee quota list item is invalid")
		}
	}
	return result.Items, nil
}

func enterpriseEmployeeQuotaCredential() (*enterpriseInternalCredential, error) {
	credential, err := loadEnterpriseCredential("RELAY_ENTERPRISE_EMPLOYEE_QUOTA", true)
	if err != nil || credential == nil {
		return nil, fmt.Errorf("enterprise employee quota BFF is not configured")
	}
	if credential.AppID != "relay-enterprise-employee-quota" || credential.KeyVersion != "employee-quota-v1" {
		return nil, fmt.Errorf("enterprise employee quota BFF identity is invalid")
	}
	return credential, nil
}

func executeEnterpriseEmployeeQuotaRequest(request *http.Request, expectedStatus int) ([]byte, error) {
	response, err := enterpriseEmployeeQuotaHTTPClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	body, readErr := io.ReadAll(io.LimitReader(response.Body, (1<<20)+1))
	if readErr != nil || len(body) == 0 || len(body) > 1<<20 {
		return nil, fmt.Errorf("enterprise employee quota response body is invalid")
	}
	mediaType, _, mediaTypeErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if mediaTypeErr != nil || !strings.EqualFold(mediaType, "application/json") {
		return nil, fmt.Errorf("enterprise employee quota response content type is invalid")
	}
	if values := response.Header.Values("X-Quota-Schema-Version"); len(values) != 1 || values[0] != strconv.Itoa(model.EnterpriseQuotaSchemaVersion) {
		return nil, fmt.Errorf("enterprise employee quota response schema is invalid")
	}
	if !enterpriseHeaderContainsToken(response.Header.Values("Vary"), "X-Quota-Schema-Version") {
		return nil, fmt.Errorf("enterprise employee quota response vary contract is invalid")
	}
	if !enterpriseHeaderContainsToken(response.Header.Values("Cache-Control"), "no-store") {
		return nil, fmt.Errorf("enterprise employee quota response cache policy is invalid")
	}
	if err := common.ValidateJSONNoDuplicateObjectKeys(body); err != nil {
		return nil, fmt.Errorf("enterprise employee quota response JSON is invalid")
	}
	if response.StatusCode != expectedStatus {
		return nil, decodeEnterpriseEmployeeQuotaError(response.StatusCode, body)
	}
	return body, nil
}

func decodeEnterpriseEmployeeQuotaSuccess(body []byte, target any) error {
	var envelope struct {
		RequestID  string          `json:"request_id"`
		Code       string          `json:"code"`
		Message    string          `json:"message"`
		Data       json.RawMessage `json:"data"`
		ServerTime string          `json:"server_time"`
	}
	if err := common.DecodeJsonStrict(body, &envelope); err != nil || !validEnterpriseRequestID(envelope.RequestID) ||
		envelope.Code != "OK" || envelope.Message != "" || len(envelope.Data) == 0 {
		return fmt.Errorf("enterprise employee quota success envelope is invalid")
	}
	if _, err := time.Parse(time.RFC3339Nano, envelope.ServerTime); err != nil {
		return fmt.Errorf("enterprise employee quota server_time is invalid")
	}
	if err := common.DecodeJsonStrict(envelope.Data, target); err != nil {
		return fmt.Errorf("enterprise employee quota data schema is invalid: %w", err)
	}
	return nil
}

func decodeEnterpriseEmployeeQuotaError(status int, body []byte) error {
	var envelope struct {
		RequestID   string `json:"request_id"`
		Code        string `json:"code"`
		Message     string `json:"message"`
		FieldErrors []struct {
			Field   string `json:"field"`
			Message string `json:"message"`
		} `json:"field_errors"`
		ServerTime string `json:"server_time"`
	}
	if err := common.DecodeJsonStrict(body, &envelope); err != nil || !validEnterpriseRequestID(envelope.RequestID) ||
		!validEnterpriseEmployeeQuotaError(status, envelope.Code) || envelope.FieldErrors == nil ||
		!validEnterpriseReference(envelope.Message, 500) {
		return fmt.Errorf("enterprise employee quota error envelope is invalid")
	}
	if _, err := time.Parse(time.RFC3339Nano, envelope.ServerTime); err != nil {
		return fmt.Errorf("enterprise employee quota error server_time is invalid")
	}
	for _, item := range envelope.FieldErrors {
		if !validEnterpriseReference(item.Field, 128) || !validEnterpriseReference(item.Message, 500) {
			return fmt.Errorf("enterprise employee quota field error is invalid")
		}
	}
	return &EnterpriseEmployeeQuotaUpstreamError{Status: status, Code: envelope.Code}
}

func validEnterpriseEmployeeQuotaError(status int, code string) bool {
	switch code {
	case "INVALID_ARGUMENT":
		return status == http.StatusBadRequest
	case "PERMISSION_DENIED":
		return status == http.StatusForbidden
	case "IDEMPOTENCY_CONFLICT":
		return status == http.StatusConflict
	case "POLICY_LIMIT_EXCEEDED":
		return status == http.StatusUnprocessableEntity
	case "ENTERPRISE_SUSPENDED":
		return status == http.StatusLocked
	default:
		return false
	}
}

func validEnterprisePrintableID(value string) bool {
	if len(value) < 8 || len(value) > 128 || strings.TrimSpace(value) != value {
		return false
	}
	for _, character := range []byte(value) {
		if character < 0x21 || character > 0x7e {
			return false
		}
	}
	return true
}

func validEnterpriseReason(value string) bool {
	return strings.TrimSpace(value) == value && utf8.ValidString(value) && utf8.RuneCountInString(value) >= 1 && utf8.RuneCountInString(value) <= 500
}

func validEnterpriseEmployeeQuotaRemaining(value *string) bool {
	if value == nil {
		return true
	}
	parsed, err := parseEnterpriseSignedInt64(*value)
	return err == nil && parsed >= 0
}

func validEnterpriseEmployeeApprovalMode(value string) bool {
	return value == "MANUAL" || value == "AUTO_WITHIN_LIMIT"
}

func validEnterpriseEmployeeQuotaRequest(value EnterpriseEmployeeQuotaRequest, expectedAnswerAccountID, expectedClientRequestID string) bool {
	if value.QuotaSchemaVersion != model.EnterpriseQuotaSchemaVersion || value.Currency != model.EnterpriseCurrency ||
		!validEnterpriseReference(value.RequestID, 128) || !validEnterpriseReference(value.TransferID, 128) ||
		!validEnterpriseReference(value.EnterpriseID, 128) || !validEnterpriseReference(value.MemberID, 128) ||
		value.AnswerAccountID != expectedAnswerAccountID || !validEnterpriseReference(value.AnswerAccountID, 128) ||
		!validEnterprisePrintableID(value.ClientRequestID) || (expectedClientRequestID != "" && value.ClientRequestID != expectedClientRequestID) ||
		!validEnterpriseReason(value.Reason) || value.StateVersion <= 0 || value.PolicyVersion <= 0 ||
		!validEnterpriseReference(value.PolicyTimezone, 128) || !validEnterpriseReference(value.DailyPeriodKey, 128) ||
		!validEnterpriseReference(value.WeeklyPeriodKey, 128) {
		return false
	}
	if _, err := parseEnterprisePositiveInt64(value.CNYAmount); err != nil {
		return false
	}
	if value.AnswerAccountDisplay != "" && !validEnterpriseReference(value.AnswerAccountDisplay, 256) {
		return false
	}
	if value.DepartmentIDSnapshot != "" && !validEnterpriseReference(value.DepartmentIDSnapshot, 128) {
		return false
	}
	if value.ApprovedBy != "" && !validEnterpriseReference(value.ApprovedBy, 128) {
		return false
	}
	if value.FailureReasonCode != "" && !validEnterpriseReference(value.FailureReasonCode, 128) {
		return false
	}
	switch value.State {
	case "SUBMITTED", "PENDING_APPROVAL", "PROCESSING", "RETRY_PENDING", "SUCCEEDED", "REJECTED", "CANCELLED", "EXPIRED", "MANUAL_REVIEW", "FAILED_FINAL":
	default:
		return false
	}
	for _, timestamp := range []*string{&value.CreatedAt, &value.UpdatedAt, value.ExpiresAt} {
		if timestamp != nil {
			if _, err := time.Parse(time.RFC3339Nano, *timestamp); err != nil {
				return false
			}
		}
	}
	return true
}

func VerifyEnterpriseServiceProvider(ctx context.Context, id string, expectedVersion int64) (*EnterpriseProviderSnapshot, error) {
	credential, err := loadEnterpriseCredential("RELAY_AGENT_ENTERPRISE_VERIFY", true)
	if err != nil || credential == nil {
		return nil, fmt.Errorf("enterprise provider verification is not configured")
	}
	body, err := common.Marshal(map[string]any{"service_provider_id": id, "expected_qualification_version": expectedVersion, "purpose": "ENTERPRISE_RECHARGE_ORDER"})
	if err != nil {
		return nil, err
	}
	target := credential.BaseURL + "/api/internal/v1/enterprise-service-providers/verify"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	if err := signEnterpriseRequest(request, body, credential, ""); err != nil {
		return nil, err
	}
	client, closeIdle, err := enterpriseOutboundClient(credential, 10*time.Second)
	if err != nil {
		return nil, err
	}
	defer closeIdle()
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("provider verification returned status %d", response.StatusCode)
	}
	return decodeEnterpriseProviderSnapshot(responseBody, id, expectedVersion)
}

func decodeEnterpriseProviderSnapshot(responseBody []byte, id string, expectedVersion int64) (*EnterpriseProviderSnapshot, error) {
	if err := common.ValidateJSONNoDuplicateObjectKeys(responseBody); err != nil {
		return nil, err
	}
	var result EnterpriseProviderSnapshot
	if err := common.DecodeJsonStrict(responseBody, &result); err != nil {
		return nil, err
	}
	if result.ServiceProviderID != id || result.ProviderType != "B" || !result.EnterpriseServiceEligible || result.QualificationStatus != "APPROVED" || result.ServiceProviderStatus != "ACTIVE" || result.QualificationVersion != expectedVersion {
		return nil, fmt.Errorf("provider is not eligible for enterprise recharge")
	}
	return &result, nil
}

func ResolveEnterpriseProvisionMemberContext(answerAccountID string) error {
	credential, err := loadEnterpriseCredential("RELAY_ENTERPRISE_EVENTS", true)
	if err != nil || credential == nil {
		return fmt.Errorf("enterprise member context query is not configured")
	}
	for attempt := 0; attempt < 2; attempt++ {
		_, state, err := model.GetEnterpriseMemberProjection(answerAccountID)
		if err != nil || state == nil || state.Status != "ACTIVE" || state.ActiveGeneration == "" {
			return err
		}
		body, err := common.Marshal(map[string]any{"answer_account_id": answerAccountID, "observed_generation": state.ActiveGeneration,
			"event_stream": "relay-member-projection-v1", "consumed_source_sequence": state.AppliedSourceSequence})
		if err != nil {
			return err
		}
		path := "/api/internal/v1/relay/member-context/query"
		request, err := http.NewRequestWithContext(context.Background(), http.MethodPost, credential.BaseURL+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json")
		if err := signEnterpriseRequest(request, body, credential, ""); err != nil {
			return err
		}
		response, err := (&http.Client{Timeout: 10 * time.Second}).Do(request)
		if err != nil {
			return err
		}
		responseBody, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		_ = response.Body.Close()
		if readErr != nil {
			return readErr
		}
		if response.StatusCode != http.StatusOK {
			return fmt.Errorf("enterprise member context query returned status %d", response.StatusCode)
		}
		var snapshot EnterpriseMemberContextSnapshot
		if err := common.DecodeJsonStrict(responseBody, &snapshot); err != nil {
			return err
		}
		enterpriseID := ""
		if snapshot.EnterpriseID != nil {
			enterpriseID = *snapshot.EnterpriseID
		}
		if snapshot.AnswerAccountID != answerAccountID || snapshot.ObservedGeneration != state.ActiveGeneration ||
			snapshot.EventStream != "relay-member-projection-v1" || snapshot.CommittedSourceSequence < state.AppliedSourceSequence ||
			(snapshot.MembershipStatus != "ACTIVE" && snapshot.MembershipStatus != "NONE") ||
			(snapshot.MembershipStatus == "ACTIVE") != (enterpriseID != "") {
			return fmt.Errorf("enterprise member context response invariant mismatch")
		}
		if _, err := time.Parse(time.RFC3339Nano, snapshot.AsOf); err != nil {
			return fmt.Errorf("enterprise member context as_of is invalid")
		}
		_, err = model.ApplyEnterpriseProvisionMemberContext(answerAccountID, state.ActiveGeneration, enterpriseID,
			snapshot.MembershipStatus, snapshot.AggregateRevision, snapshot.CommittedSourceSequence)
		if err == nil {
			return nil
		}
		if err != model.ErrEnterpriseConflict {
			return err
		}
	}
	return fmt.Errorf("enterprise member projection generation changed during point query")
}

func deliverEnterpriseEvent(ctx context.Context, row model.EnterpriseEventOutbox) error {
	prefix := "RELAY_ENTERPRISE_EVENTS"
	if row.Destination == "agent_service" {
		prefix = "RELAY_AGENT_ENTERPRISE_EVENTS"
	}
	credential, err := loadEnterpriseCredential(prefix, true)
	if err != nil || credential == nil {
		return fmt.Errorf("%s delivery is not configured", row.Destination)
	}
	path := "/api/internal/v1/events"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, credential.BaseURL+path, strings.NewReader(row.Payload))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json")
	quotaSchema, err := enterpriseEventQuotaSchema(row.Payload)
	if err != nil {
		return err
	}
	if err := signEnterpriseRequest(request, []byte(row.Payload), credential, quotaSchema); err != nil {
		return err
	}
	client, closeIdle, err := enterpriseOutboundClient(credential, 15*time.Second)
	if err != nil {
		return err
	}
	defer closeIdle()
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Errorf("event destination returned status %d", response.StatusCode)
	}
	return nil
}

func enterpriseEventQuotaSchema(payload string) (string, error) {
	var envelope struct {
		Data struct {
			QuotaSchemaVersion *int `json:"quota_schema_version"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(payload), &envelope); err != nil {
		return "", fmt.Errorf("enterprise event payload is invalid: %w", err)
	}
	if envelope.Data.QuotaSchemaVersion == nil {
		return "", nil
	}
	schema := *envelope.Data.QuotaSchemaVersion
	if schema != 2 && schema != model.EnterpriseQuotaSchemaVersion {
		return "", fmt.Errorf("enterprise event quota schema is invalid")
	}
	return strconv.Itoa(schema), nil
}

func StartEnterpriseEventOutboxWorker() {
	if !enterprisePrefixConfigured("RELAY_ENTERPRISE_INBOUND") {
		return
	}
	go func() {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for range ticker.C {
			rows, err := model.ListPendingEnterpriseEventOutbox(25)
			if err != nil {
				continue
			}
			for _, row := range rows {
				if err := deliverEnterpriseEvent(context.Background(), row); err != nil {
					_ = model.RetryEnterpriseEventOutbox(row.ID, row.Attempts+1, err.Error())
					continue
				}
				_ = model.CompleteEnterpriseEventOutbox(row.ID)
			}
		}
	}()
}
