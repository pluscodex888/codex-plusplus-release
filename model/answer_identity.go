package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

const (
	answerIdentityProvider = "answer"

	answerRoleUser      = 1
	answerRoleAdmin     = 2
	answerRoleModerator = 3

	answerUserStatusAvailable = 1
	answerEmailStatusVerified = 1
)

var (
	answerIdentityEnabled bool
	answerIdentityDB      *gorm.DB
)

type answerIdentityUser struct {
	ID                         string `gorm:"column:id"`
	Username                   string `gorm:"column:username"`
	Pass                       string `gorm:"column:pass"`
	EMail                      string `gorm:"column:e_mail"`
	MailStatus                 int    `gorm:"column:mail_status"`
	Status                     int    `gorm:"column:status"`
	DisplayName                string `gorm:"column:display_name"`
	AuthVersion                int64  `gorm:"column:auth_version"`
	EnterpriseSecurityRevision int64  `gorm:"column:enterprise_security_revision"`
}

func (answerIdentityUser) TableName() string {
	return "user"
}

type answerIdentityUserRoleRel struct {
	UserID string `gorm:"column:user_id"`
	RoleID int    `gorm:"column:role_id"`
}

func (answerIdentityUserRoleRel) TableName() string {
	return "user_role_rel"
}

type answerIdentityVerifyResponse struct {
	Code int `json:"code"`
	Data *struct {
		ID string `json:"id"`
	} `json:"data"`
}

func InitAnswerIdentity() error {
	dsn := strings.TrimSpace(os.Getenv("ANSWER_AUTH_DSN"))
	answerIdentityEnabled = common.GetEnvOrDefaultBool("ANSWER_AUTH_ENABLED", false) || dsn != ""
	if !answerIdentityEnabled {
		return nil
	}
	if dsn == "" {
		return fmt.Errorf("ANSWER_AUTH_DSN is required when ANSWER_AUTH_ENABLED=true")
	}
	db, err := openAnswerIdentityDB(dsn)
	if err != nil {
		return err
	}
	sqlDB, err := db.DB()
	if err != nil {
		return err
	}
	sqlDB.SetMaxIdleConns(common.GetEnvOrDefault("ANSWER_AUTH_SQL_MAX_IDLE_CONNS", 2))
	sqlDB.SetMaxOpenConns(common.GetEnvOrDefault("ANSWER_AUTH_SQL_MAX_OPEN_CONNS", 10))
	sqlDB.SetConnMaxLifetime(time.Second * time.Duration(common.GetEnvOrDefault("ANSWER_AUTH_SQL_MAX_LIFETIME", 60)))
	answerIdentityDB = db
	common.SysLog("Answer identity provider enabled")
	return nil
}

func openAnswerIdentityDB(dsn string) (*gorm.DB, error) {
	if answerIdentitySQLitePath(dsn) != "" {
		common.SysLog("using SQLite as Answer identity database")
		return gorm.Open(sqlite.Open(answerIdentitySQLitePath(dsn)), &gorm.Config{
			PrepareStmt: true,
		})
	}
	db, _, err := chooseDB("ANSWER_AUTH_DSN", false)
	return db, err
}

func answerIdentitySQLitePath(dsn string) string {
	dsn = strings.TrimSpace(dsn)
	lower := strings.ToLower(dsn)
	switch {
	case strings.HasPrefix(lower, "sqlite://"):
		return strings.TrimSpace(dsn[len("sqlite://"):])
	case strings.HasPrefix(lower, "sqlite:"):
		return strings.TrimSpace(dsn[len("sqlite:"):])
	case strings.HasSuffix(lower, ".db"):
		return dsn
	}
	return ""
}

func AnswerIdentityEnabled() bool {
	return answerIdentityEnabled && answerIdentityDB != nil
}

func AnswerIdentitySiteURL() string {
	return strings.TrimRight(strings.TrimSpace(os.Getenv("ANSWER_AUTH_SITE_URL")), "/")
}

func AnswerIdentityRegisterURL() string {
	if registerURL := strings.TrimSpace(os.Getenv("ANSWER_AUTH_REGISTER_URL")); registerURL != "" {
		return registerURL
	}
	if siteURL := AnswerIdentitySiteURL(); siteURL != "" {
		return siteURL + "/users/register"
	}
	return ""
}

func AnswerIdentityVerifyURL() string {
	if verifyURL := strings.TrimSpace(os.Getenv("ANSWER_AUTH_VERIFY_URL")); verifyURL != "" {
		return verifyURL
	}
	if siteURL := AnswerIdentitySiteURL(); siteURL != "" {
		return siteURL + "/answer/api/v1/user/info"
	}
	return ""
}

func AnswerIdentityAllowUnlinkedLocalUsers() bool {
	return common.GetEnvOrDefaultBool("ANSWER_AUTH_ALLOW_UNLINKED_LOCAL_USERS", false)
}

func AnswerIdentityRequiresLinkedUsers() bool {
	return AnswerIdentityEnabled() && !AnswerIdentityAllowUnlinkedLocalUsers()
}

type AnswerEnterpriseIdentityContext struct {
	AccountID        string
	AuthVersion      int64
	SecurityRevision int64
}

// GetAnswerEnterpriseIdentityContext resolves the live Answer security
// revisions for a logged-in Relay user. Association writes must never trust
// browser-supplied account identifiers or revisions.
func GetAnswerEnterpriseIdentityContext(localUserID int) (AnswerEnterpriseIdentityContext, error) {
	if !AnswerIdentityEnabled() || localUserID <= 0 {
		return AnswerEnterpriseIdentityContext{}, ErrInvalidCredentials
	}
	localUser := &User{}
	if err := DB.First(localUser, "id = ?", localUserID).Error; err != nil || !isAnswerLinkedUser(localUser) {
		return AnswerEnterpriseIdentityContext{}, ErrInvalidCredentials
	}
	answerUser, err := getAnswerIdentityUserByID(*localUser.ExternalUserID)
	if err != nil {
		return AnswerEnterpriseIdentityContext{}, err
	}
	if answerUser.Status != answerUserStatusAvailable || answerUser.MailStatus != answerEmailStatusVerified ||
		answerUser.AuthVersion <= 0 || answerUser.EnterpriseSecurityRevision < 0 {
		return AnswerEnterpriseIdentityContext{}, ErrInvalidCredentials
	}
	return AnswerEnterpriseIdentityContext{AccountID: answerUser.ID, AuthVersion: answerUser.AuthVersion,
		SecurityRevision: answerUser.EnterpriseSecurityRevision}, nil
}

func AuthenticateWithAnswerIdentity(account string, password string) (*User, error) {
	if !AnswerIdentityEnabled() {
		return nil, ErrInvalidCredentials
	}
	account = strings.TrimSpace(account)
	if account == "" || password == "" {
		return nil, ErrUserEmptyCredentials
	}
	answerUser, err := getAnswerIdentityUserByAccount(account)
	if err != nil {
		return nil, err
	}
	if answerUser.Pass == "" || !common.ValidatePasswordAndHash(password, answerUser.Pass) {
		return nil, ErrInvalidCredentials
	}
	return syncAnswerIdentityUser(answerUser)
}

func AuthenticateWithAnswerToken(ctx context.Context, answerToken string) (*User, error) {
	if !AnswerIdentityEnabled() {
		return nil, ErrInvalidCredentials
	}
	answerUser, err := getAnswerIdentityUserByToken(ctx, answerToken)
	if err != nil {
		return nil, err
	}
	return syncAnswerIdentityUser(answerUser)
}

func RefreshAnswerLinkedUser(localUserID int) (*User, error) {
	if !AnswerIdentityEnabled() || localUserID == 0 {
		return nil, nil
	}
	localUser := &User{}
	if err := DB.First(localUser, "id = ?", localUserID).Error; err != nil {
		return nil, err
	}
	if !isAnswerLinkedUser(localUser) {
		return localUser, nil
	}
	if !answerIdentitySyncDue(localUser.ExternalSyncedAt) {
		return localUser, nil
	}
	answerUser, err := getAnswerIdentityUserByID(*localUser.ExternalUserID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return disableAnswerLinkedUser(localUser)
		}
		return nil, err
	}
	return syncAnswerIdentityUserWithLocal(answerUser, localUser)
}

func getAnswerIdentityUserByAccount(account string) (*answerIdentityUser, error) {
	user := &answerIdentityUser{}
	email := NormalizeEmail(account)
	err := answerIdentityDB.
		Where("username = ? OR LOWER(e_mail) = ?", account, email).
		First(user).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	return user, nil
}

func getAnswerIdentityUserByID(answerUserID string) (*answerIdentityUser, error) {
	user := &answerIdentityUser{}
	return user, answerIdentityDB.First(user, "id = ?", answerUserID).Error
}

func getAnswerIdentityUserByToken(ctx context.Context, answerToken string) (*answerIdentityUser, error) {
	answerToken = strings.TrimSpace(strings.TrimPrefix(answerToken, "Bearer "))
	if answerToken == "" {
		return nil, ErrUserEmptyCredentials
	}
	verifyURL := AnswerIdentityVerifyURL()
	if verifyURL == "" {
		return nil, ErrInvalidCredentials
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, verifyURL, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+answerToken)

	client := &http.Client{
		Timeout: time.Second * time.Duration(common.GetEnvOrDefault("ANSWER_AUTH_HTTP_TIMEOUT_SECONDS", 5)),
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, ErrInvalidCredentials
	}

	payload := answerIdentityVerifyResponse{}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	if payload.Code != http.StatusOK || payload.Data == nil || strings.TrimSpace(payload.Data.ID) == "" {
		return nil, ErrInvalidCredentials
	}

	user, err := getAnswerIdentityUserByID(payload.Data.ID)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrInvalidCredentials
		}
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	return user, nil
}

func getAnswerIdentityRoleID(answerUserID string) (int, error) {
	roleIDs := make([]int, 0, 2)
	err := answerIdentityDB.
		Model(&answerIdentityUserRoleRel{}).
		Where("user_id = ?", answerUserID).
		Pluck("role_id", &roleIDs).Error
	if err != nil {
		return 0, err
	}
	for _, roleID := range roleIDs {
		if roleID == answerRoleAdmin {
			return answerRoleAdmin, nil
		}
	}
	for _, roleID := range roleIDs {
		if roleID == answerRoleModerator {
			return answerRoleModerator, nil
		}
	}
	return answerRoleUser, nil
}

func syncAnswerIdentityUser(answerUser *answerIdentityUser) (*User, error) {
	localUser, err := findLocalUserForAnswerIdentity(answerUser)
	if err != nil {
		return nil, err
	}
	return syncAnswerIdentityUserWithLocal(answerUser, localUser)
}

func syncAnswerIdentityUserWithLocal(answerUser *answerIdentityUser, localUser *User) (*User, error) {
	roleID, err := getAnswerIdentityRoleID(answerUser.ID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDatabase, err)
	}
	now := time.Now().Unix()
	status := mapAnswerIdentityStatus(answerUser)
	role := mapAnswerIdentityRole(roleID)
	provider := answerIdentityProvider
	externalUserID := answerUser.ID
	email := NormalizeEmail(answerUser.EMail)

	if localUser == nil || localUser.Id == 0 {
		email = claimableAnswerIdentityEmail(email, 0)
		username := uniqueAnswerIdentityUsername(answerUser, 0)
		if username == "" {
			return nil, fmt.Errorf("failed to allocate local username for answer user %s", answerUser.ID)
		}
		localUser = &User{
			Username:         username,
			Password:         "",
			DisplayName:      answerIdentityDisplayName(answerUser),
			Role:             role,
			Status:           status,
			Email:            email,
			Group:            "default",
			IdentityProvider: &provider,
			ExternalUserID:   &externalUserID,
			ExternalRoleID:   roleID,
			ExternalSyncedAt: now,
		}
		defaultSetting := dto.UserSetting{}
		localUser.SetSetting(defaultSetting)
		if err := localUser.Insert(0); err != nil {
			return nil, err
		}
		return localUser, nil
	}

	updates := map[string]interface{}{
		"display_name":       answerIdentityDisplayName(answerUser),
		"role":               role,
		"status":             status,
		"identity_provider":  provider,
		"external_user_id":   externalUserID,
		"external_role_id":   roleID,
		"external_synced_at": now,
	}
	if email = claimableAnswerIdentityEmail(email, localUser.Id); email != "" {
		updates["email"] = email
	}
	if username := uniqueAnswerIdentityUsername(answerUser, localUser.Id); username != "" {
		updates["username"] = username
	}
	if localUser.Role != role {
		currentSetting := localUser.GetSetting()
		if sidebar := generateDefaultSidebarConfigForRole(role); sidebar != "" {
			currentSetting.SidebarModules = sidebar
			localUser.SetSetting(currentSetting)
			updates["setting"] = localUser.Setting
		}
	}
	if err := DB.Model(localUser).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := DB.First(localUser, "id = ?", localUser.Id).Error; err != nil {
		return nil, err
	}
	if err := updateUserCache(*localUser); err != nil {
		return nil, err
	}
	return localUser, nil
}

func findLocalUserForAnswerIdentity(answerUser *answerIdentityUser) (*User, error) {
	provider := answerIdentityProvider
	localUser := &User{}
	err := DB.Where("identity_provider = ? AND external_user_id = ?", provider, answerUser.ID).First(localUser).Error
	if err == nil {
		return localUser, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	if email := NormalizeEmail(answerUser.EMail); email != "" {
		err = DB.Where("LOWER(email) = ?", email).First(localUser).Error
		if err == nil && answerIdentityClaimable(localUser, answerUser.ID) {
			return localUser, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	if username := strings.TrimSpace(answerUser.Username); username != "" {
		err = DB.Where("username = ?", username).First(localUser).Error
		if err == nil && answerIdentityClaimable(localUser, answerUser.ID) {
			return localUser, nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}

	return nil, nil
}

func answerIdentityClaimable(user *User, answerUserID string) bool {
	if user.IdentityProvider == nil || strings.TrimSpace(*user.IdentityProvider) == "" {
		return true
	}
	if *user.IdentityProvider != answerIdentityProvider {
		return false
	}
	return user.ExternalUserID == nil || *user.ExternalUserID == "" || *user.ExternalUserID == answerUserID
}

func isAnswerLinkedUser(user *User) bool {
	return user != nil &&
		user.IdentityProvider != nil &&
		*user.IdentityProvider == answerIdentityProvider &&
		user.ExternalUserID != nil &&
		*user.ExternalUserID != ""
}

func IsAnswerIdentityUser(user *User) bool {
	return isAnswerLinkedUser(user)
}

func answerIdentitySyncDue(lastSyncedAt int64) bool {
	interval := int64(common.GetEnvOrDefault("ANSWER_AUTH_SYNC_INTERVAL_SECONDS", 30))
	if interval <= 0 {
		return true
	}
	return time.Now().Unix()-lastSyncedAt >= interval
}

func disableAnswerLinkedUser(user *User) (*User, error) {
	updates := map[string]interface{}{
		"status":             common.UserStatusDisabled,
		"external_synced_at": time.Now().Unix(),
	}
	if err := DB.Model(user).Updates(updates).Error; err != nil {
		return nil, err
	}
	if err := DB.First(user, "id = ?", user.Id).Error; err != nil {
		return nil, err
	}
	if err := updateUserCache(*user); err != nil {
		return nil, err
	}
	return user, nil
}

func mapAnswerIdentityRole(answerRoleID int) int {
	switch answerRoleID {
	case answerRoleAdmin:
		return common.RoleRootUser
	case answerRoleModerator:
		return common.RoleAdminUser
	default:
		return common.RoleCommonUser
	}
}

func mapAnswerIdentityStatus(answerUser *answerIdentityUser) int {
	if answerUser.Status != answerUserStatusAvailable {
		return common.UserStatusDisabled
	}
	if common.GetEnvOrDefaultBool("ANSWER_AUTH_REQUIRE_VERIFIED_EMAIL", false) &&
		answerUser.MailStatus != answerEmailStatusVerified {
		return common.UserStatusDisabled
	}
	return common.UserStatusEnabled
}

func answerIdentityDisplayName(answerUser *answerIdentityUser) string {
	displayName := strings.TrimSpace(answerUser.DisplayName)
	if displayName == "" {
		displayName = strings.TrimSpace(answerUser.Username)
	}
	if displayName == "" {
		displayName = NormalizeEmail(answerUser.EMail)
	}
	if displayName == "" {
		displayName = "Answer User"
	}
	return trimRunes(displayName, 20)
}

func uniqueAnswerIdentityUsername(answerUser *answerIdentityUser, excludeUserID int) string {
	base := strings.TrimSpace(answerUser.Username)
	if base == "" {
		base = strings.Split(NormalizeEmail(answerUser.EMail), "@")[0]
	}
	if base == "" || len([]rune(base)) > UserNameMaxLength {
		base = "answer" + answerUser.ID
	}
	base = trimRunes(base, UserNameMaxLength)
	if answerIdentityUsernameAvailable(base, excludeUserID) {
		return base
	}
	prefix := trimRunes("answer"+answerUser.ID, UserNameMaxLength)
	if answerIdentityUsernameAvailable(prefix, excludeUserID) {
		return prefix
	}
	for i := 1; i <= 99; i++ {
		suffix := fmt.Sprintf("%02d", i)
		candidate := trimRunes(prefix, UserNameMaxLength-len(suffix)) + suffix
		if answerIdentityUsernameAvailable(candidate, excludeUserID) {
			return candidate
		}
	}
	return ""
}

func answerIdentityUsernameAvailable(username string, excludeUserID int) bool {
	if strings.TrimSpace(username) == "" {
		return false
	}
	query := DB.Unscoped().Model(&User{}).Where("username = ?", username)
	if excludeUserID > 0 {
		query = query.Where("id <> ?", excludeUserID)
	}
	var count int64
	return query.Count(&count).Error == nil && count == 0
}

func claimableAnswerIdentityEmail(email string, excludeUserID int) string {
	email = NormalizeEmail(email)
	if email == "" {
		return ""
	}
	available, err := IsEmailAvailable(email, excludeUserID)
	if err != nil || !available {
		return ""
	}
	return email
}

func trimRunes(s string, max int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= max {
		return string(runes)
	}
	return string(runes[:max])
}
