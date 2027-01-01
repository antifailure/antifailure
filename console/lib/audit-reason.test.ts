import { test } from "node:test";
import assert from "node:assert/strict";
import { auditReason, scheduledSupportEnd } from "./audit-reason.ts";

test("support access explains the start, customer-visible reason and end", () => {
  const detail = { reason: "Check a missing report", githubLogin: "lee", minutes: 30 };
  assert.equal(
    auditReason(detail, "admin", "impersonation.started", "user-1"),
    "Antifailure support signed in as lee. Reason: Check a missing report",
  );
  assert.equal(auditReason(detail, "admin", "impersonation.ended"), "Antifailure support signed out of lee’s account. Changes made during the session remain.");
  assert.equal(auditReason(detail, "admin", "other"), null);
  assert.equal(auditReason(detail, "api", "impersonation.started"), null);
});

test("support records fall back to the affected member ID without a usable login", () => {
  for (const githubLogin of [null, " ", 42]) {
    assert.equal(auditReason({ githubLogin }, "admin", "impersonation.started", "user-1"),
      "Antifailure support signed in as the member with ID user-1.");
    assert.match(auditReason({ githubLogin }, "admin", "impersonation.ended", "user-1")!, /account for member ID user-1\./);
  }
});

test("only support starts show a scheduled end, never an inferred sign-out", () => {
  const endsAt = "2027-01-01T11:30:00.000Z";
  const start = { origin: "admin", action: "impersonation.started", detail: { endsAt } };
  const expected = { iso: endsAt, label: "2027-01-01 11:30 UTC" };
  assert.deepEqual(scheduledSupportEnd(start), expected);
  assert.deepEqual(scheduledSupportEnd({ ...start, detail: { endsAt: "2027-01-02T00:30:00+13:00" } }), expected);
  assert.equal(scheduledSupportEnd({ ...start, action: "impersonation.ended" }), null);
  assert.equal(scheduledSupportEnd({ ...start, origin: "api" }), null);
  for (const detail of [null, {}, { endsAt: "bad" }, { endsAt: 7 }, { endsAt: "2027-01-01T11:30:00" }]) {
    assert.equal(scheduledSupportEnd({ ...start, detail }), null);
  }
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
