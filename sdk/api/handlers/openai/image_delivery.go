package openai

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/imageasset"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/api/handlers"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	imageDeliveryAcceptHeader          = "X-AIO-Image-Delivery-Accept"
	imageDeliverySelectedHeader        = "X-AIO-Image-Delivery-Selected"
	imageDeliveryProtocolHeader        = "X-AIO-Image-Delivery-Protocol"
	imagePartialDeliverySelectedHeader = "X-AIO-Image-Partial-Delivery-Selected"
	imageDeliveryDomainRevisionHeader  = "X-AIO-Image-Domain-Revision"
	imageDeliveryContextKey            = "aio_image_delivery_selection"
)

type imageDeliverySelection struct {
	FinalMode      string
	PartialMode    string
	Protocol       string
	DomainRevision uint64
}

type imageDeliveryRuntimeConfig struct {
	Enabled          bool
	PublicBaseURL    string
	DomainRevision   uint64
	AssetTTLSeconds  int64
	MaxParallelRange int
}

func imageAssetHTTPURL(config imageasset.Config, descriptor imageasset.Descriptor) string {
	return imageasset.PublicURL(config, descriptor)
}

func (h *OpenAIAPIHandler) ImageDeliveryProfile(c *gin.Context) {
	config := loadImageDeliveryRuntimeConfig()
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{
		"enabled":                  config.Enabled,
		"protocol":                 "asset-id-v1",
		"supported_delivery_modes": []string{"inline_b64", "direct_url", "cdn_asset"},
		"public_base_url":          config.PublicBaseURL,
		"domain_revision":          config.DomainRevision,
		"asset_ttl_seconds":        config.AssetTTLSeconds,
		"max_parallel_ranges":      config.MaxParallelRange,
		"profile_expires_at_ms":    time.Now().Add(5 * time.Minute).UnixMilli(),
	})
}

func (h *OpenAIAPIHandler) ImageAssetDownload(c *gin.Context) {
	config, err := imageasset.LoadConfigFromEnv()
	if err != nil || config.StorageDir == "" {
		c.Header("Cache-Control", "no-store")
		c.Status(http.StatusServiceUnavailable)
		return
	}
	assetID := strings.TrimSpace(c.Param("image_id"))
	if assetID == "" {
		assetID = strings.TrimSpace(c.Param("file_id"))
	}
	imageasset.Serve(config, c.Writer, c.Request, assetID, time.Now())
}

func loadImageDeliveryRuntimeConfig() imageDeliveryRuntimeConfig {
	config := imageDeliveryRuntimeConfig{AssetTTLSeconds: 86400, MaxParallelRange: 4}
	assetConfig, err := imageasset.LoadConfigFromEnv()
	if err == nil && assetConfig.Enabled {
		config.Enabled = true
		config.PublicBaseURL = assetConfig.PublicBaseURL
		config.DomainRevision = assetConfig.DomainRevision
		config.AssetTTLSeconds = int64(assetConfig.TTL / time.Second)
	}
	return config
}

func negotiateImageDelivery(c *gin.Context, responseFormat string, stream bool) (string, bool) {
	raw := strings.TrimSpace(c.GetHeader(imageDeliveryAcceptHeader))
	if raw == "" {
		return responseFormat, true
	}

	accepted := make(map[string]bool, 3)
	parts := strings.Split(raw, ",")
	if len(parts) == 0 || len(parts) > 3 {
		writeImageDeliveryError(c, http.StatusBadRequest, "image_delivery_no_compatible_mode", "invalid image delivery capability list")
		return responseFormat, false
	}
	for _, part := range parts {
		capability := strings.TrimSpace(part)
		if (capability != "inline_b64" && capability != "direct_url" && capability != "cdn_asset_v1") || accepted[capability] {
			writeImageDeliveryError(c, http.StatusBadRequest, "image_delivery_no_compatible_mode", "unknown or duplicate image delivery capability")
			return responseFormat, false
		}
		accepted[capability] = true
	}

	selection := &imageDeliverySelection{PartialMode: "none", Protocol: "openai-images-v1"}
	if stream {
		selection.PartialMode = "inline_b64"
	}
	assetConfig, assetConfigErr := imageasset.LoadConfigFromEnv()
	if accepted["cdn_asset_v1"] && !stream && assetConfigErr == nil && assetConfig.Enabled {
		selection.FinalMode = "cdn_asset"
		selection.Protocol = "asset-id-v1"
		selection.DomainRevision = assetConfig.DomainRevision
		responseFormat = "b64_json"
	} else if accepted["inline_b64"] {
		selection.FinalMode = "inline_b64"
		responseFormat = "b64_json"
	} else if accepted["direct_url"] {
		selection.FinalMode = "direct_url"
		responseFormat = "url"
	} else {
		writeImageDeliveryError(c, http.StatusConflict, "image_delivery_selected_mode_unavailable", "CDN image delivery is not enabled")
		return responseFormat, false
	}

	c.Set(imageDeliveryContextKey, selection)
	applyImageDeliveryResponseHeaders(c, selection)
	return responseFormat, true
}

func applyImageDeliveryResponseHeaders(c *gin.Context, selection *imageDeliverySelection) {
	if c == nil || selection == nil {
		return
	}
	c.Header(imageDeliverySelectedHeader, selection.FinalMode)
	c.Header(imageDeliveryProtocolHeader, selection.Protocol)
	c.Header(imagePartialDeliverySelectedHeader, selection.PartialMode)
	if selection.DomainRevision > 0 {
		c.Header(imageDeliveryDomainRevisionHeader, strconv.FormatUint(selection.DomainRevision, 10))
	} else {
		c.Writer.Header().Del(imageDeliveryDomainRevisionHeader)
	}
}

func imageDeliveryForContext(c *gin.Context) *imageDeliverySelection {
	if c == nil {
		return nil
	}
	value, exists := c.Get(imageDeliveryContextKey)
	if !exists {
		return nil
	}
	selection, _ := value.(*imageDeliverySelection)
	return selection
}

func decorateImagesJSONResponse(c *gin.Context, payload []byte) ([]byte, error) {
	selection := imageDeliveryForContext(c)
	if selection == nil {
		return payload, nil
	}
	if !gjson.ValidBytes(payload) {
		return nil, fmt.Errorf("invalid image response JSON")
	}

	out := payload
	out, _ = sjson.SetBytes(out, "image_delivery.final_mode", selection.FinalMode)
	out, _ = sjson.SetBytes(out, "image_delivery.partial_mode", selection.PartialMode)
	out, _ = sjson.SetBytes(out, "image_delivery.protocol", selection.Protocol)
	if selection.DomainRevision > 0 {
		out, _ = sjson.SetBytes(out, "image_delivery.domain_revision", selection.DomainRevision)
	}
	items := gjson.GetBytes(out, "data")
	if !items.IsArray() {
		return nil, fmt.Errorf("image response data must be an array")
	}
	for index := range items.Array() {
		prefix := fmt.Sprintf("data.%d.delivery", index)
		if selection.FinalMode != "cdn_asset" {
			if selection.FinalMode == "direct_url" {
				imageURL := strings.TrimSpace(gjson.GetBytes(out, fmt.Sprintf("data.%d.url", index)).String())
				parsed, err := url.Parse(imageURL)
				if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil {
					return nil, fmt.Errorf("direct image delivery requires an HTTPS URL")
				}
			}
			out, _ = sjson.SetBytes(out, prefix+".mode", selection.FinalMode)
			out, _ = sjson.SetBytes(out, prefix+".protocol", selection.Protocol)
			continue
		}
		encoded := strings.TrimSpace(gjson.GetBytes(out, fmt.Sprintf("data.%d.b64_json", index)).String())
		if encoded == "" {
			return nil, fmt.Errorf("CDN image delivery requires an inline upstream image")
		}
		imageBytes, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("decode image for CDN delivery: %w", err)
		}
		assetConfig, err := imageasset.LoadConfigFromEnv()
		if err != nil || !assetConfig.Enabled || assetConfig.DomainRevision != selection.DomainRevision {
			return nil, fmt.Errorf("CDN image delivery configuration changed during request")
		}
		declaredMIME := strings.TrimSpace(gjson.GetBytes(out, fmt.Sprintf("data.%d.mime_type", index)).String())
		descriptor, err := imageasset.Save(assetConfig, imageBytes, declaredMIME, time.Now())
		if err != nil {
			return nil, fmt.Errorf("store CDN image asset: %w", err)
		}
		out, _ = sjson.DeleteBytes(out, fmt.Sprintf("data.%d.b64_json", index))
		assetURL := imageAssetHTTPURL(assetConfig, descriptor)
		out, _ = sjson.SetBytes(out, fmt.Sprintf("data.%d.url", index), assetURL)
		out, _ = sjson.SetBytes(out, prefix+".mode", descriptor.Mode)
		out, _ = sjson.SetBytes(out, prefix+".protocol", descriptor.Protocol)
		out, _ = sjson.SetBytes(out, prefix+".image_id", descriptor.ImageID)
		out, _ = sjson.SetBytes(out, prefix+".ticket", descriptor.Ticket)
		out, _ = sjson.SetBytes(out, prefix+".expires_at", descriptor.ExpiresAt)
		out, _ = sjson.SetBytes(out, prefix+".domain_revision", descriptor.DomainRevision)
		out, _ = sjson.SetBytes(out, prefix+".mime_type", descriptor.MimeType)
		out, _ = sjson.SetBytes(out, prefix+".size_bytes", descriptor.SizeBytes)
		out, _ = sjson.SetBytes(out, prefix+".sha256", descriptor.SHA256)
	}
	return out, nil
}

// decorateResponsesImageJSONResponse adds delivery metadata to native xAI
// Responses image_generation_call items. Responses clients still need the
// original result field for their normal materializer, so the CDN descriptor
// is additive and the base64 result is deliberately retained.
func decorateResponsesImageJSONResponse(c *gin.Context, payload []byte) ([]byte, error) {
	selection := imageDeliveryForContext(c)
	if selection == nil {
		return payload, nil
	}
	if !gjson.ValidBytes(payload) {
		return nil, fmt.Errorf("invalid Responses JSON")
	}
	out := payload
	outputPath := "output"
	if !gjson.GetBytes(out, outputPath).IsArray() && gjson.GetBytes(out, "response.output").IsArray() {
		outputPath = "response.output"
	}
	items := gjson.GetBytes(out, outputPath)
	if !items.IsArray() {
		return out, nil
	}
	out, _ = sjson.SetBytes(out, "image_delivery.final_mode", selection.FinalMode)
	out, _ = sjson.SetBytes(out, "image_delivery.partial_mode", selection.PartialMode)
	out, _ = sjson.SetBytes(out, "image_delivery.protocol", selection.Protocol)
	if selection.DomainRevision > 0 {
		out, _ = sjson.SetBytes(out, "image_delivery.domain_revision", selection.DomainRevision)
	}
	for index, item := range items.Array() {
		if item.Get("type").String() != "image_generation_call" {
			continue
		}
		prefix := fmt.Sprintf("%s.%d.delivery", outputPath, index)
		encoded := strings.TrimSpace(item.Get("result").String())
		if encoded == "" {
			out, _ = sjson.SetBytes(out, prefix+".mode", selection.PartialMode)
			out, _ = sjson.SetBytes(out, prefix+".protocol", selection.Protocol)
			continue
		}
		if selection.FinalMode != "cdn_asset" {
			out, _ = sjson.SetBytes(out, prefix+".mode", "inline_b64")
			out, _ = sjson.SetBytes(out, prefix+".protocol", selection.Protocol)
			continue
		}
		imageBytes, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("decode Responses image for CDN delivery: %w", err)
		}
		assetConfig, err := imageasset.LoadConfigFromEnv()
		if err != nil || !assetConfig.Enabled || assetConfig.DomainRevision != selection.DomainRevision {
			return nil, fmt.Errorf("CDN image delivery configuration changed during request")
		}
		format := strings.ToLower(strings.TrimSpace(item.Get("output_format").String()))
		mimeType := ""
		if format != "" {
			mimeType = "image/" + format
		}
		descriptor, err := imageasset.Save(assetConfig, imageBytes, mimeType, time.Now())
		if err != nil {
			return nil, fmt.Errorf("store Responses CDN image asset: %w", err)
		}
		assetURL := imageAssetHTTPURL(assetConfig, descriptor)
		out, _ = sjson.SetBytes(out, prefix+".mode", descriptor.Mode)
		out, _ = sjson.SetBytes(out, prefix+".protocol", descriptor.Protocol)
		out, _ = sjson.SetBytes(out, prefix+".url", assetURL)
		out, _ = sjson.SetBytes(out, prefix+".image_id", descriptor.ImageID)
		out, _ = sjson.SetBytes(out, prefix+".ticket", descriptor.Ticket)
		out, _ = sjson.SetBytes(out, prefix+".expires_at", descriptor.ExpiresAt)
		out, _ = sjson.SetBytes(out, prefix+".domain_revision", descriptor.DomainRevision)
		out, _ = sjson.SetBytes(out, prefix+".mime_type", descriptor.MimeType)
		out, _ = sjson.SetBytes(out, prefix+".size_bytes", descriptor.SizeBytes)
		out, _ = sjson.SetBytes(out, prefix+".sha256", descriptor.SHA256)
	}
	return out, nil
}

func writeImageDeliverySelectedEvent(c *gin.Context) {
	selection := imageDeliveryForContext(c)
	if selection == nil {
		return
	}
	applyImageDeliveryResponseHeaders(c, selection)
	data := []byte(`{"type":"image_delivery.selected"}`)
	data, _ = sjson.SetBytes(data, "final_mode", selection.FinalMode)
	data, _ = sjson.SetBytes(data, "partial_mode", selection.PartialMode)
	data, _ = sjson.SetBytes(data, "protocol", selection.Protocol)
	if selection.DomainRevision > 0 {
		data, _ = sjson.SetBytes(data, "domain_revision", selection.DomainRevision)
	}
	_, _ = fmt.Fprintf(c.Writer, "event: image_delivery.selected\ndata: %s\n\n", data)
}

func decorateImageDeliveryEvent(c *gin.Context, payload []byte) []byte {
	selection := imageDeliveryForContext(c)
	if selection == nil || !gjson.ValidBytes(payload) {
		return payload
	}
	out, _ := sjson.SetBytes(payload, "delivery.mode", selection.FinalMode)
	out, _ = sjson.SetBytes(out, "delivery.protocol", selection.Protocol)
	return out
}

func writeImageDeliveryError(c *gin.Context, status int, code string, message string) {
	c.AbortWithStatusJSON(status, handlers.ErrorResponse{Error: handlers.ErrorDetail{
		Message: message,
		Type:    "invalid_request_error",
		Code:    code,
	}})
}
