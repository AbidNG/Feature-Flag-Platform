import React, { useState } from "react";
import { Activity, AlertOctagon, CheckCircle2, Flame, Settings2, ShieldAlert, Zap } from "lucide-react";
import { api } from "../api";
import type { FlagHealthEntry, RollbackEvent, RollbackPolicy } from "../types";

interface Props {
  projectKey: string;
  envKey: string;
  sdkKey: string;
  health: FlagHealthEntry[];
  rollbacks: RollbackEvent[];
  onRefresh: () => Promise<void>;
  onError: (msg: string) => void;
}

export const MonitoringTab: React.FC<Props> = ({
  projectKey,
  envKey,
  sdkKey,
  health,
  rollbacks,
  onRefresh,
  onError,
}) => {
  const [editingPolicyFlag, setEditingPolicyFlag] = useState<FlagHealthEntry | null>(null);
  const [simulatingFlag, setSimulatingFlag] = useState<string | null>(null);

  const simulateTraffic = async (flagKey: string, errors: number, total: number, latencyMs: number) => {
    setSimulatingFlag(flagKey);
    try {
      await api.sendTelemetry(sdkKey, [
        { flagKey, count: total, errors, latencyMs, maxLatencyMs: latencyMs * 1.4 },
      ]);
      // Poll briefly to catch background rollback engine evaluation
      await onRefresh();
      setTimeout(() => {
        void onRefresh();
      }, 2300);
    } catch (err) {
      onError((err as Error).message);
    } finally {
      setSimulatingFlag(null);
    }
  };

  const handleManualRollback = async (flagKey: string) => {
    try {
      await api.manualRollback(projectKey, envKey, flagKey, "Manual rollback from Rollout Monitor");
      await onRefresh();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  const handleAcknowledge = async (eventId: string) => {
    try {
      await api.acknowledgeRollback(eventId);
      await onRefresh();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  return (
    <div className="space-y-6">
      <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-4 text-xs text-slate-300">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div className="flex items-center gap-2">
            <Activity className="h-4 w-4 text-emerald-400" />
            <span>
              Rollout Health Monitor watches sliding-window SDK error rates and p95 latency every 2s. Breaching
              threshold after min sample size triggers automatic mitigation and instant SSE broadcast.
            </span>
          </div>
          <button
            onClick={() => void onRefresh()}
            className="rounded-lg border border-slate-700 bg-slate-800 px-3 py-1 font-medium text-slate-200 hover:bg-slate-700"
          >
            Refresh Metrics
          </button>
        </div>
      </div>

      {/* Live Health Cards */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        {health.map((entry) => {
          const thresholdPct = ((entry.policy?.errorRateThreshold ?? 0.05) * 100).toFixed(1);
          const errPct = (entry.live.errorRate * 100).toFixed(2);
          const isHot = entry.live.evaluations >= (entry.policy?.minSamples ?? 20) && entry.live.errorRate > (entry.policy?.errorRateThreshold ?? 0.05);

          return (
            <div
              key={entry.flagKey}
              className={`rounded-xl border p-5 ${
                entry.policy?.lockedUntilAck
                  ? "border-rose-500/60 bg-rose-950/20"
                  : isHot
                  ? "border-amber-500/60 bg-amber-950/20"
                  : "border-slate-800 bg-slate-900/70"
              }`}
            >
              <div className="flex items-start justify-between gap-2">
                <div>
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-base font-bold text-slate-100">{entry.flagKey}</span>
                    <span
                      className={`rounded-full px-2 py-0.5 text-[11px] font-semibold ${
                        entry.enabled ? "bg-emerald-500/15 text-emerald-300" : "bg-slate-800 text-slate-400"
                      }`}
                    >
                      {entry.enabled ? `${entry.rolloutPercentage}% active` : "Disabled"}
                    </span>
                    {entry.policy?.lockedUntilAck && (
                      <span className="rounded bg-rose-500/20 px-2 py-0.5 text-[11px] font-semibold text-rose-300">
                        Locked (Ack Required)
                      </span>
                    )}
                  </div>
                  <p className="mt-1 text-xs text-slate-400">
                    Policy: max {thresholdPct}% error · min {entry.policy?.minSamples ?? 20} samples · window{" "}
                    {entry.policy?.windowSeconds ?? 60}s · action{" "}
                    <span className="font-mono text-slate-300">{entry.policy?.action ?? "disable"}</span>
                  </p>
                </div>
                <button
                  onClick={() => setEditingPolicyFlag(entry)}
                  className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1 text-xs text-slate-200 hover:bg-slate-700"
                >
                  <Settings2 className="h-3.5 w-3.5" /> Policy
                </button>
              </div>

              <div className="mt-4 grid grid-cols-4 gap-3 rounded-lg bg-slate-950/70 p-3 text-center">
                <div>
                  <div className="text-[11px] text-slate-400">Evaluations</div>
                  <div className="mt-0.5 font-mono text-sm font-bold text-slate-100">{entry.live.evaluations}</div>
                </div>
                <div>
                  <div className="text-[11px] text-slate-400">Errors</div>
                  <div className="mt-0.5 font-mono text-sm font-bold text-rose-300">{entry.live.errors}</div>
                </div>
                <div>
                  <div className="text-[11px] text-slate-400">Error Rate</div>
                  <div
                    className={`mt-0.5 font-mono text-sm font-bold ${
                      Number(errPct) > Number(thresholdPct) ? "text-rose-400" : "text-emerald-400"
                    }`}
                  >
                    {errPct}%
                  </div>
                </div>
                <div>
                  <div className="text-[11px] text-slate-400">p95 Latency</div>
                  <div className="mt-0.5 font-mono text-sm font-bold text-sky-300">
                    {entry.live.p95LatencyMs.toFixed(1)}ms
                  </div>
                </div>
              </div>

              <div className="mt-4 flex flex-wrap items-center justify-between gap-2">
                <div className="flex flex-wrap items-center gap-2">
                  <button
                    disabled={simulatingFlag === entry.flagKey}
                    onClick={() => void simulateTraffic(entry.flagKey, 0, 50, 18)}
                    className="inline-flex items-center gap-1 rounded-lg border border-emerald-700/50 bg-emerald-950/40 px-2.5 py-1.5 text-xs font-medium text-emerald-300 hover:bg-emerald-900/40"
                  >
                    <Zap className="h-3.5 w-3.5" /> Simulate Healthy (50 req)
                  </button>
                  <button
                    disabled={simulatingFlag === entry.flagKey}
                    onClick={() => void simulateTraffic(entry.flagKey, 15, 50, 140)}
                    className="inline-flex items-center gap-1 rounded-lg border border-rose-700/60 bg-rose-950/50 px-2.5 py-1.5 text-xs font-medium text-rose-300 hover:bg-rose-900/50"
                  >
                    <Flame className="h-3.5 w-3.5" /> Simulate 30% Error Spike
                  </button>
                </div>
                <button
                  disabled={!entry.enabled}
                  onClick={() => void handleManualRollback(entry.flagKey)}
                  className="inline-flex items-center gap-1 rounded-lg border border-amber-700/60 bg-amber-950/40 px-2.5 py-1.5 text-xs font-medium text-amber-300 hover:bg-amber-900/50 disabled:opacity-40"
                >
                  <AlertOctagon className="h-3.5 w-3.5" /> Manual Rollback
                </button>
              </div>
            </div>
          );
        })}
      </div>

      {/* Rollback History Table */}
      <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
        <div className="mb-4 flex items-center gap-2">
          <ShieldAlert className="h-4 w-4 text-rose-400" />
          <h3 className="text-sm font-semibold text-slate-100">Rollback Event History</h3>
        </div>
        {rollbacks.length === 0 ? (
          <p className="text-sm text-slate-500">No automated or manual rollbacks recorded yet.</p>
        ) : (
          <div className="space-y-3">
            {rollbacks.map((ev) => (
              <div
                key={ev.id}
                className="flex flex-wrap items-center justify-between gap-4 rounded-lg border border-slate-800 bg-slate-950/70 p-4"
              >
                <div className="space-y-1">
                  <div className="flex items-center gap-2">
                    <span className="font-mono text-sm font-bold text-slate-100">{ev.flagKey}</span>
                    <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-300">
                      {ev.environmentKey}
                    </span>
                    <span
                      className={`rounded px-2 py-0.5 text-[11px] font-semibold uppercase ${
                        ev.triggerType === "auto"
                          ? "bg-rose-500/20 text-rose-300"
                          : "bg-amber-500/20 text-amber-300"
                      }`}
                    >
                      {ev.triggerType} · {ev.actionTaken}
                    </span>
                  </div>
                  <p className="text-xs text-slate-300">{ev.reason}</p>
                  <p className="text-[11px] text-slate-500">
                    Triggered by {ev.triggeredBy} · Sample size: {ev.sampleSize} · Error rate:{" "}
                    {(ev.errorRate * 100).toFixed(2)}% · {new Date(ev.createdAt).toLocaleString()}
                  </p>
                </div>
                <div>
                  {ev.acknowledged ? (
                    <span className="inline-flex items-center gap-1 rounded-full bg-emerald-500/15 px-3 py-1 text-xs text-emerald-300">
                      <CheckCircle2 className="h-3.5 w-3.5" /> Acknowledged
                    </span>
                  ) : (
                    <button
                      onClick={() => void handleAcknowledge(ev.id)}
                      className="rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500"
                    >
                      Acknowledge & Unlock
                    </button>
                  )}
                </div>
              </div>
            ))}
          </div>
        )}
      </div>

      {editingPolicyFlag && (
        <PolicyModal
          projectKey={projectKey}
          envKey={envKey}
          entry={editingPolicyFlag}
          onClose={() => setEditingPolicyFlag(null)}
          onSaved={async () => {
            setEditingPolicyFlag(null);
            await onRefresh();
          }}
          onError={onError}
        />
      )}
    </div>
  );
};

const PolicyModal: React.FC<{
  projectKey: string;
  envKey: string;
  entry: FlagHealthEntry;
  onClose: () => void;
  onSaved: () => Promise<void>;
  onError: (msg: string) => void;
}> = ({ projectKey, envKey, entry, onClose, onSaved, onError }) => {
  const p = entry.policy;
  const [enabled, setEnabled] = useState(p?.enabled ?? true);
  const [errThreshPct, setErrThreshPct] = useState(((p?.errorRateThreshold ?? 0.05) * 100).toString());
  const [latThresh, setLatThresh] = useState((p?.latencyP95ThresholdMs ?? 0).toString());
  const [winSec, setWinSec] = useState((p?.windowSeconds ?? 60).toString());
  const [minSamples, setMinSamples] = useState((p?.minSamples ?? 20).toString());
  const [cooldown, setCooldown] = useState((p?.cooldownSeconds ?? 300).toString());
  const [action, setAction] = useState<RollbackPolicy["action"]>(p?.action ?? "disable");
  const [reducePct, setReducePct] = useState((p?.reduceToPercentage ?? 0).toString());

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      await api.upsertRollbackPolicy(projectKey, envKey, entry.flagKey, {
        enabled,
        errorRateThreshold: Math.max(0.001, Number(errThreshPct) / 100),
        latencyP95ThresholdMs: Number(latThresh) || 0,
        windowSeconds: Math.max(5, Number(winSec) || 60),
        minSamples: Math.max(1, Number(minSamples) || 20),
        cooldownSeconds: Math.max(0, Number(cooldown) || 0),
        action,
        reduceToPercentage: Number(reducePct) || 0,
        maxConsecutiveRollbacks: 3,
      });
      await onSaved();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
      <form onSubmit={handleSubmit} className="w-full max-w-md rounded-2xl border border-slate-800 bg-slate-900 p-6">
        <h3 className="text-base font-bold text-slate-100">
          Rollback Policy: <span className="font-mono text-indigo-400">{entry.flagKey}</span>
        </h3>
        <div className="mt-4 space-y-3 text-xs">
          <label className="flex items-center gap-2 text-slate-200">
            <input type="checkbox" checked={enabled} onChange={(e) => setEnabled(e.target.checked)} />
            Enable Automated Rollback Guardrail
          </label>
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-slate-400">Error Rate Threshold (%)</label>
              <input
                type="number"
                step="0.5"
                value={errThreshPct}
                onChange={(e) => setErrThreshPct(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
            <div>
              <label className="block text-slate-400">p95 Latency Threshold (ms, 0=off)</label>
              <input
                type="number"
                value={latThresh}
                onChange={(e) => setLatThresh(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
            <div>
              <label className="block text-slate-400">Evaluation Window (sec)</label>
              <input
                type="number"
                value={winSec}
                onChange={(e) => setWinSec(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
            <div>
              <label className="block text-slate-400">Min Sample Size</label>
              <input
                type="number"
                value={minSamples}
                onChange={(e) => setMinSamples(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
            <div>
              <label className="block text-slate-400">Cooldown (sec)</label>
              <input
                type="number"
                value={cooldown}
                onChange={(e) => setCooldown(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
            <div>
              <label className="block text-slate-400">Mitigation Action</label>
              <select
                value={action}
                onChange={(e) => setAction(e.target.value as RollbackPolicy["action"])}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              >
                <option value="disable">Disable Flag</option>
                <option value="revert_previous">Revert to Previous Version</option>
                <option value="reduce_percentage">Reduce Rollout %</option>
              </select>
            </div>
          </div>
          {action === "reduce_percentage" && (
            <div>
              <label className="block text-slate-400">Reduce Rollout To (%)</label>
              <input
                type="number"
                value={reducePct}
                onChange={(e) => setReducePct(e.target.value)}
                className="mt-1 w-full rounded border border-slate-700 bg-slate-950 px-2.5 py-1.5 text-slate-100"
              />
            </div>
          )}
        </div>
        <div className="mt-5 flex justify-end gap-2">
          <button type="button" onClick={onClose} className="rounded-lg border border-slate-700 px-3 py-1.5 text-xs text-slate-300">
            Cancel
          </button>
          <button type="submit" className="rounded-lg bg-indigo-600 px-4 py-1.5 text-xs font-semibold text-white">
            Save Policy
          </button>
        </div>
      </form>
    </div>
  );
};
