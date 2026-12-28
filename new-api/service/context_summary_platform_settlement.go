package service

import (
	"encoding/hex"
	"errors"

	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

// ContextSummaryPlatformFundingProof is an in-process receipt reference
// produced only after an Advanced invocation has published its durable result.
// Settlement rereads every bound row; the pointer is not a client assertion.
type ContextSummaryPlatformFundingProof struct {
	Store           *model.ContextSummaryStore `json:"-"`
	Scope           model.ContextSummaryScope
	Branch          string
	JobID           string
	InvocationID    string
	SnapshotID      string
	LifecycleEpoch  int64
	SourceRevision  int64
	SourceDigest    string
	SummaryRevision int64
}

// SettlePlatformFundedSummary releases only the unissued outer user reservation
// after a successful, current Advanced publication linked to a verified signed
// platform CPA receipt. Provider usage/cost remains in the invocation ledger.
func SettlePlatformFundedSummary(c *gin.Context, info *relaycommon.RelayInfo, proof *ContextSummaryPlatformFundingProof) error {
	if c == nil || c.Request == nil || info == nil || proof == nil || proof.Store == nil || proof.Scope.OwnerUserID != info.UserId || proof.JobID == "" || proof.InvocationID == "" || proof.SnapshotID == "" || proof.Branch == "" || proof.SourceRevision < 1 || proof.SummaryRevision < 1 {
		return errors.New("context_summary_platform_settlement_invalid")
	}
	job, err := proof.Store.GetJob(c.Request.Context(), proof.Scope, proof.JobID)
	if err != nil {
		return err
	}
	invocation, err := proof.Store.Invocation(c.Request.Context(), proof.Scope, proof.InvocationID)
	if err != nil {
		return err
	}
	current, err := proof.Store.CurrentSummary(c.Request.Context(), proof.Scope, proof.Branch)
	if err != nil {
		return err
	}
	digest, decodeErr := hex.DecodeString(invocation.Producer.ReceiptDigest)
	if decodeErr != nil || len(digest) != 32 || job.Purpose != model.ContextSummaryAdvanced || job.BillingOwner != "platform" || job.State != "succeeded" ||
		job.ID != proof.JobID || job.SnapshotID != proof.SnapshotID || job.LifecycleEpoch != proof.LifecycleEpoch || job.SourceRevision != proof.SourceRevision || job.SourceDigest != proof.SourceDigest ||
		invocation.JobID != job.ID || invocation.ScopeKey != job.ScopeKey || invocation.Purpose != model.ContextSummaryAdvanced || invocation.BillingOwner != "platform" ||
		invocation.State != "succeeded" || invocation.Producer.Kind != "signed_summary_receipt" || invocation.Producer.ProviderID == "" ||
		invocation.Producer.ActualModel == "" || invocation.Producer.ActualModel != invocation.ActualModel || invocation.ActualModel != invocation.Model ||
		current.ID != proof.SnapshotID || current.BranchID != proof.Branch || current.LifecycleEpoch != proof.LifecycleEpoch || current.Revision != proof.SourceRevision || current.SourceDigest != proof.SourceDigest ||
		current.SummarySourceRevision != proof.SourceRevision || current.SummaryRevision != proof.SummaryRevision || current.SummaryRevision <= job.BaseSummaryRevision || current.PublishedInvocationID != invocation.ID {
		return errors.New("context_summary_platform_settlement_receipt_mismatch")
	}
	if _, pool := info.Billing.(*PoolStageBillingSettler); !pool {
		billing, ok := info.Billing.(interface{ canSettleUnissuedContextSummary() bool })
		if !ok || !billing.canSettleUnissuedContextSummary() {
			return errors.New("context_summary_platform_outer_billing_not_unissued")
		}
	}
	return settleLocalContextSummary(c, info, "platform_funded_advanced_summary")
}
