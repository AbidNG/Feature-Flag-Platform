import React, { useEffect, useState } from "react";
import {
  Check,
  History,
  Play,
  Plus,
  RotateCcw,
  Save,
  Sliders,
  Trash2,
  X,
} from "lucide-react";
import { api } from "../api";
import type {
  EvalResult,
  FlagType,
  FlagVersion,
  FlagWithConfig,
  Operator,
  Prerequisite,
  TargetingRule,
  Variation,
} from "../types";

interface Props {
  projectKey: string;
  envKey: string;
  flags: FlagWithConfig[];
  onRefresh: () => Promise<void>;
  onError: (msg: string) => void;
}

export const FlagsTab: React.FC<Props> = ({ projectKey, envKey, flags, onRefresh, onError }) => {
  const [selectedKey, setSelectedKey] = useState<string | null>(flags[0]?.flag.key ?? null);
  const [showCreate, setShowCreate] = useState(false);

  useEffect(() => {
    if (flags.length > 0 && (!selectedKey || !flags.some((f) => f.flag.key === selectedKey))) {
      setSelectedKey(flags[0].flag.key);
    }
  }, [flags, selectedKey]);

  const selected = flags.find((f) => f.flag.key === selectedKey) ?? null;

  const handleQuickToggle = async (item: FlagWithConfig) => {
    try {
      await api.updateFlagConfig(projectKey, envKey, item.flag.key, {
        enabled: !item.config.enabled,
        reason: `${!item.config.enabled ? "Enabled" : "Disabled"} via quick toggle`,
      });
      await onRefresh();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  return (
    <div className="grid grid-cols-1 gap-6 lg:grid-cols-12">
      {/* Left column: flag list */}
      <div className="space-y-4 lg:col-span-5">
        <div className="flex items-center justify-between">
          <h2 className="text-sm font-semibold text-slate-200">Feature Flags ({flags.length})</h2>
          <button
            onClick={() => setShowCreate(true)}
            className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-3 py-1.5 text-xs font-semibold text-white hover:bg-indigo-500"
          >
            <Plus className="h-3.5 w-3.5" /> New Flag
          </button>
        </div>

        <div className="space-y-2.5">
          {flags.map((item) => {
            const isSelected = item.flag.key === selectedKey;
            return (
              <div
                key={item.flag.id}
                onClick={() => setSelectedKey(item.flag.key)}
                className={`cursor-pointer rounded-xl border p-4 transition ${
                  isSelected
                    ? "border-indigo-500 bg-indigo-950/25"
                    : "border-slate-800 bg-slate-900/70 hover:border-slate-700"
                }`}
              >
                <div className="flex items-start justify-between gap-2">
                  <div>
                    <div className="flex items-center gap-2">
                      <span className="font-mono text-sm font-semibold text-slate-100">{item.flag.key}</span>
                      <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[10px] uppercase text-slate-300">
                        {item.flag.type}
                      </span>
                    </div>
                    <p className="mt-1 text-xs text-slate-400">{item.flag.description || item.flag.name}</p>
                  </div>
                  <button
                    onClick={(e) => {
                      e.stopPropagation();
                      void handleQuickToggle(item);
                    }}
                    className={`relative inline-flex h-6 w-11 shrink-0 items-center rounded-full transition ${
                      item.config.enabled ? "bg-emerald-500" : "bg-slate-700"
                    }`}
                    title={item.config.enabled ? "Disable flag" : "Enable flag"}
                  >
                    <span
                      className={`inline-block h-4 w-4 transform rounded-full bg-white transition ${
                        item.config.enabled ? "translate-x-6" : "translate-x-1"
                      }`}
                    />
                  </button>
                </div>
                <div className="mt-3 flex items-center justify-between text-xs text-slate-400">
                  <span>Rollout: {item.config.enabled ? `${item.config.rolloutPercentage}%` : "Off"}</span>
                  <span>
                    {item.config.targetingRules?.length || 0} rules · v{item.config.version}
                  </span>
                </div>
              </div>
            );
          })}
        </div>
      </div>

      {/* Right column: selected flag editor */}
      <div className="lg:col-span-7">
        {selected ? (
          <FlagEditor
            projectKey={projectKey}
            envKey={envKey}
            item={selected}
            allFlags={flags}
            onRefresh={onRefresh}
            onError={onError}
          />
        ) : (
          <div className="rounded-xl border border-dashed border-slate-800 p-12 text-center text-sm text-slate-500">
            Select a flag or create a new one to configure targeting, rollouts, and prerequisites.
          </div>
        )}
      </div>

      {showCreate && (
        <CreateFlagModal
          projectKey={projectKey}
          onClose={() => setShowCreate(false)}
          onCreated={async () => {
            setShowCreate(false);
            await onRefresh();
          }}
          onError={onError}
        />
      )}
    </div>
  );
};

const FlagEditor: React.FC<{
  projectKey: string;
  envKey: string;
  item: FlagWithConfig;
  allFlags: FlagWithConfig[];
  onRefresh: () => Promise<void>;
  onError: (msg: string) => void;
}> = ({ projectKey, envKey, item, allFlags, onRefresh, onError }) => {
  const [subTab, setSubTab] = useState<"config" | "playground" | "versions">("config");
  const [enabled, setEnabled] = useState(item.config.enabled);
  const [rolloutPct, setRolloutPct] = useState(item.config.rolloutPercentage);
  const [rolloutVar, setRolloutVar] = useState(item.config.rolloutVariationKey);
  const [fallthroughVar, setFallthroughVar] = useState(item.config.fallthroughVariationKey);
  const [allowlistText, setAllowlistText] = useState((item.config.allowlist || []).join(", "));
  const [blocklistText, setBlocklistText] = useState((item.config.blocklist || []).join(", "));
  const [rules, setRules] = useState<TargetingRule[]>(item.config.targetingRules || []);
  const [prereqs, setPrereqs] = useState<Prerequisite[]>(item.config.prerequisites || []);
  const [reason, setReason] = useState("");
  const [saving, setSaving] = useState(false);
  const [savedBanner, setSavedBanner] = useState(false);

  // Playground state
  const [pgUserId, setPgUserId] = useState("user-123");
  const [pgOrg, setPgOrg] = useState("acme-corp");
  const [pgCountry, setPgCountry] = useState("US");
  const [pgAttrs, setPgAttrs] = useState('{"tier":"enterprise"}');
  const [pgResult, setPgResult] = useState<EvalResult | null>(null);

  // Versions state
  const [versions, setVersions] = useState<FlagVersion[]>([]);

  useEffect(() => {
    setEnabled(item.config.enabled);
    setRolloutPct(item.config.rolloutPercentage);
    setRolloutVar(item.config.rolloutVariationKey);
    setFallthroughVar(item.config.fallthroughVariationKey);
    setAllowlistText((item.config.allowlist || []).join(", "));
    setBlocklistText((item.config.blocklist || []).join(", "));
    setRules(item.config.targetingRules || []);
    setPrereqs(item.config.prerequisites || []);
    setPgResult(null);
  }, [item]);

  useEffect(() => {
    if (subTab === "versions") {
      void api
        .listVersions(projectKey, envKey, item.flag.key)
        .then((res) => setVersions(res.versions || []))
        .catch((err) => onError((err as Error).message));
    }
  }, [subTab, projectKey, envKey, item.flag.key, item.config.version, onError]);

  const handleSave = async () => {
    setSaving(true);
    try {
      const splitList = (s: string) =>
        s
          .split(",")
          .map((x) => x.trim())
          .filter(Boolean);
      await api.updateFlagConfig(projectKey, envKey, item.flag.key, {
        enabled,
        rolloutPercentage: rolloutPct,
        rolloutVariationKey: rolloutVar,
        fallthroughVariationKey: fallthroughVar,
        allowlist: splitList(allowlistText),
        blocklist: splitList(blocklistText),
        targetingRules: rules,
        prerequisites: prereqs,
        expectedVersion: item.config.version,
        reason: reason || "Updated configuration from dashboard",
      });
      setReason("");
      setSavedBanner(true);
      setTimeout(() => setSavedBanner(false), 2000);
      await onRefresh();
    } catch (err) {
      onError((err as Error).message);
    } finally {
      setSaving(false);
    }
  };

  const handleEvaluatePreview = async () => {
    try {
      let attrs: Record<string, unknown> = {};
      if (pgAttrs.trim()) {
        attrs = JSON.parse(pgAttrs);
      }
      const res = await api.evaluatePreview(projectKey, envKey, item.flag.key, {
        userId: pgUserId,
        organization: pgOrg || undefined,
        country: pgCountry || undefined,
        attributes: attrs,
      });
      setPgResult(res);
    } catch (err) {
      onError((err as Error).message);
    }
  };

  const handleRestore = async (version: number) => {
    try {
      await api.restoreVersion(projectKey, envKey, item.flag.key, version, `Restored to v${version} from dashboard`);
      await onRefresh();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  const addRule = () => {
    const firstVar = item.flag.variations[0]?.key || "on";
    setRules([
      ...rules,
      {
        id: `rule-${Date.now()}`,
        name: `Rule ${rules.length + 1}`,
        priority: rules.length + 1,
        variationKey: firstVar,
        conditions: [{ attribute: "country", operator: "eq", values: ["US"] }],
      },
    ]);
  };

  const addPrerequisite = () => {
    const other = allFlags.find((f) => f.flag.key !== item.flag.key);
    if (!other) return;
    setPrereqs([
      ...prereqs,
      { flagKey: other.flag.key, requiredVariationKey: other.flag.variations[0]?.key || "on" },
    ]);
  };

  return (
    <div className="rounded-xl border border-slate-800 bg-slate-900/70 p-5">
      <div className="flex flex-wrap items-center justify-between gap-3 border-b border-slate-800 pb-4">
        <div>
          <div className="flex items-center gap-2">
            <h3 className="font-mono text-lg font-bold text-slate-100">{item.flag.key}</h3>
            <span className="rounded bg-slate-800 px-2 py-0.5 text-xs text-slate-300">v{item.config.version}</span>
            {item.rollbackPolicy?.lockedUntilAck && (
              <span className="rounded bg-rose-500/20 px-2 py-0.5 text-xs font-medium text-rose-300">
                Rollback Locked
              </span>
            )}
          </div>
          <p className="mt-1 text-xs text-slate-400">
            Owner: {item.flag.owner} · Variations:{" "}
            {item.flag.variations.map((v) => `${v.key}=${JSON.stringify(v.value)}`).join(" | ")}
          </p>
        </div>

        <div className="flex items-center gap-1 rounded-lg bg-slate-950 p-1">
          <button
            onClick={() => setSubTab("config")}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium ${
              subTab === "config" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <Sliders className="h-3.5 w-3.5" /> Rules & Rollout
          </button>
          <button
            onClick={() => setSubTab("playground")}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium ${
              subTab === "playground" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <Play className="h-3.5 w-3.5" /> Evaluate
          </button>
          <button
            onClick={() => setSubTab("versions")}
            className={`inline-flex items-center gap-1.5 rounded-md px-3 py-1.5 text-xs font-medium ${
              subTab === "versions" ? "bg-indigo-600 text-white" : "text-slate-400 hover:text-slate-200"
            }`}
          >
            <History className="h-3.5 w-3.5" /> History
          </button>
        </div>
      </div>

      {subTab === "config" && (
        <div className="mt-5 space-y-5">
          {/* Enable + Percentage Rollout */}
          <div className="grid grid-cols-1 gap-4 rounded-lg border border-slate-800 bg-slate-950/60 p-4 md:grid-cols-2">
            <div>
              <label className="flex items-center justify-between text-xs font-semibold text-slate-300">
                <span>Flag Status ({envKey})</span>
                <button
                  onClick={() => setEnabled(!enabled)}
                  className={`rounded-full px-3 py-1 text-xs font-semibold ${
                    enabled ? "bg-emerald-500/20 text-emerald-300" : "bg-slate-800 text-slate-400"
                  }`}
                >
                  {enabled ? "ENABLED" : "DISABLED"}
                </button>
              </label>
              <div className="mt-4">
                <div className="flex items-center justify-between text-xs text-slate-300">
                  <span>Percentage Rollout</span>
                  <span className="font-mono font-bold text-indigo-400">{rolloutPct}%</span>
                </div>
                <input
                  type="range"
                  min={0}
                  max={100}
                  step={1}
                  value={rolloutPct}
                  onChange={(e) => setRolloutPct(Number(e.target.value))}
                  className="mt-2 w-full accent-indigo-500"
                />
                <div className="mt-1 flex justify-between text-[11px] text-slate-500">
                  {[0, 5, 10, 25, 50, 100].map((preset) => (
                    <button
                      key={preset}
                      onClick={() => setRolloutPct(preset)}
                      className="rounded px-1.5 py-0.5 hover:bg-slate-800 hover:text-slate-200"
                    >
                      {preset}%
                    </button>
                  ))}
                </div>
              </div>
            </div>

            <div className="space-y-3">
              <div>
                <label className="block text-xs font-medium text-slate-400">Rollout Variation (served to {rolloutPct}%)</label>
                <select
                  value={rolloutVar}
                  onChange={(e) => setRolloutVar(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100"
                >
                  {item.flag.variations.map((v) => (
                    <option key={v.key} value={v.key}>
                      {v.key} ({JSON.stringify(v.value)})
                    </option>
                  ))}
                </select>
              </div>
              <div>
                <label className="block text-xs font-medium text-slate-400">Fallthrough Variation (remaining {100 - rolloutPct}%)</label>
                <select
                  value={fallthroughVar}
                  onChange={(e) => setFallthroughVar(e.target.value)}
                  className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-900 px-3 py-1.5 text-sm text-slate-100"
                >
                  {item.flag.variations.map((v) => (
                    <option key={v.key} value={v.key}>
                      {v.key} ({JSON.stringify(v.value)})
                    </option>
                  ))}
                </select>
              </div>
            </div>
          </div>

          {/* Allowlist / Blocklist */}
          <div className="grid grid-cols-1 gap-4 md:grid-cols-2">
            <div>
              <label className="block text-xs font-semibold text-slate-300">Allowlist User IDs (comma-separated)</label>
              <input
                type="text"
                value={allowlistText}
                onChange={(e) => setAllowlistText(e.target.value)}
                placeholder="vip-alice, qa-smoke-1"
                className="mt-1.5 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-slate-100"
              />
            </div>
            <div>
              <label className="block text-xs font-semibold text-slate-300">Blocklist User IDs (comma-separated)</label>
              <input
                type="text"
                value={blocklistText}
                onChange={(e) => setBlocklistText(e.target.value)}
                placeholder="legacy-bot"
                className="mt-1.5 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-slate-100"
              />
            </div>
          </div>

          {/* Prerequisites */}
          <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-4">
            <div className="mb-2 flex items-center justify-between">
              <span className="text-xs font-semibold text-slate-300">Prerequisites (Flag Dependencies)</span>
              <button
                onClick={addPrerequisite}
                className="text-xs font-medium text-indigo-400 hover:text-indigo-300"
              >
                + Add Prerequisite
              </button>
            </div>
            {prereqs.length === 0 ? (
              <p className="text-xs text-slate-500">No flag prerequisites configured.</p>
            ) : (
              <div className="space-y-2">
                {prereqs.map((p, idx) => (
                  <div key={idx} className="flex items-center gap-2">
                    <select
                      value={p.flagKey}
                      onChange={(e) => {
                        const next = [...prereqs];
                        next[idx] = { ...p, flagKey: e.target.value };
                        setPrereqs(next);
                      }}
                      className="rounded border border-slate-700 bg-slate-900 px-2.5 py-1 text-xs text-slate-100"
                    >
                      {allFlags
                        .filter((f) => f.flag.key !== item.flag.key)
                        .map((f) => (
                          <option key={f.flag.key} value={f.flag.key}>
                            {f.flag.key}
                          </option>
                        ))}
                    </select>
                    <span className="text-xs text-slate-400">must evaluate to</span>
                    <input
                      type="text"
                      value={p.requiredVariationKey}
                      onChange={(e) => {
                        const next = [...prereqs];
                        next[idx] = { ...p, requiredVariationKey: e.target.value };
                        setPrereqs(next);
                      }}
                      className="w-28 rounded border border-slate-700 bg-slate-900 px-2.5 py-1 font-mono text-xs text-slate-100"
                    />
                    <button
                      onClick={() => setPrereqs(prereqs.filter((_, i) => i !== idx))}
                      className="text-slate-500 hover:text-rose-400"
                    >
                      <Trash2 className="h-3.5 w-3.5" />
                    </button>
                  </div>
                ))}
              </div>
            )}
          </div>

          {/* Targeting Rules */}
          <div className="rounded-lg border border-slate-800 bg-slate-950/60 p-4">
            <div className="mb-3 flex items-center justify-between">
              <span className="text-xs font-semibold text-slate-300">Targeting Rules</span>
              <button onClick={addRule} className="text-xs font-medium text-indigo-400 hover:text-indigo-300">
                + Add Targeting Rule
              </button>
            </div>
            {rules.length === 0 ? (
              <p className="text-xs text-slate-500">No targeting rules configured. Evaluation falls through to percentage rollout.</p>
            ) : (
              <div className="space-y-3">
                {rules.map((rule, rIdx) => {
                  const cond = rule.conditions[0] || { attribute: "organization", operator: "eq" as Operator, values: [""] };
                  return (
                    <div key={rule.id} className="rounded-lg border border-slate-800 bg-slate-900 p-3">
                      <div className="flex flex-wrap items-center justify-between gap-2">
                        <input
                          type="text"
                          value={rule.name}
                          onChange={(e) => {
                            const next = [...rules];
                            next[rIdx] = { ...rule, name: e.target.value };
                            setRules(next);
                          }}
                          className="rounded border border-slate-700 bg-slate-950 px-2 py-1 text-xs font-medium text-slate-200"
                        />
                        <div className="flex items-center gap-2">
                          <span className="text-xs text-slate-400">Serve:</span>
                          <select
                            value={rule.variationKey}
                            onChange={(e) => {
                              const next = [...rules];
                              next[rIdx] = { ...rule, variationKey: e.target.value };
                              setRules(next);
                            }}
                            className="rounded border border-slate-700 bg-slate-950 px-2 py-1 text-xs text-slate-100"
                          >
                            {item.flag.variations.map((v) => (
                              <option key={v.key} value={v.key}>
                                {v.key}
                              </option>
                            ))}
                          </select>
                          <button
                            onClick={() => setRules(rules.filter((_, i) => i !== rIdx))}
                            className="text-slate-500 hover:text-rose-400"
                          >
                            <Trash2 className="h-3.5 w-3.5" />
                          </button>
                        </div>
                      </div>
                      <div className="mt-2 flex flex-wrap items-center gap-2">
                        <input
                          type="text"
                          value={cond.attribute}
                          placeholder="attribute (e.g. organization, country, tier)"
                          onChange={(e) => {
                            const next = [...rules];
                            next[rIdx] = { ...rule, conditions: [{ ...cond, attribute: e.target.value }] };
                            setRules(next);
                          }}
                          className="w-40 rounded border border-slate-700 bg-slate-950 px-2 py-1 font-mono text-xs text-slate-100"
                        />
                        <select
                          value={cond.operator}
                          onChange={(e) => {
                            const next = [...rules];
                            next[rIdx] = { ...rule, conditions: [{ ...cond, operator: e.target.value as Operator }] };
                            setRules(next);
                          }}
                          className="rounded border border-slate-700 bg-slate-950 px-2 py-1 text-xs text-slate-100"
                        >
                          {["eq", "neq", "in", "not_in", "contains", "starts_with", "gt", "lt", "regex"].map((op) => (
                            <option key={op} value={op}>
                              {op}
                            </option>
                          ))}
                        </select>
                        <input
                          type="text"
                          value={(cond.values || []).join(",")}
                          placeholder="comma-separated values"
                          onChange={(e) => {
                            const next = [...rules];
                            next[rIdx] = {
                              ...rule,
                              conditions: [
                                {
                                  ...cond,
                                  values: e.target.value.split(",").map((x) => x.trim()).filter(Boolean),
                                },
                              ],
                            };
                            setRules(next);
                          }}
                          className="flex-1 rounded border border-slate-700 bg-slate-950 px-2 py-1 font-mono text-xs text-slate-100"
                        />
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </div>

          {/* Save Bar */}
          <div className="flex flex-wrap items-center gap-3 border-t border-slate-800 pt-4">
            <input
              type="text"
              value={reason}
              onChange={(e) => setReason(e.target.value)}
              placeholder="Audit reason (e.g. Increase production rollout to 50%)"
              className="flex-1 rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-xs text-slate-100"
            />
            <button
              onClick={() => void handleSave()}
              disabled={saving}
              className="inline-flex items-center gap-1.5 rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white hover:bg-indigo-500 disabled:opacity-50"
            >
              {savedBanner ? <Check className="h-4 w-4" /> : <Save className="h-4 w-4" />}
              {saving ? "Saving..." : savedBanner ? "Saved & Pushed" : "Save & Push Live"}
            </button>
          </div>
        </div>
      )}

      {subTab === "playground" && (
        <div className="mt-5 space-y-4">
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-3">
            <div>
              <label className="block text-xs text-slate-400">User ID</label>
              <input
                type="text"
                value={pgUserId}
                onChange={(e) => setPgUserId(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-slate-100"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400">Organization</label>
              <input
                type="text"
                value={pgOrg}
                onChange={(e) => setPgOrg(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-slate-100"
              />
            </div>
            <div>
              <label className="block text-xs text-slate-400">Country</label>
              <input
                type="text"
                value={pgCountry}
                onChange={(e) => setPgCountry(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-slate-100"
              />
            </div>
          </div>
          <div>
            <label className="block text-xs text-slate-400">Custom Attributes (JSON)</label>
            <input
              type="text"
              value={pgAttrs}
              onChange={(e) => setPgAttrs(e.target.value)}
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 font-mono text-xs text-slate-100"
            />
          </div>
          <button
            onClick={() => void handleEvaluatePreview()}
            className="inline-flex items-center gap-1.5 rounded-lg bg-emerald-600 px-4 py-2 text-xs font-semibold text-white hover:bg-emerald-500"
          >
            <Play className="h-3.5 w-3.5" /> Evaluate Flag
          </button>

          {pgResult && (
            <div className="rounded-lg border border-slate-700 bg-slate-950 p-4">
              <div className="flex flex-wrap items-center gap-3 text-sm">
                <span className="text-slate-400">Variation:</span>
                <span className="rounded bg-indigo-500/20 px-2 py-0.5 font-mono font-semibold text-indigo-300">
                  {pgResult.variationKey}
                </span>
                <span className="text-slate-400">Reason:</span>
                <span className="rounded bg-emerald-500/20 px-2 py-0.5 font-mono text-xs text-emerald-300">
                  {pgResult.reason}
                </span>
                {pgResult.bucket !== undefined && (
                  <span className="text-xs text-slate-400">Bucket: {pgResult.bucket.toFixed(2)}%</span>
                )}
              </div>
              <pre className="mt-3 rounded bg-slate-900 p-3 font-mono text-xs text-slate-200">
                {JSON.stringify(pgResult.value, null, 2)}
              </pre>
            </div>
          )}
        </div>
      )}

      {subTab === "versions" && (
        <div className="mt-5 space-y-2.5">
          {versions.map((v) => (
            <div key={v.id} className="flex items-center justify-between rounded-lg border border-slate-800 bg-slate-950/60 p-3">
              <div>
                <div className="flex items-center gap-2">
                  <span className="font-mono text-xs font-bold text-slate-200">v{v.version}</span>
                  <span className="rounded bg-slate-800 px-1.5 py-0.5 text-[11px] text-slate-300">{v.changeType}</span>
                  <span className="text-xs text-slate-400">
                    {v.snapshot.enabled ? `Enabled (${v.snapshot.rolloutPercentage}%)` : "Disabled"}
                  </span>
                </div>
                <p className="mt-1 text-xs text-slate-400">
                  {v.reason} · by {v.changedBy} at {new Date(v.createdAt).toLocaleString()}
                </p>
              </div>
              <button
                onClick={() => void handleRestore(v.version)}
                className="inline-flex items-center gap-1 rounded-lg border border-slate-700 bg-slate-800 px-2.5 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
              >
                <RotateCcw className="h-3 w-3" /> Restore
              </button>
            </div>
          ))}
        </div>
      )}
    </div>
  );
};

const CreateFlagModal: React.FC<{
  projectKey: string;
  onClose: () => void;
  onCreated: () => Promise<void>;
  onError: (msg: string) => void;
}> = ({ projectKey, onClose, onCreated, onError }) => {
  const [key, setKey] = useState("");
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [type, setType] = useState<FlagType>("boolean");
  const [owner, setOwner] = useState("platform-team");
  const [customVars, setCustomVars] = useState('[{"key":"a","name":"Variant A","value":"alpha"},{"key":"b","name":"Variant B","value":"beta"}]');

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    try {
      let variations: Variation[];
      let defaultKey = "off";
      if (type === "boolean") {
        variations = [
          { key: "on", name: "On", value: true },
          { key: "off", name: "Off", value: false },
        ];
      } else {
        variations = JSON.parse(customVars);
        defaultKey = variations[0]?.key || "default";
      }
      await api.createFlag(projectKey, {
        key,
        name,
        description,
        type,
        owner,
        tags: [],
        variations,
        defaultVariationKey: defaultKey,
      });
      await onCreated();
    } catch (err) {
      onError((err as Error).message);
    }
  };

  return (
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 p-4">
      <form onSubmit={handleSubmit} className="w-full max-w-lg rounded-2xl border border-slate-800 bg-slate-900 p-6">
        <div className="mb-4 flex items-center justify-between">
          <h3 className="text-base font-bold text-slate-100">Create Feature Flag</h3>
          <button type="button" onClick={onClose} className="text-slate-400 hover:text-slate-200">
            <X className="h-5 w-5" />
          </button>
        </div>
        <div className="space-y-3">
          <div>
            <label className="block text-xs text-slate-400">Flag Key (unique slug)</label>
            <input
              required
              value={key}
              onChange={(e) => setKey(e.target.value.toLowerCase().replace(/[^a-z0-9-_]/g, "-"))}
              placeholder="instant-apple-pay"
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-sm text-slate-100"
            />
          </div>
          <div>
            <label className="block text-xs text-slate-400">Display Name</label>
            <input
              required
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="Instant Apple Pay"
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
            />
          </div>
          <div className="grid grid-cols-2 gap-3">
            <div>
              <label className="block text-xs text-slate-400">Type</label>
              <select
                value={type}
                onChange={(e) => {
                  const t = e.target.value as FlagType;
                  setType(t);
                  if (t === "string") {
                    setCustomVars('[{"key":"v1","name":"Control","value":"control"},{"key":"v2","name":"Variant","value":"new-ui"}]');
                  } else if (t === "number") {
                    setCustomVars('[{"key":"low","name":"Low","value":10},{"key":"high","name":"High","value":50}]');
                  } else if (t === "json") {
                    setCustomVars('[{"key":"base","name":"Base","value":{"limit":10}},{"key":"pro","name":"Pro","value":{"limit":100}}]');
                  }
                }}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
              >
                <option value="boolean">Boolean</option>
                <option value="string">String</option>
                <option value="number">Number</option>
                <option value="json">JSON</option>
              </select>
            </div>
            <div>
              <label className="block text-xs text-slate-400">Owner Squad</label>
              <input
                value={owner}
                onChange={(e) => setOwner(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
              />
            </div>
          </div>
          <div>
            <label className="block text-xs text-slate-400">Description</label>
            <input
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 text-sm text-slate-100"
            />
          </div>
          {type !== "boolean" && (
            <div>
              <label className="block text-xs text-slate-400">Variations (JSON array)</label>
              <textarea
                rows={3}
                value={customVars}
                onChange={(e) => setCustomVars(e.target.value)}
                className="mt-1 w-full rounded-lg border border-slate-700 bg-slate-950 px-3 py-2 font-mono text-xs text-slate-100"
              />
            </div>
          )}
        </div>
        <div className="mt-5 flex justify-end gap-2">
          <button
            type="button"
            onClick={onClose}
            className="rounded-lg border border-slate-700 px-4 py-2 text-xs font-medium text-slate-300"
          >
            Cancel
          </button>
          <button
            type="submit"
            className="rounded-lg bg-indigo-600 px-4 py-2 text-xs font-semibold text-white hover:bg-indigo-500"
          >
            Create Flag
          </button>
        </div>
      </form>
    </div>
  );
};
