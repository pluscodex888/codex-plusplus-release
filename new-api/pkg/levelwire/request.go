package levelwire

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
)

const ProtocolHeader = "X-Answer-Level-Protocol"
const RoutingProtocolV2 = "user-routing/v2"

var routingV2Headers = []string{"X-Answer-Level-Query", "X-Answer-Level-Body-SHA256", "Idempotency-Key", "X-Answer-Routing-Source-ID", "X-Answer-Routing-Admin"}

// BindRequest seals the full business request while preserving legacy v1
// assertions for older data-plane consumers.
func BindRequest(request *http.Request, body []byte) error {
	if request == nil || request.URL == nil {
		return errors.New("routing request is missing")
	}
	query, err := url.ParseQuery(request.URL.RawQuery)
	if err != nil {
		return errors.New("invalid routing query")
	}
	digest := sha256.Sum256(body)
	request.Header.Set(ProtocolHeader, RoutingProtocolV2)
	request.Header.Set("X-Answer-Level-Method", request.Method)
	request.Header.Set("X-Answer-Level-Path", request.URL.EscapedPath())
	request.Header.Set("X-Answer-Level-Query", query.Encode())
	request.Header.Set("X-Answer-Level-Body-SHA256", hex.EncodeToString(digest[:]))
	return nil
}

func VerifyRequestBinding(request *http.Request, body []byte) error {
	digest := sha256.Sum256(body)
	return VerifyRequestDigest(request, hex.EncodeToString(digest[:]))
}

// VerifyRequestDigest accepts only a digest computed from the complete body by
// the trusted caller. It preserves every method/path/query binding check.
func VerifyRequestDigest(request *http.Request, digest string) error {
	if request == nil || request.URL == nil || request.Header.Get(ProtocolHeader) != RoutingProtocolV2 {
		return errors.New("routing v2 request binding is required")
	}
	decoded, err := hex.DecodeString(digest)
	if err != nil || len(decoded) != sha256.Size {
		return errors.New("routing request digest is invalid")
	}
	query, err := url.ParseQuery(request.URL.RawQuery)
	if err != nil {
		return errors.New("invalid routing query")
	}
	if request.Header.Get("X-Answer-Level-Method") != request.Method || request.Header.Get("X-Answer-Level-Path") != request.URL.EscapedPath() ||
		request.Header.Get("X-Answer-Level-Query") != query.Encode() || request.Header.Get("X-Answer-Level-Body-SHA256") != digest {
		return errors.New("routing request binding mismatch")
	}
	return nil
}
