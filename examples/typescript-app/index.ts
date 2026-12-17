import { FeatureFlagClient } from "../../sdks/typescript/dist/index.js";

async function main() {
  const baseUrl = process.env.FFP_BASE_URL || "http://localhost:8080";
  const sdkKey = process.env.FFP_SDK_KEY || "sdk_prod_ecommerce_001";

  const client = new FeatureFlagClient({
    sdkKey,
    baseUrl,
    onUpdate: (ev) => {
      console.log(`[SSE Update] flag=${ev.flagKey} type=${ev.type} version=${ev.version}`);
    },
  });

  await client.init();
  console.log(`TypeScript SDK initialized (snapshot v${client.getCachedVersion()})`);

  const users = ["vip-alice", "user-123", "user-456", "legacy-bot"];
  for (const userId of users) {
    const enabled = await client.evaluate("new-checkout", { userId, organization: "acme-corp" }, false);
    const detail = await client.evaluateWithReason("new-checkout", { userId, organization: "acme-corp" }, false);
    console.log(`user=${userId} enabled=${enabled} variation=${detail.variationKey} reason=${detail.reason}`);
    client.recordOutcome("new-checkout", { success: true, latencyMs: 12.4, variationKey: detail.variationKey });
  }

  await client.flushTelemetry();
  await client.close();
}

main().catch((err) => {
  console.error(err);
  process.exit(1);
});
