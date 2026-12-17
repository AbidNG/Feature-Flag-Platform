import React from "react";
import { Activity, AlertTriangle, CheckCircle2, Flag, History, PauseCircle, ShieldAlert } from "lucide-react";
import type { AuditLog, FlagHealthEntry, FlagWithConfig, RollbackEvent } from "../types";

interface Props {
  flags: FlagWithConfig[];
  health: FlagHealthEntry[];
  rollbacks: RollbackEvent[];
  auditLogs: AuditLog[];
  onNavigateTab: (tab: "flags" | "monitoring" | "audit") => void;
}

export const OverviewTab: React.FC<Props> = ({ flags, health, rollbacks, auditLogs, onNavigateTab }) => {
  const totalFlags = flags.length;
  const activeFlags = flags.filter((f) => f.config.enabled).length;
  const disabledFlags = totalFlags - activeFlags;
  const activeRollouts = flags.filter((f) => f.config.enabled && f.config.rolloutPercentage > 0 && f.config.rolloutPercentage < 100).length;
  const avgExposure =
    totalFlags === 0
      ? 0
      : Math.round(
          flags.reduce((acc, f) => acc + (f.config.enabled ? f.config.rolloutPercentage : 0), 0) / totalFlags
        );
  const totalEvals = health.reduce((acc, h) => acc + h.live.evaluations, 0);
  const totalErrors = health.reduce((acc, h) => acc + h.live.errors, 0);
  const overallErrRate = totalEvals > 0 ? ((totalErrors / totalEvals) * 100).toFixed(2) : "0.00";

  return (
    <div className="space-y-6">
      {/* KPI Cards */}
      <div className="grid grid-cols-1 gap-4 sm:grid-cols-2 lg:grid-cols-5">
        <StatCard
          label="Total Flags"
          value={String(totalFlags)}
          sub={`${activeFlags} active / ${disabledFlags} disabled`}
          icon={<Flag className="h-5 w-5 text-indigo-400" />}
        />
        <StatCard
          label="Active Flags"
          value={String(activeFlags)}
          sub="Serving live evaluations"
          icon={<CheckCircle2 className="h-5 w-5 text-emerald-400" />}
        />
        <StatCard
          label="Disabled Flags"
          value={String(disabledFlags)}
          sub="Serving off variation"
          icon={<PauseCircle className="h-5 w-5 text-slate-400" />}
        />
        <StatCard
          label="Avg User Exposure"
          value={`${avgExposure}%`}
          sub={`${activeRollouts} progressive rollouts`}
          icon={<Activity className="h-5 w-5 text-sky-400" />}
        />
        <StatCard
          label="Auto Rollbacks"
          value={String(rollbacks.filter((r) => r.triggerType === "auto").length)}
          sub={`${overallErrRate}% live error rate`}
          icon={<ShieldAlert className="h-5 w-5 text-amber-400" />}
          highlight={rollbacks.some((r) => !r.acknowledged)}
        />
      </div>

      {/* Active Rollouts & Automated Rollback Events */}
      <div className="grid grid-cols-1 gap-6 lg:grid-cols-2">
        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
          <div className="mb-4 flex items-center justify-between">
            <h3 className="text-sm font-semibold text-slate-100">Active Rollouts & Experiments</h3>
            <button
              onClick={() => onNavigateTab("flags")}
              className="text-xs font-medium text-indigo-400 hover:text-indigo-300"
            >
              Manage flags →
            </button>
          </div>
          <div className="space-y-3">
            {flags.length === 0 && <p className="text-sm text-slate-500">No flags in this environment yet.</p>}
            {flags.map((item) => {
              const pct = item.config.enabled ? item.config.rolloutPercentage : 0;
              return (
                <div key={item.flag.id} className="rounded-lg border border-slate-800/80 bg-slate-950/60 p-3">
                  <div className="flex items-center justify-between">
                    <div>
                      <span className="font-mono text-sm font-medium text-slate-100">{item.flag.key}</span>
                      <span className="ml-2 rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-300">
                        {item.flag.type}
                      </span>
                    </div>
                    <span
                      className={`rounded-full px-2 py-0.5 text-xs font-medium ${
                        item.config.enabled
                          ? "bg-emerald-500/15 text-emerald-300"
                          : "bg-slate-800 text-slate-400"
                      }`}
                    >
                      {item.config.enabled ? `${pct}% rollout` : "Disabled"}
                    </span>
                  </div>
                  <div className="mt-2 h-1.5 w-full overflow-hidden rounded-full bg-slate-800">
                    <div
                      className="h-full rounded-full bg-indigo-500 transition-all"
                      style={{ width: `${pct}%` }}
                    />
                  </div>
                </div>
              );
            })}
          </div>
        </div>

        <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
          <div className="mb-4 flex items-center justify-between">
            <h3 className="text-sm font-semibold text-slate-100">Automated Rollback Events</h3>
            <button
              onClick={() => onNavigateTab("monitoring")}
              className="text-xs font-medium text-indigo-400 hover:text-indigo-300"
            >
              Rollout monitor →
            </button>
          </div>
          {rollbacks.length === 0 ? (
            <div className="rounded-lg border border-dashed border-slate-800 p-6 text-center text-sm text-slate-400">
              No rollbacks recorded yet. Error rates are within configured thresholds.
            </div>
          ) : (
            <div className="space-y-3">
              {rollbacks.slice(0, 5).map((ev) => (
                <div key={ev.id} className="rounded-lg border border-rose-900/50 bg-rose-950/20 p-3">
                  <div className="flex items-center justify-between">
                    <div className="flex items-center gap-2">
                      <AlertTriangle className="h-4 w-4 text-rose-400" />
                      <span className="font-mono text-sm font-medium text-rose-200">{ev.flagKey}</span>
                      <span className="rounded bg-rose-500/20 px-1.5 py-0.5 text-[11px] uppercase text-rose-300">
                        {ev.triggerType}
                      </span>
                    </div>
                    <span className="text-xs text-slate-400">{new Date(ev.createdAt).toLocaleTimeString()}</span>
                  </div>
                  <p className="mt-1 text-xs text-slate-300">{ev.reason}</p>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>

      {/* Recent Audit Changes */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
        <div className="mb-4 flex items-center justify-between">
          <div className="flex items-center gap-2">
            <History className="h-4 w-4 text-slate-400" />
            <h3 className="text-sm font-semibold text-slate-100">Recent Configuration Changes</h3>
          </div>
          <button
            onClick={() => onNavigateTab("audit")}
            className="text-xs font-medium text-indigo-400 hover:text-indigo-300"
          >
            Full audit log →
          </button>
        </div>
        <div className="divide-y divide-slate-800/70">
          {auditLogs.slice(0, 6).map((log) => (
            <div key={log.id} className="flex items-center justify-between py-2.5 text-sm">
              <div className="flex items-center gap-3">
                <span
                  className={`rounded px-2 py-0.5 text-[11px] font-medium ${
                    log.actorType === "system"
                      ? "bg-rose-500/15 text-rose-300"
                      : "bg-indigo-500/15 text-indigo-300"
                  }`}
                >
                  {log.action}
                </span>
                <span className="font-mono text-slate-200">{log.flagKey || "project"}</span>
                {log.environmentKey && (
                  <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-400">
                    {log.environmentKey}
                  </span>
                )}
                <span className="text-xs text-slate-400">{log.reason}</span>
              </div>
              <div className="text-right text-xs text-slate-500">
                <span className="text-slate-300">{log.actor}</span> · {new Date(log.createdAt).toLocaleTimeString()}
              </div>
            </div>
          ))}
        </div>
      </div>
    </div>
  );
};

const StatCard: React.FC<{
  label: string;
  value: string;
  sub: string;
  icon: React.ReactNode;
  highlight?: boolean;
}> = ({ label, value, sub, icon, highlight }) => (
  <div
    className={`rounded-xl border p-4 ${
      highlight ? "border-amber-500/50 bg-amber-950/20" : "border-slate-800 bg-slate-900/70"
    }`}
  >
    <div className="flex items-center justify-between">
      <span className="text-xs font-medium text-slate-400">{label}</span>
      {icon}
    </div>
    <div className="mt-2 text-2xl font-bold text-slate-100">{value}</div>
    <div className="mt-1 text-xs text-slate-400">{sub}</div>
  </div>
);
