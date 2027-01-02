import type { Mark } from "./checkshapes.ts";
import type { Tone } from "./tone.ts";

type ObjectRow = Record<string, unknown>;

function object(value: unknown): ObjectRow | null {
  return value && typeof value === "object" && !Array.isArray(value) ? value as ObjectRow : null;
}

function text(value: unknown) {
  return typeof value === "string" ? value : "";
}

function count(value: unknown) {
  const n = typeof value === "string" && /^\d+$/.test(value) ? Number(value) : value;
  return typeof n === "number" && Number.isSafeInteger(n) && n >= 0 ? n : null;
}

function list<T>(value: unknown, read: (row: ObjectRow) => T | null): T[] {
  if (!Array.isArray(value)) return [];
  return value.flatMap((item) => {
    const row = object(item);
    const entry = row && read(row);
    return entry === null ? [] : [entry];
  });
}

function date(value: unknown) {
  const stamp = text(value);
  return Number.isFinite(Date.parse(stamp)) ? stamp : null;
}

export const results = [
  ["passed", "Passed"], ["failed", "Failed"], ["blocked", "Blocked"], ["unverified", "Could not tell"],
  ["running", "Running"], ["queued", "Queued"], ["cancelled", "Cancelled"],
] as const;
export const states = [["open", "Open"], ["merged", "Merged"], ["closed", "Closed"]] as const;

/** A count in the list. A run that has not finished has nothing to count yet. */
export function countWord(value: number | null, result: string): string {
  if (value !== null) return String(value);
  return result === "queued" || result === "running" ? "Not yet" : "Unknown";
}

export function earlierFailures(n: number): string {
  if (!n) return "";
  return n === 1 ? "1 earlier commit failed its checks" : `${n} earlier commits failed their checks`;
}

export function filtersOf(params: Pick<URLSearchParams, "get">) {
  const query = new URLSearchParams();
  for (const key of ["q", "repository", "result", "state", "from", "to"]) {
    const value = params.get(key)?.trim();
    if (value) query.set(key, value);
  }
  return query.toString();
}

export function answerLine(answer: string, result: string, gaps = 0): { word: string; tone: Tone } {
  if (answer === "not_ready") return { word: "Not ready to merge", tone: "fail" };
  if ((answer && answer !== "ready") || (!answer && gaps > 0 && result === "passed")) {
    return { word: "Could not tell", tone: "warn" };
  }
  if (result === "failed") return { word: "Checks failed", tone: "fail" };
  if (result === "passed" && answer === "ready") return { word: "Ready to merge", tone: "pass" };
  if (result === "running") return { word: "Checks running", tone: "neutral" };
  if (result === "queued") return { word: "Checks queued", tone: "neutral" };
  if (result === "cancelled") return { word: "Checks cancelled", tone: "warn" };
  if (result === "blocked") return { word: "Checks blocked", tone: "warn" };
  if (result === "passed" && !answer) return { word: "Checks passed", tone: "pass" };
  return { word: result ? "Could not tell" : "No check reported", tone: "warn" };
}

export function ruleOf(value: unknown) {
  const row = object(value);
  if (!row || typeof row.entitled !== "boolean" || typeof row.enabled !== "boolean") return null;
  const role = text(row.requiredRole);
  if (!["member", "admin", "owner"].includes(role)) return null;
  return { entitled: row.entitled, selection: row.enabled ? role : "off", pending: count(row.pending) ?? 0 };
}

function change(row: ObjectRow) {
  const id = text(row.id);
  const repository = text(row.repository);
  const number = count(row.number);
  const headSha = text(row.headSha);
  if (!id || !repository || !number || !headSha) return null;
  const baseRef = text(row.baseRef);
  const attempt = count(row.attempt);
  const approvals = list(row.approvals, (item) => {
    const sha = text(item.headSha);
    const label = text(item.label);
    const run = count(item.attempt);
    const target = text(item.baseRef);
    if (!sha || !label || !run || !target) return null;
    const scope = sha !== headSha ? "commit" : run !== attempt ? "attempt" : target !== baseRef ? "target" : "current";
    return { headSha: sha, baseRef: target, label, attempt: run, scope, counts: item.counts !== false, approvedAt: date(item.approvedAt), note: text(item.note) };
  });
  const hold = text(row.approvalHold);
  const pending = ["member", "admin", "owner"].includes(hold) && approvals.some((a) => a.scope === "current" && a.counts);
  return {
    approvals, attempt, baseRef, approvalHold: pending ? "pending" : hold,
    id, repository, number, headSha, title: text(row.title) || "Untitled change",
    branch: text(row.branch), author: text(row.author), state: text(row.state),
    answer: text(row.answer), result: text(row.result), updatedAt: date(row.updatedAt),
    mergedAt: date(row.mergedAt), mergedBy: text(row.mergedBy), fromFork: row.fromFork === true,
    broke: count(row.broke), notChecked: count(row.notChecked), cut: row.cut === true,
    failedEarlier: count(row.failedEarlier) ?? 0,
  };
}

export function holdLine(hold: string) {
  if (!hold) return null;
  const sibling = /^(?:member|admin|owner):([1-9]\d*)$/.exec(hold);
  if (sibling) return { word: `Waiting for approval on #${sibling[1]}`, tone: "warn" as const };
  if (hold === "pending") return { word: "Approved, waiting for GitHub", tone: "warn" as const };
  return { word: hold === "error" ? "The approval rule could not be read" : "Waiting for approval", tone: "warn" as const };
}

export type Change = NonNullable<ReturnType<typeof change>>;

const kinds = new Map([
  ["workflow", "Task"], ["check", "Check"], ["invariant", "Data rule"],
  ["fault", "Failure test"], ["load", "Load"], ["migration", "Migration"], ["interface", "Interface"],
]);

function factsOf(value: unknown) {
  const facts = object(value);
  if (!facts) return null;
  const data = object(facts.data);
  const ran = list(facts.ran, (r) => {
    const name = text(r.name);
    const result: Mark = r.result === "pass" || r.result === "fail" || r.result === "flaky" ? r.result : "none";
    return name ? { name, kind: kinds.get(text(r.kind)) ?? "Check", result } : null;
  });
  const broke = list(facts.broke, (r) => {
    const title = text(r.title) || text(r.rule);
    if (!title || (r.level !== "warn" && r.level !== "fail")) return null;
    const level: Mark = r.level;
    return { title, level, count: count(r.count) };
  });
  const older = list(facts.older, (r) => {
    const title = text(r.title);
    return title ? { title, count: count(r.count) } : null;
  });
  const notChecked = list(facts.notChecked, (r) => {
    const what = text(r.what);
    return what ? { what, reason: text(r.reason) || "No reason recorded." } : null;
  });
  const source = data?.source === "empty" ? "Empty database"
    : data?.source === "copy" ? `Database copy ${text(data.copy)}`.trim() : "Data source unknown";
  const masking = data?.masking === "verified" ? "Masking verified"
    : data?.masking === "open" ? "Masking issues remain"
    : data?.masking === "not_read" ? "Masking was not checked" : "Masking status unknown";
  return {
    answer: text(facts.answer), ran, broke, older, notChecked, source, masking,
    columns: count(data?.columns), rows: count(data?.rowsSampled), note: text(data?.note),
    drafted: data?.drafted === true,
    cut: facts.cut === true || ran.length !== objectLength(facts.ran) ||
      broke.length !== objectLength(facts.broke) || older.length !== objectLength(facts.older) ||
      notChecked.length !== objectLength(facts.notChecked),
  };
}

function objectLength(value: unknown) {
  return Array.isArray(value) ? value.length : -1;
}

function commit(row: ObjectRow) {
  const headSha = text(row.headSha);
  if (!headSha) return null;
  return {
    headSha, state: text(row.state), detail: text(row.detail), attempt: count(row.attempt),
    queuedAt: date(row.queuedAt), startedAt: date(row.startedAt), finishedAt: date(row.finishedAt),
    reportedBy: text(row.reportedBy), facts: factsOf(row.facts), markdown: text(row.markdown),
  };
}

export type Commit = NonNullable<ReturnType<typeof commit>>;

export function approvalOnlyOf(value: unknown, id: string) {
  const row = object(object(value)?.approvalOnly);
  if (!row || row.id !== id) return null;
  const repository = text(row.repository);
  const number = count(row.number);
  const headSha = text(row.headSha);
  const baseRef = text(row.baseRef);
  const attempt = count(row.attempt);
  if (!repository || !number || !headSha || !baseRef || !attempt) return null;
  return { id, repository, number, headSha, baseRef, attempt };
}

export function recordOf(value: unknown) {
  const body = object(value);
  const pr = change(object(body?.pullRequest) ?? {});
  if (!pr || !body) return null;
  const commits = list(body.commits, commit);
  const approval = object(body.approval);
  const review = object(body.review);
  const current = commits.find((c) => c.headSha === pr.headSha);
  const canApprove = !!current?.attempt && current.state === "passed" && review?.headSha === pr.headSha
    && !!pr.baseRef && review.baseRef === pr.baseRef && count(review.attempt) === current.attempt
    && current.attempt === pr.attempt && !review.reason;
  return {
    pr, canExport: body.canExport === true,
    current, canApprove, reason: review ? text(review.reason) : "Refresh to check who can approve.",
    earlier: commits.filter((c) => c.headSha !== pr.headSha),
    approvedBy: text(approval?.approved_by), approvedAt: date(approval?.approved_at),
    approvedSha: text(approval?.approved_sha),
  };
}

export type ChangeRecord = NonNullable<ReturnType<typeof recordOf>>;

export function pageOf(value: unknown) {
  const body = object(value);
  if (body?.entitled === false) {
    const latest = recordOf(body.latest);
    if (!latest && (body.latest !== null || count(body.total) !== 0)) return null;
    return { entitled: false as const, total: count(body.total), latest };
  }
  if (body?.entitled !== true || !Array.isArray(body.rows)) return null;
  const rows = list(body.rows, change);
  if (body.rows.length && !rows.length) return null;
  return { entitled: true as const, rows, next: text(body.next) || null, canExport: body.canExport === true };
}
