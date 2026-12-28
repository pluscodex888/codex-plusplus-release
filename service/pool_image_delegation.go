package service

import "os"
import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
)

const poolImageDelegationKey = "pool_builtin_image_delegation"

// This is the configured physical Images card selected for GPT image turns.
// Both the public virtual route and its provider must exist in CPA's signed
// directory before New API can authorize a stage on that card.

const dedicatedImageUpstream = "gpt-image-2-4k"
const dedicatedImageRoute = "gpt-image-2（第三方）"

var ErrPoolImagePermission = errors.New("this token must allow both the conversation model and gpt-image-2")

func dedicatedImageEntry(snapshot *poolManifestSnapshot) (poolwire.ManifestEntry, bool) {
	if dedicatedImageProvider == "" || snapshot == nil {
		return poolwire.ManifestEntry{}, false
	}
	wanted := poolwire.ManifestEntry{Pool: poolwire.Virtual, Provider: dedicatedImageProvider, Model: poolwire.DedicatedImageModel}
	proof, ok := snapshot.entries[poolManifestEntryKey(wanted)]
	if !ok || proof.Pool != wanted.Pool || proof.Provider != wanted.Provider || proof.Model != wanted.Model ||
		(proof.BillingModel != "" && proof.BillingModel != wanted.Model) {
		return poolwire.ManifestEntry{}, false
	}
	route, ok := poolManifestEntryForModel(snapshot, dedicatedImageRoute)
	return route, ok && snapshot.manifest.AdmissionRoutes != nil && route.Pool == wanted.Pool && route.Provider == "" &&
		(route.BillingModel == "" || route.BillingModel == wanted.Model)
}

type poolImageDelegation struct {
	SourceModel  string `json:"source_model"`
	TargetModel  string `json:"target_model"`
	BillingModel string `json:"billing_model"`
}

func (d *poolImageDelegation) admissionModel() string {
	if d.TargetModel == poolwire.DedicatedImageModel {
		return dedicatedImageRoute
	}
	return d.TargetModel
}

// Inspect only validated tool controls, never copy the original history merely
// to recognize an image turn. The CPA still owns the actual model dispatch.
func capturePoolImageDelegation(c *gin.Context, source string, request dto.Request) {
	var controls struct {
		Tools  any `json:"tools"`
		Choice any `json:"tool_choice"`
	}
	switch req := request.(type) {
	case *dto.OpenAIResponsesRequest:
		controls.Tools, controls.Choice = req.Tools, req.ToolChoice
	case *dto.GeneralOpenAIRequest:
		if !poolwire.IsClaudeImageSourceModel(source) {
			return
		}
		controls.Tools, controls.Choice = req.Tools, req.ToolChoice
	case *dto.ClaudeRequest:
		controls.Tools, controls.Choice = req.Tools, req.ToolChoice
	default:
		return
	}
	raw, err := common.Marshal(controls)
	if err != nil {
		return
	}
	if !isImageDelegationPath(c.Request.URL.Path, source) {
		return
	}
	target := poolwire.ExplicitImageDelegationTarget(source, c.Request.URL.Path, raw)
	if target != "" {
		c.Set(poolImageDelegationKey, &poolImageDelegation{SourceModel: source, TargetModel: target})
	}
}

func isImageDelegationPath(path, source string) bool {
	return path == "/v1/responses" || path == "/v1/server-assistant/responses" ||
		(poolwire.IsClaudeImageSourceModel(source) && (path == "/v1/messages" || path == "/v1/chat/completions" || path == "/v1/server-assistant/chat/completions"))
}

func poolImageDelegationFor(c *gin.Context, info *relaycommon.RelayInfo) *poolImageDelegation {
	if c == nil || info == nil {
		return nil
	}
	v, _ := c.Get(poolImageDelegationKey)
	d, _ := v.(*poolImageDelegation)
	if d == nil || d.SourceModel != info.OriginModelName {
		return nil
	}
	claude := d.TargetModel == poolwire.ClaudeImageDelegationModel && poolwire.IsClaudeImageSourceModel(d.SourceModel)
	dedicated := d.TargetModel == poolwire.DedicatedImageModel && (poolwire.IsGPTImageSourceModel(d.SourceModel) || poolwire.IsClaudeImageSourceModel(d.SourceModel))
	if !claude && !dedicated {
		return nil
	}
	return d
}

func ClearPoolImageDelegation(c *gin.Context) {
	if c != nil {
		delete(c.Keys, poolImageDelegationKey)
	}
}

func poolRequestAdmissionModel(c *gin.Context, info *relaycommon.RelayInfo) string {
	if d := poolImageDelegationFor(c, info); d != nil {
		return d.admissionModel()
	}
	return poolAdmissionModel(info)
}

// New image turns require both permissions. Old grants keep their frozen
// Claude billing contract while a previously started request finishes.
func poolStageModelsAllowed(limits map[string]bool, auth poolRequestAuthorization, requested, billing string) bool {
	if d := auth.ImageDelegation; d != nil && d.TargetModel == poolwire.DedicatedImageModel {
		return (poolwire.IsGPTImageSourceModel(d.SourceModel) || poolwire.IsClaudeImageSourceModel(d.SourceModel)) && limits[d.SourceModel] &&
			requested == dedicatedImageRoute && billing == d.TargetModel && billing == d.BillingModel && limits[billing]
	}
	if limits[requested] && limits[billing] {
		return true
	}
	d := auth.ImageDelegation
	return d != nil && poolwire.IsClaudeImageSourceModel(d.SourceModel) && d.TargetModel == poolwire.ClaudeImageDelegationModel &&
		requested == d.TargetModel && billing == d.BillingModel && limits[d.SourceModel]
}

var dedicatedImageProvider = os.Getenv("IMAGE_PROVIDER_ID")
