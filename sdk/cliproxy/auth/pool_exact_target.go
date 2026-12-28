package auth

import (
	"errors"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
)

// Purpose discovery runs only during control-plane publication. It never uses
// a provider display name, URL, request header or unverified model suggestion.
func poolPurposeTargets(cfg *config.Config, snapshot *poolrouting.Snapshot) []poolrouting.PurposeTarget {
	if cfg == nil || snapshot == nil {
		return nil
	}
	const model = "glm-5.3-flash"
	var official *config.OpenAICompatibility
	upstream := ""
	for i := range cfg.OpenAICompatibility {
		provider := &cfg.OpenAICompatibility[i]
		if provider.Disabled || !strings.EqualFold(strings.TrimSpace(provider.ProviderType), "glm") ||
			(!strings.EqualFold(strings.TrimSpace(provider.EndpointType), "domestic") && !strings.EqualFold(strings.TrimSpace(provider.EndpointType), "international")) {
			continue
		}
		mapped, mappings := "", 0
		for _, candidate := range provider.Models {
			alias := strings.TrimSpace(candidate.Alias)
			if alias == "" {
				alias = candidate.Name
			}
			if alias == model {
				mapped, mappings = candidate.Name, mappings+1
			}
		}
		if mappings == 0 {
			continue
		}
		if mappings != 1 || mapped == "" || strings.TrimSpace(mapped) != mapped || provider.ProviderID == "" || official != nil {
			return nil
		}
		official, upstream = provider, mapped
	}
	if official == nil {
		return nil
	}
	plan, ok := snapshot.Lookup(poolrouting.Virtual, "", model)
	if !ok {
		return nil
	}
	matches := 0
	for _, stage := range plan.Stages {
		if stage.Pool == poolrouting.Virtual && stage.ProviderID == official.ProviderID && stage.UpstreamModel == upstream && stage.ActualModel == model {
			matches++
		}
	}
	if matches != 1 {
		return nil
	}
	return []poolrouting.PurposeTarget{{Purpose: poolrouting.PurposeTeamAssistantOfficial, Model: model, ProviderID: official.ProviderID, UpstreamModel: upstream}}
}

// An exact target only narrows a verified virtual plan. The newly allocated
// stage slice cannot mutate the shared snapshot, and there is no next layer.
func (i *poolIngress) exactTargetPlan(plan poolrouting.Plan) (poolrouting.Plan, error) {
	if !i.imageEntry {
		return poolExactTargetPlan(plan, i.claims, i.snapshot.physical)
	}
	target := i.claims.ExactTarget
	if i.claims.RequestedPool != poolrouting.Virtual || i.claims.RequestedProvider != "" || i.claims.AllowCrossPool ||
		i.claims.RequestedModel != poolrouting.DedicatedImageEntry || plan.RequestedModel != poolrouting.DedicatedImageEntry ||
		len(plan.Stages) != 1 || target == nil || target.ProviderID != configuredImageID || target.UpstreamModel != "gpt-image-2-4k" {
		return poolrouting.Plan{}, errors.New("pool routing: dedicated image request requires its exact signed provider and model")
	}
	stage := plan.Stages[0]
	if !stage.Configured || stage.BillingModel != poolrouting.DedicatedImageModel || stage.ActualModel != poolrouting.DedicatedImageModel {
		return poolrouting.Plan{}, errors.New("pool routing: dedicated image entry has no exact configured image billing stage")
	}
	// Compare against the actual declared stage, then retain the public entry
	// name in the plan sent to the billing owner.
	plan.RequestedModel = stage.ActualModel
	narrowed, err := poolExactTargetPlan(plan, i.claims, i.snapshot.physical)
	narrowed.RequestedModel = poolrouting.DedicatedImageEntry
	return narrowed, err
}

func poolExactTargetPlan(plan poolrouting.Plan, claims poolrouting.RequestClaims, physical map[[2]string]PoolPhysicalTarget) (poolrouting.Plan, error) {
	if claims.ExactTarget == nil {
		return plan, nil
	}
	target := claims.ExactTarget
	if claims.RequestedPool != poolrouting.Virtual || plan.RequestedPool != poolrouting.Virtual || claims.AllowCrossPool || target.ProviderID == "" || target.UpstreamModel == "" {
		return poolrouting.Plan{}, errors.New("pool routing: invalid exact target")
	}
	var selected poolrouting.Stage
	matches := 0
	for _, stage := range plan.Stages {
		if stage.Pool == poolrouting.Virtual && stage.ProviderID == target.ProviderID && stage.UpstreamModel == target.UpstreamModel && stage.ActualModel == plan.RequestedModel {
			selected, matches = stage, matches+1
		}
	}
	resolved, available := physical[[2]string{target.ProviderID, target.UpstreamModel}]
	if matches != 1 || !available || resolved.Executor == "" || resolved.SelectionModel == "" || len(resolved.AuthIDs) == 0 {
		return poolrouting.Plan{}, errors.New("pool routing: exact target unavailable")
	}
	plan.Stages = []poolrouting.Stage{selected}
	plan.Ordered = false
	return plan, nil
}
