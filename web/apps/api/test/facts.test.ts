import assert from 'node:assert/strict'
import { readFile } from 'node:fs/promises'
import { test } from 'node:test'
import { factsOf } from '../src/github/facts.ts'

test('the engine supplies the answer, even when a check passed beside a failure', async () => {
  const cases = JSON.parse(await readFile(new URL('./fixtures/engine-reports/conclusions.json', import.meta.url), 'utf8'))
  assert.ok(cases.length > 1)
  for (const { name, report } of cases) {
    const facts = factsOf(report)
    assert.equal(facts.answer, report.conclusion?.answer ?? null, name)
    assert.deepEqual(facts.ran.filter(r => r.kind === 'workflow').map(r => r.name),
      (report.Workflows ?? []).map((r: { Name: string }) => r.Name), name)
  }
  assert.equal(factsOf({}).answer, null)
  assert.equal(factsOf({ conclusion: { answer: 'new' } }).answer, 'could_not_tell')
})

for (const level of ['fail', 'warn']) {
  test(`a failed check appears once at its policy level: ${level}`, async () => {
    const cases = JSON.parse(await readFile(new URL('./fixtures/engine-reports/conclusions.json', import.meta.url), 'utf8'))
    const { report } = cases.find(({ name }: { name: string }) => name === `${level}, checks: only a failed one`)
    const facts = factsOf(report)
    assert.deepEqual(facts.broke, [{ rule: 'check', title: 'lint', level, count: 1 }])
    assert.deepEqual(facts.ran, [{ kind: 'check', name: 'lint', result: 'fail' }])
    assert.equal(facts.answer, level === 'fail' ? 'not_ready' : 'ready')
  })
}

test('one summary covers multiple failed checks and survives missing details', () => {
  const Findings = [{ Rule: 'check_failed', Level: 'warn', Count: 2, Title: '2 checks failed.' }]
  const Checks = ['lint', 'unit'].map(Name => ({ Name, Verdict: 'fail' }))
  assert.deepEqual(factsOf({ Findings, Checks }).broke, [
    { rule: 'check', title: 'lint', level: 'warn', count: 1 },
    { rule: 'check', title: 'unit', level: 'warn', count: 1 },
  ])
  for (const partial of [[], Checks.slice(0, 1)]) {
    assert.deepEqual(factsOf({ Findings, Checks: partial }).broke, [
      { rule: 'check_failed', title: '2 checks failed.', level: 'warn', count: 2 },
    ])
  }
})

test('bad elements leave the rest visible and private evidence stays out', () => {
  const facts = factsOf({
    Golden: 'copy-1', drafted: true, old_database: 'Earlier version',
    Verification: { Clean: true, Columns: 3, RowsSampled: '42', Unavailable: 'Offline' },
    Skipped: 'Skipped', Stopped: 'Stopped', unfinished: [null, { check: 'Restore', reason: 'Late' }],
    Declared: 3, Workflows: [null, { Name: 'Buy', Verdict: 'fail', Detail: 'SECRET' }, { Name: 'View', Verdict: 'flaky' }],
    Checks: [42, { Name: 'Unit', Verdict: 'fail' }, { Name: 'New', Verdict: 'future' }],
    Invariants: [[], { Name: 'Total', Held: false, Columns: ['SECRET'], Rows: [['SECRET']] },
      { Name: 'Count', Held: true, Error: 'SECRET' }],
    Findings: [false, { Rule: 'lint', Level: 'warn', Count: 2, Title: 'Lint', Quoted: 'SECRET', Detail: 'SECRET' },
      { Rule: 'gap', Level: 'fail', Title: 'No sample', not_checked: true }],
    Exploration: { Unavailable: 'No browser' }, Load: { Unavailable: 'No traffic' },
    Migration: { Tool: 'SQL', Pending: 1 }, InterfaceInspected: true, Notes: [{}, 'No baseline'],
  })
  assert.doesNotMatch(JSON.stringify(facts), /SECRET/)
  assert.deepEqual(facts.data, { source: 'copy', copy: 'copy-1', masking: 'not_read', columns: 3,
    open: 0, unread: 0, rowsSampled: 42, drafted: true, note: 'Earlier version' })
  assert.deepEqual(facts.ran.map(r => r.result), ['fail', 'flaky', 'fail', 'none', 'fail', 'none', 'pass', 'none', 'pass'])
  assert.deepEqual(facts.broke.map(b => b.title), ['Buy', 'Unit', 'Total', 'Lint'])
  assert.equal(facts.broke[3]?.count, 2)
  for (const what of ['Restore', 'Masking', 'Exploration', 'gap', 'Workflows', 'Count', 'New', 'Load test', 'Run note']) {
    assert.ok(facts.notChecked.some(g => g.what === what), what)
  }
  assert.equal(facts.notChecked.filter(g => g.what === 'Run').length, 2)
})

test('unknown data stays unknown and summaries are bounded', () => {
  assert.equal(factsOf(null).data.source, 'unknown')
  assert.equal(factsOf({ Verification: null }).data.masking, 'unknown')
  assert.equal(factsOf({ Verification: { Clean: true } }).data.masking, 'verified')
  assert.equal(factsOf({ Verification: { Clean: false } }).data.masking, 'open')
  assert.equal(factsOf({ Verification: { Clean: true, unread: ['a'] } }).data.masking, 'not_read')
  assert.equal(factsOf({ empty_source: true, Golden: 'copy' }).data.source, 'empty')
  assert.equal(factsOf({ Golden: 'a'.repeat(301) }).cut, true)
  const facts = factsOf({ Workflows: Array(201).fill({ Name: 'a'.repeat(301), Verdict: 'fail' }),
    Notes: Array.from({ length: 201 }, (_, i) => 'Note ' + i) })
  assert.equal(facts.cut, true)
  for (const list of [facts.ran, facts.broke, facts.notChecked]) assert.equal(list.length, 200)
  assert.equal(facts.ran[0]?.name.length, 300)
  for (const Verdict of ['blocked', 'unverified', 'other']) {
    assert.equal(factsOf({ Workflows: [{ Name: 'Buy', Verdict }] }).ran[0]?.result, 'none')
  }
})

test('warnings cannot crowd a failed check out of what broke', () => {
  for (const length of [199, 200]) {
    const facts = factsOf({
      Findings: Array.from({ length }, (_, i) => ({ Title: 'Warning ' + i, Level: 'warn' })),
      Checks: [{ Name: 'Unit', Verdict: 'fail' }],
    })
    assert.equal(facts.ran[0]?.result, 'fail')
    assert.equal(facts.broke[0]?.title, 'Unit')
    assert.equal(facts.broke.length, 200)
    assert.equal(facts.broke.at(-1)?.title, 'Warning 198')
    assert.equal(facts.cut, length === 200)
  }
})

test('a rehearsal or an inspection can finish without passing', () => {
  const facts = factsOf({
    Migration: { Tool: 'SQL', Pending: 1 }, InterfaceInspected: true,
    Findings: [
      { Rule: 'migration_not_checked', Level: 'fail', not_checked: true },
      { Rule: 'ui.code_not_checked', Level: 'fail' },
      { Rule: 'security.authz.unverified', Level: 'warn' },
    ],
  })
  assert.deepEqual(facts.ran.map(item => item.result), ['none', 'fail'])
  assert.deepEqual(facts.broke.map(item => item.rule), ['ui.code_not_checked'])
  assert.ok(facts.notChecked.some(item => item.what === 'security.authz.unverified'))
  const failed = factsOf({ Migration: { Pending: 1 }, Findings: [{ Rule: 'migration_failed', Level: 'fail' }] })
  assert.equal(failed.ran[0]?.result, 'fail')
})

test('selecting and ordering tasks is not evidence that they ran', () => {
  const report = { Declared: 2, Workflows: [{ Name: 'Save', Verdict: 'pass' }] }
  assert.deepEqual(factsOf({
    ...report,
    scope: 'feature:private',
    decisions: [{ action: 'Start task 2 in position 2', why: 'private reason' }],
  }), factsOf(report))
})

const engine = (file: string) =>
  readFile(new URL('../../../../engine/internal/report/' + file, import.meta.url), 'utf8')

test('every Go Run field has a reader or a reason to stay out', async () => {
  const source = await engine('report.go')
  const body = /type Run struct \{([\s\S]*?)\n\}/.exec(source)?.[1]
  assert.ok(body)
  const omitted: Record<string, string> = {
    Scope: 'The requested scope can name a private feature. Results show what actually ran.',
    Decisions: 'Reasons for choosing tasks belong in the full report, not the list of results.',
    RequiredBlocked: 'The count controls readiness. Each blocked task supplies its own gap.',
    Environment: 'Already stored alongside facts.',
    URL: 'Preview addresses expire and can carry credentials.',
    Branch: 'The pull request supplies the branch.',
    Commit: 'The generation identifies the commit.',
    Egress: 'Host lists are private. Findings carry the checks.',
    Cleanup: 'Resource details and errors stay out. Findings carry failures.',
    Duration: 'Already stored alongside facts.',
    Phases: 'Timing breakdowns are outside the check summary.',
    Compared: 'Branch comparisons belong to check history.',
    Since: 'Historical explanations belong to check history.',
    DocsBase: 'Link configuration is not a result.',
    DeclaredRules: 'Unfinished identifies each missing database check and why it stopped.',
    EffectsPassed: 'The table total does not identify individual checks.',
    EffectsFailed: 'Findings carry missing effects at the configured level.',
    EffectsUnknown: 'The table total cannot distinguish a skipped check from an error.',
    ReplayCommand: 'Local commands do not belong in stored facts.',
    ReplaySummary: 'Replay instructions and free text stay in the rendered report.',
  }
  const fields = new Map<string, string>()
  for (const line of body.split('\n')) {
    if (!line.trim() || line.trim().startsWith('//')) continue
    const names = /^\s*([A-Z]\w*(?:,\s*[A-Z]\w*)*)\s+/.exec(line)?.[1]
    assert.ok(names, line)
    for (const name of names.split(/,\s*/)) {
      fields.set(name, /json:"([^,"]+)/.exec(line)?.[1] || name)
    }
  }
  assert.ok(fields.size >= 30)
  const read = new Set<string>()
  factsOf(new Proxy({}, { get(_, key) { read.add(String(key)); return undefined } }))
  for (const [field, key] of fields) {
    assert.ok(read.has(key) || omitted[field], 'No decision for Run.' + field)
  }
  for (const field of Object.keys(omitted)) {
    assert.ok(fields.has(field) && !read.has(fields.get(field)!), 'Stale omission for ' + field)
  }
})

test('each gap kind in the engine has a report that produces that gap', async () => {
  const cases: Record<string, [unknown, string]> = {
    gapSkipped: [{ Skipped: 'Refused' }, 'Refused'],
    gapStopped: [{ Stopped: 'Stopped' }, 'Stopped'],
    gapUnfinished: [{ unfinished: [{ check: 'Restore' }] }, 'Restore'],
    gapNotCompared: [{ unfinished: [{ check: 'Problems not compared', reason: 'The manifest changed' }] }, 'The manifest changed'],
    gapNeverRan: [{ Declared: 2 }, '2 returned'],
    gapNoWorkflow: [{ Declared: 0 }, 'No tasks'],
    gapWorkflow: [{ Workflows: [{ Name: 'Buy', Verdict: 'blocked' }] }, 'Buy'],
    gapFlaky: [{ Workflows: [{ Name: 'Buy', Verdict: 'flaky' }] }, 'different results'],
    gapCheck: [{ Checks: [{ Name: 'Unit', Verdict: 'flaky' }] }, 'Unit'],
    gapInvariant: [{ Invariants: [{ Name: 'Balance', Error: 'private' }] }, 'Balance'],
    gapLoad: [{ Load: { Sent: 0 } }, 'no requests'],
    gapExploration: [{ Exploration: { Declared: ['Buy'], Results: [] } }, 'Exploration'],
    gapMasking: [{ Verification: { Unavailable: 'Offline' } }, 'Offline'],
    gapChaos: [{ Chaos: { Skipped: 'No time' } }, 'No time'],
    gapFault: [{ Chaos: { Faults: [{ Name: 'Restart', Injected: false }] } }, 'Restart'],
    gapFinding: [{ Findings: [{ Rule: 'audit', not_checked: true }] }, 'audit'],
    gapNote: [{ Notes: ['No baseline'] }, 'No baseline'],
    gapOldRunner: [{ Notes: ['The browser checks did not run with the runner that came with this af'] }, 'browser checks'],
    gapExpectedNote: [{ Notes: ['no baseline, so query counts are not compared'] }, 'query counts'],
    gapExpectedChecks: [{ Findings: [{ Rule: 'chaos.integrity.checksums_off', Level: 'warn' }] }, 'checksums_off'],
    gapRoutes: [{ coverage: { total: '7', exercised: 2 } }, '5 of 7'],
    gapAccess: [{ access_not_tested: {} }, 'Access between users'],
  }
  const source = await engine('gaps.go')
  const kinds = [...source.matchAll(/^\s*(gap\w+)\s+gapKind\s*=/gm)].map(m => m[1]!)
  assert.deepEqual(kinds.sort(), Object.keys(cases).sort())
  for (const [kind, [report, phrase]] of Object.entries(cases)) {
    const gaps = factsOf(report).notChecked
    assert.ok(gaps.some(g => (g.what + ' ' + g.reason).includes(phrase)), kind)
  }
})

test('a warning the target branch had too stays out of what broke', async () => {
  // The engine keeps a failure in its count even when the problem is older.
  assert.match(await engine('policy.go'), /case LevelWarn:\s+if !f\.Older \{\s+warn\+\+/)
  const facts = factsOf({
    InterfaceInspected: true,
    Findings: [
      { Rule: 'ui.label', Title: 'No label', Level: 'warn', Count: 2, Detail: 'SECRET', older: true },
      { Rule: 'ui.contrast', Title: 'Low contrast', Level: 'warn', older: false },
      { Rule: 'ui.script_error', Title: 'Script error', Level: 'fail', older: true },
      { Rule: 'ui.unverified', Title: 'Not opened', Level: 'warn', older: true },
      { Rule: 'chaos.recovery.replay_short', Where: 'fault Restart', Title: 'Short', Level: 'warn', older: true },
    ],
    Chaos: { Faults: [{ Name: 'Restart', Injected: true, Undone: true }] },
  })
  assert.deepEqual(facts.older, [{ title: 'No label', count: 2 }, { title: 'Short', count: 1 }])
  assert.deepEqual(facts.broke.map(b => b.title), ['Script error', 'Low contrast'])
  assert.deepEqual(facts.notChecked.map(g => g.reason), ['Not opened'])
  assert.equal(facts.ran.find(r => r.kind === 'fault')?.result, 'pass')
  assert.equal(facts.cut, false)
  assert.doesNotMatch(JSON.stringify(facts), /SECRET/)
  assert.deepEqual(factsOf({}).older, [])
})

test('a page that is empty now is a question, and its address stays out', async () => {
  const source = await engine('samedata.go')
  const kinds = ['PageAlmostEmpty', 'PageListEmpty'].map((name) => new RegExp(name + '\\s+= "(\\w+)"').exec(source)?.[1])
  assert.ok(kinds[0] && kinds[1])
  const facts = factsOf({ page_changes: [
    { kind: kinds[0], page: '/private-page' }, { kind: kinds[1], page: '/private-list' }, { kind: kinds[1] },
    { kind: 'value', before: '1', after: '2' }, null,
  ] })
  assert.deepEqual(facts.notChecked, [
    { what: 'Pages', reason: '1 page is empty with this change. Somebody has to say whether that is right.' },
    { what: 'Pages', reason: '2 lists are empty with this change. Somebody has to say whether that is right.' },
  ])
  assert.doesNotMatch(JSON.stringify(facts), /private/)
})

test('a failed migration stays failed when other files were skipped', () => {
  const facts = factsOf({ Migration: { Tool: 'Rails', Skipped: 2 }, Findings: [{ Rule: 'migration_failed', Level: 'fail' }] })
  assert.equal(facts.ran[0]?.result, 'fail')
  assert.deepEqual(facts.notChecked, [{ what: 'Rails', reason: '2 migration files were not checked.' }])
})

test('edited migrations are included in the skipped count and never pass', () => {
  for (const fields of [{ Skipped: 3 }, { edited: 3 }, { Skipped: 3, edited: 2 }]) {
    const facts = factsOf({ Migration: { Tool: 'Rails', Pending: 4, ...fields } })
    assert.equal(facts.ran[0]?.result, 'none')
    assert.deepEqual(facts.notChecked, [{ what: 'Rails', reason: '3 migration files were not checked.' }])
  }
})

test('notes arrive once and a summary never hides a different unfinished check', () => {
  const facts = factsOf({
    Notes: ['No baseline'], Migration: { Pending: 0, Notes: [null, 'No baseline', 'No timing'],
      RecordNotes: [null, 'No comparison'] },
    Insights: { Missing: ['No timing', null, 'No statistics'] },
    Checks: [{ Name: 'Unit', Verdict: 'blocked' }],
    Findings: [{ Rule: 'unevaluated', Level: 'fail' }],
    unfinished: [{ check: 'Unit', reason: 'No runner' }, { check: 'Other', reason: 'Late' },
      { check: 'Third', reason: 'Late' }],
    conclusion: { answer: 'could_not_tell', gaps: [{ what: 'Other', reason: 'Late' }, 'No timing'] },
  })
  assert.deepEqual(facts.notChecked.map(g => g.reason),
    ['Blocked.', 'No baseline', 'No timing', 'No comparison', 'No statistics', 'Late', 'Late'])
  assert.equal(facts.broke.length, 0)
  assert.equal(factsOf({ conclusion: { answer: 'could_not_tell' } }).notChecked.length, 1)
})

test('a partial load records omitted pages and each refused route, even if requests ran', () => {
  const facts = factsOf({ Load: { LeftOut: '2', Sent: 10, Refused: ['/one', null, '/two'] } })
  assert.deepEqual(facts.notChecked.map(g => g.what), ['Load test', '/one', '/two'])
  assert.match(facts.notChecked[0]!.reason, /2 pages/)
  assert.equal(factsOf({ Load: { Sent: 10 } }).notChecked.length, 0)
})

test('access, exploration and a change needing no checks are separate decisions', () => {
  const access = { access_not_tested: {}, AccessProbe: { Unavailable: 'Missing account' } }
  assert.deepEqual(factsOf(access).notChecked, [{ what: 'Access between users', reason: 'Missing account' }])
  assert.equal(factsOf({ Stopped: 'Stopped', access_not_tested: {} }).notChecked.length, 1)
  assert.deepEqual(factsOf({ Declared: 0, nothing_to_check: 'Only prose' }).notChecked,
    [{ what: 'Checks', reason: 'Only prose' }])
  assert.equal(factsOf({ Declared: 0, InterfaceInspected: true }).notChecked.length, 0)
  const goal = { name: 'Buy', outcome: { verdict: 'pass' }, visited: ['/'], evidence: { trace: 'private' } }
  const report = (Results: unknown[]) => factsOf({ Exploration: { Declared: ['Buy'], Results } })
  assert.equal(report([goal]).notChecked.length, 0)
  for (const results of [[goal, goal], [null, goal], [{ ...goal, evidence: {} }]]) {
    assert.equal(report(results).notChecked[0]?.what, 'Exploration')
  }
  assert.equal(factsOf({ coverage: { total: 2, exercised: 2 } }).notChecked.length, 0)
})

test('masking records counts and all evidence, SQL, errors and column names stay private', () => {
  const facts = factsOf({
    Verification: { Clean: true, open: ['SECRET.open', null], unread: ['SECRET.a', 1, 'SECRET.b'],
      Findings: ['SECRET.finding'] },
    Migration: { Pending: 1, Slowest: [{ SQL: 'SELECT SECRET' }], Locks: [{ Table: 'SECRET' }] },
    Insights: { Slowest: 'SELECT SECRET' },
    access_not_tested: { persona: 'SECRET', block: 'SECRET' },
    Exploration: { Declared: ['Buy'], Results: [{ evidence: { trace: 'SECRET' } }] },
    Chaos: { Faults: [null, { Name: 'Restart', Injected: true, Error: 'SECRET', Evidence: 'SECRET',
      Recovery: { Amcheck: 'SECRET', Verified: false },
      Invariants: [{ BeforeHeld: true, AfterHeld: false, BeforeError: 'SECRET', AfterError: 'SECRET',
        Rows: [['SECRET']], Columns: ['SECRET'], Description: 'SELECT SECRET' }] }] },
  })
  assert.equal(facts.data.open, 1)
  assert.equal(facts.data.unread, 2)
  assert.notEqual(facts.data.masking, 'verified')
  assert.match(facts.notChecked.find(g => g.what === 'Masking')!.reason, /1 column.*2 columns/)
  assert.doesNotMatch(JSON.stringify(facts), /SECRET|SELECT/)
  assert.equal(factsOf({ Verification: { Clean: true, open: ['private'] } }).data.masking, 'open')
})

test('failure tests distinguish proof, loss and missing proof independently', () => {
  const good = { Verified: true, Crashed: true, Replayed: true, ChecksumsOn: true,
    StateAfter: 'in production', Amcheck: 'the index verified, with every heap tuple present in it',
    HeapRows: 5, IndexRows: 5, Lost: 0, Phantom: 0 }
  const fault = { Name: 'Restart', Injected: true, Undone: true, Recovery: good }
  const read = (changes: object) => factsOf({ Chaos: { Faults: [{ ...fault, ...changes }] } })
  for (const changes of [{}, { Recovery: null }, { Invariants: [{ BeforeHeld: true, AfterHeld: true }] }]) {
    assert.deepEqual(read(changes).ran, [{ kind: 'fault', name: 'Restart', result: 'pass' }])
  }
  for (const changes of [
    { Injected: false }, { Refused: true }, { Error: 'private' }, { Undone: false },
    ...[{ Verified: false }, { Crashed: false }, { Replayed: false }, { ChecksumsOn: false },
      { StateAfter: '' }, { Unreachable: true, Recovered: false }, { Amcheck: 'private' }].map(fields => ({ Recovery: { ...good, ...fields } })),
    ...[{ BeforeHeld: false }, { BeforeError: 'private' }, { AfterError: 'private' }]
      .map(fields => ({ Invariants: [{ BeforeHeld: true, AfterHeld: false, ...fields }] })),
  ]) {
    const facts = read(changes)
    assert.equal(facts.ran[0]?.result, 'none')
    assert.equal(facts.notChecked[0]?.what, 'Restart')
    assert.equal(facts.broke.length, 0)
    assert.doesNotMatch(JSON.stringify(facts), /private/)
  }
  const partial = read({ Recovery: { ...good, Verified: false, Lost: 1 } })
  assert.equal(partial.ran[0]?.result, 'fail')
  assert.equal(partial.broke.length, 1)
  assert.equal(partial.notChecked.length, 1)
  for (const changes of [
    { Invariants: [null, { BeforeHeld: true, AfterHeld: false }] },
    ...[{ Lost: '1' }, { Phantom: 2 }, { IndexRows: 4 }, { StateAfter: 'shut down' }]
      .map(fields => ({ Recovery: { ...good, ...fields } })),
  ]) {
    const facts = read(changes)
    assert.equal(facts.ran[0]?.result, 'fail')
    assert.equal(facts.broke[0]?.title, 'Restart')
  }
})

test('a finding about one fault is counted once and leaves the others alone', () => {
  for (const Rule of ['chaos.recovery.no_crash', 'chaos.recovery.no_replay',
    'chaos.integrity.checksums_off', 'chaos.durability.inconsistent_ledger',
    'chaos.invariant.already_violated', 'chaos.fault.refused', 'chaos.fault.unsafe',
    'chaos.fault.not_undone', 'chaos.recovery.replay_short']) {
    const broken = Rule === 'chaos.recovery.replay_short'
    const facts = factsOf({
      Findings: [{ Rule, Where: 'fault First', Title: 'Reported once', Level: 'fail' }],
      Chaos: { Faults: ['First', 'Second'].map(Name => ({ Name, Injected: true, Undone: true })) },
    })
    assert.deepEqual(facts.ran.map(r => r.result), [broken ? 'fail' : 'none', 'pass'])
    assert.equal(facts.notChecked.length, broken ? 0 : 1)
    assert.equal(facts.broke.length, broken ? 1 : 0)
  }
})

test('named database checks show the observed result and required counts add no executions', () => {
  const facts = factsOf({ requiredBlocked: 2, MustHappen: [
    { Name: 'order', Happened: true }, { Name: 'receipt', Happened: false },
    { Name: 'refund', Happened: false, Unavailable: true },
  ] })
  assert.deepEqual(facts.ran.map(item => [item.name, item.result]), [
    ['order', 'pass'], ['receipt', 'fail'], ['refund', 'none'],
  ])
  assert.deepEqual(facts.broke, [])
  for (const Level of ['warn', 'fail']) {
    const policy = factsOf({ MustHappen: [{ Name: 'receipt', Happened: false }],
      Findings: [{ Rule: 'must_happen', Title: 'Missing receipt', Level }] })
    assert.deepEqual(policy.broke.map(item => item.level), [Level])
  }
  assert.ok(facts.notChecked.some(item => item.what === 'refund'))
})
