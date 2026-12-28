package model

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/samber/lo"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Ability struct {
	Group     string  `json:"group" gorm:"type:varchar(64);primaryKey;autoIncrement:false"`
	Model     string  `json:"model" gorm:"type:varchar(255);primaryKey;autoIncrement:false"`
	ChannelId int     `json:"channel_id" gorm:"primaryKey;autoIncrement:false;index"`
	Enabled   bool    `json:"enabled"`
	Priority  *int64  `json:"priority" gorm:"bigint;default:0;index"`
	Weight    uint    `json:"weight" gorm:"default:0;index"`
	Tag       *string `json:"tag" gorm:"index"`
}

type AbilityWithChannel struct {
	Ability
	ChannelType   int    `json:"channel_type"`
	ChannelModels string `json:"-"`
}

// ModelPoolCatalogEntry is the server-owned model directory projection. A
// model can be served by multiple pools; pool membership and ratios are
// metadata for routing/billing and must not be interpreted as permissions.
type ModelPoolCatalogEntry struct {
	Model        string
	Pools        []string
	PoolRatios   map[string]float64
	PoolEnabled  map[string]bool
	ChannelIDs   []int
	ChannelTypes []int
}

// DisabledInEveryPool reports whether a model is disabled by any configured
// card-pool switch. The client directory is the union of channel models minus
// disabled pool entries, so one explicit pool disable hides the model from all
// protocol model lists. An unpooled GPT model inherits the configured
// default-group multiplier; other unpooled models retain the neutral virtual
// pool multiplier.
func (entry ModelPoolCatalogEntry) DisabledInEveryPool() bool {
	if len(entry.Pools) == 0 {
		return false
	}
	for _, pool := range entry.Pools {
		if !entry.PoolEnabled[pool] {
			return true
		}
	}
	return false
}

// GetEnabledModelPoolCatalog returns the union of models configured on every
// enabled channel. It deliberately does not apply relay-pool model switches,
// token groups, or health auto-disable flags.
func GetEnabledModelPoolCatalog() ([]ModelPoolCatalogEntry, error) {
	return GetEnabledModelPoolCatalogContext(context.Background())
}

func GetEnabledModelPoolCatalogContext(ctx context.Context) ([]ModelPoolCatalogEntry, error) {
	// Channel.Models is the provider-owned model directory. Abilities add pool
	// membership and billing metadata, but a model with no pool entry must still
	// remain visible (and is billed with the default multiplier of 1).
	type aggregate struct {
		pools        map[string]struct{}
		poolRatios   map[string]float64
		poolEnabled  map[string]bool
		channelIDs   map[int]struct{}
		channelTypes map[int]struct{}
	}
	byModel := make(map[string]*aggregate)
	ensure := func(modelName string) *aggregate {
		modelName = strings.TrimSpace(modelName)
		if modelName == "" {
			return nil
		}
		entry := byModel[modelName]
		if entry == nil {
			entry = &aggregate{
				pools:        make(map[string]struct{}),
				poolRatios:   make(map[string]float64),
				poolEnabled:  make(map[string]bool),
				channelIDs:   make(map[int]struct{}),
				channelTypes: make(map[int]struct{}),
			}
			byModel[modelName] = entry
		}
		return entry
	}

	var channels []Channel
	if err := DB.WithContext(ctx).Where("status = ?", common.ChannelStatusEnabled).Find(&channels).Error; err != nil {
		return nil, err
	}
	for _, channel := range channels {
		for _, modelName := range channel.GetModels() {
			entry := ensure(modelName)
			if entry == nil {
				continue
			}
			entry.channelIDs[channel.Id] = struct{}{}
			entry.channelTypes[channel.Type] = struct{}{}
		}
	}

	// Ability rows can briefly outlive a channel during cache repair. Preserve
	// those configured model names for compatibility, while enabled channels
	// remain the primary source for the directory.
	var abilities []AbilityWithChannel
	err := DB.WithContext(ctx).Table("abilities").
		Select("abilities.*, channels.type as channel_type, channels.models as channel_models").
		Joins("left join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND (channels.id IS NULL OR channels.status = ?)", true, common.ChannelStatusEnabled).
		Scan(&abilities).Error
	if err != nil {
		return nil, err
	}
	for _, ability := range abilities {
		modelName := strings.TrimSpace(ability.Model)
		pool := strings.TrimSpace(ability.Group)
		entry := ensure(modelName)
		if entry == nil {
			continue
		}
		entry.channelIDs[ability.ChannelId] = struct{}{}
		entry.channelTypes[ability.ChannelType] = struct{}{}
		if pool != "" {
			entry.pools[pool] = struct{}{}
			entry.poolRatios[pool] = RelayPoolRatioForModel(pool, modelName)
			entry.poolEnabled[pool] = !RelayPoolModelDisabled(pool, modelName)
		}
	}
	// Give every enabled channel model without an active ability row one
	// explicit owner. This keeps billing, admin switches, and client catalog
	// responses on the same projection instead of treating an empty group as a
	// second undocumented path.
	for modelName, aggregate := range byModel {
		if len(aggregate.pools) != 0 {
			continue
		}
		aggregate.pools[VirtualRelayPoolGroup] = struct{}{}
		aggregate.poolRatios[VirtualRelayPoolGroup] = RelayPoolRatioForModel(VirtualRelayPoolGroup, modelName)
		aggregate.poolEnabled[VirtualRelayPoolGroup] = !RelayPoolModelDisabled(VirtualRelayPoolGroup, modelName)
	}

	models := make([]string, 0, len(byModel))
	for modelName := range byModel {
		models = append(models, modelName)
	}
	sort.Strings(models)
	result := make([]ModelPoolCatalogEntry, 0, len(models))
	for _, modelName := range models {
		aggregate := byModel[modelName]
		pools := make([]string, 0, len(aggregate.pools))
		for pool := range aggregate.pools {
			pools = append(pools, pool)
		}
		sort.Strings(pools)
		channelIDs := make([]int, 0, len(aggregate.channelIDs))
		for channelID := range aggregate.channelIDs {
			channelIDs = append(channelIDs, channelID)
		}
		sort.Ints(channelIDs)
		channelTypes := make([]int, 0, len(aggregate.channelTypes))
		for channelType := range aggregate.channelTypes {
			channelTypes = append(channelTypes, channelType)
		}
		sort.Ints(channelTypes)
		result = append(result, ModelPoolCatalogEntry{
			Model:        modelName,
			Pools:        pools,
			PoolRatios:   aggregate.poolRatios,
			PoolEnabled:  aggregate.poolEnabled,
			ChannelIDs:   channelIDs,
			ChannelTypes: channelTypes,
		})
	}
	return result, nil
}

// GetBillingGroupForChannel returns the pool whose multiplier applies to a
// selected channel/model pair. Pool membership is billing metadata only; an
// unpooled channel/model is assigned the virtual 1x pool.
func GetBillingGroupForChannel(channelID int, modelName string) string {
	group, _ := GetBillingGroupForChannelContext(context.Background(), channelID, modelName)
	return group
}

func GetBillingGroupForChannelContext(ctx context.Context, channelID int, modelName string) (string, error) {
	if DB == nil || channelID <= 0 || strings.TrimSpace(modelName) == "" {
		return "", nil
	}
	modelNames := []string{modelName}
	if normalized := ratio_setting.FormatMatchingModelName(modelName); normalized != "" && normalized != modelName {
		modelNames = append(modelNames, normalized)
	}
	var groups []string
	if err := DB.WithContext(ctx).Model(&Ability{}).
		Where("channel_id IN (?) AND model IN (?) AND enabled = ?", channelID, modelNames, true).
		Order("`group` ASC").Pluck("group", &groups).Error; err != nil {
		return "", err
	}
	for _, group := range groups {
		if group = strings.TrimSpace(group); group != "" {
			return group, nil
		}
	}
	return VirtualRelayPoolGroup, nil
}

func CountEnabledChannelsForGroup(group string) (int64, error) {
	if IsVirtualRelayPool(group) {
		catalog, err := GetEnabledModelPoolCatalog()
		if err != nil {
			return 0, err
		}
		channelIDs := make(map[int]struct{})
		for _, entry := range catalog {
			if !lo.Contains(entry.Pools, VirtualRelayPoolGroup) {
				continue
			}
			for _, channelID := range entry.ChannelIDs {
				channelIDs[channelID] = struct{}{}
			}
		}
		return int64(len(channelIDs)), nil
	}
	var count int64
	err := DB.Table("abilities").Joins("JOIN channels ON abilities.channel_id = channels.id").Where("abilities."+commonGroupCol+" = ? AND abilities.enabled = ? AND channels.status = ?", group, true, common.ChannelStatusEnabled).Distinct("abilities.channel_id").Count(&count).Error
	return count, err
}

func GetAllEnableAbilityWithChannels() ([]AbilityWithChannel, error) {
	var abilities []AbilityWithChannel
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, channels.models as channel_models").
		Joins("join channels on abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND channels.status = ?", true, common.ChannelStatusEnabled).
		Scan(&abilities).Error
	if err != nil {
		return nil, err
	}
	filtered := abilities[:0]
	for _, ability := range abilities {
		for _, model := range strings.Split(ability.ChannelModels, ",") {
			if strings.TrimSpace(model) == ability.Model {
				filtered = append(filtered, ability)
				break
			}
		}
	}
	return filtered, nil
}

func GetGroupEnabledModels(group string) []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where(commonGroupCol+" = ? and enabled = ?", group, true).Distinct("model").Pluck("model", &models)
	return FilterRelayPoolModels(group, models)
}

// Administrative catalog intentionally retains disabled models for re-enabling.
func GetRelayPoolConfiguredModels(group string) ([]string, error) {
	if IsVirtualRelayPool(group) {
		catalog, err := GetEnabledModelPoolCatalog()
		if err != nil {
			return nil, err
		}
		names := make([]string, 0)
		for _, entry := range catalog {
			if lo.Contains(entry.Pools, VirtualRelayPoolGroup) {
				names = append(names, entry.Model)
			}
		}
		sort.Strings(names)
		return names, nil
	}
	var names []string
	err := DB.Model(&Ability{}).Where(commonGroupCol+" = ?", group).Distinct("model").Order("model").Pluck("model", &names).Error
	return names, err
}

func GetEnabledModels() []string {
	var models []string
	// Find distinct models
	DB.Table("abilities").Where("enabled = ?", true).Distinct("model").Pluck("model", &models)
	return models
}

func GetAllEnableAbilities() []Ability {
	var abilities []Ability
	DB.Find(&abilities, "enabled = ?", true)
	return abilities
}

func getPriority(group string, model string, retry int) (int, error) {

	var priorities []int
	err := DB.Model(&Ability{}).
		Select("DISTINCT(priority)").
		Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true).
		Order("priority DESC").              // 按优先级降序排序
		Pluck("priority", &priorities).Error // Pluck用于将查询的结果直接扫描到一个切片中

	if err != nil {
		// 处理错误
		return 0, err
	}

	if len(priorities) == 0 {
		// 如果没有查询到优先级，则返回错误
		return 0, errors.New("数据库一致性被破坏")
	}

	// 确定要使用的优先级
	var priorityToUse int
	if retry >= len(priorities) {
		// 如果重试次数大于优先级数，则使用最小的优先级
		priorityToUse = priorities[len(priorities)-1]
	} else {
		priorityToUse = priorities[retry]
	}
	return priorityToUse, nil
}

func getChannelQuery(group string, model string, retry int) (*gorm.DB, error) {
	maxPrioritySubQuery := DB.Model(&Ability{}).Select("MAX(priority)").Where(commonGroupCol+" = ? and model = ? and enabled = ?", group, model, true)
	channelQuery := DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = (?)", group, model, true, maxPrioritySubQuery)
	if retry != 0 {
		priority, err := getPriority(group, model, retry)
		if err != nil {
			return nil, err
		} else {
			channelQuery = DB.Where(commonGroupCol+" = ? and model = ? and enabled = ? and priority = ?", group, model, true, priority)
		}
	}

	return channelQuery, nil
}

func GetChannel(group string, model string, retry int, requestPath string) (*Channel, error) {
	var abilities []Ability

	var err error = nil
	channelQuery, err := getChannelQuery(group, model, retry)
	if err != nil {
		return nil, err
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) || common.UsingMainDatabase(common.DatabaseTypePostgreSQL) {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	} else {
		err = channelQuery.Order("weight DESC").Find(&abilities).Error
	}
	if err != nil {
		return nil, err
	}
	abilities = filterAbilitiesByRequestPath(abilities, requestPath)
	channel := Channel{}
	if len(abilities) > 0 {
		// Randomly choose one
		weightSum := uint(0)
		for _, ability_ := range abilities {
			weightSum += ability_.Weight + 10
		}
		// Randomly choose one
		weight := common.GetRandomInt(int(weightSum))
		for _, ability_ := range abilities {
			weight -= int(ability_.Weight) + 10
			//log.Printf("weight: %d, ability weight: %d", weight, *ability_.Weight)
			if weight <= 0 {
				channel.Id = ability_.ChannelId
				break
			}
		}
	} else {
		return nil, nil
	}
	err = DB.First(&channel, "id = ?", channel.Id).Error
	return &channel, err
}

// filterAbilitiesByRequestPath restricts candidates by request path for the DB
// (non-memory-cache) selection path. Only Advanced Custom (type 58) channels are
// path-checked: kept only when one of their routes matches requestPath; all other
// channel types always pass. When requestPath is empty, filtering is skipped.
func filterAbilitiesByRequestPath(abilities []Ability, requestPath string) []Ability {
	if requestPath == "" || len(abilities) == 0 {
		return abilities
	}

	channelIds := make([]int, 0, len(abilities))
	seen := make(map[int]struct{}, len(abilities))
	for _, ability := range abilities {
		if _, ok := seen[ability.ChannelId]; ok {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIds = append(channelIds, ability.ChannelId)
	}

	var channels []*Channel
	if err := DB.Where("id IN ?", channelIds).Find(&channels).Error; err != nil {
		// On error, fall back to unfiltered candidates to avoid blocking selection
		return abilities
	}

	advancedConfigs := make(map[int]*dto.AdvancedCustomConfig)
	for _, channel := range channels {
		if channel.Type == constant.ChannelTypeAdvancedCustom {
			advancedConfigs[channel.Id] = channel.GetOtherSettings().AdvancedCustom
		}
	}

	filtered := make([]Ability, 0, len(abilities))
	for _, ability := range abilities {
		config, isAdvancedCustom := advancedConfigs[ability.ChannelId]
		if !isAdvancedCustom {
			filtered = append(filtered, ability)
			continue
		}
		if config != nil && config.SupportsPath(requestPath) {
			filtered = append(filtered, ability)
		}
	}
	return filtered
}

func (channel *Channel) AddAbilities(tx *gorm.DB) error {
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range channel.BillingGroupsForModel(model, groups_) {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}
	if len(abilities) == 0 {
		return nil
	}
	// choose DB or provided tx
	useDB := DB
	if tx != nil {
		useDB = tx
	}
	for _, chunk := range lo.Chunk(abilities, 50) {
		err := useDB.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
		if err != nil {
			return err
		}
	}
	return nil
}

func (channel *Channel) DeleteAbilities() error {
	return DB.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
}

// UpdateAbilities updates abilities of this channel.
// Make sure the channel is completed before calling this function.
func (channel *Channel) UpdateAbilities(tx *gorm.DB) error {
	isNewTx := false
	// 如果没有传入事务，创建新的事务
	if tx == nil {
		tx = DB.Begin()
		if tx.Error != nil {
			return tx.Error
		}
		isNewTx = true
		defer func() {
			if r := recover(); r != nil {
				tx.Rollback()
			}
		}()
	}

	// First delete all abilities of this channel
	err := tx.Where("channel_id = ?", channel.Id).Delete(&Ability{}).Error
	if err != nil {
		if isNewTx {
			tx.Rollback()
		}
		return err
	}

	// Then add new abilities
	models_ := strings.Split(channel.Models, ",")
	groups_ := strings.Split(channel.Group, ",")
	abilitySet := make(map[string]struct{})
	abilities := make([]Ability, 0, len(models_))
	for _, model := range models_ {
		for _, group := range channel.BillingGroupsForModel(model, groups_) {
			key := group + "|" + model
			if _, exists := abilitySet[key]; exists {
				continue
			}
			abilitySet[key] = struct{}{}
			ability := Ability{
				Group:     group,
				Model:     model,
				ChannelId: channel.Id,
				Enabled:   channel.Status == common.ChannelStatusEnabled,
				Priority:  channel.Priority,
				Weight:    uint(channel.GetWeight()),
				Tag:       channel.Tag,
			}
			abilities = append(abilities, ability)
		}
	}

	if len(abilities) > 0 {
		for _, chunk := range lo.Chunk(abilities, 50) {
			err = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&chunk).Error
			if err != nil {
				if isNewTx {
					tx.Rollback()
				}
				return err
			}
		}
	}

	// 如果是新创建的事务，需要提交
	if isNewTx {
		return tx.Commit().Error
	}

	return nil
}

func UpdateAbilityStatus(channelId int, status bool) error {
	return DB.Model(&Ability{}).Where("channel_id = ?", channelId).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityStatusByTag(tag string, status bool) error {
	return DB.Model(&Ability{}).Where("tag = ?", tag).Select("enabled").Update("enabled", status).Error
}

func UpdateAbilityByTag(tag string, newTag *string, priority *int64, weight *uint) error {
	ability := Ability{}
	if newTag != nil {
		ability.Tag = newTag
	}
	if priority != nil {
		ability.Priority = priority
	}
	if weight != nil {
		ability.Weight = *weight
	}
	return DB.Model(&Ability{}).Where("tag = ?", tag).Updates(ability).Error
}

var fixLock = sync.Mutex{}

func FixAbility() (int, int, error) {
	lock := fixLock.TryLock()
	if !lock {
		return 0, 0, errors.New("已经有一个修复任务在运行中，请稍后再试")
	}
	defer fixLock.Unlock()

	// truncate abilities table
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		err := DB.Exec("DELETE FROM abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	} else {
		err := DB.Exec("TRUNCATE TABLE abilities").Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Truncate abilities failed: %s", err.Error()))
			return 0, 0, err
		}
	}
	var channels []*Channel
	// Find all channels
	err := DB.Model(&Channel{}).Find(&channels).Error
	if err != nil {
		return 0, 0, err
	}
	if len(channels) == 0 {
		return 0, 0, nil
	}
	successCount := 0
	failCount := 0
	for _, chunk := range lo.Chunk(channels, 50) {
		ids := lo.Map(chunk, func(c *Channel, _ int) int { return c.Id })
		// Delete all abilities of this channel
		err = DB.Where("channel_id IN ?", ids).Delete(&Ability{}).Error
		if err != nil {
			common.SysLog(fmt.Sprintf("Delete abilities failed: %s", err.Error()))
			failCount += len(chunk)
			continue
		}
		// Then add new abilities
		for _, channel := range chunk {
			err = channel.AddAbilities(nil)
			if err != nil {
				common.SysLog(fmt.Sprintf("Add abilities for channel %d failed: %s", channel.Id, err.Error()))
				failCount++
			} else {
				successCount++
			}
		}
	}
	InitChannelCache()
	return successCount, failCount, nil
}
