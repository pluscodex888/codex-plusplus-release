package service

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type ingressTestKeys struct {
	a   TeamPlannerIngressRejectionAuthority
	err error
}

func (k ingressTestKeys) ResolveIngressRejectionKey(_ context.Context, key string) (TeamPlannerIngressRejectionAuthority, error) {
	if key != "maintenance-fixture-only" {
		return TeamPlannerIngressRejectionAuthority{}, errors.New("unknown key")
	}
	return k.a, k.err
}

func ingressDigest(t *testing.T, v any) string {
	t.Helper()
	b, err := common.Marshal(v)
	require.NoError(t, err)
	return TeamBytesDigest(b)
}

func ingressFixture(t *testing.T) (TeamPlannerService, model.TeamPlannerAttempt, TeamPlannerIngressRejectionClaims, ingressTestKeys, ed25519.PrivateKey) {
	t.Helper()
	s, a, _ := plannerUnsentFixture(t)
	// The synthetic in-memory fixture retains the actual R73 local accounting
	// shape. No production SQLite or credentials are opened by these tests.
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Updates(map[string]any{"started_model_steps": 9, "settled_quota": 2500}).Error)
	var step model.TeamModelStep
	var run model.TeamRun
	var finished model.TeamRunEvent
	require.NoError(t, s.DB.First(&step, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.Where("run_id = ? AND kind = ?", a.RunID, "planner.finished").First(&finished).Error)
	sha := strings.Repeat("b", 64)
	now := time.Now().Unix()
	c := TeamPlannerIngressRejectionClaims{
		Schema: TeamPlannerIngressRejectionSchema, ProofDigest: sha, RunID: a.RunID, AttemptID: a.ID, OwnerKey: a.OwnerKey, ClaimID: a.ClaimID,
		RunVersion: a.RunVersion, WorkerEpoch: a.WorkerEpoch, RequestDigest: a.RequestDigest, WireDigest: a.WireDigest, WireProtocol: a.WireProtocol,
		AttemptSnapshotDigest: ingressDigest(t, a), StepSnapshotDigest: ingressDigest(t, step), FinishedSequence: finished.Sequence, FinishedPayloadDigest: TeamBytesDigest([]byte(finished.Payload)),
		StepBeforeBillingConfirmed: step.BillingConfirmed, StepBeforeUpdatedAt: step.UpdatedAt,
		StartedModelSteps: 9, RunReservedQuota: 500, StepReservedQuota: 500, SettledQuota: 2500, SentAt: step.SentAt, ObservedAt: now, ClosedAt: now,
		OwnerExited: true, LiveAuthorityRevoked: true, ClosureDigest: sha, BridgeLedgerDigest: sha, LocalIntentDigest: sha, ConsumedIntents: 7, BridgeSent: true,
		Receiver: TeamPlannerIngressReceiverProof{CanonicalPlannerWireDigest: a.WireDigest, PlannerRequestFileSHA: strings.Repeat("c", 64), ProofTemplateBodySHA: strings.Repeat("d", 64), ProofStepID: a.ID, ProofRunID: a.RunID, ProofBindingDigest: sha, BridgeRequestID: "bridge-original", BridgeWireSHA: sha, NewAPIIngressSHA: sha, NewAPIRequestID: "RID-original", NewAPIUpstreamSHA: sha, CPAIngressSHA: sha, CPADownstreamSHA: sha, NewAPIResponseSHA: sha, BridgeResponseSHA: strings.Repeat("e", 64), BridgeHTTPStatus: 409, ArchiveDigest: sha, RuntimeDigest: sha, ReceiverSource: strings.Repeat("c", 40), ReceiverBinarySHA: sha, Branch: "poolExecution/typed-billing-context-required", Code: "pool_billing_context_required", HTTPStatus: 409, ProviderNotExecuted: true},
		Billing:  TeamPlannerIngressBillingProof{LocalOutcome: "known_zero_provider_execution", LocalActualQuota: 0, WalletRequestID: "RID-original", WalletDebitedQuota: 700, WalletRefundedQuota: 700, WalletReceiptDigest: sha, TokenAdjustment: "unproven"},
	}
	pub, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	keys := ingressTestKeys{a: TeamPlannerIngressRejectionAuthority{PublicKey: pub, OwnerKey: a.OwnerKey, RunID: a.RunID, AttemptID: a.ID, AllowedProofDigest: c.ProofDigest, AllowedClaimsDigest: ingressDigest(t, c), NotBefore: now - 1, ExpiresAt: now + 300}}
	return s, a, c, keys, private
}

func ingressSigned(t *testing.T, c TeamPlannerIngressRejectionClaims, keys ingressTestKeys, private ed25519.PrivateKey) *TeamPlannerIngressRejectionReceipt {
	t.Helper()
	keys.a.AllowedClaimsDigest = ingressDigest(t, c)
	keys.a.AllowedProofDigest = c.ProofDigest
	b, err := common.Marshal(c)
	require.NoError(t, err)
	receipt, err := VerifyTeamPlannerIngressRejection(context.Background(), keys, "maintenance-fixture-only", c, ed25519.Sign(private, append([]byte(teamPlannerIngressSignatureDomain), b...)))
	require.NoError(t, err)
	return receipt
}

func TestTeamPlannerIngressRejectionSignedReconcilePreservesSentHistory(t *testing.T) {
	s, a, c, keys, private := ingressFixture(t)
	ctx := context.Background()
	var stepBefore model.TeamModelStep
	var runBefore model.TeamRun
	var eventsBefore []model.TeamRunEvent
	require.NoError(t, s.DB.First(&stepBefore, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&runBefore, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&eventsBefore).Error)
	r := ingressSigned(t, c, keys, private)
	result, err := s.ReconcileIngressRejection(ctx, r)
	require.NoError(t, err)
	assert.EqualValues(t, 500, result.ReleasedQuota)
	assert.Equal(t, "unproven", result.Billing.TokenAdjustment)
	assert.EqualValues(t, 700, result.Billing.WalletRefundedQuota)
	assert.Equal(t, "known_zero_provider_execution", result.Billing.LocalOutcome)
	var after model.TeamModelStep
	var runAfter model.TeamRun
	var attemptAfter model.TeamPlannerAttempt
	require.NoError(t, s.DB.First(&after, "id = ?", a.ID).Error)
	require.NoError(t, s.DB.First(&runAfter, "id = ?", a.RunID).Error)
	require.NoError(t, s.DB.First(&attemptAfter, "id = ?", a.ID).Error)
	assert.Equal(t, a, attemptAfter) // includes claim, parent and original deadline
	assert.Equal(t, "failed", after.State)
	assert.Zero(t, after.ReservedQuota)
	require.NotNil(t, after.BillingConfirmed)
	assert.True(t, *after.BillingConfirmed)
	stepBefore.State, stepBefore.ReservedQuota, stepBefore.BillingConfirmed, stepBefore.UpdatedAt = after.State, after.ReservedQuota, after.BillingConfirmed, after.UpdatedAt
	assert.Equal(t, stepBefore, after) // request, SentAt and tool refs untouched
	runBefore.ReservedQuota, runBefore.EventSequence = 0, runBefore.EventSequence+2
	assert.Equal(t, runBefore, runAfter) // paused, started9, settled2500 unchanged
	var all []model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&all).Error)
	require.Len(t, all, len(eventsBefore)+2)
	assert.Equal(t, eventsBefore, all[:len(eventsBefore)])
	assert.Equal(t, "planner.ingress_rejection_observed", all[len(eventsBefore)].Kind)
	assert.Equal(t, "planner.ingress_rejection_reconciled", all[len(eventsBefore)+1].Kind)
	assert.Contains(t, string(all[len(eventsBefore)].Payload), `"bridge_sent":true`)
	assert.Contains(t, string(all[len(eventsBefore)].Payload), `"consumed_intents":7`)
	again, err := s.ReconcileIngressRejection(ctx, r)
	require.NoError(t, err)
	assert.True(t, again.AlreadyReconciled)
	assert.Equal(t, result.ReceiptSequence, again.ReceiptSequence)
	// Expiry prevents an initial write but cannot turn an exact, committed
	// replay into a second release or require fresh execution authority.
	r.validUntil = time.Now().Unix() - 1
	again, err = s.ReconcileIngressRejection(ctx, r)
	require.NoError(t, err)
	assert.True(t, again.AlreadyReconciled)
	var count int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", a.RunID).Count(&count).Error)
	assert.EqualValues(t, len(all), count)
	// A newly authorized *different* proof still cannot close this attempt twice.
	c.ProofDigest = strings.Repeat("d", 64)
	_, err = s.ReconcileIngressRejection(ctx, ingressSigned(t, c, keys, private))
	require.Error(t, err)
}

func TestTeamPlannerIngressRejectionCommittedReplayRejectsStepSnapshotTampering(t *testing.T) {
	for _, name := range []string{"request-json", "sequence", "usage-snapshot"} {
		t.Run(name, func(t *testing.T) {
			s, a, c, keys, private := ingressFixture(t)
			receipt := ingressSigned(t, c, keys, private)
			_, err := s.ReconcileIngressRejection(t.Context(), receipt)
			require.NoError(t, err)
			field, value := "request_json", any(`{"input":"changed after commit"}`)
			switch name {
			case "sequence":
				field, value = "sequence", c.StartedModelSteps+1
			case "usage-snapshot":
				field, value = "usage_snapshot_json", `{"schema":"changed-after-commit"}`
			}
			require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update(field, value).Error)
			var beforeRun model.TeamRun
			var beforeStep model.TeamModelStep
			var beforeEvents []model.TeamRunEvent
			require.NoError(t, s.DB.First(&beforeRun, "id = ?", a.RunID).Error)
			require.NoError(t, s.DB.First(&beforeStep, "id = ?", a.ID).Error)
			require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&beforeEvents).Error)
			// Both current and expired exact-replay paths must reject a changed
			// original step; expiry cannot weaken the immutable snapshot proof.
			for _, expired := range []bool{false, true} {
				if expired {
					receipt.validUntil = time.Now().Unix() - 1
				}
				_, err = s.ReconcileIngressRejection(t.Context(), receipt)
				require.Error(t, err)
				var afterRun model.TeamRun
				var afterStep model.TeamModelStep
				var afterEvents []model.TeamRunEvent
				require.NoError(t, s.DB.First(&afterRun, "id = ?", a.RunID).Error)
				require.NoError(t, s.DB.First(&afterStep, "id = ?", a.ID).Error)
				require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&afterEvents).Error)
				assert.Equal(t, beforeRun, afterRun)
				assert.Equal(t, beforeStep, afterStep)
				assert.Equal(t, beforeEvents, afterEvents)
			}
		})
	}
}

func TestTeamPlannerIngressRejectionSignatureAuthorityFailsClosed(t *testing.T) {
	_, _, c, keys, private := ingressFixture(t)
	b, err := common.Marshal(c)
	require.NoError(t, err)
	signature := ed25519.Sign(private, append([]byte(teamPlannerIngressSignatureDomain), b...))
	for _, test := range []struct {
		name   string
		mutate func(*ingressTestKeys)
	}{
		{"unknown registry", func(k *ingressTestKeys) { k.err = errors.New("revoked") }},
		{"scope owner", func(k *ingressTestKeys) { k.a.OwnerKey = "someone-else" }},
		{"scope run", func(k *ingressTestKeys) { k.a.RunID = "another-run" }},
		{"scope attempt", func(k *ingressTestKeys) { k.a.AttemptID = "another-attempt" }},
		{"proof not allowed", func(k *ingressTestKeys) { k.a.AllowedProofDigest = strings.Repeat("e", 64) }},
		{"claims not allowed", func(k *ingressTestKeys) { k.a.AllowedClaimsDigest = strings.Repeat("e", 64) }},
		{"expired", func(k *ingressTestKeys) { k.a.ExpiresAt = time.Now().Unix() - 1 }},
		{"not active", func(k *ingressTestKeys) { k.a.NotBefore = time.Now().Unix() + 60 }},
		{"untrusted key", func(k *ingressTestKeys) {
			pub, _, e := ed25519.GenerateKey(rand.Reader)
			require.NoError(t, e)
			k.a.PublicKey = pub
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			k := keys
			test.mutate(&k)
			_, err := VerifyTeamPlannerIngressRejection(context.Background(), k, "maintenance-fixture-only", c, signature)
			require.Error(t, err)
		})
	}
	_, err = VerifyTeamPlannerIngressRejection(context.Background(), nil, "maintenance-fixture-only", c, signature)
	require.Error(t, err)
	_, err = VerifyTeamPlannerIngressRejection(context.Background(), keys, "maintenance-fixture-only", c, ed25519.Sign(private, b))
	require.Error(t, err) // cross-domain signature cannot authorize this action
	_, err = (TeamPlannerService{}).ReconcileIngressRejection(context.Background(), &TeamPlannerIngressRejectionReceipt{})
	require.Error(t, err) // publicly constructible zero value has no authority
}

func TestTeamPlannerIngressRejectionTypedProofRejectsUnknownOrUnsent(t *testing.T) {
	_, _, original, _, _ := ingressFixture(t)
	for _, test := range []struct {
		name   string
		mutate func(*TeamPlannerIngressRejectionClaims)
	}{
		{"unsent", func(c *TeamPlannerIngressRejectionClaims) { c.BridgeSent = false }},
		{"owner active", func(c *TeamPlannerIngressRejectionClaims) { c.OwnerExited = false }},
		{"live authority active", func(c *TeamPlannerIngressRejectionClaims) { c.LiveAuthorityRevoked = false }},
		{"missing intent", func(c *TeamPlannerIngressRejectionClaims) { c.ConsumedIntents = 0 }},
		{"wire mismatch", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.NewAPIIngressSHA = strings.Repeat("f", 64) }},
		{"upstream mismatch", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.CPAIngressSHA = strings.Repeat("f", 64) }},
		{"response mismatch", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.NewAPIResponseSHA = strings.Repeat("f", 64) }},
		{"wrong receiver branch", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.Branch = "ordinary-Execute-guessed" }},
		{"provider unknown", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.ProviderNotExecuted = false }},
		{"wallet is different request", func(c *TeamPlannerIngressRejectionClaims) { c.Billing.WalletRequestID = "other-RID" }},
		{"token falsely closed", func(c *TeamPlannerIngressRejectionClaims) { c.Billing.TokenAdjustment = "refunded" }},
		{"local cost unknown", func(c *TeamPlannerIngressRejectionClaims) { c.Billing.LocalOutcome = "unknown" }},
		{"local confirmation missing", func(c *TeamPlannerIngressRejectionClaims) { c.StepBeforeBillingConfirmed = nil }},
		{"local confirmation false", func(c *TeamPlannerIngressRejectionClaims) { known := false; c.StepBeforeBillingConfirmed = &known }},
		{"local cost nonzero", func(c *TeamPlannerIngressRejectionClaims) { c.Billing.LocalActualQuota = 1 }},
		{"future observation", func(c *TeamPlannerIngressRejectionClaims) { c.ObservedAt = time.Now().Unix() + 60 }},
		{"closure predates send", func(c *TeamPlannerIngressRejectionClaims) { c.ClosedAt = c.SentAt - 1 }},
		{"malformed receiver source", func(c *TeamPlannerIngressRejectionClaims) { c.Receiver.ReceiverSource = strings.Repeat("z", 40) }},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := original
			test.mutate(&c)
			require.Error(t, validatePlannerIngressClaims(c, time.Now().Unix()))
		})
	}
}

func TestTeamPlannerIngressRejectionLocalFencesAndAtomicity(t *testing.T) {
	for _, name := range []string{"cancel", "cancel-then-pause", "epoch", "claim", "deadline", "wire", "charged", "local-confirmation-false", "local-confirmation-null", "response", "reservation", "counters", "finished-tamper", "extra-event", "failed", "expired-receipt", "atomic-rollback"} {
		t.Run(name, func(t *testing.T) {
			s, a, c, keys, private := ingressFixture(t)
			r := ingressSigned(t, c, keys, private)
			switch name {
			case "cancel":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("state", "cancelled").Error)
			case "cancel-then-pause", "extra-event":
				var run model.TeamRun
				require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
				require.NoError(t, persistTeamRunEventTx(s.DB, &run, "run.cancel_requested", map[string]any{"attempt_id": a.ID}))
			case "epoch":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("worker_epoch", c.WorkerEpoch+1).Error)
			case "claim":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", a.ID).Update("claim_id", "replacement").Error)
			case "deadline":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", a.ID).Update("attempt_deadline_at", a.AttemptDeadlineAt+1).Error)
			case "wire":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", a.ID).Update("wire_digest", strings.Repeat("f", 64)).Error)
			case "charged":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("actual_quota", 1).Error)
			case "local-confirmation-false":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("billing_confirmed", false).Error)
			case "local-confirmation-null":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("billing_confirmed", nil).Error)
			case "response":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("response_digest", strings.Repeat("f", 64)).Error)
			case "reservation":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("reserved_quota", 499).Error)
			case "counters":
				require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Update("started_model_steps", 10).Error)
			case "finished-tamper":
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", a.RunID, c.FinishedSequence).Update("payload", `{"attempt_id":"another"}`).Error)
			case "failed":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("state", "failed").Error)
			case "expired-receipt":
				r.validUntil = time.Now().Unix() - 1
			case "atomic-rollback":
				require.NoError(t, s.DB.Callback().Create().Before("gorm:create").Register("ingress-test-fail-second-event", func(db *gorm.DB) {
					if e, ok := db.Statement.Dest.(*model.TeamRunEvent); ok && e.Kind == "planner.ingress_rejection_reconciled" {
						db.AddError(errors.New("fixture fail second event"))
					}
				}))
				t.Cleanup(func() { s.DB.Callback().Create().Remove("ingress-test-fail-second-event") })
			}
			var beforeRun model.TeamRun
			var beforeStep model.TeamModelStep
			var beforeEvents []model.TeamRunEvent
			require.NoError(t, s.DB.First(&beforeRun, "id = ?", a.RunID).Error)
			require.NoError(t, s.DB.First(&beforeStep, "id = ?", a.ID).Error)
			require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&beforeEvents).Error)
			_, err := s.ReconcileIngressRejection(context.Background(), r)
			require.Error(t, err)
			var afterRun model.TeamRun
			var afterStep model.TeamModelStep
			var afterEvents []model.TeamRunEvent
			require.NoError(t, s.DB.First(&afterRun, "id = ?", a.RunID).Error)
			require.NoError(t, s.DB.First(&afterStep, "id = ?", a.ID).Error)
			require.NoError(t, s.DB.Where("run_id = ?", a.RunID).Order("sequence asc").Find(&afterEvents).Error)
			assert.Equal(t, beforeRun, afterRun)
			assert.Equal(t, beforeStep, afterStep)
			assert.Equal(t, beforeEvents, afterEvents)
		})
	}
}

func TestTeamPlannerIngressRejectionHistoricalReadSealAndExpiry(t *testing.T) {
	s, a, c, keys, private := ingressFixture(t)
	ctx := context.Background()
	r, err := s.ReconcileIngressRejection(ctx, ingressSigned(t, c, keys, private))
	require.NoError(t, err)
	// Advancing this service's read clock beyond the original authority's
	// expiry must not erase valid historical evidence or renew authorization.
	s.now = func() time.Time { return time.Unix(keys.a.ExpiresAt+3600, 0) }
	owner := TeamOwner{UserID: 1, AnswerUserID: "answer-user"}
	var run model.TeamRun
	require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
	owner.UserID, owner.AnswerUserID = run.UserID, run.AnswerUserID
	proof, err := s.ReadReconciledIngressRejection(ctx, owner, a.RunID, a.ID, r.ReceiptSequence, keys)
	require.NoError(t, err)
	require.True(t, proof.Validated())
	assert.Equal(t, c, proof.Claims)
	assert.Equal(t, r.ReceiptSequence+1, proof.ReconciledSequence)
	assert.True(t, validPlannerProofDigest(proof.ObservedPayloadDigest))
	assert.True(t, validPlannerProofDigest(proof.ReconciledPayloadDigest))
	var countBefore int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", a.RunID).Count(&countBefore).Error)
	// A later run state/epoch is not an authorization to replay this attempt,
	// and it does not invalidate the read-only historical accounting fact.
	require.NoError(t, s.DB.Model(&model.TeamRun{}).Where("id = ?", a.RunID).Updates(map[string]any{"state": "cancelled", "worker_epoch": c.WorkerEpoch + 1, "reserved_quota": 100}).Error)
	require.NoError(t, s.DB.Exec("PRAGMA query_only=ON").Error)
	t.Cleanup(func() { s.DB.Exec("PRAGMA query_only=OFF") })
	proof, err = s.ReadReconciledIngressRejection(ctx, owner, a.RunID, a.ID, r.ReceiptSequence, keys)
	require.NoError(t, err)
	require.True(t, proof.Validated())
	var countAfter int64
	require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ?", a.RunID).Count(&countAfter).Error)
	assert.Equal(t, countBefore, countAfter)
	proof.Claims.ConsumedIntents++
	assert.False(t, proof.Validated())
	assert.False(t, (&TeamPlannerValidatedIngressRejection{Claims: c}).Validated())
	var nilProof *TeamPlannerValidatedIngressRejection
	assert.False(t, nilProof.Validated())
}

func TestTeamPlannerIngressRejectionCopiesTrustedPublicKey(t *testing.T) {
	s, a, c, keys, private := ingressFixture(t)
	r := ingressSigned(t, c, keys, private)
	originalKey := append(ed25519.PublicKey(nil), keys.a.PublicKey...)
	keys.a.PublicKey[0] ^= 0xff
	result, err := s.ReconcileIngressRejection(context.Background(), r)
	require.NoError(t, err)
	var observedEvent model.TeamRunEvent
	require.NoError(t, s.DB.Where("run_id = ? AND sequence = ?", a.RunID, result.ReceiptSequence).First(&observedEvent).Error)
	var observed teamPlannerIngressObserved
	require.NoError(t, common.Unmarshal([]byte(observedEvent.Payload), &observed))
	assert.Equal(t, originalKey, observed.HistoricalAuthority.PublicKey)
	assert.Equal(t, TeamBytesDigest(originalKey), observed.KeyDigest)
}

func TestTeamPlannerIngressRejectionHistoricalReadRejectsTampering(t *testing.T) {
	for _, name := range []string{"signature", "registry", "authority-snapshot", "claims", "reconciled-quota", "missing-observed", "original-finish", "step-reservation", "step-request", "attempt-deadline", "wrong-owner"} {
		t.Run(name, func(t *testing.T) {
			s, a, c, keys, private := ingressFixture(t)
			r, err := s.ReconcileIngressRejection(context.Background(), ingressSigned(t, c, keys, private))
			require.NoError(t, err)
			var run model.TeamRun
			require.NoError(t, s.DB.First(&run, "id = ?", a.RunID).Error)
			owner := TeamOwner{UserID: run.UserID, AnswerUserID: run.AnswerUserID}
			var event model.TeamRunEvent
			require.NoError(t, s.DB.Where("run_id = ? AND sequence = ?", a.RunID, r.ReceiptSequence).First(&event).Error)
			var observed teamPlannerIngressObserved
			require.NoError(t, common.Unmarshal([]byte(event.Payload), &observed))
			switch name {
			case "signature":
				observed.Signature = "untrusted"
			case "registry":
				keys.a.AllowedProofDigest = strings.Repeat("f", 64)
			case "authority-snapshot":
				observed.HistoricalAuthority.ExpiresAt++
			case "claims":
				observed.Claims.Receiver.HTTPStatus = 200
			case "reconciled-quota":
				var re model.TeamRunEvent
				require.NoError(t, s.DB.Where("run_id = ? AND sequence = ?", a.RunID, r.ReceiptSequence+1).First(&re).Error)
				var done TeamPlannerIngressReconciliation
				require.NoError(t, common.Unmarshal([]byte(re.Payload), &done))
				done.ReleasedQuota = 499
				b, e := common.Marshal(done)
				require.NoError(t, e)
				require.NoError(t, s.DB.Model(&re).Update("payload", string(b)).Error)
			case "missing-observed":
				require.NoError(t, s.DB.Delete(&event).Error)
			case "original-finish":
				require.NoError(t, s.DB.Model(&model.TeamRunEvent{}).Where("run_id = ? AND sequence = ?", a.RunID, c.FinishedSequence).Update("payload", `{}`).Error)
			case "step-reservation":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("reserved_quota", 1).Error)
			case "step-request":
				require.NoError(t, s.DB.Model(&model.TeamModelStep{}).Where("id = ?", a.ID).Update("request_digest", strings.Repeat("f", 64)).Error)
			case "attempt-deadline":
				require.NoError(t, s.DB.Model(&model.TeamPlannerAttempt{}).Where("id = ?", a.ID).Update("attempt_deadline_at", a.AttemptDeadlineAt+1).Error)
			case "wrong-owner":
				owner.UserID++
			}
			if name == "signature" || name == "authority-snapshot" || name == "claims" {
				b, e := common.Marshal(observed)
				require.NoError(t, e)
				require.NoError(t, s.DB.Model(&event).Update("payload", string(b)).Error)
			}
			_, err = s.ReadReconciledIngressRejection(context.Background(), owner, a.RunID, a.ID, r.ReceiptSequence, keys)
			require.Error(t, err)
		})
	}
}
