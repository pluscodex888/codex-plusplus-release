package service

import (
	"context"
	"reflect"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// TeamVerifiedRoleFailure is an internal operator receipt. The caller MUST
// authenticate and correlate the actual complete upstream refusal, refunded
// ledger and closed-executor evidence before constructing it. It is not a
// client API, nor a transport-not-forwarded assertion.
type TeamVerifiedRoleFailure struct {
	Schema                string
	RunID                 string
	StepID                string
	ClaimID               string
	RequestDigest         string
	WireDigest            string
	SourceEventSequence   int64
	ExternalRequestID     string
	HTTPStatus            int
	RejectionCode         string
	ResponseSHA256        string
	BillingReceiptSHA256  string
	ClosedExecutionSHA256 string
	BillingState          string
	ActualQuota           int64
	UsagePending          bool
	Unbilled              *TeamRoleUnbilledEvidence `json:",omitempty"`
}

// Authenticated operator observation of the exact terminal upstream ledger.
// Absence of a request, an HTTP refusal alone, or a live request is not proof.
type TeamRoleUnbilledEvidence struct {
	ExternalRequestID    string
	OriginalDigest       string
	BoundWireDigest      string
	ProjectionSHA256     string
	RequestState         string
	CurrentStage         int
	StageCount           int
	AmountOperationCount int
	DebitCount           int
	SnapshotSHA256       string
}

func verifiedRoleFailureBilling(p TeamVerifiedRoleFailure) bool {
	if p.ActualQuota != 0 || p.UsagePending {
		return false
	}
	if p.Schema == "team-verified-role-failure/v1" {
		return p.BillingState == "refunded" && p.Unbilled == nil && teamSHA256Digest(p.BillingReceiptSHA256)
	}
	u := p.Unbilled
	return p.Schema == "team-verified-role-unbilled-failure/v1" && p.BillingState == "not_charged" && p.BillingReceiptSHA256 == "" && u != nil &&
		u.ExternalRequestID == p.ExternalRequestID && u.BoundWireDigest == p.WireDigest && teamSHA256Digest(u.OriginalDigest) && teamSHA256Digest(u.ProjectionSHA256) && u.RequestState == "canceled" && u.CurrentStage == -1 &&
		u.StageCount == 0 && u.AmountOperationCount == 0 && u.DebitCount == 0 && teamSHA256Digest(u.SnapshotSHA256)
}

type TeamRoleFailureReconciliation struct {
	StepID            string
	EvidenceDigest    string
	ReceiptSequence   int64
	ReleasedQuota     int64
	State             string
	AlreadyReconciled bool
}

// ReconcileVerifiedRoleFailure closes exactly one already-sent, refunded
// rejection. It never resumes a task or decrements its consumed request count.
func (s TeamRunService) ReconcileVerifiedRoleFailure(ctx context.Context, owner TeamOwner, p TeamVerifiedRoleFailure) (*TeamRoleFailureReconciliation, error) {
	invalid := teamProtocolError("team_role_failure_evidence_invalid", 409, "complete correlated rejection, final accounting and closed execution evidence required")
	if !verifiedRoleFailureBilling(p) || !validTeamIdentifier(p.RunID) || !validTeamIdentifier(p.StepID) || !validTeamIdentifier(p.ClaimID) ||
		!teamSHA256Digest(p.RequestDigest) || !teamSHA256Digest(p.WireDigest) || !teamSHA256Digest(p.ResponseSHA256) ||
		!teamSHA256Digest(p.ClosedExecutionSHA256) || p.SourceEventSequence <= 0 ||
		p.ExternalRequestID == "" || len(p.ExternalRequestID) > 128 || p.RejectionCode == "" || len(p.RejectionCode) > 128 ||
		p.HTTPStatus < 400 || p.HTTPStatus >= 500 {
		return nil, invalid
	}
	raw, err := common.Marshal(p)
	if err != nil {
		return nil, err
	}
	digest := TeamBytesDigest(raw)
	var result TeamRoleFailureReconciliation
	err = s.DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var run model.TeamRun
		if tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND owner_key = ?", p.RunID, teamScopeKey(owner.UserID, owner.AnswerUserID)).First(&run).Error != nil {
			return invalid
		}
		var step model.TeamModelStep
		var claim model.TeamRoleRelayAttempt
		if tx.Where("id = ? AND run_id = ?", p.StepID, p.RunID).First(&step).Error != nil ||
			tx.Where("id = ? AND run_id = ? AND claim_id = ?", p.StepID, p.RunID, p.ClaimID).First(&claim).Error != nil ||
			step.RequestDigest != p.RequestDigest || claim.WireDigest != p.WireDigest || step.FlowCheckID != "" {
			return invalid
		}
		var event model.TeamRunEvent
		found := tx.Where("run_id = ? AND sequence = ? AND kind = ?", p.RunID, p.SourceEventSequence+1, "role.failure_reconciled").First(&event).Error
		if found == nil {
			var receipt struct {
				Result TeamRoleFailureReconciliation
				Proof  TeamVerifiedRoleFailure
			}
			if common.Unmarshal([]byte(event.Payload), &receipt) != nil || receipt.Result.EvidenceDigest != digest || !reflect.DeepEqual(receipt.Proof, p) ||
				step.State != "failed" || step.ReservedQuota != 0 || step.ActualQuota != 0 {
				return invalid
			}
			result = receipt.Result
			result.AlreadyReconciled = true
			return nil
		}
		if found != gorm.ErrRecordNotFound {
			return found
		}
		if run.EventSequence != p.SourceEventSequence || run.State != "paused" || step.State != "unknown" ||
			step.BillingConfirmed == nil || !*step.BillingConfirmed || step.ActualQuota != 0 || step.ReservedQuota < 0 ||
			run.ReservedQuota < step.ReservedQuota || step.SentAt <= 0 || step.ResponseDigest != "" || len(step.ResponseJSON) != 0 || step.StoredResponseDigest != "" {
			return invalid
		}
		released := step.ReservedQuota
		step.State, step.ReservedQuota, step.UpdatedAt = "failed", 0, time.Now().Unix()
		run.ReservedQuota -= released
		if err := tx.Save(&step).Error; err != nil {
			return err
		}
		if err := tx.Model(&model.TeamRun{}).Where("id = ?", run.ID).Update("reserved_quota", run.ReservedQuota).Error; err != nil {
			return err
		}
		result = TeamRoleFailureReconciliation{StepID: step.ID, EvidenceDigest: digest, ReceiptSequence: p.SourceEventSequence + 1, ReleasedQuota: released, State: "failed"}
		return persistTeamRunEventTx(tx, &run, "role.failure_reconciled", struct {
			Result TeamRoleFailureReconciliation
			Proof  TeamVerifiedRoleFailure
		}{result, p})
	})
	if err != nil {
		return nil, err
	}
	return &result, nil
}
