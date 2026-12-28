package service

import (
	"context"
	"errors"
	"fmt"
	"os"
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
	agentPaymentFeeWorkerEnabledEnv      = "RELAY_AGENT_STRIPE_FEE_RECONCILER_ENABLED"
	agentPaymentFeeWorkerIntervalEnv     = "RELAY_AGENT_STRIPE_FEE_RECONCILER_INTERVAL_SECONDS"
	agentPaymentFeeFetchTimeoutEnv       = "RELAY_AGENT_STRIPE_FEE_RECONCILER_TIMEOUT_SECONDS"
	agentPaymentFeeBatchSizeEnv          = "RELAY_AGENT_STRIPE_FEE_RECONCILER_BATCH_SIZE"
	defaultAgentPaymentFeeWorkerInterval = 5 * time.Second
	defaultAgentPaymentFeeFetchTimeout   = 20 * time.Second
	defaultAgentPaymentFeeBatchSize      = 25
	agentPaymentFeeLeaseSafetyMargin     = 15 * time.Second
	maximumAgentPaymentFeeLease          = time.Minute
)

var agentPaymentFeeWorkerOnce sync.Once

type agentPaymentFeeWorkerConfig struct {
	Interval     time.Duration
	FetchTimeout time.Duration
	BatchSize    int
}

type stripeSettlementEvidence struct {
	PaymentIntent      *stripe.PaymentIntent
	Charge             *stripe.Charge
	BalanceTransaction *stripe.BalanceTransaction
}

type stripeSettlementFetcher interface {
	FetchSettlement(ctx context.Context, providerPaymentReference string) (*stripeSettlementEvidence, error)
}

type stripeSettlementAPI interface {
	GetPaymentIntent(ctx context.Context, id string) (*stripe.PaymentIntent, error)
	GetCharge(ctx context.Context, id string) (*stripe.Charge, error)
	GetBalanceTransaction(ctx context.Context, id string) (*stripe.BalanceTransaction, error)
}

type stripeAdjustmentAPI interface {
	GetRefund(ctx context.Context, id string) (*stripe.Refund, error)
	GetDispute(ctx context.Context, id string) (*stripe.Dispute, error)
	GetBalanceTransaction(ctx context.Context, id string) (*stripe.BalanceTransaction, error)
}

type liveStripeSettlementAPI struct {
	key string
}

func (api *liveStripeSettlementAPI) GetPaymentIntent(ctx context.Context, id string) (*stripe.PaymentIntent, error) {
	params := &stripe.PaymentIntentParams{}
	params.Context = ctx
	client := paymentintent.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeSettlementAPI) GetCharge(ctx context.Context, id string) (*stripe.Charge, error) {
	params := &stripe.ChargeParams{}
	params.Context = ctx
	client := charge.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeSettlementAPI) GetBalanceTransaction(ctx context.Context, id string) (*stripe.BalanceTransaction, error) {
	params := &stripe.BalanceTransactionParams{}
	params.Context = ctx
	client := balancetransaction.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeSettlementAPI) GetRefund(ctx context.Context, id string) (*stripe.Refund, error) {
	params := &stripe.RefundParams{}
	params.Context = ctx
	client := refund.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

func (api *liveStripeSettlementAPI) GetDispute(ctx context.Context, id string) (*stripe.Dispute, error) {
	params := &stripe.DisputeParams{}
	params.Context = ctx
	client := dispute.Client{B: stripe.GetBackend(stripe.APIBackend), Key: api.key}
	return client.Get(id, params)
}

type liveStripeSettlementFetcher struct {
	api stripeSettlementAPI
}

func (fetcher *liveStripeSettlementFetcher) FetchSettlement(ctx context.Context, reference string) (*stripeSettlementEvidence, error) {
	if fetcher == nil || fetcher.api == nil {
		return nil, errors.New("Stripe settlement API is not configured")
	}
	reference = strings.TrimSpace(reference)
	evidence := &stripeSettlementEvidence{}
	var err error
	switch {
	case strings.HasPrefix(reference, "pi_"):
		evidence.PaymentIntent, err = fetcher.api.GetPaymentIntent(ctx, reference)
		if err != nil {
			return nil, fmt.Errorf("get Stripe PaymentIntent %s: %w", reference, err)
		}
		if evidence.PaymentIntent == nil || evidence.PaymentIntent.ID != reference || evidence.PaymentIntent.LatestCharge == nil ||
			!strings.HasPrefix(strings.TrimSpace(evidence.PaymentIntent.LatestCharge.ID), "ch_") {
			return nil, errors.New("Stripe PaymentIntent lacks a stable latest charge")
		}
		evidence.Charge, err = fetcher.api.GetCharge(ctx, evidence.PaymentIntent.LatestCharge.ID)
	case strings.HasPrefix(reference, "ch_"):
		evidence.Charge, err = fetcher.api.GetCharge(ctx, reference)
	default:
		return nil, errors.New("Stripe settlement requires a PaymentIntent or Charge reference")
	}
	if err != nil {
		return nil, fmt.Errorf("get Stripe Charge: %w", err)
	}
	if evidence.Charge == nil || !strings.HasPrefix(strings.TrimSpace(evidence.Charge.ID), "ch_") ||
		evidence.Charge.BalanceTransaction == nil || !strings.HasPrefix(strings.TrimSpace(evidence.Charge.BalanceTransaction.ID), "txn_") {
		return nil, errors.New("Stripe Charge lacks a stable balance transaction")
	}
	evidence.BalanceTransaction, err = fetcher.api.GetBalanceTransaction(ctx, evidence.Charge.BalanceTransaction.ID)
	if err != nil {
		return nil, fmt.Errorf("get Stripe BalanceTransaction: %w", err)
	}
	if evidence.BalanceTransaction == nil || evidence.BalanceTransaction.ID != evidence.Charge.BalanceTransaction.ID {
		return nil, errors.New("Stripe BalanceTransaction identity is invalid")
	}
	return evidence, nil
}

type agentPaymentFeeWorkerDependencies struct {
	Fetcher   stripeSettlementFetcher
	Claim     func(provider, workerID string, limit int, lease time.Duration) ([]*model.AgentPaymentReconciliation, error)
	Reconcile func(id int64, workerID string, attempts int, facts model.AuthoritativePaymentFeeReconciliation) error
	Retry     func(id int64, workerID string, attempts int, cause string) error

	ClaimAdjustments  func(workerID string, limit int, lease time.Duration) ([]*model.AgentPaymentAdjustment, error)
	PromoteAdjustment func(id int64, workerID string, attempts int) error
	RetryAdjustment   func(id int64, workerID string, attempts int, cause string) error

	AdjustmentAPI          stripeAdjustmentAPI
	ClaimAdjustmentNotices func(workerID string, limit int, lease time.Duration) ([]*model.AgentStripeAdjustmentNotice, error)
	ResolveNotice          func(id int64, workerID string, attempts int) error
	BlockNotice            func(id int64, workerID string, attempts int, reason string) error
	RetryNotice            func(id int64, workerID string, attempts int, cause string) error
}

// StartAgentPaymentFeeReconciliationWorker retrieves Stripe's immutable
// PaymentIntent -> Charge -> BalanceTransaction chain and freezes the balance
// transaction's actual gross, fee and net. Providers without an authoritative
// settlement importer stay pending.
func StartAgentPaymentFeeReconciliationWorker() {
	agentPaymentFeeWorkerOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		stripeKey := strings.TrimSpace(setting.StripeApiSecret)
		config, enabled, err := agentPaymentFeeWorkerConfigFromEnvironment(stripeKey)
		if err != nil {
			logger.LogError(context.Background(), fmt.Sprintf("agent payment fee worker disabled: %v", err))
			return
		}
		if !enabled {
			return
		}
		workerKey, err := common.GenerateRandomCharsKey(20)
		if err != nil {
			logger.LogError(context.Background(), "agent payment fee worker could not allocate a worker id")
			return
		}
		workerID := "relay-agent-fees-" + workerKey
		stripeAPI := &liveStripeSettlementAPI{key: stripeKey}
		dependencies := agentPaymentFeeWorkerDependencies{
			Fetcher:                &liveStripeSettlementFetcher{api: stripeAPI},
			Claim:                  model.ClaimAgentPaymentReconciliations,
			Reconcile:              model.ReconcileClaimedAgentPaymentFee,
			Retry:                  model.MarkAgentPaymentReconciliationRetry,
			ClaimAdjustments:       model.ClaimAgentPaymentAdjustments,
			PromoteAdjustment:      model.PromoteClaimedAgentPaymentAdjustment,
			RetryAdjustment:        model.MarkAgentPaymentAdjustmentRetry,
			AdjustmentAPI:          stripeAPI,
			ClaimAdjustmentNotices: model.ClaimAgentStripeAdjustmentNotices,
			ResolveNotice:          model.ResolveAgentStripeAdjustmentNotice,
			BlockNotice:            model.BlockAgentStripeAdjustmentNotice,
			RetryNotice:            model.MarkAgentStripeAdjustmentNoticeRetry,
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), "agent Stripe actual-fee reconciliation worker started")
			runStripeAgentPaymentFeeReconciliationOnce(context.Background(), config, workerID, dependencies)
			ticker := time.NewTicker(config.Interval)
			defer ticker.Stop()
			for range ticker.C {
				runStripeAgentPaymentFeeReconciliationOnce(context.Background(), config, workerID, dependencies)
			}
		})
	})
}

func runStripeAgentPaymentFeeReconciliationOnce(ctx context.Context, config agentPaymentFeeWorkerConfig, workerID string, dependencies agentPaymentFeeWorkerDependencies) {
	if ctx == nil || ctx.Err() != nil || strings.TrimSpace(workerID) == "" || dependencies.Fetcher == nil ||
		dependencies.Claim == nil || dependencies.Reconcile == nil || dependencies.Retry == nil {
		return
	}
	lease := config.FetchTimeout + agentPaymentFeeLeaseSafetyMargin
	rows, err := dependencies.Claim(model.PaymentProviderStripe, workerID, config.BatchSize, lease)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent Stripe fee claim failed: %v", err))
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		fetchCtx, cancel := context.WithTimeout(ctx, config.FetchTimeout)
		evidence, reconcileErr := dependencies.Fetcher.FetchSettlement(fetchCtx, row.ProviderPaymentReference)
		cancel()
		var facts model.AuthoritativePaymentFeeReconciliation
		if reconcileErr == nil {
			facts, reconcileErr = stripeBalanceTransactionReconciliation(row, evidence)
		}
		if reconcileErr == nil {
			reconcileErr = dependencies.Reconcile(row.ID, workerID, row.ReconcileAttempts, facts)
		}
		if reconcileErr == nil || errors.Is(reconcileErr, model.ErrAgentPaymentReconciliationLeaseLost) {
			continue
		}
		if retryErr := dependencies.Retry(row.ID, workerID, row.ReconcileAttempts, reconcileErr.Error()); retryErr != nil && !errors.Is(retryErr, model.ErrAgentPaymentReconciliationLeaseLost) {
			logger.LogError(ctx, fmt.Sprintf("agent Stripe fee retry update failed: id=%d error=%v", row.ID, retryErr))
		}
	}
	runAgentPaymentAdjustmentPromotionOnce(ctx, config, workerID, dependencies)
}

func stripeBalanceTransactionReconciliation(pending *model.AgentPaymentReconciliation, evidence *stripeSettlementEvidence) (model.AuthoritativePaymentFeeReconciliation, error) {
	if pending == nil || pending.PaymentProvider != model.PaymentProviderStripe ||
		pending.Status != model.AgentPaymentReconciliationStatusPendingFee || evidence == nil ||
		evidence.Charge == nil || evidence.BalanceTransaction == nil {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe settlement evidence is incomplete")
	}
	reference := strings.TrimSpace(pending.ProviderPaymentReference)
	charge := evidence.Charge
	transaction := evidence.BalanceTransaction
	if strings.HasPrefix(reference, "pi_") {
		intent := evidence.PaymentIntent
		if intent == nil || intent.ID != reference || intent.Status != stripe.PaymentIntentStatusSucceeded ||
			intent.LatestCharge == nil || intent.LatestCharge.ID != charge.ID || intent.Amount != charge.Amount ||
			intent.AmountReceived != intent.Amount || intent.Currency != charge.Currency {
			return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe PaymentIntent does not prove the staged charge")
		}
	} else if !strings.HasPrefix(reference, "ch_") || charge.ID != reference {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe provider payment reference does not match the charge")
	}
	if !charge.Paid || charge.Status != stripe.ChargeStatusSucceeded || charge.Amount <= 0 ||
		charge.BalanceTransaction == nil || charge.BalanceTransaction.ID != transaction.ID ||
		transaction.Type != stripe.BalanceTransactionTypeCharge || transaction.Amount != charge.Amount ||
		transaction.Currency != charge.Currency ||
		(transaction.Status != stripe.BalanceTransactionStatusPending && transaction.Status != stripe.BalanceTransactionStatusAvailable) {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe BalanceTransaction does not prove the exact successful charge")
	}
	if transaction.Source == nil || transaction.Source.ID != charge.ID ||
		(transaction.Source.Type != "" && transaction.Source.Type != stripe.BalanceTransactionSourceTypeCharge) {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe BalanceTransaction is not bound to the charge")
	}
	currency := strings.ToUpper(string(transaction.Currency))
	if currency != pending.Currency {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe statement currency does not match the staged payment")
	}
	providerGross, err := model.NewAuthoritativePaymentCompletionFromMinorUnits(
		model.PaymentProviderStripe, strconv.FormatInt(transaction.Amount, 10), currency, time.Time{}, pending.ProviderPaymentReference,
	)
	if err != nil || providerGross.GrossAmount != pending.ExpectedProviderGrossAmount() {
		return model.AuthoritativePaymentFeeReconciliation{}, errors.New("Stripe statement gross does not match the staged payment")
	}
	return model.NewAuthoritativePaymentFeeReconciliationFromMinorUnits(
		model.PaymentProviderStripe,
		pending.SourceOrderID,
		pending.ProviderPaymentReference,
		strconv.FormatInt(transaction.Amount, 10),
		strconv.FormatInt(transaction.Fee, 10),
		strconv.FormatInt(transaction.Net, 10),
		currency,
		"stripe:balance_transaction:"+transaction.ID,
	)
}

func runStripeAgentAdjustmentNoticesOnce(ctx context.Context, config agentPaymentFeeWorkerConfig, workerID string, dependencies agentPaymentFeeWorkerDependencies) {
	if dependencies.AdjustmentAPI == nil || dependencies.ClaimAdjustmentNotices == nil ||
		dependencies.ResolveNotice == nil || dependencies.BlockNotice == nil || dependencies.RetryNotice == nil {
		return
	}
	lease := config.FetchTimeout + agentPaymentFeeLeaseSafetyMargin
	rows, err := dependencies.ClaimAdjustmentNotices(workerID, config.BatchSize, lease)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent Stripe adjustment notice claim failed: %v", err))
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		fetchCtx, cancel := context.WithTimeout(ctx, config.FetchTimeout)
		blockReason, reconcileErr := reconcileStripeAdjustmentNotice(fetchCtx, row, dependencies.AdjustmentAPI)
		cancel()
		if reconcileErr == nil && blockReason == "" {
			reconcileErr = dependencies.ResolveNotice(row.ID, workerID, row.Attempts)
		} else if reconcileErr == nil {
			reconcileErr = dependencies.BlockNotice(row.ID, workerID, row.Attempts, blockReason)
		}
		if reconcileErr == nil || errors.Is(reconcileErr, model.ErrAgentStripeAdjustmentNoticeLeaseLost) {
			continue
		}
		if retryErr := dependencies.RetryNotice(row.ID, workerID, row.Attempts, reconcileErr.Error()); retryErr != nil &&
			!errors.Is(retryErr, model.ErrAgentStripeAdjustmentNoticeLeaseLost) {
			logger.LogError(ctx, fmt.Sprintf("agent Stripe adjustment notice retry update failed: id=%d error=%v", row.ID, retryErr))
		}
	}
}

// reconcileStripeAdjustmentNotice never accepts monetary fields from the
// webhook. Refund and dispute facts are fetched from their provider API
// objects and BalanceTransactions. Financially active notices are durably
// blocked because v1 cannot publish their later restoration safely.
func reconcileStripeAdjustmentNotice(ctx context.Context, notice *model.AgentStripeAdjustmentNotice, api stripeAdjustmentAPI) (string, error) {
	if notice == nil || api == nil {
		return "", errors.New("Stripe adjustment notice dependencies are invalid")
	}
	switch notice.ObjectType {
	case model.AgentStripeAdjustmentObjectRefund:
		stripeRefund, err := api.GetRefund(ctx, notice.ObjectID)
		if err != nil {
			return "", fmt.Errorf("get Stripe Refund %s: %w", notice.ObjectID, err)
		}
		if stripeRefund == nil || stripeRefund.ID != notice.ObjectID {
			return "", errors.New("Stripe Refund identity is invalid")
		}
		if stripeRefund.Status != stripe.RefundStatusSucceeded && stripeRefund.Status != stripe.RefundStatusFailed &&
			stripeRefund.Status != stripe.RefundStatusCanceled {
			return "", errors.New("Stripe Refund is not terminal")
		}
		if stripeRefund.Charge == nil || !strings.HasPrefix(stripeRefund.Charge.ID, "ch_") ||
			stripeRefund.BalanceTransaction == nil || !strings.HasPrefix(stripeRefund.BalanceTransaction.ID, "txn_") {
			return "", errors.New("Stripe Refund lacks immutable charge or balance transaction references")
		}
		transaction, err := api.GetBalanceTransaction(ctx, stripeRefund.BalanceTransaction.ID)
		if err != nil {
			return "", fmt.Errorf("get Stripe refund BalanceTransaction: %w", err)
		}
		if transaction == nil || transaction.ID != stripeRefund.BalanceTransaction.ID ||
			transaction.Type != stripe.BalanceTransactionTypeRefund || transaction.Source == nil ||
			transaction.Source.ID != stripeRefund.ID || transaction.Source.Type != stripe.BalanceTransactionSourceTypeRefund ||
			transaction.Amount >= 0 || transaction.Fee > 0 || transaction.Net >= 0 ||
			transaction.Amount-transaction.Fee != transaction.Net || -transaction.Amount != stripeRefund.Amount ||
			transaction.Currency != stripeRefund.Currency || transaction.ExchangeRate != 0 ||
			(transaction.Status != stripe.BalanceTransactionStatusPending && transaction.Status != stripe.BalanceTransactionStatusAvailable) {
			return "", errors.New("Stripe Refund BalanceTransaction does not prove an exact same-currency reversal")
		}
		if transaction.Created <= 0 {
			return "", errors.New("Stripe Refund BalanceTransaction timestamp is invalid")
		}
		if stripeRefund.Status == stripe.RefundStatusSucceeded {
			return "Stripe refund accounting is blocked because a later refund failure can restore funds and v1 has no correction protocol", nil
		}
		if stripeRefund.FailureBalanceTransaction == nil || !strings.HasPrefix(stripeRefund.FailureBalanceTransaction.ID, "txn_") {
			return "", errors.New("failed or canceled Stripe Refund lacks its failure balance transaction")
		}
		failure, err := api.GetBalanceTransaction(ctx, stripeRefund.FailureBalanceTransaction.ID)
		if err != nil {
			return "", fmt.Errorf("get Stripe refund failure BalanceTransaction: %w", err)
		}
		if failure == nil || failure.ID != stripeRefund.FailureBalanceTransaction.ID ||
			failure.Type != stripe.BalanceTransactionTypeRefundFailure || failure.Source == nil ||
			failure.Source.ID != stripeRefund.ID || failure.Source.Type != stripe.BalanceTransactionSourceTypeRefund ||
			failure.Currency != transaction.Currency || failure.ExchangeRate != 0 ||
			failure.Amount <= 0 || failure.Net <= 0 || failure.Amount+transaction.Amount != 0 ||
			failure.Fee+transaction.Fee != 0 || failure.Net+transaction.Net != 0 ||
			(failure.Status != stripe.BalanceTransactionStatusPending && failure.Status != stripe.BalanceTransactionStatusAvailable) {
			return "", errors.New("Stripe refund failure BalanceTransaction does not exactly reverse the refund")
		}
		return "", nil

	case model.AgentStripeAdjustmentObjectDispute:
		stripeDispute, err := api.GetDispute(ctx, notice.ObjectID)
		if err != nil {
			return "", fmt.Errorf("get Stripe Dispute %s: %w", notice.ObjectID, err)
		}
		if stripeDispute == nil || stripeDispute.ID != notice.ObjectID || stripeDispute.Charge == nil ||
			!strings.HasPrefix(stripeDispute.Charge.ID, "ch_") {
			return "", errors.New("Stripe Dispute identity is invalid")
		}
		for _, reference := range stripeDispute.BalanceTransactions {
			if reference == nil || !strings.HasPrefix(reference.ID, "txn_") {
				return "", errors.New("Stripe Dispute has an invalid balance transaction reference")
			}
			transaction, err := api.GetBalanceTransaction(ctx, reference.ID)
			if err != nil {
				return "", fmt.Errorf("get Stripe dispute BalanceTransaction: %w", err)
			}
			if transaction == nil || transaction.ID != reference.ID || transaction.Source == nil ||
				transaction.Source.ID != stripeDispute.ID || transaction.Source.Type != stripe.BalanceTransactionSourceTypeDispute {
				return "", errors.New("Stripe Dispute BalanceTransaction identity is invalid")
			}
		}
		return "Stripe dispute accounting is blocked until withdrawal and reinstatement corrections have a finalized source protocol", nil
	default:
		return "", errors.New("Stripe adjustment notice type is invalid")
	}
}

func runAgentPaymentAdjustmentPromotionOnce(ctx context.Context, config agentPaymentFeeWorkerConfig, workerID string, dependencies agentPaymentFeeWorkerDependencies) {
	if dependencies.ClaimAdjustments == nil || dependencies.PromoteAdjustment == nil || dependencies.RetryAdjustment == nil {
		return
	}
	lease := config.FetchTimeout + agentPaymentFeeLeaseSafetyMargin
	rows, err := dependencies.ClaimAdjustments(workerID, config.BatchSize, lease)
	if err != nil {
		logger.LogError(ctx, fmt.Sprintf("agent payment adjustment claim failed: %v", err))
		return
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		promoteErr := dependencies.PromoteAdjustment(row.ID, workerID, row.Attempts)
		if promoteErr == nil || errors.Is(promoteErr, model.ErrAgentPaymentAdjustmentLeaseLost) {
			continue
		}
		if retryErr := dependencies.RetryAdjustment(row.ID, workerID, row.Attempts, promoteErr.Error()); retryErr != nil && !errors.Is(retryErr, model.ErrAgentPaymentAdjustmentLeaseLost) {
			logger.LogError(ctx, fmt.Sprintf("agent payment adjustment retry update failed: id=%d error=%v", row.ID, retryErr))
		}
	}
}

func agentPaymentFeeWorkerConfigFromEnvironment(stripeKey string) (agentPaymentFeeWorkerConfig, bool, error) {
	stripeKey = strings.TrimSpace(stripeKey)
	explicitEnabled := strings.TrimSpace(os.Getenv(agentPaymentFeeWorkerEnabledEnv))
	enabled := stripeKey != ""
	if explicitEnabled != "" {
		parsed, err := strconv.ParseBool(explicitEnabled)
		if err != nil {
			return agentPaymentFeeWorkerConfig{}, false, fmt.Errorf("%s must be a boolean", agentPaymentFeeWorkerEnabledEnv)
		}
		enabled = parsed
	}
	if !enabled {
		return agentPaymentFeeWorkerConfig{}, false, nil
	}
	if stripeKey == "" {
		return agentPaymentFeeWorkerConfig{}, false, errors.New("Stripe API secret is required when fee reconciliation is enabled")
	}
	intervalSeconds, err := boundedAgentPaymentFeeEnvInt(agentPaymentFeeWorkerIntervalEnv, int(defaultAgentPaymentFeeWorkerInterval/time.Second), 1, 3600)
	if err != nil {
		return agentPaymentFeeWorkerConfig{}, false, err
	}
	fetchSeconds, err := boundedAgentPaymentFeeEnvInt(agentPaymentFeeFetchTimeoutEnv, int(defaultAgentPaymentFeeFetchTimeout/time.Second), 1, 60)
	if err != nil {
		return agentPaymentFeeWorkerConfig{}, false, err
	}
	fetchTimeout := time.Duration(fetchSeconds) * time.Second
	if fetchTimeout+agentPaymentFeeLeaseSafetyMargin > maximumAgentPaymentFeeLease {
		return agentPaymentFeeWorkerConfig{}, false, errors.New("agent payment fee fetch timeout would create an unbounded lease")
	}
	batchSize, err := boundedAgentPaymentFeeEnvInt(agentPaymentFeeBatchSizeEnv, defaultAgentPaymentFeeBatchSize, 1, 50)
	if err != nil {
		return agentPaymentFeeWorkerConfig{}, false, err
	}
	return agentPaymentFeeWorkerConfig{Interval: time.Duration(intervalSeconds) * time.Second, FetchTimeout: fetchTimeout, BatchSize: batchSize}, true, nil
}

func boundedAgentPaymentFeeEnvInt(name string, defaultValue, minimum, maximum int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return defaultValue, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < minimum || value > maximum {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", name, minimum, maximum)
	}
	return value, nil
}
