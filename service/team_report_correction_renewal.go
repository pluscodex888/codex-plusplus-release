package service

import (
	"crypto/subtle"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func teamReportCorrectionSteps(tx *gorm.DB, correctionID string) *gorm.DB {
	grants := tx.Model(&model.TeamGrant{}).Select("id").Where("report_correction_id = ?", correctionID)
	return tx.Model(&model.TeamModelStep{}).Where("grant_id IN (?)", grants)
}

func teamReportCorrectionConsumedTx(tx *gorm.DB, correctionID string) (bool, error) {
	for _, query := range []*gorm.DB{teamReportCorrectionSteps(tx, correctionID), tx.Model(&model.TeamReportCorrectionConsumption{}).Where("id = ?", correctionID)} {
		exists, err := teamBudgetCurrentExists(query)
		if err != nil || exists {
			return exists, err
		}
	}
	return false, nil
}

// Resolve an immutable admission into a request-local lease view. Never persist
// these substituted fields over the original correction record.
func resolveTeamReportCorrectionLeaseTx(tx *gorm.DB, row *model.TeamReportCorrection, grantID string, current bool) error {
	if row.GrantID != grantID {
		var lease model.TeamReportCorrectionRenewal
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("correction_id = ? AND grant_id = ?", row.ID, grantID).First(&lease).Error; err != nil {
			return reportCorrectionDenied()
		}
		row.GrantID, row.QuoteID, row.Deadline = lease.GrantID, lease.QuoteID, lease.Deadline
	}
	if current {
		successors, err := teamBudgetCurrentExists(tx.Model(&model.TeamReportCorrectionRenewal{}).Where("previous_grant_id = ?", grantID))
		if err != nil {
			return err
		}
		if successors {
			return reportCorrectionDenied()
		}
	}
	return nil
}

func consumeTeamReportCorrectionTx(tx *gorm.DB, a *TeamRoleRelayAuthorization, stepID string, now int64) error {
	if a.ReportSuccessor != nil {
		return consumeReportSuccessorTx(tx, a, stepID)
	}
	if a.ReportCorrection == nil {
		return nil
	}
	claim := model.TeamReportCorrectionConsumption{ID: a.ReportCorrection.ID, ModelStepID: stepID, CreatedAt: now}
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&claim)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return reportCorrectionDenied()
	}
	// MySQL CLIENT_FOUND_ROWS can report one affected row for a no-op duplicate.
	// The stored unique claim must belong to this exact transaction's new step.
	var stored model.TeamReportCorrectionConsumption
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", claim.ID).First(&stored).Error; err != nil {
		return err
	}
	if stored.ModelStepID != stepID {
		return reportCorrectionDenied()
	}
	return nil
}

// The caller holds the same run lock as model reservation. A renewal is only
// an explicit new lease for the very same logical correction; it cannot erase
// a reservation, unknown send, completed correction or prior failure.
func resumeTeamReportCorrectionTx(tx *gorm.DB, run model.TeamRun, task model.TeamTask, bundle TeamRoleBundle, original model.TeamReportCorrection, clientID, token string, request dto.TeamReportCorrectionRequest, quote model.TeamRoleQuote, deviceDeadline int64) (*dto.TeamExecutionGrant, error) {
	var rootGrant model.TeamGrant
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND report_correction_id = ? AND state = ?", original.GrantID, original.ID, "active").First(&rootGrant).Error; err != nil {
		return nil, reportCorrectionDenied()
	}
	// Reconstruct the original immutable intent with its stored token hash.
	// Fresh credentials and lease observation do not change report identity.
	identity, err := reportCorrectionIdentity(run.ID, task.ID, clientID, rootGrant.TokenHash, request)
	if err != nil {
		return nil, err
	}
	if original.OwnerKey != run.OwnerKey || original.RequestDigest != TeamBytesDigest(identity) {
		return nil, reportCorrectionDenied()
	}
	var previous model.TeamGrant
	if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND run_id = ? AND task_id = ? AND report_correction_id = ?", request.ResumeGrantID, run.ID, task.ID, original.ID).First(&previous).Error; err != nil {
		return nil, reportCorrectionDenied()
	}
	if previous.State != "active" || previous.RunVersion != run.Version || previous.WorkerEpoch != run.WorkerEpoch || subtle.ConstantTimeCompare([]byte(previous.TokenHash), []byte(TeamBytesDigest([]byte(request.ResumeGrantToken)))) != 1 {
		return nil, reportCorrectionDenied()
	}
	lease := original
	if err = resolveTeamReportCorrectionLeaseTx(tx, &lease, previous.ID, false); err != nil {
		return nil, err
	}
	now := time.Now().Unix()
	if previous.ExpiresAt > now || lease.Deadline > now || previous.ExpiresAt > lease.Deadline {
		return nil, reportCorrectionDenied()
	}
	intent, err := common.Marshal([]string{original.RequestDigest, previous.ID, TeamBytesDigest([]byte(token))})
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(intent)
	var successor model.TeamReportCorrectionRenewal
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("previous_grant_id = ?", previous.ID).First(&successor).Error
	if err == nil {
		if successor.CorrectionID != original.ID || successor.RequestDigest != digest {
			return nil, reportCorrectionDenied()
		}
		var grant model.TeamGrant
		if err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND report_correction_id = ? AND state = ?", successor.GrantID, original.ID, "active").First(&grant).Error; err != nil || grant.TokenHash != TeamBytesDigest([]byte(token)) {
			return nil, reportCorrectionDenied()
		}
		lease.GrantID, lease.QuoteID, lease.Deadline = successor.GrantID, successor.QuoteID, successor.Deadline
		response := reportCorrectionGrant(run, task, bundle, grant, lease, token)
		consumed, e := teamReportCorrectionConsumedTx(tx, original.ID)
		if e != nil {
			return nil, e
		}
		if consumed {
			response.ReportCorrection.State = "consumed"
		} else if lease.Deadline <= now {
			response.ReportCorrection.State = "expired"
		}
		return response, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	checks := []*gorm.DB{
		teamReportCorrectionSteps(tx, original.ID),
		tx.Model(&model.TeamReportCorrectionConsumption{}).Where("id = ?", original.ID),
		tx.Model(&model.TeamRoleSubmission{}).Where("run_id = ? AND task_id = ?", run.ID, task.ID),
		tx.Model(&model.TeamModelStep{}).Where("run_id = ? AND task_id = ? AND state IN ?", run.ID, task.ID, []string{"prepared", "reserved", "sent", "unknown"}),
		tx.Model(&model.TeamToolOperation{}).Where("run_id = ? AND task_id = ? AND state IN ?", run.ID, task.ID, []string{"admitted", "unknown"}),
		tx.Model(&model.TeamGrant{}).Where("report_correction_id = ? AND token_hash = ?", original.ID, TeamBytesDigest([]byte(token))),
	}
	for _, query := range checks {
		exists, e := teamBudgetCurrentExists(query)
		if e != nil {
			return nil, e
		}
		if exists {
			return nil, reportCorrectionDenied()
		}
	}
	if quote.ID == "" || quote.RunID != run.ID || quote.TaskID != task.ID || quote.OwnerKey != run.OwnerKey || quote.Model != task.Model || quote.ReasoningEffort != task.ReasoningEffort || quote.InputSnapshotID != run.InputSnapshotID || quote.ExpiresAt <= now || quote.EstimatedQuota < 0 || quote.PriceDigest == "" {
		return nil, reportCorrectionDenied()
	}
	if task.StartedModelSteps >= task.MaxModelSteps {
		return nil, teamProtocolError("team_budget_exhausted", 409, "team execution budget is exhausted")
	}
	if err = validateTeamWorkstreamBudget(tx, run, quote.EstimatedQuota); err != nil {
		return nil, err
	}
	if err = ValidateExpertTaskClaimLocked(tx, run, task); err != nil {
		return nil, err
	}
	if rootGrant.State != "active" || rootGrant.VisualBindingDigest != "" || len(bundle.VisualDesignRefs) != 0 {
		return nil, reportCorrectionDenied()
	}
	deadline := min(now+120, quote.ExpiresAt, deviceDeadline)
	if deadline <= now {
		return nil, reportCorrectionDenied()
	}
	successor = model.TeamReportCorrectionRenewal{ID: common.GetUUID(), CorrectionID: original.ID, PreviousGrantID: previous.ID, GrantID: common.GetUUID(), RequestDigest: digest, QuoteID: quote.ID, Deadline: deadline, CreatedAt: now}
	grant := model.TeamGrant{ID: successor.GrantID, RunID: run.ID, TaskID: task.ID, ReportCorrectionID: original.ID, TokenHash: TeamBytesDigest([]byte(token)), RunVersion: run.Version, WorkerEpoch: run.WorkerEpoch, State: "active", ExpiresAt: deadline, CreatedAt: now}
	for _, row := range []any{&quote, &successor, &grant} {
		if err = tx.Create(row).Error; err != nil {
			return nil, err
		}
	}
	if err = appendTeamRunEvent(tx, &run, "task.report_correction_resumed", map[string]any{"recovery_id": original.ID, "task_id": task.ID, "previous_grant_id": previous.ID, "grant_id": grant.ID, "deadline": deadline, "tools_authorized": false}); err != nil {
		return nil, err
	}
	lease.GrantID, lease.QuoteID, lease.Deadline = grant.ID, quote.ID, deadline
	return reportCorrectionGrant(run, task, bundle, grant, lease, token), nil
}
