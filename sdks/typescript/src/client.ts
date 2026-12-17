import {
  EnvironmentSnapshot,
  EvalContext,
  EvaluationDetail,
  FlagBundle,
  evaluateSnapshot,
} from "./evaluator.js";

export interface ConfigUpdateEvent {
  type: "flag_updated" | "flag_deleted" | "flag_created" | "snapshot_refresh" | "rollback";
  projectKey: string;
  environmentId: string;
  environmentKey: string;
  flagKey?: string;
  version: number;
  timestamp: string;
  bundle?: FlagBundle;
}

export interface ClientOptions {
  sdkKey: string;
  baseUrl: string;
  enableStreaming?: boolean;
  pollingIntervalMs?: number;
  reconnectDelayMs?: number;
  maxReconnectDelayMs?: number;
  telemetryFlushIntervalMs?: number;
  requestTimeoutMs?: number;
  onUpdate?: (event: ConfigUpdateEvent) => void;
  onError?: (err: Error) => void;
}

interface TelemetryAggregate {
  flagKey: string;
  variationKey: string;
  count: number;
  errors: number;
  latencySum: number;
  maxLatencyMs: number;
}

export class FeatureFlagClient {
  private readonly options: Required<Omit<ClientOptions, "onUpdate" | "onError">> & {
    onUpdate?: (event: ConfigUpdateEvent) => void;
    onError?: (err: Error) => void;
  };

  private snapshot: EnvironmentSnapshot | null = null;
  private etag: string | null = null;
  private initialized = false;
  private closed = false;
  private serverHealthy = false;
  private streamConnected = false;

  private streamAbort: AbortController | null = null;
  private pollTimer: ReturnType<typeof setInterval> | null = null;
  private telemetryTimer: ReturnType<typeof setInterval> | null = null;
  private reconnectTimer: ReturnType<typeof setTimeout> | null = null;
  private reconnectAttempt = 0;

  private telemetryBuffer = new Map<string, TelemetryAggregate>();

  constructor(options: ClientOptions) {
    if (!options.sdkKey) throw new Error("sdkKey is required");
    if (!options.baseUrl) throw new Error("baseUrl is required");

    this.options = {
      sdkKey: options.sdkKey,
      baseUrl: options.baseUrl.replace(/\/+$/, ""),
      enableStreaming: options.enableStreaming ?? true,
      pollingIntervalMs: options.pollingIntervalMs ?? 30_000,
      reconnectDelayMs: options.reconnectDelayMs ?? 1_000,
      maxReconnectDelayMs: options.maxReconnectDelayMs ?? 30_000,
      telemetryFlushIntervalMs: options.telemetryFlushIntervalMs ?? 5_000,
      requestTimeoutMs: options.requestTimeoutMs ?? 5_000,
      onUpdate: options.onUpdate,
      onError: options.onError,
    };
  }

  /**
   * Initializes the SDK by loading the initial configuration snapshot
   * and starting SSE streaming + polling fallback + telemetry batching.
   * Never throws if the server is temporarily unreachable; operates in fallback mode instead.
   */
  async init(): Promise<void> {
    if (this.closed) return;
    try {
      await this.fetchSnapshot();
    } catch (err) {
      this.serverHealthy = false;
      this.options.onError?.(err as Error);
    }
    this.initialized = true;

    if (this.options.enableStreaming) {
      this.startStream();
    }
    if (this.options.pollingIntervalMs > 0) {
      this.pollTimer = setInterval(() => {
        // Poll as fallback whenever SSE is disconnected or periodically as a safety net
        if (!this.streamConnected) {
          void this.fetchSnapshot().catch((err) => this.options.onError?.(err as Error));
        }
      }, this.options.pollingIntervalMs);
      unrefTimer(this.pollTimer);
    }
    if (this.options.telemetryFlushIntervalMs > 0) {
      this.telemetryTimer = setInterval(() => {
        void this.flushTelemetry().catch(() => {});
      }, this.options.telemetryFlushIntervalMs);
      unrefTimer(this.telemetryTimer);
    }
  }

  async evaluate<T>(flagKey: string, context: EvalContext, defaultValue: T): Promise<T> {
    const detail = await this.evaluateWithReason(flagKey, context, defaultValue);
    return detail.value;
  }

  async evaluateWithReason<T>(
    flagKey: string,
    context: EvalContext,
    defaultValue: T
  ): Promise<EvaluationDetail<T>> {
    const start = performance.now();
    if (!this.initialized && !this.snapshot) {
      try {
        await this.fetchSnapshot();
      } catch {
        // Fall through to default fallback
      }
    }
    const detail = evaluateSnapshot(this.snapshot, flagKey, context, defaultValue);
    const elapsedMs = performance.now() - start;

    if (this.snapshot && !this.serverHealthy && detail.reason !== "FLAG_NOT_FOUND") {
      // Surface cache fallback reason if operating offline with cached snapshot
      detail.reason = "FALLBACK_CACHED";
    }

    this.recordInternal(flagKey, detail.variationKey, 1, 0, elapsedMs);
    return detail;
  }

  /**
   * Records an application execution outcome for a flag so the automated rollback
   * engine can track error rates and latencies.
   */
  recordOutcome(flagKey: string, outcome: { success: boolean; latencyMs?: number; variationKey?: string }): void {
    const latency = outcome.latencyMs ?? 0;
    const errors = outcome.success ? 0 : 1;
    this.recordInternal(flagKey, outcome.variationKey ?? "", 1, errors, latency);
  }

  recordError(flagKey: string, latencyMs = 0): void {
    this.recordInternal(flagKey, "", 1, 1, latencyMs);
  }

  getCachedVersion(): number {
    return this.snapshot?.version ?? 0;
  }

  isStreamConnected(): boolean {
    return this.streamConnected;
  }

  getCachedSnapshot(): EnvironmentSnapshot | null {
    return this.snapshot;
  }

  async flushTelemetry(): Promise<void> {
    if (this.telemetryBuffer.size === 0) return;
    const items = Array.from(this.telemetryBuffer.values());
    this.telemetryBuffer.clear();

    const payload = {
      metrics: items.map((item) => ({
        flagKey: item.flagKey,
        variationKey: item.variationKey,
        count: item.count,
        errors: item.errors,
        latencyMs: item.count > 0 ? item.latencySum / item.count : 0,
        maxLatencyMs: item.maxLatencyMs,
      })),
    };

    try {
      const resp = await this.fetchWithTimeout(`${this.options.baseUrl}/api/v1/sdk/telemetry`, {
        method: "POST",
        headers: {
          "Content-Type": "application/json",
          "X-SDK-Key": this.options.sdkKey,
        },
        body: JSON.stringify(payload),
      });
      if (!resp.ok) {
        throw new Error(`telemetry upload failed: HTTP ${resp.status}`);
      }
      this.serverHealthy = true;
    } catch (err) {
      // Re-queue on transient error
      for (const item of items) {
        this.recordInternal(item.flagKey, item.variationKey, item.count, item.errors, item.latencySum / Math.max(item.count, 1));
      }
      this.serverHealthy = false;
      this.options.onError?.(err as Error);
    }
  }

  async refresh(): Promise<void> {
    await this.fetchSnapshot();
  }

  async close(): Promise<void> {
    this.closed = true;
    this.streamConnected = false;
    this.streamAbort?.abort();
    if (this.pollTimer) clearInterval(this.pollTimer);
    if (this.telemetryTimer) clearInterval(this.telemetryTimer);
    if (this.reconnectTimer) clearTimeout(this.reconnectTimer);
    await this.flushTelemetry().catch(() => {});
  }

  private recordInternal(flagKey: string, variationKey: string, count: number, errors: number, latencyMs: number): void {
    const key = `${flagKey}:${variationKey}`;
    const existing = this.telemetryBuffer.get(key);
    if (existing) {
      existing.count += count;
      existing.errors += errors;
      existing.latencySum += latencyMs * count;
      if (latencyMs > existing.maxLatencyMs) existing.maxLatencyMs = latencyMs;
    } else {
      this.telemetryBuffer.set(key, {
        flagKey,
        variationKey,
        count,
        errors,
        latencySum: latencyMs * count,
        maxLatencyMs: latencyMs,
      });
    }
  }

  private applySnapshot(incoming: EnvironmentSnapshot): void {
    if (!this.snapshot || incoming.version > this.snapshot.version) {
      this.snapshot = incoming;
    }
  }

  private applyUpdateEvent(event: ConfigUpdateEvent): void {
    if (event.type !== "snapshot_refresh" && this.snapshot && event.version <= this.snapshot.version) {
      // Monotonic version guard prevents stale updates
      return;
    }
    if (event.type === "snapshot_refresh") {
      void this.fetchSnapshot().catch(() => {});
    } else if (event.type === "flag_deleted" && event.flagKey && this.snapshot) {
      const nextFlags = { ...this.snapshot.flags };
      delete nextFlags[event.flagKey];
      this.snapshot = { ...this.snapshot, version: event.version, flags: nextFlags };
    } else if (event.bundle && event.flagKey && this.snapshot) {
      this.snapshot = {
        ...this.snapshot,
        version: event.version,
        flags: { ...this.snapshot.flags, [event.flagKey]: event.bundle },
      };
    } else {
      void this.fetchSnapshot().catch(() => {});
    }
    this.options.onUpdate?.(event);
  }

  private async fetchSnapshot(): Promise<void> {
    const headers: Record<string, string> = {
      "X-SDK-Key": this.options.sdkKey,
    };
    if (this.etag) {
      headers["If-None-Match"] = this.etag;
    }
    const versionParam = this.snapshot ? `?sinceVersion=${this.snapshot.version}` : "";
    const resp = await this.fetchWithTimeout(`${this.options.baseUrl}/api/v1/sdk/snapshot${versionParam}`, {
      method: "GET",
      headers,
    });
    if (resp.status === 304) {
      this.serverHealthy = true;
      return;
    }
    if (!resp.ok) {
      throw new Error(`snapshot fetch failed: HTTP ${resp.status}`);
    }
    const newEtag = resp.headers.get("ETag");
    if (newEtag) this.etag = newEtag;
    const data = (await resp.json()) as EnvironmentSnapshot;
    this.applySnapshot(data);
    this.serverHealthy = true;
  }

  private startStream(): void {
    if (this.closed) return;
    this.streamAbort?.abort();
    const controller = new AbortController();
    this.streamAbort = controller;

    void (async () => {
      try {
        const resp = await fetch(`${this.options.baseUrl}/api/v1/sdk/stream`, {
          method: "GET",
          headers: {
            Accept: "text/event-stream",
            "X-SDK-Key": this.options.sdkKey,
          },
          signal: controller.signal,
        });
        if (!resp.ok || !resp.body) {
          throw new Error(`SSE stream failed: HTTP ${resp.status}`);
        }

        this.streamConnected = true;
        this.serverHealthy = true;
        this.reconnectAttempt = 0;

        const reader = resp.body.getReader();
        const decoder = new TextDecoder();
        let buffer = "";
        let eventName = "message";
        let dataLines: string[] = [];

        while (!this.closed) {
          const { value, done } = await reader.read();
          if (done) break;
          buffer += decoder.decode(value, { stream: true });
          const lines = buffer.split(/\r?\n/);
          buffer = lines.pop() ?? "";

          for (const line of lines) {
            if (line === "") {
              if (dataLines.length > 0) {
                const payload = dataLines.join("\n");
                this.handleSSEMessage(eventName, payload);
              }
              eventName = "message";
              dataLines = [];
            } else if (line.startsWith(":")) {
              // Heartbeat comment
            } else if (line.startsWith("event:")) {
              eventName = line.slice(6).trim();
            } else if (line.startsWith("data:")) {
              dataLines.push(line.slice(5).trim());
            }
          }
        }
      } catch (err) {
        if (!this.closed && (err as Error).name !== "AbortError") {
          this.options.onError?.(err as Error);
        }
      } finally {
        this.streamConnected = false;
        if (!this.closed) {
          this.serverHealthy = false;
          this.scheduleReconnect();
        }
      }
    })();
  }

  private handleSSEMessage(eventName: string, data: string): void {
    try {
      if (eventName === "snapshot") {
        const snap = JSON.parse(data) as EnvironmentSnapshot;
        this.applySnapshot(snap);
      } else if (eventName === "config_update") {
        const ev = JSON.parse(data) as ConfigUpdateEvent;
        this.applyUpdateEvent(ev);
      }
    } catch (err) {
      this.options.onError?.(err as Error);
    }
  }

  private scheduleReconnect(): void {
    if (this.closed) return;
    const exp = Math.min(
      this.options.maxReconnectDelayMs,
      this.options.reconnectDelayMs * Math.pow(2, this.reconnectAttempt)
    );
    this.reconnectAttempt++;
    const jitter = Math.floor(Math.random() * 250);
    this.reconnectTimer = setTimeout(() => {
      if (!this.closed) {
        this.startStream();
      }
    }, exp + jitter);
    unrefTimer(this.reconnectTimer);
  }

  private async fetchWithTimeout(url: string, init: RequestInit): Promise<Response> {
    const ctrl = new AbortController();
    const timer = setTimeout(() => ctrl.abort(), this.options.requestTimeoutMs);
    try {
      return await fetch(url, { ...init, signal: ctrl.signal });
    } finally {
      clearTimeout(timer);
    }
  }
}

function unrefTimer(timer: unknown): void {
  if (timer && typeof timer === "object" && "unref" in timer) {
    const t = timer as { unref?: () => void };
    t.unref?.();
  }
}
