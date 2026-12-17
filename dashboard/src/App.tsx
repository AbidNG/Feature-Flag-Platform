import React, { useCallback, useEffect, useState } from "react";
import {
  Activity,
  Copy,
  Flag,
  History,
  LayoutDashboard,
  LogOut,
  RefreshCw,
  ShieldCheck,
} from "lucide-react";
import { api } from "./api";
import { AuditTab } from "./components/AuditTab";
import { FlagsTab } from "./components/FlagsTab";
import { MonitoringTab } from "./components/MonitoringTab";
import { OverviewTab } from "./components/OverviewTab";
import type { AuditLog, Environment, FlagHealthEntry, FlagWithConfig, Project, RollbackEvent } from "./types";

type Tab = "overview" | "flags" | "monitoring" | "audit";

export function App() {
  const [token, setToken] = useState<string | null>(() => localStorage.getItem("ffp_token"));
  const [userEmail, setUserEmail] = useState<string>("admin@featureflags.dev");
  const [tab, setTab] = useState<Tab>("overview");
  const [projects, setProjects] = useState<Project[]>([]);
  const [projectKey, setProjectKey] = useState<string>("ecommerce-core");
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [envKey, setEnvKey] = useState<string>("production");
  const [flags, setFlags] = useState<FlagWithConfig[]>([]);
  const [health, setHealth] = useState<FlagHealthEntry[]>([]);
  const [rollbacks, setRollbacks] = useState<RollbackEvent[]>([]);
  const [auditLogs, setAuditLogs] = useState<AuditLog[]>([]);
  const [errorMsg, setErrorMsg] = useState<string | null>(null);
  const [copiedKey, setCopiedKey] = useState(false);

  const loadWorkspace = useCallback(async () => {
    if (!token) return;
    try {
      const me = await api.me();
      setUserEmail(me.email);

      const projRes = await api.listProjects();
      const list = projRes.projects || [];
      setProjects(list);
      const activeProj = list.find((p) => p.key === projectKey)?.key || list[0]?.key || "ecommerce-core";
      if (activeProj !== projectKey) setProjectKey(activeProj);

      const envRes = await api.listEnvironments(activeProj);
      const envList = envRes.environments || [];
      setEnvironments(envList);
      const activeEnv = envList.find((e) => e.key === envKey)?.key || envList[0]?.key || "production";
      if (activeEnv !== envKey) setEnvKey(activeEnv);

      const [flagsRes, healthRes, rbRes, auditRes] = await Promise.all([
        api.listFlags(activeProj, activeEnv),
        api.getHealth(activeProj, activeEnv),
        api.listRollbacks(activeProj, activeEnv),
        api.listAuditLogs({ projectKey: activeProj, envKey: activeEnv }),
      ]);
      setFlags(flagsRes.flags || []);
      setHealth(healthRes.flags || []);
      setRollbacks(rbRes.rollbacks || []);
      setAuditLogs(auditRes.auditLogs || []);
      setErrorMsg(null);
    } catch (err) {
      const msg = (err as Error).message;
      if (msg.toLowerCase().includes("unauthorized")) {
        localStorage.removeItem("ffp_token");
        setToken(null);
      } else {
        setErrorMsg(msg);
      }
    }
  }, [token, projectKey, envKey]);

  useEffect(() => {
    void loadWorkspace();
    if (!token) return;
    const interval = setInterval(() => {
      void loadWorkspace();
    }, 5000);
    return () => clearInterval(interval);
  }, [loadWorkspace, token]);

  const currentEnv = environments.find((e) => e.key === envKey);

  const handleCopySDKKey = () => {
    if (!currentEnv?.sdkKey) return;
    void navigator.clipboard.writeText(currentEnv.sdkKey);
    setCopiedKey(true);
    setTimeout(() => setCopiedKey(false), 1500);
  };

  if (!token) {
    return (
      <LoginScreen
        onSuccess={(tok, email) => {
          localStorage.setItem("ffp_token", tok);
          setUserEmail(email);
          setToken(tok);
        }}
      />
    );
  }

  return (
    <div className="min-h-screen bg-slate-950 text-slate-100">
      {/* Header */}
      <header className="border-b border-slate-800 bg-slate-900/80 backdrop-blur">
        <div className="mx-auto flex max-w-7xl flex-wrap items-center justify-between gap-4 px-6 py-3.5">
          <div className="flex items-center gap-3">
            <div className="flex h-9 w-9 items-center justify-center rounded-xl bg-indigo-600 font-bold text-white shadow-lg shadow-indigo-500/20">
              <ShieldCheck className="h-5 w-5" />
            </div>
            <div>
              <h1 className="text-sm font-bold tracking-tight text-slate-100">Feature Flag Platform</h1>
              <p className="text-[11px] text-slate-400">Progressive Delivery & Automated Rollback</p>
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-3">
            <select
              value={projectKey}
              onChange={(e) => setProjectKey(e.target.value)}
              className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-xs font-medium text-slate-200"
            >
              {projects.map((p) => (
                <option key={p.id} value={p.key}>
                  Project: {p.name}
                </option>
              ))}
            </select>

            <div className="flex rounded-lg border border-slate-800 bg-slate-950 p-0.5">
              {environments.map((e) => (
                <button
                  key={e.id}
                  onClick={() => setEnvKey(e.key)}
                  className={`rounded-md px-3 py-1 text-xs font-medium transition ${
                    e.key === envKey
                      ? e.key === "production"
                        ? "bg-rose-600 text-white"
                        : "bg-indigo-600 text-white"
                      : "text-slate-400 hover:text-slate-200"
                  }`}
                >
                  {e.key}
                </button>
              ))}
            </div>

            {currentEnv && (
              <button
                onClick={handleCopySDKKey}
                title="Copy Environment SDK Key"
                className="inline-flex items-center gap-1.5 rounded-lg border border-slate-700 bg-slate-950 px-2.5 py-1.5 font-mono text-[11px] text-slate-300 hover:border-indigo-500"
              >
                <Copy className="h-3 w-3 text-indigo-400" />
                {copiedKey ? "Copied!" : currentEnv.sdkKey}
              </button>
            )}

            <button
              onClick={() => void loadWorkspace()}
              className="rounded-lg border border-slate-700 bg-slate-800 p-1.5 text-slate-300 hover:bg-slate-700"
              title="Refresh"
            >
              <RefreshCw className="h-4 w-4" />
            </button>

            <div className="flex items-center gap-2 border-l border-slate-800 pl-3 text-xs text-slate-400">
              <span>{userEmail}</span>
              <button
                onClick={() => {
                  localStorage.removeItem("ffp_token");
                  setToken(null);
                }}
                className="rounded p-1 text-slate-400 hover:bg-slate-800 hover:text-slate-200"
                title="Sign out"
              >
                <LogOut className="h-4 w-4" />
              </button>
            </div>
          </div>
        </div>

        {/* Navigation Tabs */}
        <div className="mx-auto flex max-w-7xl gap-1 px-6">
          {(
            [
              { id: "overview", label: "Overview", icon: LayoutDashboard },
              { id: "flags", label: "Feature Flags", icon: Flag },
              { id: "monitoring", label: "Rollout Monitoring", icon: Activity },
              { id: "audit", label: "Audit Logs", icon: History },
            ] as const
          ).map((item) => {
            const Icon = item.icon;
            const active = tab === item.id;
            return (
              <button
                key={item.id}
                onClick={() => setTab(item.id)}
                className={`inline-flex items-center gap-2 border-b-2 px-4 py-2.5 text-xs font-semibold transition ${
                  active
                    ? "border-indigo-500 text-indigo-400"
                    : "border-transparent text-slate-400 hover:text-slate-200"
                }`}
              >
                <Icon className="h-4 w-4" />
                {item.label}
              </button>
            );
          })}
        </div>
      </header>

      {/* Main Content */}
      <main className="mx-auto max-w-7xl px-6 py-6">
        {errorMsg && (
          <div className="mb-4 flex items-center justify-between rounded-xl border border-rose-500/40 bg-rose-950/40 px-4 py-3 text-xs text-rose-200">
            <span>{errorMsg}</span>
            <button onClick={() => setErrorMsg(null)} className="font-semibold underline">
              Dismiss
            </button>
          </div>
        )}

        {tab === "overview" && (
          <OverviewTab
            flags={flags}
            health={health}
            rollbacks={rollbacks}
            auditLogs={auditLogs}
            onNavigateTab={(t) => setTab(t)}
          />
        )}
        {tab === "flags" && (
          <FlagsTab
            projectKey={projectKey}
            envKey={envKey}
            flags={flags}
            onRefresh={loadWorkspace}
            onError={(m) => setErrorMsg(m)}
          />
        )}
        {tab === "monitoring" && (
          <MonitoringTab
            projectKey={projectKey}
            envKey={envKey}
            sdkKey={currentEnv?.sdkKey || "sdk_prod_ecommerce_001"}
            health={health}
            rollbacks={rollbacks}
            onRefresh={loadWorkspace}
            onError={(m) => setErrorMsg(m)}
          />
        )}
        {tab === "audit" && <AuditTab logs={auditLogs} onRefresh={() => void loadWorkspace()} />}
      </main>
    </div>
  );
}

const LoginScreen: React.FC<{ onSuccess: (token: string, email: string) => void }> = ({ onSuccess }) => {
  const [email, setEmail] = useState("admin@featureflags.dev");
  const [password, setPassword] = useState("admin123");
  const [err, setErr] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setLoading(true);
    setErr(null);
    try {
      const res = await api.login(email, password);
      onSuccess(res.token, res.user.email);
    } catch (e2) {
      setErr((e2 as Error).message);
    } finally {
      setLoading(false);
    }
  };

  return (
    <div className="flex min-h-screen items-center justify-center bg-slate-950 p-4">
      <form onSubmit={submit} className="w-full max-w-sm rounded-2xl border border-slate-800 bg-slate-900 p-7 shadow-2xl">
        <div className="mb-6 flex items-center gap-3">
          <div className="flex h-10 w-10 items-center justify-center rounded-xl bg-indigo-600 text-white">
            <ShieldCheck className="h-6 w-6" />
          </div>
          <div>
            <h1 className="text-base font-bold text-slate-100">Feature Flag Platform</h1>
            <p className="text-xs text-slate-400">Sign in to manage progressive rollouts</p>
          </div>
        </div>
        {err && <div className="mb-4 rounded-lg bg-rose-950/60 p-3 text-xs text-rose-300">{err}</div>}
        <div className="space-y-4">
          <div>
            <label className="block text-xs font-medium text-slate-400">Email</label>
            <input
              type="email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
            />
          </div>
          <div>
            <label className="block text-xs font-medium text-slate-400">Password</label>
            <input
              type="password"
              value={password}
              onChange={(e) => setPassword(e.target.value)}
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
            />
          </div>
          <button
            type="submit"
            disabled={loading}
            className="w-full rounded-lg bg-indigo-600 py-2.5 text-sm font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
          >
            {loading ? "Signing in..." : "Sign In"}
          </button>
          <p className="text-center text-[11px] text-slate-500">
            Default demo admin: admin@featureflags.dev / admin123
          </p>
        </div>
      </form>
    </div>
  );
};

export default App;
