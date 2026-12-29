import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { ENDED_STATUSES, currentSubscription, planLimit, planPriceNote } from "./subscription.ts";

const monthly = { amount: 50000, currency: "usd", interval: "month", intervalCount: 1 } as const;

test("a monthly price leaves out empty cents and keeps real ones", () => {
  assert.equal(planPriceNote(monthly), "$500 a month for the whole organization.");
  assert.equal(planPriceNote({ ...monthly, amount: 1250 }), "$12.50 a month for the whole organization.");
});

test("a year and three months each show the full amount for the period", () => {
  assert.equal(planPriceNote({ ...monthly, interval: "year" }), "$500 a year for the whole organization.");
  assert.equal(planPriceNote({ ...monthly, intervalCount: 3 }), "$500 every 3 months for the whole organization.");
});

test("Stripe sends yen in whole units", () => {
  assert.equal(planPriceNote({ ...monthly, currency: "jpy" }), "¥50,000 a month for the whole organization.");
});

test("a missing or unreadable quote leaves the price to Stripe", () => {
  const fallback = "Stripe shows the price before you pay.";
  assert.equal(planPriceNote(undefined), fallback);
  assert.equal(planPriceNote({ ...monthly, currency: "?" }), fallback);
  assert.equal(planPriceNote({ ...monthly, intervalCount: 0 }), fallback);
});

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

test("a refusal by the plan offers the plans, and another refusal does not", () => {
  // The sentences are the server's, from entitlements.ts, whose tests hold the words.
  for (const said of [
    "This organization is holding 3 of 3 app copies on the free plan. Delete one, or change the plan. Nothing that already exists was removed.",
    "Lower runtime.ttl in antifailure.yaml, or ask an owner of this organization to change the plan. Nothing was created and nothing was removed.",
    "Withdraw an invitation, remove a member, or change the plan. Nobody was removed.",
  ]) assert.equal(planLimit(said), true, said);
  assert.equal(planLimit("GitHub did not answer. Try again."), false);
  assert.equal(planLimit(null), false);
});
