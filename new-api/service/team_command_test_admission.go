package service

import (
	"context"
	"crypto/subtle"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Admission reserves one immutable command-test claim in the original tool
// ledger. It does not launch a process, attest client execution, or renew an
// earlier claim. The client must still consume its durable single-launch bit.
func (s TeamRunService) admitTeamCommandTestOperation(ctx context.Context, owner TeamOwner, grantID, token, clientID, key string, request []byte) (*model.TeamToolOperation, error) {
	if s.commandTestRuntime == nil {
		return nil, teamCommandTestUnavailable()
	}
	if !teamSHA256Digest(key) {
		return nil, teamCommandTestInvalid()
	}
	args, err := ParseTeamCommandTestArgs(request)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(request)
	if err != nil {
		return nil, err
	}
	var identity model.TeamGrant
	if err = s.DB.WithContext(ctx).Where("id = ?", grantID).First(&identity).Error; err != nil {
		return nil, err
	}
	hash := TeamBytesDigest([]byte(token))
	denied := teamProtocolError("team_grant_denied", 409, "execution grant identity is invalid")
	if subtle.ConstantTimeCompare([]byte(hash), []byte(identity.TokenHash)) != 1 {
		return nil, denied
	}
	var op model.TeamToolOperation
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if tx.Dialector.Name() == "sqlite" {
			if e := tx.Model(&model.TeamRun{}).Where("id = ? AND owner_key = ?", identity.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).UpdateColumn("event_sequence", gorm.Expr("event_sequence")).Error; e != nil {
				return e
			}
		}
		run, _, e := lockTeamWorkstreamRunScope(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), identity.RunID)
		if e != nil {
			return e
		}
		if run.ClientInstanceID != clientID {
			return denied
		}
		var grant model.TeamGrant
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", grantID, run.ID).First(&grant).Error; e != nil {
			return e
		}
		if subtle.ConstantTimeCompare([]byte(hash), []byte(grant.TokenHash)) != 1 {
			return denied
		}
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND operation_key = ?", run.ID, key).First(&op).Error
		if e == nil {
			if op.GrantID != grantID || op.TaskID != grant.TaskID || op.ToolName != TeamCommandTestTool || op.RequestDigest != digest {
				return teamCommandTestInvalid()
			}
			// Historical replay returns the original state and absolute deadline.
			// Revocation/expiry never turn it into a fresh execution reservation.
			_, e = readTeamCommandTestOperation(tx, op)
			return e
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		activeGrant, current, task, e := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if e != nil {
			return e
		}
		bundle, _, e := readTeamBundle(tx, *current, *task)
		if e != nil {
			return e
		}
		policy, e := selectTeamCommandTestPolicy(*bundle, *args)
		if e != nil {
			return e
		}
		_, envelope, e := readTeamCommandTestContext(tx, *current, bundle.InputSnapshotID)
		if e != nil {
			return e
		}
		registration, e := s.registeredTeamCommandTestRuntime(WithTeamCommandRuntimeDB(ctx, tx), *current, *task, *envelope)
		if e != nil {
			return e
		}
		expected, e := buildTeamCommandTestPolicy(tx, *current, *task, *bundle, *registration)
		if e != nil {
			return e
		}
		expectedRaw, e := common.Marshal(expected)
		if e != nil {
			return e
		}
		if TeamBytesDigest(expectedRaw) != args.PolicyDigest {
			return teamCommandTestInvalid()
		}
		// Compare semantic source/spec identity, not just the policy digest. A
		// renewed runtime registration, lease or new call ID must not revive a
		// consumed/unknown launch. A new source or explicit new task is needed.
		var prior []model.TeamToolOperation
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND task_id = ? AND tool_name = ?", current.ID, task.ID, TeamCommandTestTool).Find(&prior).Error; e != nil {
			return e
		}
		for _, previous := range prior {
			if previous.VerificationBindingJSON == nil {
				return teamCommandTestInvalid()
			}
			binding, _, e := ParseTeamCommandTestBinding([]byte(*previous.VerificationBindingJSON))
			if e != nil || TeamBytesDigest([]byte(*previous.VerificationBindingJSON)) != previous.VerificationBindingDigest {
				return teamCommandTestInvalid()
			}
			if binding.Source.TaskID == policy.Source.TaskID && binding.Source.OperationID == policy.Source.OperationID && binding.Source.SHA256 == policy.Source.SHA256 && binding.Spec.SHA256 == policy.Spec.SHA256 {
				return teamProtocolError("team_command_test_reconcile_required", 409, "fixed source test already has an execution claim; reconcile its original observations")
			}
		}
		now := time.Now().UnixMilli()
		expires := now + policy.Budget.OperationMilliseconds
		for _, limit := range []int64{activeGrant.ExpiresAt * 1000, bundle.Deadline * 1000, registration.ValidUntilMS} {
			if limit < expires {
				expires = limit
			}
		}
		if expires <= now {
			return teamCommandTestUnavailable()
		}
		op = model.TeamToolOperation{ID: common.GetUUID(), RunID: current.ID, TaskID: task.ID, GrantID: grantID, OperationKey: key, ToolName: TeamCommandTestTool,
			RequestDigest: digest, State: "admitted", CreatedAt: now / 1000, UpdatedAt: now / 1000}
		binding := dto.TeamCommandTestBinding{Schema: "team-command-test-binding/v1", RunnerProfile: dto.TeamCommandTestProfile,
			OperationID: op.ID, OperationKey: op.OperationKey, GrantID: grantID, OwnerKey: current.OwnerKey, ProjectID: current.ProjectID, RunID: current.ID, TaskID: task.ID,
			ReviewerRoleKey: task.RoleKey, ClientInstanceID: current.ClientInstanceID, WorkspaceID: current.WorkspaceID, WorkspaceEpoch: current.WorkspaceEpoch,
			PlanVersion: activeGrant.RunVersion, WorkerEpoch: activeGrant.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, BundleDigest: bundle.Digest, PolicyDigest: args.PolicyDigest,
			AdmittedAtMS: now, ExpiresAtMS: expires, GrantExpiresAtMS: activeGrant.ExpiresAt * 1000, TaskDeadlineMS: bundle.Deadline * 1000,
			Source: policy.Source, Spec: policy.Spec, Runtime: policy.Runtime, Budget: policy.Budget}
		raw, e := common.Marshal(binding)
		if e != nil {
			return e
		}
		if _, _, e = ParseTeamCommandTestBinding(raw); e != nil {
			return e
		}
		frozenRequest, frozenBinding := model.TeamDocument(request), model.TeamDocument(raw)
		op.RequestJSON, op.VerificationBindingJSON, op.VerificationBindingDigest = &frozenRequest, &frozenBinding, TeamBytesDigest(raw)
		if e = tx.Create(&op).Error; e != nil {
			return e
		}
		// Use the same complete historical authority validation as the result
		// reader before committing. Failure rolls back the sole claim.
		_, e = readTeamCommandTestOperation(tx, op)
		return e
	})
	if err != nil {
		return nil, err
	}
	return &op, nil
}

type TeamCommandTestAdmission struct {
	Schema        string `json:"schema"`
	BindingJSON   string `json:"binding_json"`
	BindingSHA256 string `json:"binding_sha256"`
}

func TeamCommandTestAdmissionFor(op model.TeamToolOperation) *TeamCommandTestAdmission {
	if op.ToolName != TeamCommandTestTool || op.VerificationBindingJSON == nil || TeamBytesDigest([]byte(*op.VerificationBindingJSON)) != op.VerificationBindingDigest {
		return nil
	}
	if _, _, err := ParseTeamCommandTestBinding([]byte(*op.VerificationBindingJSON)); err != nil {
		return nil
	}
	return &TeamCommandTestAdmission{Schema: "team-command-test-admission/v1", BindingJSON: string(*op.VerificationBindingJSON), BindingSHA256: op.VerificationBindingDigest}
}
