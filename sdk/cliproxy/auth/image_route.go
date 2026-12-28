package auth

import "os"
import (
	"context"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/serverassistant"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/thinking"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

type imageUpstream struct {
	executor, baseURL string
	models            map[string]config.OpenAICompatibilityModel
}

// Build from the operator's published provider directory. No request field supplies a URL.
func configuredImageUpstreams(cfg *config.Config, providers []config.DirectCallProvider) map[string]imageUpstream {
	targets := make(map[string]imageUpstream)
	for _, provider := range providers {
		if configuredImageID == "" || configuredImageURL == "" || provider.Disabled || provider.Source != "openai-compatibility" || provider.ID != configuredImageID {
			continue
		}
		compat := cfg.OpenAICompatibility[provider.SourceIndex]
		base := strings.TrimSpace(compat.BaseURL)
		if strings.TrimRight(base, "/") != configuredImageURL || compat.Name != "gpt-image-2第三方" {
			continue
		}
		models := make(map[string]config.OpenAICompatibilityModel)
		for _, model := range compat.Models {
			models[model.Name] = model
			models[config.DirectCallPublicModelID(model)] = model
		}
		targets[provider.ID] = imageUpstream{executor: provider.Executor, baseURL: base, models: models}
	}
	return targets
}

type imageRouteContextKey struct{}

type imageRoute struct {
	snapshot      *directRoutingSnapshot
	responseModel string
	registryModel string
}

func (m *Manager) withImageRoute(ctx context.Context, req ce.Request, opts ce.Options) (context.Context, ce.Request, *imageRoute) {
	protocol := opts.SourceFormat.String()
	if opts.Alt == "responses/compact" {
		return ctx, req, nil
	}
	route := &imageRoute{snapshot: m.directRouting.Load()}
	ingress, _ := ctx.Value(poolIngressKey{}).(*poolIngress)
	switch protocol {
	case "openai-image":
	case "openai-response", "codex", "openai", "claude":
		body := opts.OriginalRequest
		if len(body) == 0 {
			body = req.Payload
		}
		model, _ := opts.Metadata[ce.RequestedModelMetadataKey].(string)
		if model == "" {
			model = req.Model
		}
		if !poolrouting.IsImageProtocolRequest(protocol, model, body) {
			return ctx, req, nil
		}
		route.responseModel = model
		if ingress == nil && !m.poolManagedExact(req.Model) {
			req.Model = poolrouting.DedicatedImageModel
		}
	default:
		return ctx, req, nil
	}
	if ingress != nil && ingress.imageEntry {
		req.Model = ingress.claims.RequestedModel
	}
	return context.WithValue(ctx, imageRouteContextKey{}, route), req, route
}

// ImageResponseModel identifies the client response wrapper only on a mandatory image turn.
func ImageResponseModel(ctx context.Context) string {
	if r := requestImageRoute(ctx); r != nil {
		return r.responseModel
	}
	return ""
}

func IsNativeImageRoute(ctx context.Context) bool {
	route := requestImageRoute(ctx)
	return route != nil && route.responseModel == ""
}

func (route *imageRoute) providers() []string {
	if !route.permits(configuredImageID) {
		return nil
	}
	return []string{route.snapshot.imageTargets[configuredImageID].executor}
}

func requestImageRoute(ctx context.Context) *imageRoute {
	if ctx == nil {
		return nil
	}
	route, _ := ctx.Value(imageRouteContextKey{}).(*imageRoute)
	return route
}

func (route *imageRoute) permits(id string) bool {
	if route.snapshot == nil {
		return false
	}
	_, ok := route.snapshot.imageTargets[id]
	return ok
}

func (route *imageRoute) permitsModel(id, model string) bool {
	if !route.permits(id) {
		return false
	}
	mapping, ok := route.snapshot.imageTargets[id].models[model]
	if !ok {
		return false
	}
	return config.DirectCallPublicModelID(mapping) == poolrouting.DedicatedImageModel
}

func (route *imageRoute) permitsAuth(a *Auth) bool {
	if a == nil || a.AuthSourceKind() != AuthSourceConfig || serverassistant.CardConfigFromMetadata(a.Metadata, a.Attributes).Enabled {
		return false
	}
	id := a.Attributes["pool_provider_id"]
	if id == "" {
		id = a.Attributes["compat_name"]
	}
	if !route.permits(id) {
		return false
	}
	if route.registryModel != "" {
		model := thinking.ParseSuffix(route.registryModel).ModelName
		if a.Prefix != "" {
			model = strings.TrimPrefix(model, a.Prefix+"/")
		}
		if !route.permitsModel(id, model) {
			return false
		}
	}
	target := route.snapshot.imageTargets[id]
	return target.executor == executorKeyFromAuth(a) && target.baseURL == a.Attributes["base_url"]
}

var configuredImageID = os.Getenv("IMAGE_PROVIDER_ID")

var configuredImageURL = os.Getenv("IMAGE_PROVIDER_BASE_URL")
