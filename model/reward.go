package model

import (
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	RewardTypeNewUser = "new_user"
	RewardTypeDevice  = "device"
	RewardStatusPaid  = "paid"
)

type RewardGrant struct {
	Id         int     `json:"id"`
	UserId     int     `json:"user_id" gorm:"not null;index;uniqueIndex:idx_reward_user_type"`
	RewardType string  `json:"reward_type" gorm:"type:varchar(32);not null;index;uniqueIndex:idx_reward_user_type"`
	DeviceHash string  `json:"device_hash" gorm:"type:varchar(64);index;uniqueIndex:idx_reward_device"`
	Amount     float64 `json:"amount" gorm:"not null"`
	Quota      int     `json:"quota" gorm:"not null"`
	Status     string  `json:"status" gorm:"type:varchar(16);not null;index"`
	BizKey     string  `json:"biz_key" gorm:"type:varchar(255);not null;uniqueIndex"`
	TicketId   string  `json:"ticket_id" gorm:"type:varchar(128)"`
	ClientIP   string  `json:"client_ip" gorm:"type:varchar(64)"`
	GatewayIP  string  `json:"gateway_ip" gorm:"type:varchar(64)"`
	DeviceInfo string  `json:"device_info,omitempty" gorm:"type:text"`
	CreatedAt  int64   `json:"created_at" gorm:"not null;index"`
}

type UserRewardAudit struct {
	NewUserRewardGranted  bool           `json:"new_user_reward_granted"`
	NewUserRewardAmount   float64        `json:"new_user_reward_amount"`
	RegistrationIP        string         `json:"registration_ip"`
	DeviceRewardGranted   bool           `json:"device_reward_granted"`
	DeviceRewardAmount    float64        `json:"device_reward_amount"`
	DeviceBound           bool           `json:"device_bound"`
	DeviceBindingCount    int64          `json:"device_binding_count"`
	LatestBindingAt       int64          `json:"latest_binding_at"`
	DeviceActivatedAt     int64          `json:"device_activated_at"`
	DeviceActivationIP    string         `json:"device_activation_ip"`
	DeviceGatewayIP       string         `json:"device_gateway_ip"`
	DeviceHash            string         `json:"device_hash"`
	DeviceInfo            map[string]any `json:"device_info,omitempty"`
	DeviceAttemptCount    int64          `json:"device_attempt_count"`
	LatestAttemptAt       int64          `json:"latest_device_attempt_at"`
	LatestAttemptOutcome  string         `json:"latest_device_attempt_outcome"`
	LatestAttemptReason   string         `json:"latest_device_attempt_reason"`
	LatestAttemptRisk     string         `json:"latest_device_attempt_risk"`
	LatestAttemptStatus   int            `json:"latest_device_attempt_http_status"`
	LatestAttemptIP       string         `json:"latest_device_attempt_ip"`
	LatestAttemptGateway  string         `json:"latest_device_attempt_gateway_ip"`
	LatestAnswerAttempt   string         `json:"latest_answer_attempt_id"`
	LatestBindingRecorded bool           `json:"latest_binding_recorded"`
	LatestAlreadyBound    bool           `json:"latest_already_bound"`
}

type DeviceRewardAttempt struct {
	Id              int    `json:"id"`
	RequestId       string `json:"request_id" gorm:"type:varchar(64);not null;index"`
	AnswerAttemptId string `json:"answer_attempt_id" gorm:"type:varchar(64);index"`
	UserId          int    `json:"user_id" gorm:"not null;index"`
	TokenId         int    `json:"token_id" gorm:"not null;index"`
	TicketId        string `json:"ticket_id" gorm:"type:varchar(128);index"`
	DeviceHash      string `json:"device_hash" gorm:"type:varchar(64);index"`
	Outcome         string `json:"outcome" gorm:"type:varchar(32);not null;index"`
	Reason          string `json:"reason" gorm:"type:varchar(64);index"`
	Risk            string `json:"risk" gorm:"type:varchar(32);index"`
	HTTPStatus      int    `json:"http_status" gorm:"not null;index"`
	RewardGrantId   int    `json:"reward_grant_id" gorm:"not null;index"`
	RewardGranted   bool   `json:"reward_granted"`
	AlreadyGranted  bool   `json:"already_granted"`
	BindingRecorded bool   `json:"binding_recorded" gorm:"index"`
	DeviceBindingId int    `json:"device_binding_id" gorm:"not null;index"`
	AlreadyBound    bool   `json:"already_bound"`
	ClientIP        string `json:"client_ip" gorm:"type:varchar(64);index"`
	GatewayIP       string `json:"gateway_ip" gorm:"type:varchar(64);index"`
	NonceHash       string `json:"nonce_hash" gorm:"type:varchar(64);index"`
	DeviceInfo      string `json:"device_info,omitempty" gorm:"type:text"`
	CreatedAt       int64  `json:"created_at" gorm:"not null;index"`
	UpdatedAt       int64  `json:"updated_at" gorm:"not null"`
}

// DeviceBinding records a successfully verified device independently from
// whether the promotional reward was granted. A device can be reported many
// times by the same user, but its first binding is unique globally.
type DeviceBinding struct {
	Id              int    `json:"id"`
	UserId          int    `json:"user_id" gorm:"not null;index"`
	TokenId         int    `json:"token_id" gorm:"not null;index"`
	DeviceHash      string `json:"device_hash" gorm:"type:varchar(64);not null;uniqueIndex"`
	FirstTicketId   string `json:"first_ticket_id" gorm:"type:varchar(128)"`
	LatestTicketId  string `json:"latest_ticket_id" gorm:"type:varchar(128)"`
	FirstClientIP   string `json:"first_client_ip" gorm:"type:varchar(64);index"`
	LatestClientIP  string `json:"latest_client_ip" gorm:"type:varchar(64);index"`
	FirstGatewayIP  string `json:"first_gateway_ip" gorm:"type:varchar(64);index"`
	LatestGatewayIP string `json:"latest_gateway_ip" gorm:"type:varchar(64);index"`
	DeviceInfo      string `json:"device_info,omitempty" gorm:"type:text"`
	CreatedAt       int64  `json:"created_at" gorm:"not null;index"`
	UpdatedAt       int64  `json:"updated_at" gorm:"not null;index"`
}

type RewardNonce struct {
	Id        int    `json:"id"`
	TokenId   int    `json:"token_id" gorm:"not null;uniqueIndex:idx_reward_nonce"`
	Nonce     string `json:"nonce" gorm:"type:varchar(64);not null;uniqueIndex:idx_reward_nonce"`
	CreatedAt int64  `json:"created_at" gorm:"not null;index"`
}

// RewardIPGrantSlot is the database-level concurrency guard for per-IP reward
// caps. A unique (reward_type, client_ip, slot) row makes the three-slot limit
// effective across multiple application replicas, not only within one process.
type RewardIPGrantSlot struct {
	Id         int    `json:"id"`
	RewardType string `json:"reward_type" gorm:"type:varchar(32);not null;uniqueIndex:idx_reward_ip_grant_slot"`
	ClientIP   string `json:"client_ip" gorm:"type:varchar(64);not null;uniqueIndex:idx_reward_ip_grant_slot"`
	Slot       int    `json:"slot" gorm:"not null;uniqueIndex:idx_reward_ip_grant_slot"`
	UserId     int    `json:"user_id" gorm:"not null;index"`
	CreatedAt  int64  `json:"created_at" gorm:"not null;index"`
}

type RewardStats struct {
	Date       string  `json:"date"`
	RewardType string  `json:"reward_type"`
	GrantCount int64   `json:"grant_count"`
	UserCount  int64   `json:"user_count"`
	Amount     float64 `json:"amount"`
	Quota      int64   `json:"quota"`
}

type RewardGrantPage struct {
	Items []*RewardGrant `json:"items"`
	Total int64          `json:"total"`
}

type DeviceRewardAttemptPage struct {
	Items []*DeviceRewardAttempt `json:"items"`
	Total int64                  `json:"total"`
}

var (
	ErrRewardDisabled   = errors.New("reward is disabled")
	ErrRewardClaimed    = errors.New("reward already claimed")
	ErrDeviceClaimed    = errors.New("device reward already claimed")
	ErrRewardDailyLimit = errors.New("daily reward limit reached")
	ErrRewardReplay     = errors.New("reward request replayed")
	ErrRewardIPLimit    = errors.New("registration reward ip limit reached")
	ErrRewardIPRequired = errors.New("registration reward client ip is required")
)

const NewUserRewardIPGrantLimit = 3

var newUserRewardIPMu sync.Mutex

func BindTrustedDevice(userId, tokenId int, deviceHash, ticketId, clientIP, gatewayIP, deviceInfo string) (*DeviceBinding, bool, error) {
	deviceHash = strings.ToLower(strings.TrimSpace(deviceHash))
	if userId <= 0 || tokenId <= 0 || len(deviceHash) != 64 || len(strings.TrimSpace(ticketId)) < 24 {
		return nil, false, fmt.Errorf("invalid device binding")
	}
	now := common.GetTimestamp()
	binding := &DeviceBinding{}
	alreadyBound := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("device_hash = ?", deviceHash).First(binding).Error
		if err == nil {
			if binding.UserId != userId {
				return ErrDeviceClaimed
			}
			alreadyBound = true
			binding.TokenId = tokenId
			binding.LatestTicketId = strings.TrimSpace(ticketId)
			binding.LatestClientIP = strings.TrimSpace(clientIP)
			binding.LatestGatewayIP = strings.TrimSpace(gatewayIP)
			binding.DeviceInfo = deviceInfo
			binding.UpdatedAt = now
			return tx.Model(&DeviceBinding{}).Where("id = ?", binding.Id).Updates(map[string]any{
				"token_id": binding.TokenId, "latest_ticket_id": binding.LatestTicketId,
				"latest_client_ip": binding.LatestClientIP, "latest_gateway_ip": binding.LatestGatewayIP,
				"device_info": binding.DeviceInfo, "updated_at": binding.UpdatedAt,
			}).Error
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		binding = &DeviceBinding{
			UserId: userId, TokenId: tokenId, DeviceHash: deviceHash,
			FirstTicketId: strings.TrimSpace(ticketId), LatestTicketId: strings.TrimSpace(ticketId),
			FirstClientIP: strings.TrimSpace(clientIP), LatestClientIP: strings.TrimSpace(clientIP),
			FirstGatewayIP: strings.TrimSpace(gatewayIP), LatestGatewayIP: strings.TrimSpace(gatewayIP),
			DeviceInfo: deviceInfo, CreatedAt: now, UpdatedAt: now,
		}
		return tx.Create(binding).Error
	})
	if err != nil && isAnswerProvisionDuplicate(err) {
		existing := &DeviceBinding{}
		if lookupErr := DB.Where("device_hash = ?", deviceHash).First(existing).Error; lookupErr == nil {
			if existing.UserId != userId {
				return nil, false, ErrDeviceClaimed
			}
			return existing, true, nil
		}
	}
	return binding, alreadyBound, err
}

func GrantDeviceReward(userId, tokenId int, deviceHash, nonce, ticketId, clientIP, gatewayIP, deviceInfo string) (*RewardGrant, bool, error) {
	deviceHash = strings.ToLower(strings.TrimSpace(deviceHash))
	nonce = strings.TrimSpace(nonce)
	if userId <= 0 || tokenId <= 0 || len(deviceHash) != 64 || nonce == "" || len(strings.TrimSpace(ticketId)) < 24 {
		return nil, false, fmt.Errorf("invalid reward request")
	}
	if !common.DeviceRewardEnabled || common.DeviceRewardAmount <= 0 {
		return nil, false, ErrRewardDisabled
	}
	now := common.GetTimestamp()
	dayStart := time.Unix(now, 0).In(time.Local).Truncate(24 * time.Hour).Unix()
	quota := rewardCNYToQuota(float64(common.DeviceRewardAmount))
	grant := &RewardGrant{}
	alreadyGranted := false
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing := &RewardGrant{}
		err := tx.Where("user_id = ? AND reward_type = ?", userId, RewardTypeDevice).First(existing).Error
		if err == nil {
			grant, alreadyGranted = existing, true
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		err = tx.Where("device_hash = ? AND reward_type = ?", deviceHash, RewardTypeDevice).First(existing).Error
		if err == nil {
			if existing.UserId == userId {
				grant, alreadyGranted = existing, true
				return nil
			}
			return ErrDeviceClaimed
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := tx.Create(&RewardNonce{TokenId: tokenId, Nonce: nonce, CreatedAt: now}).Error; err != nil {
			if isAnswerProvisionDuplicate(err) {
				return ErrRewardReplay
			}
			return err
		}
		amount := float64(common.DeviceRewardAmount)
		if common.RewardDailyLimit > 0 {
			var awarded float64
			if err := tx.Model(&RewardGrant{}).Where("status = ? AND created_at >= ?", RewardStatusPaid, dayStart).Select("COALESCE(SUM(amount), 0)").Scan(&awarded).Error; err != nil {
				return err
			}
			if awarded+amount > float64(common.RewardDailyLimit) {
				return ErrRewardDailyLimit
			}
		}
		grant = &RewardGrant{
			UserId: userId, RewardType: RewardTypeDevice, DeviceHash: deviceHash,
			Amount: amount, Quota: quota, Status: RewardStatusPaid,
			BizKey: fmt.Sprintf("new-user-reward:device:%d", userId), TicketId: strings.TrimSpace(ticketId), ClientIP: clientIP,
			GatewayIP: gatewayIP, DeviceInfo: deviceInfo, CreatedAt: now,
		}
		if err := tx.Create(grant).Error; err != nil {
			if isAnswerProvisionDuplicate(err) {
				return ErrRewardClaimed
			}
			return err
		}
		_, err = CreditGiftQuotaTx(tx, userId, quota, RewardTypeDevice, grant.BizKey, giftQuotaExpiry(now))
		return err
	})
	if err != nil {
		existing := &RewardGrant{}
		if lookupErr := DB.Where("user_id = ? AND reward_type = ?", userId, RewardTypeDevice).First(existing).Error; lookupErr == nil {
			return existing, true, nil
		}
		if errors.Is(err, ErrRewardClaimed) {
			if lookupErr := DB.Where("device_hash = ? AND reward_type = ?", deviceHash, RewardTypeDevice).First(existing).Error; lookupErr == nil {
				return nil, false, ErrDeviceClaimed
			}
		}
		return nil, false, err
	}
	if !alreadyGranted {
		if user, err := GetUserById(userId, false); err == nil && user != nil {
			_ = updateUserCache(*user)
		}
	}
	return grant, alreadyGranted, nil
}

func CreateDeviceRewardAttempt(item *DeviceRewardAttempt) error {
	if item == nil {
		return fmt.Errorf("device reward attempt is required")
	}
	now := common.GetTimestamp()
	item.CreatedAt, item.UpdatedAt = now, now
	return DB.Create(item).Error
}

func UpdateDeviceRewardAttempt(item *DeviceRewardAttempt) error {
	if item == nil || item.Id <= 0 {
		return fmt.Errorf("device reward attempt is required")
	}
	item.UpdatedAt = common.GetTimestamp()
	return DB.Model(item).Select("*").Omit("id", "created_at").Updates(item).Error
}

func AttachRewardAudits(users []*User) error {
	if len(users) == 0 {
		return nil
	}
	ids := make([]int, 0, len(users))
	byID := make(map[int]*User, len(users))
	for _, user := range users {
		if user != nil {
			ids = append(ids, user.Id)
			byID[user.Id] = user
			user.RewardAudit = &UserRewardAudit{RegistrationIP: user.RegisterClientIP}
		}
	}
	grants := make([]RewardGrant, 0)
	if err := DB.Where("user_id IN ?", ids).Order("id ASC").Find(&grants).Error; err != nil {
		return err
	}
	for _, grant := range grants {
		user := byID[grant.UserId]
		if user == nil {
			continue
		}
		audit := user.RewardAudit
		if grant.RewardType == RewardTypeNewUser {
			audit.NewUserRewardGranted = grant.Status == RewardStatusPaid
			audit.NewUserRewardAmount = grant.Amount
			if grant.ClientIP != "" {
				audit.RegistrationIP = grant.ClientIP
			}
		}
		if grant.RewardType == RewardTypeDevice {
			audit.DeviceRewardGranted = grant.Status == RewardStatusPaid
			audit.DeviceRewardAmount = grant.Amount
			audit.DeviceActivatedAt = grant.CreatedAt
			audit.DeviceActivationIP = grant.ClientIP
			audit.DeviceGatewayIP = grant.GatewayIP
			audit.DeviceHash = grant.DeviceHash
			if grant.DeviceInfo != "" {
				var info map[string]any
				if common.Unmarshal([]byte(grant.DeviceInfo), &info) == nil {
					audit.DeviceInfo = info
				}
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	type attemptCount struct {
		UserId int
		Count  int64
	}
	counts := make([]attemptCount, 0, len(ids))
	if err := DB.Model(&DeviceRewardAttempt{}).Select("user_id, COUNT(*) AS count").Where("user_id IN ?", ids).Group("user_id").Scan(&counts).Error; err != nil {
		return err
	}
	for _, row := range counts {
		if user := byID[row.UserId]; user != nil {
			user.RewardAudit.DeviceAttemptCount = row.Count
		}
	}
	bindingCounts := make([]attemptCount, 0, len(ids))
	if err := DB.Model(&DeviceBinding{}).Select("user_id, COUNT(*) AS count").Where("user_id IN ?", ids).Group("user_id").Scan(&bindingCounts).Error; err != nil {
		return err
	}
	for _, row := range bindingCounts {
		if user := byID[row.UserId]; user != nil {
			user.RewardAudit.DeviceBound = row.Count > 0
			user.RewardAudit.DeviceBindingCount = row.Count
		}
	}
	latestBindingIDs := DB.Model(&DeviceBinding{}).Select("MAX(id)").Where("user_id IN ?", ids).Group("user_id")
	bindings := make([]DeviceBinding, 0, len(ids))
	if err := DB.Where("id IN (?)", latestBindingIDs).Find(&bindings).Error; err != nil {
		return err
	}
	for _, binding := range bindings {
		user := byID[binding.UserId]
		if user == nil {
			continue
		}
		audit := user.RewardAudit
		audit.LatestBindingAt = binding.UpdatedAt
		if !audit.DeviceRewardGranted {
			audit.DeviceActivatedAt = binding.CreatedAt
			audit.DeviceActivationIP = binding.LatestClientIP
			audit.DeviceGatewayIP = binding.LatestGatewayIP
			audit.DeviceHash = binding.DeviceHash
			if binding.DeviceInfo != "" {
				var info map[string]any
				if common.Unmarshal([]byte(binding.DeviceInfo), &info) == nil {
					audit.DeviceInfo = info
				}
			}
		}
	}
	latestIDs := DB.Model(&DeviceRewardAttempt{}).Select("MAX(id)").Where("user_id IN ?", ids).Group("user_id")
	attempts := make([]DeviceRewardAttempt, 0, len(ids))
	if err := DB.Where("id IN (?)", latestIDs).Find(&attempts).Error; err != nil {
		return err
	}
	for _, attempt := range attempts {
		user := byID[attempt.UserId]
		if user == nil {
			continue
		}
		audit := user.RewardAudit
		audit.LatestAttemptAt = attempt.UpdatedAt
		audit.LatestAttemptOutcome = attempt.Outcome
		audit.LatestAttemptReason = attempt.Reason
		audit.LatestAttemptRisk = attempt.Risk
		audit.LatestAttemptStatus = attempt.HTTPStatus
		audit.LatestAttemptIP = attempt.ClientIP
		audit.LatestAttemptGateway = attempt.GatewayIP
		audit.LatestAnswerAttempt = attempt.AnswerAttemptId
		audit.LatestBindingRecorded = attempt.BindingRecorded
		audit.LatestAlreadyBound = attempt.AlreadyBound
		if !audit.DeviceRewardGranted && attempt.DeviceInfo != "" {
			var info map[string]any
			if common.Unmarshal([]byte(attempt.DeviceInfo), &info) == nil {
				audit.DeviceInfo = info
			}
		}
	}
	return nil
}

func GrantNewUserReward(userId int) (*RewardGrant, error) {
	return GrantNewUserRewardForIP(userId, "")
}

func GrantNewUserRewardForIP(userId int, clientIP string) (*RewardGrant, error) {
	if userId <= 0 {
		return nil, fmt.Errorf("invalid user")
	}
	if !common.NewUserRewardEnabled || common.NewUserRewardAmount <= 0 {
		return nil, ErrRewardDisabled
	}
	parsedIP := net.ParseIP(strings.TrimSpace(clientIP))
	if parsedIP == nil {
		return nil, ErrRewardIPRequired
	}
	clientIP = parsedIP.String()
	newUserRewardIPMu.Lock()
	defer newUserRewardIPMu.Unlock()
	return grantReward(userId, RewardTypeNewUser, "", 0, clientIP)
}

func reserveNewUserRewardIPSlotTx(tx *gorm.DB, userId int, clientIP string, now int64) (int, error) {
	clientIP = strings.TrimSpace(clientIP)
	if clientIP == "" {
		return 0, ErrRewardIPRequired
	}
	var existingGrants int64
	if err := tx.Model(&RewardGrant{}).
		Where("reward_type = ? AND status = ? AND client_ip = ?", RewardTypeNewUser, RewardStatusPaid, clientIP).
		Count(&existingGrants).Error; err != nil {
		return 0, err
	}
	if existingGrants >= NewUserRewardIPGrantLimit {
		return 0, ErrRewardIPLimit
	}
	startSlot := int(existingGrants) + 1
	if startSlot < 1 {
		startSlot = 1
	}
	for slot := startSlot; slot <= NewUserRewardIPGrantLimit; slot++ {
		candidate := &RewardIPGrantSlot{
			RewardType: RewardTypeNewUser,
			ClientIP:   clientIP,
			Slot:       slot,
			UserId:     userId,
			CreatedAt:  now,
		}
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(candidate)
		if result.Error != nil {
			return 0, result.Error
		}
		if result.RowsAffected == 1 {
			return slot, nil
		}
	}
	return 0, ErrRewardIPLimit
}

func grantReward(userId int, rewardType, deviceHash string, amount float64, clientIP string) (*RewardGrant, error) {
	now := common.GetTimestamp()
	localNow := time.Unix(now, 0).In(time.Local)
	dayStart := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.Local).Unix()
	quota := rewardCNYToQuota(amount)
	ticketId := ""
	if rewardType == RewardTypeNewUser && strings.TrimSpace(deviceHash) == "" {
		deviceHash = fmt.Sprintf("new-user:%d", userId)
		ticketId = fmt.Sprintf("new-user:%d", userId)
	}
	grant := &RewardGrant{
		UserId: userId, RewardType: rewardType, DeviceHash: deviceHash, Amount: amount,
		Quota: quota, Status: RewardStatusPaid, BizKey: fmt.Sprintf("new-user-reward:%s:%d", rewardType, userId),
		TicketId: ticketId, ClientIP: clientIP, CreatedAt: now,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if rewardType == RewardTypeNewUser {
			clientIP = strings.TrimSpace(clientIP)
			slot, err := reserveNewUserRewardIPSlotTx(tx, userId, clientIP, now)
			if err != nil {
				return err
			}
			if slot == 1 {
				amount = float64(common.NewUserRewardAmount)
			} else {
				amount = common.NewUserRepeatIPRewardAmount
				if amount < 0.5 {
					amount = 0.5
				}
			}
			quota = rewardCNYToQuota(amount)
			grant.Amount = amount
			grant.Quota = quota
		}
		if common.RewardDailyLimit > 0 {
			var awarded float64
			if err := tx.Model(&RewardGrant{}).Where("status = ? AND created_at >= ?", RewardStatusPaid, dayStart).Select("COALESCE(SUM(amount), 0)").Scan(&awarded).Error; err != nil {
				return err
			}
			if awarded+amount > float64(common.RewardDailyLimit) {
				return ErrRewardDailyLimit
			}
		}
		if err := tx.Create(grant).Error; err != nil {
			if isAnswerProvisionDuplicate(err) {
				return ErrRewardClaimed
			}
			return err
		}
		_, err := CreditGiftQuotaTx(tx, userId, quota, RewardTypeNewUser, grant.BizKey, giftQuotaExpiry(now))
		return err
	})
	if err != nil {
		return nil, err
	}
	if user, err := GetUserById(userId, false); err == nil && user != nil {
		_ = updateUserCache(*user)
	}
	return grant, nil
}

func rewardCNYToQuota(amount float64) int {
	if amount <= 0 || common.QuotaPerUnit <= 0 || operation_setting.USDExchangeRate <= 0 {
		return 0
	}
	return common.QuotaFromFloat(amount / operation_setting.USDExchangeRate * common.QuotaPerUnit)
}

func GetRewardStats(days int) ([]RewardStats, error) {
	if days <= 0 || days > 366 {
		days = 30
	}
	cutoff := time.Now().AddDate(0, 0, -days+1).Truncate(24 * time.Hour).Unix()
	stats := make([]RewardStats, 0)
	err := DB.Model(&RewardGrant{}).
		Select("DATE(FROM_UNIXTIME(created_at)) AS date, reward_type, COUNT(*) AS grant_count, COUNT(DISTINCT user_id) AS user_count, SUM(amount) AS amount, SUM(quota) AS quota").
		Where("status = ? AND created_at >= ?", RewardStatusPaid, cutoff).
		Group("date, reward_type").Order("date DESC, reward_type ASC").Scan(&stats).Error
	return stats, err
}

func GetRewardGrants(page, pageSize int, rewardType string, startAt, endAt int64) (*RewardGrantPage, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	query := DB.Model(&RewardGrant{})
	if rewardType = strings.TrimSpace(rewardType); rewardType != "" {
		query = query.Where("reward_type = ?", rewardType)
	}
	if startAt > 0 {
		query = query.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("created_at < ?", endAt)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	items := make([]*RewardGrant, 0)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, err
	}
	return &RewardGrantPage{Items: items, Total: total}, nil
}

func GetDeviceRewardAttempts(page, pageSize, userID int, outcome, reason string, startAt, endAt int64) (*DeviceRewardAttemptPage, error) {
	if page <= 0 {
		page = 1
	}
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 50
	}
	query := DB.Model(&DeviceRewardAttempt{})
	if userID > 0 {
		query = query.Where("user_id = ?", userID)
	}
	if outcome = strings.TrimSpace(outcome); outcome != "" {
		query = query.Where("outcome = ?", outcome)
	}
	if reason = strings.TrimSpace(reason); reason != "" {
		query = query.Where("reason = ?", reason)
	}
	if startAt > 0 {
		query = query.Where("created_at >= ?", startAt)
	}
	if endAt > 0 {
		query = query.Where("created_at < ?", endAt)
	}
	var total int64
	if err := query.Count(&total).Error; err != nil {
		return nil, err
	}
	items := make([]*DeviceRewardAttempt, 0)
	if err := query.Order("id DESC").Offset((page - 1) * pageSize).Limit(pageSize).Find(&items).Error; err != nil {
		return nil, err
	}
	return &DeviceRewardAttemptPage{Items: items, Total: total}, nil
}
