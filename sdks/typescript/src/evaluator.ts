import { computeBucket } from "./hash.js";

export type FlagType = "boolean" | "string" | "number" | "json";

export type Operator =
  | "eq"
  | "neq"
  | "in"
  | "not_in"
  | "contains"
  | "starts_with"
  | "ends_with"
  | "gt"
  | "lt"
  | "regex";

export type EvaluationReason =
  | "DISABLED"
  | "PREREQUISITE_FAILED"
  | "BLOCKLIST"
  | "ALLOWLIST"
  | "TARGETING_MATCH"
  | "PERCENTAGE_ROLLOUT"
  | "FALLTHROUGH"
  | "FLAG_NOT_FOUND"
  | "TYPE_MISMATCH"
  | "ERROR"
  | "FALLBACK_CACHED"
  | "FALLBACK_DEFAULT";

export interface EvalContext {
  userId: string;
  organization?: string;
  country?: string;
  attributes?: Record<string, unknown>;
}

export interface Variation<T = unknown> {
  key: string;
  name: string;
  value: T;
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
}

export interface FlagBundle {
  flag: Flag;
  config: FlagConfig;
}

export interface EnvironmentSnapshot {
  projectKey: string;
  environmentKey: string;
  version: number;
  generatedAt: string;
  flags: Record<string, FlagBundle>;
}

export interface EvaluationDetail<T = unknown> {
  flagKey: string;
  value: T;
  variationKey: string;
  reason: EvaluationReason;
  ruleId?: string;
  bucket?: number;
  version: number;
}

export function evaluateSnapshot<T>(
  snapshot: EnvironmentSnapshot | null,
  flagKey: string,
  context: EvalContext,
  defaultValue: T
): EvaluationDetail<T> {
  if (!snapshot) {
    return {
      flagKey,
      value: defaultValue,
      variationKey: "",
      reason: "FALLBACK_DEFAULT",
      version: 0,
    };
  }
  return evaluateInternal(snapshot, flagKey, context, defaultValue, new Set());
}

function evaluateInternal<T>(
  snapshot: EnvironmentSnapshot,
  flagKey: string,
  context: EvalContext,
  defaultValue: T,
  visited: Set<string>
): EvaluationDetail<T> {
  const bundle = snapshot.flags?.[flagKey];
  if (!bundle) {
    return {
      flagKey,
      value: defaultValue,
      variationKey: "",
      reason: "FLAG_NOT_FOUND",
      version: snapshot.version,
    };
  }

  if (visited.has(flagKey)) {
    return makeResult(bundle, bundle.config.offVariationKey, "PREREQUISITE_FAILED", defaultValue);
  }
  visited.add(flagKey);

  try {
    const cfg = bundle.config;
    if (!cfg.enabled) {
      return makeResult(bundle, cfg.offVariationKey, "DISABLED", defaultValue);
    }

    for (const prereq of cfg.prerequisites ?? []) {
      if (visited.has(prereq.flagKey)) {
        return makeResult(bundle, cfg.offVariationKey, "PREREQUISITE_FAILED", defaultValue);
      }
      const preRes = evaluateInternal(snapshot, prereq.flagKey, context, undefined as unknown, visited);
      if (
        preRes.reason === "FLAG_NOT_FOUND" ||
        preRes.reason === "DISABLED" ||
        preRes.reason === "PREREQUISITE_FAILED" ||
        preRes.variationKey !== prereq.requiredVariationKey
      ) {
        return makeResult(bundle, cfg.offVariationKey, "PREREQUISITE_FAILED", defaultValue);
      }
    }

    if (context.userId && (cfg.blocklist ?? []).includes(context.userId)) {
      return makeResult(bundle, cfg.offVariationKey, "BLOCKLIST", defaultValue);
    }

    if (context.userId && (cfg.allowlist ?? []).includes(context.userId)) {
      const varKey = cfg.rolloutVariationKey || cfg.fallthroughVariationKey;
      return makeResult(bundle, varKey, "ALLOWLIST", defaultValue);
    }

    const rules = [...(cfg.targetingRules ?? [])].sort((a, b) => a.priority - b.priority);
    for (const rule of rules) {
      if (matchesRule(rule, context)) {
        if (rule.rolloutPercentage !== undefined && rule.rolloutPercentage !== null) {
          const bucket = computeBucket(`${bundle.flag.key}:${rule.id}`, cfg.salt, context.userId ?? "");
          if (rule.rolloutPercentage > 0 && (rule.rolloutPercentage >= 100 || bucket < rule.rolloutPercentage)) {
            return makeResult(bundle, rule.variationKey, "TARGETING_MATCH", defaultValue, rule.id, bucket);
          }
          continue;
        }
        return makeResult(bundle, rule.variationKey, "TARGETING_MATCH", defaultValue, rule.id);
      }
    }

    if (cfg.rolloutPercentage > 0 && cfg.rolloutVariationKey) {
      const bucket = computeBucket(bundle.flag.key, cfg.salt, context.userId ?? "");
      if (cfg.rolloutPercentage >= 100 || bucket < cfg.rolloutPercentage) {
        return makeResult(bundle, cfg.rolloutVariationKey, "PERCENTAGE_ROLLOUT", defaultValue, undefined, bucket);
      }
      return makeResult(bundle, cfg.fallthroughVariationKey, "FALLTHROUGH", defaultValue, undefined, bucket);
    }

    return makeResult(bundle, cfg.fallthroughVariationKey, "FALLTHROUGH", defaultValue);
  } finally {
    visited.delete(flagKey);
  }
}

function makeResult<T>(
  bundle: FlagBundle,
  variationKey: string,
  reason: EvaluationReason,
  defaultValue: T,
  ruleId?: string,
  bucket?: number
): EvaluationDetail<T> {
  const variation =
    bundle.flag.variations.find((v) => v.key === variationKey) ??
    bundle.flag.variations.find((v) => v.key === bundle.flag.defaultVariationKey) ??
    bundle.flag.variations[0];

  if (!variation) {
    return {
      flagKey: bundle.flag.key,
      value: defaultValue,
      variationKey: "",
      reason: "FALLBACK_DEFAULT",
      version: bundle.config.version,
    };
  }

  if (defaultValue !== undefined && defaultValue !== null) {
    const expectedType = typeof defaultValue;
    const actualType = typeof variation.value;
    if (expectedType !== actualType && (expectedType === "boolean" || expectedType === "number" || expectedType === "string")) {
      return {
        flagKey: bundle.flag.key,
        value: defaultValue,
        variationKey: variation.key,
        reason: "TYPE_MISMATCH",
        ruleId,
        bucket,
        version: bundle.config.version,
      };
    }
  }

  return {
    flagKey: bundle.flag.key,
    value: variation.value as T,
    variationKey: variation.key,
    reason,
    ruleId,
    bucket,
    version: bundle.config.version,
  };
}

function matchesRule(rule: TargetingRule, context: EvalContext): boolean {
  if (!rule.conditions || rule.conditions.length === 0) return false;
  return rule.conditions.every((cond) => matchesCondition(cond, context));
}

function matchesCondition(cond: Condition, context: EvalContext): boolean {
  const raw = resolveAttribute(cond.attribute, context);
  if (raw === undefined || raw === null) return false;
  const strVal = String(raw);

  switch (cond.operator) {
    case "eq":
    case "in":
      return cond.values.includes(strVal);
    case "neq":
    case "not_in":
      return cond.values.length > 0 && !cond.values.includes(strVal);
    case "contains":
      return cond.values.some((v) => strVal.includes(v));
    case "starts_with":
      return cond.values.some((v) => strVal.startsWith(v));
    case "ends_with":
      return cond.values.some((v) => strVal.endsWith(v));
    case "gt": {
      const actual = Number(raw);
      const target = Number(cond.values[0]);
      return !Number.isNaN(actual) && !Number.isNaN(target) && actual > target;
    }
    case "lt": {
      const actual = Number(raw);
      const target = Number(cond.values[0]);
      return !Number.isNaN(actual) && !Number.isNaN(target) && actual < target;
    }
    case "regex":
      return cond.values.some((pattern) => {
        try {
          return new RegExp(pattern).test(strVal);
        } catch {
          return false;
        }
      });
    default:
      return false;
  }
}

function resolveAttribute(attr: string, context: EvalContext): unknown {
  if (attr === "userId" || attr === "user_id") return context.userId || undefined;
  if ((attr === "organization" || attr === "org") && context.organization) return context.organization;
  if (attr === "country" && context.country) return context.country;
  return context.attributes?.[attr];
}
