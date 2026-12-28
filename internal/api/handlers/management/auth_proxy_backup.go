package management

import (
	"encoding/json"
	"fmt"
	"strings"

	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/proxyutil"
)

func validateProxyBackupPatch(auth *coreauth.Auth, global string, fields map[string]json.RawMessage) error {
	clone := auth.Clone()
	if clone.Metadata == nil {
		clone.Metadata = make(map[string]any)
	}
	touched := false
	for key, raw := range fields {
		key = strings.TrimSpace(key)
		if !strings.HasPrefix(key, "proxy_backup_") {
			continue
		}
		touched = true
		switch key {
		case "proxy_backup_enabled":
			var value bool
			if strings.TrimSpace(string(raw)) == "null" || json.Unmarshal(raw, &value) != nil {
				return fmt.Errorf("proxy_backup_enabled must be boolean")
			}
			clone.Metadata[key] = value
		case "proxy_backup_url", "proxy_backup_mode":
			var value string
			if strings.TrimSpace(string(raw)) == "null" || json.Unmarshal(raw, &value) != nil {
				return fmt.Errorf("%s must be string", key)
			}
			value = strings.TrimSpace(value)
			if key == "proxy_backup_mode" && value != "auto" && value != "primary" && value != "backup" {
				return fmt.Errorf("proxy_backup_mode must be auto, primary or backup")
			}
			if key == "proxy_backup_url" && value != "" {
				setting, err := proxyutil.Parse(value)
				if err != nil || setting.Mode != proxyutil.ModeProxy {
					return fmt.Errorf("backup proxy requires an HTTP(S) or SOCKS5 URL")
				}
			}
			clone.Metadata[key] = value
		default:
			return fmt.Errorf("unknown or nested backup proxy field")
		}
	}
	if raw, ok := fields["proxy_url"]; ok {
		touched = true
		if json.Unmarshal(raw, &clone.ProxyURL) != nil {
			return fmt.Errorf("proxy_url must be string")
		}
	}
	if !touched {
		return nil
	}
	enabled, _ := clone.Metadata["proxy_backup_enabled"].(bool)
	mode, _ := clone.Metadata["proxy_backup_mode"].(string)
	if !enabled && mode == "backup" {
		return fmt.Errorf("enable backup proxy before selecting backup")
	}
	if enabled && !coreauth.ProxyBackupEnabled(clone, global) {
		return fmt.Errorf("backup proxy requires two distinct valid primary and backup proxy URLs")
	}
	return nil
}
