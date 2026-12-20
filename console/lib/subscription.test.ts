import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { ENDED_STATUSES, currentSubscription } from "./subscription.ts";

const row = (status: string) => ({ status, plan: "team" });

test("no subscription is no current subscription", () => {
  assert.equal(currentSubscription(null), null);
});

test("a subscription that ended is not the current one, so the plans can be bought again", () => {
  // The control plane keeps the row when Stripe ends a subscription, and its
  // checkout lets a new purchase through for exactly these two statuses.
  assert.equal(currentSubscription(row("canceled")), null);
  assert.equal(currentSubscription(row("incomplete_expired")), null);
});

test("a subscription Stripe can still bring back stays the current one", () => {
  for (const status of ["active", "trialing", "past_due", "unpaid", "incomplete", "paused"]) {
    const sub = row(status);
    assert.equal(currentSubscription(sub), sub, status);
  }
  // A status added after this was written is not taken to be over: buying a
  // second subscription on a guess is how an organization ends up with two.
  const unknown = row("some_new_status");
  assert.equal(currentSubscription(unknown), unknown);
});

test("the ended statuses are the server's, word for word", () => {
  const plans = readFileSync(
    new URL("../../web/apps/api/src/billing/plans.ts", import.meta.url),
    "utf8",
  );
  const declared = /export const TERMINAL_STATUSES[^=]*=\s*\[([^\]]*)\]/.exec(plans);
  assert.ok(declared, "TERMINAL_STATUSES is declared in billing/plans.ts");
  const server = [...declared[1].matchAll(/'([^']+)'/g)].map((m) => m[1]);
  assert.deepEqual([...ENDED_STATUSES], server);
});

test("the Plan page decides between managing and subscribing on the current subscription", () => {
  const page = readFileSync(new URL("../app/(app)/plan/page.tsx", import.meta.url), "utf8");
  assert.ok(page.includes("currentSubscription(subscription)"));
  // The panel used to branch on any row at all, so a canceled subscription
  // showed Manage and Cancel and hid every Subscribe button.
  assert.equal(/\{data\.billing\.subscription \? \(\s*<div className="grid/.test(page), false);
  assert.ok(/\{current \? \(\s*<div className="grid/.test(page));
});
