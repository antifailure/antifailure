import { runIsInFlight } from "./runshapes.ts";

export interface TeamRun {
  id: string;
  repository: string;
  branch: string;
  pull_request: number | null;
  state: string;
  failing: string;
  proved: string;
}

export interface Finding {
  workflow: string;
  value: string;
  summary: string | null;
}

// Preserve the installation callback and the exact run on this history entry,
// without carrying a completed check into a fresh visit to /start.
export function setupRunUrl(href: string, id: string | null) {
  const url = new URL(href);
  if (id) url.searchParams.set("setupRun", id);
  else url.searchParams.delete("setupRun");
  return url.href;
}

export function setupRunId(href: string) {
  const id = new URL(href).searchParams.get("setupRun");
  return id && /^[0-9a-f]{8}-(?:[0-9a-f]{4}-){3}[0-9a-f]{12}$/i.test(id) ? id : null;
}

export function failureText({ workflow, summary }: Finding) {
  const task = workflow.trim();
  const detail = summary?.trim();
  if (!detail) return task ? `${task} failed.` : "A check failed.";
  const prefix = detail.slice(0, task.length);
  if (!task || (prefix.toLowerCase() === task.toLowerCase() &&
      !/^[\p{L}\p{N}_]/u.test(detail.slice(task.length)))) return detail;
  return `${task}: ${detail}`;
}

function runLink(run: TeamRun) {
  return {
    label: run.repository + (run.pull_request ? ` #${run.pull_request}` : ` · ${run.branch}`),
    href: `/runs?run=${encodeURIComponent(run.id)}`,
  };
}

// A failed job may never have reached the app. Only a check can say it broke.
export function teamResult(runs: readonly TeamRun[]) {
  const finished = runs.filter((run) => run.state === "complete" || run.state === "failed");
  const failure = finished.find((run) => Number(run.failing) > 0);
  const run = failure ?? finished.find((run) => Number(run.proved) > 0);
  if (!run) return null;
  return {
    run,
    failed: !!failure,
    ...runLink(run),
  };
}

// runs.recent is newest first. Only a pending or conclusive retry of the
// same change can replace the saved run.
export function setupResults(recent: readonly TeamRun[], watchedId: string | null) {
  // The engine gives comparison copies these branch suffixes in env/oracle.go.
  const runs = recent.filter(({ branch }) =>
    !branch.endsWith(" (side-effect baseline)") && !branch.endsWith(" (oracle baseline)"));
  if (watchedId && !runs.some((run) => run.id === watchedId)) watchedId = null;
  let index = watchedId ? runs.findIndex((run) => run.id === watchedId) : 0;
  let current = runs[index];
  if (!current || (!watchedId && !runIsInFlight(current.state))) {
    return { watched: null, result: teamResult(runs), older: null, other: null };
  }
  if (index > 0) {
    const saved = current;
    const newer = runs.slice(0, index).findIndex((run) =>
      run.repository === saved.repository && run.pull_request === saved.pull_request &&
      (saved.pull_request !== null || run.branch === saved.branch) &&
      (runIsInFlight(run.state) || teamResult([run])));
    if (newer >= 0) {
      index = newer;
      current = runs[index]!;
    }
  }
  const result = teamResult([current]);
  return {
    watched: { ...runLink(current), id: current.id, state: current.state },
    result,
    other: !result && !runIsInFlight(current.state) ? teamResult(runs.slice(0, index)) : null,
    older: teamResult(runs.slice(index + 1)),
  };
}
