import { test } from "node:test";
import assert from "node:assert/strict";
import {
  leftOutLine, RELATION_WORDS, runName, cellTitle, checkTitle, comparedWith, decidedIn, filterChecks, markTone, runHref, sinceLine, sortProblems,
  stripRuns, stripSummary, turns, sourceLabel,
  type Changes, type CheckRow, type HistoryRun, type Mark,
  unconfirmedLine,
} from "./checkshapes.ts";

test("only a recorded source distinguishes a fresh check from a reused one", () => {
  assert.equal(sourceLabel("ran"), "Ran this time");
  assert.equal(sourceLabel("reused"), "Reused a saved result");
  assert.equal(sourceLabel(null), "Source unknown");
  assert.equal(sourceLabel(), "Source unknown");
});

const run = (over: Partial<HistoryRun> = {}): HistoryRun => ({
  id: "r1", listed: "row-1", branch: "main", commit: "abcdef1234", pullRequest: null, trigger: "push", ofBranch: true, ofPullRequest: false,
  state: "complete", reason: null, startedAt: "2026-12-01T10:00:00Z", ...over,
});
const row = (strip: Mark[], over: Partial<CheckRow> = {}): CheckRow => ({
  key: "workflow|pay", kind: "workflow", name: "pay", place: "", title: "",
  current: [...strip].reverse().find((m) => m !== "gap") ?? "gap",
  strip, failingSince: null, firstFailed: null, changed: false, absent: false, ...over,
});

test("a gap is never drawn or read as a pass", () => {
  assert.equal(markTone("gap"), "neutral");
  assert.equal(markTone("none"), "neutral");
  assert.equal(stripSummary(["pass", "gap", "none", "fail"]),
    "Last 4 runs: 1 passed, 1 failed, 2 no answer. The newest: failed.");
  assert.equal(stripSummary(["gap"]), "1 run: 1 no answer. The newest: no answer.");
});

test("a gap says why there is no answer", () => {
  assert.match(cellTitle("gap", run({ state: "silent" })), /no answer, the run never ended$/);
  assert.match(cellTitle("gap", run({ state: "incomplete", reason: "cancelled" })), /no answer, cancelled$/);
  assert.match(cellTitle("gap", run()), /main at abcdef1: no answer, this run did not check it$/);
  assert.match(cellTitle("fail", run({ pullRequest: 12 })), /pull request #12: failed$/);
});

test("the filters keep what they say, and a warning is not a failure", () => {
  const rows = [row(["fail"]), row(["flaky"]), row(["warn"]), row(["pass"]), row(["gap"]), row(["fail", "pass"], { changed: true })];
  assert.deepEqual(filterChecks(rows, "failed").map((r) => r.current), ["fail"]);
  assert.deepEqual(filterChecks(rows, "warned").map((r) => r.current), ["flaky", "warn"]);
  assert.deepEqual(filterChecks(rows, "changed").map((r) => r.strip), [["fail", "pass"]]);
  assert.equal(filterChecks(rows, "all").length, 6);
});

test("each mark in a strip belongs to its own run", () => {
  const runs = [run({ id: "new" }), run({ id: "mid" }), run({ id: "old" }), run({ id: "older" })];
  assert.deepEqual(stripRuns(runs, ["pass", "gap", "fail"]).map((r) => r.id), ["old", "mid", "new"]);
});

test("the line beside a strip names the run a failure began in", () => {
  const runs = [run({ id: "b" }), run({ id: "a", commit: "1111111222" })];
  const since = (orEarlier: boolean, mark: Mark = "fail") => ({ run: "a", orEarlier, mark });
  assert.deepEqual(sinceLine(row(["fail", "fail"], { failingSince: since(false) }), runs), { text: "Began failing", run: runs[1] });
  assert.equal(sinceLine(row(["fail", "fail"], { failingSince: since(true) }), runs).text, "Already failing");
  assert.equal(sinceLine(row(["warn"], { failingSince: since(false, "warn") }), runs).text, "First warned");
  assert.equal(sinceLine(row(["fail", "pass"], { firstFailed: since(false) }), runs).text, "First failed");
  assert.deepEqual(sinceLine(row(["pass"]), runs), { text: "No failure in these runs", run: null });
  assert.equal(sinceLine(row(["fail", "pass", "fail", "gap", "pass", "fail"], { failingSince: since(false) }), runs).text,
    "Comes and goes. Last began");
});

test("the line beside a strip says what the run it names said, and not what a later one did", () => {
  const runs = [run({ id: "b" }), run({ id: "a" })];
  const line = (strip: Mark[], over: Partial<CheckRow>) => sinceLine(row(strip, over), runs).text;
  const since = (mark: Mark, orEarlier = false) => ({ run: "a", orEarlier, mark });
  // Repaired since: a warning was never a failure.
  assert.equal(line(["warn", "pass"], { firstFailed: since("warn") }), "First warned");
  assert.equal(line(["warn", "pass"], { firstFailed: since("warn", true) }), "Had already warned");
  assert.equal(line(["flaky", "pass"], { firstFailed: since("flaky") }), "First flaky");
  assert.equal(line(["flaky", "pass"], { firstFailed: since("flaky", true) }), "Was already flaky");
  assert.equal(line(["fail", "pass"], { firstFailed: since("fail", true) }), "Had already failed");
  // Still there, and it was something else when it began.
  assert.equal(line(["warn", "fail"], { failingSince: since("warn") }), "First warned");
  assert.equal(line(["fail", "warn"], { failingSince: since("fail") }), "Began failing");
  assert.equal(line(["flaky", "fail"], { failingSince: since("flaky") }), "Became flaky");
  assert.equal(line(["flaky", "fail"], { failingSince: since("flaky", true) }), "Already flaky");
  assert.equal(line(["warn", "fail"], { failingSince: since("warn", true) }), "Already warned");
  assert.equal(line(["warn", "gap"], { absent: true, failingSince: since("warn") }), "Not in the last run. Warned");
  assert.equal(line(["flaky", "gap"], { absent: true, firstFailed: since("flaky") }), "Not in the last run. Was flaky");
});

test("a gap is not a turn", () => {
  assert.equal(turns(["fail", "gap", "fail", "none", "fail"]), 0);
  assert.equal(turns(["fail", "gap", "pass", "fail"]), 2);
});

test("a run links to a page that can show it, and to nothing when none can", () => {
  assert.equal(runHref(run()), "/runs?run=row-1");
  assert.equal(runHref(run({ pullRequest: 4 })), "/runs?pr=4&commit=abcdef1234");
  assert.equal(runHref(run({ listed: null })), null);
});

test("new comes first, and an unknown word does not displace it", () => {
  const p = (relation: any) => ({ relation });
  assert.deepEqual(sortProblems([p("unknown"), p("known"), p("new"), p("returned")]).map((x) => x.relation),
    ["new", "returned", "known", "unknown"]);
});

test("a finding shows its sentence, and its place once", () => {
  const f = { key: "k", kind: "finding" as const, name: "ui.server_error", place: "/orders", title: "Server error on /orders" };
  assert.deepEqual(checkTitle(f), { title: "Server error on /orders", detail: "Finding ui.server_error" });
  assert.equal(checkTitle({ ...f, title: "A lock was held" }).detail, "Finding ui.server_error on /orders");
  assert.equal(checkTitle({ ...f, kind: "workflow", name: "pay" }).title, "pay");
});

test("a comparison names what it was made with, and says when there is nothing", () => {
  const c = (base: Changes["base"]): Changes => ({ run: run(), branch: "main", base, problems: [], fixed: [], quiet: [], decided: {}, unanswered: 0 });
  assert.match(comparedWith(c(null)), /No earlier run of main has finished/);
  const base = { branch: "main", source: "merged" as const, commit: "abcdef1234", pull_request: 9, finished_at: null };
  assert.match(comparedWith(c(base)), /has no run of its own.*#9/);
  assert.match(comparedWith(c({ ...base, source: "branch" })), /^Compared with main at abcdef1, checked\.$/);
});

test("a check that was renamed is neither failing nor repaired", () => {
  const gone = row(["fail", "gap"], { absent: true, failingSince: { run: "r1", orEarlier: false, mark: "fail" } });
  assert.deepEqual(filterChecks([gone], "failed"), []);
  assert.deepEqual(filterChecks([{ ...gone, current: "warn" }], "warned"), []);
  assert.equal(filterChecks([gone], "all").length, 1);
  assert.deepEqual(sinceLine(gone, [run()]), { text: "Not in the last run. Failed", run: run() });
  assert.equal(sinceLine(row(["pass", "gap"], { absent: true }), [run()]).text, "Not in the last run");
});

test("an answer from an older run names that run, and one from the last run names none", () => {
  const base = { branch: "main", source: "branch" as const, commit: "f", pull_request: null, finished_at: null };
  const of: Changes = { run: run(), branch: "main", base, problems: [], fixed: [], quiet: [], unanswered: 0,
    decided: { k: { commit: "abcdef1234", pull_request: 7 } } };
  assert.equal(decidedIn(of, "k"), "on main at abcdef1");
  assert.equal(decidedIn({ ...of, base: { ...base, source: "merged" } }, "k"), "in pull request #7");
  assert.equal(decidedIn(of, "other"), null);
});

test("a check that only sometimes fails on main and always here comes before the ones already there", () => {
  const sorted = sortProblems([{ relation: "unknown" }, { relation: "known" }, { relation: "worse" }, { relation: "new" }] as const);
  assert.deepEqual(sorted.map((p) => p.relation), ["new", "worse", "known", "unknown"]);
  assert.deepEqual(RELATION_WORDS.worse, { word: "was flaky", tone: "fail" });
});

test("a run that does not count as its branch says what it is", () => {
  const at = (trigger: string | null) => runName(run({ commit: "abcdef1234", ofBranch: false, trigger }));
  assert.equal(at("local"), "main at abcdef1, on a laptop");
  assert.equal(at("pull_request_target"), "main at abcdef1, started by pull_request_target");
  assert.equal(at(null), "main at abcdef1, started by something it did not name");
  assert.equal(runName(run({ commit: "abcdef1234" })), "main at abcdef1");
  assert.equal(runName(run({ pullRequest: 5, ofBranch: false, trigger: "pull_request" })), "pull request #5");
});

test("a run of a pull request that GitHub did not sign for says so", () => {
  assert.equal(unconfirmedLine(run({ pullRequest: 5, ofPullRequest: false })),
    "GitHub did not confirm this as a run of pull request #5.");
  assert.equal(unconfirmedLine(run({ pullRequest: 5, ofPullRequest: true })), null);
  assert.equal(unconfirmedLine(run({ pullRequest: null, ofPullRequest: false })), null);
});

test("runs that do not count are counted out loud", () => {
  const page = { repositories: [], repository: "a/b", projects: [""], project: "", branches: [], branch: "main" as string | null, defaultBranch: "main", runs: [], checks: [] };
  assert.equal(leftOutLine({ ...page, leftOut: [] }), null);
  assert.equal(leftOutLine({ ...page, leftOut: [{ trigger: "local", runs: 1 }] }),
    "1 run on a laptop with main checked out does not count as main. Only a GitHub Actions workflow with id-token: write counts. All branches shows the run.");
  assert.equal(leftOutLine({ ...page, branch: null, leftOut: [{ trigger: "local", runs: 2 }, { trigger: "ci", runs: 1 }] }),
    "3 runs with main checked out do not count as main: 2 on a laptop and 1 in a CI system that does not say what started it. Only a GitHub Actions workflow with id-token: write counts.");
});
