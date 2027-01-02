import { explorationIncomplete } from './exploration.ts'

// PageAlmostEmpty and PageListEmpty in engine/internal/report/samedata.go.
const ALMOST_EMPTY = 'page_empty'
const LIST_EMPTY = 'list_empty'

type Row = Record<string, unknown>
type Kind = 'workflow' | 'check' | 'invariant' | 'migration' | 'load' | 'interface' | 'fault'
type Result = 'pass' | 'fail' | 'flaky' | 'none'

function object(value: unknown): Row | null {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Row : null
}

function count(value: unknown): number | null {
  const n = typeof value === 'string' && /^\d+$/.test(value) ? Number(value) : value
  return typeof n === 'number' && Number.isSafeInteger(n) && n >= 0 ? n : null
}

// These older rules predate the explicit not_checked flag in the engine.
const uncertainFaults = new Set([
  'chaos.recovery.no_crash', 'chaos.recovery.no_replay', 'chaos.recovery.control_unreadable',
  'chaos.integrity.amcheck_unavailable', 'chaos.integrity.checksums_off',
  'chaos.durability.inconsistent_ledger', 'chaos.invariant.already_violated',
  'chaos.invariant.unevaluated', 'chaos.fault.refused', 'chaos.fault.unsafe', 'chaos.fault.not_undone',
])

const amcheckPassed = 'the index verified, with every heap tuple present in it'

// A proof can establish a loss even when another part could not be checked.
function faultResult(fault: Row, invariants: unknown[], reported: Result | undefined) {
  if (fault.Injected !== true || fault.Refused === true) return { broken: false, incomplete: true }
  const recovery = object(fault.Recovery)
  let broken = reported === 'fail'
  // A service fault can finish without a database proof. Its undo still has to finish.
  let incomplete = reported === 'none' || !!fault.Error || fault.Undone === false ||
    (fault.Recovery == null ? fault.Undone !== true : recovery?.Verified !== true) ||
    (fault.Invariants != null && !Array.isArray(fault.Invariants))
  if (recovery) {
    const heap = count(recovery.HeapRows)
    const index = count(recovery.IndexRows)
    if ((count(recovery.Lost) ?? 0) > 0 || (count(recovery.Phantom) ?? 0) > 0 ||
        (typeof recovery.StateAfter === 'string' && recovery.StateAfter !== '' && recovery.StateAfter !== 'in production') ||
        (recovery.Amcheck !== '' && heap !== null && index !== null && heap !== index)) {
      broken = true
    }
    if (recovery.Crashed === false || recovery.Replayed === false || recovery.ChecksumsOn === false ||
        (recovery.Unreachable === true && recovery.Recovered !== true) ||
        recovery.StateAfter === '' || (recovery.Amcheck != null && recovery.Amcheck !== amcheckPassed)) {
      incomplete = true
    }
  }
  for (const value of invariants) {
    const rule = object(value)
    if (!rule || rule.BeforeError || rule.AfterError || rule.BeforeHeld !== true) incomplete = true
    else if (rule.AfterHeld === false) broken = true
    else if (rule.AfterHeld !== true) incomplete = true
  }
  return { broken, incomplete }
}

// Pick fields individually. Even the evidence for a single failed rule can contain customer rows.
export function factsOf(report: unknown) {
  const run = object(report) ?? {}
  const ran: { kind: Kind; name: string; result: Result }[] = []
  const broke: { rule: string; title: string; level: 'fail' | 'warn'; count: number }[] = []
  const warnings: typeof broke = []
  const older: { title: string; count: number }[] = []
  const notChecked: { what: string; reason: string }[] = []
  let cut = false

  function text(value: unknown) {
    if (typeof value !== 'string') return ''
    if (value.length <= 300) return value.trim()
    cut = true
    return value.slice(0, 300).replace(/[\uD800-\uDBFF]$/, '').trim()
  }

  function list(value: unknown): unknown[] {
    if (Array.isArray(value)) return value
    if (value != null) cut = true
    return []
  }

  function add<T>(items: T[], item: T) {
    if (items.length < 200) items.push(item)
    else cut = true
  }

  const seen = new Set<string>()
  const named = new Set<string>()
  const described = new Set<string>()
  const notesSeen = new Set<string>()
  const normalize = (value: string) => value.trim().toLowerCase().replace(/\s+/g, ' ').replace(/[.]$/, '')

  function gap(what: string, reason: string) {
    const key = normalize(what)
    const why = normalize(reason)
    const pair = JSON.stringify([key, why])
    if (seen.has(pair)) return
    if (notChecked.length >= 200) {
      cut = true
      return
    }
    seen.add(pair)
    named.add(key)
    if (why) described.add(why)
    if (what === 'Run note') notesSeen.add(why)
    notChecked.push({ what, reason: reason || 'No result was reported.' })
  }

  function strings(values: unknown) {
    return list(values).filter((v): v is string => {
      if (typeof v === 'string' && v.trim()) return true
      cut = true
      return false
    })
  }

  let checksReported = false

  // The engine emits a single finding for all failed checks. Expand it at
  // its policy level, keeping the summary if any details are missing.
  function* findings() {
    for (const value of list(run.Findings)) {
      const item = object(value)
      if (item?.Rule !== 'check_failed' || item.not_checked === true ||
          (item.Level !== 'fail' && item.Level !== 'warn')) {
        yield item
        continue
      }
      if (checksReported) continue
      checksReported = true
      const names: string[] = []
      for (const row of list(run.Checks)) {
        const check = object(row)
        const name = check?.Verdict === 'fail' && text(check.Name)
        if (name) add(names, name)
      }
      if (names.length < (count(item.Count) || 1)) {
        yield item
        continue
      }
      for (const name of names) yield { Rule: 'check', Level: item.Level, Title: name, older: item.older }
    }
  }

  function record(kind: Kind, name: string, word: unknown, reason: string | null = '') {
    const result = word === 'pass' || word === 'fail' || word === 'flaky' ? word : 'none'
    add(ran, { kind, name, result })
    if (result === 'none' && reason !== null) gap(name, reason)
    if (result === 'fail' && (kind === 'workflow' || (kind === 'check' && !checksReported) || kind === 'invariant')) {
      add(broke, { rule: kind, title: name, level: 'fail', count: 1 })
    }
  }

  const conclusion = object(run.conclusion)
  const answer = conclusion?.answer
  const verification = object(run.Verification)
  const copy = text(run.Golden) || null
  const unavailable = text(verification?.Unavailable)
  const open = strings(verification?.open).length
  const unread = strings(verification?.unread).length
  const data = {
    open, unread,
    source: run.empty_source === true ? 'empty' : copy ? 'copy' : 'unknown',
    copy,
    masking: !verification ? 'unknown' : unavailable || unread ? 'not_read' : !open && verification.Clean === true ? 'verified' : 'open',
    columns: count(verification?.Columns),
    rowsSampled: count(verification?.RowsSampled),
    drafted: run.drafted === true,
    note: text(run.old_database) || null,
  }

  for (const reason of [run.Skipped, run.Stopped]) {
    if (text(reason)) gap('Run', text(reason))
  }
  if (unavailable) gap('Masking', unavailable)
  if (open || unread) {
    const issues = []
    if (open) issues.push(`${open} ${open === 1 ? 'column remains' : 'columns remain'} open.`)
    if (unread) issues.push(`${unread} ${unread === 1 ? 'column was' : 'columns were'} unread.`)
    gap('Masking', issues.join(' '))
  }
  if (explorationIncomplete(run.Exploration)) {
    gap('Exploration', text(object(run.Exploration)?.Unavailable) || 'Some goals had no complete result.')
  }
  const access = text(object(run.AccessProbe)?.Unavailable)
  if (access) gap('Access between users', access)
  else if (object(run.access_not_tested) && !run.Stopped && !run.Skipped) {
    gap('Access between users', 'This run did not try to read one user’s data as another user.')
  }
  const coverage = object(run.coverage)
  const total = count(coverage?.total)
  const exercised = count(coverage?.exercised)
  if (total !== null && exercised !== null && total > exercised) {
    gap('Routes', `${total - exercised} of ${total} routes were not opened.`)
  }

  // A rehearsal and an inspection report their outcome in Findings.
  const faults = new Map<string, Result>()
  const faultGaps = new Set<string>()
  const summaries = new Map<string, string>()
  const failed = new Set<Kind>()
  const unchecked = new Set<Kind>()
  for (const item of findings()) {
    const rule = text(item?.Rule)
    const title = text(item?.Title) || rule
    if (!item || !title) {
      cut = true
      continue
    }
    const kind = rule.startsWith('migration_') ? 'migration'
      : rule.startsWith('ui.') ? 'interface' : rule === 'load_regression' ? 'load' : null
    // Older engines used a suffix. A UI rule can describe a defect in the app itself.
    const missing = rule.startsWith('ui.') ? rule === 'ui.unverified'
      : /(?:^|[._])(?:not_checked|unchecked|unverified|unevaluated|unavailable|unreadable|unmeasured|not_run|incomplete|inconclusive)$/.test(rule)
    const unverified = item.not_checked === true || missing || uncertainFaults.has(rule)
    // The target branch showed the same problem in this run, so the engine
    // leaves the warning out of what this change did. A failure still counts.
    if (item.older === true && item.Level === 'warn' && !unverified) {
      add(older, { title, count: count(item.Count) ?? 1 })
      continue
    }
    const fault = rule.startsWith('chaos.') ? text(item.Where).replace(/^fault /, '') : ''
    if (fault && faults.get(fault) !== 'fail' && (unverified || item.Level === 'fail' || item.Level === 'warn')) {
      faults.set(fault, unverified ? 'none' : 'fail')
    }
    if (unverified) {
      if (kind) unchecked.add(kind)
      if (fault) faultGaps.add(fault)
      if (rule === 'unevaluated' || rule === 'workflows_unverified') summaries.set(rule, title)
      else gap(fault || rule || 'Check', title)
      continue
    }
    if (kind && (item.Level === 'fail' || rule === 'migration_failed')) failed.add(kind)
    if (item.Level === 'fail' || item.Level === 'warn') {
      add(item.Level === 'fail' ? broke : warnings, { rule, title, level: item.Level, count: count(item.Count) ?? 1 })
    } else if (item.Level !== 'ignore') cut = true
  }

  let workflows = 0
  let checks = 0
  let flaky = 0
  for (const [kind, values] of [
    ['workflow', run.Workflows], ['check', run.Checks], ['invariant', run.Invariants],
  ] as const) {
    for (const value of list(values)) {
      const item = object(value)
      const name = text(item?.Name)
      if (!item || !name) {
        cut = true
        continue
      }
      if (kind === 'workflow') {
        workflows++
        if (item.Verdict === 'flaky') flaky++
      }
      if (kind === 'check') checks++
      if (kind === 'invariant') {
        const error = item.Error != null && item.Error !== ''
        record(kind, name, error ? 'none' : item.Held === true ? 'pass' : item.Held === false ? 'fail' : 'none',
          error ? 'The data rule could not be evaluated.' : '')
      } else {
        const word = kind === 'check' && item.Verdict === 'flaky' ? 'none' : item.Verdict
        record(kind, name, word, item.Verdict === 'blocked' ? 'Blocked.' : 'No verified result.')
      }
    }
  }
  for (const value of list(run.MustHappen)) {
    const write = object(value)
    const name = text(write?.Name)
    if (!write || !name) {
      cut = true
      continue
    }
    const result = write.Unavailable === true ? 'none'
      : write.Happened === true ? 'pass' : write.Happened === false ? 'fail' : 'none'
    // Findings already apply the configured severity for missing writes.
    add(ran, { kind: 'check', name, result })
    if (result === 'none') gap(name, 'The expected write could not be verified.')
  }
  const missing = (count(run.Declared) ?? 0) - workflows
  if (missing > 0) gap('Workflows', `${missing} returned no result.`)

  if (flaky) gap('Workflows', `${flaky} ${flaky === 1 ? 'task gave' : 'tasks gave'} different results across attempts.`)
  if (text(run.nothing_to_check)) gap('Checks', text(run.nothing_to_check))
  else if (count(run.Declared) === 0 && !workflows && !checks && run.InterfaceInspected !== true &&
      !run.Skipped && !run.Stopped) gap('Workflows', 'No tasks were declared.')

  // A page that is suddenly empty is a question for a person. The page address stays out.
  const emptied = { page: 0, list: 0 }
  for (const value of list(run.page_changes)) {
    const kind = text(object(value)?.kind ?? object(value)?.Kind)
    if (kind === ALMOST_EMPTY) emptied.page++
    if (kind === LIST_EMPTY) emptied.list++
  }
  for (const [what, n] of Object.entries(emptied)) {
    if (n) gap('Pages', `${n} ${what}${n === 1 ? ' is' : 's are'} empty with this change. Somebody has to say whether that is right.`)
  }

  const migration = object(run.Migration)
  if (migration) {
    const tool = text(migration.Tool)
    const measured = tool || count(migration.Pending) !== null ||
      (typeof migration.TotalMS === 'number' && migration.TotalMS > 0)
    // Skipped already includes files edited after they ran.
    const skipped = Math.max(count(migration.Skipped) ?? 0, count(migration.edited) ?? 0)
    const result = failed.has('migration') ? 'fail' :
      skipped || unchecked.has('migration') || !measured ? 'none' : 'pass'
    const reason = skipped ? `${skipped} migration ${skipped === 1 ? 'file was' : 'files were'} not checked.`
      : unchecked.has('migration') ? null : 'The migration check returned no measurements.'
    record('migration', tool || 'Migrations', result, reason)
    if (result === 'fail' && skipped) gap(tool || 'Migrations', reason!)
  }
  const load = object(run.Load)
  if (load) {
    const left = count(load.LeftOut) ?? 0
    if (left) gap('Load test', `${left} ${left === 1 ? 'page was' : 'pages were'} left out.`)
    for (const route of strings(load.Refused)) gap(text(route), 'This route was not marked safe for load testing.')
    const reason = text(load.Unavailable)
    const sent = (count(load.Sent) ?? 0) > 0
    const regressed = failed.has('load') || list(load.Regressed).some((route) => typeof route === 'string' && route !== '')
    record('load', 'Load test', reason || !sent ? 'none' : regressed ? 'fail' : 'pass', reason || 'The load test sent no requests.')
  }
  if (run.InterfaceInspected === true) {
    const result = failed.has('interface') ? 'fail' : unchecked.has('interface') ? 'none' : 'pass'
    record('interface', 'Interface inspection', result, null)
  }
  const chaos = object(run.Chaos)
  if (text(chaos?.Skipped)) gap('Failure tests', text(chaos?.Skipped))
  for (const value of list(chaos?.Faults)) {
    const fault = object(value)
    const name = text(fault?.Name)
    if (!fault || !name) {
      cut = true
      continue
    }
    const reported = faults.get(name)
    const { broken, incomplete } = faultResult(fault, list(fault.Invariants), reported)
    record('fault', name, broken ? 'fail' : incomplete ? 'none' : 'pass', null)
    if (incomplete && !faultGaps.has(name)) gap(name, 'Recovery could not be verified.')
    if (broken && reported !== 'fail') {
      add(broke, { rule: 'fault', title: name, level: 'fail', count: 1 })
    }
  }

  // A note can arrive through the run, the rehearsal and the database checks.
  for (const notes of [run.Notes, migration?.Notes, migration?.RecordNotes, object(run.Insights)?.Missing]) {
    for (const note of strings(notes)) gap('Run note', text(note))
  }
  for (const entries of [run.unfinished, conclusion?.unfinished, conclusion?.gaps]) {
    for (const value of list(entries)) {
      const entry = object(value)
      const what = text(entry?.check) || text(entry?.what) || text(value)
      const reason = text(entry?.reason)
      if (!what) cut = true
      else if (!named.has(normalize(what)) && !described.has(normalize(what)) &&
          !notesSeen.has(normalize(reason))) gap(what, reason)
    }
  }
  for (const [rule, title] of summaries) {
    const counted = rule === 'unevaluated'
      ? ran.some(r => (r.kind === 'invariant' || r.kind === 'check') && r.result === 'none')
      : missing > 0 || named.has('workflows') || ran.some(r => r.kind === 'workflow' && r.result === 'none')
    if (!counted && !named.has(rule) && !described.has(normalize(title))) gap(rule, title)
  }
  if (!notChecked.length && answer === 'could_not_tell') gap('Run', 'The run could not give a definite answer.')

  for (const warning of warnings) add(broke, warning)
  return {
    answer: run.conclusion == null ? null : answer === 'ready' || answer === 'not_ready' ? answer : 'could_not_tell',
    data, ran, broke, older, notChecked, cut,
  }
}
