import { test } from "node:test";
import assert from "node:assert/strict";
import { readFile } from "node:fs/promises";
import { PLANS, isPlan, planToStartWith } from "./plans.ts";

test("the form offers exactly the plans the server has limits for", async () => {
  const source = await readFile(new URL("../../web/apps/api/src/limits.ts", import.meta.url), "utf8");
  const table = /export const PLAN_QUOTAS[^=]*= \{\n([\s\S]*?)\n\}/.exec(source)?.[1] ?? "";
  const names = [...table.matchAll(/^ {2}(\w+): \{/gm)].map((m) => m[1]);
  assert.ok(names.length > 1, "the price list was not found in limits.ts");
  assert.deepEqual(PLANS.map((one) => one.name), names);
});

test("the form starts with the plan they are on, however it was spelled, and never guesses one", () => {
  assert.equal(planToStartWith("team"), "team");
  assert.equal(planToStartWith("Enterprise"), "enterprise");
  assert.equal(planToStartWith(" enterprise "), "enterprise");
  assert.equal(planToStartWith("pro"), "");
  assert.equal(isPlan("enterprise"), true);
  assert.equal(isPlan("Enterprise"), false);
});
