package controller

import (
	"bytes"
	"crypto/subtle"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// This is a bounded, explicitly selected local control-plane fixture. Its
// nonce selects a preseeded test owner; it is not a production login. All
// candidate writes/reads and bridge capabilities use the original controllers.
func TestTeamVisualCandidateWireFixture(t *testing.T) {
	selector := flag.Lookup("test.run")
	if selector == nil || selector.Value.String() != "^TestTeamVisualCandidateWireFixture$" {
		t.Skip("requires the exact explicit visual candidate wire selector")
	}
	output := os.Getenv("TEAM_VISUAL_CANDIDATE_WIRE_DIR")
	if output == "" || os.Getenv("TEAM_VISUAL_CANDIDATE_WIRE_ACK") != "LOCAL_SQLITE_NO_MODEL" {
		t.Skip("requires a fresh D directory and LOCAL_SQLITE_NO_MODEL acknowledgement")
	}
	abs, err := filepath.Abs(output)
	require.NoError(t, err)
	base, err := filepath.Abs("D:/team-scratch")
	require.NoError(t, err)
	rel, err := filepath.Rel(base, abs)
	require.NoError(t, err)
	require.True(t, filepath.IsAbs(output) && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)), "fixture output must be a D:/team-scratch child")
	// Resolve the existing parent as well, so a junction cannot redirect writes.
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	require.NoError(t, err)
	rel, err = filepath.Rel(base, parent)
	require.NoError(t, err)
	require.True(t, rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
	require.NoError(t, os.Mkdir(abs, 0700), "the output directory must be new")
	f := newTeamVisualCandidateWireFixture(t, abs)
	server := httptest.NewUnstartedServer(f)
	server.Config.ReadTimeout, server.Config.WriteTimeout = 5*time.Second, 10*time.Second
	server.Config.IdleTimeout = 5 * time.Second
	server.Start()
	t.Cleanup(server.Close)
	ready := filepath.Join(abs, "ready.json")
	t.Cleanup(func() { _ = os.Remove(ready) })
	raw, err := common.Marshal(gin.H{"schema": "team-visual-candidate-fixture/v1", "url": server.URL, "nonce": f.nonce})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(ready, raw, 0600))
	t.Log("visual candidate fixture ready; transient endpoint/nonce remain only in ready.json")
	select {
	case <-f.done:
	case <-time.After(90 * time.Second):
		f.mu.Lock()
		f.stopFailure("timeout", "fixture did not finish within 90 seconds")
		f.mu.Unlock()
	}
	f.mu.Lock()
	passed, failure := f.passed, f.firstFailure
	f.mu.Unlock()
	require.True(t, passed, "fixture did not pass: %s", failure)
}

type teamVisualCandidateWireRequest struct {
	Method string `json:"method"`
	Action string `json:"action"`
	Status int    `json:"status"`
	SHA256 string `json:"raw_sha256,omitempty"`
	Digest string `json:"digest,omitempty"`
}

type teamVisualCandidateWireFixture struct {
	mu           sync.Mutex
	db           *gorm.DB
	router       *gin.Engine
	owner        service.TeamOwner
	run          model.TeamRun
	raw          []byte
	digest       string
	nonce        string
	output       string
	done         chan struct{}
	stopped      bool
	passed       bool
	firstFailure string
	requests     []teamVisualCandidateWireRequest
}

func newTeamVisualCandidateWireFixture(t *testing.T, output string) *teamVisualCandidateWireFixture {
	t.Helper()
	priorRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = priorRedis })
	owner, run, raw := visualCandidateControllerFixture(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}))
	require.NoError(t, db.Create(&model.User{Id: owner.UserID, Username: "visual-wire-fixture", Status: common.UserStatusEnabled,
		IdentityProvider: common.GetPointer(model.AnswerIdentityProvider), ExternalUserID: common.GetPointer(owner.AnswerUserID)}).Error)
	digest, err := service.TeamJSONDigest(raw)
	require.NoError(t, err)
	f := &teamVisualCandidateWireFixture{db: db, owner: owner, run: run, raw: raw, digest: digest,
		nonce: common.GetUUID() + common.GetUUID(), output: output, done: make(chan struct{}), requests: []teamVisualCandidateWireRequest{}}
	f.router = visualCandidateControllerRouter(owner)
	f.router.GET("/api/team/bridge/v1/capabilities", GetTeamBridgeCapabilities)
	f.router.POST("/api/team/runs/:run_id/visual-design-candidates", RegisterTeamVisualDesignCandidate)
	f.router.GET("/api/team/runs/:run_id/visual-design-candidates/:candidate_id", GetTeamVisualDesignCandidate)
	f.router.GET("/fixture/capabilities", func(c *gin.Context) {
		teamOK(c, gin.H{"owner_scope": teamBridgeOwnerScope{AnswerUserID: owner.AnswerUserID, RelayUserID: strconv.Itoa(owner.UserID)}, "manifest_raw": string(raw)})
	})
	f.router.POST("/fixture/finish", f.finish)
	f.router.POST("/fixture/abort", func(c *gin.Context) {
		f.stopFailure("abort", "client aborted the fixture")
		teamOK(c, gin.H{"aborted": true})
	})
	return f
}

// The outer handler protects even the helper router's pre-registered routes.
// Serializing this tiny fixture also ensures finish cannot race an API write.
func (f *teamVisualCandidateWireFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	nonces := r.Header.Values("X-Fixture-Nonce")
	if len(nonces) != 1 || subtle.ConstantTimeCompare([]byte(nonces[0]), []byte(f.nonce)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopped {
		w.WriteHeader(http.StatusGone)
		return
	}
	// Short helper aliases are intentionally not exposed through this fixture.
	if !strings.HasPrefix(r.URL.Path, "/api/team/") && !strings.HasPrefix(r.URL.Path, "/fixture/") {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	entry := teamVisualCandidateWireRequest{Method: r.Method}
	prefix := "/api/team/runs/" + f.run.ID + "/visual-design-candidates"
	if r.URL.Path == prefix && r.Method == http.MethodPost {
		entry.Action = "register"
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, teamVisualDesignCandidateBodyLimit))
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(raw))
		entry.SHA256 = service.TeamBytesDigest(raw)
		entry.Digest, _ = service.TeamJSONDigest(raw)
	} else if strings.HasPrefix(r.URL.Path, prefix+"/") && r.Method == http.MethodGet {
		entry.Action = "get"
	}
	recorded := httptest.NewRecorder()
	f.router.ServeHTTP(recorded, r)
	if entry.Action != "" {
		entry.Status = recorded.Code
		f.requests = append(f.requests, entry)
	}
	for key, values := range recorded.Header() {
		w.Header()[key] = append([]string(nil), values...)
	}
	w.WriteHeader(recorded.Code)
	_, _ = w.Write(recorded.Body.Bytes())
}

func (f *teamVisualCandidateWireFixture) persist(name string, value any) error {
	raw, err := common.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(f.output, name), raw, 0600)
}

func (f *teamVisualCandidateWireFixture) stopFailure(kind, detail string) {
	if f.firstFailure == "" {
		f.firstFailure = detail
	}
	err := f.persist(kind+".json", gin.H{"schema": "team-visual-candidate-wire-failure/v1", "kind": kind,
		"first_failure": f.firstFailure, "requests": f.requests, "passed": false})
	if err != nil {
		f.firstFailure += "; could not persist failure evidence"
	}
	if !f.stopped {
		f.stopped = true
		close(f.done)
	}
}

func (f *teamVisualCandidateWireFixture) finish(c *gin.Context) {
	reader := http.MaxBytesReader(c.Writer, c.Request.Body, 0)
	defer reader.Close()
	if _, err := io.ReadAll(reader); err != nil {
		f.stopFailure("finish-failure", "finish does not accept a body")
		c.JSON(http.StatusBadRequest, gin.H{"success": false})
		return
	}
	proof, err := f.proof()
	if err == nil {
		err = f.persist("control-proof.json", proof)
	}
	if err != nil {
		f.stopFailure("finish-failure", err.Error())
		c.JSON(http.StatusConflict, gin.H{"success": false, "code": "fixture_proof_failed"})
		return
	}
	f.passed, f.stopped = true, true
	teamOK(c, proof)
	close(f.done)
}

func (f *teamVisualCandidateWireFixture) proof() (gin.H, error) {
	if f.firstFailure != "" || len(f.requests) != 4 {
		return nil, fmt.Errorf("expected four candidate controls with no earlier failure")
	}
	counts := map[string]int{}
	for _, request := range f.requests {
		counts[fmt.Sprintf("%s:%d", request.Action, request.Status)]++
		if request.Action == "register" {
			original := request.SHA256 == service.TeamBytesDigest(f.raw)
			if request.Digest != f.digest || (request.Status == 200 && !original) || (request.Status == 409 && original) {
				return nil, fmt.Errorf("registration did not preserve original raw bytes or test same-JCS raw conflict")
			}
		}
	}
	if !reflect.DeepEqual(counts, map[string]int{"register:200": 2, "get:200": 1, "register:409": 1}) {
		return nil, fmt.Errorf("unexpected candidate control statuses")
	}
	var rows []model.TeamVisualDesignCandidate
	if err := f.db.Find(&rows).Error; err != nil || len(rows) != 1 {
		return nil, fmt.Errorf("expected exactly one stored candidate")
	}
	row := rows[0]
	if string(row.ManifestJSON) != string(f.raw) || row.RawSHA256 != service.TeamBytesDigest(f.raw) || row.Digest != f.digest || row.RunID != f.run.ID || row.UserID != f.owner.UserID || row.AnswerUserID != f.owner.AnswerUserID {
		return nil, fmt.Errorf("stored candidate raw bytes, hashes or owner differ")
	}
	var current model.TeamRun
	if err := f.db.First(&current, "id = ?", f.run.ID).Error; err != nil || !reflect.DeepEqual(current, f.run) {
		return nil, fmt.Errorf("candidate registration changed the original run")
	}
	for _, table := range []any{&model.TeamTask{}, &model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		var count int64
		if err := f.db.Model(table).Count(&count).Error; err != nil || count != 0 {
			return nil, fmt.Errorf("candidate registration created execution or acceptance rows")
		}
	}
	return gin.H{"schema": "team-visual-candidate-wire-proof/v1", "candidate_id": row.ID,
		"run_id": row.RunID, "raw_sha256": row.RawSHA256, "digest": row.Digest,
		"proof_state": "requires_trusted_source", "candidate_count": 1, "run_unchanged": true,
		"task_count": 0, "grant_count": 0, "operation_count": 0, "semantic_acceptance_count": 0,
		"model_calls": 0, "request_counts": counts, "requests": f.requests,
		"authentication": "preseeded_local_fixture_owner_not_production_login",
		"image_source_display_user_approval_verified": false}, nil
}

// Producer-only real HTTP/SQLite check; it does not stand in for either native
// client's encrypted GW integration. Those independently call the opt-in test.
func TestTeamVisualCandidateWireProducerContract(t *testing.T) {
	f := newTeamVisualCandidateWireFixture(t, t.TempDir())
	server := httptest.NewServer(f)
	defer server.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	call := func(method, path string, body []byte, auth bool) (int, []byte) {
		t.Helper()
		request, err := http.NewRequest(method, server.URL+path, bytes.NewReader(body))
		require.NoError(t, err)
		if auth {
			request.Header.Set("X-Fixture-Nonce", f.nonce)
		}
		if method == http.MethodPost && strings.Contains(path, "visual-design-candidates") {
			request.Header.Set("Idempotency-Key", "visual-candidate-"+service.TeamBytesDigest(body))
		}
		response, err := client.Do(request)
		require.NoError(t, err)
		defer response.Body.Close()
		raw, err := io.ReadAll(response.Body)
		require.NoError(t, err)
		return response.StatusCode, raw
	}
	for _, path := range []string{"/fixture/capabilities", "/api/team/bridge/v1/capabilities", "/fixture/finish", "/fixture/abort", "/api/team/runs/" + f.run.ID + "/visual-design-candidates"} {
		status, _ := call(http.MethodGet, path, nil, false)
		require.Equal(t, 401, status)
	}
	status, raw := call(http.MethodGet, "/api/team/bridge/v1/capabilities", nil, true)
	require.Equal(t, 200, status, string(raw))
	var capabilities struct {
		Data teamBridgeCapabilities `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &capabilities))
	require.Equal(t, "team-read/v1", capabilities.Data.Protocol)
	require.True(t, capabilities.Data.ReadEnabled)
	require.False(t, capabilities.Data.ExecutionEnabled)
	require.Equal(t, &teamBridgeOwnerScope{AnswerUserID: f.owner.AnswerUserID, RelayUserID: strconv.Itoa(f.owner.UserID)}, capabilities.Data.OwnerScope)
	status, raw = call(http.MethodGet, "/fixture/capabilities", nil, true)
	require.Equal(t, 200, status)
	var metadata struct {
		Data struct {
			ManifestRaw string `json:"manifest_raw"`
		} `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &metadata))
	require.Equal(t, string(f.raw), metadata.Data.ManifestRaw)
	path := "/api/team/runs/" + f.run.ID + "/visual-design-candidates"
	status, raw = call(http.MethodPost, path, f.raw, true)
	require.Equal(t, 200, status, string(raw))
	var registered struct {
		Data dto.TeamVisualDesignCandidate `json:"data"`
	}
	require.NoError(t, common.Unmarshal(raw, &registered))
	require.Equal(t, string(f.raw), registered.Data.ManifestRaw)
	status, replay := call(http.MethodPost, path, f.raw, true)
	require.Equal(t, 200, status, string(replay))
	require.Equal(t, raw, replay)
	status, read := call(http.MethodGet, path+"/"+registered.Data.CandidateID, nil, true)
	require.Equal(t, 200, status, string(read))
	require.Equal(t, raw, read)
	status, raw = call(http.MethodPost, path, append(append([]byte(nil), f.raw...), ' '), true)
	require.Equal(t, 409, status, string(raw))
	status, raw = call(http.MethodPost, "/fixture/finish", nil, true)
	require.Equal(t, 200, status, string(raw))
	require.True(t, f.passed)
	proof, err := os.ReadFile(filepath.Join(f.output, "control-proof.json"))
	require.NoError(t, err)
	require.NotContains(t, string(proof), f.nonce)
	status, _ = call(http.MethodGet, path+"/"+registered.Data.CandidateID, nil, true)
	require.Equal(t, 410, status)
}

func TestTeamVisualCandidateWireAbortRetainsFailure(t *testing.T) {
	for _, tc := range []struct {
		name, path, evidence, message string
		status                        int
	}{
		{"incomplete_finish", "/fixture/finish", "finish-failure.json", "expected four candidate controls", 409},
		{"explicit_abort", "/fixture/abort", "abort.json", "client aborted the fixture", 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTeamVisualCandidateWireFixture(t, t.TempDir())
			request := httptest.NewRequest(http.MethodPost, tc.path, nil)
			request.Header.Set("X-Fixture-Nonce", f.nonce)
			response := httptest.NewRecorder()
			f.ServeHTTP(response, request)
			require.Equal(t, tc.status, response.Code)
			require.False(t, f.passed)
			select {
			case <-f.done:
			default:
				t.Fatal("failure did not stop the fixture")
			}
			raw, err := os.ReadFile(filepath.Join(f.output, tc.evidence))
			require.NoError(t, err)
			require.Contains(t, string(raw), tc.message)
			require.NotContains(t, string(raw), f.nonce)
			_, err = os.Stat(filepath.Join(f.output, "control-proof.json"))
			require.True(t, os.IsNotExist(err))
			later := httptest.NewRequest(http.MethodPost, "/fixture/finish", nil)
			later.Header.Set("X-Fixture-Nonce", f.nonce)
			response = httptest.NewRecorder()
			f.ServeHTTP(response, later)
			require.Equal(t, 410, response.Code)
			after, err := os.ReadFile(filepath.Join(f.output, tc.evidence))
			require.NoError(t, err)
			require.Equal(t, raw, after, "later calls must not erase the first failure")
		})
	}
}
