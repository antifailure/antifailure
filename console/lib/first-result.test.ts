import assert from "node:assert/strict";
import test from "node:test";
import { failureText, setupResults, setupRunId, setupRunUrl, teamResult } from "./first-result.ts";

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

test("reloading setup keeps passing retry #304 above earlier failure #202", () => {
  const old = { ...run, pull_request: 202, failing: "1" };
  const retry = { ...run, id: "00000000-0000-4000-8000-000000000304", pull_request: 304 };
  const queued = setupResults([{ ...retry, state: "queued" }, old], null);
  for (const path of ["/start", "/start?installation_id=1023162921"]) {
    const original = "https://example.org" + path;
    const saved = setupRunUrl(original, queued.watched!.id);
    assert.equal(setupRunUrl(saved, null), original);
    const reloaded = setupResults([retry, old], setupRunId(saved));
    assert.equal(reloaded.result?.run.pull_request, 304);
    assert.equal(reloaded.result?.failed, false);
    assert.equal(reloaded.older?.run.pull_request, 202);
    assert.equal(reloaded.older?.href, "/runs?run=one");
    assert.equal(setupRunId(original), null);
    assert.equal(setupRunId(setupRunUrl(original, "not-a-run")), null);
  }
});

test("a stopped check links to the team's first failure while waiting for its own retry", () => {
  const stopped = { ...run, state: "failed", proved: "0" };
  const failure = { ...run, id: "other", pull_request: 8, failing: "1" };
  const setup = setupResults([failure, stopped], stopped.id);
  assert.equal(setup.watched?.id, stopped.id);
  assert.equal(setup.result, null);
  assert.equal(setup.older, null);
  assert.equal(setup.other?.href, "/runs?run=other");
  assert.equal(setup.other?.failed, true);
});

test("an inconclusive retry and another PR cannot replace a saved failure", () => {
  const failure = { ...run, failing: "1" };
  const stopped = { ...run, id: "stopped", state: "failed", proved: "0" };
  const other = { ...run, id: "other", pull_request: 8 };
  const runs = [other, stopped, failure];
  assert.equal(setupResults(runs, failure.id).result?.run.id, failure.id);
  const watching = setupResults(runs, stopped.id);
  assert.equal(watching.watched?.id, stopped.id);
  assert.equal(watching.older?.run.id, failure.id);
});

test("a new push to the saved PR takes priority over its previous pass", () => {
  const queued = { ...run, id: "push", state: "queued", proved: "0" };
  const unrelated = { ...queued, id: "other", repository: "team/other" };
  const restored = setupResults([unrelated, queued, run], run.id);
  assert.equal(restored.watched?.id, queued.id);
  assert.equal(restored.result, null);
  assert.equal(restored.older?.run.id, run.id);
  assert.equal(setupResults([unrelated, run], run.id).result?.run.id, run.id);
});

test("Orders setup identifies the review job even when a newer comparison passes", () => {
  const review = { ...run, repository: "acme/orders", branch: "review", pull_request: null,
    id: "c2ef55b4-ba02-55ae-a948-1a3cff0d7a96", failing: "1" };
  const comparison = { ...review, id: "46b69a03-9b14-569d-95ea-622ba928f768",
    branch: "review (side-effect baseline)", failing: "0" };
  for (const state of ["running", "complete"]) {
    const runs = [{ ...comparison, state }, review];
    for (const id of [null, review.id, comparison.id]) {
      const selected = setupResults(runs, id);
      assert.equal(selected.result?.href, "/runs?run=" + review.id);
      assert.equal(selected.result?.label, "acme/orders · review");
      assert.equal(selected.result?.failed, true);
    }
  }
  assert.equal(setupResults([comparison], null).result, null);
  const pass = { ...review, failing: "0" };
  assert.equal(setupResults([comparison, pass], null).result?.run.id, review.id);
  const oracle = { ...comparison, branch: "review (oracle baseline)", pull_request: 42 };
  const queued = { ...review, pull_request: 42, state: "queued" };
  assert.equal(setupResults([oracle, queued], queued.id).watched?.id, review.id);
});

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
