import React, { useState } from "react";
import { Bot, ChevronDown, ChevronRight, Filter, User } from "lucide-react";
import type { AuditLog } from "../types";

interface Props {
  logs: AuditLog[];
  onRefresh: () => void;
}

export const AuditTab: React.FC<Props> = ({ logs, onRefresh }) => {
  const [filterFlag, setFilterFlag] = useState("");
  const [filterType, setFilterType] = useState<"all" | "manual" | "auto">("all");
  const [expandedId, setExpandedId] = useState<string | null>(null);

  const filtered = logs.filter((l) => {
    if (filterFlag && !l.flagKey.toLowerCase().includes(filterFlag.toLowerCase())) return false;
    if (filterType === "auto" && l.actorType !== "system") return false;
    if (filterType === "manual" && l.actorType === "system") return false;
    return true;
  });

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-slate-800 bg-slate-900/70 p-4">
        <div className="flex items-center gap-3">
          <Filter className="h-4 w-4 text-slate-400" />
          <input
            type="text"
            placeholder="Filter by flag key..."
            value={filterFlag}
            onChange={(e) => setFilterFlag(e.target.value)}
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-slate-100 placeholder-slate-500 focus:border-indigo-500 focus:outline-none"
          />
          <select
            value={filterType}
            onChange={(e) => setFilterType(e.target.value as "all" | "manual" | "auto")}
            className="rounded-lg border border-slate-700 bg-slate-950 px-3 py-1.5 text-sm text-slate-100"
          >
            <option value="all">All Actions</option>
            <option value="manual">Manual User Actions</option>
            <option value="auto">Automated System Rollbacks</option>
          </select>
        </div>
        <button
          onClick={onRefresh}
          className="rounded-lg border border-slate-700 bg-slate-800 px-3 py-1.5 text-xs font-medium text-slate-200 hover:bg-slate-700"
        >
          Refresh Logs
        </button>
      </div>

      <div className="overflow-hidden rounded-xl border border-slate-800 bg-slate-900/70">
        {filtered.length === 0 ? (
          <div className="p-8 text-center text-sm text-slate-500">No audit entries match your filter.</div>
        ) : (
          <div className="divide-y divide-slate-800/80">
            {filtered.map((log) => {
              const isExpanded = expandedId === log.id;
              const isSystem = log.actorType === "system";
              return (
                <div key={log.id} className="p-4 hover:bg-slate-800/30">
                  <div
                    className="flex cursor-pointer items-center justify-between gap-4"
                    onClick={() => setExpandedId(isExpanded ? null : log.id)}
                  >
                    <div className="flex items-center gap-3">
                      {isExpanded ? (
                        <ChevronDown className="h-4 w-4 text-slate-500" />
                      ) : (
                        <ChevronRight className="h-4 w-4 text-slate-500" />
                      )}
                      <span
                        className={`inline-flex items-center gap-1 rounded-full px-2.5 py-0.5 text-xs font-medium ${
                          isSystem
                            ? "bg-rose-500/15 text-rose-300"
                            : "bg-indigo-500/15 text-indigo-300"
                        }`}
                      >
                        {isSystem ? <Bot className="h-3 w-3" /> : <User className="h-3 w-3" />}
                        {log.action}
                      </span>
                      <span className="font-mono text-sm font-medium text-slate-100">{log.flagKey || "-"}</span>
                      {log.environmentKey && (
                        <span className="rounded bg-slate-800 px-2 py-0.5 text-xs text-slate-300">
                          {log.environmentKey}
                        </span>
                      )}
                      <span className="text-sm text-slate-400">{log.reason}</span>
                    </div>
                    <div className="shrink-0 text-right text-xs text-slate-400">
                      <div className="font-medium text-slate-300">{log.actor}</div>
                      <div>{new Date(log.createdAt).toLocaleString()}</div>
                    </div>
                  </div>
                  {isExpanded && (
                    <div className="mt-3 grid grid-cols-1 gap-3 border-t border-slate-800 pt-3 md:grid-cols-2">
                      <div>
                        <div className="mb-1 text-xs font-semibold text-slate-400">Previous Configuration</div>
                        <pre className="max-h-60 overflow-auto rounded-lg bg-slate-950 p-3 font-mono text-xs text-slate-300">
                          {log.previousValue ? JSON.stringify(log.previousValue, null, 2) : "null"}
                        </pre>
                      </div>
                      <div>
                        <div className="mb-1 text-xs font-semibold text-slate-400">Current Configuration</div>
                        <pre className="max-h-60 overflow-auto rounded-lg bg-slate-950 p-3 font-mono text-xs text-emerald-300">
                          {log.currentValue ? JSON.stringify(log.currentValue, null, 2) : "null"}
                        </pre>
                      </div>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </div>
  );
};
