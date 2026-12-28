package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	// Loopback IPC no longer imposes a business-context byte limit. Requests
	// larger than one frame are sent as authenticated 768 KiB chunks. The
	// websocket parser retains a frame safety bound; it is not a context limit.
	bridgeLocalBodyLimit         = 0
	bridgeWebSocketMaxFrameBytes = 64 * 1024 * 1024
	// A logical loopback request may be larger than the legacy single-request
	// envelope.  Each chunk stays well below the 1 MiB business-frame budget so
	// HTTP/protobuf/header overhead cannot make a boundary request fail.
	bridgeLocalChunkBytes       = 768 * 1024
	bridgeLocalMaxChunkCount    = 65536
	bridgeLocalMaxReassembly    = 256 * 1024 * 1024
	bridgeLocalChunkIdleTimeout = 30 * time.Second
	bridgeLocalCompletedTTL     = 5 * time.Minute
	bridgeLocalMaxCompleted     = 4096
	bridgeDefaultMaxFrameBytes  = 1 << 20
	// Zero advertises that business context is governed by the model token
	// window, not by a gateway byte budget.
	bridgeDefaultMaxContextBytes    = 0
	bridgeConnectTimeout            = 30 * time.Second
	bridgePendingBuffer             = 128
	bridgePendingDeliveryTimeout    = 5 * time.Second
	bridgeTerminalRouteReadyTimeout = 8 * time.Second
	bridgeStreamingTailLimit        = 4096
	bridgeLatencyPingInterval       = 15 * time.Second
	bridgeLatencyPongTimeout        = 45 * time.Second
)

const bridgeLatencyPingPayloadPrefix = "codexpp-latency-v1:"

var bridgeAgentInstanceIDPattern = regexp.MustCompile(
	`^[0-9a-f]{8}-[0-9a-f]{4}-[1-8][0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`,
)

var bridgeResidentDiagnosticMu sync.Mutex
var bridgeBusinessConnectionGeneration atomic.Uint64

func bridgeDiagnosticRequestID(headers http.Header) string {
	value := strings.ToLower(strings.TrimSpace(headers.Get("X-CodexPP-Bridge-Diagnostic-ID")))
	if !bridgeAgentInstanceIDPattern.MatchString(value) {
		return ""
	}
	return value
}

func emitBridgeResidentDiagnostic(event, status string, detail map[string]interface{}) {
	line := formatBridgeResidentDiagnostic(event, status, detail)
	if line == "" {
		return
	}
	bridgeResidentDiagnosticMu.Lock()
	defer bridgeResidentDiagnosticMu.Unlock()
	fmt.Fprint(os.Stderr, line)
}

func formatBridgeResidentDiagnostic(event, status string, detail map[string]interface{}) string {
	code := ""
	reason := ""
	if strings.HasSuffix(event, "bridge-resident-disconnect") && status == "failed" {
		code = "bridge_connection_closed"
		if value, ok := detail["reason"].(string); ok {
			reason = sanitizeDiagnostic(value)
		}
	}
	switch status {
	case "started":
		if code == "" {
			code = "bridge_connect_started"
		}
	case "ok":
		if code == "" {
			code = "bridge_connect_ok"
		}
	case "failed":
		if code == "" {
			code = "bridge_connect_failed"
		}
	}
	if code == "" || (!strings.HasSuffix(event, "bridge-resident-connect") &&
		!strings.HasSuffix(event, "bridge-resident-disconnect")) {
		return ""
	}
	if attempt, ok := detail["attempt"].(int); ok {
		reason = appendBridgeDiagnosticPart(reason, fmt.Sprintf("attempt_%d", attempt))
	}
	if generation, ok := detail["generation"].(uint64); ok {
		reason = appendBridgeDiagnosticPart(reason, fmt.Sprintf("generation_%d", generation))
	}
	if reason == "" {
		reason = "attempt_0"
	}
	if delay, ok := detail["retryDelayMs"].(int64); ok {
		reason += fmt.Sprintf("_delay_%d", delay)
	}
	if errorCode, ok := detail["errorCode"].(string); ok && errorCode != "" {
		reason += "_" + sanitizeDiagnostic(errorCode)
	}
	reason = strings.Map(func(value rune) rune {
		if (value >= 'a' && value <= 'z') || (value >= '0' && value <= '9') || value == '_' {
			return value
		}
		return '_'
	}, strings.ToLower(reason))
	if len(reason) > 96 {
		reason = reason[:96]
	}
	return fmt.Sprintf("CODEXPP_DIAGNOSTIC %s %s\n", code, reason)
}

type bridgeLocalServer struct {
	credential           *bridgeCredentialAgent
	listener             net.Listener
	server               *http.Server
	token                string
	manager              *bridgeBusinessManager
	terminalRouteMu      sync.Mutex
	terminalRoute        *terminalRoutePipeServer
	terminalRouteFactory func(func([]byte) error) (*terminalRoutePipeServer, error)
	closed               bool
	closeOnce            sync.Once
	chunkMu              sync.Mutex
	chunkAssemblies      map[string]*bridgeChunkAssembly
	chunkCompleted       map[string]time.Time
	chunkStop            chan struct{}
	chunkDone            chan struct{}
}

const (
	bridgeChunkedHeader        = "X-CodexPP-Bridge-Chunked"
	bridgeChunkRequestIDHeader = "X-CodexPP-Bridge-Request-ID"
	bridgeChunkIndexHeader     = "X-CodexPP-Bridge-Chunk-Index"
	bridgeChunkCountHeader     = "X-CodexPP-Bridge-Chunk-Count"
	bridgeChunkTotalHeader     = "X-CodexPP-Bridge-Total-Bytes"
	bridgeChunkSHAHeader       = "X-CodexPP-Bridge-Body-SHA256"
	bridgeChunkAckHeader       = "X-CodexPP-Bridge-Chunk-Ack"
)

type bridgeChunkMetadata struct {
	requestID  string
	index      int
	count      int
	totalBytes int64
	sha256     string
}

type bridgeChunkAssembly struct {
	metadata          bridgeChunkMetadata
	method            string
	path              string
	configFingerprint string
	businessIdentity  string
	chunks            map[int][]byte
	receivedBytes     int64
	lastActivity      time.Time
}

func sameBridgeChunkMetadata(left, right bridgeChunkMetadata) bool {
	return left.requestID == right.requestID &&
		left.count == right.count &&
		left.totalBytes == right.totalBytes &&
		left.sha256 == right.sha256
}

func parseBridgeChunkMetadata(request *http.Request) (bridgeChunkMetadata, bool, error) {
	marker := strings.TrimSpace(request.Header.Get(bridgeChunkedHeader))
	if marker == "" {
		return bridgeChunkMetadata{}, false, nil
	}
	if marker != "v1" {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_header_invalid")
	}
	requestID := strings.ToLower(strings.TrimSpace(request.Header.Get(bridgeChunkRequestIDHeader)))
	if !bridgeAgentInstanceIDPattern.MatchString(requestID) {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_header_invalid")
	}
	parseUint := func(name string, max uint64) (uint64, error) {
		raw := strings.TrimSpace(request.Header.Get(name))
		if raw == "" || !regexp.MustCompile(`^[0-9]{1,20}$`).MatchString(raw) {
			return 0, errors.New("bridge_chunk_header_invalid")
		}
		value, err := strconv.ParseUint(raw, 10, 64)
		if err != nil || value > max {
			return 0, errors.New("bridge_chunk_header_invalid")
		}
		return value, nil
	}
	index, err := parseUint(bridgeChunkIndexHeader, bridgeLocalMaxChunkCount-1)
	if err != nil {
		return bridgeChunkMetadata{}, true, err
	}
	count, err := parseUint(bridgeChunkCountHeader, bridgeLocalMaxChunkCount)
	if err != nil || count == 0 || index >= count {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_index_invalid")
	}
	total, err := parseUint(bridgeChunkTotalHeader, bridgeLocalMaxReassembly)
	if err != nil {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_total_too_large")
	}
	// Every v1 chunk is nonempty and at most bridgeLocalChunkBytes. Reject
	// impossible assemblies before allocating their index map or reading input.
	if total < count || total > count*uint64(bridgeLocalChunkBytes) {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_total_invalid")
	}
	sha := strings.ToLower(strings.TrimSpace(request.Header.Get(bridgeChunkSHAHeader)))
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sha) {
		return bridgeChunkMetadata{}, true, errors.New("bridge_chunk_header_invalid")
	}
	return bridgeChunkMetadata{
		requestID:  requestID,
		index:      int(index),
		count:      int(count),
		totalBytes: int64(total),
		sha256:     sha,
	}, true, nil
}

func clearBridgeChunkAssembly(assembly *bridgeChunkAssembly) {
	if assembly == nil {
		return
	}
	for index, chunk := range assembly.chunks {
		clearBytes(chunk)
		delete(assembly.chunks, index)
	}
	assembly.chunks = nil
}

func (s *bridgeLocalServer) acceptBridgeChunk(config bridgeBusinessConfig, request *http.Request, metadata bridgeChunkMetadata, chunk []byte) ([]byte, bool, error) {
	if len(chunk) == 0 || int64(len(chunk)) > bridgeLocalChunkBytes || int64(len(chunk)) > metadata.totalBytes {
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_total_too_large")
	}
	if request.ContentLength >= 0 && request.ContentLength != int64(len(chunk)) {
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_header_invalid")
	}
	now := time.Now()
	method := strings.ToUpper(strings.TrimSpace(request.Method))
	path := request.URL.Path
	fingerprint := config.fingerprint()
	// The final HTTP request supplies these business headers to Serve. Bind
	// them across the whole upload so its body cannot move to another session
	// or idempotency key just because the completing fragment arrived last.
	businessIdentity := strings.Join([]string{
		strings.TrimSpace(request.Header.Get("Session_id")),
		request.Header.Get("X-CodexPP-Session-Id"),
		request.Header.Get(bridgeModelIdentityLocalHeader),
		strings.Join(request.Header.Values(bridgeClientCommonHeader), "\x01"),
		strings.Join(request.Header.Values(bridgeClientCommonAcceptHeader), "\x01"),
		bridgeDiagnosticRequestID(request.Header),
		strings.TrimSpace(request.Header.Get("Idempotency-Key")),
		strings.TrimSpace(request.Header.Get("X-Image-Queue-ID")),
	}, "\x00")
	s.chunkMu.Lock()
	defer s.chunkMu.Unlock()
	if s.chunkAssemblies == nil {
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_reassembly_limit")
	}
	if _, completed := s.chunkCompleted[metadata.requestID]; completed {
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_request_already_completed")
	}
	assembly := s.chunkAssemblies[metadata.requestID]
	if assembly == nil {
		if len(s.chunkAssemblies) >= 32 || len(s.chunkCompleted)+len(s.chunkAssemblies) >= bridgeLocalMaxCompleted {
			clearBytes(chunk)
			return nil, false, errors.New("bridge_chunk_reassembly_limit")
		}
		assembly = &bridgeChunkAssembly{
			metadata:          metadata,
			method:            method,
			path:              path,
			configFingerprint: fingerprint,
			businessIdentity:  businessIdentity,
			chunks:            make(map[int][]byte),
			lastActivity:      now,
		}
		s.chunkAssemblies[metadata.requestID] = assembly
	} else if !sameBridgeChunkMetadata(assembly.metadata, metadata) || assembly.method != method || assembly.path != path || assembly.configFingerprint != fingerprint || assembly.businessIdentity != businessIdentity {
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_metadata_mismatch")
	}
	assembly.lastActivity = now
	if previous, exists := assembly.chunks[metadata.index]; exists {
		if bytes.Equal(previous, chunk) {
			clearBytes(chunk)
			return nil, false, nil
		}
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_duplicate_conflict")
	}
	if assembly.receivedBytes+int64(len(chunk)) > metadata.totalBytes {
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_total_too_large")
	}
	// Bound total resident partial bytes, not only each individual request.
	// Completed bodies have one additional bounded copy during dispatch.
	residentBytes := int64(len(chunk))
	for _, active := range s.chunkAssemblies {
		residentBytes += active.receivedBytes
	}
	if residentBytes > bridgeLocalMaxReassembly {
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		clearBytes(chunk)
		return nil, false, errors.New("bridge_chunk_reassembly_limit")
	}
	assembly.chunks[metadata.index] = chunk
	assembly.receivedBytes += int64(len(chunk))
	if len(assembly.chunks) != metadata.count {
		return nil, false, nil
	}
	if assembly.receivedBytes != metadata.totalBytes {
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		return nil, false, errors.New("bridge_chunk_total_invalid")
	}
	body := make([]byte, metadata.totalBytes)
	offset := 0
	for index := 0; index < metadata.count; index++ {
		part, exists := assembly.chunks[index]
		if !exists {
			clearBytes(body)
			clearBridgeChunkAssembly(assembly)
			delete(s.chunkAssemblies, metadata.requestID)
			return nil, false, errors.New("bridge_chunk_reassembly_missing")
		}
		copy(body[offset:], part)
		offset += len(part)
	}
	digest := sha256.Sum256(body)
	if hex.EncodeToString(digest[:]) != metadata.sha256 {
		clearBytes(body)
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, metadata.requestID)
		return nil, false, errors.New("bridge_chunk_digest_mismatch")
	}
	clearBridgeChunkAssembly(assembly)
	delete(s.chunkAssemblies, metadata.requestID)
	if s.chunkCompleted == nil {
		s.chunkCompleted = make(map[string]time.Time)
	}
	// A lost final response has an unknown business outcome. During the local
	// replay window reject redispatch; the stable diagnostic/idempotency ID
	// also lets the gateway reconcile the original operation after that window.
	// A zero timestamp denotes a dispatch that is still in flight. A long
	// queue/upload/model generation must not age out its replay protection.
	s.chunkCompleted[metadata.requestID] = time.Time{}
	return body, true, nil
}

func (s *bridgeLocalServer) finishBridgeChunkRequest(requestID string) {
	s.chunkMu.Lock()
	defer s.chunkMu.Unlock()
	if completedAt, exists := s.chunkCompleted[requestID]; exists && completedAt.IsZero() {
		s.chunkCompleted[requestID] = time.Now()
	}
}

func (s *bridgeLocalServer) cleanupBridgeChunks(now time.Time) {
	s.chunkMu.Lock()
	defer s.chunkMu.Unlock()
	for requestID, assembly := range s.chunkAssemblies {
		if now.Sub(assembly.lastActivity) < bridgeLocalChunkIdleTimeout {
			continue
		}
		clearBridgeChunkAssembly(assembly)
		delete(s.chunkAssemblies, requestID)
	}
	for requestID, completedAt := range s.chunkCompleted {
		if !completedAt.IsZero() && now.Sub(completedAt) >= bridgeLocalCompletedTTL {
			delete(s.chunkCompleted, requestID)
		}
	}
}

func (s *bridgeLocalServer) bridgeChunkCleanupLoop() {
	defer close(s.chunkDone)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.cleanupBridgeChunks(time.Now())
		case <-s.chunkStop:
			return
		}
	}
}

func newBridgeLocalServer(credential *bridgeCredentialAgent) (*bridgeLocalServer, error) {
	if credential == nil {
		return nil, errors.New("bridge_credential_agent_missing")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, errors.New("bridge_local_listen_failed")
	}
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		listener.Close()
		return nil, errors.New("bridge_local_token_failed")
	}
	local := &bridgeLocalServer{
		credential:           credential,
		listener:             listener,
		token:                hex.EncodeToString(tokenBytes),
		manager:              newBridgeBusinessManager(credential),
		terminalRouteFactory: newTerminalRoutePipeServer,
		chunkAssemblies:      make(map[string]*bridgeChunkAssembly),
		chunkStop:            make(chan struct{}),
		chunkDone:            make(chan struct{}),
	}
	if runtime.GOOS == "windows" {
		terminalRoute, routeErr := local.terminalRouteFactory(local.manager.SendTerminalRoute)
		if routeErr != nil {
			listener.Close()
			return nil, routeErr
		}
		local.terminalRoute = terminalRoute
		local.manager.SetTerminalRoutePipe(terminalRoute)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/", local.handle)
	local.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 * 1024,
	}
	go func() {
		_ = local.server.Serve(listener)
	}()
	go local.bridgeChunkCleanupLoop()
	return local, nil
}

func (s *bridgeLocalServer) Endpoint() controlResponse {
	s.terminalRouteMu.Lock()
	defer s.terminalRouteMu.Unlock()
	if s.closed {
		return failure("bridge_local_endpoint_closed")
	}
	response := controlResponse{
		"ok":           true,
		"host":         "127.0.0.1",
		"port":         s.listener.Addr().(*net.TCPAddr).Port,
		"local_token":  s.token,
		"secret_owner": "go-user-process",
	}
	if s.terminalRoute != nil {
		response["terminal_route"] = s.terminalRoute.Capability()
	}
	return response
}

func (s *bridgeLocalServer) RotateTerminalRoute() (terminalRoutePipeCapability, error) {
	s.terminalRouteMu.Lock()
	defer s.terminalRouteMu.Unlock()
	if s.closed {
		return terminalRoutePipeCapability{}, errors.New("bridge_local_endpoint_closed")
	}
	if runtime.GOOS != "windows" {
		return terminalRoutePipeCapability{}, errors.New("terminal_route_pipe_windows_required")
	}
	if s.terminalRouteFactory == nil {
		return terminalRoutePipeCapability{}, errors.New("terminal_route_pipe_factory_missing")
	}
	previous := s.terminalRoute
	for attempt := 0; attempt < 4; attempt++ {
		candidate, err := s.terminalRouteFactory(s.manager.SendTerminalRoute)
		if err != nil {
			return terminalRoutePipeCapability{}, err
		}
		if candidate == nil {
			return terminalRoutePipeCapability{}, errors.New("terminal_route_pipe_factory_failed")
		}
		if !terminalRouteServerIsFresh(previous, candidate) {
			candidate.Close()
			continue
		}
		capability := candidate.Capability()
		s.manager.SetTerminalRoutePipe(candidate)
		s.terminalRoute = candidate
		if previous != nil {
			previous.Close()
		}
		return capability, nil
	}
	return terminalRoutePipeCapability{}, errors.New("terminal_route_pipe_freshness_failed")
}

func (s *bridgeLocalServer) CloseTerminalRoute(
	expectedGeneration string,
) (closed, superseded bool, err error) {
	generation, parseErr := strconv.ParseUint(expectedGeneration, 10, 64)
	if parseErr != nil || generation == 0 ||
		strconv.FormatUint(generation, 10) != expectedGeneration {
		return false, false, errors.New("terminal_route_pipe_generation_invalid")
	}
	s.terminalRouteMu.Lock()
	defer s.terminalRouteMu.Unlock()
	if s.closed {
		return false, false, errors.New("bridge_local_endpoint_closed")
	}
	current := s.terminalRoute
	if current == nil {
		return false, false, nil
	}
	if current.generation != generation {
		// A newer rotate already closed the requested generation. Exact old
		// cleanup must not tear down that newer generation.
		return false, true, nil
	}
	s.manager.SetTerminalRoutePipe(nil)
	s.terminalRoute = nil
	current.Close()
	return true, false, nil
}

func (s *bridgeLocalServer) SuspendTerminalRoute() (bool, error) {
	s.terminalRouteMu.Lock()
	defer s.terminalRouteMu.Unlock()
	if s.closed {
		return false, errors.New("bridge_local_endpoint_closed")
	}
	current := s.terminalRoute
	if current == nil {
		return false, nil
	}
	// Suspending the mobile route must not disturb the resident business WSS.
	// A later managed Host generation must explicitly rotate a fresh lease.
	s.manager.SetTerminalRoutePipe(nil)
	s.terminalRoute = nil
	current.Close()
	return true, nil
}

func terminalRouteServerIsFresh(previous, candidate *terminalRoutePipeServer) bool {
	if candidate == nil || candidate.path == "" || candidate.generation == 0 {
		return false
	}
	candidate.secretMu.RLock()
	defer candidate.secretMu.RUnlock()
	if len(candidate.secret) != 32 {
		return false
	}
	if previous == nil {
		return true
	}
	if candidate.path == previous.path || candidate.generation == previous.generation {
		return false
	}
	previous.secretMu.RLock()
	defer previous.secretMu.RUnlock()
	return len(previous.secret) != len(candidate.secret) ||
		subtle.ConstantTimeCompare(previous.secret, candidate.secret) != 1
}

func terminalRouteCapabilityIsFresh(previous, candidate terminalRoutePipeCapability) bool {
	return candidate.PipePath != "" &&
		candidate.Generation != "" &&
		candidate.BootstrapSecret != "" &&
		candidate.PipePath != previous.PipePath &&
		candidate.Generation != previous.Generation &&
		candidate.BootstrapSecret != previous.BootstrapSecret
}

func (s *bridgeLocalServer) Close() {
	s.closeOnce.Do(func() {
		s.terminalRouteMu.Lock()
		s.closed = true
		s.token = ""
		terminalRoute := s.terminalRoute
		s.terminalRoute = nil
		s.manager.SetTerminalRoutePipe(nil)
		s.terminalRouteMu.Unlock()
		if terminalRoute != nil {
			terminalRoute.Close()
		}
		s.manager.Close()
		s.chunkMu.Lock()
		for requestID, assembly := range s.chunkAssemblies {
			clearBridgeChunkAssembly(assembly)
			delete(s.chunkAssemblies, requestID)
		}
		chunkStop := s.chunkStop
		s.chunkMu.Unlock()
		if chunkStop != nil {
			close(chunkStop)
			select {
			case <-s.chunkDone:
			case <-time.After(time.Second):
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = s.server.Shutdown(ctx)
		_ = s.listener.Close()
	})
}

func (s *bridgeLocalServer) handle(writer http.ResponseWriter, request *http.Request) {
	if request.RemoteAddr == "" || !strings.HasPrefix(request.RemoteAddr, "127.0.0.1:") {
		http.Error(writer, "loopback required", http.StatusForbidden)
		return
	}
	s.terminalRouteMu.Lock()
	token := s.token
	closed := s.closed
	s.terminalRouteMu.Unlock()
	if closed {
		http.Error(writer, "bridge closed", http.StatusServiceUnavailable)
		return
	}
	provided := request.Header.Get("X-CodexPP-Bridge-Local-Token")
	if len(provided) != len(token) || subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
		http.Error(writer, "unauthorized", http.StatusUnauthorized)
		return
	}
	if request.URL.Path == "/_codexpp/reset" && request.Method == http.MethodPost {
		s.chunkMu.Lock()
		for requestID, assembly := range s.chunkAssemblies {
			clearBridgeChunkAssembly(assembly)
			delete(s.chunkAssemblies, requestID)
		}
		s.chunkMu.Unlock()
		s.manager.Reset()
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	config, err := bridgeConfigFromLocalRequest(request)
	if err != nil {
		writeBridgeLocalError(writer, http.StatusBadRequest, err)
		return
	}
	chunkMetadata, chunked, err := parseBridgeChunkMetadata(request)
	if err != nil {
		status := http.StatusBadRequest
		if err.Error() == "bridge_chunk_total_too_large" {
			status = http.StatusRequestEntityTooLarge
		}
		writeBridgeLocalError(writer, status, err)
		return
	}
	readLimit := int64(^uint64(0) >> 1)
	if strings.HasPrefix(request.URL.Path, "/_codexpp/team/") {
		readLimit = bridgeTeamControlPayloadLimit + 1
		if request.URL.Path == "/_codexpp/team/dispatch" {
			readLimit = bridgeTeamDispatchPayloadLimit + 1
			if chunked {
				writeBridgeLocalError(writer, http.StatusBadRequest, errors.New("team_dispatch_invalid"))
				return
			}
		}
		if chunked && chunkMetadata.totalBytes > bridgeTeamControlPayloadLimit {
			writeBridgeLocalError(writer, http.StatusRequestEntityTooLarge, errors.New("team_control_body_invalid"))
			return
		}
	}
	if chunked {
		readLimit = int64(bridgeLocalChunkBytes) + 1
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, readLimit))
	if diagnosticID := bridgeDiagnosticRequestID(request.Header); diagnosticID != "" {
		writer.Header().Set("X-CodexPP-Bridge-Diagnostic-ID", diagnosticID)
	}
	writer.Header().Set("X-CodexPP-Bridge-Local-Body-Limit-Bytes", strconv.Itoa(bridgeLocalBodyLimit))
	observedBodyBytes := int64(len(body))
	if request.ContentLength > observedBodyBytes {
		observedBodyBytes = request.ContentLength
	}
	writer.Header().Set("X-CodexPP-Bridge-Local-Body-Observed-Bytes", strconv.FormatInt(observedBodyBytes, 10))
	if err != nil || (chunked && len(body) > bridgeLocalChunkBytes) {
		clearBytes(body)
		code := "bridge_local_body_too_large"
		if chunked {
			code = "bridge_chunk_total_too_large"
		}
		writeBridgeLocalError(writer, http.StatusRequestEntityTooLarge, errors.New(code))
		return
	}
	if chunked {
		if bridgeDiagnosticRequestID(request.Header) == "" {
			request.Header.Set("X-CodexPP-Bridge-Diagnostic-ID", chunkMetadata.requestID)
		}
		var complete bool
		var chunkErr error
		body, complete, chunkErr = s.acceptBridgeChunk(config, request, chunkMetadata, body)
		if chunkErr != nil {
			status := http.StatusBadRequest
			if chunkErr.Error() == "bridge_chunk_total_too_large" || chunkErr.Error() == "bridge_chunk_reassembly_limit" {
				status = http.StatusRequestEntityTooLarge
			} else if chunkErr.Error() == "bridge_chunk_request_already_completed" {
				status = http.StatusConflict
			}
			writeBridgeLocalError(writer, status, chunkErr)
			return
		}
		if !complete {
			writer.Header().Set(bridgeChunkAckHeader, strconv.Itoa(chunkMetadata.index))
			writer.Header().Set("X-CodexPP-Bridge-Chunked", "v1")
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		observedBodyBytes = chunkMetadata.totalBytes
		writer.Header().Set("X-CodexPP-Bridge-Local-Body-Observed-Bytes", strconv.FormatInt(observedBodyBytes, 10))
		writer.Header().Set("X-CodexPP-Bridge-Chunked", "v1")
		writer.Header().Set("X-CodexPP-Bridge-Chunk-Count", strconv.Itoa(chunkMetadata.count))
		writer.Header().Set("X-CodexPP-Bridge-Chunk-Bytes", strconv.FormatInt(chunkMetadata.totalBytes, 10))
		writer.Header().Set("X-CodexPP-Bridge-Chunk-Reassembled", "true")
		defer s.finishBridgeChunkRequest(chunkMetadata.requestID)
		defer clearBytes(body)
	} else {
		defer clearBytes(body)
	}
	client, err := s.manager.Client(config)
	if err != nil {
		writeBridgeLocalError(writer, http.StatusBadGateway, err)
		return
	}
	if request.URL.Path == "/_codexpp/resident/start" && request.Method == http.MethodPost {
		ctx, cancel := context.WithTimeout(request.Context(), bridgeConnectTimeout)
		defer cancel()
		if err := client.EnsureResident(ctx); err != nil {
			writeBridgeLocalError(writer, http.StatusBadGateway, err)
			return
		}
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	if request.URL.Path == "/_codexpp/resident/terminal-start" && request.Method == http.MethodPost {
		client.StartResident()
		ctx, cancel := context.WithTimeout(request.Context(), bridgeConnectTimeout)
		defer cancel()
		if err := client.EnsureTerminalRoute(ctx); err != nil {
			writeBridgeLocalError(writer, http.StatusServiceUnavailable, err)
			return
		}
		writer.WriteHeader(http.StatusNoContent)
		return
	}
	if request.URL.Path == "/_codexpp/evidence/connection" && request.Method == http.MethodGet {
		writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		writer.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(writer).Encode(client.ConnectionEvidenceSnapshot())
		return
	}
	if request.URL.Path == "/_codexpp/status/latency" && request.Method == http.MethodGet {
		writer.Header().Set("Content-Type", "application/json; charset=utf-8")
		writer.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(writer).Encode(client.ConnectionLatencySnapshot())
		return
	}
	if strings.HasPrefix(request.URL.Path, "/_codexpp/team/") {
		if err := client.ServeTeamControl(request.Context(), writer, request.Method, request.URL.RequestURI(), body); err != nil {
			if !responseAlreadyWritten(writer) {
				writeBridgeLocalError(writer, http.StatusBadGateway, err)
			}
		}
		return
	}
	businessPath := request.URL.Path
	if businessPath == bridgeContextSummaryStatusPath || businessPath == bridgeCheckpointCapabilitiesPath || businessPath == bridgeCheckpointImportPath {
		businessPath = request.URL.RequestURI()
	}
	if err := client.Serve(request.Context(), writer, request.Method, businessPath, request.Header, body); err != nil {
		if !responseAlreadyWritten(writer) {
			writeBridgeLocalError(writer, http.StatusBadGateway, err)
		}
	}
}

type bridgeResponseRecorder interface {
	Written() bool
}

func responseAlreadyWritten(writer http.ResponseWriter) bool {
	if recorder, ok := writer.(bridgeResponseRecorder); ok {
		return recorder.Written()
	}
	// net/http does not expose this state. Bridge streaming errors are encoded
	// into the already-open event stream by Serve and return nil.
	return false
}

func writeBridgeLocalError(writer http.ResponseWriter, status int, err error) {
	var detailed *bridgeDetailedError
	if errors.As(err, &detailed) {
		writeBridgeStreamingHTTPError(writer, status, detailed.code, bridgeFailureBody(detailed.code, err, bridgeWriterRequestID(writer)))
		return
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(map[string]string{
		"error": sanitizeDiagnostic(err.Error()),
	})
}

type bridgeBusinessConfig struct {
	Request bridgeControlRequest
}

func bridgeConfigFromLocalRequest(request *http.Request) (bridgeBusinessConfig, error) {
	encoded := strings.TrimSpace(request.Header.Get("X-CodexPP-Bridge-Config"))
	if encoded == "" || len(encoded) > 16*1024 {
		return bridgeBusinessConfig{}, errors.New("bridge_local_config_missing")
	}
	body, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return bridgeBusinessConfig{}, errors.New("bridge_local_config_invalid")
	}
	var value bridgeControlRequest
	if err := json.Unmarshal(body, &value); err != nil {
		return bridgeBusinessConfig{}, errors.New("bridge_local_config_invalid")
	}
	value.AccessToken = ""
	value.RefreshToken = ""
	if value.StatePath == "" || value.KeyPath == "" || value.BaseURL == "" || value.DeviceID == "" || value.ClientVersion == "" {
		return bridgeBusinessConfig{}, errors.New("bridge_local_config_fields_missing")
	}
	if value.AgentInstanceID != "" &&
		!bridgeAgentInstanceIDPattern.MatchString(value.AgentInstanceID) {
		return bridgeBusinessConfig{}, errors.New("bridge_agent_instance_invalid")
	}
	if value.Platform != "windows" && value.Platform != "macos" {
		return bridgeBusinessConfig{}, errors.New("bridge_platform_invalid")
	}
	if value.Route != "direct" && value.Route != "multinode" {
		return bridgeBusinessConfig{}, errors.New("bridge_route_invalid")
	}
	if value.Route == "multinode" {
		if value.ProxyHost != "127.0.0.1" || value.ProxyPort < 1 || value.ProxyPort > 65535 ||
			value.ProxyUsername == "" || value.ProxyPassword == "" {
			return bridgeBusinessConfig{}, errors.New("bridge_local_proxy_invalid")
		}
	}
	return bridgeBusinessConfig{Request: value}, nil
}

func (c bridgeBusinessConfig) fingerprint() string {
	request := c.Request
	hash := sha256Bytes([]byte(strings.Join([]string{
		request.StatePath,
		request.KeyPath,
		request.BaseURL,
		request.DeviceID,
		request.AgentInstanceID,
		request.ClientVersion,
		request.Platform,
		request.Route,
		request.ProxyHost,
		strconv.Itoa(request.ProxyPort),
		request.ProxyUsername,
		request.ProxyPassword,
		strconv.FormatBool(request.TeamContextEnabled),
		strconv.FormatBool(request.TeamResultRecoveryEnabled),
		strconv.FormatBool(request.TeamDispatchEnabled),
	}, "\x00")))
	return hex.EncodeToString(hash)
}

type bridgeBusinessManager struct {
	mu            sync.Mutex
	credential    *bridgeCredentialAgent
	fingerprint   string
	client        *bridgeBusinessClient
	terminalRoute *terminalRoutePipeServer
}

func (m *bridgeBusinessManager) SetTerminalRoutePipe(route *terminalRoutePipeServer) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.terminalRoute = route
	if m.client != nil {
		m.client.SetTerminalRoutePipe(route)
	}
}

func (m *bridgeBusinessManager) SendTerminalRoute(payload []byte) error {
	m.mu.Lock()
	client := m.client
	m.mu.Unlock()
	if client == nil {
		return errors.New("bridge_terminal_route_unavailable")
	}
	return client.SendTerminalRoute(payload)
}

func newBridgeBusinessManager(credential *bridgeCredentialAgent) *bridgeBusinessManager {
	return &bridgeBusinessManager{credential: credential}
}

func (m *bridgeBusinessManager) Client(config bridgeBusinessConfig) (*bridgeBusinessClient, error) {
	fingerprint := config.fingerprint()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil && m.fingerprint == fingerprint {
		return m.client, nil
	}
	if m.client != nil {
		m.client.Close()
	}
	client := newBridgeBusinessClient(m.credential, config.Request)
	client.SetTerminalRoutePipe(m.terminalRoute)
	m.client = client
	m.fingerprint = fingerprint
	return client, nil
}

func (m *bridgeBusinessManager) Reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.client != nil {
		m.client.Close()
	}
	m.client = nil
	m.fingerprint = ""
}

func (m *bridgeBusinessManager) Close() {
	m.Reset()
}

type bridgeIncoming struct {
	method uint64
	final  bool
	plain  []byte
	err    error
}

type bridgePending struct {
	channel          chan bridgeIncoming
	mu               sync.Mutex
	closed           bool
	deliveryStop     chan struct{}
	deliveryStopInit sync.Once
	deliveryStopOnce sync.Once
}

// Separate signalling from the channel-close mutex: delivery may be holding
// that mutex while it waits for a full consumer queue. Closing must wake it
// before acquiring the mutex, otherwise cancellation inherits that wait.
func (p *bridgePending) deliveryStopSignal() chan struct{} {
	p.deliveryStopInit.Do(func() { p.deliveryStop = make(chan struct{}) })
	return p.deliveryStop
}

type bridgeBusinessConnection struct {
	teamReadNegotiated                 bool
	teamReadSlots                      chan struct{}
	teamContextNegotiated              bool
	teamResultRecoveryNegotiated       bool
	teamProjectMetadataNegotiated      bool
	teamHandoffACKRecoveryNegotiated   bool
	teamHandoffACKValidationNegotiated bool
	teamTaskBudgetRecoveryNegotiated   bool
	teamDispatchNegotiated             bool
	teamControlSlots                   chan struct{}
	teamStopSlots                      chan struct{}
	modelNetworkURL                    string
	session                            *bridgeSessionMaterial
	evidence                           *bridgeBusinessEvidenceCounters
	conn                               net.Conn
	reader                             *bufio.Reader
	connectionID                       string
	connectionGeneration               uint64
	routeMode                          string
	clientSequence                     atomic.Uint64
	serverSequence                     atomic.Uint64
	maxConcurrentStreams               uint64
	maxFrameBytes                      uint64
	maxContextBytes                    uint64
	heartbeatSeconds                   uint64
	pending                            map[string]*bridgePending
	pendingMu                          sync.Mutex
	heartbeatPending                   map[string]time.Time
	heartbeatMu                        sync.Mutex
	latencyPending                     map[string]time.Time
	latencyMu                          sync.Mutex
	latencyRTT                         time.Duration
	latencyObservedAt                  time.Time
	writeMu                            sync.Mutex
	terminalRouteMu                    sync.RWMutex
	streamSlots                        chan struct{}
	closed                             atomic.Bool
	closeReason                        atomic.Value
	closeOnce                          sync.Once
	terminalRoute                      *terminalRoutePipeServer
	terminalRouteNegotiated            bool
	imageDeliveryNegotiated            bool
	checkpointImportNegotiated         bool
	modelIdentityNegotiated            bool
	modelIdentityCache                 bridgeIdentityCache
	clientHistoryNegotiated            bool
	done                               chan struct{}
}

type bridgeBusinessClient struct {
	credential    *bridgeCredentialAgent
	config        bridgeControlRequest
	mu            sync.Mutex
	connectMu     sync.Mutex
	connection    *bridgeBusinessConnection
	session       *bridgeSessionMaterial
	closed        bool
	terminalRoute *terminalRoutePipeServer
	residentOnce  sync.Once
	residentCtx   context.Context
	residentStop  context.CancelFunc
	residentDone  chan struct{}
	evidence      *bridgeBusinessEvidenceCounters
}

func (c *bridgeBusinessClient) SetTerminalRoutePipe(route *terminalRoutePipeServer) {
	c.mu.Lock()
	c.terminalRoute = route
	connection := c.connection
	session := c.session
	if connection != nil {
		connection.setTerminalRoutePipe(route)
	}
	c.mu.Unlock()

	// A resident Bridge connection can predate terminal-control bootstrap
	// negotiation. Merely rotating the local Host Pipe must not leave that old
	// session permanently unable to carry method-60 frames. Reconnect only when
	// a real session exists and it did not negotiate the route; normal route
	// rotations keep the already-negotiated resident connection intact.
	if route != nil && connection != nil && session != nil {
		_, negotiated := connection.terminalRouteState()
		if !session.TerminalControlAuthorized || !negotiated {
			connection.close(errors.New("bridge_terminal_route_renegotiate"))
		}
	}
}

func (c *bridgeBusinessConnection) setTerminalRoutePipe(route *terminalRoutePipeServer) {
	c.terminalRouteMu.Lock()
	c.terminalRoute = route
	c.terminalRouteMu.Unlock()
}

func (c *bridgeBusinessConnection) currentTerminalRoutePipe() *terminalRoutePipeServer {
	c.terminalRouteMu.RLock()
	defer c.terminalRouteMu.RUnlock()
	return c.terminalRoute
}

func (c *bridgeBusinessConnection) setTerminalRouteNegotiated(negotiated bool) {
	c.terminalRouteMu.Lock()
	c.terminalRouteNegotiated = negotiated
	c.terminalRouteMu.Unlock()
}

func (c *bridgeBusinessConnection) terminalRouteState() (*terminalRoutePipeServer, bool) {
	c.terminalRouteMu.RLock()
	defer c.terminalRouteMu.RUnlock()
	return c.terminalRoute, c.terminalRouteNegotiated
}

func (c *bridgeBusinessClient) SendTerminalRoute(payload []byte) error {
	ctx, cancel := context.WithTimeout(
		context.Background(),
		bridgeTerminalRouteReadyTimeout,
	)
	defer cancel()
	connection, err := c.ensureConnection(ctx)
	if err != nil || connection == nil || connection.closed.Load() {
		return errors.New("bridge_terminal_route_unavailable")
	}
	_, negotiated := connection.terminalRouteState()
	if !negotiated {
		return errors.New("bridge_terminal_route_unavailable")
	}
	requestID, err := bridgeUUID()
	if err != nil {
		return errors.New("bridge_request_id_failed")
	}
	c.evidence.terminalRouteSent(payload, time.Now())
	err = connection.send(
		requestID,
		bridgeMethodTerminalRoute,
		encodeTerminalControlOpaquePayload(payload),
		false,
	)
	if err != nil {
		c.evidence.terminalRouteSendFailed(payload)
	}
	return err
}

func (c *bridgeBusinessClient) EnsureTerminalRoute(ctx context.Context) error {
	connection, err := c.ensureConnection(ctx)
	if err != nil {
		return err
	}
	c.mu.Lock()
	session := c.session
	c.mu.Unlock()
	if session == nil {
		return errors.New("bridge_terminal_session_unavailable")
	}
	if !session.TerminalControlAuthorized {
		status := strings.TrimSpace(session.TerminalControlStatus)
		if status == "" {
			status = "bridge_terminal_bootstrap_denied"
		}
		return errors.New(status)
	}
	terminalRoute, negotiated := connection.terminalRouteState()
	if terminalRoute == nil {
		return errors.New("bridge_terminal_pipe_unavailable")
	}
	if !negotiated {
		return errors.New("bridge_terminal_route_not_negotiated")
	}
	return nil
}

func newBridgeBusinessClient(credential *bridgeCredentialAgent, config bridgeControlRequest) *bridgeBusinessClient {
	return &bridgeBusinessClient{
		credential: credential,
		config:     config,
		evidence:   newBridgeBusinessEvidenceCounters(),
	}
}

func (c *bridgeBusinessClient) ConnectionEvidenceSnapshot() bridgeBusinessEvidenceSnapshot {
	c.mu.Lock()
	connection := c.connection
	// c.connection is published only after the authenticated server hello has
	// completed, so the atomic close flag is sufficient and avoids racing on
	// the immutable-after-publication connection ID string.
	ready := connection != nil && !connection.closed.Load()
	evidence := c.evidence
	c.mu.Unlock()
	return evidence.snapshot(ready)
}

type bridgeBusinessLatencySnapshot struct {
	SchemaVersion        int    `json:"schema_version"`
	Kind                 string `json:"kind"`
	ObservedAtMS         int64  `json:"observed_at_ms"`
	ConnectionReady      bool   `json:"connection_ready"`
	SampleAvailable      bool   `json:"sample_available"`
	SampleObservedAtMS   int64  `json:"sample_observed_at_ms"`
	RTTMicroseconds      int64  `json:"rtt_microseconds"`
	OneWayMicroseconds   int64  `json:"one_way_microseconds"`
	PingIntervalSeconds  int64  `json:"ping_interval_seconds"`
	RouteMode            string `json:"route_mode"`
	ConnectionGeneration uint64 `json:"connection_generation"`
}

func (c *bridgeBusinessClient) ConnectionLatencySnapshot() bridgeBusinessLatencySnapshot {
	c.mu.Lock()
	connection := c.connection
	ready := connection != nil && !connection.closed.Load()
	c.mu.Unlock()
	if !ready {
		return emptyBridgeBusinessLatencySnapshot(false, "", 0)
	}
	return connection.latencySnapshot()
}

func emptyBridgeBusinessLatencySnapshot(connectionReady bool, routeMode string, connectionGeneration uint64) bridgeBusinessLatencySnapshot {
	return bridgeBusinessLatencySnapshot{
		SchemaVersion:        1,
		Kind:                 "bridge-websocket-ping-latency",
		ObservedAtMS:         time.Now().UnixMilli(),
		ConnectionReady:      connectionReady,
		PingIntervalSeconds:  int64(bridgeLatencyPingInterval / time.Second),
		RouteMode:            routeMode,
		ConnectionGeneration: connectionGeneration,
	}
}

func (c *bridgeBusinessClient) StartResident() {
	c.residentOnce.Do(func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		c.mu.Lock()
		if c.closed {
			c.mu.Unlock()
			cancel()
			close(done)
			return
		}
		c.residentCtx = ctx
		c.residentStop = cancel
		c.residentDone = done
		c.mu.Unlock()
		go c.residentLoop(ctx, done)
	})
}

func (c *bridgeBusinessClient) EnsureResident(ctx context.Context) error {
	c.StartResident()
	_, err := c.ensureConnection(ctx)
	return err
}

func (c *bridgeBusinessClient) Close() {
	c.mu.Lock()
	c.closed = true
	stop := c.residentStop
	done := c.residentDone
	c.residentStop = nil
	if c.connection != nil {
		c.connection.close(errors.New("bridge_client_closed"))
		c.connection = nil
	}
	if c.session != nil {
		c.session.clear()
		c.session = nil
	}
	c.mu.Unlock()
	if stop != nil {
		stop()
	}
	if done != nil {
		timer := time.NewTimer(5 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
		}
	}
}

func (c *bridgeBusinessClient) residentLoop(ctx context.Context, done chan struct{}) {
	defer close(done)
	delays := []time.Duration{time.Second, 2 * time.Second, 5 * time.Second, 10 * time.Second, 30 * time.Second}
	attempt := 0
	generation := uint64(0)
	for {
		if ctx.Err() != nil {
			return
		}
		emitBridgeResidentDiagnostic(
			"aiopentool.multinode.sidecar.bridge-resident-connect",
			"started",
			map[string]interface{}{"attempt": attempt + 1},
		)
		connection, err := c.ensureConnection(ctx)
		if err != nil {
			c.evidence.reconnectScheduled()
			delay := bridgeReconnectDelay(delays[min(attempt, len(delays)-1)])
			attempt++
			emitBridgeResidentDiagnostic(
				"aiopentool.multinode.sidecar.bridge-resident-connect",
				"failed",
				map[string]interface{}{
					"attempt": attempt, "retryDelayMs": delay.Milliseconds(),
					"errorCode": sanitizeDiagnostic(err.Error()),
				},
			)
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			continue
		}
		attempt = 0
		generation++
		emitBridgeResidentDiagnostic(
			"aiopentool.multinode.sidecar.bridge-resident-connect",
			"ok",
			map[string]interface{}{
				"generation":              generation,
				"terminalRouteNegotiated": connection.terminalRouteNegotiated,
			},
		)
		select {
		case <-ctx.Done():
			return
		case <-connection.done:
		}
		emitBridgeResidentDiagnostic(
			"aiopentool.multinode.sidecar.bridge-resident-disconnect",
			"failed",
			map[string]interface{}{
				"generation": generation, "reason": connection.closeReasonCode(),
			},
		)
	}
}

func bridgeReconnectDelay(base time.Duration) time.Duration {
	var sample [2]byte
	if _, err := rand.Read(sample[:]); err != nil {
		return base
	}
	// Uniform jitter in [80%, 120%]. It prevents a fleet reconnect wave while
	// preserving the documented 1/2/5/10/30 second backoff shape.
	permille := 800 + int(binary.BigEndian.Uint16(sample[:]))%401
	return time.Duration(int64(base) * int64(permille) / 1000)
}

func (c *bridgeBusinessClient) Serve(ctx context.Context, writer http.ResponseWriter, method, path string, headers http.Header, body []byte) error {
	bridgeMethod, single, chunkable, err := resolveBridgeBusinessRequest(method, path)
	if err != nil {
		return err
	}
	if bridgeMethod == bridgeMethodContextSummaryStatus {
		if len(body) != 0 {
			return errors.New("context_summary_query_invalid")
		}
		body, err = encodeBridgeContextSummaryQuery(path)
		if err != nil {
			return err
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
	}
	codexSessionID, err := bridgeCheckpointSession(headers)
	if err != nil {
		return err
	}
	commonBase, err := bridgeClientCommonRequest(bridgeMethod, headers, body, codexSessionID)
	if err != nil {
		writer.Header().Set("X-CodexPP-Bridge-Request-Dispatched", "false")
		return err
	}
	inlineCompaction := bridgeInlineCompaction(bridgeMethod, body)
	historyRequested := bridgeClientHistoryAcceptRequest(bridgeMethod, headers, codexSessionID)
	if inlineCompaction || historyRequested && bridgeClientHistorySingleResponse(bridgeMethod, body) {
		single = true
	}
	checkpointImports, err := bridgeCheckpointImports(bridgeMethod, headers)
	if err != nil {
		return err
	}
	if isBridgeCheckpointMethod(bridgeMethod) {
		if codexSessionID == "" || (bridgeMethod != bridgeMethodCheckpointImport && len(body) != 0) || (bridgeMethod == bridgeMethodCheckpointImport && len(body) == 0) {
			return errors.New("checkpoint_import_route_invalid")
		}
		if bridgeMethod == bridgeMethodCheckpointImport && len(body) > 2<<20 {
			return errors.New("checkpoint_import_request_too_large")
		}
		_, queryBody, _, routeErr := encodeBridgeCheckpointRoute(method, path)
		if routeErr != nil {
			return routeErr
		}
		if bridgeMethod != bridgeMethodCheckpointImport {
			body = queryBody
		}
	}
	diagnosticRequestID := bridgeDiagnosticRequestID(headers)
	idempotencyKey := diagnosticRequestID
	if idempotencyKey == "" {
		idempotencyKey, err = bridgeUUID()
		if err != nil {
			return errors.New("bridge_request_id_failed")
		}
	}
	if bridgeMethod == bridgeMethodImageGenerations {
		queueID := strings.TrimSpace(headers.Get("X-Image-Queue-ID"))
		if queueID != "" {
			idempotencyKey = queueID
		}
	}
	if bridgeMethod == bridgeMethodImageQueueGet {
		queueID := strings.TrimPrefix(path, "/v1/images/queue/")
		decoded, decodeErr := url.PathUnescape(queueID)
		if decodeErr != nil || decoded == "" {
			return errors.New("bridge_image_queue_invalid")
		}
		body = []byte(fmt.Sprintf(`{"queue_id":%q}`, decoded))
	}
	if bridgeMethod == bridgeMethodNoticeSubscribe && len(body) == 0 {
		body = []byte("{}")
	}
	if bridgeMethod >= bridgeMethodRoutingCapabilities && bridgeMethod <= bridgeMethodRoutingEvents {
		body, err = encodeBridgeRoutingRequest(method, path, body)
		if err != nil {
			return err
		}
		if bridgeMethod == bridgeMethodRoutingAdmissions {
			idempotencyKey = strings.TrimSpace(headers.Get("Idempotency-Key"))
			if idempotencyKey == "" || len(idempotencyKey) > 64 {
				return errors.New("bridge_routing_idempotency_required")
			}
		}
	}
	connection, err := c.ensureConnection(ctx)
	if err != nil {
		writer.Header().Set("X-CodexPP-Bridge-Request-Dispatched", "false")
		return err
	}
	if err := requireBridgeCheckpointTransport(bridgeMethod, checkpointImports, connection.checkpointImportNegotiated); err != nil {
		return err
	}
	historyAccepted := false
	if (commonBase != "" || historyRequested) && connection.clientHistoryNegotiated {
		historyAccepted = connection.readClientCommonCapability(ctx, codexSessionID)
	}
	if commonBase != "" && !historyAccepted {
		writer.Header().Set("X-CodexPP-Bridge-Request-Dispatched", "false")
		return errors.New("bridge_client_history_unsupported")
	}
	// Operation 1 keeps its strict capability contract. Optional acceptance can
	// downgrade to zero without refusing or replaying the ordinary request.
	historyAccepted = historyAccepted && historyRequested
	historyNonce := ""
	if historyAccepted && !single {
		historyNonce = bridgeClientHistoryNonce()
		if historyNonce == "" {
			historyAccepted = false
		}
	}
	body, identityVersion, err := connection.prepareModelIdentity(ctx, bridgeMethod, headers, body, codexSessionID)
	if err != nil {
		return err
	}
	// Reserve capacity before creating a temporary context. Waiting in the
	teamModel := bridgeMethod == bridgeMethodResponses && connection.teamContextNegotiated && bridgeHasTeamModelMarker(body)
	// model queue after uploading can outlive the server's context TTL.
	if usesBridgeConcurrentStreamSlot(bridgeMethod) {
		if err := connection.acquireStreamSlot(ctx); err != nil {
			return err
		}
		defer connection.releaseStreamSlot()
	}
	if bridgeMethod == bridgeMethodModelList {
		writer.Header().Set("X-CodexPP-Bridge-Model-Network-URL", connection.modelNetworkURL)
	}
	c.evidence.businessRequestObserved(uint64(len(body)), time.Now())
	writer.Header().Set("X-CodexPP-Bridge-Request-Body-Bytes", strconv.Itoa(len(body)))
	writer.Header().Set("X-CodexPP-Bridge-Max-Frame-Bytes", strconv.FormatUint(connection.maxFrameBytes, 10))
	writer.Header().Set("X-CodexPP-Bridge-Max-Context-Bytes", strconv.FormatUint(connection.maxContextBytes, 10))
	imageDeliveryRequested := bridgeMethod == bridgeMethodImageGenerations && connection.imageDeliveryNegotiated
	if bridgeMethod == bridgeMethodImageDeliveryProfile && !connection.imageDeliveryNegotiated {
		return errors.New("image_delivery_capability_not_negotiated")
	}
	conversationID := ""
	var contextRevision uint64
	var chunkCount uint64
	summaryAccept := bridgeContextSummaryAccept(bridgeMethod, headers)
	encodedFrameBytes := c.encodedRequestFrameSize(connection, bridgeMethod, body, idempotencyKey, codexSessionID, summaryAccept, checkpointImports)
	if identityVersion != 0 {
		// Reserve the optional varint field, including encrypted-frame overhead.
		encodedFrameBytes += 8
	}
	if commonBase != "" {
		encodedFrameBytes += 8
	}
	if historyAccepted {
		encodedFrameBytes += 8
	}
	writer.Header().Set("X-CodexPP-Bridge-Encoded-Frame-Bytes", strconv.FormatUint(encodedFrameBytes, 10))
	writer.Header().Set("X-CodexPP-Bridge-Context-Mode", "inline")
	if chunkable && encodedFrameBytes > connection.maxFrameBytes {
		// maxContextBytes is the plaintext business-body budget.  Frame and
		// storage overhead are accounted for by the per-frame encoder/store;
		// subtracting a fixed value here rejects an exact boundary body locally.
		// Zero is the protocol's unlimited sentinel, not a disabled context store.
		if connection.maxContextBytes > 0 && uint64(len(body)) > connection.maxContextBytes {
			writer.Header().Set("X-CodexPP-Bridge-Context-Mode", "rejected")
			c.evidence.contextLimitRejected(uint64(len(body)), connection.maxContextBytes, time.Now())
			return errors.New("bridge_context_limit_exceeded")
		}
		writer.Header().Set("X-CodexPP-Bridge-Context-Mode", "chunked")
		conversationID, contextRevision, chunkCount, err = c.uploadContext(ctx, connection, body)
		if err != nil {
			return err
		}
		writer.Header().Set("X-CodexPP-Bridge-Context-Chunk-Count", strconv.FormatUint(chunkCount, 10))
		body = nil
		defer c.closeContext(connection, conversationID)
	}
	requestID := diagnosticRequestID
	if requestID == "" {
		requestID, err = bridgeUUID()
		if err != nil {
			return errors.New("bridge_request_id_failed")
		}
	}
	pending := connection.register(requestID)
	defer connection.unregister(requestID)
	var imageDeliveryAccept []string
	if imageDeliveryRequested {
		imageDeliveryAccept = []string{"inline_b64", "direct_url", "cdn_asset_v1"}
	}
	payload := encodeModelRequest(conversationID, contextRevision, body, idempotencyKey, 0, imageDeliveryAccept)
	payload = appendCodexSessionID(payload, bridgeMethod, codexSessionID)
	payload = appendProtoString(payload, 9, summaryAccept)
	payload = appendProtoString(payload, 10, checkpointImports)
	if identityVersion != 0 {
		payload = appendProtoVarint(payload, 11, identityVersion)
	}
	if commonBase != "" {
		payload = appendProtoVarint(payload, 12, 1)
	}
	if historyAccepted {
		payload = appendProtoVarint(payload, 13, 1)
	}
	if err := connection.sendContext(ctx, requestID, bridgeMethod, payload, false); err != nil {
		clearBytes(payload)
		return err
	}
	clearBytes(payload)
	if single {
		responseErr := serveSingleBridgeResponse(ctx, writer, pending.channel, imageDeliveryRequested, commonBase)
		if responseErr != nil && ctx.Err() != nil && (commonBase != "" || inlineCompaction || historyRequested) {
			// A canceled paid auxiliary request must not keep running remotely.
			// Use the transport's independent timeout, never the canceled context.
			cancelID, _ := bridgeUUID()
			_ = connection.send(cancelID, bridgeMethodCancel, encodeCancelRequest(requestID), false)
		}
		return responseErr
	}
	return serveStreamingBridgeResponseWithHistory(ctx, writer, connection, requestID, pending.channel, historyNonce, teamModel)
}

func resolveBridgeBusinessRequest(method, path string) (uint64, bool, bool, error) {
	method = strings.ToUpper(strings.TrimSpace(method))
	if strings.HasPrefix(path, bridgeCheckpointCapabilitiesPath) || strings.HasPrefix(path, bridgeCheckpointImportPath) {
		id, _, chunkable, err := encodeBridgeCheckpointRoute(method, path)
		return id, true, chunkable, err
	}
	if strings.HasPrefix(path, bridgeContextSummaryStatusPath) {
		if method != http.MethodGet {
			return 0, false, false, errors.New("bridge_path_not_allowed")
		}
		_, err := encodeBridgeContextSummaryQuery(path)
		return bridgeMethodContextSummaryStatus, true, false, err
	}
	if strings.HasPrefix(path, routingPathPrefix) {
		id, _, err := resolveBridgeRoutingPath(method, path)
		return id, true, false, err
	}
	path = strings.TrimSuffix(strings.SplitN(path, "?", 2)[0], "/")
	if path == "" {
		path = "/"
	}
	switch {
	case method == http.MethodGet && path == "/v1/models":
		return bridgeMethodModelList, true, false, nil
	case method == http.MethodPost && path == "/v1/responses":
		return bridgeMethodResponses, false, true, nil
	case method == http.MethodPost && path == "/v1/chat/completions":
		return bridgeMethodChatCompletions, false, true, nil
	case method == http.MethodPost && path == "/v1/responses/compact":
		return bridgeMethodResponsesCompact, true, true, nil
	case method == http.MethodPost && path == "/v1/images/generations":
		return bridgeMethodImageGenerations, true, false, nil
	case method == http.MethodGet && strings.HasPrefix(path, "/v1/images/queue/"):
		return bridgeMethodImageQueueGet, true, false, nil
	case method == http.MethodGet && path == "/v1/image-delivery/profile":
		return bridgeMethodImageDeliveryProfile, true, false, nil
	case method == http.MethodGet && path == "/api/notice":
		return bridgeMethodNoticeSubscribe, true, false, nil
	case method == http.MethodPost && path == "/bridge/device-reward/claim":
		return bridgeMethodDeviceRewardClaim, true, false, nil
	default:
		return 0, false, false, errors.New("bridge_path_not_allowed")
	}
}

func serveSingleBridgeResponse(ctx context.Context, writer http.ResponseWriter, incoming <-chan bridgeIncoming, requireImageDelivery bool, commonBases ...string) error {
	var chunks [][]byte
	defer func() {
		for _, chunk := range chunks {
			clearBytes(chunk)
		}
	}()
	commonBase := ""
	if len(commonBases) > 0 {
		commonBase = commonBases[0]
	}
	var historyReceipt *bridgeClientHistoryReceipt
	historyInvalid := false
	totalBytes := 0
	status := http.StatusOK
	var imageDelivery *bridgeImageDeliverySelection
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case item, ok := <-incoming:
			if !ok {
				return errors.New("bridge_response_closed")
			}
			if item.err != nil {
				return item.err
			}
			event, err := decodeStreamEvent(item.plain)
			clearBytes(item.plain)
			if err != nil {
				return errors.New("bridge_stream_event_invalid")
			}
			if err := applyBridgeContextSummaryHeaders(writer.Header(), event); err != nil {
				return err
			}
			if event.ErrorCode != "" {
				return errors.New(event.ErrorCode)
			}
			historyInvalid = historyInvalid || event.ClientHistoryInvalid
			if event.ClientHistory != nil {
				if historyReceipt != nil && *historyReceipt != *event.ClientHistory {
					historyInvalid = true
				}
				historyReceipt = event.ClientHistory
			}
			status = event.UpstreamStatus
			if event.ImageDelivery != nil {
				if imageDelivery != nil && !sameBridgeImageDeliverySelection(imageDelivery, event.ImageDelivery) {
					return errors.New("image_delivery_protocol_mismatch")
				}
				imageDelivery = event.ImageDelivery
			}
			if len(event.Data) > 0 {
				totalBytes += len(event.Data)
				if commonBase != "" && totalBytes > bridgeClientHistoryMaxResponse {
					clearBytes(event.Data)
					return errors.New("bridge_client_history_response_too_large")
				}
				chunks = append(chunks, event.Data)
			}
			if item.final {
				combined := bytes.Join(chunks, nil)
				if status == http.StatusOK {
					if err := applyBridgeClientHistoryReceipt(writer.Header(), historyReceipt, combined, commonBase, historyInvalid); err != nil {
						clearBytes(combined)
						return err
					}
				}
				if requireImageDelivery && status >= 200 && status < 300 && status != http.StatusAccepted {
					if imageDelivery == nil || !bridgeImageDeliveryJSONMatches(combined, imageDelivery) {
						clearBytes(combined)
						return errors.New("image_delivery_protocol_mismatch")
					}
				}
				writer.Header().Set("Content-Type", "application/json; charset=utf-8")
				writer.Header().Set("Cache-Control", "no-store")
				writer.WriteHeader(status)
				_, _ = writer.Write(combined)
				clearBytes(combined)
				for _, chunk := range chunks {
					clearBytes(chunk)
				}
				return nil
			}
		}
	}
}

func bridgeImageDeliveryJSONMatches(body []byte, expected *bridgeImageDeliverySelection) bool {
	var envelope struct {
		ImageDelivery struct {
			FinalMode      string `json:"final_mode"`
			PartialMode    string `json:"partial_mode"`
			Protocol       string `json:"protocol"`
			DomainRevision uint64 `json:"domain_revision"`
		} `json:"image_delivery"`
	}
	if len(body) == 0 || json.Unmarshal(body, &envelope) != nil {
		return false
	}
	actual := &bridgeImageDeliverySelection{
		FinalMode:      envelope.ImageDelivery.FinalMode,
		PartialMode:    envelope.ImageDelivery.PartialMode,
		Protocol:       envelope.ImageDelivery.Protocol,
		DomainRevision: envelope.ImageDelivery.DomainRevision,
	}
	return validBridgeImageDeliverySelection(actual) && sameBridgeImageDeliverySelection(actual, expected)
}

func stringSliceContains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func bridgeHasTeamModelMarker(body []byte) bool {
	var value struct {
		Metadata map[string]json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal(body, &value) != nil {
		return false
	}
	marker, exists := value.Metadata["aiopentool_team"]
	return exists && len(marker) > 0 && string(marker) != "null"
}

func serveStreamingBridgeResponse(ctx context.Context, writer http.ResponseWriter, connection *bridgeBusinessConnection, requestID string, incoming <-chan bridgeIncoming, teamModel ...bool) error {
	return serveStreamingBridgeResponseWithHistory(ctx, writer, connection, requestID, incoming, "", teamModel...)
}

func serveStreamingBridgeResponseWithHistory(ctx context.Context, writer http.ResponseWriter, connection *bridgeBusinessConnection, requestID string, incoming <-chan bridgeIncoming, historyNonce string, teamModel ...bool) error {
	started := false
	terminalSeen := false
	var streamTail []byte
	var flusher http.Flusher
	var history *bridgeClientHistoryStream
	if historyNonce != "" {
		history = &bridgeClientHistoryStream{nonce: historyNonce}
		defer history.clear()
	}
	for {
		select {
		case <-ctx.Done():
			cancelID, _ := bridgeUUID()
			_ = connection.send(cancelID, bridgeMethodCancel, encodeCancelRequest(requestID), false)
			return nil
		case item, ok := <-incoming:
			if !ok {
				if !started {
					writeBridgeStreamingHTTPError(writer, http.StatusBadGateway, "bridge_stream_closed", nil)
				} else if !terminalSeen {
					writeBridgeStreamingSSEFailure(writer, flusher, "bridge_stream_closed")
				}
				return nil
			}
			if item.err != nil {
				failure := bridgeFailureBody("bridge_stream_disconnected", item.err, requestID)
				if !started {
					writeBridgeStreamingHTTPError(writer, http.StatusBadGateway, "bridge_stream_disconnected", failure)
				} else if !terminalSeen {
					writeBridgeStreamingSSEFailureBody(writer, flusher, failure)
				}
				clearBytes(failure)
				return nil
			}
			event, err := decodeStreamEvent(item.plain)
			clearBytes(item.plain)
			if err != nil {
				if !started {
					writeBridgeStreamingHTTPError(writer, http.StatusBadGateway, "bridge_stream_event_invalid", nil)
				} else {
					writeBridgeStreamingSSEFailure(writer, flusher, "bridge_stream_event_invalid")
				}
				return nil
			}
			if !started {
				if err := applyBridgeContextSummaryHeaders(writer.Header(), event); err != nil {
					return err
				}
				if event.ContextSummaryProtocol == bridgeContextSummaryProtocol && event.UpstreamStatus == http.StatusAccepted && event.ErrorCode == "" {
					writer.Header().Set("Content-Type", "application/json; charset=utf-8")
					writer.Header().Set("Cache-Control", "no-store")
					writer.WriteHeader(http.StatusAccepted)
					_, _ = writer.Write(event.Data)
					clearBytes(event.Data)
					return nil
				}
			}
			if !started && (event.UpstreamStatus < 200 || event.UpstreamStatus >= 300 || event.ErrorCode != "") {
				writeBridgeStreamingHTTPError(writer, event.UpstreamStatus, event.ErrorCode, event.Data)
				clearBytes(event.Data)
				return nil
			}
			if event.ErrorCode != "" {
				writeBridgeStreamingSSEFailure(writer, flusher, event.ErrorCode)
				clearBytes(event.Data)
				return nil
			}
			if history != nil {
				history.observe(event)
			}
			if !started {
				if len(teamModel) > 0 && teamModel[0] && event.TeamModelStepID != "" {
					writer.Header().Set("X-AiOpenTool-Team-Step-Id", event.TeamModelStepID)
				}
				writer.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				writer.Header().Set("Cache-Control", "no-cache, no-transform")
				writer.Header().Set("X-Accel-Buffering", "no")
				if history != nil {
					writer.Header().Set(bridgeClientHistoryNonceHeader, history.nonce)
				}
				writer.WriteHeader(http.StatusOK)
				flusher, _ = writer.(http.Flusher)
				if flusher != nil {
					flusher.Flush()
				}
				started = true
			}
			if len(event.Data) > 0 {
				streamTail, terminalSeen = updateBridgeStreamingTerminalState(streamTail, event.Data, terminalSeen)
				_, _ = writer.Write(event.Data)
				clearBytes(event.Data)
				if flusher != nil {
					flusher.Flush()
				}
			}
			if item.final {
				if history != nil {
					if comment := history.comment(); len(comment) > 0 {
						_, _ = writer.Write(comment)
						clearBytes(comment)
						if flusher != nil {
							flusher.Flush()
						}
					}
				}
				return nil
			}
		}
	}
}

func updateBridgeStreamingTerminalState(tail, data []byte, alreadySeen bool) ([]byte, bool) {
	if alreadySeen {
		return tail, true
	}
	combined := make([]byte, 0, len(tail)+len(data))
	combined = append(combined, tail...)
	combined = append(combined, data...)
	if len(combined) > bridgeStreamingTailLimit {
		combined = append([]byte(nil), combined[len(combined)-bridgeStreamingTailLimit:]...)
	}
	compacted := make([]byte, 0, len(combined))
	for _, value := range combined {
		switch value {
		case ' ', '\t', '\r', '\n':
			continue
		default:
			compacted = append(compacted, value)
		}
	}
	terminal := bytes.Contains(compacted, []byte("event:response.completed")) ||
		bytes.Contains(compacted, []byte("event:response.failed")) ||
		bytes.Contains(compacted, []byte("event:response.incomplete")) ||
		bytes.Contains(compacted, []byte(`"type":"response.completed"`)) ||
		bytes.Contains(compacted, []byte(`"type":"response.failed"`)) ||
		bytes.Contains(compacted, []byte(`"type":"response.incomplete"`))
	clearBytes(compacted)
	return combined, terminal
}

func writeBridgeStreamingHTTPError(writer http.ResponseWriter, status int, code string, data []byte) {
	if status < 400 || status > 599 {
		status = http.StatusBadGateway
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	if len(data) > 0 && json.Valid(data) {
		_, _ = writer.Write(data)
		return
	}
	if code == "" {
		code = "bridge_upstream_error"
	}
	body := bridgeUpstreamHTTPFailureBody(status, code, data, bridgeWriterRequestID(writer))
	_, _ = writer.Write(body)
	clearBytes(body)
}

func writeBridgeStreamingSSEFailure(writer http.ResponseWriter, flusher http.Flusher, code string) {
	if code == "" {
		code = "bridge_stream_error"
	}
	failure, _ := json.Marshal(map[string]interface{}{"error": map[string]string{"code": code, "message": code}})
	writeBridgeStreamingSSEFailureBody(writer, flusher, failure)
	clearBytes(failure)
}

func writeBridgeStreamingSSEFailureBody(writer http.ResponseWriter, flusher http.Flusher, failure []byte) {
	var envelope struct {
		Error json.RawMessage `json:"error"`
	}
	if json.Unmarshal(failure, &envelope) != nil || len(envelope.Error) == 0 {
		envelope.Error = json.RawMessage(`{"code":"bridge_stream_error","message":"bridge_stream_error"}`)
	}
	body, _ := json.Marshal(map[string]interface{}{
		"type": "response.failed",
		"response": map[string]interface{}{
			"status": "failed",
			"error":  envelope.Error,
		},
	})
	_, _ = writer.Write([]byte("event: response.failed\ndata: "))
	_, _ = writer.Write(body)
	_, _ = writer.Write([]byte("\n\n"))
	clearBytes(body)
	if flusher != nil {
		flusher.Flush()
	}
}

func (c *bridgeBusinessClient) encodedRequestFrameSize(connection *bridgeBusinessConnection, method uint64, body []byte, idempotencyKey string, codexSessionIDs ...string) uint64 {
	if connection == nil || connection.session == nil {
		return ^uint64(0)
	}
	payloadBytes := bridgeProtoBytesSize(4, uint64(len(body))) + bridgeProtoBytesSize(5, uint64(len(idempotencyKey)))
	if method == bridgeMethodImageGenerations && connection.imageDeliveryNegotiated {
		for _, capability := range []string{"inline_b64", "direct_url", "cdn_asset_v1"} {
			payloadBytes += bridgeProtoBytesSize(7, uint64(len(capability)))
		}
	}
	if len(codexSessionIDs) > 0 && carriesBridgeCodexSession(method) && validBridgeRoutingSession(codexSessionIDs[0]) {
		payloadBytes += bridgeProtoBytesSize(8, uint64(len(codexSessionIDs[0])))
	}
	if len(codexSessionIDs) > 1 && codexSessionIDs[1] == bridgeContextSummaryProtocol && (method == bridgeMethodResponses || method == bridgeMethodResponsesCompact) {
		payloadBytes += bridgeProtoBytesSize(9, uint64(len(codexSessionIDs[1])))
	}
	if len(codexSessionIDs) > 2 && (method == bridgeMethodResponses || method == bridgeMethodResponsesCompact) {
		payloadBytes += bridgeProtoBytesSize(10, uint64(len(codexSessionIDs[2])))
	}
	// This decision precedes writeMu acquisition. Reserve the largest legal
	// counter/time encodings so other streams cannot turn an inline fit into an
	// oversized send. Planning never copies or encrypts the business body.
	return bridgeFrameEncodedSize(connection.session.ID, connection.connectionID, bridgeFrameUUIDWidth,
		method, ^uint64(0), ^uint64(0), uint64(1<<63-1), payloadBytes)
}

func (c *bridgeBusinessClient) uploadContext(ctx context.Context, connection *bridgeBusinessConnection, body []byte) (string, uint64, uint64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, 0, err
	}
	contextID, err := bridgeUUID()
	if err != nil {
		return "", 0, 0, errors.New("bridge_context_id_failed")
	}
	revision := uint64(0)
	var chunkCount uint64
	uploadComplete := false
	defer func() {
		if !uploadComplete {
			c.closeContext(connection, contextID)
		}
	}()
	digest := sha256.New()
	for offset := 0; offset < len(body); {
		if err := ctx.Err(); err != nil {
			return "", 0, 0, err
		}
		maxChunk := c.maxContextChunkBytes(connection, contextID, revision, offset == 0)
		if maxChunk <= 0 {
			return "", 0, 0, errors.New("bridge_frame_limit_exceeded")
		}
		chunkCount++
		end := offset + min(maxChunk, len(body)-offset)
		requestID, _ := bridgeUUID()
		idempotencyKey, _ := bridgeUUID()
		pending := connection.register(requestID)
		payload := encodeContextAppend(contextID, revision, body[offset:end], idempotencyKey, offset == 0)
		err = connection.sendContext(ctx, requestID, bridgeMethodContextAppend, payload, false)
		clearBytes(payload)
		if err != nil {
			connection.unregister(requestID)
			return "", 0, 0, err
		}
		_, _ = digest.Write(body[offset:end])
		ackCtx, cancelAck := context.WithTimeout(ctx, bridgeConnectTimeout)
		select {
		case <-ackCtx.Done():
			cancelAck()
			connection.unregister(requestID)
			if err := ctx.Err(); err != nil {
				return "", 0, 0, err
			}
			return "", 0, 0, errors.New("bridge_context_ack_timeout")
		case item, ok := <-pending.channel:
			cancelAck()
			connection.unregister(requestID)
			if item.err != nil {
				clearBytes(item.plain)
				return "", 0, 0, item.err
			}
			if !ok || item.method != bridgeMethodContextCommit || !item.final {
				event, decodeErr := decodeStreamEvent(item.plain)
				clearBytes(item.plain)
				clearBytes(event.Data)
				if decodeErr == nil && event.ErrorCode != "" {
					return "", 0, 0, errors.New(event.ErrorCode)
				}
				return "", 0, 0, errors.New("bridge_context_response_invalid")
			}
			state, err := decodeContextState(item.plain)
			clearBytes(item.plain)
			if err != nil || state.ConversationID != contextID || state.Revision != revision+1 {
				return "", 0, 0, errors.New("bridge_context_revision_invalid")
			}
			if !bytes.Equal(state.ContentSHA256, digest.Sum(nil)) {
				return "", 0, 0, errors.New("bridge_context_digest_mismatch")
			}
			revision = state.Revision
		}
		offset = end
	}
	uploadComplete = true
	return contextID, revision, chunkCount, nil
}

const bridgeFrameUUIDWidth = "00000000-0000-4000-8000-000000000000"

// maxContextChunkBytes uses the exact protobuf lengths of every nested field.
// The search is allocation-free and reserves concurrent counter/time growth.
func (c *bridgeBusinessClient) maxContextChunkBytes(connection *bridgeBusinessConnection, contextID string, revision uint64, replace bool) int {
	if connection == nil || connection.session == nil || connection.maxFrameBytes == 0 {
		return 0
	}
	// Keep conversion to a platform-sized slice index valid even for a malformed
	// advertisement. This is a framing bound, not a business-context limit.
	upper := int(min(connection.maxFrameBytes, uint64(^uint(0)>>1)-1024))
	low, high := 0, upper
	for low < high {
		mid := low + (high-low+1)/2
		payloadBytes := bridgeContextAppendEncodedSize(contextID, revision, uint64(mid), bridgeFrameUUIDWidth, replace)
		encodedBytes := bridgeFrameEncodedSize(connection.session.ID, connection.connectionID, bridgeFrameUUIDWidth,
			bridgeMethodContextAppend, ^uint64(0), ^uint64(0), uint64(1<<63-1), payloadBytes)
		if encodedBytes <= connection.maxFrameBytes {
			low = mid
		} else {
			high = mid - 1
		}
	}
	return low
}

func (c *bridgeBusinessClient) closeContext(connection *bridgeBusinessConnection, contextID string) {
	requestID, _ := bridgeUUID()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = connection.sendContext(ctx, requestID, bridgeMethodContextClose, encodeContextClose(contextID), false)
}

func (c *bridgeBusinessClient) ensureConnection(ctx context.Context) (*bridgeBusinessConnection, error) {
	c.connectMu.Lock()
	defer c.connectMu.Unlock()
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, errors.New("bridge_client_closed")
	}
	if c.connection != nil && !c.connection.closed.Load() && c.session != nil {
		connection := c.connection
		c.mu.Unlock()
		return connection, nil
	}
	previousConnection := c.connection
	previousSession := c.session
	c.evidence.clearTerminalPending()
	c.mu.Unlock()

	connectCtx, cancel := context.WithTimeout(ctx, bridgeConnectTimeout)
	defer cancel()
	session, err := c.credential.CreateSession(c.config, nil)
	if err != nil {
		return nil, err
	}
	ticket, websocketPath, err := c.createTicket(connectCtx, session)
	if err != nil {
		session.clear()
		return nil, err
	}
	connection, err := c.openWebSocket(connectCtx, session, ticket, websocketPath)
	if err != nil {
		session.clear()
		return nil, err
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		connection.close(errors.New("bridge_client_closed"))
		session.clear()
		return nil, errors.New("bridge_client_closed")
	}
	c.session = session
	c.connection = connection
	c.mu.Unlock()
	if previousConnection != nil && previousConnection != connection {
		previousConnection.close(errors.New("bridge_connection_replaced"))
	}
	if previousSession != nil && previousSession != session {
		previousSession.clear()
	}
	return connection, nil
}

func (c *bridgeBusinessClient) createTicket(ctx context.Context, session *bridgeSessionMaterial) (string, string, error) {
	requestID, _ := bridgeUUID()
	frame, err := sealBridgeFrame(session, "", requestID, bridgeMethodTicket, 1, 0, nil, "http-c2s", session.HTTPRequest)
	if err != nil {
		return "", "", err
	}
	baseURL, err := strictHTTPSURL(c.config.BaseURL)
	if err != nil {
		return "", "", errors.New("bridge_base_url_invalid")
	}
	endpoint := baseURL.ResolveReference(&url.URL{Path: "/bridge/v2/call"})
	client, err := c.credential.httpClientWithProxy(endpoint, c.config.Route, nil, &c.config)
	if err != nil {
		return "", "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint.String(), bytes.NewReader(encodeBridgeFrame(frame)))
	if err != nil {
		return "", "", errors.New("bridge_ticket_request_invalid")
	}
	request.Header.Set("Content-Type", "application/x-protobuf")
	response, err := client.Do(request)
	if err != nil {
		return "", "", fmt.Errorf("bridge_ticket_%s", errorCategory(err))
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return "", "", fmt.Errorf("bridge_ticket_http_%d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, bridgeHTTPBodyLimit+1))
	if err != nil || len(body) > bridgeHTTPBodyLimit {
		return "", "", errors.New("bridge_ticket_response_invalid")
	}
	encrypted, err := decodeBridgeFrame(body)
	if err != nil {
		return "", "", err
	}
	plain, err := openBridgeFrame(session, encrypted, "http-s2c", session.HTTPResponse)
	if err != nil {
		return "", "", err
	}
	defer clearBytes(plain)
	ticket, _, websocketPath, err := decodeBridgeTicket(plain)
	return ticket, websocketPath, err
}

func (c *bridgeBusinessClient) openWebSocket(ctx context.Context, session *bridgeSessionMaterial, ticket, websocketPath string) (*bridgeBusinessConnection, error) {
	baseURL, err := strictHTTPSURL(c.config.BaseURL)
	if err != nil {
		return nil, errors.New("bridge_base_url_invalid")
	}
	endpoint, err := resolveBridgeWebSocketEndpoint(baseURL, websocketPath)
	if err != nil {
		return nil, err
	}
	query := endpoint.Query()
	query.Set("t", ticket)
	endpoint.RawQuery = query.Encode()
	host := normalizeDomain(endpoint.Hostname())
	port := normalizedPort(&endpoint)
	conn, reader, err := c.dialWebSocket(ctx, &endpoint, host, port)
	if err != nil {
		return nil, fmt.Errorf("bridge_websocket_%s", errorCategory(err))
	}
	// Retain the actual dial target, never the ticket or other query credentials.
	diagnosticEndpoint := endpoint
	diagnosticQuery := diagnosticEndpoint.Query()
	for key := range diagnosticQuery {
		diagnosticQuery.Set(key, "[REDACTED]")
	}
	diagnosticEndpoint.RawQuery = diagnosticQuery.Encode()
	diagnosticEndpoint.User = nil
	connection := &bridgeBusinessConnection{
		modelNetworkURL:      diagnosticEndpoint.String(),
		session:              session,
		evidence:             c.evidence,
		conn:                 conn,
		reader:               reader,
		connectionGeneration: bridgeBusinessConnectionGeneration.Add(1),
		routeMode:            c.config.Route,
		maxConcurrentStreams: 4,
		maxFrameBytes:        bridgeDefaultMaxFrameBytes,
		maxContextBytes:      bridgeDefaultMaxContextBytes,
		heartbeatSeconds:     60,
		pending:              make(map[string]*bridgePending),
		heartbeatPending:     make(map[string]time.Time),
		latencyPending:       make(map[string]time.Time),
		terminalRoute:        c.terminalRoute,
		done:                 make(chan struct{}),
	}
	helloID, _ := bridgeUUID()
	pending := connection.register(helloID)
	go connection.readLoop()
	if err := connection.send(helloID, bridgeMethodHello, encodeClientHello(
		c.config.ClientVersion,
		c.config.Platform,
		c.config.DeviceID,
		session.TerminalControlAuthorized,
		c.config.TeamContextEnabled,
		c.config.TeamDispatchEnabled,
		c.config.TeamResultRecoveryEnabled,
	), true); err != nil {
		connection.unregister(helloID)
		connection.close(err)
		return nil, err
	}
	select {
	case <-ctx.Done():
		connection.unregister(helloID)
		connection.close(ctx.Err())
		return nil, ctx.Err()
	case item := <-pending.channel:
		connection.unregister(helloID)
		if item.err != nil || item.method != bridgeMethodHello {
			connection.close(errors.New("bridge_hello_invalid"))
			return nil, errors.New("bridge_hello_invalid")
		}
		hello, err := decodeServerHello(item.plain)
		clearBytes(item.plain)
		if err != nil {
			connection.close(err)
			return nil, err
		}
		connection.connectionID = hello.ConnectionID
		connection.setTerminalRouteNegotiated(
			session.TerminalControlAuthorized &&
				hello.TerminalRouteWireVersion == bridgeTerminalRouteWireVersion,
		)
		connection.imageDeliveryNegotiated = stringSliceContains(hello.Capabilities, bridgeImageDeliveryCapability)
		connection.checkpointImportNegotiated = stringSliceContains(hello.Capabilities, bridgeCheckpointImportTransportCapability)
		connection.modelIdentityNegotiated = stringSliceContains(hello.Capabilities, bridgeModelIdentityTransport)
		connection.clientHistoryNegotiated = stringSliceContains(hello.Capabilities, bridgeClientHistoryCapability)
		connection.teamResultRecoveryNegotiated = c.config.TeamResultRecoveryEnabled && stringSliceContains(hello.Capabilities, bridgeTeamResultRecoveryCapability)
		connection.teamProjectMetadataNegotiated = stringSliceContains(hello.Capabilities, bridgeTeamProjectMetadataCapability)
		connection.teamContextNegotiated = c.config.TeamContextEnabled && stringSliceContains(hello.Capabilities, bridgeTeamContextCapability)
		connection.teamDispatchNegotiated = connection.teamContextNegotiated && c.config.TeamDispatchEnabled && stringSliceContains(hello.Capabilities, bridgeTeamDispatchCapability)
		connection.teamReadNegotiated = c.config.TeamContextEnabled && stringSliceContains(hello.Capabilities, "team-read/v1")
		connection.teamHandoffACKRecoveryNegotiated = connection.teamContextNegotiated && connection.teamReadNegotiated && stringSliceContains(hello.Capabilities, bridgeTeamHandoffACKRecoveryCapability)
		connection.teamHandoffACKValidationNegotiated = connection.teamContextNegotiated && connection.teamReadNegotiated && stringSliceContains(hello.Capabilities, bridgeTeamHandoffACKValidationCapability)
		connection.teamTaskBudgetRecoveryNegotiated = connection.teamContextNegotiated && connection.teamReadNegotiated && stringSliceContains(hello.Capabilities, bridgeTeamTaskBudgetRecoveryCapability)
		connection.teamReadSlots = make(chan struct{}, 4)
		connection.teamControlSlots = make(chan struct{}, 4)
		connection.teamStopSlots = make(chan struct{}, 1)
		if hello.HeartbeatSeconds >= 10 {
			connection.heartbeatSeconds = hello.HeartbeatSeconds
		}
		if hello.MaxConcurrentStreams > 0 && hello.MaxConcurrentStreams <= 64 {
			connection.maxConcurrentStreams = hello.MaxConcurrentStreams
		}
		if hello.MaxFrameBytes > 0 {
			connection.maxFrameBytes = hello.MaxFrameBytes
		}
		if hello.MaxContextBytes > 0 {
			connection.maxContextBytes = hello.MaxContextBytes
		}
		connection.streamSlots = make(chan struct{}, int(connection.maxConcurrentStreams))
		c.evidence.bridgeConnected(
			connection.heartbeatSeconds,
			connection.maxFrameBytes,
			connection.maxContextBytes,
		)
		go connection.heartbeatLoop()
		go connection.latencyPingLoop()
	}
	return connection, nil
}

func resolveBridgeWebSocketEndpoint(baseURL *url.URL, websocketPath string) (url.URL, error) {
	if baseURL == nil {
		return url.URL{}, errors.New("bridge_base_url_invalid")
	}
	endpoint := *baseURL
	endpoint.Scheme = "wss"
	endpoint.Path = "/bridge/v2/ws"
	endpoint.RawPath = ""
	endpoint.RawQuery = ""
	endpoint.Fragment = ""

	value := strings.TrimSpace(websocketPath)
	if value == "" || value == "/bridge/v2/ws" {
		return endpoint, nil
	}
	parsed, err := url.Parse(value)
	if err != nil || !parsed.IsAbs() || parsed.User != nil || parsed.Fragment != "" {
		return url.URL{}, errors.New("bridge_websocket_path_invalid")
	}
	if parsed.Scheme != "wss" && parsed.Scheme != "https" {
		return url.URL{}, errors.New("bridge_websocket_path_invalid")
	}
	sameOrigin := normalizeDomain(parsed.Hostname()) == normalizeDomain(baseURL.Hostname()) &&
		normalizedPort(parsed) == normalizedPort(baseURL)
	if normalizeDomain(parsed.Hostname()) == "" ||
		(!sameOrigin && normalizedPort(parsed) != 443) ||
		parsed.EscapedPath() != "/bridge/v2/ws" {
		return url.URL{}, errors.New("bridge_websocket_path_invalid")
	}
	// The absolute endpoint is carried inside the authenticated bridge-v2
	// ticket response, so it may intentionally move the WebSocket to a
	// different business domain. Keep the strict scheme/port/path boundary and
	// discard ticket query data; only the separately authenticated ticket is
	// appended below.
	parsed.Scheme = "wss"
	parsed.RawPath = ""
	parsed.RawQuery = ""
	return *parsed, nil
}

func (c *bridgeBusinessClient) dialTarget(ctx context.Context, host string, port int) (net.Conn, error) {
	if c.config.Route == "multinode" {
		return dialBridgeLocalSOCKS(ctx, c.config, host, port)
	}
	return dialBridgeDirectWithSystemProxy(ctx, c.credential.directResolver, host, port)
}

func (c *bridgeBusinessClient) dialWebSocket(ctx context.Context, endpoint *url.URL, host string, port int) (net.Conn, *bufio.Reader, error) {
	raw, err := c.dialTarget(ctx, host, port)
	if err != nil {
		return nil, nil, err
	}
	failed := true
	defer func() {
		if failed {
			_ = raw.Close()
		}
	}()
	tlsConnection := tls.Client(raw, &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		RootCAs:    c.credential.rootCAs,
	})
	deadline := time.Now().Add(bridgeConnectTimeout)
	_ = tlsConnection.SetDeadline(deadline)
	if err := tlsConnection.HandshakeContext(ctx); err != nil {
		return nil, nil, fmt.Errorf("bridge_websocket_tls_%s", errorCategory(err))
	}
	keyBytes := make([]byte, 16)
	if _, err := rand.Read(keyBytes); err != nil {
		return nil, nil, errors.New("bridge_websocket_key_failed")
	}
	key := base64.StdEncoding.EncodeToString(keyBytes)
	path := endpoint.EscapedPath()
	if path == "" {
		path = "/"
	}
	if endpoint.RawQuery != "" {
		path += "?" + endpoint.RawQuery
	}
	request := strings.Join([]string{
		"GET " + path + " HTTP/1.1",
		"Host: " + endpoint.Host,
		"Upgrade: websocket",
		"Connection: Upgrade",
		"Sec-WebSocket-Version: 13",
		"Sec-WebSocket-Key: " + key,
		"User-Agent: codexpp-multinode-proxy/" + componentVersion,
		"",
		"",
	}, "\r\n")
	if _, err := io.WriteString(tlsConnection, request); err != nil {
		return nil, nil, errors.New("bridge_websocket_handshake_write_failed")
	}
	reader := bufio.NewReaderSize(tlsConnection, 32*1024)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodGet})
	if err != nil {
		return nil, nil, errors.New("bridge_websocket_handshake_invalid")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusSwitchingProtocols ||
		!strings.EqualFold(strings.TrimSpace(response.Header.Get("Upgrade")), "websocket") ||
		!headerContainsToken(response.Header.Get("Connection"), "upgrade") {
		return nil, nil, fmt.Errorf("bridge_websocket_http_%d", response.StatusCode)
	}
	expectedHash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	expectedAccept := base64.StdEncoding.EncodeToString(expectedHash[:])
	if subtle.ConstantTimeCompare([]byte(strings.TrimSpace(response.Header.Get("Sec-WebSocket-Accept"))), []byte(expectedAccept)) != 1 {
		return nil, nil, errors.New("bridge_websocket_accept_invalid")
	}
	_ = tlsConnection.SetDeadline(time.Time{})
	failed = false
	return tlsConnection, reader, nil
}

func headerContainsToken(value, expected string) bool {
	for _, item := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(item), expected) {
			return true
		}
	}
	return false
}

const (
	bridgeWebSocketContinuation byte = 0
	bridgeWebSocketText         byte = 1
	bridgeWebSocketBinary       byte = 2
	bridgeWebSocketClose        byte = 8
	bridgeWebSocketPing         byte = 9
	bridgeWebSocketPong         byte = 10
)

func writeBridgeWebSocketFrame(writer io.Writer, opcode byte, payload []byte) error {
	if opcode > 0x0f {
		return errors.New("bridge_websocket_opcode_invalid")
	}
	if opcode >= bridgeWebSocketClose && len(payload) > 125 {
		return errors.New("bridge_websocket_control_frame_too_large")
	}
	header := []byte{0x80 | opcode}
	length := len(payload)
	switch {
	case length < 126:
		header = append(header, 0x80|byte(length))
	case uint64(length) <= 0xffff:
		header = append(header, 0x80|126, byte(length>>8), byte(length))
	default:
		header = append(header, 0x80|127)
		size := make([]byte, 8)
		binary.BigEndian.PutUint64(size, uint64(length))
		header = append(header, size...)
	}
	mask := make([]byte, 4)
	if _, err := rand.Read(mask); err != nil {
		return err
	}
	header = append(header, mask...)
	masked := make([]byte, length)
	for index := range payload {
		masked[index] = payload[index] ^ mask[index%4]
	}
	if written, err := writer.Write(header); err != nil {
		clearBytes(masked)
		return err
	} else if written != len(header) {
		clearBytes(masked)
		return io.ErrShortWrite
	}
	written, err := writer.Write(masked)
	clearBytes(masked)
	if err == nil && written != len(masked) {
		return io.ErrShortWrite
	}
	return err
}

func readBridgeWebSocketFrame(reader io.Reader) (byte, []byte, error) {
	head := make([]byte, 2)
	if _, err := io.ReadFull(reader, head); err != nil {
		return 0, nil, err
	}
	if head[0]&0x80 == 0 {
		return 0, nil, errors.New("bridge_websocket_fragmented_frame")
	}
	opcode := head[0] & 0x0f
	masked := head[1]&0x80 != 0
	length := uint64(head[1] & 0x7f)
	if length == 126 {
		size := make([]byte, 2)
		if _, err := io.ReadFull(reader, size); err != nil {
			return 0, nil, err
		}
		length = uint64(binary.BigEndian.Uint16(size))
	} else if length == 127 {
		size := make([]byte, 8)
		if _, err := io.ReadFull(reader, size); err != nil {
			return 0, nil, err
		}
		length = binary.BigEndian.Uint64(size)
	}
	if opcode >= bridgeWebSocketClose && length > 125 {
		return 0, nil, errors.New("bridge_websocket_control_frame_too_large")
	}
	if length > bridgeWebSocketMaxFrameBytes {
		return 0, nil, errors.New("bridge_websocket_frame_too_large")
	}
	var mask []byte
	if masked {
		mask = make([]byte, 4)
		if _, err := io.ReadFull(reader, mask); err != nil {
			return 0, nil, err
		}
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(reader, payload); err != nil {
		return 0, nil, err
	}
	if masked {
		for index := range payload {
			payload[index] ^= mask[index%4]
		}
	}
	if opcode == bridgeWebSocketText || opcode == bridgeWebSocketContinuation {
		clearBytes(payload)
		return 0, nil, errors.New("bridge_websocket_non_binary")
	}
	return opcode, payload, nil
}

func (c *bridgeBusinessConnection) register(requestID string) *bridgePending {
	pending := &bridgePending{channel: make(chan bridgeIncoming, bridgePendingBuffer)}
	pending.deliveryStopSignal()
	c.pendingMu.Lock()
	c.pending[requestID] = pending
	c.pendingMu.Unlock()
	return pending
}

func (c *bridgeBusinessConnection) unregister(requestID string) {
	c.pendingMu.Lock()
	delete(c.pending, requestID)
	c.pendingMu.Unlock()
}

func usesBridgeConcurrentStreamSlot(method uint64) bool {
	return method == bridgeMethodResponses || method == bridgeMethodChatCompletions || method == bridgeMethodResponsesCompact
}

func (c *bridgeBusinessConnection) acquireStreamSlot(ctx context.Context) error {
	if c.streamSlots == nil {
		return errors.New("bridge_stream_queue_unavailable")
	}
	select {
	case c.streamSlots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *bridgeBusinessConnection) releaseStreamSlot() {
	if c.streamSlots == nil {
		return
	}
	select {
	case <-c.streamSlots:
	default:
	}
}

func (c *bridgeBusinessConnection) send(requestID string, method uint64, payload []byte, hello bool) error {
	return c.sendContext(context.Background(), requestID, method, payload, hello)
}

func (c *bridgeBusinessConnection) sendContext(ctx context.Context, requestID string, method uint64, payload []byte, hello bool) error {
	// Bound both lock contention and transport writes. A caller with an earlier
	// cancellation/deadline keeps that bound; an idle peer cannot strand a chunk.
	writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := writeCtx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("bridge_connection_closed")
	}
	if !c.writeMu.TryLock() {
		// Only waiters poll the local mutex. A cancelled waiter must not close
		// the connection used by another request or leak a lock-taking goroutine.
		ticker := time.NewTicker(2 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-writeCtx.Done():
				return writeCtx.Err()
			case <-c.done:
				return errors.New("bridge_connection_closed")
			case <-ticker.C:
			}
			if c.writeMu.TryLock() {
				break
			}
		}
	}
	defer c.writeMu.Unlock()
	if err := writeCtx.Err(); err != nil {
		return err
	}
	if c.closed.Load() {
		return errors.New("bridge_connection_closed")
	}
	sequence := c.clientSequence.Load() + 1
	if sequence == 0 {
		c.close(errors.New("bridge_client_sequence_exhausted"))
		return errors.New("bridge_client_sequence_exhausted")
	}
	connectionID := c.connectionID
	if hello {
		connectionID = ""
	}
	if c.session == nil {
		return errors.New("bridge_session_material_invalid")
	}
	ack := c.serverSequence.Load()
	// Reject before encryption and before reserving the sequence. An unsent
	// oversized frame must not make every following frame fail sequence checks.
	teamFrame := method == bridgeMethodTeamControl && (c.teamContextNegotiated || c.teamResultRecoveryNegotiated || c.teamProjectMetadataNegotiated) && len(payload) <= bridgeTeamControlPayloadLimit
	if !hello && !teamFrame && bridgeFrameEncodedSize(c.session.ID, connectionID, requestID, method, sequence, ack,
		uint64(time.Now().UnixMilli()), uint64(len(payload))) > c.maxFrameBytes {
		return errors.New("bridge_frame_limit_exceeded")
	}
	frame, err := sealBridgeFrame(c.session, connectionID, requestID, method, sequence, ack, payload, "c2s", c.session.WSC2S)
	if err != nil {
		return err
	}
	encoded := encodeBridgeFrame(frame)
	defer clearBytes(encoded)
	if !hello && !teamFrame && uint64(len(encoded)) > c.maxFrameBytes {
		return errors.New("bridge_frame_limit_exceeded")
	}
	if err := writeCtx.Err(); err != nil {
		return err
	}
	// From this point a write may have reached the peer. Cancellation invalidates
	// the connection; never reuse it or replay the request after unknown delivery.
	cancelFinished := make(chan struct{})
	stopCancellation := context.AfterFunc(writeCtx, func() {
		c.close(writeCtx.Err())
		close(cancelFinished)
	})
	c.clientSequence.Store(sequence)
	err = writeBridgeWebSocketFrame(c.conn, bridgeWebSocketBinary, encoded)
	if !stopCancellation() {
		<-cancelFinished
	}
	if err != nil {
		c.close(err)
		if writeCtx.Err() != nil {
			return writeCtx.Err()
		}
		return errors.New("bridge_websocket_write_failed")
	}
	if err := writeCtx.Err(); err != nil {
		return err
	}
	return nil
}

func (c *bridgeBusinessConnection) readLoop() {
	for !c.closed.Load() {
		opcode, payload, err := readBridgeWebSocketFrame(c.reader)
		if err != nil {
			c.close(&bridgeDetailedError{code: "bridge_websocket_read_failed", cause: err})
			return
		}
		switch opcode {
		case bridgeWebSocketPing:
			c.writeMu.Lock()
			err = writeBridgeWebSocketFrame(c.conn, bridgeWebSocketPong, payload)
			c.writeMu.Unlock()
			if err != nil {
				c.close(errors.New("bridge_websocket_pong_failed"))
				return
			}
			continue
		case bridgeWebSocketPong:
			c.observeLatencyPong(payload, time.Now())
			clearBytes(payload)
			continue
		case bridgeWebSocketClose:
			c.close(&bridgeDetailedError{code: "bridge_websocket_closed", cause: bridgeWebSocketCloseDetail(payload)})
			return
		case bridgeWebSocketBinary:
		default:
			c.close(errors.New("bridge_websocket_non_binary"))
			return
		}
		encrypted, err := decodeBridgeFrame(payload)
		if err != nil {
			c.close(&bridgeDetailedError{code: "bridge_server_frame_invalid", cause: err})
			return
		}
		if expected := c.serverSequence.Load() + 1; encrypted.Sequence != expected {
			c.close(&bridgeDetailedError{code: "bridge_server_sequence_invalid", cause: fmt.Errorf("expected=%d received=%d", expected, encrypted.Sequence)})
			return
		}
		if c.connectionID != "" && encrypted.ConnectionID != c.connectionID {
			c.close(errors.New("bridge_connection_identity_mismatch"))
			return
		}
		plain, err := openBridgeFrame(c.session, encrypted, "s2c", c.session.WSS2C)
		if err != nil {
			c.close(err)
			return
		}
		c.serverSequence.Store(encrypted.Sequence)
		if encrypted.Method == bridgeMethodTerminalRoute {
			terminalRoute, terminalRouteNegotiated := c.terminalRouteState()
			if !encrypted.Final || !terminalRouteNegotiated || terminalRoute == nil {
				clearBytes(plain)
				continue
			}
			routeEnvelope, decodeErr := decodeTerminalControlOpaquePayload(plain)
			clearBytes(plain)
			if decodeErr != nil {
				continue
			}
			c.evidence.terminalRouteReceived(routeEnvelope, time.Now())
			deliveryErr := terminalRoute.Send(routeEnvelope)
			clearBytes(routeEnvelope)
			if deliveryErr != nil {
				c.close(errors.New("bridge_terminal_route_pipe_delivery_failed"))
				return
			}
			continue
		}
		if encrypted.Method == bridgeMethodAck {
			c.heartbeatMu.Lock()
			_, pendingHeartbeat := c.heartbeatPending[encrypted.RequestID]
			if pendingHeartbeat {
				delete(c.heartbeatPending, encrypted.RequestID)
			}
			c.heartbeatMu.Unlock()
			if pendingHeartbeat {
				c.evidence.bridgeHeartbeatAcknowledged(time.Now())
				clearBytes(plain)
				continue
			}
		}
		c.pendingMu.Lock()
		pending := c.pending[encrypted.RequestID]
		c.pendingMu.Unlock()
		if pending == nil {
			clearBytes(plain)
			continue
		}
		item := bridgeIncoming{method: encrypted.Method, final: encrypted.Final, plain: plain}
		if !deliverBridgeIncoming(pending, item, bridgePendingDeliveryTimeout) {
			clearBytes(plain)
			c.close(errors.New("bridge_pending_consumer_stalled"))
			return
		}
	}
}

func deliverBridgeIncoming(pending *bridgePending, item bridgeIncoming, timeout time.Duration) bool {
	if pending == nil || pending.channel == nil {
		return false
	}
	stop := pending.deliveryStopSignal()
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.closed {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case pending.channel <- item:
		return true
	case <-stop:
		return false
	case <-timer.C:
		return false
	}
}

func closeBridgePending(pending *bridgePending, reason error) {
	if pending == nil || pending.channel == nil {
		return
	}
	stop := pending.deliveryStopSignal()
	pending.deliveryStopOnce.Do(func() { close(stop) })
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if pending.closed {
		return
	}
	pending.closed = true
	select {
	case pending.channel <- bridgeIncoming{err: reason}:
	default:
	}
	close(pending.channel)
}

func (c *bridgeBusinessConnection) heartbeatLoop() {
	interval := time.Duration(c.heartbeatSeconds) * time.Second / 2
	if interval < time.Second {
		interval = time.Second
	}
	if interval > 30*time.Second {
		interval = 30 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if c.closed.Load() {
				return
			}
			now := time.Now()
			timeout := time.Duration(c.heartbeatSeconds) * time.Second * 3 / 2
			if timeout < 15*time.Second {
				timeout = 15 * time.Second
			}
			c.heartbeatMu.Lock()
			timedOut := false
			for _, sentAt := range c.heartbeatPending {
				if now.Sub(sentAt) > timeout {
					timedOut = true
					break
				}
			}
			c.heartbeatMu.Unlock()
			if timedOut {
				c.close(errors.New("bridge_heartbeat_timeout"))
				return
			}
			requestID, _ := bridgeUUID()
			c.heartbeatMu.Lock()
			c.heartbeatPending[requestID] = now
			c.heartbeatMu.Unlock()
			if err := c.send(requestID, bridgeMethodHeartbeat, nil, false); err != nil {
				c.heartbeatMu.Lock()
				delete(c.heartbeatPending, requestID)
				c.heartbeatMu.Unlock()
				return
			}
			c.evidence.bridgeHeartbeatSent(now)
		}
	}
}

func (c *bridgeBusinessConnection) latencyPingLoop() {
	if err := c.sendLatencyPing(time.Now()); err != nil {
		return
	}
	ticker := time.NewTicker(bridgeLatencyPingInterval)
	defer ticker.Stop()
	for {
		select {
		case <-c.done:
			return
		case now := <-ticker.C:
			if err := c.sendLatencyPing(now); err != nil {
				return
			}
		}
	}
}

func (c *bridgeBusinessConnection) sendLatencyPing(now time.Time) error {
	if c.closed.Load() {
		return errors.New("bridge_connection_closed")
	}
	c.latencyMu.Lock()
	for _, sentAt := range c.latencyPending {
		if now.Sub(sentAt) >= bridgeLatencyPongTimeout {
			c.latencyMu.Unlock()
			c.close(errors.New("bridge_websocket_latency_pong_timeout"))
			return errors.New("bridge_websocket_latency_pong_timeout")
		}
	}
	c.latencyMu.Unlock()

	payload := make([]byte, len(bridgeLatencyPingPayloadPrefix)+12)
	copy(payload, bridgeLatencyPingPayloadPrefix)
	if _, err := rand.Read(payload[len(bridgeLatencyPingPayloadPrefix):]); err != nil {
		clearBytes(payload)
		c.close(errors.New("bridge_websocket_latency_ping_random_failed"))
		return err
	}
	key := string(payload)
	c.writeMu.Lock()
	if c.closed.Load() {
		c.writeMu.Unlock()
		clearBytes(payload)
		return errors.New("bridge_connection_closed")
	}
	sentAt := time.Now()
	c.latencyMu.Lock()
	c.latencyPending[key] = sentAt
	c.latencyMu.Unlock()
	err := writeBridgeWebSocketFrame(c.conn, bridgeWebSocketPing, payload)
	c.writeMu.Unlock()
	clearBytes(payload)
	if err != nil {
		c.latencyMu.Lock()
		delete(c.latencyPending, key)
		c.latencyMu.Unlock()
		c.close(errors.New("bridge_websocket_latency_ping_failed"))
		return err
	}
	return nil
}

func (c *bridgeBusinessConnection) observeLatencyPong(payload []byte, observedAt time.Time) {
	key := string(payload)
	c.latencyMu.Lock()
	sentAt, matched := c.latencyPending[key]
	if matched {
		rtt := observedAt.Sub(sentAt)
		if rtt >= 0 {
			// RFC 6455 section 5.5.3 permits replying only to the latest
			// pending Ping. A matched newer Pong proves older probes were
			// superseded, not that the business connection is dead. Keep
			// later probes so a delayed old Pong cannot mask a real timeout.
			for pendingKey, pendingAt := range c.latencyPending {
				if !pendingAt.After(sentAt) {
					delete(c.latencyPending, pendingKey)
				}
			}
			c.latencyRTT = rtt
			c.latencyObservedAt = observedAt
		}
	}
	c.latencyMu.Unlock()
}

func (c *bridgeBusinessConnection) latencySnapshot() bridgeBusinessLatencySnapshot {
	snapshot := emptyBridgeBusinessLatencySnapshot(
		!c.closed.Load(),
		c.routeMode,
		c.connectionGeneration,
	)
	c.latencyMu.Lock()
	rtt := c.latencyRTT
	observedAt := c.latencyObservedAt
	c.latencyMu.Unlock()
	if !snapshot.ConnectionReady || observedAt.IsZero() || time.Since(observedAt) > bridgeLatencyPongTimeout {
		return snapshot
	}
	rttMicroseconds := rtt.Microseconds()
	if rttMicroseconds < 0 {
		return snapshot
	}
	snapshot.SampleAvailable = true
	snapshot.SampleObservedAtMS = observedAt.UnixMilli()
	snapshot.RTTMicroseconds = rttMicroseconds
	snapshot.OneWayMicroseconds = rttMicroseconds / 2
	return snapshot
}

func (c *bridgeBusinessConnection) close(reason error) {
	c.closeOnce.Do(func() {
		reasonCode := "bridge_connection_closed"
		if reason != nil {
			reasonCode = sanitizeDiagnostic(reason.Error())
		}
		c.closeReason.Store(reasonCode)
		c.closed.Store(true)
		close(c.done)
		// Interrupt the transport first. A stalled upstream write must never
		// block the resident reconnect loop or keep the terminal offline.
		_ = c.conn.SetDeadline(time.Now())
		_ = c.conn.Close()
		c.pendingMu.Lock()
		pending := c.pending
		c.pending = make(map[string]*bridgePending)
		c.pendingMu.Unlock()
		for _, request := range pending {
			closeBridgePending(request, reason)
		}
		c.heartbeatMu.Lock()
		clear(c.heartbeatPending)
		c.heartbeatMu.Unlock()
		c.latencyMu.Lock()
		clear(c.latencyPending)
		c.latencyRTT = 0
		c.latencyObservedAt = time.Time{}
		c.latencyMu.Unlock()
	})
}

func (c *bridgeBusinessConnection) closeReasonCode() string {
	if value := c.closeReason.Load(); value != nil {
		if reason, ok := value.(string); ok && reason != "" {
			return reason
		}
	}
	return "bridge_connection_closed"
}

func dialBridgeLocalSOCKS(ctx context.Context, config bridgeControlRequest, host string, port int) (net.Conn, error) {
	if config.ProxyHost != "127.0.0.1" || config.ProxyPort < 1 || config.ProxyPort > 65535 {
		return nil, errors.New("bridge_multinode_not_ready")
	}
	username := []byte(config.ProxyUsername)
	password := []byte(config.ProxyPassword)
	domain := []byte(normalizeDomain(host))
	if len(username) < 1 || len(username) > 255 || len(password) < 1 || len(password) > 255 || len(domain) < 1 || len(domain) > 253 {
		return nil, errors.New("bridge_proxy_credentials_invalid")
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", net.JoinHostPort(config.ProxyHost, strconv.Itoa(config.ProxyPort)))
	if err != nil {
		return nil, errors.New("bridge_proxy_connect_failed")
	}
	failed := true
	defer func() {
		if failed {
			_ = conn.Close()
		}
	}()
	deadline := time.Now().Add(5 * time.Second)
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write([]byte{5, 1, 2}); err != nil {
		return nil, errors.New("bridge_proxy_handshake_failed")
	}
	reply := make([]byte, 2)
	if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 5 || reply[1] != 2 {
		return nil, errors.New("bridge_proxy_auth_method_rejected")
	}
	auth := make([]byte, 0, 3+len(username)+len(password))
	auth = append(auth, 1, byte(len(username)))
	auth = append(auth, username...)
	auth = append(auth, byte(len(password)))
	auth = append(auth, password...)
	if _, err := conn.Write(auth); err != nil {
		return nil, errors.New("bridge_proxy_auth_failed")
	}
	if _, err := io.ReadFull(conn, reply); err != nil || reply[0] != 1 || reply[1] != 0 {
		return nil, errors.New("bridge_proxy_auth_failed")
	}
	connect := []byte{5, 1, 0, 3, byte(len(domain))}
	connect = append(connect, domain...)
	portBytes := make([]byte, 2)
	binary.BigEndian.PutUint16(portBytes, uint16(port))
	connect = append(connect, portBytes...)
	if _, err := conn.Write(connect); err != nil {
		return nil, errors.New("bridge_proxy_request_failed")
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil || head[0] != 5 || head[1] != 0 {
		return nil, errors.New("bridge_proxy_target_failed")
	}
	addressBytes := 0
	switch head[3] {
	case 1:
		addressBytes = 4
	case 4:
		addressBytes = 16
	case 3:
		length := make([]byte, 1)
		if _, err := io.ReadFull(conn, length); err != nil {
			return nil, errors.New("bridge_proxy_reply_invalid")
		}
		addressBytes = int(length[0])
	default:
		return nil, errors.New("bridge_proxy_reply_invalid")
	}
	if _, err := io.CopyN(io.Discard, conn, int64(addressBytes+2)); err != nil {
		return nil, errors.New("bridge_proxy_reply_invalid")
	}
	_ = conn.SetDeadline(time.Time{})
	failed = false
	return conn, nil
}

func sha256Bytes(value []byte) []byte {
	hash := sha256.Sum256(value)
	return hash[:]
}
