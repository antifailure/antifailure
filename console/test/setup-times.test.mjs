import assert from "node:assert/strict";
import test from "node:test";
import { summarize } from "./setup-times.mjs";

const attempt = { result: 600, explained: 600, helpAt: null };
const onboarding = () => Array.from({ length: 10 }, (_, i) => ({
  participant: String(i), group: "onboarding", accessWait: 10, hosted: { ...attempt },
}));
const setup = (handsOn = 50) => Array.from({ length: 10 }, (_, i) => ({
  participant: String(i), group: "setup", comparable: true, first: i < 5 ? "hosted" : "selfManaged",
  hosted: { handsOn, result: 900, helpAt: null },
  selfManaged: { handsOn: 1000, result: 1200, helpAt: null },
}));

test("seeing a verified result and explaining it are separate ten-minute decisions", () => {
  const rows = onboarding();
  rows[0].hosted = { ...attempt, result: 601, explained: 601 };
  rows[1].hosted.helpAt = 600;
  rows[2].hosted.explained = null;
  let report = summarize(rows);
  assert.equal(report.resultsUnaidedWithinTenMinutes, 8);
  assert.equal(report.explainedUnaidedWithinTenMinutes, 7);
  assert.equal(report.metEightOfTen, true);
  assert.equal(report.metExplanationEightOfTen, false);
  rows[2].hosted.explained = 600;
  assert.equal(summarize(rows).metExplanationEightOfTen, true);
  rows[2].hosted = { ...attempt, result: null, explained: null };
  report = summarize(rows);
  assert.equal(report.metEightOfTen, false);
  assert.equal(report.unfinishedHosted, 1);
});

test("a self-managed-first participant cannot supply the eighth onboarding success", () => {
  const rows = onboarding();
  rows[8].hosted.helpAt = 0;
  rows[9].hosted.helpAt = 0;
  rows[7].first = "hosted";
  assert.equal(summarize(rows).metEightOfTen, true);
  rows[7].first = "selfManaged";
  assert.throws(() => summarize(rows), /row 8/);
  rows[7].selfManaged = null;
  assert.throws(() => summarize(rows), /row 8/);
  assert.equal(summarize(setup()).eligiblePairs, 10);
});

test("a hint after the result only disqualifies the explanation; pending access stays separate", () => {
  const rows = onboarding();
  rows[0].hosted = { result: 590, helpAt: 595, explained: 600 };
  rows[1].hosted = null;
  rows[1].accessWait = 9999;
  const report = summarize(rows);
  assert.equal(report.resultsUnaidedWithinTenMinutes, 9);
  assert.equal(report.explainedUnaidedWithinTenMinutes, 8);
  assert.equal(report.waitingForAccess, 1);
  assert.equal(report.medianAccessWaitSeconds, 10);
  assert.equal(report.medianFirstResultSeconds, 600);
  assert.equal(report.metEightOfTen, null);
  assert.equal(report.metExplanationEightOfTen, null);
});

test("one helped pair and nine unfinished attempts cannot earn either target", () => {
  const rows = setup();
  rows[0].hosted.helpAt = 1;
  for (const row of rows.slice(1)) row.selfManaged.result = null;
  const report = summarize(rows);
  assert.equal(report.completedPairs, 1);
  assert.equal(report.eligiblePairs, 0);
  assert.equal(report.hosted.helped, 1);
  assert.equal(report.selfManaged.unfinished, 9);
  assert.equal(report.reductionPercent, 95);
  assert.equal(report.descriptiveOnly, true);
  assert.equal(report.metBrief, null);
  assert.equal(report.metChecklist, null);
});

test("people who never start stay on the roster without an invented order", () => {
  const rows = setup();
  rows[0] = { participant: "0", group: "setup", comparable: false, hosted: null, selfManaged: null };
  for (const first of [undefined, null]) {
    rows[0].first = first;
    const report = summarize(rows);
    assert.equal(report.neitherStarted, 1);
    assert.equal(report.hostedFirst, 4);
    assert.equal(report.selfManagedFirst, 5);
    assert.equal(report.unpaired, 1);
    assert.equal(report.metChecklist, null);
    assert.equal(report.metBrief, null);
  }
  rows[0].first = "hosted";
  assert.throws(() => summarize(rows));
});

test("only ten matched unaided pairs in balanced order can qualify", () => {
  for (const change of [
    (rows) => rows.pop(),
    (rows) => { rows[0].first = "selfManaged"; },
    (rows) => { rows[0].hosted.helpAt = 900; },
    (rows) => { rows[0].selfManaged.helpAt = 1200; },
    (rows) => { rows[5].hosted = null; },
    (rows) => { rows[0].selfManaged = null; },
    (rows) => { rows[0].hosted.handsOn = 0; },
    (rows) => { rows[0].selfManaged.handsOn = 0; },
    (rows) => { rows[0].comparable = false; },
  ]) {
    const rows = setup();
    change(rows);
    assert.equal(summarize(rows).metBrief, null);
    assert.equal(summarize(rows).metChecklist, null);
  }
  const rows = setup();
  for (const row of rows) row.selfManaged.handsOn = 0;
  assert.equal(summarize(rows).reductionPercent, null);
});

test("compare unrounded paired medians at 95% and 30%", () => {
  for (const [seconds, brief, checklist] of [[50,true,true],[51,true,false],[700,true,false],[701,false,false]]) {
    const rows = setup(seconds);
    rows[0].hosted.helpAt = 901;
    const report = summarize(rows);
    assert.equal(report.metBrief, brief);
    assert.equal(report.metChecklist, checklist);
  }
  const rows = setup();
  rows[0].hosted.handsOn = 100;
  rows[1].hosted.handsOn = 60;
  rows[2].hosted.result = null;
  rows[3].selfManaged.result = null;
  assert.equal(summarize(rows.slice(0, 4)).reductionPercent, 92);
});

test("reject duplicates, pooled groups, missing help records and impossible observations", () => {
  const [a, b] = onboarding();
  assert.throws(() => summarize([a, a]));
  assert.throws(() => summarize([...onboarding(), { ...a, participant: "extra" }]));
  assert.throws(() => summarize([b, setup()[0]]));
  assert.throws(() => summarize([{ ...a, hosted: { ...attempt, explained: 599 } }]));
  assert.throws(() => summarize([{ ...a, hosted: { ...attempt, helpAt: -1 } }]));
  const rows = setup();
  delete rows[0].selfManaged.helpAt;
  assert.throws(() => summarize(rows));
  assert.equal(summarize([]).metChecklist, null);
});
