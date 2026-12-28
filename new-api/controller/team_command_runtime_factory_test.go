package controller

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/stretchr/testify/require"
)

// This fixture uses synthetic candidate bytes and a synthetic gateway principal,
// but creates its registration through the real Ed25519 verifier and SQL registry.
// HTTP gateway HMAC verification is exercised separately by the router tests.
func registeredCommandRuntimeControllerFixture(t *testing.T, owner service.TeamOwner, run model.TeamRun, runtime dto.TeamCommandTestRuntime) (*dto.TeamCommandRuntimeRegistration, dto.TeamCommandGatewaySource) {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.TeamCommandRuntimeRegistration{}))
	var project model.TeamProject
	require.NoError(t, model.DB.First(&project, "id = ?", run.ProjectID).Error)
	var binding model.TeamWorkspaceBinding
	require.NoError(t, model.DB.First(&binding, "id = ?", run.BindingID).Error)
	require.Equal(t, run.TeamID, project.TeamID)
	require.Equal(t, run.TeamID, binding.TeamID)
	require.Equal(t, run.WorkspaceEpoch, binding.WorkspaceEpoch)
	require.Equal(t, run.SessionID, binding.SessionID)
	now := time.Now().UTC().Truncate(time.Millisecond)
	catalogue := struct {
		Schema     string                            `json:"schema"`
		Candidates []dto.TeamCommandRuntimeCandidate `json:"candidates"`
	}{
		Schema:     dto.TeamCommandRuntimeCandidatesSchema,
		Candidates: []dto.TeamCommandRuntimeCandidate{{Runtime: runtime, RunnerProfile: dto.TeamCommandTestProfile, ValidUntilMS: now.Add(time.Hour).UnixMilli()}},
	}
	raw, err := common.Marshal(catalogue)
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "synthetic-controller-runtime-candidates.json")
	require.NoError(t, os.WriteFile(path, raw, 0600))
	t.Setenv("TEAM_COMMAND_RUNTIME_CANDIDATES_FILE", path)
	seed := make([]byte, ed25519.SeedSize)
	for index := range seed {
		seed[index] = byte(index + 1)
	}
	key := ed25519.NewKeyFromSeed(seed)
	publicKey := key.Public().(ed25519.PublicKey)
	device := dto.TeamVisualGatewayDeviceBinding{
		Profile: dto.TeamVisualGatewayDeviceProfile, DeviceID: "synthetic-controller-device", AuthVersion: "1", OwnershipRevision: "2", CredentialVersion: "3",
		PublicKeySHA256: service.TeamBytesDigest(publicKey), TerminalGatewayID: "synthetic-controller-terminal", TunnelGeneration: "4", DesktopBindID: "synthetic-controller-desktop", ConnectionEpoch: "5",
		AuthorizationExpiresAtMS: now.Add(time.Hour).UnixMilli(), ObservedAtMS: now.UnixMilli(), ValidUntilMS: now.Add(30 * time.Second).UnixMilli(),
	}
	source := dto.TeamCommandGatewaySource{
		Gateway: dto.TeamVisualGatewaySource{
			Version: dto.TeamCommandGatewayVersion, KeyID: "synthetic-controller-gateway-key", UserID: owner.UserID, AnswerUserID: owner.AnswerUserID,
			BridgeSessionID: run.SessionID, BridgeConnectionID: "synthetic-controller-connection", FrameRequestID: "synthetic-controller-registration", FrameMethod: 82, FrameSequence: 1, VerifiedAt: now.Unix(),
		},
		Device: device,
	}
	request := dto.TeamCommandRuntimeRegistrationRequest{
		Schema: dto.TeamCommandRuntimeRegisterSchema, IdempotencyKey: common.GetUUID(),
		Scope: dto.TeamCommandRuntimeScope{
			TeamID: strconv.FormatInt(run.TeamID, 10), ClientInstanceID: binding.ClientInstanceID, WorkspaceID: binding.WorkspaceID, WorkspaceEpoch: binding.WorkspaceEpoch,
			ProjectKey: project.ProjectKey, SessionID: binding.SessionID, BranchID: binding.BranchID,
		},
		Runtime:      runtime,
		DeviceID:     device.DeviceID,
		ObservedAtMS: now.UnixMilli(), ProofExpiresAtMS: now.Add(4 * time.Minute).UnixMilli(), DevicePublicKey: base64.StdEncoding.EncodeToString(publicKey),
	}
	digest, err := service.TeamCommandRuntimeHostProofDigest(request)
	require.NoError(t, err)
	request.DeviceSignature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte(dto.TeamCommandRuntimeHostProofDomain+"\n"+digest)))
	requestJSON, err := common.Marshal(request)
	require.NoError(t, err)
	source.Gateway.BodySHA256 = service.TeamBytesDigest(requestJSON)
	registry := service.TeamCommandRuntimeRegistry{DB: model.DB}
	registered, err := registry.Register(t.Context(), owner, source, request)
	require.NoError(t, err)
	require.NotNil(t, registered)
	pool, err := model.DB.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	return registered, source
}
