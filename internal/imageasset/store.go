package imageasset

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const DefaultTTL = 24 * time.Hour

// assetIDPattern covers both image and generic file assets.  The historical
// image ID shape is retained so existing /v1/images links remain valid.
var assetIDPattern = regexp.MustCompile(`^(img|file)_([0-9]{10})_([a-f0-9]{32})$`)
var cleanupOnce sync.Once

var ErrDomainChangeBlocked = errors.New("image delivery domain can only change while disabled and no assets remain")

type Config struct {
	Enabled        bool
	StorageDir     string
	PublicBaseURL  string
	CanonicalHost  string
	DomainRevision uint64
	SigningKey     []byte
	TTL            time.Duration
}

type ControlStatus struct {
	Enabled          bool   `json:"enabled"`
	Configured       bool   `json:"configured"`
	Source           string `json:"source"`
	Locked           bool   `json:"locked"`
	PublicBaseURL    string `json:"public_base_url,omitempty"`
	DomainRevision   uint64 `json:"domain_revision,omitempty"`
	AssetTTLSeconds  int64  `json:"asset_ttl_seconds"`
	MaxParallelRange int    `json:"max_parallel_ranges"`
	DisabledBehavior string `json:"disabled_behavior"`
}

type controlFile struct {
	Enabled        bool   `json:"enabled"`
	PublicBaseURL  string `json:"public_base_url,omitempty"`
	DomainRevision uint64 `json:"domain_revision,omitempty"`
	UpdatedAtMS    int64  `json:"updated_at_ms"`
}

type Descriptor struct {
	Mode           string `json:"mode"`
	Protocol       string `json:"protocol"`
	Kind           string `json:"kind"`
	AssetID        string `json:"asset_id"`
	ImageID        string `json:"image_id"`
	Ticket         string `json:"ticket"`
	ExpiresAt      int64  `json:"expires_at"`
	DomainRevision uint64 `json:"domain_revision"`
	MimeType       string `json:"mime_type"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256"`
}

type metadata struct {
	ImageID        string `json:"image_id"`
	Kind           string `json:"kind"`
	RelativePath   string `json:"relative_path"`
	MimeType       string `json:"mime_type"`
	SizeBytes      int64  `json:"size_bytes"`
	SHA256         string `json:"sha256"`
	CreatedAt      int64  `json:"created_at"`
	ExpiresAt      int64  `json:"expires_at"`
	DomainRevision uint64 `json:"domain_revision"`
}

type ticketPayload struct {
	ImageID        string `json:"image_id"`
	CanonicalHost  string `json:"host"`
	DomainRevision uint64 `json:"domain_revision"`
	ExpiresAt      int64  `json:"expires_at"`
}

func LoadConfigFromEnv() (Config, error) {
	config := Config{TTL: DefaultTTL}
	defaultEnabled := enabledValue(os.Getenv("IMAGE_DELIVERY_ENABLED"))
	storageDir := strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_STORAGE_DIR"))
	publicBaseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_PUBLIC_BASE_URL")), "/")
	domainRevisionRaw := strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_DOMAIN_REVISION"))
	keyFile := strings.TrimSpace(os.Getenv("IMAGE_DELIVERY_SIGNING_KEY_FILE"))
	if storageDir == "" && publicBaseURL == "" && domainRevisionRaw == "" && keyFile == "" {
		return config, nil
	}
	config.StorageDir = storageDir
	config.PublicBaseURL = publicBaseURL
	config.DomainRevision, _ = strconv.ParseUint(domainRevisionRaw, 10, 64)
	if config.StorageDir == "" || config.PublicBaseURL == "" || config.DomainRevision == 0 || keyFile == "" {
		return Config{}, errors.New("image delivery configuration is incomplete")
	}
	key, err := os.ReadFile(keyFile)
	if err != nil {
		return Config{}, fmt.Errorf("read image delivery signing key: %w", err)
	}
	key = []byte(strings.TrimSpace(string(key)))
	if len(key) < 32 {
		return Config{}, errors.New("image delivery signing key is too short")
	}
	config.SigningKey = key
	if err = os.MkdirAll(config.StorageDir, 0o750); err != nil {
		return Config{}, fmt.Errorf("create image delivery storage: %w", err)
	}
	config.Enabled = defaultEnabled
	if data, readErr := os.ReadFile(controlPath(config)); readErr == nil {
		var state controlFile
		if json.Unmarshal(data, &state) != nil {
			return Config{}, errors.New("image delivery control state is invalid")
		}
		config.Enabled = state.Enabled
		if state.PublicBaseURL != "" {
			config.PublicBaseURL = strings.TrimRight(strings.TrimSpace(state.PublicBaseURL), "/")
		}
		if state.DomainRevision > 0 {
			config.DomainRevision = state.DomainRevision
		}
	} else if !errors.Is(readErr, os.ErrNotExist) {
		return Config{}, fmt.Errorf("read image delivery control state: %w", readErr)
	}
	canonicalHost, err := validatePublicBaseURL(config.PublicBaseURL)
	if err != nil {
		return Config{}, err
	}
	config.CanonicalHost = canonicalHost
	return config, nil
}

func GetControlStatus() (ControlStatus, error) {
	config, err := LoadConfigFromEnv()
	status := ControlStatus{
		Source: "environment_default", AssetTTLSeconds: int64(DefaultTTL / time.Second),
		MaxParallelRange: 4, DisabledBehavior: "legacy_inline",
	}
	if err != nil {
		return status, err
	}
	if config.StorageDir == "" {
		return status, nil
	}
	status.Configured = true
	status.Enabled = config.Enabled
	status.PublicBaseURL = config.PublicBaseURL
	status.DomainRevision = config.DomainRevision
	if _, statErr := os.Stat(controlPath(config)); statErr == nil {
		status.Source = "management"
	}
	return status, nil
}

func SetEnabled(enabled bool, now time.Time) (ControlStatus, error) {
	return UpdateControl(&enabled, nil, now)
}

func UpdateControl(enabled *bool, publicBaseURL *string, now time.Time) (ControlStatus, error) {
	config, err := LoadConfigFromEnv()
	if err != nil {
		return ControlStatus{}, err
	}
	if config.StorageDir == "" || len(config.SigningKey) < 32 {
		return ControlStatus{}, errors.New("image delivery prerequisites are incomplete")
	}
	nextEnabled := config.Enabled
	if enabled != nil {
		nextEnabled = *enabled
	}
	nextBaseURL := config.PublicBaseURL
	nextRevision := config.DomainRevision
	if publicBaseURL != nil {
		candidate := strings.TrimRight(strings.TrimSpace(*publicBaseURL), "/")
		if _, validateErr := validatePublicBaseURL(candidate); validateErr != nil {
			return ControlStatus{}, validateErr
		}
		if candidate != config.PublicBaseURL {
			if config.Enabled || nextEnabled {
				return ControlStatus{}, ErrDomainChangeBlocked
			}
			_, _, _ = CleanupExpired(config, now)
			stats, statsErr := CollectStats(config, now.Add(-time.Hour), now, now)
			if statsErr != nil {
				return ControlStatus{}, statsErr
			}
			if stats.Summary.CurrentFiles > 0 {
				return ControlStatus{}, ErrDomainChangeBlocked
			}
			nextBaseURL = candidate
			nextRevision++
			if nextRevision == 0 {
				nextRevision = 1
			}
		}
	}
	data, err := json.Marshal(controlFile{
		Enabled: nextEnabled, PublicBaseURL: nextBaseURL,
		DomainRevision: nextRevision, UpdatedAtMS: now.UnixMilli(),
	})
	if err != nil {
		return ControlStatus{}, err
	}
	if err = atomicWrite(controlPath(config), data, 0o640); err != nil {
		return ControlStatus{}, fmt.Errorf("write image delivery control state: %w", err)
	}
	if nextEnabled {
		config.Enabled = true
		StartCleanupLoop(config, nil)
	}
	return GetControlStatus()
}

func validatePublicBaseURL(publicBaseURL string) (string, error) {
	parsed, err := url.Parse(publicBaseURL)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.Path != "" || parsed.Port() != "" {
		return "", errors.New("image delivery public base URL is invalid")
	}
	if net.ParseIP(parsed.Hostname()) != nil || !strings.Contains(parsed.Hostname(), ".") {
		return "", errors.New("image delivery public base URL must use a DNS hostname")
	}
	return strings.ToLower(parsed.Hostname()), nil
}

func Save(config Config, data []byte, declaredMIME string, now time.Time) (Descriptor, error) {
	return save(config, data, declaredMIME, now, "image")
}

// SaveFile stores a file returned by the server-assistant runtime.  It uses
// the same signed store as images, but keeps a file-prefixed ID and a narrow
// MIME allowlist so an arbitrary URL or executable cannot be turned into an
// asset by this callback.
func SaveFile(config Config, data []byte, declaredMIME string, now time.Time) (Descriptor, error) {
	return save(config, data, declaredMIME, now, "file")
}

// PublicURL returns the signed URL that can be placed in an API response.
// The route is selected from the persisted kind; callers must not substitute a
// caller-controlled path or remote host here.
func PublicURL(config Config, descriptor Descriptor) string {
	base := strings.TrimRight(strings.TrimSpace(config.PublicBaseURL), "/")
	prefix := "/v1/images/"
	if descriptor.Kind == "file" || strings.HasPrefix(descriptor.ImageID, "file_") {
		prefix = "/v1/files/"
	}
	return fmt.Sprintf("%s%s%s?ticket=%s&expires=%d", base, prefix, descriptor.ImageID, url.QueryEscape(descriptor.Ticket), descriptor.ExpiresAt)
}

func save(config Config, data []byte, declaredMIME string, now time.Time, kind string) (Descriptor, error) {
	if !config.Enabled || len(config.SigningKey) < 32 {
		return Descriptor{}, errors.New("asset delivery is not enabled")
	}
	if len(data) == 0 {
		return Descriptor{}, errors.New("asset payload is empty")
	}
	var mimeType, extension string
	var err error
	if kind == "file" {
		mimeType, extension, err = detectFileType(data, declaredMIME)
	} else {
		mimeType, extension, err = detectImageType(data, declaredMIME)
	}
	if err != nil {
		return Descriptor{}, err
	}
	random := make([]byte, 16)
	if _, err = rand.Read(random); err != nil {
		return Descriptor{}, fmt.Errorf("generate image ID: %w", err)
	}
	now = now.UTC()
	prefix := "img"
	if kind == "file" {
		prefix = "file"
	}
	imageID := fmt.Sprintf("%s_%s_%s", prefix, now.Format("2006010215"), hex.EncodeToString(random))
	relativeDir := filepath.Join(now.Format("2006"), now.Format("01"), now.Format("02"), now.Format("15"))
	absoluteDir := filepath.Join(config.StorageDir, relativeDir)
	if err = os.MkdirAll(absoluteDir, 0o750); err != nil {
		return Descriptor{}, fmt.Errorf("create image hour directory: %w", err)
	}
	relativePath := filepath.Join(relativeDir, imageID+extension)
	absolutePath := filepath.Join(config.StorageDir, relativePath)
	if err = atomicWrite(absolutePath, data, 0o640); err != nil {
		return Descriptor{}, err
	}
	digest := sha256.Sum256(data)
	expiresAt := now.Add(config.TTL).Unix()
	meta := metadata{
		ImageID: imageID, Kind: kind, RelativePath: relativePath, MimeType: mimeType,
		SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(digest[:]),
		CreatedAt: now.Unix(), ExpiresAt: expiresAt, DomainRevision: config.DomainRevision,
	}
	metaBytes, err := json.Marshal(meta)
	if err != nil {
		_ = os.Remove(absolutePath)
		return Descriptor{}, err
	}
	if err = os.MkdirAll(filepath.Join(config.StorageDir, "metadata"), 0o750); err != nil {
		_ = os.Remove(absolutePath)
		return Descriptor{}, err
	}
	if err = atomicWrite(metadataPath(config, imageID), metaBytes, 0o640); err != nil {
		_ = os.Remove(absolutePath)
		return Descriptor{}, err
	}
	_ = recordEvent(config, eventRecord{TimestampMS: now.UnixMilli(), Type: "generated", Files: 1, Bytes: int64(len(data))})
	ticket, err := signTicket(config, meta)
	if err != nil {
		_ = os.Remove(absolutePath)
		_ = os.Remove(metadataPath(config, imageID))
		return Descriptor{}, err
	}
	return Descriptor{
		Mode: "cdn_asset", Protocol: "asset-id-v1", Kind: kind, AssetID: imageID, ImageID: imageID, Ticket: ticket,
		ExpiresAt: expiresAt, DomainRevision: config.DomainRevision, MimeType: mimeType,
		SizeBytes: int64(len(data)), SHA256: meta.SHA256,
	}, nil
}

func Serve(config Config, writer http.ResponseWriter, request *http.Request, imageID string, now time.Time) {
	if config.StorageDir == "" || len(config.SigningKey) < 32 || request == nil || writer == nil || !validImageID(imageID) {
		http.NotFound(writer, request)
		return
	}
	host := strings.ToLower(strings.TrimSpace(request.Host))
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	}
	host = strings.Trim(host, "[]")
	if host != config.CanonicalHost {
		writer.Header().Set("Cache-Control", "no-store")
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	meta, err := readMetadata(config, imageID)
	if err != nil {
		http.NotFound(writer, request)
		return
	}
	if now.Unix() >= meta.ExpiresAt {
		writer.Header().Set("Cache-Control", "no-store")
		http.Error(writer, "gone", http.StatusGone)
		return
	}
	expires, err := strconv.ParseInt(request.URL.Query().Get("expires"), 10, 64)
	if err != nil || expires != meta.ExpiresAt || !verifyTicket(config, request.URL.Query().Get("ticket"), meta) {
		writer.Header().Set("Cache-Control", "no-store")
		http.Error(writer, "forbidden", http.StatusForbidden)
		return
	}
	absolutePath, err := safeAssetPath(config, meta.RelativePath)
	if err != nil {
		http.NotFound(writer, request)
		return
	}
	file, err := os.Open(absolutePath)
	if err != nil {
		http.NotFound(writer, request)
		return
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil || stat.Size() != meta.SizeBytes {
		http.Error(writer, "asset unavailable", http.StatusServiceUnavailable)
		return
	}
	remaining := meta.ExpiresAt - now.Unix()
	if remaining < 0 {
		remaining = 0
	}
	writer.Header().Set("Accept-Ranges", "bytes")
	writer.Header().Set("Content-Type", meta.MimeType)
	writer.Header().Set("ETag", `"sha256-`+meta.SHA256+`"`)
	writer.Header().Set("Cache-Control", fmt.Sprintf("public, max-age=%d, s-maxage=%d", minInt64(remaining, 300), minInt64(remaining, 3600)))
	writer.Header().Set("X-Image-Expires-At", strconv.FormatInt(meta.ExpiresAt, 10))
	writer.Header().Set("X-Content-Type-Options", "nosniff")
	writer.Header().Set("Content-Disposition", "inline")
	tracker := &responseTracker{ResponseWriter: writer}
	http.ServeContent(tracker, request, imageID, time.Unix(meta.CreatedAt, 0), file)
	if request.Method == http.MethodGet && (tracker.status == http.StatusOK || tracker.status == http.StatusPartialContent) {
		_ = recordEvent(config, eventRecord{
			TimestampMS: now.UnixMilli(), Type: "download", Files: 1, Bytes: tracker.bytes,
			Status: tracker.status,
		})
	}
}

func CleanupExpired(config Config, now time.Time) (int64, int64, error) {
	metadataDir := filepath.Join(config.StorageDir, "metadata")
	entries, err := os.ReadDir(metadataDir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, 0, nil
	}
	if err != nil {
		return 0, 0, err
	}
	var files int64
	var bytesRemoved int64
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		metaBytes, readErr := os.ReadFile(filepath.Join(metadataDir, entry.Name()))
		if readErr != nil {
			continue
		}
		var meta metadata
		if json.Unmarshal(metaBytes, &meta) != nil || meta.ExpiresAt > now.Unix() {
			continue
		}
		absolutePath, pathErr := safeAssetPath(config, meta.RelativePath)
		if pathErr != nil {
			continue
		}
		if removeErr := os.Remove(absolutePath); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			_ = os.Remove(filepath.Join(metadataDir, entry.Name()))
			files++
			bytesRemoved += meta.SizeBytes
		}
	}
	if files > 0 {
		_ = recordEvent(config, eventRecord{TimestampMS: now.UnixMilli(), Type: "cleaned", Files: files, Bytes: bytesRemoved})
	}
	return files, bytesRemoved, nil
}

type responseTracker struct {
	http.ResponseWriter
	status int
	bytes  int64
}

func (w *responseTracker) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseTracker) Write(data []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	written, err := w.ResponseWriter.Write(data)
	w.bytes += int64(written)
	return written, err
}

// StartCleanupLoop starts the process-wide expiry worker. It is intentionally
// idempotent because API servers may register routes more than once in tests.
func StartCleanupLoop(config Config, onResult func(files, bytes int64, err error)) {
	if config.StorageDir == "" {
		return
	}
	cleanupOnce.Do(func() {
		go func() {
			cleanup := func() {
				files, bytesRemoved, err := CleanupExpired(config, time.Now())
				if onResult != nil {
					onResult(files, bytesRemoved, err)
				}
			}
			cleanup()
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for range ticker.C {
				cleanup()
			}
		}()
	})
}

func detectImageType(data []byte, declared string) (string, string, error) {
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if declared != "" && declared != "application/octet-stream" && declared != detected {
		return "", "", errors.New("declared image MIME does not match content")
	}
	switch detected {
	case "image/png":
		return detected, ".png", nil
	case "image/jpeg":
		return detected, ".jpg", nil
	case "image/webp":
		return detected, ".webp", nil
	case "image/gif":
		return detected, ".gif", nil
	default:
		return "", "", fmt.Errorf("unsupported image MIME %q", detected)
	}
}

func detectFileType(data []byte, declared string) (string, string, error) {
	detected := strings.ToLower(strings.TrimSpace(strings.Split(http.DetectContentType(data), ";")[0]))
	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if declared != "" && declared != "application/octet-stream" && declared != detected {
		if detected == "application/zip" {
			if extension, ok := officeArchiveExtension(declared); ok {
				return declared, extension, nil
			}
		}
		if detected == "text/plain" && declared == "text/markdown" {
			return declared, ".md", nil
		}
		return "", "", errors.New("declared file MIME does not match content")
	}
	switch detected {
	case "application/pdf":
		return detected, ".pdf", nil
	case "text/plain":
		return detected, ".txt", nil
	case "text/csv":
		return detected, ".csv", nil
	case "application/json":
		return detected, ".json", nil
	case "application/zip":
		return detected, ".zip", nil
	case "image/png":
		return detected, ".png", nil
	case "image/jpeg":
		return detected, ".jpg", nil
	case "image/webp":
		return detected, ".webp", nil
	case "image/gif":
		return detected, ".gif", nil
	default:
		return "", "", fmt.Errorf("unsupported file MIME %q", detected)
	}
}

func officeArchiveExtension(declared string) (string, bool) {
	switch declared {
	case "application/vnd.openxmlformats-officedocument.wordprocessingml.document":
		return ".docx", true
	case "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":
		return ".xlsx", true
	case "application/vnd.openxmlformats-officedocument.presentationml.presentation":
		return ".pptx", true
	default:
		return "", false
	}
}

func atomicWrite(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".image-asset-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err = temporary.Chmod(mode); err == nil {
		_, err = temporary.Write(data)
	}
	if err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(temporaryPath, path)
}

func metadataPath(config Config, imageID string) string {
	return filepath.Join(config.StorageDir, "metadata", imageID+".json")
}

func controlPath(config Config) string {
	return filepath.Join(config.StorageDir, "image-delivery-control.json")
}

func readMetadata(config Config, imageID string) (metadata, error) {
	if !validImageID(imageID) {
		return metadata{}, errors.New("invalid image ID")
	}
	data, err := os.ReadFile(metadataPath(config, imageID))
	if err != nil {
		return metadata{}, err
	}
	var meta metadata
	if err = json.Unmarshal(data, &meta); err != nil || meta.ImageID != imageID {
		return metadata{}, errors.New("invalid image metadata")
	}
	return meta, nil
}

func safeAssetPath(config Config, relative string) (string, error) {
	root, err := filepath.Abs(config.StorageDir)
	if err != nil {
		return "", err
	}
	path, err := filepath.Abs(filepath.Join(root, relative))
	if err != nil || (path != root && !strings.HasPrefix(path, root+string(filepath.Separator))) {
		return "", errors.New("asset path escapes storage root")
	}
	return path, nil
}

func signTicket(config Config, meta metadata) (string, error) {
	payload, err := json.Marshal(ticketPayload{ImageID: meta.ImageID, CanonicalHost: config.CanonicalHost, DomainRevision: meta.DomainRevision, ExpiresAt: meta.ExpiresAt})
	if err != nil {
		return "", err
	}
	encoded := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, config.SigningKey)
	_, _ = io.WriteString(mac, encoded)
	return encoded + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func verifyTicket(config Config, ticket string, meta metadata) bool {
	parts := strings.Split(ticket, ".")
	if len(parts) != 2 {
		return false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, config.SigningKey)
	_, _ = io.WriteString(mac, parts[0])
	if !hmac.Equal(signature, mac.Sum(nil)) {
		return false
	}
	payloadBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return false
	}
	var payload ticketPayload
	if json.Unmarshal(payloadBytes, &payload) != nil {
		return false
	}
	return payload.ImageID == meta.ImageID && payload.CanonicalHost == config.CanonicalHost && payload.DomainRevision == meta.DomainRevision && payload.ExpiresAt == meta.ExpiresAt
}

func validImageID(imageID string) bool {
	return assetIDPattern.MatchString(imageID)
}

func enabledValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on", "enabled":
		return true
	default:
		return false
	}
}

func minInt64(left, right int64) int64 {
	if left < right {
		return left
	}
	return right
}
