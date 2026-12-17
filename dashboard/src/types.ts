export type FlagType = "boolean" | "string" | "number" | "json";
export type Operator = "eq" | "neq" | "in" | "not_in" | "contains" | "starts_with" | "ends_with" | "gt" | "lt" | "regex";

export interface Project {
  id: string;
  key: string;
  name: string;
  description: string;
  createdAt: string;
}

export interface Environment {
  id: string;
  projectId: string;
  key: string;
  name: string;
  sdkKey: string;
  configVersion: number;
}

export interface Variation {
  key: string;
  name: string;
  value: unknown;
  description?: string;
}

export interface Prerequisite {
  flagKey: string;
  requiredVariationKey: string;
}

export interface Condition {
  attribute: string;
  operator: Operator;
  values: string[];
}

export interface TargetingRule {
  id: string;
  name: string;
  priority: number;
  conditions: Condition[];
  variationKey: string;
  rolloutPercentage?: number;
}

export interface Flag {
  id: string;
  projectId: string;
  key: string;
  name: string;
  description: string;
  type: FlagType;
  owner: string;
  tags: string[];
  variations: Variation[];
  defaultVariationKey: string;
  createdAt: string;
  updatedAt: string;
}

export interface FlagConfig {
  id: string;
  flagId: string;
  environmentId: string;
  enabled: boolean;
  offVariationKey: string;
  fallthroughVariationKey: string;
  rolloutPercentage: number;
  rolloutVariationKey: string;
  salt: string;
  allowlist: string[];
  blocklist: string[];
  prerequisites: Prerequisite[];
  targetingRules: TargetingRule[];
  version: number;
  updatedBy: string;
  updatedAt: string;
}

export interface RollbackPolicy {
  id: string;
  flagId: string;
  environmentId: string;
  enabled: boolean;
  errorRateThreshold: number;
  latencyP95ThresholdMs: number;
  windowSeconds: number;
  minSamples: number;
  cooldownSeconds: number;
  action: "disable" | "revert_previous" | "reduce_percentage";
  reduceToPercentage: number;
  maxConsecutiveRollbacks: number;
  consecutiveRollbacks: number;
  lastRollbackAt?: string;
  lockedUntilAck: boolean;
}

export interface FlagWithConfig {
  flag: Flag;
  config: FlagConfig;
  rollbackPolicy?: RollbackPolicy;
}

export interface FlagVersion {
  id: string;
  version: number;
  snapshot: FlagConfig;
  changeType: string;
  reason: string;
  changedBy: string;
  createdAt: string;
}

export interface FlagHealthStats {
  flagKey: string;
  environmentId: string;
  evaluations: number;
  errors: number;
  errorRate: number;
  avgLatencyMs: number;
  p95LatencyMs: number;
  windowSeconds: number;
  lastUpdatedAt: string;
}

export interface FlagHealthEntry {
  flagKey: string;
  flagName: string;
  enabled: boolean;
  rolloutPercentage: number;
  policy?: RollbackPolicy;
  live: FlagHealthStats;
  history: FlagHealthStats[];
}

export interface RollbackEvent {
  id: string;
  flagKey: string;
  environmentKey: string;
  triggerType: "auto" | "manual";
  actionTaken: string;
  reason: string;
  errorRate: number;
  threshold: number;
  sampleSize: number;
  p95LatencyMs: number;
  previousConfig: FlagConfig;
  newConfig: FlagConfig;
  triggeredBy: string;
  acknowledged: boolean;
  createdAt: string;
}

export interface AuditLog {
  id: string;
  flagKey: string;
  environmentKey: string;
  actor: string;
  actorType: "user" | "system" | "api_key";
  action: string;
  reason: string;
  previousValue?: unknown;
  currentValue?: unknown;
  createdAt: string;
}

export interface EvalResult {
  flagKey: string;
  value: unknown;
  variationKey: string;
  reason: string;
  ruleId?: string;
  bucket?: number;
  version: number;
}
