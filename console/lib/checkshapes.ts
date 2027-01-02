/**
 * The history of each check, as `runs.checks` and `runs.changes` answer it, and
 * the words this console uses for it. The control plane decides what is new and
 * what is fixed. Nothing here decides it again.
 */

import { when } from "./format.ts";
import type { Tone } from "./tone.ts";

export type Mark = "pass" | "fail" | "warn" | "flaky" | "none" | "gap";
export type Relation = "new" | "known" | "returned" | "worse" | "unknown";
export type CheckKind = "workflow" | "invariant" | "check" | "finding";

export interface HistoryRun {
  id: string;
  /** The row this run has in the list of runs, when it drove workflows. */
  listed: string | null;
  branch: string;
  commit: string | null;
  pullRequest: number | null;
  /** What started it, in the CI system's own word. Null when it did not say. */
  trigger: string | null;
  /** It counts as a run of its branch. */
  ofBranch: boolean;
  /** GitHub signed for it as a run of its pull request. The commit is what the job
   *  says. */
  ofPullRequest: boolean;
  state: "running" | "complete" | "incomplete" | "silent";
  reason: string | null;
  startedAt: string;
}

export interface Since {
  run: string;
  orEarlier: boolean;
  /** What that run said, which need not be what the newest one says. */
  mark: Mark;
}

export interface CheckRow {
  key: string;
  kind: CheckKind;
  name: string;
  place: string;
  title: string;
  current: Mark;
  /** Oldest first. The last one is the newest run. */
  strip: Mark[];
  failingSince: Since | null;
  firstFailed: Since | null;
  changed: boolean;
  /** The last finished run has no such check any more. */
  absent: boolean;
}

export interface ChecksPage {
  repositories: string[];
  repository: string | null;
  /** The projects of the repository, the one that ran last first. A project that
   *  has no name is the empty one. */
  projects: string[];
  project: string | null;
  branches: string[];
  branch: string | null;
  defaultBranch: string | null;
  /** The runs of the default branch that do not count as runs of it. */
  leftOut: { trigger: string | null; runs: number }[];
  runs: HistoryRun[];
  checks: CheckRow[];
}

export interface Problem {
  key: string;
  kind: CheckKind;
  name: string;
  place: string;
  title: string;
}

type CheckSource = "ran" | "reused" | null;

export function sourceLabel(source?: CheckSource): string {
  if (source === "ran") return "Ran this time";
  if (source === "reused") return "Reused a saved result";
  return "Source unknown";
}

export interface Changes {
  run: HistoryRun;
  branch: string;
  base: null | {
    branch: string;
    source: "branch" | "merged";
    commit: string | null;
    pull_request: number | null;
    finished_at: string | null;
  };
  results?: { key: string; kind: CheckKind; name: string; result: Mark; source?: CheckSource }[];
  problems: (Problem & { result: Mark; relation: Relation })[];
  fixed: Problem[];
  /** Did not fail this time, and comes and goes on the base branch. */
  quiet: Problem[];
  /** The run that had the last answer, where that was not the run in `base`. */
  decided: Record<string, { commit: string | null; pull_request: number | null }>;
  unanswered: number;
}

export type CheckFilter = "all" | "failed" | "warned" | "changed";

export function isBad(mark: Mark): boolean {
  return mark === "fail" || mark === "warn" || mark === "flaky";
}

export function filterChecks(rows: readonly CheckRow[], filter: CheckFilter): CheckRow[] {
  // One that was renamed or taken out is not known to fail, nor to be repaired.
  if (filter === "failed") return rows.filter((r) => r.current === "fail" && !r.absent);
  if (filter === "warned") return rows.filter((r) => (r.current === "warn" || r.current === "flaky") && !r.absent);
  if (filter === "changed") return rows.filter((r) => r.changed);
  return [...rows];
}

/** A mark in a word. A word this console does not know is no answer. */
export function markWord(mark: Mark): string {
  switch (mark) {
    case "pass":
      return "passed";
    case "fail":
      return "failed";
    case "warn":
      return "warning";
    case "flaky":
      return "flaky";
    default:
      return "no answer";
  }
}

export function markTone(mark: Mark): Tone {
  if (mark === "pass") return "pass";
  if (mark === "fail") return "fail";
  return isBad(mark) ? "warn" : "neutral";
}

const KIND_WORDS: Record<CheckKind, string> = {
  workflow: "Task",
  invariant: "Data rule",
  check: "Command",
  finding: "Finding",
};

/** What a check is called, and the line under it that says which one it is. */
export function checkTitle(c: Problem): { title: string; detail: string } {
  const kind = KIND_WORDS[c.kind] ?? "Check";
  if (c.kind !== "finding") return { title: c.name, detail: kind };
  const place = c.place === "" || c.title.includes(c.place) ? "" : ` on ${c.place}`;
  return { title: c.title || c.name, detail: `${kind} ${c.name}${place}` };
}

/** Which run it was, in the words somebody would use to look for it. */
export function runName(run: HistoryRun): string {
  if (run.pullRequest !== null) return `pull request #${run.pullRequest}`;
  const name = run.commit === null ? run.branch : `${run.branch} at ${run.commit.slice(0, 7)}`;
  return run.ofBranch ? name : `${name}, ${startedBy(run.trigger)}`;
}

/** What a run is, when it does not count as a run of its branch. */
export function startedBy(trigger: string | null): string {
  if (trigger === "local") return "on a laptop";
  if (trigger === null) return "started by something it did not name";
  if (trigger === "ci") return "in a CI system that does not say what started it";
  return `started by ${trigger}`;
}

/** Said above what a run changed when anybody with a token could have sent it.
 *  Null when GitHub signed for it, and for a run of no pull request, whose name
 *  says what it is. */
export function unconfirmedLine(run: HistoryRun): string | null {
  if (run.pullRequest === null || run.ofPullRequest) return null;
  return `GitHub did not confirm this as a run of pull request #${run.pullRequest}.`;
}

/** Why the history of the default branch is shorter than somebody expects, or
 *  empty. Null when every run of it counts. */
export function leftOutLine(page: ChecksPage): string | null {
  const total = page.leftOut.reduce((n, l) => n + l.runs, 0);
  if (total === 0 || page.defaultBranch === null) return null;
  const main = page.defaultBranch;
  const where = ` Only a GitHub Actions workflow with id-token: write counts.${
    page.branch === null ? "" : ` All branches shows ${total === 1 ? "the run" : "the runs"}.`
  }`;
  const [only, ...more] = page.leftOut;
  if (only !== undefined && more.length === 0) {
    const run = total === 1 ? "run" : "runs";
    return `${total} ${run} ${startedBy(only.trigger)} with ${main} checked out ${total === 1 ? "does" : "do"} not count as ${main}.${where}`;
  }
  const by = page.leftOut.map((l) => `${l.runs} ${startedBy(l.trigger)}`);
  const list = `${by.slice(0, -1).join(", ")} and ${by[by.length - 1]}`;
  return `${total} runs with ${main} checked out do not count as ${main}: ${list}.${where}`;
}

/** Where a run can be read, and null for one no page can show. */
export function runHref(run: HistoryRun): string | null {
  if (run.pullRequest !== null && run.commit !== null) {
    return `/runs?pr=${run.pullRequest}&commit=${encodeURIComponent(run.commit)}`;
  }
  return run.listed === null ? null : `/runs?run=${encodeURIComponent(run.listed)}`;
}

/** Why a run has no answer about one check. */
export function gapReason(run: HistoryRun): string {
  switch (run.state) {
    case "running":
      return "still running";
    case "silent":
      return "the run never ended";
    case "incomplete":
      return run.reason ?? "the run was cut short";
    default:
      return "this run did not check it";
  }
}

/** The runs under a strip, oldest first, one for each of its marks. */
export function stripRuns(runs: readonly HistoryRun[], strip: readonly Mark[]): HistoryRun[] {
  return runs.slice(0, strip.length).reverse();
}

export function cellTitle(mark: Mark, run: HistoryRun): string {
  const word = mark === "gap" || mark === "none" ? `no answer, ${gapReason(run)}` : markWord(mark);
  return `${when(run.startedAt)}, ${runName(run)}: ${word}`;
}

/** The whole strip in one sentence, for somebody who does not see it. */
export function stripSummary(strip: readonly Mark[]): string {
  const said = (["pass", "fail", "warn", "flaky", "gap"] as const).flatMap((mark) => {
    const n = strip.filter((m) => m === mark || (mark === "gap" && m === "none")).length;
    return n === 0 ? [] : [`${n} ${markWord(mark)}`];
  });
  const last = strip[strip.length - 1];
  const runs = strip.length === 1 ? "1 run" : `Last ${strip.length} runs`;
  return `${runs}: ${said.join(", ")}. The newest: ${last === undefined ? "none" : markWord(last)}.`;
}

/** How often the answer turned from good to bad or back. Gaps are not answers. */
export function turns(strip: readonly Mark[]): number {
  const answers = strip.filter((m) => m !== "gap" && m !== "none").map(isBad);
  return answers.filter((bad, i) => i > 0 && bad !== answers[i - 1]).length;
}

/** What a run is said to have done, by its own answer and never by a later one:
 *  a warning that turned into a failure did not begin as a failure. */
const SINCE_WORDS: Record<"fail" | "warn" | "flaky", { began: string; already: string; first: string; had: string; gone: string }> = {
  fail: { began: "Began failing", already: "Already failing", first: "First failed", had: "Had already failed", gone: "Failed" },
  warn: { began: "First warned", already: "Already warned", first: "First warned", had: "Had already warned", gone: "Warned" },
  flaky: { began: "Became flaky", already: "Already flaky", first: "First flaky", had: "Was already flaky", gone: "Was flaky" },
};

/** The sentence beside a strip, up to the run it points at. */
export function sinceLine(
  row: CheckRow,
  runs: readonly HistoryRun[],
): { text: string; run: HistoryRun | null } {
  // Each is read with a time after it, such as "10d ago".
  const said = (s: Since | null) => SINCE_WORDS[s?.mark === "warn" || s?.mark === "flaky" ? s.mark : "fail"];
  const at = (s: Since | null) => (s === null ? null : runs.find((r) => r.id === s.run) ?? null);
  if (row.absent) {
    const since = row.failingSince ?? row.firstFailed;
    const run = at(since);
    return { text: run === null ? "Not in the last run" : `Not in the last run. ${said(since).gone}`, run };
  }
  const often = turns(row.strip) > 2;
  if (isBad(row.current)) {
    const run = at(row.failingSince);
    const { began, already } = said(row.failingSince);
    if (row.failingSince?.orEarlier) return { text: already, run };
    return { text: often ? "Comes and goes. Last began" : began, run };
  }
  if (row.firstFailed === null) return { text: "No failure in these runs", run: null };
  const first = row.firstFailed.orEarlier ? said(row.firstFailed).had : said(row.firstFailed).first;
  return { text: often ? `Comes and goes. ${first}` : first, run: at(row.firstFailed) };
}

/** Which run had the last answer about one problem, when it was an older one
 *  than the run the whole page is compared with. */
export function decidedIn(c: Changes, key: string): string | null {
  const run = c.decided[key];
  if (run === undefined || c.base === null) return null;
  if (c.base.source === "merged") return run.pull_request === null ? null : `in pull request #${run.pull_request}`;
  return run.commit === null ? null : `on ${c.base.branch} at ${run.commit.slice(0, 7)}`;
}

export const RELATION_WORDS: Record<Relation, { word: string; tone: Tone }> = {
  new: { word: "new", tone: "fail" },
  returned: { word: "back again", tone: "warn" },
  worse: { word: "was flaky", tone: "fail" },
  known: { word: "already there", tone: "neutral" },
  unknown: { word: "cannot tell", tone: "neutral" },
};

const ORDER: readonly Relation[] = ["new", "returned", "worse", "known", "unknown"];

export function sortProblems<T extends { relation: Relation }>(problems: readonly T[]): T[] {
  return [...problems].sort((a, b) => ORDER.indexOf(a.relation) - ORDER.indexOf(b.relation));
}

/** What a run is compared with, and what "cannot tell" means when it says so. */
export function comparedWith(c: Changes): string {
  if (c.base === null) {
    return `No earlier run of ${c.branch} has finished, so nothing here can be called new or fixed.`;
  }
  const at = c.base.finished_at ? ` on ${when(c.base.finished_at)}` : "";
  if (c.base.source === "merged") {
    return (
      `${c.base.branch} has no run of its own. Compared with pull request ` +
      `#${c.base.pull_request}, the last one merged into it, checked${at}.`
    );
  }
  const commit = c.base.commit ? ` at ${c.base.commit.slice(0, 7)}` : "";
  return `Compared with ${c.base.branch}${commit}, checked${at}.`;
}
