package storage

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/feature-flag-platform/backend/internal/domain"
)

type deterministicProjectCreator interface {
	CreateProjectWithDeterministicKeys(ctx context.Context, key, name, description string, sdkKeys map[string]string) (*domain.Project, error)
}

// SeedDemoData initializes a default project, environments with predictable SDK keys,
// realistic feature flags, and default admin credentials if they don't already exist.
func SeedDemoData(ctx context.Context, store Store, adminPasswordHash string) error {
	_ = store.EnsureDefaultAdmin(ctx, "admin@featureflags.dev", "Platform Admin", adminPasswordHash)

	proj, err := store.GetProjectByKey(ctx, "ecommerce-core")
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	if proj == nil {
		sdkKeys := map[string]string{
			"development": "sdk_dev_ecommerce_001",
			"staging":     "sdk_stg_ecommerce_001",
			"production":  "sdk_prod_ecommerce_001",
		}
		if dc, ok := store.(deterministicProjectCreator); ok {
			proj, err = dc.CreateProjectWithDeterministicKeys(ctx, "ecommerce-core", "E-Commerce Core", "Core checkout, catalog, and progressive delivery flags", sdkKeys)
		} else {
			proj, err = store.CreateProject(ctx, "ecommerce-core", "E-Commerce Core", "Core checkout, catalog, and progressive delivery flags")
		}
		if err != nil {
			return err
		}
	}

	envs, err := store.ListEnvironments(ctx, proj.ID)
	if err != nil {
		return err
	}
	envMap := make(map[string]domain.Environment)
	for _, e := range envs {
		envMap[e.Key] = e
	}

	existingFlags, err := store.ListFlags(ctx, proj.ID, envMap["production"].ID)
	if err != nil {
		return err
	}
	if len(existingFlags) > 0 {
		return nil
	}

	// 1. new-checkout (boolean)
	_, _, err = store.CreateFlag(ctx, CreateFlagInput{
		ProjectID:   proj.ID,
		Key:         "new-checkout",
		Name:        "New Checkout Flow",
		Description: "Progressive rollout of the redesigned one-page checkout experience",
		Type:        domain.FlagTypeBoolean,
		Owner:       "checkout-squad",
		Tags:        []string{"checkout", "revenue-critical", "experiment"},
		Variations: []domain.Variation{
			{Key: "on", Name: "Enabled", Value: json.RawMessage(`true`), Description: "Serve new one-page checkout"},
			{Key: "off", Name: "Disabled", Value: json.RawMessage(`false`), Description: "Serve legacy multi-step checkout"},
		},
		DefaultVariationKey: "off",
		Actor:               "system:seed",
	})
	if err != nil {
		return err
	}

	// Configure new-checkout across environments
	enabledTrue := true
	pct25 := 25.0
	pct100 := 100.0
	if prod, ok := envMap["production"]; ok {
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, prod.ID, "new-checkout", UpdateFlagConfigInput{
			Enabled:             &enabledTrue,
			RolloutPercentage:   &pct25,
			RolloutVariationKey: ptr("on"),
			Allowlist:           []string{"vip-alice", "qa-smoke-1"},
			Blocklist:           []string{"legacy-bot"},
			TargetingRules: []domain.TargetingRule{
				{
					ID:           "rule-beta-org",
					Name:         "Beta Partner Orgs",
					Priority:     1,
					VariationKey: "on",
					Conditions: []domain.Condition{
						{Attribute: "organization", Operator: domain.OpIn, Values: []string{"acme-corp", "beta-labs"}},
					},
				},
			},
			Reason: "Initial 25% production progressive rollout",
			Actor:  "system:seed",
		})
	}
	if stg, ok := envMap["staging"]; ok {
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, stg.ID, "new-checkout", UpdateFlagConfigInput{
			Enabled:           &enabledTrue,
			RolloutPercentage: &pct100,
			Reason:            "Enabled 100% in staging",
			Actor:             "system:seed",
		})
	}
	if dev, ok := envMap["development"]; ok {
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, dev.ID, "new-checkout", UpdateFlagConfigInput{
			Enabled:           &enabledTrue,
			RolloutPercentage: &pct100,
			Reason:            "Enabled 100% in development",
			Actor:             "system:seed",
		})
	}

	// 2. checkout-theme (string)
	_, _, err = store.CreateFlag(ctx, CreateFlagInput{
		ProjectID:   proj.ID,
		Key:         "checkout-theme",
		Name:        "Checkout UI Theme",
		Description: "A/B test theme variant for the checkout UI",
		Type:        domain.FlagTypeString,
		Owner:       "design-systems",
		Tags:        []string{"ui", "ab-test"},
		Variations: []domain.Variation{
			{Key: "classic", Name: "Classic", Value: json.RawMessage(`"classic"`)},
			{Key: "modern", Name: "Modern Minimal", Value: json.RawMessage(`"modern-minimal"`)},
			{Key: "contrast", Name: "High Contrast", Value: json.RawMessage(`"high-contrast"`)},
		},
		DefaultVariationKey: "classic",
		Actor:               "system:seed",
	})
	if err != nil {
		return err
	}
	if prod, ok := envMap["production"]; ok {
		pct50 := 50.0
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, prod.ID, "checkout-theme", UpdateFlagConfigInput{
			Enabled:             &enabledTrue,
			RolloutPercentage:   &pct50,
			RolloutVariationKey: ptr("modern"),
			Reason:              "50/50 split test for modern-minimal theme",
			Actor:               "system:seed",
		})
	}

	// 3. max-cart-items (number)
	_, _, err = store.CreateFlag(ctx, CreateFlagInput{
		ProjectID:   proj.ID,
		Key:         "max-cart-items",
		Name:        "Max Cart Line Items",
		Description: "Dynamic upper limit for cart line items per order",
		Type:        domain.FlagTypeNumber,
		Owner:       "cart-platform",
		Tags:        []string{"limits", "operations"},
		Variations: []domain.Variation{
			{Key: "standard", Name: "Standard (25)", Value: json.RawMessage(`25`)},
			{Key: "bulk", Name: "Bulk (100)", Value: json.RawMessage(`100`)},
		},
		DefaultVariationKey: "standard",
		Actor:               "system:seed",
	})
	if err != nil {
		return err
	}
	if prod, ok := envMap["production"]; ok {
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, prod.ID, "max-cart-items", UpdateFlagConfigInput{
			Enabled: &enabledTrue,
			TargetingRules: []domain.TargetingRule{
				{
					ID:           "rule-enterprise-cart",
					Name:         "Enterprise Wholesale",
					Priority:     1,
					VariationKey: "bulk",
					Conditions: []domain.Condition{
						{Attribute: "tier", Operator: domain.OpEquals, Values: []string{"enterprise"}},
					},
				},
			},
			Reason: "Raise cart limit to 100 for enterprise customers",
			Actor:  "system:seed",
		})
	}

	// 4. recommendation-algo (json with prerequisite on new-checkout)
	_, _, err = store.CreateFlag(ctx, CreateFlagInput{
		ProjectID:   proj.ID,
		Key:         "recommendation-algo",
		Name:        "ML Recommendation Config",
		Description: "Remote JSON configuration for checkout upsell ranking model (requires new-checkout)",
		Type:        domain.FlagTypeJSON,
		Owner:       "ml-ranking",
		Tags:        []string{"ml", "json", "prerequisite"},
		Variations: []domain.Variation{
			{Key: "v1", Name: "Baseline CF", Value: json.RawMessage(`{"model":"collaborative-v1","topK":5,"timeoutMs":40}`)},
			{Key: "v2", Name: "Transformer Reranker", Value: json.RawMessage(`{"model":"transformer-v2","topK":8,"timeoutMs":75}`)},
		},
		DefaultVariationKey: "v1",
		Actor:               "system:seed",
	})
	if err != nil {
		return err
	}
	if prod, ok := envMap["production"]; ok {
		pct10 := 10.0
		_, _, _ = store.UpdateFlagConfig(ctx, proj.ID, prod.ID, "recommendation-algo", UpdateFlagConfigInput{
			Enabled:             &enabledTrue,
			RolloutPercentage:   &pct10,
			RolloutVariationKey: ptr("v2"),
			Prerequisites: []domain.Prerequisite{
				{FlagKey: "new-checkout", RequiredVariationKey: "on"},
			},
			Reason: "Canary 10% transformer reranker gated on new-checkout",
			Actor:  "system:seed",
		})
	}

	return nil
}

func ptr(s string) *string { return &s }
