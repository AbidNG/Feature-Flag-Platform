import assert from "node:assert/strict";
import http from "node:http";
import { describe, it } from "node:test";
import { FeatureFlagClient, computeBucket, evaluateSnapshot } from "../dist/index.js";
import type { EnvironmentSnapshot } from "../dist/index.js";

function makeSampleSnapshot(version = 1, rolloutPercentage = 25, enabled = true): EnvironmentSnapshot {
  return {
    projectKey: "ecommerce-core",
    environmentKey: "production",
    version,
    generatedAt: new Date().toISOString(),
    flags: {
      "new-checkout": {
        flag: {
          id: "flag-1",
          projectId: "proj-1",
          key: "new-checkout",
          name: "New Checkout",
          description: "Redesigned checkout",
          type: "boolean",
          owner: "checkout",
          tags: [],
          variations: [
            { key: "on", name: "On", value: true },
            { key: "off", name: "Off", value: false },
          ],
          defaultVariationKey: "off",
        },
        config: {
          id: "cfg-1",
          flagId: "flag-1",
          environmentId: "env-1",
          enabled,
          offVariationKey: "off",
          fallthroughVariationKey: "off",
          rolloutPercentage,
          rolloutVariationKey: "on",
          salt: "salt-v1",
          allowlist: ["vip-1"],
          blocklist: ["blocked-1"],
          prerequisites: [],
          targetingRules: [
            {
              id: "rule-org",
              name: "Enterprise ACME",
              priority: 1,
              variationKey: "on",
              conditions: [{ attribute: "organization", operator: "eq", values: ["acme"] }],
            },
          ],
          version,
        },
      },
      "checkout-theme": {
        flag: {
          id: "flag-2",
          projectId: "proj-1",
          key: "checkout-theme",
          name: "Theme",
          description: "",
          type: "string",
          owner: "design",
          tags: [],
          variations: [
            { key: "classic", name: "Classic", value: "classic" },
            { key: "modern", name: "Modern", value: "modern" },
          ],
          defaultVariationKey: "classic",
        },
        config: {
          id: "cfg-2",
          flagId: "flag-2",
          environmentId: "env-1",
          enabled: true,
          offVariationKey: "classic",
          fallthroughVariationKey: "modern",
          rolloutPercentage: 0,
          rolloutVariationKey: "modern",
          salt: "salt-2",
          allowlist: [],
          blocklist: [],
          prerequisites: [{ flagKey: "new-checkout", requiredVariationKey: "on" }],
          targetingRules: [],
          version,
        },
      },
    },
  };
}

describe("TypeScript SDK Evaluator", () => {
  it("computes deterministic buckets and respects allowlist, blocklist, rules, and prerequisites", () => {
    const snap = makeSampleSnapshot(1, 25, true);

    assert.equal(evaluateSnapshot(snap, "new-checkout", { userId: "vip-1" }, false).reason, "ALLOWLIST");
    assert.equal(evaluateSnapshot(snap, "new-checkout", { userId: "blocked-1" }, false).reason, "BLOCKLIST");
    assert.equal(evaluateSnapshot(snap, "new-checkout", { userId: "u-9", organization: "acme" }, false).reason, "TARGETING_MATCH");

    // Prerequisite check: checkout-theme requires new-checkout == on
    const vipTheme = evaluateSnapshot(snap, "checkout-theme", { userId: "vip-1" }, "classic");
    assert.equal(vipTheme.value, "modern");

    const blockedTheme = evaluateSnapshot(snap, "checkout-theme", { userId: "blocked-1" }, "classic");
    assert.equal(blockedTheme.value, "classic");
    assert.equal(blockedTheme.reason, "PREREQUISITE_FAILED");

    // Deterministic stability check
    const b1 = computeBucket("new-checkout", "salt-v1", "user-123");
    const b2 = computeBucket("new-checkout", "salt-v1", "user-123");
    assert.equal(b1, b2);
    assert.ok(b1 >= 0 && b1 < 100);
  });
});

describe("FeatureFlagClient live updates & offline cache fallback", () => {
  it("connects via SSE, receives live updates, ignores stale versions, and falls back to cache on outage", async () => {
    let currentSnap = makeSampleSnapshot(1, 0, true);
    let sseRes: http.ServerResponse | null = null;
    let receivedTelemetryCount = 0;

    const server = http.createServer((req, res) => {
      if (req.url?.startsWith("/api/v1/sdk/snapshot")) {
        res.writeHead(200, { "Content-Type": "application/json", ETag: `"v${currentSnap.version}"` });
        res.end(JSON.stringify(currentSnap));
        return;
      }
      if (req.url?.startsWith("/api/v1/sdk/stream")) {
        res.writeHead(200, {
          "Content-Type": "text/event-stream",
          "Cache-Control": "no-cache",
          Connection: "keep-alive",
        });
        res.write(`event: snapshot\ndata: ${JSON.stringify(currentSnap)}\n\n`);
        sseRes = res;
        return;
      }
      if (req.url === "/api/v1/sdk/telemetry" && req.method === "POST") {
        let body = "";
        req.on("data", (c) => (body += c));
        req.on("end", () => {
          const parsed = JSON.parse(body);
          receivedTelemetryCount += parsed.metrics?.length ?? 0;
          res.writeHead(202, { "Content-Type": "application/json" });
          res.end(JSON.stringify({ accepted: parsed.metrics?.length ?? 0 }));
        });
        return;
      }
      res.writeHead(404);
      res.end();
    });

    await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
    const addr = server.address() as { port: number };
    const baseUrl = `http://127.0.0.1:${addr.port}`;

    let updateEvents = 0;
    const client = new FeatureFlagClient({
      sdkKey: "sdk_prod_test",
      baseUrl,
      pollingIntervalMs: 0,
      telemetryFlushIntervalMs: 0,
      onUpdate: () => {
        updateEvents++;
      },
    });

    await client.init();
    assert.equal(await client.evaluate("new-checkout", { userId: "regular-user" }, false), false);
    assert.equal(client.getCachedVersion(), 1);

    // Wait briefly for SSE connection to establish
    await new Promise((r) => setTimeout(r, 50));
    assert.ok(sseRes, "SSE connection should be established");

    // Push live update to version 2 (100% rollout)
    currentSnap = makeSampleSnapshot(2, 100, true);
    sseRes!.write(
      `event: config_update\ndata: ${JSON.stringify({
        type: "flag_updated",
        projectKey: "ecommerce-core",
        environmentId: "env-1",
        environmentKey: "production",
        flagKey: "new-checkout",
        version: 2,
        timestamp: new Date().toISOString(),
        bundle: currentSnap.flags["new-checkout"],
      })}\n\n`
    );

    await new Promise((r) => setTimeout(r, 50));
    assert.equal(updateEvents, 1);
    assert.equal(client.getCachedVersion(), 2);
    assert.equal(await client.evaluate("new-checkout", { userId: "regular-user" }, false), true);

    // Stale update (version 1) must be ignored
    sseRes!.write(
      `event: config_update\ndata: ${JSON.stringify({
        type: "flag_updated",
        projectKey: "ecommerce-core",
        environmentId: "env-1",
        environmentKey: "production",
        flagKey: "new-checkout",
        version: 1,
        timestamp: new Date().toISOString(),
        bundle: makeSampleSnapshot(1, 0, false).flags["new-checkout"],
      })}\n\n`
    );
    await new Promise((r) => setTimeout(r, 30));
    assert.equal(client.getCachedVersion(), 2);
    assert.equal(await client.evaluate("new-checkout", { userId: "regular-user" }, false), true);

    // Flush telemetry
    client.recordError("new-checkout", 12.5);
    await client.flushTelemetry();
    assert.ok(receivedTelemetryCount >= 1);

    // Close server to verify offline cache fallback
    sseRes!.end();
    await new Promise<void>((resolve) => server.close(() => resolve()));
    await new Promise((r) => setTimeout(r, 30));

    const offlineDetail = await client.evaluateWithReason("new-checkout", { userId: "regular-user" }, false);
    assert.equal(offlineDetail.value, true);
    assert.equal(offlineDetail.reason, "FALLBACK_CACHED");

    await client.close();
  });

  it("returns defaultValue with FALLBACK_DEFAULT when server is unreachable on startup", async () => {
    const client = new FeatureFlagClient({
      sdkKey: "sdk_prod_offline",
      baseUrl: "http://127.0.0.1:59999",
      enableStreaming: false,
      pollingIntervalMs: 0,
      telemetryFlushIntervalMs: 0,
      requestTimeoutMs: 200,
    });
    await client.init();
    const detail = await client.evaluateWithReason("new-checkout", { userId: "u-1" }, false);
    assert.equal(detail.value, false);
    assert.equal(detail.reason, "FALLBACK_DEFAULT");
    await client.close();
  });
});
