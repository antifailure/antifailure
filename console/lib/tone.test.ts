import assert from "node:assert/strict";
import { test } from "node:test";
import { runKindWord, toneFor, wordFor } from "./tone.ts";

test("a stored result reads the way the pull request comment says it", () => {
  assert.equal(wordFor("pass"), "passed");
  assert.equal(wordFor("fail"), "failed");
  assert.equal(wordFor("warn"), "warning");
});

test("a result that proves nothing keeps its own word", () => {
  // Shown as anything softer, a run that tested nothing would read as a pass.
  for (const value of ["blocked", "unverified", "flaky"]) {
    assert.equal(wordFor(value), value);
    assert.match(toneFor(value), /^(warn|fail)$/);
  }
});

test("a deleted app copy says deleted, and other states lose the underscore", () => {
  assert.equal(wordFor("torn_down"), "deleted");
  assert.equal(wordFor("tearing_down"), "being deleted");
  assert.equal(wordFor("past_due"), "past due");
});

test("a kind of run is named after what it did", () => {
  for (const kind of ["workflows", "agents", "test"]) assert.equal(runKindWord(kind), "Tasks");
  assert.equal(runKindWord("load"), "Load test");
  assert.equal(runKindWord("db_check"), "Db check");
});
