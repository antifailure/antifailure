/**
 * The tenant runs page's two vocabularies, and the question the page could not
 * answer about either of them.
 *
 * WHY THIS IS A SEPARATE FILE FROM loadshapes.ts, which already holds a
 * `RunState` and a verdict vocabulary. Because they are DIFFERENT Postgres
 * types and the console has already been bitten three times by treating one
 * vocabulary as another. `web/packages/db/migrations/0001_init.sql:230` declares
 *
 *   CREATE TYPE run_state AS ENUM ('queued','running','complete','failed','cancelled')
 *
 * which is what the `runs` table the tenant page reads is typed as.
 * loadshapes' `RunState` is `workload_run_state`: requested, accepted, running,
 * succeeded, failed, cancelled, timed_out, abandoned. The two share exactly
 * two words. Calling loadshapes' `isRunning` on a tenant run would have been
 * the worst possible kind of wrong: `queued` is not in its set, so a run
 * waiting to start would have read as finished and the poll this file exists to
 * enable would never have begun. It would also have been invisible, because the
 * one word they share, `running`, is the one a demo happens to look at.
 *
 * The VERDICT vocabulary is reused rather than restated, because there the two
 * really are one thing: `verdict_value` (0001_init.sql:247) is
 * pass, fail, flaky, blocked, unverified, a strict subset of loadshapes'
 * `Verdict`, and loadshapes' `VERDICT_FACTS` already carries the fact this file
 * needs, which is whether a word is a judgement at all. Copying that list here
 * would create the second copy whose drift loadshapes' own header is about.
 */

import type { Tone } from "./tone.ts";
import { VERDICT_FACTS, verdictOf } from "./loadshapes.ts";

/** `run_state` in 0001_init.sql:230. Five words, not the workload run's eight. */
export type RunState = "queued" | "running" | "complete" | "failed" | "cancelled";

const RUN_STATES = new Set<string>(["queued", "running", "complete", "failed", "cancelled"]);

export function runStateOf(v: unknown): RunState | null {
  return typeof v === "string" && RUN_STATES.has(v) ? (v as RunState) : null;
}

/**
 * Whether the run may still change, which is the only reason to ask again.
 *
 * `queued` counts. A run dispatched to GitHub and not yet picked up is the
 * state a reader watches for longest, and it is the state that made this page
 * look broken: nothing on the screen ever moved and there was no control to
 * make it move.
 *
 * An UNRECOGNISED state answers false. A sixth word appearing in the enum
 * should stop the polling rather than poll a finished run forever, and the
 * gate for that is the test beside this file, which reads the enum out of the
 * migration rather than out of this list.
 */
export function runIsInFlight(state: unknown): boolean {
  const s = runStateOf(state);
  return s === "queued" || s === "running";
}

/** What a run's verdicts add up to, counted rather than asserted. */
export interface VerdictTally {
  /** Every verdict row the control plane returned. */
  total: number;
  /** Rows that are a judgement about the software: pass, fail, flaky, warn. */
  proved: number;
  /** Ran and evaluated nothing. */
  unverified: number;
  /** Never reached the application. */
  blocked: number;
  /** A word this console does not know. Counted, never guessed at. */
  unknown: number;
}

export function tallyVerdicts(values: readonly unknown[]): VerdictTally {
  const t: VerdictTally = { total: 0, proved: 0, unverified: 0, blocked: 0, unknown: 0 };
  for (const raw of values) {
    t.total += 1;
    const v = verdictOf(raw);
    if (v === null) {
      t.unknown += 1;
      continue;
    }
    if (v === "unverified") t.unverified += 1;
    if (v === "blocked") t.blocked += 1;
    if (VERDICT_FACTS[v].conclusive) t.proved += 1;
  }
  return t;
}

/**
 * A run that reported verdicts and proved nothing with any of them.
 *
 * The exit code zero over nothing defect, in the shape the tenant runs page
 * actually holds it. `nothingWasChecked` in loadshapes answers the same
 * question and could not be called here: it takes a `RunResult`, meaning the
 * aggregate counts the load result row carries, and this page has the verdict
 * ROWS with no aggregate anywhere on them. So the judgement is reused (the
 * `conclusive` flag decides, in one place, which words are proof) and only the
 * counting is written twice, because the two inputs are genuinely different.
 *
 * An UNKNOWN word is not proof. If a verdict arrives that this console cannot
 * read, the honest thing on screen is "nothing here verified anything" and not
 * silence: a console that treats a word it does not understand as a pass is the
 * defect with an extra step. It is a false alarm in the worst case and a
 * missed failure in the other direction, and this repository's standing rule is
 * that an instrument says it could not look rather than implying it looked.
 *
 * False when there are no verdicts at all. A run with nothing to report is the
 * empty state's business, and a banner there would shout at every run in its
 * first seconds.
 */
export function nothingWasVerified(values: readonly unknown[]): boolean {
  const t = tallyVerdicts(values);
  return t.total > 0 && t.proved === 0;
}

/**
 * The sentence the "no verdicts" empty state should say, which depends on
 * whether the run is still going.
 *
 * Before the page polled, one sentence had to cover both and it hedged:
 * "usually means it is still going or it failed before the first workflow".
 * That was the compound half of the defect. A run whose personas all failed to
 * provision sits on that screen forever, and the reader is told it is probably
 * fine and probably still working. Now the run's own state is on screen and
 * live, so the two cases are separable and get separate words.
 */
export function noVerdictsReason(state: unknown): string {
  if (runIsInFlight(state)) {
    return (
      "This run is still going. Each task's result appears here when it " +
      "finishes. This page refreshes on its own."
    );
  }
  if (runStateOf(state) === null) {
    return (
      "This run has produced no results, and its state is not one this page " +
      "recognizes. Do not read this as a pass."
    );
  }
  return (
    "This run finished with no results, so nothing about your app was " +
    "checked. It usually failed before the first task started, most often " +
    "because the app copy or a test user could not be created."
  );
}

/**
 * The banner a run that proved nothing has to wear, or null when it proved
 * something.
 *
 * The words are the load view's words, deliberately. `components/load/results.tsx`
 * already says "never reached the application" for blocked and "ran and proved
 * nothing" for unverified, and two screens describing the same outcome in two
 * vocabularies is how a reader learns to distrust both. This is a string rather
 * than markup so the sentence itself is testable: the defect this guards
 * against is silence, and a test that only asserted an element existed could
 * not tell a banner from an empty one.
 */
export function nothingWasVerifiedNotice(values: readonly unknown[]): string | null {
  const t = tallyVerdicts(values);
  if (t.total === 0 || t.proved > 0) return null;

  const lead =
    t.total === 1
      ? "This run recorded one result, and it did not pass, fail or come back flaky."
      : `This run recorded ${t.total} results, and not one of them passed, failed or came back flaky.`;

  const parts: string[] = [];
  if (t.blocked > 0) {
    parts.push(
      t.blocked === 1
        ? "One could not be finished."
        : `${t.blocked} could not be finished.`,
    );
  }
  if (t.unverified > 0) {
    parts.push(
      t.unverified === 1
        ? "One ran, but nothing was checked."
        : `${t.unverified} ran, but nothing was checked.`,
    );
  }
  if (t.unknown > 0) {
    parts.push(
      t.unknown === 1
        ? "One has a result this page does not recognize, so it is not counted as a pass."
        : `${t.unknown} have a result this page does not recognize, so they are not counted as passes.`,
    );
  }

  return [
    lead,
    "Nothing about your app was checked, so this is not a pass.",
    ...parts,
  ].join(" ");
}

/**
 * The failing verdict's reproduction, as the text to print, or null when the
 * runner recorded none.
 *
 * The column was selected by the control plane, declared on the page's own
 * `Verdict` interface and then dropped on the floor: `runs.verdicts` sends
 * `reproduction`, the interface named it, and no site in the file rendered it.
 * A customer whose check failed was shown the failure and not the one thing
 * that lets them do anything about it, while our own operator console printed
 * it in a labelled column the whole time.
 *
 * NEVER assembled out of the workflow name and the persona. A command a console
 * builds is a command nobody ran, and being the exact one the runner ran is the
 * only reason to print it at all.
 *
 * `unknown` in, because that is how the column arrives: jsonb, so it can be an
 * object, a string, a number or SQL NULL, and the page must not assume which.
 * A JSON `null` is treated as nothing recorded, which is what it means here and
 * is also the only reading that cannot print the word "null" at a customer as
 * if it were a command.
 *
 * AN ARRAY OF STRINGS IS THE SHAPE THAT ACTUALLY ARRIVES, and it is printed as
 * its lines. The runner records a reproduction as steps a person follows,
 * `readonly string[]` in runner/src/verdict.ts; the engine forwards them as a
 * JSON array (`jsonStrings` in engine/internal/env/reporting.go); ingest stores
 * that array as jsonb. Stringifying it printed every step in quotes, with a
 * trailing comma and a bracket above and below, so the one thing a customer
 * reads to act on a failure read as a payload rather than as instructions. An
 * empty array is nothing recorded, the same as null. Anything else still falls
 * back to the JSON, because a shape this does not know is printed whole rather
 * than guessed at.
 */
export function reproductionText(reproduction: unknown): string | null {
  if (reproduction === null || reproduction === undefined) return null;
  if (typeof reproduction === "string") return reproduction.trim() === "" ? null : reproduction;
  if (Array.isArray(reproduction) && reproduction.every((line) => typeof line === "string")) {
    return reproduction.length === 0 ? null : reproduction.join("\n");
  }
  return JSON.stringify(reproduction, null, 2);
}

/**
 * The counts the runs LIST needs, which is a different question from the run
 * DETAIL above and reaches the page a different way.
 *
 * The detail holds verdict ROWS and tallies them with `tallyVerdicts`. A row in
 * the list has no verdicts attached: `runs.recent` sends aggregate counts per
 * run, because attaching every run's verdicts to a fifty row list is a join the
 * page does not need. So the list gets its numbers from the server and this is
 * their shape. `passing` is the passes alone; `failing` is the fails alone, not
 * fails and blocks together, because a blocked verdict never reached the app and
 * is not a failure of it; `proved` is the conclusive verdicts, the ones that are
 * a judgement at all.
 */
export interface RecentTally {
  /** Every verdict the run recorded, conclusive or not. */
  total: number;
  /** `pass` only. */
  passing: number;
  /** `fail` only. */
  failing: number;
  /** The conclusive verdicts: `pass`, `fail`, `flaky`, `warn`. */
  proved: number;
}

/**
 * The word and tone the list's Verdicts cell shows, or null when there is
 * nothing to say yet (no verdicts, so the cell renders a dash).
 *
 * This is the list's spelling of the same judgement the detail's
 * `nothingWasVerifiedNotice` makes, and the two must not disagree about one
 * run. The list had said "N passing" whenever nothing was failing, so a run
 * whose verdicts were all blocked or unverified drew green on the surface a
 * customer scans first while the detail banner said nothing was verified. The
 * precedence here mirrors the banner: a failure is named first, a run that
 * proved nothing is called that rather than passing, a run that proved
 * something short of all passes is neither green nor a failure, and only a run
 * that is genuinely all passes is green.
 *
 * `failing > 0` implies `proved > 0` because `fail` is conclusive, so the
 * failing branch and the proved-nothing branch never both apply.
 */
export function recentRunSummary(t: RecentTally): { tone: Tone; text: string } | null {
  if (t.total === 0) return null;
  if (t.failing > 0) return { tone: "fail", text: `${t.failing} of ${t.total} failing` };
  if (t.proved === 0) return { tone: "warn", text: "nothing verified" };
  if (t.passing < t.total) return { tone: "warn", text: `${t.passing} of ${t.total} passed` };
  return { tone: "pass", text: `${t.total} passing` };
}

// ---------------------------------------------------------------------------
// The launcher inputs
// ---------------------------------------------------------------------------
//
// The Start card takes text fields and turns them into the argument for an
// agents.run or a load.run. The rule for every optional knob is the same: a
// blank field is LEFT OUT of the call, never sent as a zero, so it reaches the
// command's own default rather than a value the caller did not choose. That
// rule matters twice over. A sent zero would be a real instruction the engine
// takes literally, and a sent seed or concurrency the customer never set would
// reach a workflow file that may not declare those inputs, which GitHub answers
// with a 422 that fails the whole run. So these functions build the smallest
// object that says what the caller actually asked for, and the page renders the
// result rather than computing it.

/** The agents.run argument for a set of raw form fields. */
export interface AgentsRunArgs {
  envId: string;
  workflows?: string[];
}

/** The load.run argument for a set of raw form fields. */
export interface LoadRunArgs {
  envId: string;
  seconds?: number;
  scale?: number;
  concurrency?: number;
  seed?: number;
}

/** A non-negative integer read from a field, or undefined when the field is
 *  blank or is not one. undefined is the instruction to leave the input out. */
function optionalNonNegativeInt(raw: string): number | undefined {
  if (raw.trim() === "") return undefined;
  const n = Number(raw);
  return Number.isInteger(n) && n >= 0 ? n : undefined;
}

/** A positive integer read from a field, for a count that a zero would make
 *  meaningless. */
function optionalPositiveInt(raw: string): number | undefined {
  const n = optionalNonNegativeInt(raw);
  return n !== undefined && n >= 1 ? n : undefined;
}

/** A positive number, for a multiplier that need not be whole. */
function optionalPositiveNumber(raw: string): number | undefined {
  if (raw.trim() === "") return undefined;
  const n = Number(raw);
  return Number.isFinite(n) && n > 0 ? n : undefined;
}

export function agentsRunArgs(envId: string, raw: string, scope: string): AgentsRunArgs {
  if (scope === "app") return { envId };
  if (scope === "change") return { envId, workflows: ["scope:change"] };
  const name = raw.trim();
  if (scope === "feature") {
    if (!name || name.includes(",")) throw new Error("Enter one feature name.");
    return { envId, workflows: ["scope:feature:" + name] };
  }
  const workflows = raw.split(",").map((w) => w.trim()).filter(Boolean);
  if (scope !== "names" || !workflows.length || workflows.some((w) => w.startsWith("scope:"))) {
    throw new Error("Enter task or check names, separated by commas.");
  }
  return { envId, workflows };
}

export function loadRunArgs(
  envId: string,
  secondsRaw: string,
  scaleRaw: string,
  concurrencyRaw: string,
  seedRaw: string,
): LoadRunArgs {
  // A positive number, rounded, because a duration is whole seconds and a
  // caller who typed 60.5 meant a minute rather than nothing.
  // Positive after rounding, not only before it: 0.4 rounds to the zero this
  // file never sends, so it is left out like 0 is.
  const secondsNumber = optionalPositiveNumber(secondsRaw);
  const rounded = secondsNumber === undefined ? undefined : Math.round(secondsNumber);
  const seconds = rounded !== undefined && rounded >= 1 ? rounded : undefined;
  const scale = optionalPositiveNumber(scaleRaw);
  const concurrency = optionalPositiveInt(concurrencyRaw);
  const seed = optionalNonNegativeInt(seedRaw);
  return {
    envId,
    ...(seconds !== undefined ? { seconds } : {}),
    ...(scale !== undefined ? { scale } : {}),
    ...(concurrency !== undefined ? { concurrency } : {}),
    ...(seed !== undefined ? { seed } : {}),
  };
}

/**
 * Which run a pull request check's Details link opens beneath its report.
 *
 * The link is /runs?pr=<n>&commit=<sha>, and the page used to answer it with
 * the newest run in the first fifty of the list whose `pull_request` matched
 * the number. A pull request number belongs to one repository, so in an
 * organization with two repositories pull request #11 of one showed the other's
 * run under its own report, and once fifty newer runs existed the run was on a
 * page nobody had fetched and the section was simply missing.
 *
 * The report already says which environment it is about: runs.report reads the
 * generation for that commit and returns its envId, and an env_id is unique in
 * an organization (0001_init.sql, UNIQUE (org_id, env_id)). So the run is the
 * newest run of that environment, and the pull request number is not consulted
 * once it is known. A check names its environment when it finishes. Until then
 * the only way to the live run is the list and the number, so the newest run in
 * it for that number is shown, and it is replaced when the report arrives. The
 * rows are expected newest first, as runs.recent returns them,
 * and a row from another environment is skipped rather than trusted, so a
 * caller that passed the wrong list gets "no run" rather than a stranger's.
 *
 * When there is no run, the answer says why in a sentence, because an empty
 * section under a report reads as a page that failed to load.
 */
export type ReportRun = { kind: "run"; runId: string } | { kind: "none"; reason: string };

export function runForReport(
  report: { envId: string | null; pending: boolean } | null,
  runs: readonly { id: string; env_id: string }[],
  listed: readonly { id: string; pull_request: number | null }[] = [],
  pr: number | null = null,
): ReportRun {
  if (!report?.envId) {
    const live =
      pr !== null && (report === null || report.pending)
        ? listed.find((r) => r.pull_request === pr)
        : undefined;
    if (live) return { kind: "run", runId: live.id };
    return {
      kind: "none",
      reason: report === null || report.pending
        ? "The check has not reported yet. The run appears here when it names its app copy."
        : "The check finished without naming an app copy, as one that timed out or was stopped does. Its run, if there is one, is in the list of all runs. It is not picked out by number, because another repository can have a pull request with the same one.",
    };
  }
  const run = runs.find((r) => r.env_id === report.envId);
  return run
    ? { kind: "run", runId: run.id }
    : {
        kind: "none",
        reason: `App copy ${report.envId} has no run on this site. The report above is everything the check sent.`,
      };
}

/** How long after a check finished its run may still be on its way into a row. */
const RUN_ARRIVES_WITHIN_MS = 2 * 60_000;

/** Whether a run that is missing is worth asking for again. Not for longer, or a
 *  check that never writes a run would be asked about for as long as a tab is open. */
export function runMayStillArrive(
  report: { envId: string | null; finishedAt: string | null } | null,
  now: number,
): boolean {
  if (!report?.envId || !report.finishedAt) return false;
  const finished = Date.parse(report.finishedAt);
  return Number.isFinite(finished) && now - finished < RUN_ARRIVES_WITHIN_MS;
}
