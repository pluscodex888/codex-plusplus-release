package serverassistant

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/imageasset"
)

const (
	assetUploadTokenHeader = "Authorization"
	assetUploadMaxBytes    = 128 << 20
)

// AssetUpload accepts complete media produced by the PC server-assistant
// runtime. It is intentionally separate from the raw context endpoint: the
// raw endpoint carries JSON only, while this endpoint authenticates and stores
// the actual bytes before the PC response is rewritten with a signed URL.
//
// Authentication uses SERVER_ASSISTANT_RAW_TOKEN, the same token CPA uses to
// call the configured PC endpoint. The endpoint is registered outside the
// normal public API-key middleware and therefore must never accept an empty or
// short token.
func AssetUpload(c *gin.Context) {
	if c == nil || c.Request == nil {
		return
	}
	if !verifyAssetUploadToken(c.GetHeader(assetUploadTokenHeader)) {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid server-assistant asset token"})
		return
	}
	config, err := imageasset.LoadConfigFromEnv()
	if err != nil || config.StorageDir == "" {
		c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"error": "image delivery is not configured"})
		return
	}
	if !config.Enabled {
		c.AbortWithStatusJSON(http.StatusConflict, gin.H{"error": "image delivery is disabled"})
		return
	}
	data, declaredMIME, kind, err := readAssetUpload(c)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errAssetUploadTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		c.AbortWithStatusJSON(status, gin.H{"error": err.Error()})
		return
	}
	var descriptor imageasset.Descriptor
	if kind == "image" {
		descriptor, err = imageasset.Save(config, data, declaredMIME, time.Now())
	} else {
		descriptor, err = imageasset.SaveFile(config, data, declaredMIME, time.Now())
	}
	if err != nil {
		c.AbortWithStatusJSON(http.StatusUnsupportedMediaType, gin.H{"error": err.Error()})
		return
	}
	c.Header("Cache-Control", "no-store")
	response := gin.H{
		"object":     "server_assistant.asset",
		"kind":       descriptor.Kind,
		"id":         descriptor.AssetID,
		"asset_id":   descriptor.AssetID,
		"url":        imageasset.PublicURL(config, descriptor),
		"protocol":   descriptor.Protocol,
		"mime_type":  descriptor.MimeType,
		"size_bytes": descriptor.SizeBytes,
		"sha256":     descriptor.SHA256,
		"expires_at": descriptor.ExpiresAt,
		"delivery": gin.H{
			"mode":            descriptor.Mode,
			"protocol":        descriptor.Protocol,
			"kind":            descriptor.Kind,
			"asset_id":        descriptor.AssetID,
			"url":             imageasset.PublicURL(config, descriptor),
			"expires_at":      descriptor.ExpiresAt,
			"domain_revision": descriptor.DomainRevision,
			"mime_type":       descriptor.MimeType,
			"size_bytes":      descriptor.SizeBytes,
			"sha256":          descriptor.SHA256,
			"ticket":          descriptor.Ticket,
		},
	}
	if descriptor.Kind == "image" {
		response["image_id"] = descriptor.ImageID
		response["delivery"].(gin.H)["image_id"] = descriptor.ImageID
	} else {
		response["file_id"] = descriptor.AssetID
		response["delivery"].(gin.H)["file_id"] = descriptor.AssetID
	}
	if responseID := c.GetString("server_assistant_asset_response_id"); responseID != "" {
		response["response_id"] = responseID
	}
	if itemID := c.GetString("server_assistant_asset_item_id"); itemID != "" {
		response["item_id"] = itemID
	}
	c.JSON(http.StatusCreated, response)
}

var errAssetUploadTooLarge = errors.New("asset upload exceeds 128 MiB")

func readAssetUpload(c *gin.Context) ([]byte, string, string, error) {
	contentType, params, err := mime.ParseMediaType(c.Request.Header.Get("Content-Type"))
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid upload content type")
	}
	if c.Request.ContentLength > assetUploadMaxBytes {
		return nil, "", "", errAssetUploadTooLarge
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, assetUploadMaxBytes+1)
	declared := strings.TrimSpace(c.Request.Header.Get("X-Asset-Mime-Type"))
	kind := strings.ToLower(strings.TrimSpace(c.Request.Header.Get("X-Asset-Kind")))
	if responseID := strings.TrimSpace(c.Request.Header.Get("X-Response-ID")); responseID != "" {
		c.Set("server_assistant_asset_response_id", responseID)
	}
	if itemID := strings.TrimSpace(c.Request.Header.Get("X-Item-ID")); itemID != "" {
		c.Set("server_assistant_asset_item_id", itemID)
	}
	if digest := strings.TrimSpace(c.Request.Header.Get("X-Asset-SHA256")); digest != "" {
		c.Set("server_assistant_asset_sha256", digest)
	}
	var data []byte
	if contentType == "multipart/form-data" {
		reader := multipartReader(c.Request.Body, params["boundary"])
		if reader == nil {
			return nil, "", "", fmt.Errorf("multipart boundary is required")
		}
		for {
			part, nextErr := reader.NextPart()
			if errors.Is(nextErr, io.EOF) {
				break
			}
			if nextErr != nil {
				return nil, "", "", fmt.Errorf("read multipart upload: %w", nextErr)
			}
			name := strings.TrimSpace(part.FormName())
			switch name {
			case "kind":
				value, readErr := io.ReadAll(io.LimitReader(part, 128))
				if readErr != nil {
					return nil, "", "", fmt.Errorf("read asset kind")
				}
				kind = strings.ToLower(strings.TrimSpace(string(value)))
			case "mime_type":
				value, readErr := io.ReadAll(io.LimitReader(part, 256))
				if readErr != nil {
					return nil, "", "", fmt.Errorf("read asset MIME type")
				}
				declared = strings.TrimSpace(string(value))
			case "response_id", "item_id":
				value, readErr := io.ReadAll(io.LimitReader(part, 256))
				if readErr != nil {
					return nil, "", "", fmt.Errorf("read asset identity")
				}
				key := "server_assistant_asset_response_id"
				if name == "item_id" {
					key = "server_assistant_asset_item_id"
				}
				c.Set(key, strings.TrimSpace(string(value)))
			case "sha256":
				value, readErr := io.ReadAll(io.LimitReader(part, 128))
				if readErr != nil {
					return nil, "", "", fmt.Errorf("read asset digest")
				}
				c.Set("server_assistant_asset_sha256", strings.TrimSpace(string(value)))
			case "file", "image", "asset":
				if len(data) > 0 {
					return nil, "", "", fmt.Errorf("only one asset part is allowed")
				}
				if declared == "" {
					declared = strings.TrimSpace(part.Header.Get("Content-Type"))
				}
				var readErr error
				data, readErr = io.ReadAll(io.LimitReader(part, assetUploadMaxBytes+1))
				if readErr != nil {
					return nil, "", "", fmt.Errorf("read asset bytes")
				}
				if len(data) > assetUploadMaxBytes {
					return nil, "", "", errAssetUploadTooLarge
				}
			default:
				return nil, "", "", fmt.Errorf("unexpected multipart field %q", name)
			}
		}
	} else if contentType == "application/json" {
		var payload struct {
			DataBase64 string `json:"data_base64"`
			MIMEType   string `json:"mime_type"`
			Kind       string `json:"kind"`
			Type       string `json:"type"`
			ResponseID string `json:"response_id"`
			ItemID     string `json:"item_id"`
			SHA256     string `json:"sha256"`
		}
		decoder := json.NewDecoder(io.LimitReader(c.Request.Body, assetUploadMaxBytes*2))
		if err = decoder.Decode(&payload); err != nil {
			return nil, "", "", fmt.Errorf("invalid asset JSON")
		}
		if len(payload.DataBase64) == 0 || len(payload.DataBase64) > ((assetUploadMaxBytes+2)/3)*4+16 {
			return nil, "", "", errAssetUploadTooLarge
		}
		data, err = base64.StdEncoding.DecodeString(payload.DataBase64)
		if err != nil {
			if data, err = base64.RawStdEncoding.DecodeString(payload.DataBase64); err != nil {
				return nil, "", "", fmt.Errorf("invalid asset base64")
			}
		}
		declared = strings.TrimSpace(payload.MIMEType)
		if responseID := strings.TrimSpace(payload.ResponseID); responseID != "" {
			c.Set("server_assistant_asset_response_id", responseID)
		}
		if itemID := strings.TrimSpace(payload.ItemID); itemID != "" {
			c.Set("server_assistant_asset_item_id", itemID)
		}
		if digest := strings.TrimSpace(payload.SHA256); digest != "" {
			c.Set("server_assistant_asset_sha256", digest)
		}
		if kind == "" {
			kind = strings.ToLower(strings.TrimSpace(payload.Kind))
		}
		if kind == "" {
			kind = strings.ToLower(strings.TrimSpace(payload.Type))
		}
	} else if contentType == "application/octet-stream" || strings.HasPrefix(contentType, "image/") || strings.HasPrefix(contentType, "application/") || strings.HasPrefix(contentType, "text/") {
		data, err = io.ReadAll(io.LimitReader(c.Request.Body, assetUploadMaxBytes+1))
		if len(data) > assetUploadMaxBytes {
			return nil, "", "", errAssetUploadTooLarge
		}
		if err != nil {
			return nil, "", "", fmt.Errorf("read asset bytes")
		}
		if declared == "" {
			declared = contentType
		}
	} else {
		return nil, "", "", fmt.Errorf("unsupported upload content type %q", contentType)
	}
	if len(data) == 0 {
		return nil, "", "", fmt.Errorf("asset payload is empty")
	}
	if expected := strings.TrimSpace(c.GetString("server_assistant_asset_sha256")); expected != "" {
		decoded, decodeErr := hex.DecodeString(expected)
		if len(decoded) != sha256.Size || decodeErr != nil {
			return nil, "", "", fmt.Errorf("asset sha256 is invalid")
		}
		actual := sha256.Sum256(data)
		if subtle.ConstantTimeCompare(actual[:], decoded) != 1 {
			return nil, "", "", fmt.Errorf("asset sha256 mismatch")
		}
	}
	if kind == "" {
		sniffed := strings.ToLower(strings.Split(http.DetectContentType(data), ";")[0])
		if strings.HasPrefix(sniffed, "image/") {
			kind = "image"
		} else {
			kind = "file"
		}
	}
	if kind != "image" && kind != "file" {
		return nil, "", "", fmt.Errorf("asset kind must be image or file")
	}
	return data, declared, kind, nil
}

// Kept as a tiny wrapper so the multipart parser is easy to audit and test.
func multipartReader(body io.Reader, boundary string) *multipart.Reader {
	if strings.TrimSpace(boundary) == "" {
		return nil
	}
	return multipart.NewReader(body, boundary)
}

func verifyAssetUploadToken(value string) bool {
	want := strings.TrimSpace(os.Getenv(ForwardTokenEnv))
	parts := strings.SplitN(strings.TrimSpace(value), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") || len(want) < 32 || len(parts[1]) != len(want) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimSpace(parts[1])), []byte(want)) == 1
}
