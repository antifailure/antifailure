import { test } from "node:test";
import assert from "node:assert/strict";
import { auditReason } from "./audit-reason.ts";

test("an entry that left its earlier account says why", () => {
  assert.equal(
    auditReason({ account: "new", earlierAccountLeft: "the entry never had an externalId" }),
    "New account: the entry never had an externalId",
  );
});

test("any other detail says nothing, whatever its shape", () => {
  for (const detail of [null, undefined, "text", 3, [], {}, { earlierAccountLeft: null }, { earlierAccountLeft: "" }, { earlierAccountLeft: {} }]) {
    assert.equal(auditReason(detail), null);
  }
});
