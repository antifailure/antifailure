import { test } from "node:test";
import assert from "node:assert/strict";
import { scanStatus } from "./masking.ts";

for (const [verified, report, tone, label] of [
  [true, { columns: 0, rows_sampled: 0 }, "neutral", "no text columns"],
  [true, { columns: 3, rows_sampled: 0 }, "neutral", "no rows sampled"],
  [true, { columns: 3, rows_sampled: 1 }, "pass", "passed"],
  [true, { columns: 3 }, "neutral", "approved"],
  [true, undefined, "neutral", "approved"],
  [false, { columns: 0, rows_sampled: 0 }, "warn", "not approved"],
  [null, undefined, "neutral", "no record"],
] as const) {
  test(`scan status with ${JSON.stringify(report)} is ${label}`, () => {
    assert.deepEqual(scanStatus(verified, report), { tone, label });
  });
}
