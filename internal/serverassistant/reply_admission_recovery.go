package serverassistant

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/requesttrace"
)

const admissionLookupPath = "/codexpp/server-assistant/admission/lookup"
const admissionBodyHeader = "X-AiOpenTool-Assistant-Admission-Body-SHA256"
const admissionLookupHeader = "X-AiOpenTool-Assistant-Admission-Lookup"
const acceptedAdmissionSchema = "aiot.server-assistant.accepted.v1"
const pendingAdmissionSchema = "aiot.server-assistant.pending.v1"

func admissionMAC(secret string, fields ...string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(strings.Join(fields, "\n")))
	return hex.EncodeToString(mac.Sum(nil))
}

// recoverAcceptedAdmission only reads the receipt of the already-dispatched
// attempt. It never reissues POST, releases the envelope fence, changes model,
// or interprets missing/failed lookup as proof that execution did not start.
func recoverAcceptedAdmission(ctx context.Context, client *http.Client, endpoint, secret, nonce string, request []byte) *http.Response {
	if ctx.Err() != nil || client == nil || len(secret) < 32 || !admissionNoncePattern.MatchString(nonce) {
		return nil
	}
	target, err := url.Parse(endpoint)
	if err != nil || target.Host == "" || (target.Scheme != "http" && target.Scheme != "https") {
		return nil
	}
	originalPath := target.EscapedPath()
	target.Path, target.RawPath, target.RawQuery, target.Fragment = admissionLookupPath, "", "", ""
	digest := sha256.Sum256(request)
	bodySHA := hex.EncodeToString(digest[:])
	queryCtx, cancel := context.WithTimeout(ctx, 6*time.Minute)
	defer cancel()
	lookupClient := *client
	lookupClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for attempt := 0; attempt < 120; attempt++ {
		if queryCtx.Err() != nil {
			return nil
		}
		lookup, err := http.NewRequestWithContext(queryCtx, http.MethodGet, target.String(), nil)
		if err != nil {
			return nil
		}
		lookup.Header.Set("Authorization", "Bearer "+secret)
		lookup.Header.Set("Cache-Control", "no-store")
		lookup.Header.Set(admissionAttemptHeader, nonce)
		lookup.Header.Set(admissionBodyHeader, bodySHA)
		lookup.Header.Set(admissionLookupHeader, admissionMAC(secret, "aiot.server-assistant.lookup.v1", nonce, bodySHA, "POST", originalPath))
		response, err := requesttrace.Do(&lookupClient, lookup, false)
		if err != nil || response == nil {
			if response != nil && response.Body != nil {
				_ = response.Body.Close()
			}
			return nil
		}
		if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusAccepted {
			_ = response.Body.Close()
			return nil
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, (16<<10)+1))
		_ = response.Body.Close()
		if readErr != nil || len(raw) > 16<<10 {
			return nil
		}
		state := verifiedAcceptedAdmission(raw, nonce, bodySHA, originalPath, secret)
		if state == "accepted" && response.StatusCode == http.StatusOK {
			response.Body = io.NopCloser(bytes.NewReader(raw))
			return response
		}
		if state != "pending" || response.StatusCode != http.StatusAccepted {
			return nil
		}
		if attempt < 119 {
			timer := time.NewTimer(100 * time.Millisecond)
			select {
			case <-queryCtx.Done():
				timer.Stop()
				return nil
			case <-timer.C:
			}
		}
	}
	return nil
}

// Receipt signatures bind fields that the existing stream consumer uses.
// Missing, null, duplicate, differently typed and mismatched fields cannot
// become an accepted turn through permissive JSON zero values.
func verifiedAcceptedAdmission(raw []byte, nonce, bodySHA, originalPath, secret string) string {
	if len(secret) < 32 || !admissionNoncePattern.MatchString(nonce) || !admissionDigest(bodySHA) || !uniqueAdmissionJSON(raw) {
		return ""
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return ""
	}
	receipt, ok := value["admission_receipt"].(map[string]any)
	if !ok {
		return ""
	}
	get := func(object map[string]any, key string) (string, bool) {
		value, exists := object[key]
		text, typed := value.(string)
		return text, exists && typed
	}
	fields := map[string]string{}
	for _, key := range []string{"schema", "nonce", "request_sha256", "method", "path", "signature"} {
		text, exists := get(receipt, key)
		if !exists {
			return ""
		}
		fields[key] = text
	}
	if fields["nonce"] != nonce || fields["request_sha256"] != bodySHA || fields["method"] != "POST" || fields["path"] != originalPath {
		return ""
	}
	status, statusPresent := get(value, "status")
	if !statusPresent {
		return ""
	}
	var expected string
	if fields["schema"] == acceptedAdmissionSchema {
		turn, turnPresent := get(value, "turnId")
		boundTurn, boundTurnPresent := get(receipt, "turn_id")
		boundStatus, boundStatusPresent := get(receipt, "status")
		nativeSHA, nativePresent := get(receipt, "native_control_sha256")
		if !turnPresent || !boundTurnPresent || !boundStatusPresent || !nativePresent || !turnIDPattern.MatchString(turn) ||
			boundTurn != turn || boundStatus != status || (status != "accepted" && status != "completed_before_response") ||
			(nativeSHA != "" && !admissionDigest(nativeSHA)) {
			return ""
		}
		outerNativeSHA, outerNativePresent := get(value, "nativeControlSHA256")
		if _, exists := value["nativeControlSHA256"]; exists && !outerNativePresent {
			return ""
		}
		if outerNativeSHA != nativeSHA {
			return ""
		}
		expected = admissionMAC(secret, acceptedAdmissionSchema, nonce, bodySHA, "POST", originalPath, turn, status, nativeSHA)
	} else if fields["schema"] == pendingAdmissionSchema {
		state, present := get(receipt, "state")
		if !present || state != "pending" || status != "pending" {
			return ""
		}
		expected = admissionMAC(secret, pendingAdmissionSchema, nonce, bodySHA, "POST", originalPath, "pending")
	} else {
		return ""
	}
	actual, err := hex.DecodeString(fields["signature"])
	wanted, _ := hex.DecodeString(expected)
	if err != nil || len(actual) != sha256.Size || !hmac.Equal(actual, wanted) {
		return ""
	}
	if fields["schema"] == pendingAdmissionSchema {
		return "pending"
	}
	return "accepted"
}

func admissionDigest(value string) bool {
	if len(value) != 64 || strings.ToLower(value) != value {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

func uniqueAdmissionJSON(raw []byte) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || len(raw) > 16<<10 || trimmed[0] != '{' {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var read func(int) error
	read = func(depth int) error {
		if depth > 16 {
			return errors.New("admission JSON depth")
		}
		token, err := decoder.Token()
		if err != nil {
			return err
		}
		delim, composite := token.(json.Delim)
		if !composite {
			return nil
		}
		if delim != '{' && delim != '[' {
			return errors.New("admission JSON delimiter")
		}
		seen := map[string]bool{}
		for count := 0; decoder.More(); count++ {
			if count >= 64 {
				return errors.New("admission JSON member bound")
			}
			if delim == '{' {
				key, err := decoder.Token()
				name, typed := key.(string)
				if err != nil || !typed || seen[name] {
					return errors.New("admission JSON duplicate key")
				}
				seen[name] = true
			}
			if err := read(depth + 1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil || (delim == '{' && end != json.Delim('}')) || (delim == '[' && end != json.Delim(']')) {
			return errors.New("admission JSON end")
		}
		return nil
	}
	if read(0) != nil {
		return false
	}
	_, err := decoder.Token()
	return errors.Is(err, io.EOF)
}
