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

function validAttempt(a) {
  return a === null || (a && seconds(a.handsOn) &&
    (a.result === null || (seconds(a.result) && a.handsOn <= a.result)));
}

export function summarize(trials) {
  const seen = new Set();
  const waits = [], results = [], hostedTimes = [], selfTimes = [];
  let signedIn = 0, explained = 0, unfinishedSelf = 0;
  for (const [index, row] of trials.entries()) {
    const { participant, accessWait, hosted, selfManaged } = row;
    if (typeof participant !== "string" || !participant.trim() || seen.has(participant.trim()) ||
        !seconds(accessWait) || !validAttempt(hosted) || !validAttempt(selfManaged) ||
        (hosted && (typeof hosted.helped !== "boolean" ||
          (hosted.explained !== null && (!seconds(hosted.explained) ||
            hosted.result === null || hosted.explained < hosted.result))))) {
      throw new Error(`Invalid or duplicate trial at row ${index + 1}`);
    }
    seen.add(participant.trim());
    if (hosted) {
      signedIn++;
      waits.push(accessWait);
      if (hosted.result !== null) results.push(hosted.result);
      if (!hosted.helped && hosted.explained !== null && hosted.explained <= 600) explained++;
    }
    if (selfManaged && selfManaged.result === null) unfinishedSelf++;
    if (hosted && hosted.result !== null && selfManaged && selfManaged.result !== null) {
      hostedTimes.push(hosted.handsOn);
      selfTimes.push(selfManaged.handsOn);
    }
  }
  const hostedMedian = median(hostedTimes);
  const selfMedian = median(selfTimes);
  const reduction = selfMedian ? 100 * (selfMedian - hostedMedian) / selfMedian : null;
  return {
    signedIn, waitingForAccess: trials.length - signedIn, medianAccessWaitSeconds: median(waits),
    medianFirstResultSeconds: median(results), explainedUnaidedWithinTenMinutes: explained,
    metEightOfTen: signedIn < 10 ? null : explained / signedIn >= 0.8,
    unfinishedHosted: signedIn - results.length, unfinishedSelfManaged: unfinishedSelf,
    selfManagedNotStarted: trials.filter((t) => !t.selfManaged).length,
    completedPairs: hostedTimes.length, unpaired: trials.length - hostedTimes.length,
    hostedMedianHandsOnSeconds: hostedMedian, selfManagedMedianHandsOnSeconds: selfMedian,
    reductionPercent: reduction,
    metBrief: reduction === null ? null : reduction >= 30,
    metChecklist: reduction === null ? null : reduction >= 95,
  };
}

if (import.meta.main) console.log(JSON.stringify(summarize(JSON.parse(readFileSync(0, "utf8"))), null, 2));
