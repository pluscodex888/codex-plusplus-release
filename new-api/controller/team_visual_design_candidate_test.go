package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func visualCandidateControllerRouter(owner service.TeamOwner) *gin.Engine {
	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set("id", owner.UserID)
		common.SetContextKey(c, constant.ContextKeyAnswerUserID, owner.AnswerUserID)
	})
	r.POST("/runs/:run_id/visual-design-candidates", RegisterTeamVisualDesignCandidate)
	r.GET("/runs/:run_id/visual-design-candidates/:candidate_id", GetTeamVisualDesignCandidate)
	return r
}

// The context/Start/register calls are real. Synthetic image references remain
// unverified candidate claims; no model, image display or approval is exercised.
func visualCandidateControllerFixture(t *testing.T, capabilities ...json.RawMessage) (service.TeamOwner, model.TeamRun, []byte) {
	t.Helper()
	owner, receipt, stored := contextReceiptControllerFixture(t)
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.TeamRole{}, &model.TeamExecutionSnapshot{}, &model.TeamRun{}, &model.TeamRunTurn{}, &model.TeamRunEvent{}, &model.TeamVisualDesignCandidate{}))
	var envelope dto.TeamContextEnvelope
	require.NoError(t, common.Unmarshal([]byte(stored.EnvelopeJSON), &envelope))
	envelope.BaseContextReceiptID, envelope.BaseDigest = receipt.SnapshotID, receipt.Digest
	envelope.IdempotencyKey = "visual-files"
	envelope.History = dto.TeamContextHistory{Mode: "none", BaseSnapshotID: receipt.SnapshotID}
	if len(capabilities) > 0 {
		envelope.ToolsCapabilities = capabilities[0]
		envelope.CapabilitiesDigest, _ = service.TeamJSONDigest(capabilities[0])
		require.NoError(t, db.Create(&model.TeamRole{TeamID: 11, RoleKey: model.TeamRoleLeadArt, Name: "主美"}).Error)
	}
	doc := func(path string) dto.TeamVisualDesignDocumentRef {
		body := "{\"fixture\":\"" + path + "\"}"
		digest := service.TeamBytesDigest([]byte(body))
		envelope.FileContext = append(envelope.FileContext, dto.TeamContextFile{Path: path, State: "loaded", Body: body, Digest: digest})
		return dto.TeamVisualDesignDocumentRef{Ref: "file:" + path, SHA256: digest}
	}
	state := dto.TeamVisualDesignState{StateID: "default", PageID: "checkout", RequirementIDs: []string{"checkout-default"}, ReferenceImageID: "reference-image",
		Environment: dto.TeamVisualDesignEnvironment{Document: doc("environment.json"), OSBuild: "fixture OS <>&\u2028中文", BrowserBuild: "fixture browser", FontSetSHA256: service.TeamBytesDigest([]byte("font-set")), ViewportWidth: 1280, ViewportHeight: 720, DPR: 1, Zoom: 1, ColorProfile: "srgb", Locale: "zh-CN", Theme: "light"},
		DataFixture: doc("data.json"), DataLayoutContract: doc("layout.json"), LayerSpecification: doc("layers.json")}
	body, err := common.Marshal(envelope)
	require.NoError(t, err)
	updated, err := (service.TeamContextService{DB: db}).Submit(t.Context(), owner, body)
	require.NoError(t, err)
	config := model.TeamExecutionConfig{SchemaVersion: 1, TeamID: 11, TemplateID: 1, TemplateKey: model.TeamTemplateHeavy, TemplateRevision: 2, ExecutionConfigRevision: 2,
		Roles: []model.TeamExecutionRole{{RoleKey: model.TeamRoleAssistant, ContractVersion: model.TeamRoleContractVersion, EffectiveModel: "glm-5.3-flash", BaseRole: true}, {RoleKey: model.TeamRoleLeadArt, ContractVersion: model.TeamLeadArtContractVersion, EffectiveModel: "gpt-5.6-sol"}}}
	configRaw, err := common.Marshal(config)
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.TeamExecutionSnapshot{ID: 2, TeamID: 11, UserID: owner.UserID, TemplateRevision: 2, ExecutionConfigRevision: 2, ConfigJSON: string(configRaw), Digest: service.TeamBytesDigest(configRaw)}).Error)
	require.NoError(t, db.Model(&model.Team{}).Where("id = 11").Updates(map[string]any{"execution_config_revision": 2, "template_key": model.TeamTemplateHeavy}).Error)
	runs := service.TeamRunService{DB: db}
	accepted, err := runs.Start(t.Context(), owner, dto.TeamStartRequest{Model: "team:11", ContextReceiptID: updated.SnapshotID, ClientTurnID: envelope.ClientTurnID, IdempotencyKey: "visual-run", Input: json.RawMessage(`"prepare an unapproved design"`), MaxModelSteps: 8, MaxCostQuota: 50000})
	require.NoError(t, err)
	run, err := runs.Read(t.Context(), owner, accepted.RunID)
	require.NoError(t, err)
	manifest := dto.TeamVisualDesignManifest{Schema: dto.TeamVisualDesignManifestSchema,
		Scope:      dto.TeamVisualDesignScope{UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: strconv.FormatInt(run.TeamID, 10), TemplateKey: model.TeamTemplateHeavy, ConfigSnapshotDigest: run.ConfigSnapshotDigest, ProjectID: run.ProjectID, RunID: run.ID, SessionID: run.SessionID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch},
		BaselineID: "checkout", Revision: 1, InputSnapshotID: run.InputSnapshotID, GoalAnchorDigest: run.GoalAnchorDigest, RequirementIDs: []string{"checkout-default"},
		Images: []dto.TeamVisualDesignImage{{ImageID: "reference-image", ArtifactRef: "image-artifact:" + strings.Repeat("4", 32), SHA256: service.TeamBytesDigest([]byte("unverified image")), WidthPX: 1280, HeightPX: 720}}, States: []dto.TeamVisualDesignState{state}}
	raw, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	raw = append([]byte(" \r\n"), bytes.ReplaceAll(raw, []byte(`"dpr": 1,`), []byte(`"dpr": 1.0,`))...)
	raw = append(raw, '\r', '\n')
	_, _, err = service.ValidateTeamVisualDesignManifest(raw, manifest.Scope)
	require.NoError(t, err)
	return owner, *run, raw
}

func TestTeamVisualCandidateControllerPreservesRawBodyAndHasNoExecutionEffects(t *testing.T) {
	owner, run, raw := visualCandidateControllerFixture(t)
	router := visualCandidateControllerRouter(owner)
	path := "/runs/" + run.ID + "/visual-design-candidates"
	post := func(data []byte, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
		req.Header.Set("Idempotency-Key", key)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	w := post(raw, "candidate-1")
	require.Equal(t, 200, w.Code, w.Body.String())
	var response struct {
		Success bool                          `json:"success"`
		Data    dto.TeamVisualDesignCandidate `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &response))
	require.True(t, response.Success)
	require.Equal(t, string(raw), response.Data.ManifestRaw)
	require.Equal(t, service.TeamBytesDigest(raw), response.Data.RawSHA256)
	require.Equal(t, "requires_trusted_source", response.Data.ProofState)
	var fields struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &fields))
	require.Len(t, fields.Data, 10)
	require.NotContains(t, fields.Data, "approved")
	require.NotContains(t, fields.Data, "can_execute")
	require.NotContains(t, fields.Data, "manifest")
	read := httptest.NewRecorder()
	router.ServeHTTP(read, httptest.NewRequest(http.MethodGet, path+"/"+response.Data.CandidateID, nil))
	require.Equal(t, 200, read.Code, read.Body.String())
	require.JSONEq(t, w.Body.String(), read.Body.String())
	replay := post(raw, "candidate-1")
	require.Equal(t, 200, replay.Code, replay.Body.String())
	require.JSONEq(t, w.Body.String(), replay.Body.String())
	conflict := post(bytes.TrimSpace(raw), "candidate-1")
	require.Equal(t, 409, conflict.Code, conflict.Body.String())
	require.Contains(t, conflict.Body.String(), "team_visual_design_candidate_conflict")
	var row model.TeamVisualDesignCandidate
	require.NoError(t, model.DB.First(&row, "id = ?", response.Data.CandidateID).Error)
	require.Equal(t, raw, []byte(row.ManifestJSON))
	var after model.TeamRun
	require.NoError(t, model.DB.First(&after, "id = ?", run.ID).Error)
	require.Equal(t, run, after)
	for _, table := range []any{&model.TeamGrant{}, &model.TeamToolOperation{}, &model.TeamSemanticAcceptance{}} {
		require.False(t, model.DB.Migrator().HasTable(table))
	}
	for _, tc := range []struct {
		name               string
		owner              service.TeamOwner
		runID, candidateID string
		status             int
	}{
		{"missing authentication", service.TeamOwner{}, run.ID, response.Data.CandidateID, 401},
		{"other New API owner", service.TeamOwner{UserID: owner.UserID + 1, AnswerUserID: owner.AnswerUserID}, run.ID, response.Data.CandidateID, 404},
		{"other Answer owner", service.TeamOwner{UserID: owner.UserID, AnswerUserID: "other"}, run.ID, response.Data.CandidateID, 404},
		{"other run", owner, strings.Repeat("f", 32), response.Data.CandidateID, 404},
		{"other candidate", owner, run.ID, strings.Repeat("e", 32), 404},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/runs/"+tc.runID+"/visual-design-candidates/"+tc.candidateID+"?user_id=1", nil)
			req.Header.Set("New-Api-User", strconv.Itoa(owner.UserID))
			req.Header.Set("X-Answer-User-Id", owner.AnswerUserID)
			w := httptest.NewRecorder()
			visualCandidateControllerRouter(tc.owner).ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "manifest_raw")
		})
	}
}

type visualCandidateReadFailure struct{}

func (visualCandidateReadFailure) Read([]byte) (int, error) {
	return 0, errors.New("private transport failure")
}
func (visualCandidateReadFailure) Close() error { return nil }

func TestTeamVisualCandidateControllerHTTPBoundsAndHeader(t *testing.T) {
	owner := service.TeamOwner{UserID: 1, AnswerUserID: "owner"}
	path := "/runs/" + strings.Repeat("1", 32) + "/visual-design-candidates"
	for _, tc := range []struct {
		name   string
		keys   []string
		body   io.Reader
		status int
	}{
		{"missing header", nil, strings.NewReader("{}"), 400},
		{"duplicate same header", []string{"one", "one"}, strings.NewReader("{}"), 400},
		{"duplicate different header", []string{"one", "two"}, strings.NewReader("{}"), 400},
		{"empty header", []string{""}, strings.NewReader("{}"), 400},
		{"combined header", []string{"one,two"}, strings.NewReader("{}"), 422},
		{"long header", []string{strings.Repeat("a", 129)}, strings.NewReader("{}"), 422},
		{"space header", []string{"one two"}, strings.NewReader("{}"), 422},
		{"untrusted Unicode header", []string{"角色"}, strings.NewReader("{}"), 422},
		{"raw byte budget", []string{"one"}, bytes.NewReader(bytes.Repeat([]byte("x"), teamVisualDesignCandidateBodyLimit+1)), 413},
		{"transport failure", []string{"one"}, visualCandidateReadFailure{}, 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, path, tc.body)
			for _, key := range tc.keys {
				req.Header.Add("Idempotency-Key", key)
			}
			w := httptest.NewRecorder()
			visualCandidateControllerRouter(owner).ServeHTTP(w, req)
			require.Equal(t, tc.status, w.Code, w.Body.String())
			require.NotContains(t, w.Body.String(), "private transport failure")
		})
	}
	for _, length := range []int64{0, -1, 2} {
		req := httptest.NewRequest(http.MethodGet, path+"/"+strings.Repeat("2", 32), strings.NewReader("{}"))
		req.ContentLength = length
		w := httptest.NewRecorder()
		visualCandidateControllerRouter(owner).ServeHTTP(w, req)
		require.Equal(t, 400, w.Code, w.Body.String())
	}
}
