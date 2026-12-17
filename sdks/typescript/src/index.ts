export { FeatureFlagClient } from "./client.js";
export type { ClientOptions, ConfigUpdateEvent } from "./client.js";
export { computeBucket, sha256FirstUint32 } from "./hash.js";
export { evaluateSnapshot } from "./evaluator.js";
export type {
  Condition,
  EnvironmentSnapshot,
  EvalContext,
  EvaluationDetail,
  EvaluationReason,
  Flag,
  FlagBundle,
  FlagConfig,
  FlagType,
  Operator,
  Prerequisite,
  TargetingRule,
  Variation,
} from "./evaluator.js";
