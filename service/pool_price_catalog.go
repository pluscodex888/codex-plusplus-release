package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

const PoolPriceCatalogMaxModels = 512

var ErrPoolPriceCatalogModels = errors.New("models must contain 1 to 512 exact model IDs")

// PoolPriceRaw contains only exact configured entries. A nil field means
// unknown, not a default price. Explicit zero prices remain distinguishable.
type PoolPriceRaw struct {
	ModelRatio           *float64 `json:"model_ratio"`
	CompletionRatio      *float64 `json:"completion_ratio"`
	CacheRatio           *float64 `json:"cache_ratio"`
	CreateCacheRatio     *float64 `json:"create_cache_ratio"`
	ImageRatio           *float64 `json:"image_ratio"`
	AudioRatio           *float64 `json:"audio_ratio"`
	AudioCompletionRatio *float64 `json:"audio_completion_ratio"`
	ModelPrice           *float64 `json:"model_price"`
	BillingMode          *string  `json:"billing_mode"`
	BillingExpr          *string  `json:"billing_expr"`
}

type PoolModelPrice struct {
	Model             string       `json:"model"`
	BillingModel      string       `json:"billing_model"`
	PriceKnown        bool         `json:"price_known"`
	UnavailableReason string       `json:"unavailable_reason,omitempty"`
	BillingMode       string       `json:"billing_mode"`
	PriceType         string       `json:"price_type"`
	PriceRevision     string       `json:"price_revision"`
	Raw               PoolPriceRaw `json:"raw"`
}

// PoolPriceCatalogSnapshot describes model base configuration, not a user quote
// or settlement authorization. Group, reasoning and request-specific modifiers
// remain the responsibility of the existing billing path. PriceKnown does not
// certify missing nullable cache/image/audio fields.
type PoolPriceCatalogSnapshot struct {
	SchemaVersion int              `json:"schema_version"`
	Scope         string           `json:"scope"`
	Revision      string           `json:"revision"`
	ObservedAt    time.Time        `json:"observed_at"`
	ExpiresAt     time.Time        `json:"expires_at"`
	QuotaPerUnit  float64          `json:"quota_per_unit"`
	Models        []PoolModelPrice `json:"models"`
}

type poolPriceMaps struct {
	modelRatio, completionRatio, cacheRatio, createCacheRatio map[string]float64
	imageRatio, audioRatio, audioCompletionRatio, modelPrice  map[string]float64
	billingMode, billingExpr                                  map[string]string
	quotaPerUnit                                              float64
}

// GetPoolPriceCatalog performs no upstream requests, writes or billing. It
// deliberately bypasses getters that infer prices from names or missing keys.
func GetPoolPriceCatalog(models []string, now time.Time) (PoolPriceCatalogSnapshot, error) {
	// Administrative option updates hold this same lock. Only copy maps while
	// holding it; validation, expression compilation and hashing happen outside.
	common.OptionMapRWMutex.RLock()
	maps := poolPriceMaps{
		modelRatio: ratio_setting.GetModelRatioCopy(), completionRatio: ratio_setting.GetCompletionRatioCopy(),
		cacheRatio: ratio_setting.GetCacheRatioCopy(), createCacheRatio: ratio_setting.GetCreateCacheRatioCopy(),
		imageRatio: ratio_setting.GetImageRatioCopy(), audioRatio: ratio_setting.GetAudioRatioCopy(),
		audioCompletionRatio: ratio_setting.GetAudioCompletionRatioCopy(), modelPrice: ratio_setting.GetModelPriceCopy(),
		billingMode: billing_setting.GetBillingModeCopy(), billingExpr: billing_setting.GetBillingExprCopy(),
		quotaPerUnit: common.QuotaPerUnit,
	}
	common.OptionMapRWMutex.RUnlock()
	return buildPoolPriceCatalog(models, now, maps)
}

func buildPoolPriceCatalog(models []string, now time.Time, maps poolPriceMaps) (PoolPriceCatalogSnapshot, error) {
	if len(models) == 0 || len(models) > PoolPriceCatalogMaxModels {
		return PoolPriceCatalogSnapshot{}, ErrPoolPriceCatalogModels
	}
	names := make([]string, 0, len(models))
	seen := make(map[string]bool, len(models))
	for _, name := range models {
		if name == "" || len(name) > 256 || !utf8.ValidString(name) || strings.ContainsAny(name, "*?[]") ||
			strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
			return PoolPriceCatalogSnapshot{}, ErrPoolPriceCatalogModels
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if math.IsNaN(maps.quotaPerUnit) || math.IsInf(maps.quotaPerUnit, 0) || maps.quotaPerUnit <= 0 {
		return PoolPriceCatalogSnapshot{}, errors.New("invalid quota conversion configuration")
	}
	now = now.UTC().Truncate(time.Second)
	snapshot := PoolPriceCatalogSnapshot{SchemaVersion: 1, Scope: "model_base", ObservedAt: now,
		ExpiresAt: now.Add(10 * time.Minute), QuotaPerUnit: maps.quotaPerUnit, Models: make([]PoolModelPrice, 0, len(names))}
	for _, name := range names {
		item := PoolModelPrice{Model: name, BillingModel: name, BillingMode: billing_setting.BillingModeRatio, PriceType: "unknown"}
		invalid := false
		fields := []struct {
			values map[string]float64
			target **float64
		}{
			{maps.modelRatio, &item.Raw.ModelRatio}, {maps.completionRatio, &item.Raw.CompletionRatio},
			{maps.cacheRatio, &item.Raw.CacheRatio}, {maps.createCacheRatio, &item.Raw.CreateCacheRatio},
			{maps.imageRatio, &item.Raw.ImageRatio}, {maps.audioRatio, &item.Raw.AudioRatio},
			{maps.audioCompletionRatio, &item.Raw.AudioCompletionRatio}, {maps.modelPrice, &item.Raw.ModelPrice},
		}
		for _, field := range fields {
			if value, ok := field.values[name]; ok {
				if math.IsNaN(value) || math.IsInf(value, 0) {
					invalid = true
					continue
				}
				*field.target = &value
				invalid = invalid || value < 0
			}
		}
		if mode, ok := maps.billingMode[name]; ok {
			item.Raw.BillingMode = &mode
			item.BillingMode = mode
		}
		if expr, ok := maps.billingExpr[name]; ok {
			item.Raw.BillingExpr = &expr
		}
		switch {
		case invalid:
			item.UnavailableReason = "invalid_price_configuration"
		case item.BillingMode == billing_setting.BillingModeTieredExpr:
			item.PriceType = "expression"
			if item.Raw.BillingExpr == nil || strings.TrimSpace(*item.Raw.BillingExpr) == "" {
				item.UnavailableReason = "exact_billing_expression_missing"
			} else if _, err := billingexpr.CompileFromCache(*item.Raw.BillingExpr); err != nil {
				item.UnavailableReason = "invalid_billing_expression"
			} else {
				item.PriceKnown = true
			}
		case item.BillingMode != billing_setting.BillingModeRatio:
			item.UnavailableReason = "unsupported_billing_mode"
		case ratio_setting.FormatMatchingModelName(name) != name:
			// The ordinary price helper would rewrite this key. Reporting the raw
			// entry as its effective billing price would be misleading.
			item.UnavailableReason = "billing_model_requires_mapping"
		case item.Raw.ModelPrice != nil:
			item.PriceType, item.PriceKnown = "per_call", true
		case item.Raw.ModelRatio == nil:
			item.UnavailableReason = "exact_model_price_missing"
		case item.Raw.CompletionRatio == nil:
			item.PriceType, item.UnavailableReason = "token", "exact_completion_price_missing"
		default:
			item.PriceType, item.PriceKnown = "token", true
		}
		content, err := common.Marshal(struct {
			SchemaVersion int            `json:"schema_version"`
			Scope         string         `json:"scope"`
			QuotaPerUnit  float64        `json:"quota_per_unit"`
			Price         PoolModelPrice `json:"price"`
		}{snapshot.SchemaVersion, snapshot.Scope, snapshot.QuotaPerUnit, item})
		if err != nil {
			return PoolPriceCatalogSnapshot{}, err
		}
		digest := sha256.Sum256(content)
		item.PriceRevision = "sha256:" + hex.EncodeToString(digest[:])
		snapshot.Models = append(snapshot.Models, item)
	}
	content, err := common.Marshal(struct {
		SchemaVersion int              `json:"schema_version"`
		Scope         string           `json:"scope"`
		QuotaPerUnit  float64          `json:"quota_per_unit"`
		Models        []PoolModelPrice `json:"models"`
	}{snapshot.SchemaVersion, snapshot.Scope, snapshot.QuotaPerUnit, snapshot.Models})
	if err != nil {
		return PoolPriceCatalogSnapshot{}, err
	}
	digest := sha256.Sum256(content)
	snapshot.Revision = "sha256:" + hex.EncodeToString(digest[:])
	return snapshot, nil
}
