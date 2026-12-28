package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/stripe/stripe-go/v81"
	"github.com/stripe/stripe-go/v81/balancetransaction"
	"github.com/stripe/stripe-go/v81/charge"
	"github.com/stripe/stripe-go/v81/dispute"
	"github.com/stripe/stripe-go/v81/paymentintent"
	"github.com/stripe/stripe-go/v81/refund"
)

const (
	stripeAdjustmentAuthorityEnabledEnv       = "RELAY_AGENT_STRIPE_ADJUSTMENT_ENABLED"
	stripeAdjustmentAuthorityAccountIDEnv     = "RELAY_AGENT_STRIPE_ADJUSTMENT_ACCOUNT_ID"
	stripeAdjustmentAuthorityAccountHeaderEnv = "RELAY_AGENT_STRIPE_ADJUSTMENT_ACCOUNT_HEADER"
	stripeAdjustmentAuthorityLivemodeEnv      = "RELAY_AGENT_STRIPE_ADJUSTMENT_LIVEMODE"
	stripeAdjustmentAuthorityFixtureSHAEnv    = "RELAY_AGENT_STRIPE_ADJUSTMENT_FIXTURE_SHA256"
	stripeAdjustmentAuthorityIntervalEnv      = "RELAY_AGENT_STRIPE_ADJUSTMENT_INTERVAL_SECONDS"
	stripeAdjustmentAuthorityTimeoutEnv       = "RELAY_AGENT_STRIPE_ADJUSTMENT_TIMEOUT_SECONDS"
	stripeAdjustmentAuthorityBatchSizeEnv     = "RELAY_AGENT_STRIPE_ADJUSTMENT_BATCH_SIZE"

	defaultStripeAdjustmentAuthorityInterval = 15 * time.Second
	defaultStripeAdjustmentAuthorityTimeout  = 20 * time.Second
	defaultStripeAdjustmentAuthorityBatch    = 10
	maximumStripeAdjustmentArtifacts         = 10
)

var stripeAdjustmentAuthorityWorkerOnce sync.Once

type stripeAdjustmentAuthorityConfig struct {
	AccountID     string
	Livemode      bool
	FixtureSHA256 string
	Interval      time.Duration
	Timeout       time.Duration
	BatchSize     int
}

type stripeAdjustmentAuthorityAPI interface {
	ValidateAccount(ctx context.Context, accountID string) error
	GetRefund(ctx context.Context, id string) (*stripe.Refund, error)
	GetDispute(ctx context.Context, id string) (*stripe.Dispute, error)
	GetCharge(ctx context.Context, id string) (*stripe.Charge, error)
	GetPaymentIntent(ctx context.Context, id string) (*stripe.PaymentIntent, error)
	GetBalanceTransaction(ctx context.Context, id string) (*stripe.BalanceTransaction, error)
	ListBalanceTransactions(ctx context.Context, sourceID string) (stripeBalanceTransactionCollection, error)
}

type stripeBalanceTransactionCollection struct {
	Rows     []*stripe.BalanceTransaction
	Complete bool
}

type liveStripeAdjustmentAuthorityAPI struct {
	key string
}

func (api *liveStripeAdjustmentAuthorityAPI) ValidateAccount(ctx context.Context, accountID string) error {
	row := &stripe.Account{}
	params := &stripe.Params{Context: ctx}
	err := stripe.GetBackend(stripe.APIBackend).Call(http.MethodGet, "/v1/account", api.key, params, row)
	if err != nil {
		return fmt.Errorf("retrieve Stripe account identity: %w", err)
	}
	if row == nil || row.ID != accountID {
		return errors.New("Stripe credential account does not match the configured accounting scope")
	}
	return nil
}

func (api *liveStripeAdjustmentAuthorityAPI) GetRefund(ctx context.Context, id string) (*stripe.Refund, error) {
	params := &stripe.RefundParams{}
	stripeAdjustmentParams(&params.Params, ctx)
	client := refund.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeAdjustmentAuthorityAPI) GetDispute(ctx context.Context, id string) (*stripe.Dispute, error) {
	params := &stripe.DisputeParams{}
	stripeAdjustmentParams(&params.Params, ctx)
	client := dispute.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeAdjustmentAuthorityAPI) GetCharge(ctx context.Context, id string) (*stripe.Charge, error) {
	params := &stripe.ChargeParams{}
	stripeAdjustmentParams(&params.Params, ctx)
	client := charge.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeAdjustmentAuthorityAPI) GetPaymentIntent(ctx context.Context, id string) (*stripe.PaymentIntent, error) {
	params := &stripe.PaymentIntentParams{}
	stripeAdjustmentParams(&params.Params, ctx)
	client := paymentintent.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeAdjustmentAuthorityAPI) GetBalanceTransaction(ctx context.Context, id string) (*stripe.BalanceTransaction, error) {
	params := &stripe.BalanceTransactionParams{}
	stripeAdjustmentParams(&params.Params, ctx)
	client := balancetransaction.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeAdjustmentAuthorityAPI) ListBalanceTransactions(ctx context.Context, sourceID string) (stripeBalanceTransactionCollection, error) {
	params := &stripe.BalanceTransactionListParams{Source: stripe.String(sourceID)}
	params.Context = ctx
	params.Limit = stripe.Int64(maximumStripeAdjustmentArtifacts + 1)
	client := balancetransaction.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	iterator := client.List(params)
	rows := make([]*stripe.BalanceTransaction, 0, maximumStripeAdjustmentArtifacts)
	for iterator.Next() {
		if len(rows) == maximumStripeAdjustmentArtifacts {
			return stripeBalanceTransactionCollection{}, errors.New("Stripe adjustment returned too many balance transactions")
		}
		rows = append(rows, iterator.BalanceTransaction())
	}
	if err := iterator.Err(); err != nil {
		return stripeBalanceTransactionCollection{}, err
	}
	return stripeBalanceTransactionCollection{Rows: rows, Complete: true}, nil
}

func stripeAdjustmentParams(params *stripe.Params, ctx context.Context) {
	params.Context = ctx
}

// StartAgentStripeAdjustmentAuthorityWorker is deliberately independent from
// successful-payment fee reconciliation. It remains disabled until the exact
// Stripe account, mode, and a reviewed real fixture digest are configured.
func StartAgentStripeAdjustmentAuthorityWorker() {
	stripeAdjustmentAuthorityWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		config, enabled, err := stripeAdjustmentAuthorityConfigFromEnvironment(setting.StripeApiSecret)
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("Stripe adjustment authority disabled: %v", err))
			return
		}
		if !enabled {
			return
		}
		api := &liveStripeAdjustmentAuthorityAPI{key: strings.TrimSpace(setting.StripeApiSecret)}
		validationCtx, cancel := context.WithTimeout(context.Background(), config.Timeout)
		err = api.ValidateAccount(validationCtx, config.AccountID)
		cancel()
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("Stripe adjustment authority account gate failed: %v", err))
			return
		}
		workerKey, err := common.GenerateRandomCharsKey(20)
		if err != nil {
			logger.LogError(context.Background(), "Stripe adjustment authority could not allocate a worker id")
			return
		}
		workerID := "relay-stripe-adjustments-" + workerKey
		gopool.Go(func() {
			logger.LogInfo(context.Background(), "Stripe signed adjustment authority worker started")
			runStripeAdjustmentAuthorityOnce(context.Background(), config, workerID, api)
			ticker := time.NewTicker(config.Interval)
			defer ticker.Stop()
			for range ticker.C {
				runStripeAdjustmentAuthorityOnce(context.Background(), config, workerID, api)
			}
		})
	})
}

func runStripeAdjustmentAuthorityOnce(ctx context.Context, config stripeAdjustmentAuthorityConfig, workerID string, api stripeAdjustmentAuthorityAPI) {
	if ctx == nil || ctx.Err() != nil || api == nil || strings.TrimSpace(workerID) == "" {
		return
	}
	lease := config.Timeout + agentPaymentFeeLeaseSafetyMargin
	// Claim one notice at a time. A batch-wide lease would start expiring for
	// later rows while earlier Stripe API calls are still using their timeout.
	// Fresh per-row leases keep the configured batch bounded without requiring
	// parallel API calls or additional worker memory.
	for processed := 0; processed < config.BatchSize; processed++ {
		notices, err := model.ClaimAgentStripeAdjustmentNotices(workerID, 1, lease)
		if err != nil {
			logger.LogError(ctx, fmt.Sprintf("Stripe adjustment notice claim failed: %v", err))
			return
		}
		if len(notices) == 0 {
			return
		}
		notice := notices[0]
		if notice == nil {
			return
		}
		fetchCtx, cancel := context.WithTimeout(ctx, config.Timeout)
		state, collectErr := collectStripeAdjustmentAuthority(fetchCtx, config, notice, workerID, api)
		cancel()
		if collectErr == nil {
			_, collectErr = model.PersistAuthoritativeStripeAdjustmentState(state)
		}
		if collectErr == nil || errors.Is(collectErr, model.ErrAgentStripeAdjustmentNoticeLeaseLost) {
			continue
		}
		if errors.Is(collectErr, model.ErrAgentStripeAdjustmentBlocked) || errors.Is(collectErr, model.ErrAgentStripeAdjustmentConflict) ||
			errors.Is(collectErr, model.ErrAgentPaymentEvidenceConflict) || errors.Is(collectErr, model.ErrAgentAdjustmentImportConflict) {
			if blockErr := model.BlockAgentStripeAdjustmentNotice(notice.ID, workerID, notice.Attempts, collectErr.Error()); blockErr != nil && !errors.Is(blockErr, model.ErrAgentStripeAdjustmentNoticeLeaseLost) {
				logger.LogError(ctx, fmt.Sprintf("Stripe adjustment block update failed: id=%d error=%v", notice.ID, blockErr))
			}
			continue
		}
		if retryErr := model.MarkAgentStripeAdjustmentNoticeRetry(notice.ID, workerID, notice.Attempts, collectErr.Error()); retryErr != nil && !errors.Is(retryErr, model.ErrAgentStripeAdjustmentNoticeLeaseLost) {
			logger.LogError(ctx, fmt.Sprintf("Stripe adjustment retry update failed: id=%d error=%v", notice.ID, retryErr))
		}
	}
}

func collectStripeAdjustmentAuthority(
	ctx context.Context,
	config stripeAdjustmentAuthorityConfig,
	notice *model.AgentStripeAdjustmentNotice,
	workerID string,
	api stripeAdjustmentAuthorityAPI,
) (model.AuthoritativeStripeAdjustmentState, error) {
	if notice == nil || api == nil || notice.ID <= 0 || notice.Attempts <= 0 || notice.LockedBy != workerID {
		return model.AuthoritativeStripeAdjustmentState{}, errors.New("Stripe adjustment worker lease is invalid")
	}
	if notice.ProviderAccountScope != model.AgentStripeAdjustmentPlatformScope || notice.StripeEventAccount != "" ||
		notice.StripeAPIVersion != stripe.APIVersion || stripe.APIVersion != model.AgentStripeAdjustmentAPIVersion ||
		notice.Livemode != config.Livemode {
		return model.AuthoritativeStripeAdjustmentState{}, fmt.Errorf("%w: Stripe adjustment notice scope, mode, or API version is invalid", model.ErrAgentStripeAdjustmentConflict)
	}
	base := model.AuthoritativeStripeAdjustmentState{
		NoticeID: notice.ID, WorkerID: workerID, NoticeAttempts: notice.Attempts,
		StripeEventID: notice.StripeEventID, ProviderAccountScope: model.AgentStripeAdjustmentPlatformScope,
		StripeAccountID: config.AccountID,
		Livemode:        config.Livemode, APIVersion: stripe.APIVersion, FixtureSHA256: config.FixtureSHA256,
		ObjectType: notice.ObjectType, ObjectID: notice.ObjectID,
	}
	switch notice.ObjectType {
	case model.AgentStripeAdjustmentObjectRefund:
		return collectStripeRefundAuthority(ctx, config, notice, base, api)
	case model.AgentStripeAdjustmentObjectDispute:
		return collectStripeDisputeAuthority(ctx, config, notice, base, api)
	default:
		return model.AuthoritativeStripeAdjustmentState{}, fmt.Errorf("%w: unsupported Stripe notice object", model.ErrAgentStripeAdjustmentConflict)
	}
}

func collectStripeRefundAuthority(
	ctx context.Context,
	config stripeAdjustmentAuthorityConfig,
	notice *model.AgentStripeAdjustmentNotice,
	state model.AuthoritativeStripeAdjustmentState,
	api stripeAdjustmentAuthorityAPI,
) (model.AuthoritativeStripeAdjustmentState, error) {
	row, err := api.GetRefund(ctx, notice.ObjectID)
	if err != nil {
		return state, fmt.Errorf("retrieve Stripe Refund: %w", err)
	}
	if row == nil || row.ID != notice.ObjectID || row.Charge == nil || !strings.HasPrefix(row.Charge.ID, "ch_") || row.Amount <= 0 {
		return state, fmt.Errorf("%w: Stripe Refund identity is invalid", model.ErrAgentStripeAdjustmentConflict)
	}
	if row.Status == stripe.RefundStatusPending || row.Status == stripe.RefundStatusRequiresAction {
		return state, fmt.Errorf("%w: Stripe Refund is %s", model.ErrAgentStripeAdjustmentBlocked, row.Status)
	}
	if row.Status != stripe.RefundStatusSucceeded && row.Status != stripe.RefundStatusFailed && row.Status != stripe.RefundStatusCanceled {
		return state, fmt.Errorf("%w: Stripe Refund lifecycle is unsupported", model.ErrAgentStripeAdjustmentConflict)
	}
	chargeRow, paymentIntentID, chargeTransactionID, err := fetchAndValidateStripeAdjustmentCharge(ctx, config, row.Charge.ID, api)
	if err != nil {
		return state, err
	}
	if row.PaymentIntent != nil && row.PaymentIntent.ID != "" {
		if paymentIntentID != "" && paymentIntentID != row.PaymentIntent.ID {
			return state, fmt.Errorf("%w: Refund and Charge PaymentIntent differ", model.ErrAgentStripeAdjustmentConflict)
		}
		paymentIntentID = row.PaymentIntent.ID
	}
	if row.Currency != chargeRow.Currency || row.Amount > chargeRow.Amount {
		return state, fmt.Errorf("%w: Refund currency or amount exceeds the Charge", model.ErrAgentStripeAdjustmentConflict)
	}
	artifacts, err := fetchStripeObjectBalanceTransactions(ctx, config, notice.ObjectID, model.AgentStripeAdjustmentObjectRefund, api)
	if err != nil {
		return state, err
	}
	for _, artifact := range artifacts {
		if artifact.Currency != strings.ToUpper(string(row.Currency)) {
			return state, fmt.Errorf("%w: Refund balance currency differs from the Refund", model.ErrAgentStripeAdjustmentConflict)
		}
	}
	objectReferences := make([]string, 0, 2)
	if row.BalanceTransaction != nil && row.BalanceTransaction.ID != "" {
		objectReferences = append(objectReferences, row.BalanceTransaction.ID)
	}
	if row.FailureBalanceTransaction != nil && row.FailureBalanceTransaction.ID != "" {
		objectReferences = append(objectReferences, row.FailureBalanceTransaction.ID)
	}
	if err := requireStripeObjectReferencesInArtifactSet(objectReferences, artifacts); err != nil {
		return state, err
	}
	var debit, restoration *model.AuthoritativeStripeAdjustmentArtifact
	for index := range artifacts {
		artifact := &artifacts[index]
		switch artifact.ReportingCategory {
		case model.AgentStripeArtifactCategoryRefund:
			if debit != nil {
				return state, fmt.Errorf("%w: Refund has multiple debit transactions", model.ErrAgentStripeAdjustmentConflict)
			}
			debit = artifact
		case model.AgentStripeArtifactCategoryRefundFailure:
			if restoration != nil {
				return state, fmt.Errorf("%w: Refund has multiple failure restorations", model.ErrAgentStripeAdjustmentConflict)
			}
			restoration = artifact
		}
	}
	if debit == nil || -debit.AmountMinor != row.Amount {
		return state, fmt.Errorf("%w: Refund debit does not prove the Refund amount", model.ErrAgentStripeAdjustmentBlocked)
	}
	if row.Status == stripe.RefundStatusSucceeded {
		if restoration != nil {
			return state, fmt.Errorf("%w: succeeded Refund already has a failure restoration", model.ErrAgentStripeAdjustmentConflict)
		}
	} else {
		if restoration == nil || restoration.AmountMinor+debit.AmountMinor != 0 ||
			restoration.FeeMinor+debit.FeeMinor != 0 || restoration.NetMinor+debit.NetMinor != 0 {
			return state, fmt.Errorf("%w: failed Refund lacks an exact available restoration", model.ErrAgentStripeAdjustmentBlocked)
		}
		restoration.ReinstatesBalanceTransactionID = debit.BalanceTransactionID
	}
	state.ProviderLifecycle = "refund." + string(row.Status)
	state.ChargeID = chargeRow.ID
	state.ChargeBalanceTransactionID = chargeTransactionID
	state.PaymentIntentID = paymentIntentID
	state.Artifacts = artifacts
	return state, nil
}

func collectStripeDisputeAuthority(
	ctx context.Context,
	config stripeAdjustmentAuthorityConfig,
	notice *model.AgentStripeAdjustmentNotice,
	state model.AuthoritativeStripeAdjustmentState,
	api stripeAdjustmentAuthorityAPI,
) (model.AuthoritativeStripeAdjustmentState, error) {
	row, err := api.GetDispute(ctx, notice.ObjectID)
	if err != nil {
		return state, fmt.Errorf("retrieve Stripe Dispute: %w", err)
	}
	if row == nil || row.ID != notice.ObjectID || row.Charge == nil || !strings.HasPrefix(row.Charge.ID, "ch_") || row.Amount <= 0 ||
		row.Livemode != config.Livemode {
		return state, fmt.Errorf("%w: Stripe Dispute identity or mode is invalid", model.ErrAgentStripeAdjustmentConflict)
	}
	switch row.Status {
	case stripe.DisputeStatusWarningNeedsResponse, stripe.DisputeStatusWarningUnderReview,
		stripe.DisputeStatusWarningClosed, stripe.DisputeStatusNeedsResponse,
		stripe.DisputeStatusUnderReview, stripe.DisputeStatusWon, stripe.DisputeStatusLost:
	default:
		return state, fmt.Errorf("%w: Stripe Dispute lifecycle is unsupported", model.ErrAgentStripeAdjustmentConflict)
	}
	chargeRow, paymentIntentID, chargeTransactionID, err := fetchAndValidateStripeAdjustmentCharge(ctx, config, row.Charge.ID, api)
	if err != nil {
		return state, err
	}
	if row.PaymentIntent != nil && row.PaymentIntent.ID != "" {
		if paymentIntentID != "" && paymentIntentID != row.PaymentIntent.ID {
			return state, fmt.Errorf("%w: Dispute and Charge PaymentIntent differ", model.ErrAgentStripeAdjustmentConflict)
		}
		paymentIntentID = row.PaymentIntent.ID
	}
	if row.Currency != chargeRow.Currency || row.Amount > chargeRow.Amount {
		return state, fmt.Errorf("%w: Dispute currency or amount exceeds the Charge", model.ErrAgentStripeAdjustmentConflict)
	}
	artifacts, err := fetchStripeObjectBalanceTransactions(ctx, config, notice.ObjectID, model.AgentStripeAdjustmentObjectDispute, api)
	if err != nil {
		return state, err
	}
	for _, artifact := range artifacts {
		if artifact.Currency != strings.ToUpper(string(row.Currency)) {
			return state, fmt.Errorf("%w: Dispute balance currency differs from the Dispute", model.ErrAgentStripeAdjustmentConflict)
		}
	}
	objectReferences := make([]string, 0, len(row.BalanceTransactions))
	for _, reference := range row.BalanceTransactions {
		if reference == nil || reference.ID == "" {
			return state, fmt.Errorf("%w: Dispute has an invalid BalanceTransaction reference", model.ErrAgentStripeAdjustmentConflict)
		}
		objectReferences = append(objectReferences, reference.ID)
	}
	if err := requireExactStripeObjectArtifactSet(objectReferences, artifacts); err != nil {
		return state, err
	}
	var debit, restoration *model.AuthoritativeStripeAdjustmentArtifact
	for index := range artifacts {
		artifact := &artifacts[index]
		switch artifact.ReportingCategory {
		case model.AgentStripeArtifactCategoryDispute:
			if debit != nil {
				return state, fmt.Errorf("%w: Dispute has multiple debit transactions", model.ErrAgentStripeAdjustmentConflict)
			}
			debit = artifact
		case model.AgentStripeArtifactCategoryDisputeReversal:
			if restoration != nil {
				return state, fmt.Errorf("%w: Dispute has multiple reversal transactions", model.ErrAgentStripeAdjustmentConflict)
			}
			restoration = artifact
		}
	}
	status := string(row.Status)
	terminalNoImpact := row.Status == stripe.DisputeStatusWarningClosed && len(artifacts) == 0
	if !terminalNoImpact {
		if debit == nil || -debit.AmountMinor != row.Amount {
			return state, fmt.Errorf("%w: Dispute debit is not yet final and available", model.ErrAgentStripeAdjustmentBlocked)
		}
		if restoration != nil {
			if restoration.AmountMinor != -debit.AmountMinor {
				return state, fmt.Errorf("%w: Dispute reversal does not restore disputed principal", model.ErrAgentStripeAdjustmentConflict)
			}
			restoration.ReinstatesBalanceTransactionID = debit.BalanceTransactionID
		}
		if row.Status == stripe.DisputeStatusWon && restoration == nil {
			return state, fmt.Errorf("%w: won Dispute has no available reversal", model.ErrAgentStripeAdjustmentBlocked)
		}
		if row.Status == stripe.DisputeStatusLost && restoration != nil {
			return state, fmt.Errorf("%w: lost Dispute unexpectedly restores funds", model.ErrAgentStripeAdjustmentConflict)
		}
	}
	state.ProviderLifecycle = "dispute." + status
	state.ChargeID = chargeRow.ID
	state.ChargeBalanceTransactionID = chargeTransactionID
	state.PaymentIntentID = paymentIntentID
	state.Artifacts = artifacts
	return state, nil
}

func fetchAndValidateStripeAdjustmentCharge(
	ctx context.Context,
	config stripeAdjustmentAuthorityConfig,
	chargeID string,
	api stripeAdjustmentAuthorityAPI,
) (*stripe.Charge, string, string, error) {
	chargeRow, err := api.GetCharge(ctx, chargeID)
	if err != nil {
		return nil, "", "", fmt.Errorf("retrieve Stripe Charge: %w", err)
	}
	if chargeRow == nil || chargeRow.ID != chargeID || !chargeRow.Paid || chargeRow.Status != stripe.ChargeStatusSucceeded ||
		chargeRow.Amount <= 0 || chargeRow.Livemode != config.Livemode || chargeRow.BalanceTransaction == nil ||
		!strings.HasPrefix(chargeRow.BalanceTransaction.ID, "txn_") {
		return nil, "", "", fmt.Errorf("%w: Stripe Charge identity, mode, or settlement is invalid", model.ErrAgentStripeAdjustmentConflict)
	}
	chargeTransaction, err := api.GetBalanceTransaction(ctx, chargeRow.BalanceTransaction.ID)
	if err != nil {
		return nil, "", "", fmt.Errorf("retrieve Stripe Charge BalanceTransaction: %w", err)
	}
	if chargeTransaction == nil || chargeTransaction.ID != chargeRow.BalanceTransaction.ID ||
		chargeTransaction.Type != stripe.BalanceTransactionTypeCharge ||
		chargeTransaction.ReportingCategory != stripe.BalanceTransactionReportingCategoryCharge ||
		chargeTransaction.Source == nil || chargeTransaction.Source.ID != chargeRow.ID ||
		chargeTransaction.Source.Type != stripe.BalanceTransactionSourceTypeCharge ||
		chargeTransaction.Status != stripe.BalanceTransactionStatusAvailable ||
		chargeTransaction.Amount != chargeRow.Amount || chargeTransaction.Currency != chargeRow.Currency ||
		chargeTransaction.Amount-chargeTransaction.Fee != chargeTransaction.Net || chargeTransaction.ExchangeRate != 0 {
		return nil, "", "", fmt.Errorf("%w: original Stripe Charge BalanceTransaction is not final", model.ErrAgentStripeAdjustmentBlocked)
	}
	paymentIntentID := ""
	if chargeRow.PaymentIntent != nil && chargeRow.PaymentIntent.ID != "" {
		paymentIntentID = chargeRow.PaymentIntent.ID
		intent, err := api.GetPaymentIntent(ctx, paymentIntentID)
		if err != nil {
			return nil, "", "", fmt.Errorf("retrieve Stripe PaymentIntent: %w", err)
		}
		if intent == nil || intent.ID != paymentIntentID || intent.Status != stripe.PaymentIntentStatusSucceeded ||
			intent.Livemode != config.Livemode || intent.LatestCharge == nil || intent.LatestCharge.ID != chargeRow.ID ||
			intent.Currency != chargeRow.Currency || intent.AmountReceived != chargeRow.Amount {
			return nil, "", "", fmt.Errorf("%w: Stripe PaymentIntent does not prove the Charge", model.ErrAgentStripeAdjustmentConflict)
		}
	}
	return chargeRow, paymentIntentID, chargeTransaction.ID, nil
}

func fetchStripeObjectBalanceTransactions(
	ctx context.Context,
	config stripeAdjustmentAuthorityConfig,
	objectID, objectType string,
	api stripeAdjustmentAuthorityAPI,
) ([]model.AuthoritativeStripeAdjustmentArtifact, error) {
	collection, err := api.ListBalanceTransactions(ctx, objectID)
	if err != nil {
		return nil, fmt.Errorf("list Stripe BalanceTransactions by source: %w", err)
	}
	if !collection.Complete {
		return nil, fmt.Errorf("%w: Stripe BalanceTransaction pagination is incomplete", model.ErrAgentStripeAdjustmentBlocked)
	}
	listed := collection.Rows
	if len(listed) > maximumStripeAdjustmentArtifacts {
		return nil, fmt.Errorf("%w: too many Stripe BalanceTransactions", model.ErrAgentStripeAdjustmentConflict)
	}
	ids := make([]string, 0, len(listed))
	seen := make(map[string]struct{}, len(listed))
	for _, summary := range listed {
		if summary == nil || !strings.HasPrefix(summary.ID, "txn_") {
			return nil, fmt.Errorf("%w: invalid Stripe BalanceTransaction list item", model.ErrAgentStripeAdjustmentConflict)
		}
		if _, duplicate := seen[summary.ID]; duplicate {
			return nil, fmt.Errorf("%w: duplicate Stripe BalanceTransaction list item", model.ErrAgentStripeAdjustmentConflict)
		}
		seen[summary.ID] = struct{}{}
		ids = append(ids, summary.ID)
	}
	sort.Strings(ids)
	artifacts := make([]model.AuthoritativeStripeAdjustmentArtifact, 0, len(ids))
	for _, id := range ids {
		transaction, err := api.GetBalanceTransaction(ctx, id)
		if err != nil {
			return nil, fmt.Errorf("retrieve Stripe adjustment BalanceTransaction: %w", err)
		}
		if transaction == nil || transaction.ID != id || transaction.Source == nil || transaction.Source.ID != objectID ||
			transaction.Status != stripe.BalanceTransactionStatusAvailable || transaction.ExchangeRate != 0 ||
			transaction.Amount-transaction.Fee != transaction.Net {
			return nil, fmt.Errorf("%w: Stripe BalanceTransaction is incomplete, converted, or pending", model.ErrAgentStripeAdjustmentBlocked)
		}
		expectedSource := stripe.BalanceTransactionSourceTypeRefund
		if objectType == model.AgentStripeAdjustmentObjectDispute {
			expectedSource = stripe.BalanceTransactionSourceTypeDispute
		}
		if transaction.Source.Type != expectedSource {
			return nil, fmt.Errorf("%w: Stripe BalanceTransaction source type is wrong", model.ErrAgentStripeAdjustmentConflict)
		}
		categoryAndTypeKnown := false
		if objectType == model.AgentStripeAdjustmentObjectRefund {
			categoryAndTypeKnown = (transaction.ReportingCategory == stripe.BalanceTransactionReportingCategoryRefund &&
				(transaction.Type == stripe.BalanceTransactionTypeRefund || transaction.Type == stripe.BalanceTransactionTypePaymentRefund)) ||
				(transaction.ReportingCategory == stripe.BalanceTransactionReportingCategoryRefundFailure &&
					transaction.Type == stripe.BalanceTransactionTypeRefundFailure)
		} else {
			categoryAndTypeKnown = (transaction.ReportingCategory == stripe.BalanceTransactionReportingCategoryDispute ||
				transaction.ReportingCategory == stripe.BalanceTransactionReportingCategoryDisputeReversal) &&
				transaction.Type == stripe.BalanceTransactionTypeAdjustment
		}
		if !categoryAndTypeKnown {
			return nil, fmt.Errorf("%w: Stripe BalanceTransaction type or reporting category is unsupported", model.ErrAgentStripeAdjustmentConflict)
		}
		feeDetails := make([]model.AuthoritativeStripeFeeDetail, 0, len(transaction.FeeDetails))
		for _, detail := range transaction.FeeDetails {
			if detail == nil {
				return nil, fmt.Errorf("%w: Stripe fee detail is nil", model.ErrAgentStripeAdjustmentConflict)
			}
			feeDetails = append(feeDetails, model.AuthoritativeStripeFeeDetail{
				AmountMinor: detail.Amount, Currency: strings.ToUpper(string(detail.Currency)),
				Type: detail.Type, Application: detail.Application,
			})
		}
		artifacts = append(artifacts, model.AuthoritativeStripeAdjustmentArtifact{
			BalanceTransactionID: transaction.ID, TransactionType: string(transaction.Type),
			ReportingCategory: string(transaction.ReportingCategory), SourceType: string(transaction.Source.Type),
			SourceID: transaction.Source.ID, Status: string(transaction.Status),
			Currency: strings.ToUpper(string(transaction.Currency)), AmountMinor: transaction.Amount,
			FeeMinor: transaction.Fee, NetMinor: transaction.Net, FeeDetails: feeDetails,
			Created: transaction.Created, AvailableOn: transaction.AvailableOn,
		})
	}
	return artifacts, nil
}

func requireStripeObjectReferencesInArtifactSet(references []string, artifacts []model.AuthoritativeStripeAdjustmentArtifact) error {
	set := make(map[string]struct{}, len(artifacts))
	for _, artifact := range artifacts {
		set[artifact.BalanceTransactionID] = struct{}{}
	}
	for _, reference := range references {
		if _, found := set[reference]; !found {
			return fmt.Errorf("%w: Stripe object reference is absent from source-filtered BalanceTransactions", model.ErrAgentStripeAdjustmentBlocked)
		}
	}
	return nil
}

func requireExactStripeObjectArtifactSet(references []string, artifacts []model.AuthoritativeStripeAdjustmentArtifact) error {
	if len(references) != len(artifacts) {
		return fmt.Errorf("%w: Stripe object and source-filtered BalanceTransaction sets differ", model.ErrAgentStripeAdjustmentBlocked)
	}
	return requireStripeObjectReferencesInArtifactSet(references, artifacts)
}

func stripeAdjustmentAuthorityConfigFromEnvironment(stripeKey string) (stripeAdjustmentAuthorityConfig, bool, error) {
	rawEnabled := strings.TrimSpace(os.Getenv(stripeAdjustmentAuthorityEnabledEnv))
	if rawEnabled == "" {
		return stripeAdjustmentAuthorityConfig{}, false, nil
	}
	enabled, err := strconv.ParseBool(rawEnabled)
	if err != nil {
		return stripeAdjustmentAuthorityConfig{}, false, fmt.Errorf("%s must be a boolean", stripeAdjustmentAuthorityEnabledEnv)
	}
	if !enabled {
		return stripeAdjustmentAuthorityConfig{}, false, nil
	}
	stripeKey = strings.TrimSpace(stripeKey)
	accountID := strings.TrimSpace(os.Getenv(stripeAdjustmentAuthorityAccountIDEnv))
	accountHeader := strings.TrimSpace(os.Getenv(stripeAdjustmentAuthorityAccountHeaderEnv))
	livemodeRaw := strings.TrimSpace(os.Getenv(stripeAdjustmentAuthorityLivemodeEnv))
	fixtureSHA := strings.ToLower(strings.TrimSpace(os.Getenv(stripeAdjustmentAuthorityFixtureSHAEnv)))
	if stripeKey == "" || !strings.HasPrefix(accountID, "acct_") ||
		accountHeader != "" || livemodeRaw == "" || !validStripeFixtureSHA(fixtureSHA) {
		return stripeAdjustmentAuthorityConfig{}, false, errors.New("Stripe adjustment authority requires API key, exact account/mode, and reviewed fixture SHA-256")
	}
	livemode, err := strconv.ParseBool(livemodeRaw)
	if err != nil {
		return stripeAdjustmentAuthorityConfig{}, false, fmt.Errorf("%s must be a boolean", stripeAdjustmentAuthorityLivemodeEnv)
	}
	keyLive := strings.HasPrefix(stripeKey, "sk_live_") || strings.HasPrefix(stripeKey, "rk_live_")
	keyTest := strings.HasPrefix(stripeKey, "sk_test_") || strings.HasPrefix(stripeKey, "rk_test_")
	if (!keyLive && !keyTest) || keyLive != livemode {
		return stripeAdjustmentAuthorityConfig{}, false, errors.New("Stripe API key mode does not match configured adjustment livemode")
	}
	interval, err := boundedAgentPaymentFeeEnvInt(stripeAdjustmentAuthorityIntervalEnv, int(defaultStripeAdjustmentAuthorityInterval/time.Second), 1, 3600)
	if err != nil {
		return stripeAdjustmentAuthorityConfig{}, false, err
	}
	timeout, err := boundedAgentPaymentFeeEnvInt(stripeAdjustmentAuthorityTimeoutEnv, int(defaultStripeAdjustmentAuthorityTimeout/time.Second), 1, 60)
	if err != nil {
		return stripeAdjustmentAuthorityConfig{}, false, err
	}
	if time.Duration(timeout)*time.Second+agentPaymentFeeLeaseSafetyMargin > maximumAgentPaymentFeeLease {
		return stripeAdjustmentAuthorityConfig{}, false, errors.New("Stripe adjustment timeout would create an unbounded lease")
	}
	batch, err := boundedAgentPaymentFeeEnvInt(stripeAdjustmentAuthorityBatchSizeEnv, defaultStripeAdjustmentAuthorityBatch, 1, 50)
	if err != nil {
		return stripeAdjustmentAuthorityConfig{}, false, err
	}
	return stripeAdjustmentAuthorityConfig{
		AccountID: accountID, Livemode: livemode, FixtureSHA256: fixtureSHA,
		Interval: time.Duration(interval) * time.Second, Timeout: time.Duration(timeout) * time.Second, BatchSize: batch,
	}, true, nil
}

func validStripeFixtureSHA(value string) bool {
	if len(value) != 64 {
		return false
	}
	for _, character := range value {
		if (character < '0' || character > '9') && (character < 'a' || character > 'f') {
			return false
		}
	}
	return true
}
