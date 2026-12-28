package service

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// Configuration is operator supplied, never accepted from a project request.
// It is deliberately independent of disposable Git checkout/cache directories.
func ConfiguredTeamProjectBlobStore(db *gorm.DB) (*TeamProjectBlobStore, error) {
	name := strings.TrimSpace(os.Getenv("TEAM_PROJECT_OBJECT_STORE_CONFIG"))
	if name == "" {
		return nil, teamProtocolError("team_object_store_unconfigured", 409, "project object storage is not configured")
	}
	if !filepath.IsAbs(name) {
		return nil, teamProtocolError("team_object_store_config_invalid", 409, "project object storage configuration is invalid")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, teamProtocolError("team_object_store_config_unavailable", 409, "project object storage configuration is unavailable")
	}
	defer f.Close()
	body, err := io.ReadAll(io.LimitReader(f, 65537))
	var config struct {
		Schema            string `json:"schema"`
		Root              string `json:"root"`
		MaxObjectBytes    int64  `json:"max_object_bytes"`
		ProjectQuotaBytes int64  `json:"project_quota_bytes"`
		TotalQuotaBytes   int64  `json:"total_quota_bytes"`
		ReserveBytes      int64  `json:"reserve_bytes"`
	}
	if err != nil || len(body) > 65536 || common.ValidateJSONNoDuplicateObjectKeys(body) != nil || common.DecodeJsonStrict(body, &config) != nil || config.Schema != "team.project.object.store.v1" {
		return nil, teamProtocolError("team_object_store_config_invalid", 409, "project object storage configuration is invalid")
	}
	var codec TeamProjectBlobCodec
	if strings.TrimSpace(os.Getenv("TEAM_PROJECT_OBJECT_KEYRING_FILE")) != "" {
		loaded, loadErr := LoadTeamProjectObjectKeyringCodec()
		if loadErr != nil {
			return nil, loadErr
		}
		codec = loaded
	}
	return NewTeamProjectBlobStore(db, TeamProjectBlobConfig{
		Root: config.Root, MaxObjectBytes: config.MaxObjectBytes,
		ProjectQuotaBytes: config.ProjectQuotaBytes, TotalQuotaBytes: config.TotalQuotaBytes,
		ReserveBytes: config.ReserveBytes, LeaseDuration: 45 * time.Second,
	}, codec)
}
