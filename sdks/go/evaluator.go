package ffpsdk

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ComputeBucket deterministically hashes (flagKey, salt, userID) to [0.000, 99.999].
func ComputeBucket(flagKey, salt, userID string) float64 {
	sum := sha256.Sum256([]byte(flagKey + ":" + salt + ":" + userID))
	val := binary.BigEndian.Uint32(sum[:4])
	return float64(val%100000) / 1000.0
}

func evaluateSnapshot(snap *EnvironmentSnapshot, flagKey string, ctx EvalContext) EvalResult {
	return evaluateInternal(snap, flagKey, ctx, make(map[string]bool))
}

func evaluateInternal(snap *EnvironmentSnapshot, flagKey string, ctx EvalContext, visited map[string]bool) EvalResult {
	if snap == nil {
		return EvalResult{FlagKey: flagKey, Reason: ReasonFallbackDefault}
	}
	bundle, ok := snap.Flags[flagKey]
	if !ok {
		return EvalResult{FlagKey: flagKey, Reason: ReasonFlagNotFound, Version: snap.Version}
	}
	if visited[flagKey] {
		return makeEvalResult(bundle, bundle.Config.OffVariationKey, ReasonPrerequisiteFailed, "", nil)
	}
	visited[flagKey] = true
	defer delete(visited, flagKey)

	cfg := bundle.Config
	if !cfg.Enabled {
		return makeEvalResult(bundle, cfg.OffVariationKey, ReasonDisabled, "", nil)
	}

	for _, pre := range cfg.Prerequisites {
		if visited[pre.FlagKey] {
			return makeEvalResult(bundle, cfg.OffVariationKey, ReasonPrerequisiteFailed, "", nil)
		}
		pr := evaluateInternal(snap, pre.FlagKey, ctx, visited)
		if pr.Reason == ReasonFlagNotFound || pr.Reason == ReasonDisabled || pr.Reason == ReasonPrerequisiteFailed || pr.VariationKey != pre.RequiredVariationKey {
			return makeEvalResult(bundle, cfg.OffVariationKey, ReasonPrerequisiteFailed, "", nil)
		}
	}

	if ctx.UserID != "" {
		for _, b := range cfg.Blocklist {
			if b == ctx.UserID {
				return makeEvalResult(bundle, cfg.OffVariationKey, ReasonBlocklist, "", nil)
			}
		}
		for _, a := range cfg.Allowlist {
			if a == ctx.UserID {
				vk := cfg.RolloutVariationKey
				if vk == "" {
					vk = cfg.FallthroughVariationKey
				}
				return makeEvalResult(bundle, vk, ReasonAllowlist, "", nil)
			}
		}
	}

	if len(cfg.TargetingRules) > 0 {
		rules := make([]TargetingRule, len(cfg.TargetingRules))
		copy(rules, cfg.TargetingRules)
		sort.SliceStable(rules, func(i, j int) bool { return rules[i].Priority < rules[j].Priority })
		for _, rule := range rules {
			if matchesRule(rule, ctx) {
				if rule.RolloutPercentage != nil {
					pct := *rule.RolloutPercentage
					bucket := ComputeBucket(bundle.Flag.Key+":"+rule.ID, cfg.Salt, ctx.UserID)
					if pct > 0 && (pct >= 100 || bucket < pct) {
						return makeEvalResult(bundle, rule.VariationKey, ReasonTargetingMatch, rule.ID, &bucket)
					}
					continue
				}
				return makeEvalResult(bundle, rule.VariationKey, ReasonTargetingMatch, rule.ID, nil)
			}
		}
	}

	if cfg.RolloutPercentage > 0 && cfg.RolloutVariationKey != "" {
		bucket := ComputeBucket(bundle.Flag.Key, cfg.Salt, ctx.UserID)
		if cfg.RolloutPercentage >= 100 || bucket < cfg.RolloutPercentage {
			return makeEvalResult(bundle, cfg.RolloutVariationKey, ReasonPercentageRollout, "", &bucket)
		}
		return makeEvalResult(bundle, cfg.FallthroughVariationKey, ReasonFallthrough, "", &bucket)
	}

	return makeEvalResult(bundle, cfg.FallthroughVariationKey, ReasonFallthrough, "", nil)
}

func makeEvalResult(bundle FlagBundle, variationKey string, reason EvaluationReason, ruleID string, bucket *float64) EvalResult {
	var val json.RawMessage
	resolved := ""
	for _, v := range bundle.Flag.Variations {
		if v.Key == variationKey {
			val, resolved = v.Value, v.Key
			break
		}
	}
	if resolved == "" {
		for _, v := range bundle.Flag.Variations {
			if v.Key == bundle.Flag.DefaultVariationKey {
				val, resolved = v.Value, v.Key
				break
			}
		}
	}
	if resolved == "" && len(bundle.Flag.Variations) > 0 {
		val, resolved = bundle.Flag.Variations[0].Value, bundle.Flag.Variations[0].Key
	}
	return EvalResult{
		FlagKey:      bundle.Flag.Key,
		Value:        val,
		VariationKey: resolved,
		Reason:       reason,
		RuleID:       ruleID,
		Bucket:       bucket,
		Version:      bundle.Config.Version,
	}
}

func matchesRule(rule TargetingRule, ctx EvalContext) bool {
	if len(rule.Conditions) == 0 {
		return false
	}
	for _, c := range rule.Conditions {
		if !matchesCondition(c, ctx) {
			return false
		}
	}
	return true
}

func matchesCondition(c Condition, ctx EvalContext) bool {
	raw, ok := resolveAttr(c.Attribute, ctx)
	if !ok {
		return false
	}
	strVal := fmt.Sprintf("%v", raw)
	switch c.Operator {
	case "eq", "in":
		for _, v := range c.Values {
			if strVal == v {
				return true
			}
		}
		return false
	case "neq", "not_in":
		for _, v := range c.Values {
			if strVal == v {
				return false
			}
		}
		return len(c.Values) > 0
	case "contains":
		for _, v := range c.Values {
			if strings.Contains(strVal, v) {
				return true
			}
		}
		return false
	case "starts_with":
		for _, v := range c.Values {
			if strings.HasPrefix(strVal, v) {
				return true
			}
		}
		return false
	case "ends_with":
		for _, v := range c.Values {
			if strings.HasSuffix(strVal, v) {
				return true
			}
		}
		return false
	case "gt":
		a, err1 := strconv.ParseFloat(strVal, 64)
		if err1 != nil || len(c.Values) == 0 {
			return false
		}
		t, err2 := strconv.ParseFloat(c.Values[0], 64)
		return err2 == nil && a > t
	case "lt":
		a, err1 := strconv.ParseFloat(strVal, 64)
		if err1 != nil || len(c.Values) == 0 {
			return false
		}
		t, err2 := strconv.ParseFloat(c.Values[0], 64)
		return err2 == nil && a < t
	case "regex":
		for _, p := range c.Values {
			if re, err := regexp.Compile(p); err == nil && re.MatchString(strVal) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func resolveAttr(attr string, ctx EvalContext) (interface{}, bool) {
	switch attr {
	case "userId", "user_id":
		if ctx.UserID != "" {
			return ctx.UserID, true
		}
		return nil, false
	case "organization", "org":
		if ctx.Organization != "" {
			return ctx.Organization, true
		}
	case "country":
		if ctx.Country != "" {
			return ctx.Country, true
		}
	}
	if ctx.Attributes != nil {
		if v, ok := ctx.Attributes[attr]; ok && v != nil {
			return v, true
		}
	}
	return nil, false
}
