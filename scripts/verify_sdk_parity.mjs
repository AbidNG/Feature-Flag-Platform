import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import fs from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { computeBucket, evaluateSnapshot } from "../sdks/typescript/dist/index.js";

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const rootDir = path.resolve(__dirname, "..");

const snapshot = {
  projectKey: "ecommerce-core",
  environmentKey: "production",
  version: 7,
  generatedAt: "2026-12-17T12:00:00Z",
  flags: {
    "new-checkout": {
      flag: {
        id: "f1",
        projectId: "p1",
        key: "new-checkout",
        name: "New Checkout",
        description: "",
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
        id: "c1",
        flagId: "f1",
        environmentId: "e1",
        enabled: true,
        offVariationKey: "off",
        fallthroughVariationKey: "off",
        rolloutPercentage: 25,
        rolloutVariationKey: "on",
        salt: "parity-salt-2026",
        allowlist: ["vip-alice", "qa-1"],
        blocklist: ["blocked-bob"],
        prerequisites: [],
        targetingRules: [
          {
            id: "rule-ent",
            name: "Enterprise US",
            priority: 1,
            variationKey: "on",
            conditions: [
              { attribute: "organization", operator: "in", values: ["acme", "globex"] },
              { attribute: "country", operator: "eq", values: ["US"] },
            ],
          },
        ],
        version: 7,
      },
    },
    "ml-reranker": {
      flag: {
        id: "f2",
        projectId: "p1",
        key: "ml-reranker",
        name: "ML Reranker",
        description: "",
        type: "json",
        owner: "ml",
        tags: [],
        variations: [
          { key: "v1", name: "V1", value: { model: "cf", k: 5 } },
          { key: "v2", name: "V2", value: { model: "transformer", k: 10 } },
        ],
        defaultVariationKey: "v1",
      },
      config: {
        id: "c2",
        flagId: "f2",
        environmentId: "e1",
        enabled: true,
        offVariationKey: "v1",
        fallthroughVariationKey: "v1",
        rolloutPercentage: 50,
        rolloutVariationKey: "v2",
        salt: "ml-salt-2026",
        allowlist: [],
        blocklist: [],
        prerequisites: [{ flagKey: "new-checkout", requiredVariationKey: "on" }],
        targetingRules: [],
        version: 7,
      },
    },
  },
};

const contexts = [
  { userId: "vip-alice", organization: "other", country: "CA" },
  { userId: "blocked-bob", organization: "acme", country: "US" },
  { userId: "org-user-1", organization: "acme", country: "US" },
];
for (let i = 0; i < 500; i++) {
  contexts.push({
    userId: `parity-user-${i}`,
    organization: i % 10 === 0 ? "globex" : "indie",
    country: i % 3 === 0 ? "US" : "DE",
  });
}

// Temporary Go program inside backend/ so it uses the exact backend evaluator
const goTmpFile = path.join(rootDir, "backend", "parity_check_tmp.go");
const goProgram = `//go:build ignore
package main

import (
	"encoding/json"
	"os"

	"github.com/feature-flag-platform/backend/internal/domain"
	"github.com/feature-flag-platform/backend/internal/evaluator"
)

func main() {
	var payload struct {
		Snapshot domain.EnvironmentSnapshot \`json:"snapshot"\`
		Contexts []domain.EvalContext       \`json:"contexts"\`
	}
	if err := json.NewDecoder(os.Stdin).Decode(&payload); err != nil {
		panic(err)
	}
	eng := evaluator.New()
	type outRow struct {
		UserID  string            \`json:"userId"\`
		Bucket  float64           \`json:"bucket"\`
		Checkout domain.EvalResult \`json:"checkout"\`
		Reranker domain.EvalResult \`json:"reranker"\`
	}
	rows := make([]outRow, 0, len(payload.Contexts))
	for _, ctx := range payload.Contexts {
		rows = append(rows, outRow{
			UserID:   ctx.UserID,
			Bucket:   evaluator.ComputeBucket("new-checkout", "parity-salt-2026", ctx.UserID),
			Checkout: eng.Evaluate(&payload.Snapshot, "new-checkout", ctx),
			Reranker: eng.Evaluate(&payload.Snapshot, "ml-reranker", ctx),
		})
	}
	_ = json.NewEncoder(os.Stdout).Encode(rows)
}
`;

fs.writeFileSync(goTmpFile, goProgram);
let goRows;
try {
  const stdout = execFileSync("go", ["run", "parity_check_tmp.go"], {
    cwd: path.join(rootDir, "backend"),
    input: JSON.stringify({ snapshot, contexts }),
    encoding: "utf8",
  });
  goRows = JSON.parse(stdout);
} finally {
  fs.unlinkSync(goTmpFile);
}

assert.equal(goRows.length, contexts.length);

for (let i = 0; i < contexts.length; i++) {
  const ctx = contexts[i];
  const goRow = goRows[i];
  const tsBucket = computeBucket("new-checkout", "parity-salt-2026", ctx.userId);
  const tsCheckout = evaluateSnapshot(snapshot, "new-checkout", ctx, false);
  const tsReranker = evaluateSnapshot(snapshot, "ml-reranker", ctx, { model: "cf", k: 5 });

  assert.equal(tsBucket, goRow.bucket, `Bucket mismatch for ${ctx.userId}: TS=${tsBucket} Go=${goRow.bucket}`);
  assert.equal(tsCheckout.variationKey, goRow.checkout.variationKey, `Checkout variation mismatch for ${ctx.userId}`);
  assert.equal(tsCheckout.value, goRow.checkout.value, `Checkout value mismatch for ${ctx.userId}`);
  assert.equal(tsCheckout.reason, goRow.checkout.reason, `Checkout reason mismatch for ${ctx.userId}`);

  assert.equal(tsReranker.variationKey, goRow.reranker.variationKey, `Reranker variation mismatch for ${ctx.userId}`);
  assert.deepEqual(tsReranker.value, goRow.reranker.value, `Reranker JSON mismatch for ${ctx.userId}`);
  assert.equal(tsReranker.reason, goRow.reranker.reason, `Reranker reason mismatch for ${ctx.userId}`);
}

console.log(`PASS: Verified 100% identical Go & TypeScript SDK decisions across ${contexts.length} contexts (1,006 evaluations + SHA-256 buckets).`);
