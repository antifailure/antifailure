import { test } from "node:test";
import assert from "node:assert/strict";
import { channelName, lastMessage, onClock, runResult, workflowNames, type Channel } from "./alertshapes.ts";

test("only a run that finished with a pass is shown as passed", () => {
  for (const state of ["starting", "asked", "running", "finished", "not_started", "no_report"]) {
    for (const verdict of ["pass", "fail", "flaky", "blocked", "unverified", null]) {
      const { tone } = runResult({ state, verdict });
      assert.equal(tone === "pass", state === "finished" && verdict === "pass", `${state} ${verdict}`);
    }
  }
});

test("a message that is still being tried is not shown as sent", () => {
  const channel = (state: string): Channel => ({
    id: "1", kind: "webhook", branch: null, host: "receiver.example", last4: "abcd", person: null,
    lastMessage: { state, error: null, at: "2026-12-22T02:30:00Z" },
  });
  assert.equal(lastMessage(channel("sent")).tone, "pass");
  assert.equal(lastMessage(channel("waiting")).tone, "warn");
  assert.equal(lastMessage(channel("given_up")).tone, "fail");
  assert.equal(lastMessage({ ...channel("sent"), lastMessage: null }).tone, "neutral");
  assert.equal(channelName(channel("sent")), "receiver.example, ending in abcd");
});

test("names are split on commas and lines, and each is kept once", () => {
  assert.deepEqual(workflowNames(" sign-up, pay\npay,, "), ["sign-up", "pay"]);
  assert.deepEqual(workflowNames("  "), []);
});

test("a time is shown on the clock of the timer", () => {
  assert.equal(onClock("2026-12-23T01:30:00Z", "Europe/Berlin"), "Wed, Dec 23, 02:30");
});
