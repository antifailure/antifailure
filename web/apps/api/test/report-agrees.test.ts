// The comment and the check on a pull request must not disagree in the direction
// of green. The engine writes the comment, this control plane decides the check,
// and the reports here are the engine's own bytes: hosted_report_test.go in
// engine/internal/cli writes them and fails when they are old.

import assert from 'node:assert/strict'
import { readFileSync, writeFileSync } from 'node:fs'
import { test } from 'node:test'
import { decodeReport, titleFacts } from '../src/github/lifecycle.ts'
import { ACCEPTED_TITLE, checkOutputFor, PARTLY_TITLE } from '../src/github/render.ts'
import { stateFromReport } from '../src/github/states.ts'

interface Row {
  name: string
  heading: string
  fails: boolean
  report: Record<string, unknown> & { conclusion: { gaps_accepted?: boolean } }
}
const file = new URL('./fixtures/engine-reports/conclusions.json', import.meta.url)
const reports = JSON.parse(readFileSync(file, 'utf8')) as Row[]

const hosted = (report: unknown) => {
  const { counts } = decodeReport(report)
  const state = stateFromReport(counts)
  const { title } = checkOutputFor({
    state, ...titleFacts(counts), timedOut: false, headSha: 'a'.repeat(40), attempt: 1, detail: null,
    reportMarkdown: null, envId: null, teardown: 'none', consoleBase: null, checksUnavailable: null,
  })
  return { green: state === 'passed', title, state }
}

test('the reports hold every answer, and both colours', () => {
  assert.deepEqual([...new Set(reports.map((r) => r.heading))].sort(), [
    'Could not tell if this is ready to merge', 'Not ready to merge', 'Ready to merge',
  ])
  assert.ok(reports.length > 100, `${reports.length} reports`)
  assert.ok(reports.some((r) => hosted(r.report).green) && reports.some((r) => !hosted(r.report).green))
})

for (const row of reports) {
  test(`never greener than the comment: ${row.name}`, () => {
    const { green, title, state } = hosted(row.report)
    if (!green) return
    assert.equal(row.fails, false, 'green over a run that failed')
    if (row.heading === 'Ready to merge') return
    assert.equal(row.report.conclusion.gaps_accepted, true, `${state} under "${row.heading}"`)
    assert.equal(title, ACCEPTED_TITLE)
  })
}

// The comment's first line and the title of the check, side by side, for a person
// to read. AF_WRITE_TABLE=1 writes the file again.
test('the table of comment and check is the one that was read', () => {
  const lines = reports.map((r) => {
    const { title, green } = hosted(r.report)
    return `| ${r.name} | ${r.heading} | ${title} | ${green ? 'yes' : 'no'} |`
  })
  const text = ['| policy, run | the comment says | the check says | merges |', '| --- | --- | --- | --- |', ...lines, ''].join('\n')
  const table = new URL('./fixtures/engine-reports/conclusions-table.md', import.meta.url)
  if (process.env.AF_WRITE_TABLE) writeFileSync(table, text)
  assert.equal(text, readFileSync(table, 'utf8').replaceAll('\r\n', '\n'))
})

test('the check never holds a change that the comment calls ready', () => {
  const held = reports.filter((r) => r.heading === 'Ready to merge' && !hosted(r.report).green).map((r) => r.name)
  assert.deepEqual(held, [])
})

test('the title does not say that nothing was verified when something passed', () => {
  const partly = reports.filter((r) => hosted(r.report).title === PARTLY_TITLE)
  assert.ok(partly.length > 0)
  for (const r of reports) {
    const { counts } = decodeReport(r.report)
    const { title } = hosted(r.report)
    const nothing = /^(Nothing was verified|Blocked before)/.test(title)
    assert.ok(!(nothing && counts.passed > 0), `${r.name}: ${title}, and ${counts.passed} passed`)
    assert.ok(!(title === PARTLY_TITLE && (counts.passed === 0 || counts.failed > 0)), `${r.name}: ${title}`)
  }
})

// An engine between two versions wrote its answer in the comment and had no
// conclusion yet. Its report is held when that line does not say ready.
test('without a conclusion, the first line of the comment decides', () => {
  const state = (heading: string, more: object = {}) => {
    const report = { Declared: 1, Workflows: [{ Verdict: 'pass' }], ...more }
    return stateFromReport(decodeReport(report, `<!-- antifailure:report -->\n### Antifailure: ${heading}\n\nMore.\n`).counts)
  }
  assert.equal(state('Ready to merge'), 'passed')
  assert.equal(state('Could not tell if this is ready to merge'), 'unverified')
  assert.equal(state('Not ready to merge'), 'failed')
  assert.equal(state('Every workflow passed'), 'passed', 'an older engine is counted as before')
  assert.equal(state('Could not tell if this is ready to merge', { conclusion: { answer: 'ready' } }), 'passed', 'the conclusion wins')
  assert.equal(stateFromReport(decodeReport({ Workflows: [{ Verdict: 'pass' }] }).counts), 'passed', 'no comment came')
})

test('a workflow that comes and goes has a title of its own', () => {
  const title = (verdicts: string[], more: object = {}) =>
    hosted({ Workflows: verdicts.map((Verdict) => ({ Verdict })), ...more }).title
  assert.equal(title(['pass', 'flaky']), 'One workflow comes and goes')
  assert.equal(title(['flaky', 'flaky']), '2 workflows come and go')
  assert.equal(title(['flaky', 'unverified']), 'Nothing was verified')
  assert.equal(title(['flaky', 'fail']), 'A check failed')
  assert.equal(title(['flaky', 'blocked']), 'Blocked before anything could be checked')
})
