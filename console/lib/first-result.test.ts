import assert from "node:assert/strict";
import test from "node:test";
import { failureText, setupResults, teamResult } from "./first-result.ts";

test("name the failing task once without losing the reason", () => {
  const format = (summary: string | null) => failureText({ workflow: "checkout", value: "fail", summary });
  assert.equal(format(" Checkout failed: blank receipt. "), "Checkout failed: blank receipt.");
  assert.equal(format("Blank receipt."), "checkout: Blank receipt.");
  assert.equal(format("CheckoutSession was empty."), "checkout: CheckoutSession was empty.");
  assert.equal(format(null), "checkout failed.");
});

const run = {
  id: "one", repository: "team/shop", branch: "checkout", pull_request: 7,
  state: "complete", failing: "0", proved: "1",
};

test("show the most recent actual failure and link to that run, not just a PR number", () => {
  const broken = { ...run, id: "two", failing: "1", state: "failed" };
  assert.deepEqual(teamResult([run, broken, { ...broken, id: "three" }]), {
    run: broken, failed: true, label: "team/shop #7", href: "/runs?run=two",
  });
});

test("no evidence from setup errors, unfinished checks or blocked tasks", () => {
  assert.equal(teamResult([]), null);
  assert.equal(teamResult([
    { ...run, state: "failed", proved: "0" },
    { ...run, proved: "0" },
    { ...run, state: "running", failing: "1" },
    { ...run, state: "cancelled", failing: "1" },
  ]), null);
});

test("a conclusive check without a failure is still a result", () => {
  const result = teamResult([{ ...run, pull_request: null }]);
  assert.equal(result?.failed, false);
  assert.equal(result?.label, "team/shop · checkout");
});

test("follow queued #42 through completion, keeping #41 below it", () => {
  const old = { ...run, pull_request: 41 };
  const queued = { ...run, id: "current", pull_request: 42, state: "queued", proved: "0" };
  const first = setupResults([queued, old], null);
  assert.equal(first.result, null);
  assert.equal(first.watched?.label, "team/shop #42");
  assert.equal(first.older?.label, "team/shop #41");
  const id = first.watched!.id;
  const other = { ...run, id: "another", failing: "1" };
  const next = setupResults([other, { ...queued, state: "running" }, old], id);
  assert.equal(next.watched?.state, "running");
  assert.equal(next.result, null);
  for (const failing of ["0", "1"]) {
    const done = { ...queued, state: "complete", proved: "1", failing };
    const final = setupResults([other, done, old], id);
    assert.equal(final.result?.href, "/runs?run=current");
    assert.equal(final.result?.failed, failing === "1");
  }
  const stopped = setupResults([{ ...queued, state: "failed" }, old], id);
  assert.equal(stopped.result, null);
  assert.equal(stopped.watched?.id, id);
  assert.equal(stopped.older?.run.id, old.id);
});

test("a stopped check can be retried even if the retry finishes between polls", () => {
  const stopped = { ...run, state: "failed", proved: "0" };
  const retry = { ...run, id: "retry" };
  const next = setupResults([{ ...retry, state: "queued" }, stopped], stopped.id);
  assert.equal(next.watched?.id, retry.id);
  assert.equal(next.result, null);
  assert.equal(setupResults([retry, stopped], stopped.id).result?.run.id, retry.id);
  assert.equal(setupResults([run], stopped.id).result?.run.id, stopped.id);
});
