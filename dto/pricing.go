package dto

import "github.com/QuantumNous/new-api/constant"

// 这里不好动就不动了，本来想独立出来的（
type OpenAIModels struct {
	Id                     string                  `json:"id"`
	Object                 string                  `json:"object"`
	Created                int                     `json:"created"`
	OwnedBy                string                  `json:"owned_by"`
	SupportedEndpointTypes []constant.EndpointType `json:"supported_endpoint_types"`
	// Pools and PoolRatios are server-owned catalog metadata. They describe
	// where a model is configured and which billing multiplier applies after a
	// channel is selected; they are never an access-control list.
	Pools       []string           `json:"pools,omitempty"`
	PoolRatios  map[string]float64 `json:"pool_ratios,omitempty"`
	PoolEnabled map[string]bool    `json:"pool_enabled,omitempty"`
	Name        string             `json:"name,omitempty"`
	Kind        string             `json:"kind,omitempty"`
	Description string             `json:"description,omitempty"`
	Team        *TeamModelMetadata `json:"team,omitempty"`
	// PriceMultiplier compares ordinary base point costs within the public
	// catalog. It is not a routing multiplier or a settlement quotation.
	PriceMultiplier      *float64 `json:"price_multiplier,omitempty"`
	PriceMultiplierMax   *float64 `json:"price_multiplier_max,omitempty"`
	PriceMultiplierBasis string   `json:"price_multiplier_basis,omitempty"`
}

// TeamModelMetadata identifies configuration discovery. Execution remains an
// independent capability; merely appearing in a catalog never grants it.
type TeamModelMetadata struct {
	Protocol                string                  `json:"protocol"`
	TemplateKey             string                  `json:"template_key"`
	TemplateRevision        int64                   `json:"template_revision"`
	ExecutionConfigRevision int64                   `json:"execution_config_revision"`
	CatalogRevision         int64                   `json:"catalog_revision"`
	CatalogDigest           string                  `json:"catalog_digest"`
	SnapshotID              int64                   `json:"snapshot_id"`
	SnapshotDigest          string                  `json:"snapshot_digest"`
	ExecutionEnabled        bool                    `json:"execution_enabled"`
	Roles                   []TeamModelRoleMetadata `json:"roles,omitempty"`
}

// TeamModelRoleMetadata is configuration discovery only. It never grants a
// role execution lease or permits a client to bypass the normal team protocol.
type TeamModelRoleMetadata struct {
	RoleKey          string `json:"role_key"`
	DefaultName      string `json:"default_name"`
	RoleNameOverride string `json:"role_name_override,omitempty"`
	DisplayName      string `json:"display_name"`
}

type AnthropicModel struct {
	ID          string `json:"id"`
	CreatedAt   string `json:"created_at"`
	DisplayName string `json:"display_name"`
	Type        string `json:"type"`
}

type GeminiModel struct {
	Name                       interface{}   `json:"name"`
	BaseModelId                interface{}   `json:"baseModelId"`
	Version                    interface{}   `json:"version"`
	DisplayName                interface{}   `json:"displayName"`
	Description                interface{}   `json:"description"`
	InputTokenLimit            interface{}   `json:"inputTokenLimit"`
	OutputTokenLimit           interface{}   `json:"outputTokenLimit"`
	SupportedGenerationMethods []interface{} `json:"supportedGenerationMethods"`
	Thinking                   interface{}   `json:"thinking"`
	Temperature                interface{}   `json:"temperature"`
	MaxTemperature             interface{}   `json:"maxTemperature"`
	TopP                       interface{}   `json:"topP"`
	TopK                       interface{}   `json:"topK"`
}
