import type {
  AuditLog,
  Environment,
  EvalResult,
  FlagHealthEntry,
  FlagType,
  FlagVersion,
  FlagWithConfig,
  Prerequisite,
  Project,
  RollbackEvent,
  RollbackPolicy,
  TargetingRule,
  Variation,
} from "./types";

const API_BASE = import.meta.env.VITE_API_URL || "";

function getToken(): string | null {
  return localStorage.getItem("ffp_token");
}

async function request<T>(path: string, init: RequestInit = {}): Promise<T> {
  const token = getToken();
  const headers: Record<string, string> = {
    "Content-Type": "application/json",
    ...(init.headers as Record<string, string> | undefined),
  };
  if (token && !headers["X-SDK-Key"]) {
    headers["Authorization"] = `Bearer ${token}`;
  }
  const resp = await fetch(`${API_BASE}${path}`, { ...init, headers });
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`;
    try {
      const body = await resp.json();
      if (body.error) msg = body.error;
    } catch {
      // ignore
    }
    if (resp.status === 401) {
      localStorage.removeItem("ffp_token");
    }
    throw new Error(msg);
  }
  return (await resp.json()) as T;
}

export const api = {
  login: (email: string, password: string) =>
    request<{ token: string; user: { email: string; name: string; role: string } }>("/api/v1/auth/login", {
      method: "POST",
      body: JSON.stringify({ email, password }),
    }),

  me: () => request<{ email: string; name: string; role: string }>("/api/v1/auth/me"),

  listProjects: () => request<{ projects: Project[] }>("/api/v1/projects"),

  createProject: (key: string, name: string, description: string) =>
    request<Project>("/api/v1/projects", {
      method: "POST",
      body: JSON.stringify({ key, name, description }),
    }),

  listEnvironments: (projectKey: string) =>
    request<{ project: Project; environments: Environment[] }>(`/api/v1/projects/${projectKey}/environments`),

  listFlags: (projectKey: string, envKey: string) =>
    request<{ flags: FlagWithConfig[]; environment: Environment }>(`/api/v1/projects/${projectKey}/environments/${envKey}/flags`),

  createFlag: (
    projectKey: string,
    payload: {
      key: string;
      name: string;
      description: string;
      type: FlagType;
      owner: string;
      tags: string[];
      variations: Variation[];
      defaultVariationKey: string;
    }
  ) =>
    request(`/api/v1/projects/${projectKey}/flags`, {
      method: "POST",
      body: JSON.stringify(payload),
    }),

  updateFlagConfig: (
    projectKey: string,
    envKey: string,
    flagKey: string,
    payload: {
      enabled?: boolean;
      rolloutPercentage?: number;
      rolloutVariationKey?: string;
      fallthroughVariationKey?: string;
      offVariationKey?: string;
      allowlist?: string[];
      blocklist?: string[];
      prerequisites?: Prerequisite[];
      targetingRules?: TargetingRule[];
      expectedVersion?: number;
      reason?: string;
    }
  ) =>
    request<{ flag: FlagWithConfig["flag"]; config: FlagWithConfig["config"] }>(
      `/api/v1/projects/${projectKey}/environments/${envKey}/flags/${flagKey}/config`,
      { method: "PATCH", body: JSON.stringify(payload) }
    ),

  deleteFlag: (projectKey: string, flagKey: string) =>
    request(`/api/v1/projects/${projectKey}/flags/${flagKey}`, { method: "DELETE" }),

  listVersions: (projectKey: string, envKey: string, flagKey: string) =>
    request<{ versions: FlagVersion[] }>(
      `/api/v1/projects/${projectKey}/environments/${envKey}/flags/${flagKey}/versions`
    ),

  restoreVersion: (projectKey: string, envKey: string, flagKey: string, version: number, reason: string) =>
    request(`/api/v1/projects/${projectKey}/environments/${envKey}/flags/${flagKey}/restore`, {
      method: "POST",
      body: JSON.stringify({ version, reason }),
    }),

  upsertRollbackPolicy: (projectKey: string, envKey: string, flagKey: string, policy: Partial<RollbackPolicy>) =>
    request<RollbackPolicy>(
      `/api/v1/projects/${projectKey}/environments/${envKey}/flags/${flagKey}/rollback-policy`,
      { method: "PUT", body: JSON.stringify(policy) }
    ),

  manualRollback: (projectKey: string, envKey: string, flagKey: string, reason: string) =>
    request<RollbackEvent>(`/api/v1/projects/${projectKey}/environments/${envKey}/flags/${flagKey}/rollback`, {
      method: "POST",
      body: JSON.stringify({ reason }),
    }),

  getHealth: (projectKey: string, envKey: string) =>
    request<{ environment: Environment; flags: FlagHealthEntry[] }>(
      `/api/v1/projects/${projectKey}/environments/${envKey}/health`
    ),

  listRollbacks: (projectKey: string, envKey?: string) =>
    request<{ rollbacks: RollbackEvent[] }>(
      `/api/v1/projects/${projectKey}/rollbacks${envKey ? `?envKey=${envKey}` : ""}`
    ),

  acknowledgeRollback: (eventId: string) =>
    request(`/api/v1/rollbacks/${eventId}/acknowledge`, { method: "POST" }),

  listAuditLogs: (params: { projectKey?: string; envKey?: string; flagKey?: string; action?: string }) => {
    const q = new URLSearchParams();
    if (params.projectKey) q.set("projectKey", params.projectKey);
    if (params.envKey) q.set("envKey", params.envKey);
    if (params.flagKey) q.set("flagKey", params.flagKey);
    if (params.action) q.set("action", params.action);
    return request<{ auditLogs: AuditLog[] }>(`/api/v1/audit-logs?${q.toString()}`);
  },

  evaluatePreview: (
    projectKey: string,
    envKey: string,
    flagKey: string,
    context: { userId: string; organization?: string; country?: string; attributes?: Record<string, unknown> }
  ) =>
    request<EvalResult>(`/api/v1/projects/${projectKey}/environments/${envKey}/evaluate-preview`, {
      method: "POST",
      body: JSON.stringify({ flagKey, context }),
    }),

  sendTelemetry: (sdkKey: string, metrics: { flagKey: string; count: number; errors: number; latencyMs: number; maxLatencyMs?: number }[]) =>
    request<{ accepted: number }>("/api/v1/sdk/telemetry", {
      method: "POST",
      headers: { "X-SDK-Key": sdkKey },
      body: JSON.stringify({ metrics }),
    }),
};
