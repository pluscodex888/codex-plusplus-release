package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/userlevel"
	"gorm.io/gorm"
)

func BuildUserLevelSnapshot(ctx context.Context, date string) (result *model.UserLevelBatch, resultErr error) {
	started := time.Now()
	defer func() {
		if resultErr != nil {
			common.SysError(fmt.Sprintf("user_level_snapshot_failed date=%s duration_ms=%d reason=%s", date, time.Since(started).Milliseconds(), resultErr.Error()))
		}
	}()
	start, err := time.ParseInLocation("2006-01-02", date, userlevel.Shanghai)
	if err != nil {
		return nil, err
	}
	_, latestDay, _ := userlevel.Window(time.Now())
	if start.After(latestDay) {
		return nil, errors.New("user level business day has not closed")
	}
	var existing model.UserLevelBatch
	err = model.DB.WithContext(ctx).Where("business_date = ?", date).First(&existing).Error
	if err == nil {
		return &existing, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	frozen, err := model.FreezeUserLevelInputs(ctx, model.DB, start, eligibleUserLevelCards)
	if err != nil {
		common.SysError("user_level_snapshot_failed: " + err.Error())
		return nil, err
	}
	batch, entries, err := model.RankFrozenUserLevelInput(frozen)
	if err != nil {
		return nil, err
	}
	if err = model.SaveUserLevelBatch(ctx, model.DB, batch, entries); err != nil {
		return nil, err
	}
	if err = model.DB.WithContext(ctx).First(&batch, "business_date = ?", date).Error; err != nil {
		return nil, err
	}
	counts := map[string]int{"A": 0, "C": 0, "D": 0}
	for _, entry := range entries {
		counts[entry.Level]++
	}
	var totalInputs []userlevel.Input
	if common.Unmarshal([]byte(frozen.Inputs), &totalInputs) == nil {
		counts["A"] += len(totalInputs) - len(entries)
	}
	common.SysLog(fmt.Sprintf("user_level_distribution date=%s A=%d C=%d D=%d duration_ms=%d", date, counts["A"], counts["C"], counts["D"], time.Since(started).Milliseconds()))
	common.SysLog(fmt.Sprintf("user_level_snapshot_completed date=%s users=%d pool=%d excluded_payments=%d input_version=%s", date, batch.EligibleUsers, batch.PoolSize, batch.ExcludedPayments, batch.InputVersion))
	return &batch, nil
}
func eligibleUserLevelCards(ctx context.Context) ([]string, error) {
	cards, err := FetchPro20Observations(ctx)
	if err != nil {
		return nil, err
	}
	return filterEligibleUserLevelCards(cards), nil
}

func filterEligibleUserLevelCards(cards []Pro20QuotaObservation) []string {
	ids := make([]string, 0)
	seen := map[string]bool{}
	for _, card := range cards {
		plan := strings.ToLower(strings.TrimSpace(card.PlanType))
		if plan != "pro" && plan != "pro20x" {
			continue
		}
		if card.Disabled || card.Unavailable || !card.CredentialValid || card.TestCard || card.CardID == "" || seen[card.CardID] {
			continue
		}
		seen[card.CardID] = true
		ids = append(ids, card.CardID)
	}
	sort.Strings(ids)
	if len(ids) == 0 {
		common.SysError("pro20x_pool_empty")
	}
	return ids
}
