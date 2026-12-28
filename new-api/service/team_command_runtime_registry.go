package service

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const teamCommandRuntimeMaximumMS = int64(5 * 60 * 1000)

type TeamCommandRuntimeRegistry struct {
	DB  *gorm.DB
	Now func() time.Time
}

func (s TeamCommandRuntimeRegistry) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func teamCommandRuntimeError(code, message string) error {
	status := 409
	if code == "invalid" {
		status = 400
	}
	if code == "proof_required" {
		status = 401
	}
	return teamProtocolError("team_command_runtime_"+code, status, message)
}

func teamCommandRuntimeStorage() error {
	return &dto.TeamProtocolError{Code: "team_storage_unavailable", Message: "team state is temporarily unavailable", HTTPStatus: 503, Retryable: true}
}

func ParseTeamCommandRuntimeRegistrationRequest(raw []byte) (*dto.TeamCommandRuntimeRegistrationRequest, error) {
	var request dto.TeamCommandRuntimeRegistrationRequest
	if len(raw) == 0 || len(raw) > 32*1024 || common.DecodeJsonStrict(raw, &request) != nil || !teamCommandRuntimeRegistrationFieldsExact(raw) {
		return nil, teamCommandRuntimeError("invalid", "invalid command runtime registration")
	}
	if _, err := teamCommandRuntimeRequestScope(request); err != nil {
		return nil, err
	}
	return &request, nil
}

func teamCommandRuntimeRegistrationFieldsExact(raw []byte) bool {
	var root map[string]json.RawMessage
	if common.Unmarshal(raw, &root) != nil || len(root) != 9 {
		return false
	}
	for _, name := range []string{"schema", "idempotency_key", "scope", "runtime", "device_id", "observed_at_ms", "proof_expires_at_ms", "device_public_key", "device_signature"} {
		if root[name] == nil {
			return false
		}
	}
	for _, group := range []struct {
		name   string
		fields []string
	}{
		{"scope", []string{"team_id", "client_instance_id", "workspace_id", "workspace_epoch", "project_key", "session_id", "branch_id"}},
		{"runtime", []string{"platform", "candidate_id", "node_version", "node_sha256", "runner_sha256", "worker_sha256", "isolation_evidence_digest"}},
	} {
		var object map[string]json.RawMessage
		if common.Unmarshal(root[group.name], &object) != nil || len(object) != len(group.fields) {
			return false
		}
		for _, name := range group.fields {
			if object[name] == nil {
				return false
			}
		}
	}
	return true
}

func teamCommandRuntimeRequestScope(request dto.TeamCommandRuntimeRegistrationRequest) (int64, error) {
	invalid := teamCommandRuntimeError("invalid", "invalid command runtime registration")
	teamID, err := strconv.ParseInt(request.Scope.TeamID, 10, 64)
	if err != nil || teamID < 1 || strconv.FormatInt(teamID, 10) != request.Scope.TeamID || request.Schema != dto.TeamCommandRuntimeRegisterSchema {
		return 0, invalid
	}
	for _, value := range []string{request.IdempotencyKey, request.DeviceID, request.Scope.ClientInstanceID, request.Scope.WorkspaceID, request.Scope.WorkspaceEpoch, request.Scope.ProjectKey, request.Scope.SessionID, request.Scope.BranchID} {
		if !validTeamIdentifier(value) {
			return 0, invalid
		}
	}
	if request.ObservedAtMS <= 0 || request.ProofExpiresAtMS <= request.ObservedAtMS || request.ProofExpiresAtMS > 9007199254740991 || request.ProofExpiresAtMS-request.ObservedAtMS > teamCommandRuntimeMaximumMS {
		return 0, invalid
	}
	return teamID, nil
}

func teamCommandRuntimePrincipal(device dto.TeamVisualGatewayDeviceBinding) dto.TeamCommandRuntimePrincipal {
	return dto.TeamCommandRuntimePrincipal{Profile: device.Profile, DeviceID: device.DeviceID, AuthVersion: device.AuthVersion, OwnershipRevision: device.OwnershipRevision, CredentialVersion: device.CredentialVersion, PublicKeySHA256: device.PublicKeySHA256, TerminalGatewayID: device.TerminalGatewayID, TunnelGeneration: device.TunnelGeneration, DesktopBindID: device.DesktopBindID, ConnectionEpoch: device.ConnectionEpoch}
}

func teamCommandRuntimeSourceValid(source dto.TeamCommandGatewaySource, owner TeamOwner, now time.Time) bool {
	return owner.UserID > 0 && owner.AnswerUserID != "" && source.Gateway.Version == dto.TeamCommandGatewayVersion && source.Gateway.UserID == owner.UserID && source.Gateway.AnswerUserID == owner.AnswerUserID && source.Gateway.VerifiedAt > 0 && time.Unix(source.Gateway.VerifiedAt, 0).Sub(now).Abs() <= 60*time.Second && source.Device.Profile == dto.TeamVisualGatewayDeviceProfile && teamVisualGatewayDeviceFresh(source.Device, source.Gateway.VerifiedAt, now)
}

// TeamCommandRuntimeHostProofDigest defines the independent Host signing
// payload. Sign domain + newline + this lowercase SHA256 with Ed25519.
// Only the signature is excluded. Device identity and public key are signed;
// the full principal is supplied exclusively by the fresh gateway observation.
func TeamCommandRuntimeHostProofDigest(request dto.TeamCommandRuntimeRegistrationRequest) (string, error) {
	payload := struct {
		Schema           string                      `json:"schema"`
		IdempotencyKey   string                      `json:"idempotency_key"`
		Scope            dto.TeamCommandRuntimeScope `json:"scope"`
		Runtime          dto.TeamCommandTestRuntime  `json:"runtime"`
		DeviceID         string                      `json:"device_id"`
		ObservedAtMS     int64                       `json:"observed_at_ms"`
		ProofExpiresAtMS int64                       `json:"proof_expires_at_ms"`
		DevicePublicKey  string                      `json:"device_public_key"`
	}{request.Schema, request.IdempotencyKey, request.Scope, request.Runtime, request.DeviceID, request.ObservedAtMS, request.ProofExpiresAtMS, request.DevicePublicKey}
	raw, err := common.Marshal(payload)
	if err != nil {
		return "", err
	}
	return TeamJSONDigest(raw)
}

func (s TeamCommandRuntimeRegistry) Register(ctx context.Context, owner TeamOwner, source dto.TeamCommandGatewaySource, request dto.TeamCommandRuntimeRegistrationRequest) (*dto.TeamCommandRuntimeRegistration, error) {
	if s.DB == nil {
		return nil, teamCommandRuntimeStorage()
	}
	now := s.now()
	if !teamCommandRuntimeSourceValid(source, owner, now) || request.DeviceID != source.Device.DeviceID {
		return nil, teamCommandRuntimeError("proof_required", "current command gateway principal is required")
	}
	teamID, err := teamCommandRuntimeRequestScope(request)
	if err != nil {
		return nil, err
	}
	proofDigest, err := TeamCommandRuntimeHostProofDigest(request)
	if err != nil {
		return nil, teamCommandRuntimeError("invalid", "invalid Host proof payload")
	}
	key, err := base64.StdEncoding.DecodeString(request.DevicePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || base64.StdEncoding.EncodeToString(key) != request.DevicePublicKey || TeamBytesDigest(key) != source.Device.PublicKeySHA256 {
		return nil, teamCommandRuntimeError("proof_required", "Host proof does not match the current device")
	}
	signature, err := base64.StdEncoding.DecodeString(request.DeviceSignature)
	if err != nil || len(signature) != ed25519.SignatureSize || base64.StdEncoding.EncodeToString(signature) != request.DeviceSignature || !ed25519.Verify(key, []byte(dto.TeamCommandRuntimeHostProofDomain+"\n"+proofDigest), signature) {
		return nil, teamCommandRuntimeError("proof_required", "invalid command runtime Host signature")
	}
	raw, err := common.Marshal(request)
	if err != nil || len(raw) > 32*1024 {
		return nil, teamCommandRuntimeError("invalid", "invalid command runtime registration")
	}
	requestDigest, err := TeamJSONDigest(raw)
	if err != nil {
		return nil, teamCommandRuntimeError("invalid", "invalid command runtime registration")
	}
	ownerKey := teamScopeKey(owner.UserID, owner.AnswerUserID)
	var team model.Team
	if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ?", teamID, owner.UserID).First(&team).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamCommandRuntimeError("scope_unavailable", "team scope is not available to this owner")
		}
		return nil, teamCommandRuntimeStorage()
	}
	var existing model.TeamCommandRuntimeRegistration
	err = s.DB.WithContext(ctx).Where("owner_key = ? AND idempotency_key = ?", ownerKey, request.IdempotencyKey).First(&existing).Error
	if err == nil {
		if !teamCommandRuntimeSourceValid(source, owner, s.now()) {
			return nil, teamCommandRuntimeError("proof_required", "command runtime observation expired during lookup")
		}
		if existing.RequestRawSHA256 != source.Gateway.BodySHA256 {
			return nil, teamCommandRuntimeError("idempotency_conflict", "registration replay must preserve the original request bytes")
		}
		return teamCommandRuntimeReplay(existing, requestDigest, source, s.now())
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, teamCommandRuntimeStorage()
	}
	if time.UnixMilli(request.ObservedAtMS).Sub(now).Abs() > 60*time.Second || request.ProofExpiresAtMS <= now.UnixMilli() {
		return nil, teamCommandRuntimeError("proof_required", "command runtime Host proof has expired")
	}
	candidate, fileDigest, err := loadTeamCommandRuntimeCandidate(request.Runtime, now)
	if err != nil {
		return nil, err
	}
	now = s.now()
	if !teamCommandRuntimeSourceValid(source, owner, now) || time.UnixMilli(request.ObservedAtMS).Sub(now).Abs() > 60*time.Second || request.ProofExpiresAtMS <= now.UnixMilli() {
		return nil, teamCommandRuntimeError("proof_required", "command runtime observation expired before registration")
	}
	// Device.ValidUntilMS is only an observation deadline, not a runtime lease.
	validUntil := min(now.UnixMilli()+teamCommandRuntimeMaximumMS, request.ProofExpiresAtMS, source.Device.AuthorizationExpiresAtMS, candidate.ValidUntilMS)
	if validUntil <= now.UnixMilli() {
		return nil, teamCommandRuntimeError("registration_unavailable", "command runtime registration has no remaining validity")
	}
	runtimeJSON, err := common.Marshal(request.Runtime)
	if err != nil {
		return nil, err
	}
	principalJSON, err := common.Marshal(teamCommandRuntimePrincipal(source.Device))
	if err != nil {
		return nil, err
	}
	gatewayJSON, err := common.Marshal(source)
	if err != nil {
		return nil, err
	}
	row := model.TeamCommandRuntimeRegistration{ID: common.GetUUID(), OwnerKey: ownerKey, IdempotencyKey: request.IdempotencyKey, UserID: owner.UserID, AnswerUserID: owner.AnswerUserID, TeamID: teamID, ClientInstanceID: request.Scope.ClientInstanceID, WorkspaceID: request.Scope.WorkspaceID, WorkspaceEpoch: request.Scope.WorkspaceEpoch, ProjectKey: request.Scope.ProjectKey, SessionID: request.Scope.SessionID, BranchID: request.Scope.BranchID, RequestDigest: requestDigest, RequestRawSHA256: source.Gateway.BodySHA256, HostProofDigest: proofDigest, CandidateFileSHA256: fileDigest, RequestJSON: model.TeamDocument(raw), RuntimeJSON: model.TeamDocument(runtimeJSON), PrincipalJSON: model.TeamDocument(principalJSON), GatewaySourceJSON: model.TeamDocument(gatewayJSON), CreatedAtMS: now.UnixMilli(), ValidUntilMS: validUntil}
	// The SQL owner/idempotency unique index arbitrates concurrent registrations.
	if err = s.DB.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return nil, teamCommandRuntimeStorage()
	}
	existing = model.TeamCommandRuntimeRegistration{}
	if err = s.DB.WithContext(ctx).Where("owner_key = ? AND idempotency_key = ?", ownerKey, request.IdempotencyKey).First(&existing).Error; err != nil {
		return nil, teamCommandRuntimeStorage()
	}
	if existing.RequestRawSHA256 != source.Gateway.BodySHA256 {
		return nil, teamCommandRuntimeError("idempotency_conflict", "registration replay must preserve the original request bytes")
	}
	return teamCommandRuntimeReplay(existing, requestDigest, source, s.now())
}

func teamCommandRuntimeReplay(row model.TeamCommandRuntimeRegistration, requestDigest string, source dto.TeamCommandGatewaySource, now time.Time) (*dto.TeamCommandRuntimeRegistration, error) {
	var principal dto.TeamCommandRuntimePrincipal
	if common.DecodeJsonStrict([]byte(row.PrincipalJSON), &principal) != nil {
		return nil, teamCommandRuntimeStorage()
	}
	if principal != teamCommandRuntimePrincipal(source.Device) || !teamCommandRuntimeSourceValid(source, TeamOwner{UserID: row.UserID, AnswerUserID: row.AnswerUserID}, now) {
		return nil, teamCommandRuntimeError("proof_required", "registration replay principal changed or expired")
	}

	if row.RequestDigest != requestDigest {
		return nil, teamCommandRuntimeError("idempotency_conflict", "registration key was already used with different contents")
	}
	var runtime dto.TeamCommandTestRuntime
	if common.DecodeJsonStrict([]byte(row.RuntimeJSON), &runtime) != nil {
		return nil, teamCommandRuntimeStorage()
	}
	return &dto.TeamCommandRuntimeRegistration{Schema: "team-command-runtime-registration/v1", RegistrationID: row.ID, Scope: dto.TeamCommandRuntimeScope{TeamID: strconv.FormatInt(row.TeamID, 10), ClientInstanceID: row.ClientInstanceID, WorkspaceID: row.WorkspaceID, WorkspaceEpoch: row.WorkspaceEpoch, ProjectKey: row.ProjectKey, SessionID: row.SessionID, BranchID: row.BranchID}, Runtime: runtime, RunnerProfile: dto.TeamCommandTestProfile, CreatedAtMS: row.CreatedAtMS, ValidUntilMS: row.ValidUntilMS, CandidateFileSHA256: row.CandidateFileSHA256}, nil
}
