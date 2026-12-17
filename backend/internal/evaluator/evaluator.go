package evaluator

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/feature-flag-platform/backend/internal/domain"
)

// Engine evaluates feature flags purely in-memory against an EnvironmentSnapshot.
type Engine struct{}

// New creates a new Engine instance.
func New() *Engine {
	return &Engine{}
}

// ComputeBucket deterministically maps (flagKey, salt, userID) to [0.000, 99.999].
// Using SHA-256 ensures uniform distribution and identical results across Go and TypeScript SDKs.
func ComputeBucket(flagKey, salt, userID string) float64 {
	input := flagKey + ":" + salt + ":" + userID
	sum := sha256.Sum256([]byte(input))
	val := binary.BigEndian.Uint32(sum[:4])
	return float64(val%100000) / 1000.0
}

// Evaluate evaluates a single flag for a given context against the snapshot.
func (e *Engine) Evaluate(snapshot *domain.EnvironmentSnapshot, flagKey string, ctx domain.EvalContext) domain.EvalResult {
	return e.evaluateInternal(snapshot, flagKey, ctx, make(map[string]bool))
}

// EvaluateAll evaluates every flag in the snapshot for a given context.
func (e *Engine) EvaluateAll(snapshot *domain.EnvironmentSnapshot, ctx domain.EvalContext) map[string]domain.EvalResult {
	results := make(map[string]domain.EvalResult)
	if snapshot == nil {
		return results
	}
	for key := range snapshot.Flags {
		results[key] = e.evaluateInternal(snapshot, key, ctx, make(map[string]bool))
	}
	return results
}

func (e *Engine) evaluateInternal(
	snapshot *domain.EnvironmentSnapshot,
	flagKey string,
	ctx domain.EvalContext,
	visited map[string]bool,
) domain.EvalResult {
	if snapshot == nil {
		return domain.EvalResult{
			FlagKey: flagKey,
			Reason:  domain.ReasonFlagNotFound,
		}
	}

	bundle, ok := snapshot.Flags[flagKey]
	if !ok {
		return domain.EvalResult{
			FlagKey: flagKey,
			Reason:  domain.ReasonFlagNotFound,
			Version: snapshot.Version,
		}
	}

	if visited[flagKey] {
		return makeResult(bundle, bundle.Config.OffVariationKey, domain.ReasonPrerequisiteFailed, "", nil)
	}
	visited[flagKey] = true
	defer delete(visited, flagKey)

	cfg := bundle.Config

	// 1. Flag disabled check.
	if !cfg.Enabled {
		return makeResult(bundle, cfg.OffVariationKey, domain.ReasonDisabled, "", nil)
	}

	// 2. Prerequisites check.
	for _, prereq := range cfg.Prerequisites {
		if visited[prereq.FlagKey] {
			return makeResult(bundle, cfg.OffVariationKey, domain.ReasonPrerequisiteFailed, "", nil)
		}
		preRes := e.evaluateInternal(snapshot, prereq.FlagKey, ctx, visited)
		if preRes.Reason == domain.ReasonFlagNotFound ||
			preRes.Reason == domain.ReasonDisabled ||
			preRes.Reason == domain.ReasonPrerequisiteFailed ||
			preRes.VariationKey != prereq.RequiredVariationKey {
			return makeResult(bundle, cfg.OffVariationKey, domain.ReasonPrerequisiteFailed, "", nil)
		}
	}

	// 3. Blocklist takes precedence over allowlist and targeting.
	for _, blocked := range cfg.Blocklist {
		if blocked == ctx.UserID && ctx.UserID != "" {
			return makeResult(bundle, cfg.OffVariationKey, domain.ReasonBlocklist, "", nil)
		}
	}

	// 4. Allowlist.
	for _, allowed := range cfg.Allowlist {
		if allowed == ctx.UserID && ctx.UserID != "" {
			varKey := cfg.RolloutVariationKey
			if varKey == "" {
				varKey = cfg.FallthroughVariationKey
			}
			return makeResult(bundle, varKey, domain.ReasonAllowlist, "", nil)
		}
	}

	// 5. Targeting rules sorted by Priority ascending.
	if len(cfg.TargetingRules) > 0 {
		rules := make([]domain.TargetingRule, len(cfg.TargetingRules))
		copy(rules, cfg.TargetingRules)
		sort.SliceStable(rules, func(i, j int) bool {
			return rules[i].Priority < rules[j].Priority
		})

		for _, rule := range rules {
			if matchesRule(rule, ctx) {
				if rule.RolloutPercentage != nil {
					pct := *rule.RolloutPercentage
					bucket := ComputeBucket(bundle.Flag.Key+":"+rule.ID, cfg.Salt, ctx.UserID)
					if pct > 0 && (pct >= 100 || bucket < pct) {
						return makeResult(bundle, rule.VariationKey, domain.ReasonTargetingMatch, rule.ID, &bucket)
					}
					continue
				}
				return makeResult(bundle, rule.VariationKey, domain.ReasonTargetingMatch, rule.ID, nil)
			}
		}
	}

	// 6. Percentage rollout check.
	if cfg.RolloutPercentage > 0 && cfg.RolloutVariationKey != "" {
		bucket := ComputeBucket(bundle.Flag.Key, cfg.Salt, ctx.UserID)
		if cfg.RolloutPercentage >= 100 || bucket < cfg.RolloutPercentage {
			return makeResult(bundle, cfg.RolloutVariationKey, domain.ReasonPercentageRollout, "", &bucket)
		}
		return makeResult(bundle, cfg.FallthroughVariationKey, domain.ReasonFallthrough, "", &bucket)
	}

	// 7. Fallthrough variation.
	return makeResult(bundle, cfg.FallthroughVariationKey, domain.ReasonFallthrough, "", nil)
}

func makeResult(
	bundle domain.FlagBundle,
	variationKey string,
	reason domain.EvaluationReason,
	ruleID string,
	bucket *float64,
) domain.EvalResult {
	val, resolvedKey := findVariationValue(bundle.Flag, variationKey)
	return domain.EvalResult{
		FlagKey:      bundle.Flag.Key,
		Value:        val,
		VariationKey: resolvedKey,
		Reason:       reason,
		RuleID:       ruleID,
		Bucket:       bucket,
		Version:      bundle.Config.Version,
	}
}

func findVariationValue(flag domain.Flag, variationKey string) (json.RawMessage, string) {
	for _, v := range flag.Variations {
		if v.Key == variationKey {
			return v.Value, v.Key
		}
	}
	for _, v := range flag.Variations {
		if v.Key == flag.DefaultVariationKey {
			return v.Value, v.Key
		}
	}
	if len(flag.Variations) > 0 {
		return flag.Variations[0].Value, flag.Variations[0].Key
	}
	return json.RawMessage("null"), ""
}

func matchesRule(rule domain.TargetingRule, ctx domain.EvalContext) bool {
	if len(rule.Conditions) == 0 {
		return false
	}
	for _, cond := range rule.Conditions {
		if !matchesCondition(cond, ctx) {
			return false
		}
	}
	return true
}

func matchesCondition(cond domain.Condition, ctx domain.EvalContext) bool {
	rawVal, exists := resolveAttribute(cond.Attribute, ctx)
	if !exists {
		return false
	}
	strVal := fmt.Sprintf("%v", rawVal)

	switch cond.Operator {
	case domain.OpEquals:
		for _, target := range cond.Values {
			if strVal == target {
				return true
			}
		}
		return false
	case domain.OpNotEquals:
		for _, target := range cond.Values {
			if strVal == target {
				return false
			}
		}
		return len(cond.Values) > 0
	case domain.OpIn:
		for _, target := range cond.Values {
			if strVal == target {
				return true
			}
		}
		return false
	case domain.OpNotIn:
		for _, target := range cond.Values {
			if strVal == target {
				return false
			}
		}
		return len(cond.Values) > 0
	case domain.OpContains:
		for _, target := range cond.Values {
			if strings.Contains(strVal, target) {
				return true
			}
		}
		return false
	case domain.OpStartsWith:
		for _, target := range cond.Values {
			if strings.HasPrefix(strVal, target) {
				return true
			}
		}
		return false
	case domain.OpEndsWith:
		for _, target := range cond.Values {
			if strings.HasSuffix(strVal, target) {
				return true
			}
		}
		return false
	case domain.OpGreater:
		actualNum, err := toFloat64(rawVal)
		if err != nil || len(cond.Values) == 0 {
			return false
		}
		targetNum, err := strconv.ParseFloat(cond.Values[0], 64)
		if err != nil {
			return false
		}
		return actualNum > targetNum
	case domain.OpLess:
		actualNum, err := toFloat64(rawVal)
		if err != nil || len(cond.Values) == 0 {
			return false
		}
		targetNum, err := strconv.ParseFloat(cond.Values[0], 64)
		if err != nil {
			return false
		}
		return actualNum < targetNum
	case domain.OpRegex:
		for _, pattern := range cond.Values {
			re, err := regexp.Compile(pattern)
			if err == nil && re.MatchString(strVal) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func resolveAttribute(attr string, ctx domain.EvalContext) (interface{}, bool) {
	switch attr {
	case "userId", "user_id":
		if ctx.UserID == "" {
			return nil, false
		}
		return ctx.UserID, true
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

func toFloat64(v interface{}) (float64, error) {
	switch n := v.(type) {
	case float64:
		return n, nil
	case float32:
		return float64(n), nil
	case int:
		return float64(n), nil
	case int64:
		return float64(n), nil
	case string:
		return strconv.ParseFloat(n, 64)
	default:
		return strconv.ParseFloat(fmt.Sprintf("%v", v), 64)
	}
}

// DetectPrerequisiteCycle checks if updating flagKey's prerequisites would introduce a dependency cycle.
func DetectPrerequisiteCycle(flags map[string]domain.FlagBundle, flagKey string, prereqs []domain.Prerequisite) error {
	adj := make(map[string][]string, len(flags)+1)
	for k, b := range flags {
		for _, p := range b.Config.Prerequisites {
			adj[k] = append(adj[k], p.FlagKey)
		}
	}
	var direct []string
	for _, p := range prereqs {
		if p.FlagKey == flagKey {
			return fmt.Errorf("flag %q cannot depend on itself", flagKey)
		}
		direct = append(direct, p.FlagKey)
	}
	adj[flagKey] = direct

	visited := make(map[string]int) // 0=unvisited, 1=visiting, 2=done
	var dfs func(node string) error
	dfs = func(node string) error {
		visited[node] = 1
		for _, dep := range adj[node] {
			if visited[dep] == 1 {
				return fmt.Errorf("prerequisite cycle detected involving %q -> %q", node, dep)
			}
			if visited[dep] == 0 {
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		visited[node] = 2
		return nil
	}

	return dfs(flagKey)
}
