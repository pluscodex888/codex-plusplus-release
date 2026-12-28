package serverassistant

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

const admissionAttemptHeader = "X-AiOpenTool-Assistant-Admission-Nonce"
const admissionReceiptSchema = "aiot.server-assistant.prestart.v1"

var admissionNoncePattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func newAdmissionAttemptNonce() (string, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(nonce[:]), nil
}

// Initialization is the only authenticated pre-generation boundary in this
// protocol. A 5xx, a claimed outcome, or a signature for another attempt is
// never sufficient to release an uncertain model/tool dispatch.
func verifiedInitializationRejection(response, request []byte, nonce, secret string, status int) bool {
	if status < 500 || status > 599 || len(secret) < 32 || !admissionNoncePattern.MatchString(nonce) {
		return false
	}
	var body struct {
		Error struct {
			Code            string `json:"code"`
			ServerAssistant struct {
				Receipt struct {
					Schema        string `json:"schema"`
					Nonce         string `json:"nonce"`
					RequestSHA256 string `json:"request_sha256"`
					Method        string `json:"method"`
					Path          string `json:"path"`
					Phase         string `json:"phase"`
					Outcome       string `json:"generation_outcome"`
					Status        int    `json:"status"`
					Code          string `json:"code"`
					Signature     string `json:"signature"`
				} `json:"admission_receipt"`
			} `json:"server_assistant"`
		} `json:"error"`
	}
	if json.Unmarshal(response, &body) != nil {
		return false
	}
	r := body.Error.ServerAssistant.Receipt
	digest := sha256.Sum256(request)
	if r.Schema != admissionReceiptSchema || r.Nonce != nonce || r.RequestSHA256 != hex.EncodeToString(digest[:]) ||
		r.Method != "POST" || r.Path != defaultHandoffPath || r.Phase != "initialization" || r.Outcome != "not_started" ||
		r.Status != status || r.Code == "" || r.Code != body.Error.Code || strings.ContainsAny(r.Code, "\r\n") {
		return false
	}
	signature, err := hex.DecodeString(r.Signature)
	if err != nil || len(signature) != sha256.Size {
		return false
	}
	message := strings.Join([]string{r.Schema, r.Nonce, r.RequestSHA256, r.Method, r.Path, r.Phase, r.Outcome, strconv.Itoa(r.Status), r.Code}, "\n")
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(message))
	return hmac.Equal(signature, mac.Sum(nil))
}
