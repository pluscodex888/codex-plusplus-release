package service

import (
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
)

func (s TeamRunService) validateTeamCommandTestBegin(tx *gorm.DB, run model.TeamRun, task model.TeamTask, grant model.TeamGrant, op model.TeamToolOperation, request dto.TeamToolOperationBeginRequest) error {
	if s.commandTestRuntime == nil {
		return teamCommandTestUnavailable()
	}
	if grant.VisualBindingDigest != "" || op.VisualBindingDigest != "" || op.VerificationBindingDigest != request.BindingDigest {
		return teamCommandTestInvalid()
	}
	binding, err := readTeamCommandTestOperation(tx, op)
	if err != nil {
		return err
	}
	if binding.ExpiresAtMS <= time.Now().UnixMilli() {
		return teamCommandTestUnavailable()
	}
	bundle, _, err := readTeamBundle(tx, run, task)
	if err != nil {
		return err
	}
	_, envelope, err := readTeamCommandTestContext(tx, run, bundle.InputSnapshotID)
	if err != nil {
		return err
	}
	registration, err := s.registeredTeamCommandTestRuntime(WithTeamCommandRuntimeDB(tx.Statement.Context, tx), run, task, *envelope)
	if err != nil {
		return err
	}
	policy, err := buildTeamCommandTestPolicy(tx, run, task, *bundle, *registration)
	if err != nil {
		return err
	}
	raw, err := common.Marshal(policy)
	if err != nil {
		return err
	}
	if TeamBytesDigest(raw) != binding.PolicyDigest || registration.Runtime != binding.Runtime || binding.ExpiresAtMS > registration.ValidUntilMS {
		return teamCommandTestInvalid()
	}
	return nil
}

func validateTeamCommandTestStartIdentity(start model.TeamToolOperationStart, op model.TeamToolOperation, binding dto.TeamCommandTestBinding) error {
	if !teamDocumentRegistryControlID(start.ID) || start.OperationID != op.ID || start.OwnerKey != binding.OwnerKey || start.RunID != op.RunID || start.TaskID != op.TaskID || start.GrantID != op.GrantID ||
		start.ClientInstanceID != binding.ClientInstanceID || start.RequestDigest != op.RequestDigest || start.BindingDigest != op.VerificationBindingDigest ||
		start.StartedAtMs < binding.AdmittedAtMS || start.StartedAtMs >= binding.ExpiresAtMS {
		return teamCommandTestInvalid()
	}
	return nil
}

func validateTeamCommandTestResultStart(tx *gorm.DB, op model.TeamToolOperation, binding dto.TeamCommandTestBinding, facts dto.TeamCommandTestFacts, state string) error {
	var start model.TeamToolOperationStart
	err := tx.Where("operation_id = ?", op.ID).First(&start).Error
	// A no-launch cancellation/unknown observation is retainable. It cannot
	// contain a process/case, claim pass/fail, or grant a second start.
	if errors.Is(err, gorm.ErrRecordNotFound) && facts.Status == "unknown" && len(facts.Cases) == 0 && state != "completed" {
		return nil
	}
	if err != nil {
		return teamProtocolError("team_operation_not_started", 409, "fixed command test has no matching original start record")
	}
	if err = validateTeamCommandTestStartIdentity(start, op, binding); err != nil {
		return err
	}
	for _, fact := range facts.Cases {
		if fact.StartedAtMS < start.StartedAtMs {
			return teamCommandTestInvalid()
		}
	}
	return nil
}
