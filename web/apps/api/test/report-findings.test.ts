import assert from 'node:assert/strict'
import { test } from 'node:test'
import { countPolicyAndLoad } from '../src/github/findings.ts'
import { stateFromReport, type ReportCounts } from '../src/github/states.ts'
import { decodeReport } from '../src/github/lifecycle.ts'

for (const [name, run, expected] of [
  ['policy failure', { Findings: [{ Level: 'fail' }] }, 'failed'],
  ['warning', { Findings: [{ Level: 'warn' }] }, 'passed'],
  ['ignored', { Findings: [{ Level: 'ignore' }] }, 'passed'],
  ['unknown finding', { Findings: [{ Level: 'new-level' }] }, 'unverified'],
  ['malformed finding', { Findings: [null] }, 'unverified'],
  ['malformed list', { Findings: {} }, 'unverified'],
  ['one bad row preserves failure', { Findings: [null, { Level: 'fail' }] }, 'failed'],
  ['incomplete load', { Load: { Sent: 4, Unavailable: 'generator stopped' } }, 'blocked'],
  ['empty load', { Load: { Sent: 0 } }, 'unverified'],
  ['malformed load', { Load: [] }, 'unverified'],
  ['missing count', { Load: {} }, 'unverified'],
  ['NaN count', { Load: { Sent: NaN } }, 'unverified'],
  ['healthy load', { Load: { Sent: 4 } }, 'passed'],
  ['old report without load', {}, 'passed'],
  ['failed finding outranks incomplete load', { Findings: [{ Level: 'fail' }], Load: { Sent: 0, Unavailable: 'stopped' } }, 'failed'],
] as const) {
  test(name, () => {
    const counts: ReportCounts = { passed: 1, failed: 0, flaky: 0, blocked: 0, unverified: 0 }
    countPolicyAndLoad(run, counts)
    assert.equal(stateFromReport(counts), expected)
  })
}

test('the actual callback decoder includes load policy failure', () => {
  const decoded = decodeReport({ Workflows: [{ Verdict: 'pass' }], Findings: [{ Level: 'fail', Rule: 'load_regression' }] })
  assert.equal(stateFromReport(decoded.counts), 'failed')
})

test('the actual callback decoder includes incomplete load', () => {
  const decoded = decodeReport({ Workflows: [{ Verdict: 'pass' }], Load: { Sent: 1, Unavailable: 'interrupted' } })
  assert.equal(stateFromReport(decoded.counts), 'blocked')
})

// What a project that declares only checks sends, with no workflow at all.
const pass = { Name: 'unit-tests', Verdict: 'pass' }
const fail = { Name: 'unit-tests', Verdict: 'fail', ExitCode: 1 }
const blocked = { Name: 'unit-tests', Verdict: 'blocked' }
const failedAt = (Level: string) => [{ Rule: 'check_failed', Level }]
const ready = { answer: 'ready', check_failed: 'fail', unevaluated: 'fail' }
const open = { answer: 'could_not_tell', check_failed: 'fail', unevaluated: 'fail' }
const accepted = { ...open, unevaluated: 'warn', gaps_accepted: true }

type Row = readonly [name: string, run: Record<string, unknown>, state: string, headline?: string]
const table = (title: string, base: Record<string, unknown>, rows: readonly Row[]) => {
  for (const [name, run, state, headline] of rows) {
    test(`${title}: ${name}`, () => {
      const decoded = decodeReport({ ...base, ...run })
      assert.equal(stateFromReport(decoded.counts), state, JSON.stringify(decoded.counts))
      if (headline) assert.equal(decoded.headline, headline)
    })
  }
}

table('checks and no workflow', { Workflows: null, Findings: null, Declared: 0 }, [
  ['every check passed', { Checks: [pass, pass] }, 'passed', '2 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['a check failed', { Checks: [pass, fail], Findings: failedAt('fail') }, 'failed', '1 passed, 1 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['a failure the policy warns about', { Checks: [pass, fail], Findings: failedAt('warn') }, 'passed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. 1 failed check accepted by policy.'],
  ['a failure the policy ignores', { Checks: [pass, fail, fail], conclusion: { ...ready, check_failed: 'ignore' } }, 'passed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. 2 failed checks accepted by policy.'],
  ['the only check failed, and the policy accepts it', { Checks: [fail], Findings: failedAt('warn') }, 'passed', '0 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. 1 failed check accepted by policy.'],
  ['one failure and one check that could not start, both accepted', { Checks: [fail, blocked], conclusion: { ...accepted, check_failed: 'ignore' } }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. 1 failed check accepted by policy. 1 not checked, accepted by policy.'],
  ['an accepted failure when the declared workflows never ran', { Declared: 2, Checks: [fail], Findings: failedAt('warn') }, 'unverified'],
  ['a failure nobody accepted', { Checks: [pass, fail] }, 'unverified'],
  ['a failure nobody accepted, from an engine that says ready', { Checks: [pass, fail], conclusion: ready }, 'unverified'],
  ['a check that could not start', { Checks: [pass, blocked] }, 'blocked', '1 passed, 0 failed, 0 flaky, 1 blocked, 0 unverified.'],
  ['a check that could not start, which the policy accepts', { Checks: [pass, blocked], conclusion: accepted }, 'passed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. 1 not checked, accepted by policy.'],
  ['the same with ignore', { Checks: [pass, blocked], conclusion: { ...accepted, unevaluated: 'ignore' } }, 'passed'],
  ['the policy accepts it and nothing passed', { Checks: [blocked], conclusion: accepted }, 'unverified'],
  ['the policy accepts it and another gap is open', { Checks: [pass, blocked], conclusion: { ...accepted, gaps_accepted: false } }, 'unverified'],
  ['a verdict this build does not know', { Checks: [pass, { Verdict: 'brilliant' }] }, 'unverified'],
  ['a row that is not a check', { Checks: [pass, null] }, 'unverified'],
  ['a list that is not a list', { Checks: {} }, 'unverified'],
  ['no check at all', { Checks: [] }, 'unverified'],
  ['only the interface was inspected', { InterfaceInspected: true }, 'passed'],
  ['the inspection found a defect', { InterfaceInspected: true, Findings: [{ Rule: 'ui.blank_page', Level: 'fail' }] }, 'failed'],
  ['the inspection did not finish', { InterfaceInspected: false }, 'unverified'],
  ['the environment died before the declared workflows', { Declared: 2, Checks: [pass], InterfaceInspected: true }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 2 unverified.'],
  ['a report that does not say how many were declared', { Declared: undefined, Checks: [pass] }, 'unverified'],
  ['a count that is not a number', { Declared: '0', Checks: [pass] }, 'unverified'],
  ['a list of workflows that is not a list', { Workflows: {}, Checks: [pass] }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
])

// One workflow passed, so without the row's own field each of these is green.
table('beside a workflow that passed', { Declared: 1, Workflows: [{ Verdict: 'pass' }] }, [
  ['nothing else', {}, 'passed'],
  ['refused before it started', { Skipped: 'a fork' }, 'blocked'],
  ['the environment did not start', { Stopped: 'the migration failed' }, 'blocked'],
  ['the empty strings an engine writes', { Skipped: '', Stopped: '' }, 'passed'],
  ['two checks did not finish', { unfinished: [{ check: 'a' }, { check: 'b' }] }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 2 unverified.'],
  ['unfinished that is not a list', { unfinished: {} }, 'unverified'],
  ['one of two declared workflows never came back', { Declared: 2 }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['nobody read the masking', { Verification: { Unavailable: 'no connection' } }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['the faults were never injected', { Chaos: { Skipped: 'no container' } }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['the faults were injected', { Chaos: { Skipped: '', Faults: [] } }, 'passed'],
  ['the masking was read', { Verification: { Unavailable: '', Clean: true } }, 'passed'],
  ['an invariant held', { Invariants: [{ Held: true, Error: '' }] }, 'passed'],
  ['an invariant did not hold', { Invariants: [{ Held: false, Error: '' }] }, 'failed'],
  ['an invariant could not be asked', { Invariants: [{ Held: false, Error: 'no table' }] }, 'unverified'],
  ['the same, and the policy accepts it', { Invariants: [{ Held: false, Error: 'no table' }], conclusion: accepted }, 'passed'],
  ['an invariant with no answer and no error', { Invariants: [{ Name: 'x' }] }, 'unverified'],
  ['an invariant that is not a row', { Invariants: [null] }, 'unverified'],
  ['invariants that are not a list', { Invariants: 'x' }, 'unverified'],
  ['the engine says ready', { conclusion: ready }, 'passed'],
  ['the engine could not tell', { conclusion: open }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. The run itself could not tell if this is ready to merge.'],
  ['the engine says not ready', { conclusion: { ...open, answer: 'not_ready' } }, 'failed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified. The run itself says that this is not ready to merge.'],
  ['the engine uses a word this build does not know', { conclusion: { answer: 'fabulous' } }, 'unverified'],
  ['a conclusion that is not one', { conclusion: 'ready' }, 'unverified'],
  ['gaps accepted that this build cannot find', { conclusion: accepted }, 'unverified'],
])

test('a passing check does not lift a workflow without a clean pass', () => {
  const state = (verdict: string) =>
    stateFromReport(decodeReport({ Declared: 1, Workflows: [{ Verdict: verdict }], Checks: [pass] }).counts)
  assert.equal(state('fail'), 'failed')
  assert.equal(state('blocked'), 'blocked')
  assert.equal(state('unverified'), 'unverified')
  assert.equal(state('flaky'), 'unverified')
  assert.equal(state('pass'), 'passed')
})
