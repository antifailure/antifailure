import assert from "node:assert/strict";
import { test } from "node:test";
import { answerLine, countWord, earlierFailures, filtersOf, pageOf, recordOf } from "./changeshapes.ts";

const pr = { id: "test", repository: "test/app", number: "12", headSha: "new", broke: "2", notChecked: "3" };
const old = { headSha: "old", state: "passed", facts: null, markdown: "Old report" };

test("a new head never inherits a previous pass", () => {
  const record = recordOf({ pullRequest: pr, commits: [null, old] });
  assert.ok(record);
  assert.equal(record.current, undefined);
  assert.equal(record.earlier[0].markdown, "Old report");
  for (const [answer, state] of [
    ["could_not_tell", "passed"], ["not_ready", "passed"], ["ready", "blocked"],
    ["ready", "unverified"], ["future", "passed"], ["", ""],
  ]) assert.notEqual(answerLine(answer, state).tone, "pass");
  assert.equal(answerLine("", "passed", 1).tone, "warn");
  assert.equal(answerLine("ready", "passed").word, "Ready to merge");
});

test("bad elements leave the other checks, gaps and failures visible", () => {
  const facts = {
    answer: "could_not_tell", data: { source: "copy", copy: "test", masking: "not_read", rowsSampled: "16" },
    ran: [null, { name: "Buy", result: "future" }],
    broke: [false, { title: "Balance", level: "fail", count: "4" }],
    notChecked: [{}, { what: "Masking", reason: "Offline" }],
  };
  const record = recordOf({ pullRequest: pr, commits: [old, null, { headSha: "new", facts }] });
  const run = record?.current?.facts;
  assert.ok(run);
  assert.equal(run.cut, true);
  assert.equal(run.ran[0].result, "none");
  assert.equal(run.broke[0].count, 4);
  assert.equal(run.notChecked[0].reason, "Offline");
  assert.equal(run.rows, 16);
  assert.equal(run.masking, "Masking was not checked");
  assert.equal(record?.earlier.length, 1);
});

test("older problems are read apart from what broke, and a bad one marks the record", () => {
  const facts = { ran: [], notChecked: [], broke: [{ title: "Buy", level: "fail" }], older: [{ title: "No label", count: "2" }] };
  const read = (older: unknown[]) =>
    recordOf({ pullRequest: pr, commits: [{ headSha: "new", facts: { ...facts, older } }] })?.current?.facts;
  assert.deepEqual(read(facts.older)?.older, [{ title: "No label", count: 2 }]);
  assert.equal(read(facts.older)?.broke.length, 1);
  assert.equal(read(facts.older)?.cut, false);
  assert.equal(read([null, ...facts.older])?.older.length, 1);
  assert.equal(read([null, ...facts.older])?.cut, true);
});

test("cut survives an otherwise valid preview and only list filters travel in the URL", () => {
  const facts = { cut: true, ran: [], broke: [], notChecked: [], data: {} };
  const latest = { pullRequest: pr, commits: [{ headSha: "new", facts }] };
  const preview = pageOf({ entitled: false, total: "12", latest });
  assert.ok(preview && !preview.entitled);
  assert.equal(preview.total, 12);
  assert.equal(preview.latest?.current?.facts?.cut, true);
  const list = pageOf({ entitled: true, rows: [null, pr], next: "marker" });
  assert.ok(list?.entitled);
  assert.equal(list.rows[0].broke, 2);
  assert.equal(list.rows[0].notChecked, 3);
  assert.equal(list.next, "marker");
  const query = "q=%2312&repository=test%2Fapp&result=failed&state=open";
  assert.equal(filtersOf(new URLSearchParams(query + "&cursor=stale")), query);
});

test("failure tests keep an inconclusive result", () => {
  const facts = { ran: [{ kind: "fault", name: "Restart", result: "none" }] };
  const change = recordOf({ pullRequest: pr, commits: [{ headSha: "new", facts }] });
  assert.deepEqual(change?.current?.facts?.ran, [{ name: "Restart", kind: "Failure test", result: "none" }]);
});

test("a count that is missing says whether it is still to come", () => {
  assert.equal(countWord(0, "queued"), "0");
  assert.equal(countWord(null, "queued"), "Not yet");
  assert.equal(countWord(null, "running"), "Not yet");
  assert.equal(countWord(null, "passed"), "Unknown");
  assert.deepEqual([0, 1, 2].map(earlierFailures), ["", "1 earlier commit failed its checks", "2 earlier commits failed their checks"]);
});
