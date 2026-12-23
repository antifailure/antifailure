import type { ReportCounts } from './states.ts'

/**
 * The engine's own answer about the run, from `conclusion` in the report. A
 * report without one is from an older engine and is judged by its counts alone.
 */
interface Conclusion {
  answer: ReportCounts['answer']
  /** Every gap behind `could_not_tell` is one that policy.unevaluated accepts. */
  gapsAccepted: boolean
  checkFailed: unknown
  unevaluated: unknown
}

function conclusionOf(run: Record<string, unknown>): Conclusion {
  if (run.conclusion == null) {
    return { answer: undefined, gapsAccepted: false, checkFailed: undefined, unevaluated: undefined }
  }
  const c = run.conclusion as Record<string, unknown>
  return {
    // A word this build does not know is not a yes.
    answer: c.answer === 'ready' || c.answer === 'not_ready' ? c.answer : 'could_not_tell',
    gapsAccepted: c.gaps_accepted === true,
    checkFailed: c.check_failed,
    unevaluated: c.unevaluated,
  }
}

const accepts = (level: unknown) => level === 'warn' || level === 'ignore'

/** A list, or nothing. Anything else is a result that cannot be read. */
function rows(value: unknown, counts: ReportCounts): unknown[] {
  if (value == null) return []
  if (Array.isArray(value)) return value
  counts.unverified += 1
  return []
}

const said = (value: unknown) => typeof value === 'string' && value !== ''

/**
 * Everything in a report that decides the check, beside the workflows and the
 * exploration. The check is never greener than the engine's own answer, and a
 * result the project's policy accepts is accepted here too.
 */
export function countPolicyAndLoad(
  run: Record<string, unknown>,
  counts: ReportCounts,
  comment: ReportCounts['answer'] = undefined,
): void {
  const conclusion = conclusionOf(run)

  // Refused before it started, or stopped before the application was up.
  if (run.Skipped != null && run.Skipped !== '') counts.blocked += 1
  if (run.Stopped != null && run.Stopped !== '') counts.blocked += 1
  for (const _ of rows(run.unfinished, counts)) counts.unverified += 1

  const findings = rows(run.Findings, counts) as ({ Level?: unknown; Rule?: unknown } | null)[]
  for (const finding of findings) {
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

  countInvariants(run, counts, conclusion)
  countChecks(run, counts, conclusion, findings)
  countLoad(run, counts)
  if (run.conclusion == null) {
    countWithoutAnswer(run, counts)
    // Between two versions an engine wrote its answer in the comment alone.
    if (comment) counts.answer = comment
  }

  if (conclusion.answer === 'could_not_tell' && conclusion.gapsAccepted && counts.unchecked) return
  if (conclusion.answer) counts.answer = conclusion.answer
}

/** The gaps that an engine without a conclusion leaves for the reader to see: a
 *  copy whose masking nobody read, faults that were declared and never injected,
 *  and declared workflows that never came back. */
function countWithoutAnswer(run: Record<string, unknown>, counts: ReportCounts): void {
  if (said((run.Verification as { Unavailable?: unknown } | null | undefined)?.Unavailable)) {
    counts.unverified += 1
  }
  if (said((run.Chaos as { Skipped?: unknown } | null | undefined)?.Skipped)) counts.unverified += 1
  const came = Array.isArray(run.Workflows) ? run.Workflows.length : 0
  if (typeof run.Declared === 'number' && run.Declared > came) counts.unverified += run.Declared - came
}

/** An invariant that was shown to be broken is a failure of the change. One that
 *  could not be asked is unverified, unless the project accepts that. */
function countInvariants(run: Record<string, unknown>, counts: ReportCounts, c: Conclusion): void {
  for (const item of rows(run.Invariants, counts)) {
    const invariant = item as { Held?: unknown; Error?: unknown } | null
    if (said(invariant?.Error)) {
      if (accepts(c.unevaluated)) counts.unchecked = (counts.unchecked ?? 0) + 1
      else counts.unverified += 1
    } else if (invariant?.Held === false) {
      counts.failed += 1
    } else if (invariant?.Held !== true) {
      counts.unverified += 1
    }
  }
}

/**
 * The project's own checks, such as its unit tests, and the inspection of its
 * interface.
 *
 * A library declares only checks, so without this a run whose every test passed
 * was told that nothing was verified.
 *
 * With no workflow in the report, a pass counts only when the report says that
 * the manifest declares none. Otherwise the run stopped before it reached the
 * application, and the checks say nothing about that.
 */
function countChecks(
  run: Record<string, unknown>,
  counts: ReportCounts,
  c: Conclusion,
  findings: ({ Level?: unknown; Rule?: unknown } | null)[],
): void {
  const workflows = Array.isArray(run.Workflows) ? run.Workflows.length : 0
  const passesCount = workflows > 0 || run.Declared === 0

  // The engine sets this only when the inspection finished. What it found is in
  // the findings.
  if (run.InterfaceInspected === true && passesCount) counts.passed += 1

  const finding = findings.find((f) => f?.Rule === 'check_failed')
  for (const item of rows(run.Checks, counts)) {
    switch ((item as { Verdict?: unknown } | null)?.Verdict) {
      case 'pass':
        if (passesCount) counts.passed += 1
        break
      case 'fail':
        // One finding stands for every failed check, and carries the level. With
        // `ignore` there is no finding, and the conclusion has the level.
        if (finding?.Level === 'fail') break
        if (accepts(finding ? finding.Level : c.checkFailed)) {
          if (passesCount) counts.acceptedFailures = (counts.acceptedFailures ?? 0) + 1
        } else {
          counts.unverified += 1
        }
        break
      case 'blocked':
        if (accepts(c.unevaluated)) counts.unchecked = (counts.unchecked ?? 0) + 1
        else counts.blocked += 1
        break
      default:
        counts.unverified += 1
    }
  }
}

function countLoad(run: Record<string, unknown>, counts: ReportCounts): void {
  if (run.Load == null) return
  if (typeof run.Load !== 'object' || Array.isArray(run.Load)) {
    counts.unverified += 1
    return
  }
  const load = run.Load as { Unavailable?: unknown; Sent?: unknown }
  if (said(load.Unavailable)) {
    counts.blocked += 1
  } else if (typeof load.Sent !== 'number' || !Number.isFinite(load.Sent) || load.Sent <= 0) {
    counts.unverified += 1
  }
}
