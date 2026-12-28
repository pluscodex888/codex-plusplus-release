package model

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var timedPoolZone = time.FixedZone("Asia/Shanghai", 8*3600)

// One daily session. Sold sessions retain their terms when the schedule changes.
type TimedPoolConfig struct {
	ID           int      `gorm:"primaryKey" json:"id"`
	Enabled      bool     `json:"enabled"`
	ScheduleMode string   `gorm:"size:16" json:"schedule_mode"`
	Weekdays     []int    `gorm:"serializer:json;type:text" json:"weekdays"`
	Dates        []string `gorm:"serializer:json;type:text" json:"dates"`
	StartMinute  int      `json:"start_minute"`
	EndMinute    int      `json:"end_minute"`
	Capacity     int      `json:"capacity"`
	PriceQuota   int      `json:"price_quota"`
	ChannelID    int      `json:"channel_id"`
}

type TimedPoolDay struct {
	Date         string `gorm:"primaryKey;size:10" json:"date"`
	StartsAt     int64  `json:"starts_at"`
	EndsAt       int64  `json:"ends_at"`
	AnnounceAt   int64  `gorm:"index" json:"announce_at"`
	Capacity     int    `json:"capacity"`
	Sold         int    `json:"sold"`
	Reserved     int    `json:"reserved"`
	PriceQuota   int    `json:"price_quota"`
	ChannelID    int    `json:"channel_id"`
	SalesEnabled bool   `json:"sales_enabled"`
	Override     bool   `json:"override"`
	Cancelled    bool   `json:"cancelled"`
}

type TimedPoolPass struct {
	ID          int    `gorm:"primaryKey" json:"id"`
	Date        string `gorm:"uniqueIndex:idx_timed_pool_buyer;size:10" json:"date"`
	UserID      int    `gorm:"uniqueIndex:idx_timed_pool_buyer" json:"user_id"`
	PriceQuota  int    `json:"price_quota"`
	PurchasedAt int64  `json:"purchased_at"`
}

func GetTimedPoolConfig() (TimedPoolConfig, error) {
	var config TimedPoolConfig
	err := DB.First(&config, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return TimedPoolConfig{ID: 1, ScheduleMode: "daily"}, nil
	}
	if config.ScheduleMode == "" {
		config.ScheduleMode = "daily"
	}
	return config, err
}

func SaveTimedPoolConfig(config TimedPoolConfig, now time.Time) error {
	config.ID = 1
	if config.Enabled && (config.StartMinute < 0 || config.StartMinute >= 1440 || config.EndMinute <= config.StartMinute || config.EndMinute > 1440 || config.Capacity < 1 || config.Capacity > 100000 || config.PriceQuota < 1 || config.PriceQuota > 2000000000 || TimedPoolAmountCents(config.PriceQuota) < 1 || config.ChannelID < 1) {
		return errors.New("valid same-day hours, capacity, price of at least CNY 0.01 and CLI channel are required")
	}
	if err := validateTimedPoolSchedule(&config); err != nil {
		return err
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			if err := tx.Save(&config).Error; err != nil {
				return err
			}
			return syncTimedPoolDays(tx, config, now)
		})
	})
}

func validateTimedPoolSchedule(config *TimedPoolConfig) error {
	if config.ScheduleMode == "" {
		config.ScheduleMode = "daily"
	}
	if config.ScheduleMode != "daily" && config.ScheduleMode != "weekly" && config.ScheduleMode != "dates" {
		return errors.New("请选择每天、按星期或指定日期")
	}
	if len(config.Weekdays) > 7 || len(config.Dates) > 366 {
		return errors.New("排期选项过多")
	}
	for _, weekday := range config.Weekdays {
		if weekday < 0 || weekday > 6 {
			return errors.New("星期必须在周日至周六之间")
		}
	}
	for _, date := range config.Dates {
		if _, err := time.ParseInLocation("2006-01-02", date, timedPoolZone); err != nil {
			return errors.New("请选择有效的开放日期")
		}
	}
	slices.Sort(config.Weekdays)
	config.Weekdays = slices.Compact(config.Weekdays)
	slices.Sort(config.Dates)
	config.Dates = slices.Compact(config.Dates)
	if config.Enabled && ((config.ScheduleMode == "weekly" && len(config.Weekdays) == 0) || (config.ScheduleMode == "dates" && len(config.Dates) == 0)) {
		return errors.New("请选择至少一个星期或开放日期")
	}
	return nil
}

// A database write lock serializes scheduling and per-day edits across workers,
// including SQLite. Purchases additionally use conditional updates on the day.
func lockTimedPoolSchedule(tx *gorm.DB) error {
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&TimedPoolConfig{ID: 1}).Error; err != nil {
		return err
	}
	return tx.Model(&TimedPoolConfig{}).Where("id = ?", 1).UpdateColumn("id", 1).Error
}

// Called at startup and each minute. Announcements use the immutable AnnounceAt
// timestamp, so restart cannot postpone a six-hour notice or publish duplicates.
func SyncTimedPoolDays(now time.Time) error {
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			var config TimedPoolConfig
			if err := tx.First(&config, 1).Error; err != nil {
				return err
			}
			return syncTimedPoolDays(tx, config, now)
		})
	})
}

func syncTimedPoolDays(tx *gorm.DB, config TimedPoolConfig, now time.Time) error {
	if err := expireTimedPoolOrders(tx, now); err != nil {
		return err
	}
	local := now.In(timedPoolZone)
	start := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, timedPoolZone)
	selected := map[string]bool{}
	for offset := 0; offset < 31; offset++ {
		day := start.AddDate(0, 0, offset)
		if config.ScheduleMode == "weekly" && !slices.Contains(config.Weekdays, int(day.Weekday())) {
			continue
		}
		if config.ScheduleMode == "dates" {
			continue
		}
		selected[day.Format("2006-01-02")] = true
	}
	if config.ScheduleMode == "dates" {
		for _, date := range config.Dates {
			if date >= start.Format("2006-01-02") {
				selected[date] = true
			}
		}
	}
	// Disable removed template dates; retain purchased terms and explicit overrides.
	var existing []TimedPoolDay
	if err := tx.Where("ends_at > ?", now.Unix()).Find(&existing).Error; err != nil {
		return err
	}
	for _, day := range existing {
		if config.Enabled && day.Override && !day.Cancelled && day.StartsAt > now.Unix() {
			if err := tx.Model(&TimedPoolDay{}).Where("date = ?", day.Date).Update("sales_enabled", true).Error; err != nil {
				return err
			}
		}
		if !config.Enabled || (!selected[day.Date] && !day.Override && day.StartsAt > now.Unix()) {
			if err := tx.Model(&TimedPoolDay{}).Where("date = ?", day.Date).Update("sales_enabled", false).Error; err != nil {
				return err
			}
		}
	}
	if !config.Enabled {
		return nil
	}
	for date := range selected {
		day, err := time.ParseInLocation("2006-01-02", date, timedPoolZone)
		if err != nil {
			return err
		}
		value := TimedPoolDay{Date: date, StartsAt: day.Add(time.Duration(config.StartMinute) * time.Minute).Unix(), EndsAt: day.Add(time.Duration(config.EndMinute) * time.Minute).Unix(), Capacity: config.Capacity, PriceQuota: config.PriceQuota, ChannelID: config.ChannelID, SalesEnabled: true}
		value.AnnounceAt = value.StartsAt - 6*3600
		if value.EndsAt <= now.Unix() {
			continue
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&value).Error; err != nil {
			return err
		}
		// A purchase increments Sold in its transaction before charging. This
		// conditional update cannot replace the terms of an already sold day.
		updates := map[string]interface{}{"starts_at": value.StartsAt, "ends_at": value.EndsAt, "announce_at": value.AnnounceAt, "capacity": value.Capacity, "price_quota": value.PriceQuota, "channel_id": value.ChannelID, "sales_enabled": true}
		if err := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold = 0 AND (reserved = 0 OR reserved IS NULL) AND starts_at > ? AND (override = ? OR override IS NULL) AND (cancelled = ? OR cancelled IS NULL)", date, now.Unix(), false, false).Updates(updates).Error; err != nil {
			return err
		}
	}
	return nil
}

// Cancelled rows are tombstones: the minute scheduler must not recreate them.
// Moving a date atomically cancels its old row and creates an explicit override.
func UpdateTimedPoolDay(date string, replacement *TimedPoolDay, now time.Time) error {
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			if err := expireTimedPoolOrders(tx, now); err != nil {
				return err
			}
			var old TimedPoolDay
			if err := tx.First(&old, "date = ?", date).Error; err != nil {
				// A manually selected date may not have a generated row yet (for
				// example while the schedule is disabled). Allow the admin edit to
				// create that future row instead of silently making the setting
				// unusable. Deletion still reports the missing date.
				if replacement == nil || !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				return createTimedPoolDayTx(tx, replacement, now)
			}
			if old.Sold > 0 || old.Reserved > 0 || old.StartsAt <= now.Unix() {
				return errors.New("已售出、待支付占位或已开始的场次不能修改或删除")
			}
			if replacement == nil {
				result := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold = 0", date).Updates(map[string]interface{}{"cancelled": true, "override": true, "sales_enabled": false})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return errors.New("场次已售出，请刷新")
				}
				return nil
			}
			value := *replacement
			day, err := time.ParseInLocation("2006-01-02", value.Date, timedPoolZone)
			if err != nil || value.StartsAt < day.Unix() || value.EndsAt > day.AddDate(0, 0, 1).Unix() || value.StartsAt <= now.Unix() || value.EndsAt <= value.StartsAt || value.Capacity < 1 || value.Capacity > 100000 || value.PriceQuota < 1 || value.PriceQuota > 2000000000 || TimedPoolAmountCents(value.PriceQuota) < 1 || value.ChannelID < 1 {
				return errors.New("请选择有效日期、当日时段、名额、价格和渠道")
			}
			var config TimedPoolConfig
			if err := tx.First(&config, 1).Error; err != nil {
				return err
			}
			value.Override, value.Cancelled, value.SalesEnabled, value.Sold, value.Reserved = true, false, config.Enabled, 0, 0
			value.AnnounceAt = value.StartsAt - 6*3600
			if date != value.Date {
				var target TimedPoolDay
				err := tx.First(&target, "date = ?", value.Date).Error
				if err == nil && !target.Cancelled {
					return errors.New("目标日期已有场次，请直接编辑该场次")
				}
				if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return err
				}
				result := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold = 0", date).Updates(map[string]interface{}{"cancelled": true, "override": true, "sales_enabled": false})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return errors.New("场次已售出，请刷新")
				}
				return tx.Save(&value).Error
			}
			result := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold = 0", date).Select("starts_at", "ends_at", "announce_at", "capacity", "price_quota", "channel_id", "override", "cancelled", "sales_enabled").Updates(&value)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return errors.New("场次已售出，请刷新")
			}
			return nil
		})
	})
}

func createTimedPoolDayTx(tx *gorm.DB, replacement *TimedPoolDay, now time.Time) error {
	if replacement == nil {
		return errors.New("场次不存在")
	}
	value := *replacement
	day, err := time.ParseInLocation("2006-01-02", value.Date, timedPoolZone)
	if err != nil || value.StartsAt < day.Unix() || value.EndsAt > day.AddDate(0, 0, 1).Unix() || value.StartsAt <= now.Unix() || value.EndsAt <= value.StartsAt || value.Capacity < 1 || value.Capacity > 100000 || value.PriceQuota < 1 || value.PriceQuota > 2000000000 || TimedPoolAmountCents(value.PriceQuota) < 1 || value.ChannelID < 1 {
		return errors.New("请选择有效日期、当日时段、名额、价格和渠道")
	}
	var config TimedPoolConfig
	if err := tx.First(&config, 1).Error; err != nil {
		return err
	}
	value.Override, value.Cancelled, value.SalesEnabled, value.Sold, value.Reserved = true, false, config.Enabled, 0, 0
	value.AnnounceAt = value.StartsAt - 6*3600
	return tx.Create(&value).Error
}

// DeleteTimedPoolDays cancels multiple future unsold sessions in one
// transaction. A cancelled row remains as a tombstone so the minute sync
// cannot recreate an accidentally deleted daily/weekly date.
func DeleteTimedPoolDays(dates []string, now time.Time) error {
	if len(dates) == 0 {
		return errors.New("请选择要删除的场次")
	}
	seen := make(map[string]struct{}, len(dates))
	clean := make([]string, 0, len(dates))
	for _, date := range dates {
		date = strings.TrimSpace(date)
		if _, err := time.ParseInLocation("2006-01-02", date, timedPoolZone); err != nil {
			return errors.New("请选择有效开放日期")
		}
		if _, ok := seen[date]; ok {
			continue
		}
		seen[date] = struct{}{}
		clean = append(clean, date)
	}
	return withDatabaseWriteRetry(func() error {
		return DB.Transaction(func(tx *gorm.DB) error {
			if err := lockTimedPoolSchedule(tx); err != nil {
				return err
			}
			if err := expireTimedPoolOrders(tx, now); err != nil {
				return err
			}
			for _, date := range clean {
				var day TimedPoolDay
				if err := tx.First(&day, "date = ?", date).Error; err != nil {
					return err
				}
				if day.Sold > 0 || day.Reserved > 0 || day.StartsAt <= now.Unix() {
					return errors.New("已售出、待支付占位或已开始的场次不能删除")
				}
				result := tx.Model(&TimedPoolDay{}).Where("date = ? AND sold = 0", date).Updates(map[string]interface{}{"cancelled": true, "override": true, "sales_enabled": false})
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return errors.New("场次已售出，请刷新")
				}
			}
			return nil
		})
	})
}

func TodayTimedPool(userID int, now time.Time) (*TimedPoolDay, *TimedPoolPass, error) {
	var day TimedPoolDay
	date := now.In(timedPoolZone).Format("2006-01-02")
	if err := DB.First(&day, "date = ?", date).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, nil
		}
		return nil, nil, err
	}
	var pass TimedPoolPass
	err := DB.Where("date = ? AND user_id = ?", date, userID).First(&pass).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &day, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &day, &pass, nil
}

// Future sessions are sold from midnight Beijing time on their own date,
// independently of the six-hour announcement and the pool's opening time.
func NextTimedPoolPurchaseAt(now time.Time) (int64, error) {
	config, err := GetTimedPoolConfig()
	if err != nil || !config.Enabled {
		return 0, err
	}
	var day TimedPoolDay
	err = DB.Where("date > ? AND sales_enabled = ? AND (cancelled = ? OR cancelled IS NULL) AND capacity > sold + COALESCE(reserved, 0)", now.In(timedPoolZone).Format("2006-01-02"), true, false).Order("date ASC").First(&day).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	date, err := time.ParseInLocation("2006-01-02", day.Date, timedPoolZone)
	if err != nil {
		return 0, err
	}
	return date.Unix(), nil
}

func ActiveTimedPoolPass(userID int, now time.Time) (*TimedPoolDay, error) {
	day, pass, err := TodayTimedPool(userID, now)
	if err != nil {
		return nil, err
	}
	if day == nil || pass == nil || now.Unix() < day.StartsAt || now.Unix() >= day.EndsAt {
		return nil, nil
	}
	return day, nil
}

func TimedPoolAnnouncements(now time.Time) ([]map[string]interface{}, error) {
	var days []TimedPoolDay
	if err := DB.Where("announce_at <= ? AND ends_at > ? AND (sales_enabled = ? OR sold > 0)", now.Unix(), now.Unix(), true).Order("starts_at ASC").Find(&days).Error; err != nil {
		return nil, err
	}
	items := make([]map[string]interface{}, 0, len(days))
	for _, day := range days {
		start, end := time.Unix(day.StartsAt, 0).In(timedPoolZone), time.Unix(day.EndsAt, 0).In(timedPoolZone)
		items = append(items, map[string]interface{}{"id": "timed-pool-" + day.Date, "content": fmt.Sprintf("包时卡池（北京时间）：%s 至 %s，限量 %d 份。请在钱包查看当日价格及购买；资格当日有效，逾期作废。", start.Format("01-02 15:04"), end.Format("15:04"), day.Capacity), "publishDate": time.Unix(day.AnnounceAt, 0).Format(time.RFC3339), "type": "ongoing"})
	}
	return items, nil
}
