import { test } from "node:test";
import assert from "node:assert/strict";
import {
  afterSave, changedMeanwhile, fieldsOf, isSettled, savedOf, savedSentence, seenBy, typed, untouched, type Saved,
} from "./timerform.ts";

const at = (time: string, more: Partial<NonNullable<Saved>> = {}): NonNullable<Saved> =>
  ({ time, timeZone: "UTC", workflows: [], workflowFile: "antifailure.yml", ...more });
const shown = (draft: typeof untouched, saved: Saved) => ({ ...fieldsOf(saved, "UTC"), ...draft.mine });

test("ORDER opened, somebody else saves, reload: the untouched form shows what is saved", () => {
  assert.equal(shown(untouched, at("04:00")).time, "04:00");
  assert.equal(changedMeanwhile(untouched, at("04:00")), false);
});

test("ORDER opened, changed, somebody else saves, reload: this person is asked, and the change is kept", () => {
  const draft = typed(untouched, at("02:30"), { workflows: "pay" });
  assert.equal(changedMeanwhile(draft, at("02:30")), false);
  assert.equal(changedMeanwhile(draft, at("04:00")), true);
  assert.deepEqual(shown(draft, at("04:00")), { ...fieldsOf(at("04:00"), "UTC"), workflows: "pay" });
  assert.deepEqual(seenBy(draft, at("04:00")), at("02:30"), "the save says what this person saw");
  // Another change does not hide it.
  assert.equal(changedMeanwhile(typed(draft, at("04:00"), { time: "05:00" }), at("04:00")), true);
});

test("ORDER opened, somebody else saves, reload, changed: nobody is asked", () => {
  const draft = typed(untouched, at("04:00"), { time: "05:00" });
  assert.equal(changedMeanwhile(draft, at("04:00")), false);
  assert.deepEqual(seenBy(draft, at("04:00")), at("04:00"));
});

test("a timer turned on or off by somebody else is a change too", () => {
  assert.equal(changedMeanwhile(typed(untouched, null, { time: "05:00" }), at("04:00")), true);
  assert.equal(changedMeanwhile(typed(untouched, at("04:00"), { time: "05:00" }), null), true);
  assert.equal(seenBy(untouched, null), null);
});

test("every saved field counts as a change", () => {
  const draft = typed(untouched, at("02:30"), { time: "05:00" });
  for (const other of [at("02:31"), at("02:30", { timeZone: "Asia/Tokyo" }), at("02:30", { workflows: ["pay"] }),
    at("02:30", { workflowFile: "other.yml" })]) {
    assert.equal(changedMeanwhile(draft, other), true, JSON.stringify(other));
  }
});

test("a change that is saved, or typed back, is no change, and a comma that is being typed stays", () => {
  const saved = at("02:30", { workflows: ["pay"] });
  assert.equal(isSettled(typed(untouched, saved, { time: "02:30" }), saved), true);
  assert.equal(isSettled(typed(untouched, saved, { workflows: "pay," }), saved), false);
  assert.equal(isSettled(untouched, saved), false);
  // What the form proposes while there is no timer is not saved.
  assert.equal(isSettled(typed(untouched, null, { time: "02:30" }), null), false);
});

test("ORDER saved, typed while the answer is on its way: what was typed stays, and the rest is what was saved", () => {
  const sent = { ...fieldsOf(at("02:30"), "UTC"), workflows: "pay,, refund" };
  const saved = at("02:30", { workflows: ["pay", "refund"] });
  assert.deepEqual(afterSave({ mine: sent, seen: at("02:30") }, sent, saved), { mine: fieldsOf(saved, "UTC"), seen: saved });
  const more = afterSave({ mine: { ...sent, time: "05:00" }, seen: at("02:30") }, sent, saved);
  assert.deepEqual(more, { mine: { ...fieldsOf(saved, "UTC"), time: "05:00" }, seen: saved });
  assert.equal(changedMeanwhile(more, saved), false);
});

test("what is saved is said without the next run, and in one sentence", () => {
  assert.deepEqual(savedOf({ ...at("02:30"), nextAt: "2026-12-23T01:30:00Z" }), at("02:30"));
  assert.equal(savedSentence(at("04:00", { timeZone: "America/New_York" })),
    "It now runs at 04:00, America/New York, with all workflows, from antifailure.yml.");
  assert.equal(savedSentence(null), "It is now off.");
});
