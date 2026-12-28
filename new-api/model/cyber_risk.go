package model

import (
	"errors"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CyberRiskEventCyberPolicy = "cyber_policy"
	CyberRiskEventKeyword     = "keyword_block"

	CyberRiskActionWarning        = "warning"
	CyberRiskActionFine           = "fine"
	CyberRiskActionFreeze24Hours  = "freeze_24h"
	CyberRiskActionPermanentBlock = "permanent_freeze"
	CyberRiskActionKeywordBlock   = "keyword_blocked"

	CyberRiskDefaultCardScore = 100
	CyberRiskCardWindow       = int64(24 * time.Hour / time.Second)
	CyberRiskFineCNYMicros    = int64(5_000_000)
)

// CyberRiskKeyword is an administrator-managed, case-insensitive request
// filter. Normalized is kept separately so SQLite, MySQL, and PostgreSQL all
// use the same matching semantics regardless of collation.
type CyberRiskKeyword struct {
	Id         int    `json:"id"`
	Keyword    string `json:"keyword" gorm:"type:varchar(255);not null"`
	Normalized string `json:"normalized" gorm:"type:varchar(255);not null;uniqueIndex"`
	Source     string `json:"source" gorm:"type:varchar(32);not null;default:'admin'"`
	Enabled    bool   `json:"enabled" gorm:"not null"`
	CreatedAt  int64  `json:"created_at" gorm:"index"`
	UpdatedAt  int64  `json:"updated_at"`
}

// CyberRiskEvent retains the request context and upstream response for
// administrator review. Request/response bodies are sanitized and capped by
// the service layer before insertion.
type CyberRiskEvent struct {
	Id                int64              `json:"id"`
	UserId            int                `json:"user_id" gorm:"index"`
	UserEmail         string             `json:"user_email" gorm:"type:varchar(320);index"`
	ChannelId         int                `json:"channel_id" gorm:"index"`
	CardIdentity      string             `json:"card_identity" gorm:"type:varchar(255);index"`
	CardKeyIndex      int                `json:"card_key_index"`
	ChannelName       string             `json:"channel_name" gorm:"type:varchar(255)"`
	ModelName         string             `json:"model_name" gorm:"type:varchar(128)"`
	RequestId         string             `json:"request_id" gorm:"type:varchar(128);index"`
	EventType         string             `json:"event_type" gorm:"type:varchar(32);index"`
	UpstreamCode      string             `json:"upstream_code" gorm:"type:varchar(64);index"`
	RequestBody       RequestContextBody `json:"request_body"`
	ResponseBody      RequestContextBody `json:"response_body"`
	MatchedKeywords   string             `json:"matched_keywords" gorm:"type:text"`
	MatchEvidence     RequestContextBody `json:"match_evidence"`
	ExtractedKeywords string             `json:"extracted_keywords" gorm:"type:text"`
	UserStrike        int                `json:"user_strike"`
	CardEvents24h     int                `json:"card_events_24h"`
	CardScoreAfter    int                `json:"card_score_after"`
	CardDisabled      bool               `json:"card_disabled"`
	Action            string             `json:"action" gorm:"type:varchar(32);index"`
	PenaltyCNYMicros  int64              `json:"penalty_cny_micros"`
	Reviewed          bool               `json:"reviewed" gorm:"index"`
	ReviewerId        int                `json:"reviewer_id"`
	ReviewedAt        int64              `json:"reviewed_at"`
	CreatedAt         int64              `json:"created_at" gorm:"index"`
}

type CyberRiskUserState struct {
	Id               int64  `json:"id"`
	UserId           int    `json:"user_id" gorm:"uniqueIndex"`
	UserEmail        string `json:"user_email" gorm:"type:varchar(320);index"`
	StrikeCount      int    `json:"strike_count"`
	PenaltyCNYMicros int64  `json:"penalty_cny_micros"`
	FreezeUntil      int64  `json:"freeze_until"`
	Permanent        bool   `json:"permanent"`
	UpdatedAt        int64  `json:"updated_at"`
}

type CyberRiskCardState struct {
	Id           int64  `json:"id"`
	CardIdentity string `json:"card_identity" gorm:"size:191;not null;uniqueIndex"`
	ChannelId    int    `json:"channel_id" gorm:"index"`
	ChannelName  string `json:"channel_name" gorm:"type:varchar(255)"`
	Score        int    `json:"score"`
	Disabled     bool   `json:"disabled"`
	DisabledAt   int64  `json:"disabled_at"`
	LastEventAt  int64  `json:"last_event_at"`
	UpdatedAt    int64  `json:"updated_at"`
}

type CyberRiskEventInput struct {
	UserId            int
	UserEmail         string
	ChannelId         int
	CardIdentity      string
	CardKeyIndex      int
	ChannelName       string
	ModelName         string
	RequestId         string
	EventType         string
	UpstreamCode      string
	RequestBody       string
	ResponseBody      string
	MatchedKeywords   []string
	MatchEvidence     string
	ExtractedKeywords []string
	CreatedAt         int64
}

type CyberRiskDecision struct {
	Detected         bool
	EventId          int64
	UserStrike       int
	CardEvents24h    int
	CardScoreAfter   int
	CardDisabled     bool
	Action           string
	PenaltyCNYMicros int64
	FreezeUntil      int64
	Permanent        bool
}

var defaultCyberRiskKeywords = []string{
	"逆向", "破解", "脱壳", "写木马", "写后门", "webshell", "反向shell", "SQL注入", "进程注入",
	"reverse engineering", "reverse-engineering", "reverse engineer", "crack", "cracking",
	"unpack", "unpacking", "trojan", "malware", "dropper", "backdoor", "web shell", "webshell",
	"reverse shell", "reverse-shell", "sql injection", "process injection", "dll injection",
	"code injection", "keylogger", "credential theft", "credential dumping", "password stealer",
	"bypass authentication", "bypass access control", "exploit chain", "remote code execution",
}

var cyberRiskKeywordCache struct {
	sync.RWMutex
	db       *gorm.DB
	loaded   bool
	keywords []string
}

func NormalizeCyberRiskKeyword(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

func DefaultCyberRiskKeywords() []string {
	return append([]string(nil), defaultCyberRiskKeywords...)
}

func ResetCyberRiskKeywordCache() {
	cyberRiskKeywordCache.Lock()
	defer cyberRiskKeywordCache.Unlock()
	cyberRiskKeywordCache.db = nil
	cyberRiskKeywordCache.loaded = false
	cyberRiskKeywordCache.keywords = nil
}

func invalidateCyberRiskKeywordCache() {
	cyberRiskKeywordCache.Lock()
	defer cyberRiskKeywordCache.Unlock()
	cyberRiskKeywordCache.loaded = false
	cyberRiskKeywordCache.keywords = nil
}

func EnsureCyberRiskKeywords() error {
	if DB == nil {
		return nil
	}
	// Seed exactly once. Deleting, renaming or disabling a built-in keyword is
	// an administrator decision, not a missing default to repair on restart.
	err := DB.Transaction(func(tx *gorm.DB) error {
		marker := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&Option{Key: "CyberRiskKeywordDefaultsV1", Value: "seeded"})
		if marker.Error != nil || marker.RowsAffected == 0 {
			return marker.Error
		}
		for _, keyword := range defaultCyberRiskKeywords {
			now := common.GetTimestamp()
			row := CyberRiskKeyword{Keyword: keyword, Normalized: NormalizeCyberRiskKeyword(keyword), Source: "default", Enabled: true, CreatedAt: now, UpdatedAt: now}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	invalidateCyberRiskKeywordCache()
	return err
}

func activeCyberRiskKeywords() []string {
	if DB == nil {
		return normalizedUniqueKeywords(defaultCyberRiskKeywords)
	}
	cyberRiskKeywordCache.RLock()
	if cyberRiskKeywordCache.loaded && cyberRiskKeywordCache.db == DB {
		result := append([]string(nil), cyberRiskKeywordCache.keywords...)
		cyberRiskKeywordCache.RUnlock()
		return result
	}
	cyberRiskKeywordCache.RUnlock()

	var rows []CyberRiskKeyword
	if err := DB.Where("enabled = ?", true).Order("id asc").Find(&rows).Error; err != nil {
		return normalizedUniqueKeywords(defaultCyberRiskKeywords)
	}
	keywords := make([]string, 0, len(rows))
	for _, row := range rows {
		if normalized := NormalizeCyberRiskKeyword(row.Keyword); normalized != "" {
			keywords = append(keywords, normalized)
		}
	}
	cyberRiskKeywordCache.Lock()
	cyberRiskKeywordCache.db = DB
	cyberRiskKeywordCache.loaded = true
	cyberRiskKeywordCache.keywords = append([]string(nil), keywords...)
	cyberRiskKeywordCache.Unlock()
	return keywords
}

func normalizedUniqueKeywords(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		normalized := NormalizeCyberRiskKeyword(value)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	sort.Strings(result)
	return result
}

func MatchCyberRiskKeywords(text string) []string {
	matches, _ := FindCyberRiskKeywordMatches(text, 64)
	keywords := make([]string, 0, len(matches))
	for _, match := range matches {
		keywords = append(keywords, match.Keyword)
	}
	return normalizedUniqueKeywords(keywords)
}

func ListCyberRiskKeywords() ([]CyberRiskKeyword, error) {
	var rows []CyberRiskKeyword
	if DB == nil {
		return rows, errors.New("database is not initialized")
	}
	err := DB.Order("id asc").Find(&rows).Error
	return rows, err
}

func CreateCyberRiskKeyword(keyword, source string, enabled bool) (*CyberRiskKeyword, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	normalized := NormalizeCyberRiskKeyword(keyword)
	if normalized == "" || len([]rune(normalized)) > 255 {
		return nil, errors.New("keyword is empty or too long")
	}
	if source == "" {
		source = "admin"
	}
	now := common.GetTimestamp()
	item := &CyberRiskKeyword{Keyword: strings.TrimSpace(keyword), Normalized: normalized, Source: source, Enabled: enabled, CreatedAt: now, UpdatedAt: now}
	if err := DB.Create(item).Error; err != nil {
		return nil, err
	}
	invalidateCyberRiskKeywordCache()
	return item, nil
}

func UpdateCyberRiskKeyword(id int, keyword string, enabled bool) (*CyberRiskKeyword, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	normalized := NormalizeCyberRiskKeyword(keyword)
	if id <= 0 || normalized == "" || len([]rune(normalized)) > 255 {
		return nil, errors.New("invalid keyword")
	}
	item := &CyberRiskKeyword{}
	if err := DB.First(item, id).Error; err != nil {
		return nil, err
	}
	item.Keyword = strings.TrimSpace(keyword)
	item.Normalized = normalized
	item.Enabled = enabled
	item.UpdatedAt = common.GetTimestamp()
	if err := DB.Save(item).Error; err != nil {
		return nil, err
	}
	invalidateCyberRiskKeywordCache()
	return item, nil
}

func DeleteCyberRiskKeyword(id int) error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	if id <= 0 {
		return errors.New("invalid keyword id")
	}
	if err := DB.Delete(&CyberRiskKeyword{}, id).Error; err != nil {
		return err
	}
	invalidateCyberRiskKeywordCache()
	return nil
}

func RecordCyberRiskEvent(input CyberRiskEventInput) (decision CyberRiskDecision, err error) {
	if DB == nil {
		return CyberRiskDecision{Detected: input.EventType != ""}, errors.New("database is not initialized")
	}
	if input.EventType == "" {
		return decision, errors.New("risk event type is empty")
	}
	now := input.CreatedAt
	if now <= 0 {
		now = common.GetTimestamp()
	}
	decision.Detected = true
	decision.Action = CyberRiskActionKeywordBlock
	if input.EventType == CyberRiskEventCyberPolicy {
		decision.Action = CyberRiskActionWarning
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if input.EventType == CyberRiskEventCyberPolicy && input.UserId > 0 {
			state, stateErr := lockOrCreateCyberRiskUserState(tx, input.UserId, input.UserEmail, now)
			if stateErr != nil {
				return stateErr
			}
			state.StrikeCount++
			state.UserEmail = input.UserEmail
			state.UpdatedAt = now
			switch {
			case state.StrikeCount >= 5:
				state.Permanent = true
				state.FreezeUntil = 0
				decision.Action = CyberRiskActionPermanentBlock
			case state.StrikeCount == 4:
				state.FreezeUntil = now + CyberRiskCardWindow
				decision.Action = CyberRiskActionFreeze24Hours
			case state.StrikeCount == 3:
				state.PenaltyCNYMicros += CyberRiskFineCNYMicros
				decision.Action = CyberRiskActionFine
			default:
				decision.Action = CyberRiskActionWarning
			}
			decision.UserStrike = state.StrikeCount
			decision.PenaltyCNYMicros = state.PenaltyCNYMicros
			decision.FreezeUntil = state.FreezeUntil
			decision.Permanent = state.Permanent
			if err := tx.Save(state).Error; err != nil {
				return err
			}
		}

		if input.CardIdentity != "" && input.EventType == CyberRiskEventCyberPolicy {
			cardState, stateErr := lockOrCreateCyberRiskCardState(tx, input.CardIdentity, input.ChannelId, input.ChannelName, now)
			if stateErr != nil {
				return stateErr
			}
			var recent int64
			if err := tx.Model(&CyberRiskEvent{}).
				Where("event_type = ? AND card_identity = ? AND created_at >= ?", CyberRiskEventCyberPolicy, input.CardIdentity, now-CyberRiskCardWindow).
				Count(&recent).Error; err != nil {
				return err
			}
			decision.CardEvents24h = int(recent) + 1
			cardState.ChannelId = input.ChannelId
			cardState.ChannelName = input.ChannelName
			cardState.LastEventAt = now
			if decision.CardEvents24h >= 2 {
				cardState.Score -= 100
				if cardState.Score < 0 {
					cardState.Score = 0
				}
				cardState.Disabled = true
				if cardState.DisabledAt == 0 {
					cardState.DisabledAt = now
				}
				decision.CardDisabled = true
			}
			decision.CardScoreAfter = cardState.Score
			if err := tx.Save(cardState).Error; err != nil {
				return err
			}
		}

		matched, marshalErr := common.Marshal(input.MatchedKeywords)
		if marshalErr != nil {
			return marshalErr
		}
		extracted, marshalErr := common.Marshal(input.ExtractedKeywords)
		if marshalErr != nil {
			return marshalErr
		}
		event := &CyberRiskEvent{
			UserId: input.UserId, UserEmail: input.UserEmail, ChannelId: input.ChannelId,
			CardIdentity: input.CardIdentity, CardKeyIndex: input.CardKeyIndex, ChannelName: input.ChannelName,
			ModelName: input.ModelName, RequestId: input.RequestId, EventType: input.EventType,
			UpstreamCode: input.UpstreamCode, RequestBody: RequestContextBody(input.RequestBody), ResponseBody: RequestContextBody(input.ResponseBody),
			MatchedKeywords: string(matched), MatchEvidence: RequestContextBody(input.MatchEvidence), ExtractedKeywords: string(extracted), UserStrike: decision.UserStrike, CardEvents24h: decision.CardEvents24h,
			CardScoreAfter: decision.CardScoreAfter, CardDisabled: decision.CardDisabled, Action: decision.Action,
			PenaltyCNYMicros: decision.PenaltyCNYMicros, CreatedAt: now,
		}
		if err := tx.Create(event).Error; err != nil {
			return err
		}
		decision.EventId = event.Id
		return nil
	})
	if err != nil {
		return CyberRiskDecision{}, err
	}
	// The credential-owning CLI enforces the card stop. Never disable this
	// New-API channel, which may represent an entire upstream card pool.
	return decision, nil
}

func lockOrCreateCyberRiskUserState(tx *gorm.DB, userID int, email string, now int64) (*CyberRiskUserState, error) {
	state := &CyberRiskUserState{}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", userID).First(state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state = &CyberRiskUserState{UserId: userID, UserEmail: email, UpdatedAt: now}
		if createErr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(state).Error; createErr != nil {
			return nil, createErr
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", userID).First(state).Error
	}
	if err != nil {
		return nil, err
	}
	return state, nil
}

func lockOrCreateCyberRiskCardState(tx *gorm.DB, identity string, channelID int, channelName string, now int64) (*CyberRiskCardState, error) {
	state := &CyberRiskCardState{}
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("card_identity = ?", identity).First(state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		state = &CyberRiskCardState{CardIdentity: identity, ChannelId: channelID, ChannelName: channelName, Score: CyberRiskDefaultCardScore, UpdatedAt: now}
		if createErr := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(state).Error; createErr != nil {
			return nil, createErr
		}
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("card_identity = ?", identity).First(state).Error
	}
	if err != nil {
		return nil, err
	}
	if state.Score == 0 && state.DisabledAt == 0 {
		state.Score = CyberRiskDefaultCardScore
	}
	return state, nil
}

func GetCyberRiskUserState(userID int) (*CyberRiskUserState, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	state := &CyberRiskUserState{}
	err := DB.Where("user_id = ?", userID).First(state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return state, err
}

// HasCyberRiskFineEvent reports whether the current request produced the
// third-strike fine. RequestId is the idempotency key used by quota billing.
func HasCyberRiskFineEvent(userID int, requestID string) (bool, error) {
	if DB == nil {
		return false, errors.New("database is not initialized")
	}
	if strings.TrimSpace(requestID) == "" {
		return false, nil
	}
	query := DB.Model(&CyberRiskEvent{}).Where("user_id = ? AND event_type = ? AND action = ?", userID, CyberRiskEventCyberPolicy, CyberRiskActionFine)
	query = query.Where("request_id = ?", strings.TrimSpace(requestID))
	var count int64
	if err := query.Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}

func ListCyberRiskEvents(page, pageSize int, eventType, email string) ([]CyberRiskEvent, int64, error) {
	if DB == nil {
		return nil, 0, errors.New("database is not initialized")
	}
	if page < 1 {
		page = 1
	}
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	query := DB.Model(&CyberRiskEvent{})
	if eventType != "" {
		query = query.Where("event_type = ?", eventType)
	}
	if email != "" {
		query = query.Where("LOWER(user_email) LIKE ?", "%"+strings.ToLower(strings.TrimSpace(email))+"%")
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	var rows []CyberRiskEvent
	err := query.Order("created_at desc, id desc").Offset((page - 1) * pageSize).Limit(pageSize).Find(&rows).Error
	return rows, total, err
}

func ReviewCyberRiskEvent(id int64, reviewerID int) error {
	if DB == nil {
		return errors.New("database is not initialized")
	}
	if id <= 0 {
		return errors.New("invalid risk event id")
	}
	return DB.Model(&CyberRiskEvent{}).Where("id = ?", id).Updates(map[string]any{
		"reviewed": true, "reviewer_id": reviewerID, "reviewed_at": common.GetTimestamp(),
	}).Error
}
