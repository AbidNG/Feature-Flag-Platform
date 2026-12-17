package domain

import (
	"encoding/json"
	"time"
)

// FlagType defines supported flag value types.
type FlagType string

const (
	FlagTypeBoolean FlagType = "boolean"
	FlagTypeString  FlagType = "string"
	FlagTypeNumber  FlagType = "number"
	FlagTypeJSON    FlagType = "json"
)

// Operator defines targeting rule attribute comparison operators.
type Operator string

const (
	OpEquals     Operator = "eq"
	OpNotEquals  Operator = "neq"
	OpIn         Operator = "in"
	OpNotIn      Operator = "not_in"
	OpContains   Operator = "contains"
	OpStartsWith Operator = "starts_with"
	OpEndsWith   Operator = "ends_with"
	OpGreater    Operator = "gt"
	OpLess       Operator = "lt"
	OpRegex      Operator = "regex"
)

// EvaluationReason explains why a particular variation was returned.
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
	ReasonError              EvaluationReason = "ERROR"
	ReasonFallbackCached     EvaluationReason = "FALLBACK_CACHED"
	ReasonFallbackDefault    EvaluationReason = "FALLBACK_DEFAULT"
)

// RollbackAction specifies how the automated rollback engine mitigates a spike.
type RollbackAction string

const (
	RollbackActionDisable          RollbackAction = "disable"
	RollbackActionRevertPrevious   RollbackAction = "revert_previous"
	RollbackActionReducePercentage RollbackAction = "reduce_percentage"
)

// Project groups feature flags and environments for a product or service.
type Project struct {
	ID          string    `json:"id"`
	Key         string    `json:"key"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	CreatedAt   time.Time `json:"createdAt"`
	UpdatedAt   time.Time `json:"updatedAt"`
}

// Environment represents an isolated deployment stage (development, staging, production).
type Environment struct {
	ID            string    `json:"id"`
	ProjectID     string    `json:"projectId"`
	Key           string    `json:"key"`
	Name          string    `json:"name"`
	SDKKey        string    `json:"sdkKey"`
	ConfigVersion int64     `json:"configVersion"`
	CreatedAt     time.Time `json:"createdAt"`
}

// Variation represents one possible value of a feature flag.
type Variation struct {
	Key         string          `json:"key"`
	Name        string          `json:"name"`
	Value       json.RawMessage `json:"value"`
	Description string          `json:"description,omitempty"`
}

// Prerequisite requires another flag in the same environment to evaluate to a specific variation.
type Prerequisite struct {
	FlagKey              string `json:"flagKey"`
	RequiredVariationKey string `json:"requiredVariationKey"`
}

// Condition checks a single user context attribute.
type Condition struct {
	Attribute string   `json:"attribute"`
	Operator  Operator `json:"operator"`
	Values    []string `json:"values"`
}

// TargetingRule evaluates conditions (AND semantics) and serves a variation or percentage rollout.
type TargetingRule struct {
	ID                string      `json:"id"`
	Name              string      `json:"name"`
	Priority          int         `json:"priority"`
	Conditions        []Condition `json:"conditions"`
	VariationKey      string      `json:"variationKey"`
	RolloutPercentage *float64    `json:"rolloutPercentage,omitempty"` // nil => 100% of matching users
}

// Flag holds metadata and variations shared across environments.
type Flag struct {
	ID                  string      `json:"id"`
	ProjectID           string      `json:"projectId"`
	Key                 string      `json:"key"`
	Name                string      `json:"name"`
	Description         string      `json:"description"`
	Type                FlagType    `json:"type"`
	Owner               string      `json:"owner"`
	Tags                []string    `json:"tags"`
	Variations          []Variation `json:"variations"`
	DefaultVariationKey string      `json:"defaultVariationKey"`
	Archived            bool        `json:"archived"`
	CreatedAt           time.Time   `json:"createdAt"`
	UpdatedAt           time.Time   `json:"updatedAt"`
}

// FlagConfig holds environment-specific rollout, targeting, and prerequisite configuration.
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
	UpdatedBy               string          `json:"updatedBy"`
	UpdatedAt               time.Time       `json:"updatedAt"`
}

// FlagWithConfig bundles a Flag with its environment-specific FlagConfig and optional RollbackPolicy.
type FlagWithConfig struct {
	Flag           Flag            `json:"flag"`
	Config         FlagConfig      `json:"config"`
	RollbackPolicy *RollbackPolicy `json:"rollbackPolicy,omitempty"`
}

// EnvironmentSnapshot is the versioned payload cached in Redis and distributed to SDKs.
type EnvironmentSnapshot struct {
	ProjectKey     string                `json:"projectKey"`
	EnvironmentKey string                `json:"environmentKey"`
	Version        int64                 `json:"version"`
	GeneratedAt    time.Time             `json:"generatedAt"`
	Flags          map[string]FlagBundle `json:"flags"`
}

// FlagBundle is the compact evaluation-ready representation of a flag in an environment.
type FlagBundle struct {
	Flag   Flag       `json:"flag"`
	Config FlagConfig `json:"config"`
}

// EvalContext provides user and request attributes for flag evaluation.
type EvalContext struct {
	UserID       string                 `json:"userId"`
	Organization string                 `json:"organization,omitempty"`
	Country      string                 `json:"country,omitempty"`
	Attributes   map[string]interface{} `json:"attributes,omitempty"`
}

// EvalResult returns the evaluated value along with variation metadata and debugging reason.
type EvalResult struct {
	FlagKey      string           `json:"flagKey"`
	Value        json.RawMessage  `json:"value"`
	VariationKey string           `json:"variationKey"`
	Reason       EvaluationReason `json:"reason"`
	RuleID       string           `json:"ruleId,omitempty"`
	Bucket       *float64         `json:"bucket,omitempty"`
	Version      int64            `json:"version"`
}

// FlagVersion stores an immutable snapshot of a flag config for audit and 1-click restore.
type FlagVersion struct {
	ID            string     `json:"id"`
	FlagID        string     `json:"flagId"`
	EnvironmentID string     `json:"environmentId"`
	Version       int64      `json:"version"`
	Snapshot      FlagConfig `json:"snapshot"`
	ChangeType    string     `json:"changeType"`
	Reason        string     `json:"reason"`
	ChangedBy     string     `json:"changedBy"`
	CreatedAt     time.Time  `json:"createdAt"`
}

// RollbackPolicy configures automated rollback thresholds and safeguards.
type RollbackPolicy struct {
	ID                      string         `json:"id"`
	FlagID                  string         `json:"flagId"`
	EnvironmentID           string         `json:"environmentId"`
	Enabled                 bool           `json:"enabled"`
	ErrorRateThreshold      float64        `json:"errorRateThreshold"`     // 0.0 - 1.0 (e.g. 0.05 = 5%)
	LatencyP95ThresholdMs   float64        `json:"latencyP95ThresholdMs"`  // 0 disables latency trigger
	WindowSeconds           int            `json:"windowSeconds"`          // rolling monitoring window
	MinSamples              int            `json:"minSamples"`             // minimum requests before rollback can trigger
	CooldownSeconds         int            `json:"cooldownSeconds"`        // minimum time between auto-rollbacks
	Action                  RollbackAction `json:"action"`                 // disable | revert_previous | reduce_percentage
	ReduceToPercentage      float64        `json:"reduceToPercentage"`     // used when action == reduce_percentage
	MaxConsecutiveRollbacks int            `json:"maxConsecutiveRollbacks"`
	ConsecutiveRollbacks    int            `json:"consecutiveRollbacks"`
	LastRollbackAt          *time.Time     `json:"lastRollbackAt,omitempty"`
	LockedUntilAck          bool           `json:"lockedUntilAck"`
	UpdatedAt               time.Time      `json:"updatedAt"`
}

// RollbackEvent captures every automated or manual rollback action.
type RollbackEvent struct {
	ID             string     `json:"id"`
	ProjectID      string     `json:"projectId"`
	EnvironmentID  string     `json:"environmentId"`
	FlagID         string     `json:"flagId"`
	FlagKey        string     `json:"flagKey"`
	EnvironmentKey string     `json:"environmentKey"`
	TriggerType    string     `json:"triggerType"` // auto | manual
	ActionTaken    string     `json:"actionTaken"`
	Reason         string     `json:"reason"`
	ErrorRate      float64    `json:"errorRate"`
	Threshold      float64    `json:"threshold"`
	SampleSize     int        `json:"sampleSize"`
	P95LatencyMs   float64    `json:"p95LatencyMs"`
	PreviousConfig FlagConfig `json:"previousConfig"`
	NewConfig      FlagConfig `json:"newConfig"`
	TriggeredBy    string     `json:"triggeredBy"`
	Acknowledged   bool       `json:"acknowledged"`
	CreatedAt      time.Time  `json:"createdAt"`
}

// AuditLog records configuration changes and rollback events.
type AuditLog struct {
	ID             string          `json:"id"`
	ProjectID      string          `json:"projectId,omitempty"`
	EnvironmentID  string          `json:"environmentId,omitempty"`
	FlagID         string          `json:"flagId,omitempty"`
	FlagKey        string          `json:"flagKey"`
	EnvironmentKey string          `json:"environmentKey"`
	Actor          string          `json:"actor"`
	ActorType      string          `json:"actorType"` // user | system | api_key
	Action         string          `json:"action"`
	Reason         string          `json:"reason"`
	PreviousValue  json.RawMessage `json:"previousValue,omitempty"`
	CurrentValue   json.RawMessage `json:"currentValue,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
}

// TelemetryMetric represents a single flag evaluation/request outcome reported by an SDK or app.
type TelemetryMetric struct {
	FlagKey      string  `json:"flagKey"`
	VariationKey string  `json:"variationKey,omitempty"`
	Count        int64   `json:"count"`
	Errors       int64   `json:"errors"`
	LatencyMs    float64 `json:"latencyMs"`    // average or total latency sample
	MaxLatencyMs float64 `json:"maxLatencyMs"` // optional max/p95 sample
}

// TelemetryBatch is submitted by SDKs or apps to report rollout health.
type TelemetryBatch struct {
	Metrics []TelemetryMetric `json:"metrics"`
}

// FlagHealthStats summarizes rolling rollout health for a flag in an environment.
type FlagHealthStats struct {
	FlagKey       string    `json:"flagKey"`
	EnvironmentID string    `json:"environmentId"`
	Evaluations   int64     `json:"evaluations"`
	Errors        int64     `json:"errors"`
	ErrorRate     float64   `json:"errorRate"`
	AvgLatencyMs  float64   `json:"avgLatencyMs"`
	P95LatencyMs  float64   `json:"p95LatencyMs"`
	WindowSeconds int       `json:"windowSeconds"`
	LastUpdatedAt time.Time `json:"lastUpdatedAt"`
}

// ConfigUpdateEvent is published over Redis Pub/Sub and SSE streams whenever config changes.
type ConfigUpdateEvent struct {
	Type           string     `json:"type"` // flag_updated | flag_deleted | snapshot_refresh | rollback
	ProjectKey     string     `json:"projectKey"`
	EnvironmentID  string     `json:"environmentId"`
	EnvironmentKey string     `json:"environmentKey"`
	FlagKey        string     `json:"flagKey,omitempty"`
	Version        int64      `json:"version"`
	Timestamp      time.Time  `json:"timestamp"`
	Bundle         *FlagBundle `json:"bundle,omitempty"`
}

// User represents an authenticated dashboard/management user.
type User struct {
	ID           string    `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	Role         string    `json:"role"` // admin | editor | viewer
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"createdAt"`
}
