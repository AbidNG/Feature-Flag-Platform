package evaluator

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/feature-flag-platform/backend/internal/domain"
)

func boolFlagBundle(key string, enabled bool, rollout float64) domain.FlagBundle {
	return domain.FlagBundle{
		Flag: domain.Flag{
			Key:                 key,
			Type:                domain.FlagTypeBoolean,
			DefaultVariationKey: "off",
			Variations: []domain.Variation{
				{Key: "on", Name: "On", Value: json.RawMessage(`true`)},
				{Key: "off", Name: "Off", Value: json.RawMessage(`false`)},
			},
		},
		Config: domain.FlagConfig{
			Enabled:                 enabled,
			OffVariationKey:         "off",
			FallthroughVariationKey: "off",
			RolloutPercentage:       rollout,
			RolloutVariationKey:     "on",
			Salt:                    "salt-v1",
			Version:                 1,
		},
	}
}

func TestEvaluateDisabledAllowlistBlocklist(t *testing.T) {
	eng := New()
	b := boolFlagBundle("new-checkout", false, 50)
	b.Config.Allowlist = []string{"vip-1"}
	b.Config.Blocklist = []string{"banned-1"}

	snap := &domain.EnvironmentSnapshot{
		Version: 1,
		Flags:   map[string]domain.FlagBundle{"new-checkout": b},
	}

	res := eng.Evaluate(snap, "new-checkout", domain.EvalContext{UserID: "vip-1"})
	if res.VariationKey != "off" || res.Reason != domain.ReasonDisabled {
		t.Fatalf("expected disabled off variation, got %+v", res)
	}

	b.Config.Enabled = true
	snap.Flags["new-checkout"] = b

	res = eng.Evaluate(snap, "new-checkout", domain.EvalContext{UserID: "banned-1"})
	if res.VariationKey != "off" || res.Reason != domain.ReasonBlocklist {
		t.Fatalf("expected blocklist off variation, got %+v", res)
	}

	res = eng.Evaluate(snap, "new-checkout", domain.EvalContext{UserID: "vip-1"})
	if res.VariationKey != "on" || res.Reason != domain.ReasonAllowlist {
		t.Fatalf("expected allowlist on variation, got %+v", res)
	}
}

func TestPercentageRolloutMonotonicAndAccurate(t *testing.T) {
	eng := New()
	const totalUsers = 10000

	for _, targetPct := range []float64{0, 10, 25, 50, 100} {
		b := boolFlagBundle("rollout-test", true, targetPct)
		snap := &domain.EnvironmentSnapshot{
			Version: 1,
			Flags:   map[string]domain.FlagBundle{"rollout-test": b},
		}

		onCount := 0
		for i := 0; i < totalUsers; i++ {
			ctx := domain.EvalContext{UserID: fmt.Sprintf("user-%d", i)}
			res := eng.Evaluate(snap, "rollout-test", ctx)
			if res.VariationKey == "on" {
				onCount++
			}
		}

		actualPct := float64(onCount) / float64(totalUsers) * 100.0
		if targetPct == 0 && onCount != 0 {
			t.Fatalf("expected 0 users at 0%%, got %d", onCount)
		}
		if targetPct == 100 && onCount != totalUsers {
			t.Fatalf("expected all users at 100%%, got %d", onCount)
		}
		if targetPct > 0 && targetPct < 100 && math.Abs(actualPct-targetPct) > 1.5 {
			t.Fatalf("target %.1f%% drifted too far: got %.2f%%", targetPct, actualPct)
		}
	}

	// Verify monotonicity: every user in 10% remains in 25%, 50%, 100%.
	snap10 := &domain.EnvironmentSnapshot{Flags: map[string]domain.FlagBundle{"rollout-test": boolFlagBundle("rollout-test", true, 10)}}
	snap25 := &domain.EnvironmentSnapshot{Flags: map[string]domain.FlagBundle{"rollout-test": boolFlagBundle("rollout-test", true, 25)}}
	snap50 := &domain.EnvironmentSnapshot{Flags: map[string]domain.FlagBundle{"rollout-test": boolFlagBundle("rollout-test", true, 50)}}

	for i := 0; i < 2000; i++ {
		ctx := domain.EvalContext{UserID: fmt.Sprintf("user-%d", i)}
		r10 := eng.Evaluate(snap10, "rollout-test", ctx)
		r25 := eng.Evaluate(snap25, "rollout-test", ctx)
		r50 := eng.Evaluate(snap50, "rollout-test", ctx)
		if r10.VariationKey == "on" && r25.VariationKey != "on" {
			t.Fatalf("monotonicity violated at 10->25 for %s", ctx.UserID)
		}
		if r25.VariationKey == "on" && r50.VariationKey != "on" {
			t.Fatalf("monotonicity violated at 25->50 for %s", ctx.UserID)
		}
		// Repeated evaluation stability
		r25Again := eng.Evaluate(snap25, "rollout-test", ctx)
		if r25.VariationKey != r25Again.VariationKey {
			t.Fatalf("stability violated for %s", ctx.UserID)
		}
	}
}

func TestTargetingRulesAndPrerequisites(t *testing.T) {
	eng := New()
	parent := boolFlagBundle("payments-v2", true, 100)
	child := boolFlagBundle("express-checkout", true, 0)
	child.Config.Prerequisites = []domain.Prerequisite{{FlagKey: "payments-v2", RequiredVariationKey: "on"}}
	child.Config.TargetingRules = []domain.TargetingRule{
		{
			ID:           "rule-enterprise-us",
			Name:         "Enterprise US",
			Priority:     1,
			VariationKey: "on",
			Conditions: []domain.Condition{
				{Attribute: "organization", Operator: domain.OpIn, Values: []string{"acme", "globex"}},
				{Attribute: "country", Operator: domain.OpEquals, Values: []string{"US"}},
				{Attribute: "seatCount", Operator: domain.OpGreater, Values: []string{"10"}},
			},
		},
	}

	snap := &domain.EnvironmentSnapshot{
		Version: 5,
		Flags: map[string]domain.FlagBundle{
			"payments-v2":      parent,
			"express-checkout": child,
		},
	}

	// Matches rule
	res := eng.Evaluate(snap, "express-checkout", domain.EvalContext{
		UserID:       "u-1",
		Organization: "acme",
		Country:      "US",
		Attributes:   map[string]interface{}{"seatCount": 25},
	})
	if res.VariationKey != "on" || res.Reason != domain.ReasonTargetingMatch || res.RuleID != "rule-enterprise-us" {
		t.Fatalf("expected targeting match, got %+v", res)
	}

	// Fails prerequisite when parent disabled
	parent.Config.Enabled = false
	snap.Flags["payments-v2"] = parent
	res = eng.Evaluate(snap, "express-checkout", domain.EvalContext{
		UserID:       "u-1",
		Organization: "acme",
		Country:      "US",
		Attributes:   map[string]interface{}{"seatCount": 25},
	})
	if res.VariationKey != "off" || res.Reason != domain.ReasonPrerequisiteFailed {
		t.Fatalf("expected prerequisite failed, got %+v", res)
	}

	// Cycle detection
	err := DetectPrerequisiteCycle(snap.Flags, "payments-v2", []domain.Prerequisite{{FlagKey: "express-checkout", RequiredVariationKey: "on"}})
	if err == nil {
		t.Fatalf("expected cycle detection error")
	}
}
