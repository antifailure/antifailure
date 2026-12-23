import type { ReportCounts } from './states.ts'

/** Policy findings and incomplete load are part of the verdict, not just prose. */
export function countPolicyAndLoad(run: Record<string, unknown>, counts: ReportCounts): void {
  if (run.Findings != null && !Array.isArray(run.Findings)) counts.unverified += 1
  for (const item of Array.isArray(run.Findings) ? run.Findings : []) {
    const finding = item as { Level?: unknown } | null
    switch (finding?.Level) {
      case 'fail':
        counts.failed += 1
        break
      case 'warn':
      case 'ignore':
        break
      default:
        counts.unverified += 1
    }
  }
  countWithoutWorkflows(run, counts)
  if (run.Load == null) return
  if (typeof run.Load !== 'object' || Array.isArray(run.Load)) {
    counts.unverified += 1
    return
  }
  const load = run.Load as { Unavailable?: unknown; Sent?: unknown }
  if (typeof load.Unavailable === 'string' && load.Unavailable !== '') {
    counts.blocked += 1
  } else if (typeof load.Sent !== 'number' || !Number.isFinite(load.Sent) || load.Sent <= 0) {
    counts.unverified += 1
  }
}

/**
 * What verifies a change beside the workflows: the project's own checks, such as
 * its unit tests, and the inspection of its interface.
 *
 * A library declares only checks, so without this a run whose every test passed
 * was told that nothing was verified.
 *
 * A pass does not count when the manifest declares workflows and none came back.
 * The run stopped before it reached the application, and the checks say nothing
 * about that. A failure is left to its finding, which carries the level the
 * project's policy gives it.
 */
function countWithoutWorkflows(run: Record<string, unknown>, counts: ReportCounts): void {
  const workflows = Array.isArray(run.Workflows) ? run.Workflows.length : 0
  const neverReachedTheApplication =
    workflows === 0 && typeof run.Declared === 'number' && run.Declared > 0

  // The engine sets this only when the inspection finished. What it found is in
  // the findings.
  if (run.InterfaceInspected === true && !neverReachedTheApplication) counts.passed += 1

  if (run.Checks == null) return
  if (!Array.isArray(run.Checks)) {
    counts.unverified += 1
    return
  }
  for (const item of run.Checks) {
    switch ((item as { Verdict?: unknown } | null)?.Verdict) {
      case 'pass':
        if (!neverReachedTheApplication) counts.passed += 1
        break
      case 'fail':
        break
      case 'blocked':
        counts.blocked += 1
        break
      default:
        counts.unverified += 1
    }
  }
}
