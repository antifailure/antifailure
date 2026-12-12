import test from "node:test";
import assert from "node:assert/strict";
import { parseCommitMessage } from "../lib/changelog";

test("parseCommitMessage: subject only yields the headline and no blocks", () => {
  const { headline, blocks } = parseCommitMessage("Add the sign-in route", "");
  assert.equal(blocks.length, 0);
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route" }]);
});

test("parseCommitMessage: subject plus paragraphs", () => {
  const { headline, blocks } = parseCommitMessage(
    "Add the sign-in route",
    "First paragraph.\n\nSecond paragraph.",
  );
  assert.deepEqual(headline, [{ kind: "text", text: "Add the sign-in route" }]);
  assert.equal(blocks.length, 2);
  assert.equal(blocks[0].kind, "p");
  assert.deepEqual(blocks[0].spans, [{ kind: "text", text: "First paragraph." }]);
  assert.equal(blocks[1].kind, "p");
  assert.deepEqual(blocks[1].spans, [{ kind: "text", text: "Second paragraph." }]);
});

test("parseCommitMessage: a bullet-list paragraph becomes a ul with items", () => {
  const { blocks } = parseCommitMessage("Add the sign-in route", "- one\n- two");
  assert.equal(blocks.length, 1);
  assert.equal(blocks[0].kind, "ul");
  assert.deepEqual(blocks[0].items, [
    [{ kind: "text", text: "one" }],
    [{ kind: "text", text: "two" }],
  ]);
});

test("parseCommitMessage: trailer lines are removed and nothing else", () => {
  const { blocks } = parseCommitMessage(
    "Add the sign-in route",
    "The body.\n\nSigned-off-by: Vir <vir@example.com>\nCo-Authored-By: someone <some@example.com>\nReviewed-by: Vir\nChangelog-None: true\nOther: kept",
  );
  assert.deepEqual(blocks, [
    { kind: "p", spans: [{ kind: "text", text: "The body." }] },
    { kind: "p", spans: [{ kind: "text", text: "Other: kept" }] },
  ]);
});

test("parseCommitMessage: inline code in subject becomes a code span", () => {
  const { headline } = parseCommitMessage("Fix the `widget` bug", "");
  assert.deepEqual(headline, [
    { kind: "text", text: "Fix the " },
    { kind: "code", text: "widget" },
    { kind: "text", text: " bug" },
  ]);
});

test("parseCommitMessage: empty or whitespace-only body gives no blocks", () => {
  const { blocks } = parseCommitMessage("Add the sign-in route", "\n\n   ");
  assert.equal(blocks.length, 0);
});
