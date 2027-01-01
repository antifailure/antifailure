import assert from "node:assert/strict";
import test from "node:test";
import { summarize } from "./setup-times.mjs";

const trial = {
  participant: "a", accessWait: 900,
  hosted: { handsOn: 5, result: 60, explained: 600, helped: false },
  selfManaged: { handsOn: 100, result: 200 },
};

test("count explanations, not clicks, and keep access waits separate", () => {
  const rows = Array.from({ length: 10 }, (_, i) => ({
    ...trial, participant: String(i),
    hosted: { ...trial.hosted, helped: i === 8, explained: i === 9 ? 601 : 600 },
  }));
  const report = summarize([...rows, { ...trial, hosted: null }]);
  assert.equal(report.explainedUnaidedWithinTenMinutes, 8);
  assert.equal(report.metEightOfTen, true);
  assert.equal(report.medianFirstResultSeconds, 60);
  assert.equal(report.medianAccessWaitSeconds, 900);
  assert.equal(report.waitingForAccess, 1);
  assert.equal(report.metChecklist, true);
});

test("only completed pairs enter the medians, but a dropout still counts", () => {
  const report = summarize([
    trial,
    { ...trial, participant: "b", hosted: { ...trial.hosted, handsOn: 55 } },
    { ...trial, participant: "c", hosted: { ...trial.hosted, result: null, explained: null },
      selfManaged: { handsOn: 500, result: 600 } },
    { ...trial, participant: "d", selfManaged: { handsOn: 4, result: null } },
  ]);
  assert.equal(report.unfinishedHosted, 1);
  assert.equal(report.unfinishedSelfManaged, 1);
  assert.equal(report.completedPairs, 2);
  assert.equal(report.metEightOfTen, null);
  assert.equal(report.reductionPercent, 70);
  assert.equal(report.metBrief, true);
  assert.equal(report.metChecklist, false);
});

test("missing baseline is not a win, and impossible observations are rejected", () => {
  assert.equal(summarize([]).metChecklist, null);
  assert.equal(summarize([{ ...trial, selfManaged: { handsOn: 0, result: 1 } }]).reductionPercent, null);
  assert.throws(() => summarize([trial, trial]));
  assert.throws(() => summarize([{ ...trial, hosted: { ...trial.hosted, explained: 59 } }]));
});
