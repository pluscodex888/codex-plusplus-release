package service

import (
	"context"
	"errors"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

type teamCommandRuntimeDBContextKey struct{}

// WithTeamCommandRuntimeDB keeps authority reads on the caller's transaction.
// In particular, admission/begin must not acquire a second DB connection while
// already holding the run lock (a single-connection pool would deadlock).
func WithTeamCommandRuntimeDB(ctx context.Context, db *gorm.DB) context.Context {
	return context.WithValue(ctx, teamCommandRuntimeDBContextKey{}, db)
}

func (s TeamCommandRuntimeRegistry) Resolve(ctx context.Context, scope TeamCommandTestRuntimeScope) (*TeamCommandTestRuntimeRegistration, error) {
	db := s.DB
	if tx, ok := ctx.Value(teamCommandRuntimeDBContextKey{}).(*gorm.DB); ok {
		db = tx
	}
	if db == nil {
		return nil, teamCommandRuntimeStorage()
	}
	db = db.WithContext(ctx)
	if !teamDocumentRegistryControlID(scope.RegistrationID) {
		return nil, teamCommandRuntimeError("registration_unavailable", "an exact frozen registration ID is required")
	}
	var row model.TeamCommandRuntimeRegistration
	if err := db.Where("id = ? AND owner_key = ?", scope.RegistrationID, scope.OwnerKey).First(&row).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, teamCommandRuntimeError("registration_unavailable", "frozen command runtime registration was not found")
		}
		return nil, teamCommandRuntimeStorage()
	}
	now := s.now()
	owner := TeamOwner{UserID: row.UserID, AnswerUserID: row.AnswerUserID}
	source, ok := GetTeamCommandGatewaySource(ctx)
	if !ok || row.OwnerKey != teamScopeKey(owner.UserID, owner.AnswerUserID) || !teamCommandRuntimeSourceValid(source, owner, now) {
		return nil, teamCommandRuntimeError("proof_required", "current command gateway principal is required")
	}
	var principal dto.TeamCommandRuntimePrincipal
	var runtime dto.TeamCommandTestRuntime
	if common.DecodeJsonStrict([]byte(row.PrincipalJSON), &principal) != nil || common.DecodeJsonStrict([]byte(row.RuntimeJSON), &runtime) != nil {
		return nil, teamCommandRuntimeStorage()
	}
	if principal != teamCommandRuntimePrincipal(source.Device) {
		return nil, teamCommandRuntimeError("proof_required", "command runtime principal or connection epoch changed")
	}
	if row.ValidUntilMS <= now.UnixMilli() || row.ValidUntilMS > 9007199254740991 || row.ValidUntilMS > source.Device.AuthorizationExpiresAtMS {
		return nil, teamCommandRuntimeError("registration_unavailable", "frozen command runtime registration is expired or no longer authorized")
	}
	// A catalogue edit to an unrelated candidate does not revoke this tuple.
	// The original whole-file SHA remains in the immutable registration audit.
	candidate, _, err := loadTeamCommandRuntimeCandidate(runtime, now)
	if err != nil {
		return nil, err
	}
	if candidate.ValidUntilMS < row.ValidUntilMS {
		return nil, teamCommandRuntimeError("candidate_unavailable", "candidate authorization no longer covers the frozen registration")
	}
	var run model.TeamRun
	if err = db.Where("id = ? AND owner_key = ?", scope.RunID, scope.OwnerKey).First(&run).Error; err != nil {
		return nil, teamCommandRuntimeScopeReadError(err, "run")
	}
	var task model.TeamTask
	if err = db.Where("id = ? AND run_id = ?", scope.TaskID, run.ID).First(&task).Error; err != nil {
		return nil, teamCommandRuntimeScopeReadError(err, "task")
	}
	expected := teamCommandTestScope(run, task)
	expected.RegistrationID = row.ID
	if expected != scope || run.Version != task.PlanVersion || run.WorkerEpoch != task.WorkerEpoch || run.UserID != row.UserID || run.AnswerUserID != row.AnswerUserID || run.TeamID != row.TeamID || run.ClientInstanceID != row.ClientInstanceID || run.WorkspaceID != row.WorkspaceID || run.WorkspaceEpoch != row.WorkspaceEpoch || run.SessionID != row.SessionID {
		return nil, teamCommandRuntimeError("scope_mismatch", "frozen registration does not match the current run and task")
	}
	var binding model.TeamWorkspaceBinding
	if err = db.Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; err != nil {
		return nil, teamCommandRuntimeScopeReadError(err, "workspace binding")
	}
	var project model.TeamProject
	if err = db.Where("id = ? AND owner_key = ?", run.ProjectID, run.OwnerKey).First(&project).Error; err != nil {
		return nil, teamCommandRuntimeScopeReadError(err, "project metadata")
	}
	if binding.UserID != row.UserID || binding.AnswerUserID != row.AnswerUserID || binding.TeamID != row.TeamID || binding.ProjectID != run.ProjectID || binding.ClientInstanceID != row.ClientInstanceID || binding.WorkspaceID != row.WorkspaceID || binding.WorkspaceEpoch != row.WorkspaceEpoch || binding.SessionID != row.SessionID || binding.BranchID != row.BranchID || binding.ID != teamScopeKey(row.OwnerKey, row.TeamID, row.ClientInstanceID, row.WorkspaceID, run.ProjectID, row.SessionID, row.BranchID) || project.UserID != row.UserID || project.AnswerUserID != row.AnswerUserID || project.TeamID != row.TeamID || project.ProjectKey != row.ProjectKey || project.SourceKey != teamScopeKey(row.OwnerKey, row.TeamID, row.ClientInstanceID, row.WorkspaceID, row.ProjectKey) {
		return nil, teamCommandRuntimeError("scope_mismatch", "registration workspace and adopted project binding differ")
	}
	if scope.TeamID != strconv.FormatInt(row.TeamID, 10) {
		return nil, teamCommandRuntimeError("scope_mismatch", "registration team differs")
	}
	// SQL/file reads can wait. Never authorize with an observation that expired
	// during resolution, and never slide the original registration deadline.
	now = s.now()
	if row.ValidUntilMS <= now.UnixMilli() || !teamCommandRuntimeSourceValid(source, owner, now) {
		return nil, teamCommandRuntimeError("proof_required", "command runtime observation expired during resolution")
	}
	return &TeamCommandTestRuntimeRegistration{Scope: scope, Runtime: runtime, ValidUntilMS: row.ValidUntilMS}, nil
}

func teamCommandRuntimeScopeReadError(err error, kind string) error {
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return teamCommandRuntimeError("scope_unavailable", kind+" is not yet available for command runtime consumption")
	}
	return teamCommandRuntimeStorage()
}
