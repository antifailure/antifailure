import assert from "node:assert/strict";
import test from "node:test";
import { teamResult } from "./first-result.ts";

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
