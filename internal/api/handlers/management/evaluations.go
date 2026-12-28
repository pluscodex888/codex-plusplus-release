package management

import (
	"github.com/gin-gonic/gin"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/cardeval"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/codexquota"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	"net/http"
	"sort"
	"strings"
)

func (h *Handler) GetEvaluationCard(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(503, gin.H{"error": "auth manager unavailable"})
		return
	}
	id := c.Query("id")
	for _, a := range h.authManager.List() {
		if a.ID == id {
			snapshot, known := codexquota.DefaultStore().Latest(a.Index, a.ID)
			models := []gin.H{}
			for _, model := range registry.GetGlobalRegistry().GetModelsForClient(id) {
				levels := []string{}
				if model.Thinking != nil {
					levels = model.Thinking.Levels
				}
				models = append(models, gin.H{"id": model.ID, "reasoning": levels})
			}
			c.JSON(200, gin.H{"models": models, "provider": a.Provider, "plan": snapshot.PlanType, "quota_known": known, "quota_observed_at": snapshot.ObservedAt, "weekly_used": snapshot.WeeklyUsedPercent, "credit_balance": snapshot.CreditBalance})
			return
		}
	}
	c.JSON(404, gin.H{"error": "card not found"})
}

func (h *Handler) GetEvaluations(c *gin.Context) {
	if h.authManager == nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"error": "auth manager unavailable"})
		return
	}
	s, err := h.authManager.EvaluationStore()
	if err != nil {
		c.JSON(503, gin.H{"error": err.Error()})
		return
	}
	runs, err := s.Runs()
	if err != nil {
		c.JSON(500, gin.H{"error": "evaluation read failed"})
		return
	}
	prices, err := s.Prices()
	if err != nil {
		c.JSON(500, gin.H{"error": "price read failed"})
		return
	}
	creditPrices, err := s.CreditPrices()
	if err != nil {
		c.JSON(500, gin.H{"error": "credit price read failed"})
		return
	}
	// Build the pricing choices from current cards, including disabled cards.
	// Never invent a provider's subscription tiers or restore removed prices.
	catalog := map[string]map[string]bool{}
	cards := []gin.H{}
	for _, card := range h.authManager.List() {
		brand := strings.TrimSpace(card.Provider)
		if strings.EqualFold(brand, "codex") {
			brand = "GPT"
		}
		quota, _ := codexquota.DefaultStore().Latest(card.Index, card.ID)
		plan := strings.TrimSpace(quota.PlanType)
		if plan == "" {
			if claims := extractCodexIDTokenClaims(card); claims != nil {
				plan, _ = claims["plan_type"].(string)
			}
		}
		if plan == "" {
			plan, _ = card.Metadata["plan_type"].(string)
		}
		plan = strings.TrimSpace(plan)
		cards = append(cards, gin.H{"id": card.ID, "name": card.FileName, "brand": brand, "plan": plan})
		if brand == "" {
			continue
		}
		if catalog[brand] == nil {
			catalog[brand] = map[string]bool{}
		}
		if plan != "" {
			catalog[brand][plan] = true
		}
	}
	choices := []gin.H{}
	brands := make([]string, 0, len(catalog))
	for brand := range catalog {
		brands = append(brands, brand)
	}
	sort.Strings(brands)
	for _, brand := range brands {
		plans := make([]string, 0, len(catalog[brand]))
		for plan := range catalog[brand] {
			plans = append(plans, plan)
		}
		sort.Strings(plans)
		choices = append(choices, gin.H{"brand": brand, "plans": plans})
	}
	sort.Slice(cards, func(i, j int) bool { return cards[i]["id"].(string) < cards[j]["id"].(string) })
	c.JSON(200, gin.H{"runs": runs, "prices": prices, "credit_prices": creditPrices, "catalog": choices, "cards": cards, "timezone": "Asia/Shanghai"})
}

func (h *Handler) PatchEvaluation(c *gin.Context) {
	var req struct {
		ID      string          `json:"id"`
		Enabled *bool           `json:"enabled"`
		Config  cardeval.Config `json:"config"`
	}
	if c.ShouldBindJSON(&req) != nil || req.ID == "" || req.Enabled == nil {
		c.JSON(400, gin.H{"error": "id and enabled required"})
		return
	}
	if h.authManager == nil {
		c.JSON(503, gin.H{"error": "auth manager unavailable"})
		return
	}
	if err := h.authManager.ConfigureEvaluation(c.Request.Context(), req.ID, *req.Enabled, req.Config); err != nil {
		c.JSON(409, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"status": "ok", "enabled": *req.Enabled, "scheduling_lock": *req.Enabled})
}

func (h *Handler) PutEvaluationPrice(c *gin.Context) {
	var price cardeval.Price
	if c.ShouldBindJSON(&price) != nil {
		c.JSON(400, gin.H{"error": "invalid price"})
		return
	}
	if h.authManager == nil {
		c.JSON(503, gin.H{"error": "auth manager unavailable"})
		return
	}
	s, err := h.authManager.EvaluationStore()
	if err != nil {
		c.JSON(503, gin.H{"error": err.Error()})
		return
	}
	if err = s.SetPrice(price); err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	c.JSON(200, gin.H{"status": "ok"})
}
