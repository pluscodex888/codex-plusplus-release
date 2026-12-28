package service

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const assistantProofStamp = int64(1801540800)

type assistantProofFixture struct {
	verifier  TeamAssistantRelayProofVerifier
	owner     TeamAssistantRelayOwner
	claims    TeamAssistantRelayProofClaims
	authority TeamAssistantRelayAuthority
	key       ed25519.PrivateKey
	template  []byte
}

func newAssistantProofFixture(t *testing.T) assistantProofFixture {
	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	a := TeamAssistantRelayAuthority{KeyID: "proof-fixture", PublicKey: base64.RawURLEncoding.EncodeToString(public),
		UserID: 17, TokenID: 29, AnswerUserID: "answer_fixture_1", SessionID: "maintenance-session", RunID: "maintenance-run",
		NotBefore: assistantProofStamp - 10, ExpiresAt: assistantProofStamp + 600}
	path := filepath.Join(t.TempDir(), "authorities.json")
	raw, err := common.Marshal(TeamAssistantRelayAuthorities{Schema: 1, Authorities: []TeamAssistantRelayAuthority{a}})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0600))
	template := []byte(" \r\n" + `{"model":"glm-5.3-flash","reasoning":{"effort":"high"},"metadata":{"number":900719925474099312345,"zero":-0,"decimal":1.2300e+20,"aiopentool_assistant_relay_proof":""},"input":"delivery.json 中文 \\u4e2d","max_output_tokens":8192}` + "\t\n")
	return assistantProofFixture{verifier: TeamAssistantRelayProofVerifier{DB: visualGatewayTestDB(t, ":memory:"), Now: func() time.Time { return time.Unix(assistantProofStamp, 0) }, AuthorityPath: path},
		owner: TeamAssistantRelayOwner{UserID: a.UserID, TokenID: a.TokenID, AnswerUserID: a.AnswerUserID}, authority: a, key: private, template: template,
		claims: TeamAssistantRelayProofClaims{Version: TeamAssistantRelayProofVersion, KeyID: a.KeyID, UserID: a.UserID, TokenID: a.TokenID, AnswerUserID: a.AnswerUserID,
			SessionID: a.SessionID, RunID: a.RunID, TeamRunID: "actual-team-run", StepID: "actual-sent-step", Model: "glm-5.3-flash", Reasoning: "high", Method: http.MethodPost, Path: "/v1/responses",
			IssuedAt: assistantProofStamp, ExpiresAt: assistantProofStamp + 60, Nonce: base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{7}, 18))}}
}

func (f assistantProofFixture) sign(t *testing.T, mutatePayload func([]byte) []byte) []byte {
	t.Helper()
	template, err := TeamAssistantRelayProofTemplate(f.template)
	require.NoError(t, err)
	f.claims.BodySHA256 = TeamBytesDigest(template)
	payload, err := common.Marshal(f.claims)
	require.NoError(t, err)
	if mutatePayload != nil {
		payload = mutatePayload(payload)
	}
	// Independent construction of the signed domain, not the verifier helper.
	signature := ed25519.Sign(f.key, append([]byte("team-assistant-relay-proof-v1\n"), payload...))
	envelope := base64.RawURLEncoding.EncodeToString(payload) + "." + base64.RawURLEncoding.EncodeToString(signature)
	raw, err := sjson.SetBytes(f.template, "metadata."+TeamAssistantRelayProofMetadataKey, envelope)
	require.NoError(t, err)
	return raw
}

func assistantProofRequest(raw []byte) *http.Request {
	return httptest.NewRequest(http.MethodPost, "http://relay.invalid/v1/responses", bytes.NewReader(raw))
}

func requireAssistantProofError(t *testing.T, err error, suffix string, status int) {
	t.Helper()
	var protocol *dto.TeamProtocolError
	require.ErrorAs(t, err, &protocol)
	assert.Equal(t, "team_assistant_relay_proof_"+suffix, protocol.Code)
	assert.Equal(t, status, protocol.HTTPStatus)
	assert.False(t, protocol.Retryable)
}

func TestTeamAssistantRelayProofExactWireAndPrivateScope(t *testing.T) {
	f := newAssistantProofFixture(t)
	raw := f.sign(t, nil)
	template, err := TeamAssistantRelayProofTemplate(raw)
	require.NoError(t, err)
	require.Equal(t, f.template, template)
	cleaned, source, present, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
	require.NoError(t, err)
	require.True(t, present)
	require.NotNil(t, source)
	assert.False(t, TeamAssistantRelayProofPresent(cleaned))
	assert.Contains(t, string(cleaned), `"number":900719925474099312345,"zero":-0,"decimal":1.2300e+20`)
	assert.Equal(t, "actual-team-run", source.TeamRunID)
	assert.Equal(t, TeamBytesDigest(f.template), source.BodySHA256)
	assert.Len(t, source.NonceSHA256, 64)
	ctx := WithTeamAssistantRelayProof(t.Context(), source)
	assert.True(t, TeamAssistantRelayProofAllowsOfficial(ctx, "glm-5.3-flash"))
	assert.False(t, TeamAssistantRelayProofAllowsOfficial(ctx, "glm-5.3"))
	assert.Nil(t, TeamRoleRelayFromContext(ctx), "proof does not manufacture a team grant")
	assert.Nil(t, TeamPlannerRelayFromContext(ctx), "proof does not manufacture a planner")
	assert.False(t, TeamAssistantRelayProofAllowsOfficial(WithTeamAssistantRelayProof(t.Context(), &TeamAssistantRelayProofSource{Model: "glm-5.3-flash"}), "glm-5.3-flash"))
	_, _, _, err = f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
	requireAssistantProofError(t, err, "replayed", 409)
	// The second middleware pass receives the stripped body; it has zero side effects.
	again, empty, present, err := (TeamAssistantRelayProofVerifier{}).Verify(ctx, TeamAssistantRelayOwner{}, nil, cleaned)
	require.NoError(t, err)
	assert.Equal(t, cleaned, again)
	assert.Nil(t, empty)
	assert.False(t, present)
	assert.True(t, TeamAssistantRelayProofAllowsOfficial(ctx, "glm-5.3-flash"))
}

func TestTeamAssistantRelayProofAbsentHasNoIO(t *testing.T) {
	raw := []byte(` { "model":"glm-5.3-flash", "metadata":{"aiopentool_provider_route":"glm_official"} } `)
	v := TeamAssistantRelayProofVerifier{AuthorityPath: "does-not-exist", Now: func() time.Time { panic("no clock read for ordinary request") }}
	cleaned, source, present, err := v.Verify(context.Background(), TeamAssistantRelayOwner{}, nil, raw)
	require.NoError(t, err)
	assert.Equal(t, raw, cleaned)
	assert.Nil(t, source)
	assert.False(t, present)
}

func TestTeamAssistantRelayProofRejectsAlteredAuthorityAndClaims(t *testing.T) {
	for name, alter := range map[string]func(*assistantProofFixture){
		"owner":                 func(f *assistantProofFixture) { f.owner.UserID++ },
		"token":                 func(f *assistantProofFixture) { f.owner.TokenID++ },
		"answer_owner":          func(f *assistantProofFixture) { f.owner.AnswerUserID = "another" },
		"absent_answer_context": func(f *assistantProofFixture) { f.owner.AnswerUserID = "" },
		"claims_owner":          func(f *assistantProofFixture) { f.claims.UserID++ },
		"claims_token":          func(f *assistantProofFixture) { f.claims.TokenID++ },
		"session":               func(f *assistantProofFixture) { f.claims.SessionID = "other-session" },
		"maintenance_run":       func(f *assistantProofFixture) { f.claims.RunID = "other-run" },
		"missing_real_run":      func(f *assistantProofFixture) { f.claims.TeamRunID = "" },
		"missing_step":          func(f *assistantProofFixture) { f.claims.StepID = "" },
		"model":                 func(f *assistantProofFixture) { f.claims.Model = "glm-5.3" },
		"reasoning":             func(f *assistantProofFixture) { f.claims.Reasoning = "low" },
		"audience":              func(f *assistantProofFixture) { f.claims.Path = "/v1/chat/completions" },
		"unknown_key":           func(f *assistantProofFixture) { f.claims.KeyID = "unknown-key" },
		"wrong_signing_key":     func(f *assistantProofFixture) { _, f.key, _ = ed25519.GenerateKey(rand.Reader) },
		"expired":               func(f *assistantProofFixture) { f.claims.IssuedAt -= 61; f.claims.ExpiresAt -= 61 },
		"future":                func(f *assistantProofFixture) { f.claims.IssuedAt += 6; f.claims.ExpiresAt += 6 },
		"long_lifetime":         func(f *assistantProofFixture) { f.claims.ExpiresAt++ },
		"nonce":                 func(f *assistantProofFixture) { f.claims.Nonce = "short" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newAssistantProofFixture(t)
			alter(&f)
			raw := f.sign(t, nil)
			cleaned, source, present, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
			requireAssistantProofError(t, err, "invalid", 403)
			assert.True(t, present)
			assert.Nil(t, source)
			assert.False(t, TeamAssistantRelayProofPresent(cleaned))
			var count int64
			require.NoError(t, f.verifier.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamAssistantRelayProofRejectsWireAndControlAmbiguity(t *testing.T) {
	for _, name := range []string{"body_number", "wrong_path", "query", "method", "duplicate_proof", "duplicate_model", "unknown_claim", "duplicate_claim", "public_hint", "team_metadata", "nonstring_proof"} {
		t.Run(name, func(t *testing.T) {
			f := newAssistantProofFixture(t)
			var alterPayload func([]byte) []byte
			if name == "unknown_claim" {
				alterPayload = func(p []byte) []byte { return append(p[:len(p)-1], []byte(`,"extra":true}`)...) }
			}
			if name == "duplicate_claim" {
				alterPayload = func(p []byte) []byte { return append(p[:len(p)-1], []byte(`,"step_id":"another"}`)...) }
			}
			if name == "public_hint" {
				f.template, _ = sjson.SetBytes(f.template, "metadata.aiopentool_provider_route", "glm_official")
			}
			if name == "team_metadata" {
				f.template, _ = sjson.SetBytes(f.template, "metadata.aiopentool_team_role", "assistant")
			}
			raw := f.sign(t, alterPayload)
			r := assistantProofRequest(raw)
			switch name {
			case "body_number":
				raw = bytes.Replace(raw, []byte("900719925474099312345"), []byte("900719925474099312346"), 1)
			case "wrong_path":
				r.URL.Path = "/v1/chat/completions"
			case "query":
				r.URL.RawQuery = "route=official"
			case "method":
				r.Method = http.MethodGet
			case "duplicate_proof":
				raw = bytes.Replace(raw, []byte(`"number":`), []byte(`"aiopentool_assistant_relay_proof":"bad","number":`), 1)
			case "duplicate_model":
				raw = bytes.Replace(raw, []byte(`"model":`), []byte(`"model":"glm-5.3-flash","model":`), 1)
			case "nonstring_proof":
				raw, _ = sjson.SetBytes(raw, "metadata."+TeamAssistantRelayProofMetadataKey, false)
			}
			cleaned, _, present, err := f.verifier.Verify(t.Context(), f.owner, r, raw)
			requireAssistantProofError(t, err, "invalid", 403)
			assert.True(t, present)
			assert.False(t, TeamAssistantRelayProofPresent(cleaned))
			assert.NotContains(t, string(cleaned), "team-assistant-relay-proof-v1")
		})
	}
}

func TestTeamAssistantRelayProofRegistryStorageAndExpiryFailClosed(t *testing.T) {
	t.Run("missing_registry", func(t *testing.T) {
		f := newAssistantProofFixture(t)
		f.verifier.AuthorityPath += ".missing"
		raw := f.sign(t, nil)
		_, _, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
		requireAssistantProofError(t, err, "unavailable", 503)
	})
	t.Run("environment_registry", func(t *testing.T) {
		f := newAssistantProofFixture(t)
		t.Setenv("TEAM_ASSISTANT_RELAY_AUTHORITY_FILE", f.verifier.AuthorityPath)
		f.verifier.AuthorityPath = ""
		raw := f.sign(t, nil)
		_, _, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
		require.NoError(t, err)
	})
	t.Run("storage_unavailable", func(t *testing.T) {
		f := newAssistantProofFixture(t)
		f.verifier.DB = nil
		raw := f.sign(t, nil)
		_, _, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
		requireAssistantProofError(t, err, "storage_unavailable", 503)
	})
	t.Run("expired_after_nonce_insert", func(t *testing.T) {
		f := newAssistantProofFixture(t)
		calls := 0
		f.verifier.Now = func() time.Time {
			calls++
			if calls >= 3 {
				return time.Unix(assistantProofStamp+61, 0)
			}
			return time.Unix(assistantProofStamp, 0)
		}
		raw := f.sign(t, nil)
		_, source, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
		requireAssistantProofError(t, err, "invalid", 403)
		assert.Nil(t, source)
		var count int64
		require.NoError(t, f.verifier.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
		assert.EqualValues(t, 1, count)
	})
}

func TestTeamAssistantRelayProofConcurrentReplayIsSingleUse(t *testing.T) {
	f := newAssistantProofFixture(t)
	raw := f.sign(t, nil)
	var wg sync.WaitGroup
	errors := make(chan error, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, _, err := f.verifier.Verify(context.Background(), f.owner, assistantProofRequest(raw), raw)
			errors <- err
		}()
	}
	wg.Wait()
	close(errors)
	accepted, replayed := 0, 0
	for err := range errors {
		if err == nil {
			accepted++
		} else {
			requireAssistantProofError(t, err, "replayed", 409)
			replayed++
		}
	}
	assert.Equal(t, 1, accepted)
	assert.Equal(t, 1, replayed)
}

func TestTeamAssistantRelayProofRejectsInvalidOrRevokedRegistration(t *testing.T) {
	for _, name := range []string{"expired", "not_yet_valid", "removed_key", "wrong_registered_token", "duplicate_key", "unknown_registry_field"} {
		t.Run(name, func(t *testing.T) {
			f := newAssistantProofFixture(t)
			raw := f.sign(t, nil)
			a := f.authority
			switch name {
			case "expired":
				a.ExpiresAt = assistantProofStamp
			case "not_yet_valid":
				a.NotBefore = assistantProofStamp + 1
			case "removed_key":
				a.KeyID = "replacement-key"
			case "wrong_registered_token":
				a.TokenID++
			}
			registry := TeamAssistantRelayAuthorities{Schema: 1, Authorities: []TeamAssistantRelayAuthority{a}}
			if name == "duplicate_key" {
				registry.Authorities = append(registry.Authorities, a)
			}
			registered, err := common.Marshal(registry)
			require.NoError(t, err)
			if name == "unknown_registry_field" {
				registered = append(registered[:len(registered)-1], []byte(`,"wildcard":true}`)...)
			}
			require.NoError(t, os.WriteFile(f.verifier.AuthorityPath, registered, 0600))
			cleaned, source, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
			if name == "duplicate_key" || name == "unknown_registry_field" {
				requireAssistantProofError(t, err, "unavailable", 503)
			} else {
				requireAssistantProofError(t, err, "invalid", 403)
			}
			assert.Nil(t, source)
			assert.False(t, TeamAssistantRelayProofPresent(cleaned))
			var count int64
			require.NoError(t, f.verifier.DB.Model(&model.TeamVisualGatewayNonce{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamAssistantRelayProofEscapedKeyAndEmptyMetadata(t *testing.T) {
	f := newAssistantProofFixture(t)
	f.template = []byte(`{"model":"glm-5.3-flash","reasoning":{"effort":"high"},"meta\u0064ata":{"aiopentool_assistant_relay_proof":""}}`)
	raw := f.sign(t, nil)
	template, err := TeamAssistantRelayProofTemplate(raw)
	require.NoError(t, err)
	assert.Equal(t, f.template, template)
	cleaned, _, _, err := f.verifier.Verify(t.Context(), f.owner, assistantProofRequest(raw), raw)
	require.NoError(t, err)
	assert.False(t, gjson.GetBytes(cleaned, "metadata").Exists())
	assert.False(t, strings.Contains(string(cleaned), TeamAssistantRelayProofMetadataKey))
}
