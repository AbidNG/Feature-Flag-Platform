package ffpsdk

import (
	"encoding/json"
	"time"
)

type FlagType string

const (
	FlagTypeBoolean FlagType = "boolean"
	FlagTypeString  FlagType = "string"
	FlagTypeNumber  FlagType = "number"
	FlagTypeJSON    FlagType = "json"
)

type EvaluationReason string

const (
	ReasonDisabled           EvaluationReason = "DISABLED"
	ReasonPrerequisiteFailed EvaluationReason = "PREREQUISITE_FAILED"
	ReasonBlocklist          EvaluationReason = "BLOCKLIST"
	ReasonAllowlist          EvaluationReason = "ALLOWLIST"
	ReasonTargetingMatch     EvaluationReason = "TARGETING_MATCH"
	ReasonPercentageRollout  EvaluationReason = "PERCENTAGE_ROLLOUT"
	ReasonFallthrough        EvaluationReason = "FALLTHROUGH"
	ReasonFlagNotFound       EvaluationReason = "FLAG_NOT_FOUND"
	ReasonTypeMismatch       EvaluationReason = "TYPE_MISMATCH"
	ReasonFallbackCached     EvaluationReason = "FALLBACK_CACHED"
	ReasonFallbackDefault    EvaluationReason = "FALLBACK_DEFAULT"
)

type EvalContext struct {
	UserID       string                 `json:"userId"`
	Organization string                 `json:"organization,omitempty"`
	Country      string                 `json:"country,omitempty"`
	Attributes   map[string]interface{} `json:"attributes,omitempty"`
}

type Variation struct {
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Value       json.RawMessage `json:"value"`
	Description string          `json:"description,omitempty"`
}

type Prerequisite struct {
	FlagKey              string `json:"flagKey"`
	RequiredVariationKey string `json:"requiredVariationKey"`
}

type Condition struct {
	Attribute string   `json:"attribute"`
	Operator  string   `json:"operator"`
	Values    []string `json:"values"`
}

type TargetingRule struct {
	ID                string      `json:"id"`
	Name              string      `json:"name"`
	Priority          int         `json:"priority"`
	Conditions        []Condition `json:"conditions"`
	VariationKey      string      `json:"variationKey"`
	RolloutPercentage *float64    `json:"rolloutPercentage,omitempty"`
}

type Flag struct {
	ID                  string      `json:"id"`
	Key                 string      `json:"key"`
	Name                string      `json:"name"`
	Type                FlagType    `json:"type"`
	Variations          []Variation `json:"variations"`
	DefaultVariationKey string      `json:"defaultVariationKey"`
}

type FlagConfig struct {
	ID                      string          `json:"id"`
	FlagID                  string          `json:"flagId"`
	EnvironmentID           string          `json:"environmentId"`
	Enabled                 bool            `json:"enabled"`
	OffVariationKey         string          `json:"offVariationKey"`
	FallthroughVariationKey string          `json:"fallthroughVariationKey"`
	RolloutPercentage       float64         `json:"rolloutPercentage"`
	RolloutVariationKey     string          `json:"rolloutVariationKey"`
	Salt                    string          `json:"salt"`
	Allowlist               []string        `json:"allowlist"`
	Blocklist               []string        `json:"blocklist"`
	Prerequisites           []Prerequisite  `json:"prerequisites"`
	TargetingRules          []TargetingRule `json:"targetingRules"`
	Version                 int64           `json:"version"`
}

type FlagBundle struct {
	Flag   Flag       `json:"flag"`
	Config FlagConfig `json:"config"`
}

type EnvironmentSnapshot struct {
	ProjectKey     string                `json:"projectKey"`
	EnvironmentKey string                `json:"environmentKey"`
	Version        int64                 `json:"version"`
	GeneratedAt    time.Time             `json:"generatedAt"`
	Flags          map[string]FlagBundle `json:"flags"`
}

type EvalResult struct {
	FlagKey      string           `json:"flagKey"`
	Value        json.RawMessage  `json:"value"`
	VariationKey string           `json:"variationKey"`
	Reason       EvaluationReason `json:"reason"`
	RuleID       string           `json:"ruleId,omitempty"`
	Bucket       *float64         `json:"bucket,omitempty"`
	Version      int64            `json:"version"`
}

type ConfigUpdateEvent struct {
	Type           string      `json:"type"`
	ProjectKey     string      `json:"projectKey"`
	EnvironmentID  string      `json:"environmentId"`
	EnvironmentKey string      `json:"environmentKey"`
	FlagKey        string      `json:"flagKey,omitempty"`
	Version        int64       `json:"version"`
	Timestamp      time.Time   `json:"timestamp"`
	Bundle         *FlagBundle `json:"bundle,omitempty"`
}

type TelemetryMetric struct {
	FlagKey      string  `json:"flagKey"`
	VariationKey string  `json:"variationKey,omitempty"`
	Count        int64   `json:"count"`
	Errors       int64   `json:"errors"`
	LatencyMs    float64 `json:"latencyMs"`
	MaxLatencyMs float64 `json:"maxLatencyMs"`
}
