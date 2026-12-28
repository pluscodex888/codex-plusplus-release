package model

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/userlevel"
	"gorm.io/gorm"
)

type UserLevelBatch struct {
	Timezone         string `json:"timezone" gorm:"type:varchar(40)"`
	WindowStart      int64  `json:"window_start"`
	WindowEnd        int64  `json:"window_end"`
	SevenDayStart    int64  `json:"seven_day_start"`
	FrozenAt         int64  `json:"frozen_at"`
	BusinessDate     string `json:"business_date" gorm:"type:char(10);primaryKey"`
	ComputedAt       int64  `json:"computed_at"`
	PoolSize         int    `json:"pro20x_pool_size"`
	EligibleUsers    int    `json:"total_eligible_users"`
	InputVersion     string `json:"input_version" gorm:"type:varchar(64)"`
	InputDigest      string `json:"input_digest" gorm:"type:char(64)"`
	PoolDigest       string `json:"pool_digest" gorm:"type:char(64)"`
	ExcludedPayments int    `json:"excluded_non_cny_payments"`
}

type UserLevelSnapshot struct {
	BusinessDate           string `json:"business_date" gorm:"type:char(10);primaryKey;index:idx_user_level_rank,priority:1"`
	UserID                 int    `json:"user_id" gorm:"primaryKey;autoIncrement:false"`
	Level                  string `json:"level" gorm:"type:char(1);index"`
	Rank                   int    `json:"rank_position" gorm:"column:rank_position;index:idx_user_level_rank,priority:2"`
	Score                  int    `json:"total_score"`
	DailyRank              int    `json:"daily_rank"`
	SevenDayRank           int    `json:"seven_day_rank"`
	DailyScore             int    `json:"daily_score"`
	SevenDayScore          int    `json:"seven_day_score"`
	RechargeScore          int    `json:"recharge_score"`
	HistoricalRechargeRank int    `json:"historical_recharge_rank"`
	DailyConsumption       int64  `json:"daily_consumption"`
	SevenDayConsumption    int64  `json:"seven_day_consumption"`
	PaidCNYCents           int64  `json:"recharge_paid_cny_cents"`
	HistoricalPaidCNYCents int64  `json:"historical_recharge_paid_cny_cents"`
}

type UserLevelView struct {
	UserLevelSnapshot
	ComputedAt     int64  `json:"computed_at"`
	PoolSize       int    `json:"pro20x_pool_size"`
	Stale          bool   `json:"stale"`
	Expired        bool   `json:"expired"`
	InputVersion   string `json:"input_version"`
	ManualOverride string `json:"manual_override,omitempty"`
}

const (
	RoutingLevelAuto = ""
	RoutingLevelA    = "A"
	RoutingLevelC    = "C"
	RoutingLevelD    = "D"
)

func NormalizeRoutingLevelOverride(level string) (string, error) {
	level = strings.ToUpper(strings.TrimSpace(level))
	switch level {
	case RoutingLevelAuto, RoutingLevelA, RoutingLevelC, RoutingLevelD:
		return level, nil
	default:
		return "", errors.New("invalid routing level override")
	}
}

func routingLevelOverride(user *User) string {
	if user == nil {
		return RoutingLevelAuto
	}
	level, err := NormalizeRoutingLevelOverride(user.GetSetting().RoutingLevelOverride)
	if err != nil {
		return RoutingLevelAuto
	}
	return level
}

func loadRoutingLevelOverride(userID int) (string, error) {
	if userID <= 0 || DB == nil {
		return RoutingLevelAuto, nil
	}
	var user User
	if err := DB.Select("id", "setting").First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return RoutingLevelAuto, nil
		}
		return RoutingLevelAuto, err
	}
	return routingLevelOverride(&user), nil
}

// SetRoutingLevelOverrideWithTx updates only the user setting JSON so existing
// clients and unrelated settings remain intact.
func SetRoutingLevelOverrideWithTx(tx *gorm.DB, userID int, level string) error {
	normalized, err := NormalizeRoutingLevelOverride(level)
	if err != nil {
		return err
	}
	var user User
	if err := tx.Select("id", "setting").First(&user, userID).Error; err != nil {
		return err
	}
	settings := user.GetSetting()
	settings.RoutingLevelOverride = normalized
	user.SetSetting(settings)
	return tx.Model(&User{}).Where("id = ?", userID).Update("setting", user.Setting).Error
}

// PaidUserLevelCents reads cash payment principal, never credited quota or gifts.
// Currency evidence is mandatory; unknown foreign conversions are diagnostic exclusions.
func PaidUserLevelCents(order TopUp) (int64, bool, error) {
	if order.Status != common.TopUpStatusSuccess {
		return 0, false, nil
	}
	cash := false
	for _, provider := range cashTopUpPaymentProviders {
		if order.PaymentProvider == provider {
			cash = true
			break
		}
	}
	if !cash {
		return 0, false, nil
	}
	if order.PaidCNYAmount != nil {
		cents, err := userlevel.CNYCents(*order.PaidCNYAmount)
		return cents, false, err
	}
	if order.PaidAmount == nil {
		return 0, true, nil
	}
	if !strings.EqualFold(strings.TrimSpace(order.PaidCurrency), "CNY") {
		return 0, true, nil
	}
	cents, err := userlevel.CNYCents(*order.PaidAmount)
	return cents, false, err
}

func LoadUserLevelInputs(ctx context.Context, db *gorm.DB, start, end time.Time) ([]userlevel.Input, int, error) {
	inputs := map[int]*userlevel.Input{}
	var users []User
	if err := db.WithContext(ctx).Select("id").Where("status = ?", common.UserStatusEnabled).Find(&users).Error; err != nil {
		return nil, 0, err
	}
	for _, user := range users {
		inputs[user.Id] = &userlevel.Input{UserID: user.Id}
	}
	// Use the idempotent settled-event ledger, bucketed by actual posting time.
	// Later callbacks enter their posting day, never rewrite a published day.
	var events []RetentionUsageEvent
	if err := db.WithContext(ctx).Where("created_at >= ? AND created_at < ?", end.AddDate(0, 0, -7).Unix(), end.Unix()).Find(&events).Error; err != nil {
		return nil, 0, err
	}
	for _, event := range events {
		input := inputs[event.UserID]
		if input == nil {
			continue
		}
		if event.QuotaDelta > 0 && input.SevenDayConsumption > math.MaxInt64-event.QuotaDelta || event.QuotaDelta < 0 && input.SevenDayConsumption < math.MinInt64-event.QuotaDelta {
			return nil, 0, errors.New("user level consumption overflow")
		}
		input.SevenDayConsumption += event.QuotaDelta
		if event.CreatedAt >= start.Unix() {
			input.DailyConsumption += event.QuotaDelta
		}
	}
	for _, input := range inputs {
		if input.DailyConsumption < 0 {
			input.DailyConsumption = 0
		}
		if input.SevenDayConsumption < 0 {
			input.SevenDayConsumption = 0
		}
	}
	// Read the settled cash ledger once through the business-day boundary. The
	// same frozen rows provide today's recharge score and the all-time recharge
	// total used by the zero-score fallback.
	var orders []TopUp
	if err := db.WithContext(ctx).
		Select("user_id, complete_time, status, payment_provider, paid_cny_amount, paid_amount, paid_currency").
		Where("complete_time > 0 AND complete_time < ? AND status = ? AND payment_provider IN ?", end.Unix(), common.TopUpStatusSuccess, cashTopUpPaymentProviders).
		Find(&orders).Error; err != nil {
		return nil, 0, err
	}
	excluded := 0
	for _, order := range orders {
		input := inputs[order.UserId]
		if input == nil {
			continue
		}
		cents, unknown, err := PaidUserLevelCents(order)
		if err != nil {
			return nil, 0, err
		}
		if unknown {
			if order.CompleteTime >= start.Unix() {
				excluded++
			}
			continue
		}
		if cents > math.MaxInt64-input.HistoricalPaidCNYCents {
			return nil, 0, errors.New("user level recharge overflow")
		}
		input.HistoricalPaidCNYCents += cents
		if order.CompleteTime >= start.Unix() {
			if cents > math.MaxInt64-input.PaidCNYCents {
				return nil, 0, errors.New("user level recharge overflow")
			}
			input.PaidCNYCents += cents
		}
	}
	result := make([]userlevel.Input, 0, len(inputs))
	for _, input := range inputs {
		result = append(result, *input)
	}
	return result, excluded, nil
}

func SaveUserLevelBatch(ctx context.Context, db *gorm.DB, batch UserLevelBatch, entries []userlevel.Entry) error {
	return db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// A completed daily snapshot is immutable. Unique business date also fences racing writers.
		var previous UserLevelBatch
		err := tx.Where("business_date = ?", batch.BusinessDate).First(&previous).Error
		if err == nil {
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&batch).Error; err != nil {
			return err
		}
		rows := make([]UserLevelSnapshot, 0, len(entries))
		for _, e := range entries {
			rows = append(rows, UserLevelSnapshot{BusinessDate: batch.BusinessDate, UserID: e.UserID, Level: e.Level, Rank: e.Rank, Score: e.Score, DailyRank: e.DailyRank, SevenDayRank: e.SevenDayRank, DailyScore: e.DailyScore, SevenDayScore: e.SevenDayScore, RechargeScore: e.RechargeScore, HistoricalRechargeRank: e.HistoricalRechargeRank, DailyConsumption: e.DailyConsumption, SevenDayConsumption: e.SevenDayConsumption, PaidCNYCents: e.PaidCNYCents, HistoricalPaidCNYCents: e.HistoricalPaidCNYCents})
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.CreateInBatches(rows, 50).Error
	})
}

func LatestUserLevelBatch(db *gorm.DB) (*UserLevelBatch, error) {
	var batch UserLevelBatch
	err := db.Order("business_date DESC").First(&batch).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &batch, err
}

func UserLevelFreshness(batch *UserLevelBatch, now time.Time) (stale, expired bool) {
	_, day, _ := userlevel.Window(now)
	if batch == nil {
		return true, true
	}
	expired = batch.ComputedAt <= 0 || batch.ComputedAt > now.Unix()+60 || now.Unix()-batch.ComputedAt > 26*3600
	return expired || batch.BusinessDate < day.Format("2006-01-02"), expired
}

func AttachUserLevels(users []*User) error {
	batch, err := LatestUserLevelBatch(DB)
	if err != nil {
		return err
	}
	stale, expired := UserLevelFreshness(batch, time.Now())
	ids := make([]int, 0, len(users))
	for _, user := range users {
		ids = append(ids, user.Id)
		override := routingLevelOverride(user)
		user.RoutingLevel = &UserLevelView{UserLevelSnapshot: UserLevelSnapshot{UserID: user.Id, Level: "A"}, Stale: stale, Expired: expired, ManualOverride: override}
		if override != RoutingLevelAuto {
			user.RoutingLevel.Level = override
			user.RoutingLevel.Stale = false
			user.RoutingLevel.Expired = false
		}
		if batch != nil {
			user.RoutingLevel.BusinessDate = batch.BusinessDate
			user.RoutingLevel.ComputedAt = batch.ComputedAt
			user.RoutingLevel.PoolSize = batch.PoolSize
			user.RoutingLevel.InputVersion = batch.InputVersion
		}
	}
	if batch == nil || len(ids) == 0 {
		return nil
	}
	var rows []UserLevelSnapshot
	if err := DB.Where("business_date = ? AND user_id IN ?", batch.BusinessDate, ids).Find(&rows).Error; err != nil {
		return err
	}
	byID := make(map[int]UserLevelSnapshot, len(rows))
	for _, row := range rows {
		byID[row.UserID] = row
	}
	for _, user := range users {
		if row, ok := byID[user.Id]; ok {
			user.RoutingLevel.UserLevelSnapshot = row
		}
		if user.RoutingLevel.ManualOverride != RoutingLevelAuto {
			user.RoutingLevel.Level = user.RoutingLevel.ManualOverride
			user.RoutingLevel.Stale = false
			user.RoutingLevel.Expired = false
		} else if expired || user.RoutingLevel.Level != "C" && user.RoutingLevel.Level != "D" {
			user.RoutingLevel.Level = "A"
		}
	}
	return nil
}

// CurrentUserRoutingLevel returns the latest non-expired effective level for
// request forwarding. Missing or expired snapshots deliberately degrade to A.
func CurrentUserRoutingLevel(userID int) (string, bool, error) {
	if userID <= 0 || DB == nil {
		return "A", true, nil
	}
	override, err := loadRoutingLevelOverride(userID)
	if err != nil {
		return "A", true, err
	}
	if override != RoutingLevelAuto {
		return override, false, nil
	}
	batch, err := LatestUserLevelBatch(DB)
	if err != nil {
		return "A", true, err
	}
	stale, expired := UserLevelFreshness(batch, time.Now())
	if batch == nil || expired {
		return "A", stale || expired, nil
	}
	var row UserLevelSnapshot
	err = DB.Where("business_date = ? AND user_id = ?", batch.BusinessDate, userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "A", stale, nil
	}
	if err != nil {
		return "A", stale, err
	}
	if row.Level != "C" && row.Level != "D" {
		row.Level = "A"
	}
	return row.Level, stale, nil
}

// CurrentUserRoutingView returns the complete trusted snapshot metadata used
// when New API forwards a request to an internal CLI Proxy.
func CurrentUserRoutingView(userID int) (*UserLevelView, error) {
	view := &UserLevelView{UserLevelSnapshot: UserLevelSnapshot{UserID: userID, Level: "A"}}
	if userID <= 0 || DB == nil {
		view.Stale, view.Expired = true, true
		return view, nil
	}
	override, err := loadRoutingLevelOverride(userID)
	if err != nil {
		return view, err
	}
	view.ManualOverride = override
	batch, err := LatestUserLevelBatch(DB)
	if err != nil {
		return view, err
	}
	view.Stale, view.Expired = UserLevelFreshness(batch, time.Now())
	if batch == nil {
		if override != RoutingLevelAuto {
			view.Level = override
			view.Stale, view.Expired = false, false
		}
		return view, nil
	}
	view.BusinessDate, view.ComputedAt, view.PoolSize, view.InputVersion = batch.BusinessDate, batch.ComputedAt, batch.PoolSize, batch.InputVersion
	var row UserLevelSnapshot
	err = DB.Where("business_date = ? AND user_id = ?", batch.BusinessDate, userID).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if override != RoutingLevelAuto {
			view.Level = override
			view.Stale, view.Expired = false, false
		}
		return view, nil
	}
	if err != nil {
		return view, err
	}
	view.UserLevelSnapshot = row
	if override != RoutingLevelAuto {
		view.Level = override
		view.Stale, view.Expired = false, false
		return view, nil
	}
	if view.Level != "A" && view.Level != "C" && view.Level != "D" {
		common.SysError("unknown_user_level_fallback")
	}
	if view.Expired || view.Level != "C" && view.Level != "D" {
		view.Level = "A"
	}
	return view, nil
}

func filterUserLevel(query *gorm.DB, level string) (*gorm.DB, error) {
	if level == "" {
		return query, nil
	}
	if level != "A" && level != "C" && level != "D" {
		return nil, errors.New("invalid user level")
	}
	manualA := `%` + `"routing_level_override":"A"` + `%`
	manualC := `%` + `"routing_level_override":"C"` + `%`
	manualD := `%` + `"routing_level_override":"D"` + `%`
	batch, err := LatestUserLevelBatch(query.Session(&gorm.Session{NewDB: true}))
	if err != nil {
		return nil, err
	}
	_, expired := UserLevelFreshness(batch, time.Now())
	if expired {
		if level == "A" {
			return query.Where("(setting NOT LIKE ? AND setting NOT LIKE ?) OR setting LIKE ?", manualC, manualD, manualA), nil
		}
		pattern := manualC
		if level == "D" {
			pattern = manualD
		}
		return query.Where("setting LIKE ?", pattern), nil
	}
	sub := DB.Model(&UserLevelSnapshot{}).Select("user_id").Where("business_date = ?", batch.BusinessDate)
	if level == "A" {
		return query.Where("(id NOT IN (?) AND setting NOT LIKE ? AND setting NOT LIKE ?) OR setting LIKE ?", sub.Where("level IN ?", []string{"C", "D"}), manualC, manualD, manualA), nil
	}
	pattern := manualC
	if level == "D" {
		pattern = manualD
	}
	return query.Where("id IN (?) OR setting LIKE ?", sub.Where("level = ?", level), pattern), nil
}
