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

// What a project that declares only checks sends, with no workflow at all. The
// second column of each row is what the engine writes beside those checks.
const pass = { Name: 'unit-tests', Verdict: 'pass' }
const fail = { Name: 'unit-tests', Verdict: 'fail', ExitCode: 1 }
const blocked = { Name: 'unit-tests', Verdict: 'blocked' }
for (const [name, run, state, headline] of [
  ['every check passed', { Checks: [pass, pass] }, 'passed', '2 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['a check failed', { Checks: [pass, fail], Findings: [{ Rule: 'check_failed', Level: 'fail' }] }, 'failed', '1 passed, 1 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['a failure the policy accepts, beside a pass', { Checks: [pass, fail], Findings: [{ Rule: 'check_failed', Level: 'warn' }] }, 'passed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['a check that could not start', { Checks: [pass, blocked] }, 'blocked', '1 passed, 0 failed, 0 flaky, 1 blocked, 0 unverified.'],
  ['a verdict this build does not know', { Checks: [pass, { Verdict: 'brilliant' }] }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['a row that is not a check', { Checks: [pass, null] }, 'unverified', '1 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['a list that is not a list', { Checks: {} }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 1 unverified.'],
  ['no check at all', { Checks: [] }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['only the interface was inspected', { InterfaceInspected: true }, 'passed', '1 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['the inspection found a defect', { InterfaceInspected: true, Findings: [{ Rule: 'ui.blank_page', Level: 'fail' }] }, 'failed', '1 passed, 1 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['the inspection did not finish', { InterfaceInspected: false }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
  ['the environment died before the declared workflows', { Declared: 2, Checks: [pass], InterfaceInspected: true }, 'unverified', '0 passed, 0 failed, 0 flaky, 0 blocked, 0 unverified.'],
] as const) {
  test(`checks and no workflow: ${name}`, () => {
    const decoded = decodeReport({ Workflows: null, Findings: null, Declared: 0, ...run })
    assert.equal(stateFromReport(decoded.counts), state)
    assert.equal(decoded.headline, headline)
  })
}

test('a passing check does not lift a workflow that failed or did not run', () => {
  const state = (verdict: string) =>
    stateFromReport(decodeReport({ Declared: 1, Workflows: [{ Verdict: verdict }], Checks: [pass] }).counts)
  assert.equal(state('fail'), 'failed')
  assert.equal(state('blocked'), 'blocked')
  assert.equal(state('unverified'), 'unverified')
  assert.equal(state('pass'), 'passed')
})
