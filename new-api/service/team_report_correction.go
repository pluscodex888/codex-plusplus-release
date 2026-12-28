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

const teamReportCorrectionSchema = "team-report-correction/v1"

func reportCorrectionDenied() error {
	return teamProtocolError("team_report_correction_denied", 409, "report correction requires the original completed report and current authority")
}

// CorrectRoleReport admits one new model generation for a known rejected
// report. Old terminal bytes, tools, bundle, quote and accounting stay intact.
// quote must be produced by the ordinary controller pricing implementation.
func (s TeamRunService) CorrectRoleReport(ctx context.Context, owner TeamOwner, runID, taskID, clientID, token, bodyDigest string, request dto.TeamReportCorrectionRequest, quote model.TeamRoleQuote) (*dto.TeamExecutionGrant, error) {
	kind, kindErr := reportCorrectionKind(request)
	if kindErr != nil || !validTeamIdentifier(request.RecoveryKey) || !validTeamIdentifier(request.OriginalGrantID) || !validTeamIdentifier(request.OriginalModelStepID) || ValidateTeamDispatchGrantToken(token) != nil || len(request.OriginalGrantToken) < 16 || token == request.OriginalGrantToken || !teamSHA256Digest(request.ReportDigest) || !teamSHA256Digest(request.BundleDigest) {
		return nil, reportCorrectionDenied()
	}
	if (request.ResumeGrantID == "") != (request.ResumeGrantToken == "") || request.ResumeGrantID != "" && (!validTeamIdentifier(request.ResumeGrantID) || ValidateTeamDispatchGrantToken(request.ResumeGrantToken) != nil || token == request.ResumeGrantToken) {
		return nil, reportCorrectionDenied()
	}
	source, present := GetTeamCommandGatewaySource(ctx)
	current := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !present || owner.UserID <= 0 || owner.AnswerUserID == "" || source.Gateway.Version != dto.TeamCommandGatewayVersion || source.Gateway.FrameMethod != 82 || source.Gateway.UserID != owner.UserID || source.Gateway.AnswerUserID != owner.AnswerUserID || source.Gateway.BodySHA256 != bodyDigest || !teamVisualGatewayDeviceFresh(source.Device, source.Gateway.VerifiedAt, time.Now()) {
			return teamCommandGatewayRequired()
		}
		return nil
	}
	if err := current(); err != nil {
		return nil, err
	}
	prepared, err := s.ReadRoleBundle(ctx, owner, runID, taskID)
	if err != nil {
		return nil, err
	}
	digest, err := TeamJSONDigest(request.OriginalReport)
	if err != nil || digest != request.ReportDigest || prepared.Bundle.Digest != request.BundleDigest {
		return nil, reportCorrectionDenied()
	}
	// Reproduce the rejection against real completed provider output, not a
	// client-supplied error string or a manufactured report.
	var oldStep model.TeamModelStep
	if err = s.DB.WithContext(ctx).Where("id = ? AND run_id = ? AND task_id = ? AND grant_id = ?", request.OriginalModelStepID, runID, taskID, request.OriginalGrantID).First(&oldStep).Error; err != nil {
		return nil, err
	}
	var review *TeamReviewDecision
	if kind != "" {
		review, err = validateReviewCorrection(s.DB.WithContext(ctx), prepared.Run, prepared.Task, prepared.Bundle, oldStep, request)
		if err != nil {
			return nil, err
		}
	} else {
		result, err := DecodeTeamRoleResult(request.OriginalReport)
		if err != nil {
			return nil, err
		}
		if result.TaskID != taskID {
			return nil, reportCorrectionDenied()
		}
		if err = validateTeamRoleTerminal(s.DB.WithContext(ctx), prepared.Run, prepared.Task, prepared.Bundle, oldStep, request.OriginalReport); err != nil {
			return nil, err
		}
		facts, err := teamRoleFacts(s.DB.WithContext(ctx), prepared.Task, prepared.Bundle)
		if err != nil {
			return nil, err
		}
		var snapshot model.TeamExecutionSnapshot
		if err = s.DB.WithContext(ctx).Where("id = ? AND user_id = ? AND team_id = ?", prepared.Run.ConfigSnapshotID, owner.UserID, prepared.Run.TeamID).First(&snapshot).Error; err != nil {
			return nil, err
		}
		var config model.TeamExecutionConfig
		if snapshot.Digest != prepared.Run.ConfigSnapshotDigest || TeamBytesDigest([]byte(snapshot.ConfigJSON)) != snapshot.Digest || common.DecodeJsonStrict([]byte(snapshot.ConfigJSON), &config) != nil {
			return nil, model.ErrTeamSnapshotInvalid
		}
		_, validationErr := validateTeamRoleResultForTemplate(prepared.Bundle, result, facts, config.TemplateKey)
		var protocol *dto.TeamProtocolError
		if !errors.As(validationErr, &protocol) || protocol.HTTPStatus != 422 || protocol.Code != request.RejectionCode {
			return nil, reportCorrectionDenied()
		}
	}
	versions, err := teamEvidenceVersions(s.DB.WithContext(ctx), taskID)
	if err != nil {
		return nil, err
	}
	// Exclude credentials and observation times from the immutable intent.
	identity, err := reportCorrectionIdentity(runID, taskID, clientID, TeamBytesDigest([]byte(token)), request)
	if err != nil {
		return nil, err
	}
	requestDigest := TeamBytesDigest(identity)
	var response *dto.TeamExecutionGrant
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		run, e := lockTeamExecutionRun(tx, teamScopeKey(owner.UserID, owner.AnswerUserID), runID)
		if e != nil {
			return e
		}
		var task model.TeamTask
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ?", taskID, runID).First(&task).Error; e != nil {
			return e
		}
		if run.State != "running" || task.State != "running" || run.ClientInstanceID != clientID || run.Version != request.RunVersion || run.WorkerEpoch != request.WorkerEpoch || task.Version != request.TaskRevision || task.PlanVersion != run.Version || task.WorkerEpoch != run.WorkerEpoch || task.RoleKey == model.TeamRoleArt || task.Purpose == "goal_patrol" {
			return reportCorrectionDenied()
		}
		if e = prepared.ValidateLocked(tx, *run, task); e != nil {
			return e
		}
		if e = validateTeamEvidenceVersions(tx, taskID, versions); e != nil {
			return e
		}
		if e = validateTeamCompletedStep(tx, oldStep); e != nil {
			return e
		}
		if kind != "" {
			if _, e = validateReviewCorrection(tx, *run, task, prepared.Bundle, oldStep, request); e != nil {
				return e
			}
		}
		var binding model.TeamWorkspaceBinding
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", run.BindingID, run.OwnerKey).First(&binding).Error; e != nil {
			return e
		}
		if binding.ClientInstanceID != clientID || binding.SessionID != run.SessionID || binding.WorkspaceID != run.WorkspaceID || binding.WorkspaceEpoch != run.WorkspaceEpoch || binding.LatestReceiptID != run.InputSnapshotID {
			return reportCorrectionDenied()
		}
		var original model.TeamGrant
		if e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ?", request.OriginalGrantID, runID, taskID).First(&original).Error; e != nil {
			return e
		}
		if original.State != "active" || kind != teamAcceptedReviewReportKind && original.ReportCorrectionID != "" || original.FlowCheckID != "" || original.TransportRecoveryID != "" || original.WorkerEpoch != run.WorkerEpoch || original.RunVersion != run.Version || subtle.ConstantTimeCompare([]byte(original.TokenHash), []byte(TeamBytesDigest([]byte(request.OriginalGrantToken)))) != 1 {
			return reportCorrectionDenied()
		}
		if original.ReportCorrectionID != "" {
			priorLease, e := readReportCorrectionScopeTx(tx, original, *run, task, prepared.Bundle, false)
			if e != nil || priorLease == nil || priorLease.Kind != teamReviewCorrectionKind {
				return reportCorrectionDenied()
			}
		}
		if e = current(); e != nil {
			return e
		}
		var prior model.TeamReportCorrection
		e = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("task_id = ? AND kind = ?", taskID, kind).First(&prior).Error
		if e == nil {
			if request.ResumeGrantID != "" {
				response, e = resumeTeamReportCorrectionTx(tx, *run, task, prepared.Bundle, prior, clientID, token, request, quote, source.Device.AuthorizationExpiresAtMS/1000)
				return e
			}
			if prior.RequestDigest != requestDigest || prior.OwnerKey != run.OwnerKey {
				return reportCorrectionDenied()
			}
			var grant model.TeamGrant
			if e = tx.Where("id = ?", prior.GrantID).First(&grant).Error; e != nil {
				return e
			}
			if grant.State != "active" || grant.TokenHash != TeamBytesDigest([]byte(token)) {
				return reportCorrectionDenied()
			}
			response = reportCorrectionGrant(*run, task, prepared.Bundle, grant, prior, token)
			consumed, e := teamReportCorrectionConsumedTx(tx, prior.ID)
			if e != nil {
				return e
			}
			if consumed {
				response.ReportCorrection.State = "consumed"
			} else if prior.Deadline <= time.Now().Unix() {
				response.ReportCorrection.State = "expired"
			}
			return nil
		}
		if !errors.Is(e, gorm.ErrRecordNotFound) {
			return e
		}
		if request.ResumeGrantID != "" {
			return reportCorrectionDenied()
		}
		checks := []*gorm.DB{
			tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", runID, taskID),
			tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND state IN ?", runID, []string{"prepared", "reserved", "sent", "unknown"}),
			tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND state IN ?", runID, []string{"admitted", "unknown"}),
		}
		for _, query := range checks {
			exists, err := teamBudgetCurrentExists(query)
			if err != nil {
				return err
			}
			if exists {
				return reportCorrectionDenied()
			}
		}
		now := time.Now().Unix()
		if quote.ID == "" || quote.RunID != runID || quote.TaskID != taskID || quote.OwnerKey != run.OwnerKey || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != run.InputSnapshotID || quote.ExpiresAt <= now || quote.EstimatedQuota < 0 || quote.PriceDigest == "" {
			return reportCorrectionDenied()
		}
		if kind != teamAcceptedReviewReportKind && task.StartedModelSteps >= task.MaxModelSteps {
			return teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
		}
		if e = validateTeamWorkstreamBudget(tx, *run, quote.EstimatedQuota); e != nil {
			return e
		}
		if e = ValidateExpertTaskClaimLocked(tx, *run, task); e != nil {
			return e
		}
		// This first narrowly scoped recovery must not waive visual revocation.
		if original.VisualBindingDigest != "" || len(prepared.Bundle.VisualDesignRefs) != 0 {
			return reportCorrectionDenied()
		}
		deadline := min(now+120, quote.ExpiresAt, source.Device.AuthorizationExpiresAtMS/1000)
		if deadline <= now {
			return reportCorrectionDenied()
		}
		if kind == teamAcceptedReviewReportKind {
			if e = allocateAcceptedReviewReportBudget(tx, run, &task, request.AcceptedReviewID); e != nil {
				return e
			}
		}
		recovery := model.TeamReportCorrection{ID: common.GetUUID(), RunID: runID, TaskID: taskID, RecoveryKey: request.RecoveryKey, OwnerKey: run.OwnerKey, OriginalGrantID: original.ID, OriginalModelStepID: oldStep.ID, ReportDigest: digest, OriginalReport: model.TeamDocument(request.OriginalReport), RejectionCode: request.RejectionCode, BundleDigest: prepared.Bundle.Digest, RequestDigest: requestDigest, GrantID: common.GetUUID(), QuoteID: quote.ID, Deadline: deadline, CreatedAt: now}
		if review != nil {
			recovery.Kind, recovery.SourceDesignPolicy, recovery.SourceSubmissionID, recovery.SourceResultDigest, recovery.AcceptedReviewID = kind, request.SourceDesignPolicy, review.SubmissionID, review.ResultDigest, request.AcceptedReviewID
		}
		grant := model.TeamGrant{ID: recovery.GrantID, RunID: runID, TaskID: taskID, ReportCorrectionID: recovery.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: deadline, CreatedAt: now}
		if e = tx.Create(&quote).Error; e != nil {
			return e
		}
		if e = tx.Create(&recovery).Error; e != nil {
			return e
		}
		if e = tx.Create(&grant).Error; e != nil {
			return e
		}
		if e = appendTeamRunEvent(tx, run, "task.report_correction_authorized", map[string]any{"recovery_id": recovery.ID, "task_id": taskID, "original_model_step_id": oldStep.ID, "original_report_digest": digest, "rejection_code": request.RejectionCode, "grant_id": grant.ID, "deadline": deadline, "tools_authorized": false}); e != nil {
			return e
		}
		response = reportCorrectionGrant(*run, task, prepared.Bundle, grant, recovery, token)
		return nil
	})
	return response, err
}

func reportCorrectionGrant(run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, grant model.TeamGrant, recovery model.TeamReportCorrection, token string) *dto.TeamExecutionGrant {
	return &dto.TeamExecutionGrant{GrantID: grant.ID, Token: token, RunID: run.ID, TaskID: task.ID, RoleKey: task.RoleKey, Model: task.Model, ReasoningEffort: task.ReasoningEffort, WorkerEpoch: run.WorkerEpoch, RunVersion: run.Version, ClientInstanceID: run.ClientInstanceID, WorkspaceID: run.WorkspaceID, WorkspaceEpoch: run.WorkspaceEpoch, CapabilitiesDigest: run.CapabilitiesDigest, ExpiresAt: grant.ExpiresAt, BundleDigest: bundle.Digest, AllowedTools: []string{}, WritePaths: []string{}, ServerNow: time.Now().Unix(), ReportCorrection: reportCorrectionAuthority(recovery)}
}

func readReportCorrectionTx(tx *gorm.DB, grant model.TeamGrant, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle) (*model.TeamReportCorrection, error) {
	return readReportCorrectionScopeTx(tx, grant, run, task, bundle, true)
}

// A completed report can be submitted after its execution lease expires. It
// still needs the same immutable recovery and non-revoked original authority;
// only model execution uses requireCurrentTime.
func readReportCorrectionScopeTx(tx *gorm.DB, grant model.TeamGrant, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, requireCurrentTime bool) (*model.TeamReportCorrection, error) {
	successor, err := readReportSuccessorTx(tx, grant, run, task, requireCurrentTime)
	if err != nil {
		return nil, err
	}
	if grant.ReportCorrectionID == "" {
		return nil, nil
	}
	var row model.TeamReportCorrection
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND owner_key = ?", grant.ReportCorrectionID, run.ID, task.ID, run.OwnerKey).First(&row).Error; err != nil {
		return nil, reportCorrectionDenied()
	}
	if err := validateStoredReportCorrectionKind(row); err != nil {
		return nil, err
	}
	if successor != nil {
		if successor.BundleDigest != bundle.Digest || successor.ReportDigest != row.ReportDigest {
			return nil, reportSuccessorDenied()
		}
		row.GrantID, row.QuoteID, row.Deadline = successor.GrantID, successor.QuoteID, successor.Deadline
	} else if err := resolveTeamReportCorrectionLeaseTx(tx, &row, grant.ID, requireCurrentTime); err != nil {
		return nil, err
	}
	if row.BundleDigest != bundle.Digest || row.Deadline <= 0 || requireCurrentTime && row.Deadline <= time.Now().Unix() || grant.ExpiresAt > row.Deadline {
		return nil, reportCorrectionDenied()
	}
	var original model.TeamGrant
	if err := tx.Where("id = ? AND run_id = ? AND task_id = ? AND state = ? AND run_version = ? AND worker_epoch = ?", row.OriginalGrantID, run.ID, task.ID, "active", run.Version, run.WorkerEpoch).First(&original).Error; err != nil {
		return nil, reportCorrectionDenied()
	}
	return &row, nil
}

func (a *TeamRoleRelayAuthorization) executionDeadline() int64 {
	if a.TransportRecovery != nil {
		return a.TransportRecovery.Deadline
	}
	if a.ReportCorrection != nil {
		return a.ReportCorrection.Deadline
	}
	return a.Bundle.Deadline
}

func (a *TeamRoleRelayAuthorization) authorizeExecutionTime() error {
	if a.TransportRecovery != nil {
		if a.TransportRecovery.Deadline <= time.Now().Unix() || a.TransportRecovery.State != "active" {
			return roleTransportRecoveryDenied()
		}
		return nil
	}
	if a.ReportCorrection != nil {
		if a.ReportCorrection.Deadline <= time.Now().Unix() {
			return reportCorrectionDenied()
		}
		return nil
	}
	if err := authorizeTeamRoleLifetime(a.Bundle); err != nil {
		return err
	}
	if a.Bundle.Deadline <= time.Now().Unix() {
		return teamProtocolError("team_role_quote_expired", 409, "role execution quote or deadline has expired")
	}
	return nil
}

func validateReportCorrectionReservation(tx *gorm.DB, a *TeamRoleRelayAuthorization, grant model.TeamGrant, run model.TeamRun, task model.TeamTask) error {
	if grant.ReportCorrectionSuccessorID != "" {
		return validateReportSuccessorReservation(tx, a, grant, run, task)
	}
	if a.ReportCorrection == nil {
		return nil
	}
	row, err := readReportCorrectionTx(tx, grant, run, task, a.Bundle)
	if err != nil {
		return err
	}
	if row == nil || row.ID != a.ReportCorrection.ID {
		return reportCorrectionDenied()
	}
	exists, err := teamBudgetCurrentExists(teamReportCorrectionSteps(tx, row.ID))
	if err != nil {
		return err
	}
	if exists {
		return reportCorrectionDenied()
	}
	return nil
}
