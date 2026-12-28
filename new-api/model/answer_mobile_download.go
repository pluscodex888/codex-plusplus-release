package model

import (
	"context"
	"fmt"
	"net/url"
	"strings"
)

const answerCodexMobileNormalizedName = "codex安卓主控端"

type answerMobileDownload struct {
	ExternalDownloadURL string `gorm:"column:external_download_url"`
}

// ResolveAnswerAndroidInstallerDownload reads the current published Android
// installer URL from the same Answer database field used by the download site.
// It intentionally performs the lookup on every request so package-sync updates
// take effect without rebuilding or redeploying the relay panel.
func ResolveAnswerAndroidInstallerDownload(ctx context.Context) (string, error) {
	if !AnswerIdentityEnabled() {
		return "", fmt.Errorf("%w: Answer identity database is unavailable", ErrDatabase)
	}

	item := &answerMobileDownload{}
	err := answerIdentityDB.WithContext(ctx).
		Table("download_recommendation").
		Select("external_download_url").
		Where("normalized_name = ?", answerCodexMobileNormalizedName).
		Where("platform = ?", "android").
		Where("status = ?", 3).
		Where("external_download_url <> ''").
		Order("published_at DESC").
		Order("updated_at DESC").
		Take(item).Error
	if err != nil {
		return "", fmt.Errorf("%w: current Answer Android installer is unavailable", ErrDatabase)
	}

	downloadURL := strings.TrimSpace(item.ExternalDownloadURL)
	parsed, err := url.Parse(downloadURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
		return "", fmt.Errorf("%w: current Answer Android installer URL is invalid", ErrDatabase)
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "github.com" || strings.HasSuffix(host, ".github.com") ||
		strings.HasSuffix(host, "githubusercontent.com") || strings.HasSuffix(host, "githubassets.com") {
		return "", fmt.Errorf("%w: current Answer Android installer URL is not a download-site CDN URL", ErrDatabase)
	}
	return parsed.String(), nil
}
