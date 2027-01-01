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

// A failed job may never have reached the app. Only a check can say it broke.
export function teamResult(runs: readonly TeamRun[]) {
  const finished = runs.filter((run) => run.state === "complete" || run.state === "failed");
  const failure = finished.find((run) => Number(run.failing) > 0);
  const run = failure ?? finished.find((run) => Number(run.proved) > 0);
  if (!run) return null;
  return {
    run,
    failed: !!failure,
    label: run.repository + (run.pull_request ? ` #${run.pull_request}` : ` · ${run.branch}`),
    href: `/runs?run=${encodeURIComponent(run.id)}`,
  };
}
