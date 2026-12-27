import { test } from "node:test";
import assert from "node:assert/strict";
import { channelName, lastMessage, onClock, refusedFields, runNote, runResult, workflowNames, type Channel } from "./alertshapes.ts";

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

test("a job that began and went silent is not told to mend its permission", () => {
  const silent = { state: "no_report", verdict: null, detail: null };
  assert.match(runNote({ ...silent, started: false }), /id-token: write/);
  assert.doesNotMatch(runNote({ ...silent, started: true }), /id-token/);
  assert.match(runNote({ ...silent, started: true }), /went silent/);
});

// What the server answers for a value of the wrong shape: the list of its
// findings, as text.
const refusal = (...paths: (string | number)[][]): string =>
  JSON.stringify(paths.map((path) => ({
    origin: "string", code: "invalid_format", format: "regex", pattern: "/^[A-Za-z0-9._-]+\\.ya?ml$/", path,
    message: "a workflow file name, such as antifailure.yml",
  })), null, 2);

test("a refused value is told beside its field, in words", () => {
  assert.deepEqual(refusedFields(refusal(["workflowFile"], ["time"])), {
    workflowFile: "Enter the name of the file alone, such as antifailure.yml, without its folder.",
    time: "Enter a time, such as 02:30.",
  });
  assert.deepEqual(refusedFields(refusal(["workflows"])), { workflows: "Name 50 workflows at most, or leave it empty for all." });
  assert.deepEqual(refusedFields(refusal(["workflows", 1])), {
    workflows: "Name 2 is too long. A name has 200 characters at most.",
  });
  for (const field of ["timeZone", "address", "userId", "branch"]) {
    assert.match(refusedFields(refusal([field]))![field]!, /^(Enter|Choose) /, field);
  }
});

test("a finding about no field of the form is still a sentence", () => {
  for (const text of [refusal(["repository"]), refusal([]), "[null]", '[{"path":["constructor"]}]']) {
    const said = refusedFields(text);
    assert.deepEqual(Object.keys(said!), ["form"], text);
    assert.doesNotMatch(said!.form!, /[[{]/);
  }
});

test("a message that is a sentence already is left as it is", () => {
  for (const text of ["This address already gets the results of this branch.", "12", '{"a":1}', ""]) {
    assert.equal(refusedFields(text), null);
  }
});
