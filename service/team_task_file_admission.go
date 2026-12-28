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

func makeTeamTaskFileBinding(run model.TeamRun, task model.TeamTask, grant model.TeamGrant, bundle TeamRoleBundle, op model.TeamToolOperation, policy teamTaskFilePolicy, policyDigest string) teamTaskFileBinding {
	return teamTaskFileBinding{Schema: "team-task-file-binding/v1", OperationID: op.ID, OperationKey: op.OperationKey, GrantID: grant.ID, ProjectID: run.ProjectID, RunID: run.ID, TaskID: task.ID, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, PlanVersion: grant.RunVersion, WorkerEpoch: grant.WorkerEpoch, InputSnapshotID: bundle.InputSnapshotID, BundleDigest: bundle.Digest, PolicyDigest: policyDigest, SpecSHA256: policy.Spec.SHA256, Target: policy.Target, Files: policy.Files, SourceCoverage: policy.SourceCoverage, ReviewerCoverage: policy.ReviewerCoverage}
}

func (s TeamRunService) admitTeamTaskFileOperation(ctx context.Context, owner TeamOwner, grantID, token, clientID, key string, request []byte) (*model.TeamToolOperation, error) {
	if !teamSHA256Digest(key) {
		return nil, teamTaskFileInvalid()
	}
	args, err := parseTeamTaskFileArgs(request)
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
		// A locking read must follow the run lock under MySQL REPEATABLE READ.
		// Returning the original claim does not grant permission to run it again.
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND operation_key = ?", run.ID, key).First(&op).Error
		if e == nil {
			if op.GrantID != grantID || op.TaskID != grant.TaskID || op.ToolName != teamTaskFileTool || op.RequestDigest != digest {
				return teamTaskFileInvalid()
			}
			_, _, _, _, e = readTeamTaskFileOperation(tx, op)
			return e
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		var pending []model.TeamToolOperation
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("run_id = ? AND task_id = ? AND tool_name = ? AND state IN ?", run.ID, grant.TaskID, teamTaskFileTool, []string{"admitted", "unknown"}).Find(&pending).Error; e != nil {
			return e
		}
		for _, prior := range pending {
			if prior.RequestJSON == nil {
				return teamTaskFileInvalid()
			}
			previous, e := parseTeamTaskFileArgs([]byte(*prior.RequestJSON))
			if e != nil {
				return e
			}
			if previous.PolicyDigest == args.PolicyDigest {
				return teamProtocolError("team_task_file_reconcile_required", 409, "previous fixed file verification must be reconciled")
			}
		}
		_, current, task, e := validateTeamGrantTx(tx, owner, grantID, token, clientID)
		if e != nil {
			return e
		}
		bundle, _, e := readTeamBundle(tx, *current, *task)
		if e != nil {
			return e
		}
		policy, _, e := selectTeamTaskFilePolicy(*bundle, request)
		if e != nil {
			return e
		}
		if e = validateTeamTaskFilePolicyAuthority(tx, *current, *task, *bundle, *policy); e != nil {
			return e
		}
		var receipt model.TeamContextReceipt
		var envelope dto.TeamContextEnvelope
		if tx.Where("id = ? AND owner_key = ?", bundle.InputSnapshotID, current.OwnerKey).First(&receipt).Error != nil || common.Unmarshal([]byte(receipt.EnvelopeJSON), &envelope) != nil || !hasTeamTaskFileCapability(envelope.ToolsCapabilities) {
			return teamTaskFileInvalid()
		}
		op = model.TeamToolOperation{ID: common.GetUUID(), RunID: run.ID, TaskID: task.ID, GrantID: grantID, OperationKey: key, ToolName: teamTaskFileTool, RequestDigest: digest, State: "admitted", CreatedAt: time.Now().Unix(), UpdatedAt: time.Now().Unix()}
		binding := makeTeamTaskFileBinding(*current, *task, grant, *bundle, op, *policy, args.PolicyDigest)
		raw, e := common.Marshal(binding)
		if e != nil {
			return e
		}
		frozenRequest, frozenBinding := model.TeamDocument(request), model.TeamDocument(raw)
		op.RequestJSON, op.VerificationBindingJSON, op.VerificationBindingDigest = &frozenRequest, &frozenBinding, TeamBytesDigest(raw)
		return tx.Create(&op).Error
	})
	if err != nil {
		return nil, err
	}
	return &op, nil
}

// This authenticates immutable historical authority and never consults a new
// lease to authorize execution. Only admission of a new key crosses that fence.
func readTeamTaskFileOperation(tx *gorm.DB, op model.TeamToolOperation) (*teamTaskFileBinding, *teamTaskFilePolicy, *teamTaskFileSpec, *TeamRoleBundle, error) {
	invalid := teamTaskFileInvalid()
	// The accepted plan is a DAG. Corrupt historical dependencies must fail,
	// not recursively re-enter a verification operation through source facts.
	path, _ := tx.Statement.Context.Value(teamTaskFileReadPath{}).(map[string]bool)
	if path[op.ID] {
		return nil, nil, nil, nil, invalid
	}
	next := make(map[string]bool, len(path)+1)
	for id, seen := range path {
		next[id] = seen
	}
	next[op.ID] = true
	tx = tx.WithContext(context.WithValue(tx.Statement.Context, teamTaskFileReadPath{}, next))
	if op.ToolName != teamTaskFileTool || op.RequestJSON == nil || op.VerificationBindingJSON == nil || !teamSHA256Digest(op.VerificationBindingDigest) || TeamBytesDigest([]byte(*op.VerificationBindingJSON)) != op.VerificationBindingDigest {
		return nil, nil, nil, nil, invalid
	}
	digest, err := TeamJSONDigest([]byte(*op.RequestJSON))
	if err != nil || digest != op.RequestDigest {
		return nil, nil, nil, nil, invalid
	}
	args, err := parseTeamTaskFileArgs([]byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	var binding teamTaskFileBinding
	if decodeTeamTaskFileJSON([]byte(*op.VerificationBindingJSON), &binding) != nil {
		return nil, nil, nil, nil, invalid
	}
	var run model.TeamRun
	var task model.TeamTask
	var grant model.TeamGrant
	var row model.TeamRoleBundleRecord
	if tx.Where("id = ?", op.RunID).First(&run).Error != nil || tx.Where("id = ? AND run_id = ?", op.TaskID, op.RunID).First(&task).Error != nil || tx.Where("id = ? AND run_id = ? AND task_id = ?", op.GrantID, op.RunID, op.TaskID).First(&grant).Error != nil || tx.Where("run_id = ? AND task_id = ?", op.RunID, op.TaskID).First(&row).Error != nil {
		return nil, nil, nil, nil, invalid
	}
	bundle, err := decodeTeamRoleBundle(row)
	if err != nil || row.RunVersion != grant.RunVersion || task.PlanVersion != grant.RunVersion || row.WorkerEpoch != grant.WorkerEpoch || task.WorkerEpoch != grant.WorkerEpoch {
		return nil, nil, nil, nil, invalid
	}
	policy, spec, err := selectTeamTaskFilePolicy(*bundle, []byte(*op.RequestJSON))
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if policy.PlanVersion != grant.RunVersion {
		return nil, nil, nil, nil, invalid
	}
	if err = validateTeamTaskFilePolicyAuthority(tx, run, task, *bundle, *policy); err != nil {
		return nil, nil, nil, nil, err
	}
	expected := makeTeamTaskFileBinding(run, task, grant, *bundle, op, *policy, args.PolicyDigest)
	a, _ := common.Marshal(expected)
	b, _ := common.Marshal(binding)
	if TeamBytesDigest(a) != TeamBytesDigest(b) {
		return nil, nil, nil, nil, invalid
	}
	return &binding, policy, spec, bundle, nil
}

type teamTaskFileReadPath struct{}

type TeamTaskFileAdmission struct {
	Schema        string `json:"schema"`
	BindingJSON   string `json:"binding_json"`
	BindingSHA256 string `json:"binding_sha256"`
}
type TeamTaskFileReceipt struct {
	Schema        string `json:"schema"`
	OperationID   string `json:"operation_id"`
	OperationKey  string `json:"operation_key"`
	BindingDigest string `json:"binding_digest"`
	ResultDigest  string `json:"result_digest"`
	State         string `json:"state"`
}

func TeamTaskFileAdmissionFor(op model.TeamToolOperation) *TeamTaskFileAdmission {
	if op.ToolName != teamTaskFileTool || op.VerificationBindingJSON == nil {
		return nil
	}
	return &TeamTaskFileAdmission{Schema: "team-task-file-admission/v1", BindingJSON: string(*op.VerificationBindingJSON), BindingSHA256: op.VerificationBindingDigest}
}
func (s TeamRunService) TaskFileToolReceipt(ctx context.Context, owner TeamOwner, operationID, clientID string) (*TeamTaskFileReceipt, error) {
	var op model.TeamToolOperation
	var run model.TeamRun
	if err := s.DB.WithContext(ctx).Where("id = ?", operationID).First(&op).Error; err != nil {
		return nil, err
	}
	if op.ToolName != teamTaskFileTool {
		return nil, nil
	}
	if s.DB.WithContext(ctx).Where("id = ? AND owner_key = ? AND client_instance_id = ?", op.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID), clientID).First(&run).Error != nil {
		return nil, teamTaskFileInvalid()
	}
	digest, err := TeamJSONDigest([]byte(op.ResultJSON))
	if err != nil || digest != op.ResultDigest {
		return nil, teamTaskFileInvalid()
	}
	if _, err = validateTeamTaskFileOperation(s.DB.WithContext(ctx), op, []byte(op.ResultJSON), op.State); err != nil {
		return nil, err
	}
	return &TeamTaskFileReceipt{Schema: "team-task-file-receipt/v1", OperationID: op.ID, OperationKey: op.OperationKey, BindingDigest: op.VerificationBindingDigest, ResultDigest: op.ResultDigest, State: op.State}, nil
}
