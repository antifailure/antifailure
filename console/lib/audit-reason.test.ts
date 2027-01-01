import { test } from "node:test";
import assert from "node:assert/strict";
import { auditReason } from "./audit-reason.ts";

test("support access explains the start, customer-visible reason and end", () => {
  const detail = { reason: "Check a missing report", minutes: 30 };
  assert.equal(
    auditReason(detail, "admin", "impersonation.started"),
    "Antifailure support signed in as this user. Reason: Check a missing report",
  );
  assert.equal(auditReason(detail, "admin", "impersonation.ended"), "Antifailure support ended the session.");
  assert.equal(auditReason(detail, "admin", "other"), null);
  assert.equal(auditReason(detail, "api", "impersonation.started"), null);
});

test("a missing or malformed reason does not hide the support notice", () => {
  for (const detail of [null, {}, { reason: " " }, { reason: {} }]) {
    assert.equal(auditReason(detail, "admin", "impersonation.started"), "Antifailure support signed in as this user.");
  }
});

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
