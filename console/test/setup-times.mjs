// Local observer notes only. See setup-times.md for the timing rules.
import { readFileSync } from "node:fs";

function median(values) {
  if (!values.length) return null;
  const sorted = [...values].sort((a, b) => a - b);
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 ? sorted[mid] : (sorted[mid - 1] + sorted[mid]) / 2;
}

function seconds(n) {
  return Number.isFinite(n) && n >= 0;
}

function validAttempt(a, setup) {
  return a === null || (a && (a.helpAt === null || seconds(a.helpAt)) &&
    (a.result === null || seconds(a.result)) &&
    (!setup || (seconds(a.handsOn) && (a.result === null || a.handsOn <= a.result))));
}

function unaided(attempt, time) {
  return time !== null && (attempt.helpAt === null || attempt.helpAt > time);
}

function validRow(row) {
  const { group, hosted, selfManaged } = row;
  if (group === "setup") {
    if (!validAttempt(hosted, true) || !validAttempt(selfManaged, true) ||
        typeof row.comparable !== "boolean") return false;
    if (!hosted && !selfManaged) return row.first == null;
    return row.first === "hosted" ? !!hosted : row.first === "selfManaged" && !!selfManaged;
  }
  if (group !== "onboarding" || (row.first !== undefined && row.first !== "hosted") ||
      !seconds(row.accessWait) || selfManaged != null ||
      !validAttempt(hosted, false)) return false;
  return hosted === null || hosted.explained === null ||
    (seconds(hosted.explained) && hosted.result !== null && hosted.explained >= hosted.result);
}

function onboarding(rows) {
  const signed = rows.filter((row) => row.hosted);
  const results = signed.filter(({ hosted }) => hosted.result !== null);
  const within = (field) => signed.filter(({ hosted }) =>
    unaided(hosted, hosted[field]) && hosted[field] <= 600).length;
  const seen = within("result");
  const explained = within("explained");
  return {
    signedIn: signed.length, waitingForAccess: rows.length - signed.length,
    medianAccessWaitSeconds: median(signed.map((row) => row.accessWait)),
    medianFirstResultSeconds: median(results.map((row) => row.hosted.result)),
    unfinishedHosted: signed.length - results.length,
    resultsUnaidedWithinTenMinutes: seen, explainedUnaidedWithinTenMinutes: explained,
    metEightOfTen: signed.length === 10 ? seen >= 8 : null,
    metExplanationEightOfTen: signed.length === 10 ? explained >= 8 : null,
  };
}

function setupTimes(rows) {
  const pairs = rows.filter(({ hosted, selfManaged }) =>
    hosted && hosted.result !== null && selfManaged && selfManaged.result !== null);
  const eligible = pairs.filter(({ hosted, selfManaged, comparable }) =>
    comparable && hosted.handsOn > 0 && selfManaged.handsOn > 0 &&
    unaided(hosted, hosted.result) && unaided(selfManaged, selfManaged.result));
  const hostedFirst = rows.filter((row) => row.first === "hosted").length;
  const ready = eligible.length === 10 && hostedFirst === 5;
  const hosted = median(pairs.map((row) => row.hosted.handsOn));
  const self = median(pairs.map((row) => row.selfManaged.handsOn));
  const counts = (arm) => ({
    notStarted: rows.filter((row) => !row[arm]).length,
    unfinished: rows.filter((row) => row[arm]?.result === null).length,
    helped: rows.filter((row) => {
      const a = row[arm];
      return a && a.helpAt !== null && (a.result === null || a.helpAt <= a.result);
    }).length,
  });
  return {
    hosted: counts("hosted"), selfManaged: counts("selfManaged"),
    hostedFirst, selfManagedFirst: rows.filter((row) => row.first === "selfManaged").length,
    neitherStarted: rows.filter((row) => !row.hosted && !row.selfManaged).length,
    completedPairs: pairs.length, unpaired: rows.length - pairs.length,
    eligiblePairs: eligible.length, descriptiveOnly: !ready,
    hostedMedianHandsOnSeconds: hosted, selfManagedMedianHandsOnSeconds: self,
    reductionPercent: self ? 100 * (self - hosted) / self : null,
    metBrief: ready ? hosted * 100 <= self * 70 : null,
    metChecklist: ready ? hosted * 100 <= self * 5 : null,
  };
}

export function summarize(rows) {
  if (!Array.isArray(rows) || rows.length > 10) throw new Error("Use one fixed group of ten");
  const group = rows[0]?.group;
  const setup = group === "setup";
  const seen = new Set();
  for (const [index, row] of rows.entries()) {
    const participant = row?.participant;
    if (typeof participant !== "string" || !participant.trim() || seen.has(participant.trim()) ||
        row.group !== group || !validRow(row)) {
      throw new Error(`Invalid or duplicate trial at row ${index + 1}`);
    }
    seen.add(participant.trim());
  }
  if (!rows.length) return { metEightOfTen: null, metExplanationEightOfTen: null, metBrief: null, metChecklist: null };
  return { group, participants: rows.length, ...(setup ? setupTimes(rows) : onboarding(rows)) };
}

if (import.meta.main) console.log(JSON.stringify(summarize(JSON.parse(readFileSync(0, "utf8"))), null, 2));
