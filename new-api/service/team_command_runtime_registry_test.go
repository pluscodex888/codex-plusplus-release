package service

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func commandRuntimeSign(t *testing.T, request *dto.TeamCommandRuntimeRegistrationRequest, key ed25519.PrivateKey) {
	t.Helper()
	request.DevicePublicKey = base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey))
	digest, err := TeamCommandRuntimeHostProofDigest(*request)
	require.NoError(t, err)
	request.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(dto.TeamCommandRuntimeHostProofDomain+"\n"+digest)))
}

func TestTeamCommandRuntimeRegistryReplayRequiresOriginalPrincipal(t *testing.T) {
	registry, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	first, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	for _, field := range []string{"credential", "auth", "ownership", "tunnel", "bind", "connection"} {
		t.Run(field, func(t *testing.T) {
			changed := source
			switch field {
			case "credential":
				changed.Device.CredentialVersion = "99"
			case "auth":
				changed.Device.AuthVersion = "99"
			case "ownership":
				changed.Device.OwnershipRevision = "99"
			case "tunnel":
				changed.Device.TunnelGeneration = "99"
			case "bind":
				changed.Device.DesktopBindID = "changed-bind"
			case "connection":
				changed.Device.ConnectionEpoch = "99"
			}
			_, err := registry.Register(t.Context(), owner, changed, request)
			visualGatewayTestError(t, err, "team_command_runtime_proof_required", 401, false)
		})
	}
	changed := source
	changed.Gateway.BodySHA256 = TeamBytesDigest([]byte("same object, different wire bytes"))
	_, err = registry.Register(t.Context(), owner, changed, request)
	visualGatewayTestError(t, err, "team_command_runtime_idempotency_conflict", 409, false)
	replay, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.Equal(t, first, replay)
	var count int64
	require.NoError(t, registry.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	require.Equal(t, int64(1), count)
}

func TestTeamCommandRuntimeHostProofCrossLanguageVector(t *testing.T) {
	var vector struct {
		RequestRaw     string `json:"request_raw"`
		PayloadSHA256  string `json:"payload_sha256"`
		SigningMessage string `json:"signing_message"`
	}
	require.NoError(t, common.Unmarshal([]byte(commandRuntimeHostProofVector), &vector))
	request, err := ParseTeamCommandRuntimeRegistrationRequest([]byte(vector.RequestRaw))
	require.NoError(t, err)
	digest, err := TeamCommandRuntimeHostProofDigest(*request)
	require.NoError(t, err)
	require.Equal(t, "f2a0c23cf28c079609a07fa77f168f51c052e0cc26c033cfcb19491a7d79cd1c", digest)
	require.Equal(t, vector.PayloadSHA256, digest)
	require.Equal(t, dto.TeamCommandRuntimeHostProofDomain+"\n"+digest, vector.SigningMessage)
	key, err := base64.StdEncoding.DecodeString(request.DevicePublicKey)
	require.NoError(t, err)
	signature, err := base64.StdEncoding.DecodeString(request.DeviceSignature)
	require.NoError(t, err)
	require.True(t, ed25519.Verify(key, []byte(vector.SigningMessage), signature))
	request.DeviceID = "other-device"
	changed, err := TeamCommandRuntimeHostProofDigest(*request)
	require.NoError(t, err)
	require.False(t, ed25519.Verify(key, []byte(dto.TeamCommandRuntimeHostProofDomain+"\n"+changed), signature))
}

func newCommandRuntimeRegistryFixture(t *testing.T) (TeamCommandRuntimeRegistry, TeamOwner, dto.TeamCommandGatewaySource, dto.TeamCommandRuntimeRegistrationRequest, ed25519.PrivateKey) {
	t.Helper()
	now := time.Now().UTC().Truncate(time.Millisecond)
	db := visualGatewayTestDB(t, ":memory:")
	require.NoError(t, db.AutoMigrate(&model.Team{}, &model.TeamCommandRuntimeRegistration{}))
	owner := TeamOwner{UserID: 17, AnswerUserID: "answer-command-runtime-fixture"}
	require.NoError(t, db.Create(&model.Team{ID: 1, UserID: owner.UserID, Name: "Synthetic runtime registration team"}).Error)
	seed := make([]byte, ed25519.SeedSize)
	for index := range seed {
		seed[index] = byte(index + 1)
	}
	key := ed25519.NewKeyFromSeed(seed)
	device := dto.TeamVisualGatewayDeviceBinding{
		Profile: dto.TeamVisualGatewayDeviceProfile, DeviceID: "device-command-runtime", AuthVersion: "1", OwnershipRevision: "2", CredentialVersion: "3",
		PublicKeySHA256: TeamBytesDigest(key.Public().(ed25519.PublicKey)), TerminalGatewayID: "terminal-command-runtime", TunnelGeneration: "4", DesktopBindID: "desktop-command-runtime", ConnectionEpoch: "5",
		AuthorizationExpiresAtMS: now.Add(time.Hour).UnixMilli(), ObservedAtMS: now.UnixMilli(), ValidUntilMS: now.Add(30 * time.Second).UnixMilli(),
	}
	source := dto.TeamCommandGatewaySource{
		Gateway: dto.TeamVisualGatewaySource{Version: dto.TeamCommandGatewayVersion, KeyID: "command-fixture-key", UserID: owner.UserID, AnswerUserID: owner.AnswerUserID,
			BridgeSessionID: "session-command-runtime", BridgeConnectionID: "connection-command-runtime", FrameRequestID: "request-command-runtime", FrameMethod: 82, FrameSequence: 1, VerifiedAt: now.Unix()},
		Device: device,
	}
	candidate, _ := teamCommandRuntimeCandidateFixture()
	candidate.ValidUntilMS = now.Add(time.Hour).UnixMilli()
	raw, err := common.Marshal(teamCommandRuntimeCandidatesFile{Schema: dto.TeamCommandRuntimeCandidatesSchema, Candidates: []dto.TeamCommandRuntimeCandidate{candidate}})
	require.NoError(t, err)
	writeTeamCommandRuntimeCandidatesFixture(t, raw)
	request := dto.TeamCommandRuntimeRegistrationRequest{
		Schema: dto.TeamCommandRuntimeRegisterSchema, IdempotencyKey: "register-command-runtime-1",
		Scope:   dto.TeamCommandRuntimeScope{TeamID: "1", ClientInstanceID: "client-command-runtime", WorkspaceID: "workspace-command-runtime", WorkspaceEpoch: "epoch-command-runtime", ProjectKey: "project-command-runtime", SessionID: "session-command-runtime", BranchID: "branch-command-runtime"},
		Runtime: candidate.Runtime, DeviceID: device.DeviceID, ObservedAtMS: now.UnixMilli(), ProofExpiresAtMS: now.Add(4 * time.Minute).UnixMilli(),
	}
	commandRuntimeSign(t, &request, key)
	requestJSON, err := common.Marshal(request)
	require.NoError(t, err)
	source.Gateway.BodySHA256 = TeamBytesDigest(requestJSON)
	return TeamCommandRuntimeRegistry{DB: db, Now: func() time.Time { return now }}, owner, source, request, key
}

func TestTeamCommandRuntimeRegistryRegistersBeforeContextAdoption(t *testing.T) {
	registry, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	// Only the team and registry are present: registration must not depend on
	// a previously adopted project, workspace binding, execution run or task.
	assert.False(t, registry.DB.Migrator().HasTable(&model.TeamProject{}))
	assert.False(t, registry.DB.Migrator().HasTable(&model.TeamWorkspaceBinding{}))
	assert.False(t, registry.DB.Migrator().HasTable(&model.TeamRun{}))
	assert.False(t, registry.DB.Migrator().HasTable(&model.TeamTask{}))
	registered, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, registered)
	assert.NotEmpty(t, registered.RegistrationID)
	assert.Equal(t, request.Scope, registered.Scope)
	assert.Equal(t, request.Runtime, registered.Runtime)
	assert.Equal(t, dto.TeamCommandTestProfile, registered.RunnerProfile)
	assert.Equal(t, registry.now().UnixMilli(), registered.CreatedAtMS)
	assert.Equal(t, request.ProofExpiresAtMS, registered.ValidUntilMS)
	assert.Greater(t, registered.ValidUntilMS, source.Device.ValidUntilMS)
	_, fileDigest, err := loadTeamCommandRuntimeCandidate(request.Runtime, registry.now())
	require.NoError(t, err)
	assert.Equal(t, fileDigest, registered.CandidateFileSHA256)
	var stored model.TeamCommandRuntimeRegistration
	require.NoError(t, registry.DB.First(&stored, "id = ?", registered.RegistrationID).Error)
	assert.Equal(t, owner.UserID, stored.UserID)
	assert.Equal(t, owner.AnswerUserID, stored.AnswerUserID)
	assert.Equal(t, request.IdempotencyKey, stored.IdempotencyKey)
	var retained dto.TeamCommandRuntimeRegistrationRequest
	require.NoError(t, common.DecodeJsonStrict([]byte(stored.RequestJSON), &retained))
	assert.Equal(t, request, retained)
}

func TestTeamCommandRuntimeRegistryReplayKeepsOriginalExpiredLease(t *testing.T) {
	registry, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	first, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, first)
	replay, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	assert.Equal(t, first, replay)
	later := time.UnixMilli(request.ProofExpiresAtMS + 1)
	registry.Now = func() time.Time { return later }
	source.Gateway.VerifiedAt = later.Unix()
	source.Device.ObservedAtMS = later.UnixMilli()
	source.Device.ValidUntilMS = later.Add(30 * time.Second).UnixMilli()
	replay, err = registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, replay)
	assert.Equal(t, first, replay)
	assert.Less(t, replay.ValidUntilMS, later.UnixMilli())
	var count int64
	require.NoError(t, registry.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	assert.EqualValues(t, 1, count)
}

func TestTeamCommandRuntimeRegistryConflictAndRenewal(t *testing.T) {
	registry, owner, source, request, key := newCommandRuntimeRegistryFixture(t)
	first, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, first)
	conflict := request
	conflict.Scope.SessionID = "other-session-command-runtime"
	commandRuntimeSign(t, &conflict, key)
	result, err := registry.Register(t.Context(), owner, source, conflict)
	visualGatewayTestError(t, err, "team_command_runtime_idempotency_conflict", 409, false)
	assert.Nil(t, result)
	later := registry.now().Add(time.Minute)
	registry.Now = func() time.Time { return later }
	source.Gateway.VerifiedAt = later.Unix()
	source.Device.ObservedAtMS = later.UnixMilli()
	source.Device.ValidUntilMS = later.Add(30 * time.Second).UnixMilli()
	renewal := request
	renewal.IdempotencyKey = "register-command-runtime-renewal"
	renewal.ObservedAtMS = later.UnixMilli()
	renewal.ProofExpiresAtMS = later.Add(4 * time.Minute).UnixMilli()
	commandRuntimeSign(t, &renewal, key)
	renewed, err := registry.Register(t.Context(), owner, source, renewal)
	require.NoError(t, err)
	require.NotNil(t, renewed)
	assert.NotEqual(t, first.RegistrationID, renewed.RegistrationID)
	assert.Greater(t, renewed.ValidUntilMS, first.ValidUntilMS)
	assert.Equal(t, first.Scope, renewed.Scope)
	var original model.TeamCommandRuntimeRegistration
	require.NoError(t, registry.DB.First(&original, "id = ?", first.RegistrationID).Error)
	assert.Equal(t, first.ValidUntilMS, original.ValidUntilMS)
	assert.Equal(t, first.CreatedAtMS, original.CreatedAtMS)
	var count int64
	require.NoError(t, registry.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	assert.EqualValues(t, 2, count)
}

func TestTeamCommandRuntimeRegistryRejectsUntrustedInputs(t *testing.T) {
	cases := []struct {
		name   string
		code   string
		status int
		mutate func(*testing.T, *dto.TeamCommandGatewaySource, *dto.TeamCommandRuntimeRegistrationRequest, ed25519.PrivateKey)
	}{
		{"bad_signature", "team_command_runtime_proof_required", 401, func(t *testing.T, _ *dto.TeamCommandGatewaySource, request *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			request.DeviceSignature = base64.StdEncoding.EncodeToString(make([]byte, ed25519.SignatureSize))
		}},
		{"signed_body_tampered", "team_command_runtime_proof_required", 401, func(t *testing.T, _ *dto.TeamCommandGatewaySource, request *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			request.Scope.WorkspaceEpoch = "tampered-workspace-epoch"
		}},
		{"cross_principal", "team_command_runtime_proof_required", 401, func(t *testing.T, _ *dto.TeamCommandGatewaySource, request *dto.TeamCommandRuntimeRegistrationRequest, key ed25519.PrivateKey) {
			request.DeviceID = "other-device"
			commandRuntimeSign(t, request, key)
		}},
		{"wrong_public_key", "team_command_runtime_proof_required", 401, func(t *testing.T, _ *dto.TeamCommandGatewaySource, request *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			commandRuntimeSign(t, request, ed25519.NewKeyFromSeed(make([]byte, ed25519.SeedSize)))
		}},
		{"candidate_file_missing", "team_command_runtime_candidate_unavailable", 409, func(t *testing.T, _ *dto.TeamCommandGatewaySource, _ *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", "")
		}},
		{"candidate_not_registered", "team_command_runtime_candidate_unavailable", 409, func(t *testing.T, _ *dto.TeamCommandGatewaySource, request *dto.TeamCommandRuntimeRegistrationRequest, key ed25519.PrivateKey) {
			request.Runtime.CandidateID = "untrusted-synthetic-candidate"
			commandRuntimeSign(t, request, key)
		}},
		{"source_owner_mismatch", "team_command_runtime_proof_required", 401, func(t *testing.T, source *dto.TeamCommandGatewaySource, _ *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			source.Gateway.AnswerUserID = "other-answer-owner"
		}},
		{"source_stale", "team_command_runtime_proof_required", 401, func(t *testing.T, source *dto.TeamCommandGatewaySource, _ *dto.TeamCommandRuntimeRegistrationRequest, _ ed25519.PrivateKey) {
			source.Device.ValidUntilMS = source.Device.ObservedAtMS
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			registry, owner, source, request, key := newCommandRuntimeRegistryFixture(t)
			test.mutate(t, &source, &request, key)
			result, err := registry.Register(t.Context(), owner, source, request)
			visualGatewayTestError(t, err, test.code, test.status, false)
			assert.Nil(t, result)
			var count int64
			require.NoError(t, registry.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
			assert.Zero(t, count)
		})
	}
}

func TestTeamCommandRuntimeRegistryIsolatesOwners(t *testing.T) {
	registry, owner, source, request, key := newCommandRuntimeRegistryFixture(t)
	first, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, first)
	other := TeamOwner{UserID: 18, AnswerUserID: "other-answer-command-owner"}
	source.Gateway.UserID = other.UserID
	source.Gateway.AnswerUserID = other.AnswerUserID
	result, err := registry.Register(t.Context(), other, source, request)
	visualGatewayTestError(t, err, "team_command_runtime_scope_unavailable", 409, false)
	assert.Nil(t, result)
	require.NoError(t, registry.DB.Create(&model.Team{ID: 2, UserID: other.UserID, Name: "Other synthetic runtime team"}).Error)
	request.Scope.TeamID = "2"
	commandRuntimeSign(t, &request, key)
	registered, err := registry.Register(t.Context(), other, source, request)
	require.NoError(t, err)
	require.NotNil(t, registered)
	assert.NotEqual(t, first.RegistrationID, registered.RegistrationID)
	assert.Equal(t, "2", registered.Scope.TeamID)
	var rows []model.TeamCommandRuntimeRegistration
	require.NoError(t, registry.DB.Order("user_id").Find(&rows).Error)
	require.Len(t, rows, 2)
	assert.NotEqual(t, rows[0].OwnerKey, rows[1].OwnerKey)
	assert.Equal(t, rows[0].IdempotencyKey, rows[1].IdempotencyKey)
	assert.Equal(t, owner.AnswerUserID, rows[0].AnswerUserID)
	assert.Equal(t, other.AnswerUserID, rows[1].AnswerUserID)
}

func TestTeamCommandRuntimeRegistryRowsAreImmutable(t *testing.T) {
	registry, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	registered, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, registered)
	var before model.TeamCommandRuntimeRegistration
	require.NoError(t, registry.DB.First(&before, "id = ?", registered.RegistrationID).Error)
	updateTarget := before
	err = registry.DB.Model(&updateTarget).Update("valid_until_ms", before.ValidUntilMS+60000).Error
	assert.ErrorIs(t, err, model.ErrTeamCommandRuntimeImmutable)
	changed := before
	changed.RuntimeJSON = model.TeamDocument(`{}`)
	assert.ErrorIs(t, registry.DB.Save(&changed).Error, model.ErrTeamCommandRuntimeImmutable)
	assert.ErrorIs(t, registry.DB.Delete(&before).Error, model.ErrTeamCommandRuntimeImmutable)
	var after model.TeamCommandRuntimeRegistration
	require.NoError(t, registry.DB.First(&after, "id = ?", registered.RegistrationID).Error)
	assert.Equal(t, before, after)
}

func TestTeamCommandRuntimeRegistryParseRequiresExactWireFields(t *testing.T) {
	_, _, _, request, _ := newCommandRuntimeRegistryFixture(t)
	encoded, err := common.Marshal(request)
	require.NoError(t, err)
	parsed, err := ParseTeamCommandRuntimeRegistrationRequest(encoded)
	require.NoError(t, err)
	require.NotNil(t, parsed)
	assert.Equal(t, request, *parsed)
	raw := string(encoded)
	for _, field := range []string{"schema", "team_id", "node_version", "device_id"} {
		key := `"` + field + `":`
		for name, invalid := range map[string]string{
			"wrong_case":     strings.Replace(raw, key, `"`+strings.ToUpper(field)+`":`, 1),
			"duplicate":      strings.Replace(raw, key, key+`"ignored",`+key, 1),
			"unknown":        strings.Replace(raw, key, `"untrusted_extra":null,`+key, 1),
			"case_duplicate": strings.Replace(raw, key, `"`+strings.ToUpper(field)+`":"ignored",`+key, 1),
		} {
			t.Run(field+"/"+name, func(t *testing.T) {
				parsed, err := ParseTeamCommandRuntimeRegistrationRequest([]byte(invalid))
				visualGatewayTestError(t, err, "team_command_runtime_invalid", 400, false)
				assert.Nil(t, parsed)
			})
		}
	}
	t.Run("trailing_json", func(t *testing.T) {
		parsed, err := ParseTeamCommandRuntimeRegistrationRequest([]byte(raw + "{}"))
		visualGatewayTestError(t, err, "team_command_runtime_invalid", 400, false)
		assert.Nil(t, parsed)
	})
}

func TestTeamCommandRuntimeRegistryRejectsSourceExpiryDuringLookup(t *testing.T) {
	registry, owner, source, request, _ := newCommandRuntimeRegistryFixture(t)
	now := registry.now()
	observations := 0
	registry.Now = func() time.Time {
		observations++
		if observations == 1 {
			return now
		}
		return now.Add(31 * time.Second)
	}
	registered, err := registry.Register(t.Context(), owner, source, request)
	visualGatewayTestError(t, err, "team_command_runtime_proof_required", 401, false)
	assert.Nil(t, registered)
	var count int64
	require.NoError(t, registry.DB.Model(&model.TeamCommandRuntimeRegistration{}).Count(&count).Error)
	assert.Zero(t, count)
}

// Public synthetic cross-language fixture; never production key material.
const commandRuntimeHostProofVector = `{
  "schema": "team-command-runtime-host-proof-golden/v1",
  "synthetic": true,
  "description": "PUBLIC synthetic seed 00..1f. Not a production identity, candidate, registration or authority.",
  "synthetic_seed_hex": "000102030405060708090a0b0c0d0e0f101112131415161718191a1b1c1d1e1f",
  "device_public_key": "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg=",
  "payload": {
    "schema": "team-command-runtime-register/v1",
    "idempotency_key": "synthetic:registration-1",
    "scope": {
      "team_id": "17",
      "client_instance_id": "synthetic-client",
      "workspace_id": "synthetic-workspace",
      "workspace_epoch": "synthetic-epoch",
      "project_key": "synthetic-project",
      "session_id": "synthetic-session",
      "branch_id": "native"
    },
    "runtime": {
      "platform": "windows",
      "candidate_id": "synthetic-command-candidate",
      "node_version": "v24.18.0",
      "node_sha256": "1111111111111111111111111111111111111111111111111111111111111111",
      "runner_sha256": "2222222222222222222222222222222222222222222222222222222222222222",
      "worker_sha256": "3333333333333333333333333333333333333333333333333333333333333333",
      "isolation_evidence_digest": "4444444444444444444444444444444444444444444444444444444444444444"
    },
    "device_id": "00000000-0000-8000-8000-000000000001",
    "observed_at_ms": 1791235200000,
    "proof_expires_at_ms": 1791235500000,
    "device_public_key": "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg="
  },
  "canonical_payload": "{\"device_id\":\"00000000-0000-8000-8000-000000000001\",\"device_public_key\":\"A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg=\",\"idempotency_key\":\"synthetic:registration-1\",\"observed_at_ms\":1791235200000,\"proof_expires_at_ms\":1791235500000,\"runtime\":{\"candidate_id\":\"synthetic-command-candidate\",\"isolation_evidence_digest\":\"4444444444444444444444444444444444444444444444444444444444444444\",\"node_sha256\":\"1111111111111111111111111111111111111111111111111111111111111111\",\"node_version\":\"v24.18.0\",\"platform\":\"windows\",\"runner_sha256\":\"2222222222222222222222222222222222222222222222222222222222222222\",\"worker_sha256\":\"3333333333333333333333333333333333333333333333333333333333333333\"},\"schema\":\"team-command-runtime-register/v1\",\"scope\":{\"branch_id\":\"native\",\"client_instance_id\":\"synthetic-client\",\"project_key\":\"synthetic-project\",\"session_id\":\"synthetic-session\",\"team_id\":\"17\",\"workspace_epoch\":\"synthetic-epoch\",\"workspace_id\":\"synthetic-workspace\"}}",
  "payload_sha256": "f2a0c23cf28c079609a07fa77f168f51c052e0cc26c033cfcb19491a7d79cd1c",
  "signing_message": "team-command-runtime-host-proof/v1\nf2a0c23cf28c079609a07fa77f168f51c052e0cc26c033cfcb19491a7d79cd1c",
  "device_signature": "kMjnVtyph2xATYeVuRSeFZVpIjOPxYAjwbp2eDJxOvXTp0zxw2AHRgNEAzvulf1vslALtiV9t4xr1ok/mOjvAA==",
  "request": {
    "schema": "team-command-runtime-register/v1",
    "idempotency_key": "synthetic:registration-1",
    "scope": {
      "team_id": "17",
      "client_instance_id": "synthetic-client",
      "workspace_id": "synthetic-workspace",
      "workspace_epoch": "synthetic-epoch",
      "project_key": "synthetic-project",
      "session_id": "synthetic-session",
      "branch_id": "native"
    },
    "runtime": {
      "platform": "windows",
      "candidate_id": "synthetic-command-candidate",
      "node_version": "v24.18.0",
      "node_sha256": "1111111111111111111111111111111111111111111111111111111111111111",
      "runner_sha256": "2222222222222222222222222222222222222222222222222222222222222222",
      "worker_sha256": "3333333333333333333333333333333333333333333333333333333333333333",
      "isolation_evidence_digest": "4444444444444444444444444444444444444444444444444444444444444444"
    },
    "device_id": "00000000-0000-8000-8000-000000000001",
    "observed_at_ms": 1791235200000,
    "proof_expires_at_ms": 1791235500000,
    "device_public_key": "A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg=",
    "device_signature": "kMjnVtyph2xATYeVuRSeFZVpIjOPxYAjwbp2eDJxOvXTp0zxw2AHRgNEAzvulf1vslALtiV9t4xr1ok/mOjvAA=="
  },
  "request_raw": "{\"device_id\":\"00000000-0000-8000-8000-000000000001\",\"device_public_key\":\"A6EHv/POEL4dcN0Y50vAmWfk1jCbpQ1fHdyGZBJVMbg=\",\"device_signature\":\"kMjnVtyph2xATYeVuRSeFZVpIjOPxYAjwbp2eDJxOvXTp0zxw2AHRgNEAzvulf1vslALtiV9t4xr1ok/mOjvAA==\",\"idempotency_key\":\"synthetic:registration-1\",\"observed_at_ms\":1791235200000,\"proof_expires_at_ms\":1791235500000,\"runtime\":{\"candidate_id\":\"synthetic-command-candidate\",\"isolation_evidence_digest\":\"4444444444444444444444444444444444444444444444444444444444444444\",\"node_sha256\":\"1111111111111111111111111111111111111111111111111111111111111111\",\"node_version\":\"v24.18.0\",\"platform\":\"windows\",\"runner_sha256\":\"2222222222222222222222222222222222222222222222222222222222222222\",\"worker_sha256\":\"3333333333333333333333333333333333333333333333333333333333333333\"},\"schema\":\"team-command-runtime-register/v1\",\"scope\":{\"branch_id\":\"native\",\"client_instance_id\":\"synthetic-client\",\"project_key\":\"synthetic-project\",\"session_id\":\"synthetic-session\",\"team_id\":\"17\",\"workspace_epoch\":\"synthetic-epoch\",\"workspace_id\":\"synthetic-workspace\"}}"
}
`
