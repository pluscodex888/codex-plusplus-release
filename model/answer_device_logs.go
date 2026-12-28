package model

import (
	"archive/zip"
	"bytes"
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/gorm"
)

// AnswerUserDevice is the read-only projection used by the New API admin
// panel.  Device identity and diagnostic content remain owned by Answer.
type AnswerUserDevice struct {
	TerminalID        int64  `json:"terminal_id"`
	ComputerName      string `json:"computer_name"`
	CPUModel          string `json:"cpu_model"`
	OSVersion         string `json:"os_version"`
	AppVersion        string `json:"app_version"`
	CodexVersion      string `json:"codex_version"`
	DirectIP          string `json:"direct_ip"`
	LastSeenAt        int64  `json:"last_seen_at"`
	LastLogUploadedAt int64  `json:"last_log_uploaded_at"`
	AssociatedAt      int64  `json:"associated_at"`
	AssociationSource string `json:"association_source"`
}

type AnswerUserDeviceLog struct {
	ID          int64  `json:"id"`
	TerminalID  int64  `json:"terminal_id"`
	CreatedAt   int64  `json:"created_at"`
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	Level       string `json:"level"`
	Source      string `json:"source"`
	LineCount   int    `json:"line_count"`
	SizeBytes   int64  `json:"size_bytes"`
	UploadIP    string `json:"upload_ip"`
	Content     string `json:"content,omitempty"`
}

type answerDeviceTimeRow struct {
	TerminalID   int64     `gorm:"column:terminal_id"`
	ComputerName string    `gorm:"column:computer_name"`
	CPUModel     string    `gorm:"column:cpu_model"`
	OSVersion    string    `gorm:"column:os_version"`
	AppVersion   string    `gorm:"column:app_version"`
	CodexVersion string    `gorm:"column:codex_version"`
	DirectIP     string    `gorm:"column:direct_ip"`
	LastSeenAt   time.Time `gorm:"column:last_seen_at"`
	LastUploaded time.Time `gorm:"column:last_log_uploaded_at"`
	AssociatedAt time.Time `gorm:"column:associated_at"`
}

type answerDeviceLogRow struct {
	ID          int64     `gorm:"column:id"`
	TerminalID  int64     `gorm:"column:terminal_id"`
	CreatedAt   time.Time `gorm:"column:created_at"`
	PeriodStart time.Time `gorm:"column:period_start"`
	PeriodEnd   time.Time `gorm:"column:period_end"`
	Level       string    `gorm:"column:level"`
	Source      string    `gorm:"column:source"`
	LineCount   int       `gorm:"column:line_count"`
	SizeBytes   int64     `gorm:"column:size_bytes"`
	UploadIP    string    `gorm:"column:upload_ip"`
	Content     string    `gorm:"column:content"`
}

func answerUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func answerDeviceFromRow(row answerDeviceTimeRow, source string) AnswerUserDevice {
	return AnswerUserDevice{
		TerminalID: row.TerminalID, ComputerName: strings.TrimSpace(row.ComputerName),
		CPUModel: strings.TrimSpace(row.CPUModel), OSVersion: strings.TrimSpace(row.OSVersion),
		AppVersion: strings.TrimSpace(row.AppVersion), CodexVersion: strings.TrimSpace(row.CodexVersion),
		DirectIP: strings.TrimSpace(row.DirectIP), LastSeenAt: answerUnix(row.LastSeenAt),
		LastLogUploadedAt: answerUnix(row.LastUploaded), AssociatedAt: answerUnix(row.AssociatedAt),
		AssociationSource: source,
	}
}

// answerDeviceBindingUserIDs returns the stable Answer account id used by the
// binding table.  Normally the relay user has external_user_id populated by
// the Answer identity bridge.  Older/imported relay users can predate that
// mapping while still carrying the same verified email, so use a read-only
// email lookup as a compatibility fallback.  We never use a relay-local id as
// an Answer id: the two namespaces are intentionally different.
func answerDeviceBindingUserIDs(ctx context.Context, user *User) []string {
	if user == nil {
		return nil
	}
	ids := make([]string, 0, 2)
	seen := make(map[string]struct{}, 2)
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, ok := seen[value]; ok {
			return
		}
		seen[value] = struct{}{}
		ids = append(ids, value)
	}
	if user.ExternalUserID != nil {
		add(*user.ExternalUserID)
	}
	if strings.TrimSpace(user.Email) != "" {
		var answerID string
		err := answerIdentityDB.WithContext(ctx).Table("user").
			Select("id").Where("LOWER(e_mail) = LOWER(?)", strings.TrimSpace(user.Email)).
			Limit(1).Scan(&answerID).Error
		if err == nil {
			add(answerID)
		}
	}
	return ids
}

// ListAnswerUserDevices returns the Answer terminals attributed to a relay
// user. The durable account binding is authoritative; the reward claim is
// included for older accounts that have a claim before the attribution row.
func ListAnswerUserDevices(ctx context.Context, user *User) ([]AnswerUserDevice, error) {
	if !AnswerIdentityEnabled() || answerIdentityDB == nil {
		return nil, fmt.Errorf("%w: Answer identity database is unavailable", ErrDatabase)
	}
	if user == nil || user.Id <= 0 {
		return nil, fmt.Errorf("invalid user")
	}
	type deviceEntry struct {
		device AnswerUserDevice
		sortAt int64
	}
	byTerminal := make(map[int64]deviceEntry)
	for _, answerUserID := range answerDeviceBindingUserIDs(ctx, user) {
		rows := make([]answerDeviceTimeRow, 0)
		err := answerIdentityDB.WithContext(ctx).Raw(`
			SELECT b.terminal_id, t.computer_name, t.cpu_model, t.os_version,
			       t.app_version, t.codex_version, t.direct_ip, t.last_seen_at,
			       t.last_log_uploaded_at, b.bound_at AS associated_at
			FROM codex_account_device_binding b
			INNER JOIN codex_terminal t ON t.id = b.terminal_id
			WHERE b.user_id = ?
			ORDER BY b.bound_at DESC, b.id DESC`, answerUserID).Scan(&rows).Error
		if err != nil && !errorsIsMissingTable(err) {
			return nil, fmt.Errorf("%w: list Answer device bindings: %v", ErrDatabase, err)
		}
		for _, row := range rows {
			item := answerDeviceFromRow(row, "account_binding")
			byTerminal[item.TerminalID] = deviceEntry{device: item, sortAt: item.AssociatedAt}
		}
	}
	if tableErr := answerIdentityDB.WithContext(ctx).Migrator().HasTable("codex_device_reward_claim"); tableErr {
		rows := make([]answerDeviceTimeRow, 0)
		err := answerIdentityDB.WithContext(ctx).Raw(`
			SELECT c.terminal_id, t.computer_name, t.cpu_model, t.os_version,
			       t.app_version, t.codex_version, t.direct_ip, t.last_seen_at,
			       t.last_log_uploaded_at, c.created_at AS associated_at
			FROM codex_device_reward_claim c
			INNER JOIN codex_terminal t ON t.id = c.terminal_id
			WHERE c.relay_user_id = ?
			ORDER BY c.created_at DESC, c.id DESC`, user.Id).Scan(&rows).Error
		if err != nil {
			return nil, fmt.Errorf("%w: list Answer device claims: %v", ErrDatabase, err)
		}
		for _, row := range rows {
			item := answerDeviceFromRow(row, "device_reward_claim")
			if existing, ok := byTerminal[item.TerminalID]; !ok || item.AssociatedAt > existing.sortAt {
				byTerminal[item.TerminalID] = deviceEntry{device: item, sortAt: item.AssociatedAt}
			}
		}
	}
	result := make([]AnswerUserDevice, 0, len(byTerminal))
	for _, entry := range byTerminal {
		result = append(result, entry.device)
	}
	sortAnswerDevices(result)
	return result, nil
}

func sortAnswerDevices(items []AnswerUserDevice) {
	for i := 1; i < len(items); i++ {
		for j := i; j > 0 && (items[j].AssociatedAt > items[j-1].AssociatedAt ||
			(items[j].AssociatedAt == items[j-1].AssociatedAt && items[j].TerminalID < items[j-1].TerminalID)); j-- {
			items[j], items[j-1] = items[j-1], items[j]
		}
	}
}

func errorsIsMissingTable(err error) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "no such table") || strings.Contains(message, "doesn't exist") || strings.Contains(message, "does not exist")
}

func answerDeviceLogRows(ctx context.Context, terminalID int64, since time.Time) ([]answerDeviceLogRow, error) {
	rows := make([]answerDeviceLogRow, 0)
	err := answerIdentityDB.WithContext(ctx).Table("codex_terminal_log").Where("terminal_id = ? AND created_at >= ?", terminalID, since.UTC()).
		Order("created_at DESC").Order("id DESC").Limit(200).Find(&rows).Error
	if err != nil {
		return nil, fmt.Errorf("%w: list Answer terminal logs: %v", ErrDatabase, err)
	}
	return rows, nil
}

func answerLogView(row answerDeviceLogRow, includeContent bool) AnswerUserDeviceLog {
	content := ""
	if includeContent {
		content = row.Content
		if len(content) > 32*1024 {
			content = content[:32*1024] + "\n[preview truncated; download the log for the complete content]"
		}
	}
	return AnswerUserDeviceLog{ID: row.ID, TerminalID: row.TerminalID, CreatedAt: answerUnix(row.CreatedAt),
		PeriodStart: answerUnix(row.PeriodStart), PeriodEnd: answerUnix(row.PeriodEnd), Level: row.Level,
		Source: row.Source, LineCount: row.LineCount, SizeBytes: row.SizeBytes, UploadIP: row.UploadIP, Content: content}
}

func GetAnswerUserDeviceLogs(ctx context.Context, user *User, terminalID int64, hours int) ([]AnswerUserDeviceLog, error) {
	devices, err := ListAnswerUserDevices(ctx, user)
	if err != nil {
		return nil, err
	}
	allowed := false
	for _, device := range devices {
		if device.TerminalID == terminalID {
			allowed = true
			break
		}
	}
	if !allowed {
		return nil, gorm.ErrRecordNotFound
	}
	if hours <= 0 || hours > 24 {
		hours = 24
	}
	rows, err := answerDeviceLogRows(ctx, terminalID, time.Now().Add(-time.Duration(hours)*time.Hour))
	if err != nil {
		return nil, err
	}
	items := make([]AnswerUserDeviceLog, 0, len(rows))
	for _, row := range rows {
		items = append(items, answerLogView(row, true))
	}
	return items, nil
}

// BuildAnswerUserDeviceLogArchive creates a bounded, user-authorized ZIP.
// The full log text is kept only in this download response; list responses
// contain a preview to keep the admin dialog responsive.
func BuildAnswerUserDeviceLogArchive(ctx context.Context, user *User, terminalID int64) ([]byte, string, error) {
	devices, err := ListAnswerUserDevices(ctx, user)
	if err != nil {
		return nil, "", err
	}
	var device AnswerUserDevice
	found := false
	for _, item := range devices {
		if item.TerminalID == terminalID {
			device, found = item, true
			break
		}
	}
	if !found {
		return nil, "", gorm.ErrRecordNotFound
	}
	rows, err := answerDeviceLogRows(ctx, terminalID, time.Now().Add(-24*time.Hour))
	if err != nil {
		return nil, "", err
	}
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	for _, row := range rows {
		name := fmt.Sprintf("%d-%s.log", row.ID, safeAnswerLogName(row.Source))
		entry, createErr := zw.Create(name)
		if createErr != nil {
			return nil, "", fmt.Errorf("%w: create log archive entry: %v", ErrDatabase, createErr)
		}
		if _, writeErr := entry.Write([]byte(row.Content)); writeErr != nil {
			return nil, "", fmt.Errorf("%w: write log archive entry: %v", ErrDatabase, writeErr)
		}
	}
	if err := zw.Close(); err != nil {
		return nil, "", fmt.Errorf("%w: close log archive: %v", ErrDatabase, err)
	}
	name := fmt.Sprintf("answer-device-%d-%s-24h.zip", device.TerminalID, safeAnswerLogName(device.ComputerName))
	return out.Bytes(), name, nil
}

func safeAnswerLogName(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return "device"
	}
	value = filepath.Base(value)
	value = strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '_'
	}, value)
	if value == "" || value == "." || value == ".." {
		return "device"
	}
	return value
}
