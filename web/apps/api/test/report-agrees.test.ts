// The comment and the check on a pull request must not disagree in the direction
// of green. The engine writes the comment, this control plane decides the check,
// and the reports here are the engine's own bytes: hosted_report_test.go in
// engine/internal/cli writes them and fails when they are old.

import assert from 'node:assert/strict'
import { readFileSync, writeFileSync } from 'node:fs'
import { test } from 'node:test'
import { decodeReport } from '../src/github/lifecycle.ts'
import { ACCEPTED_TITLE, checkOutputFor } from '../src/github/render.ts'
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
  const accepted = Boolean(counts.acceptedFailures || counts.unchecked)
  const { title } = checkOutputFor({
    state, accepted, timedOut: false, headSha: 'a'.repeat(40), attempt: 1, detail: null,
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

test('the check holds a change that the engine calls ready only for a flaky workflow', () => {
  const held = reports.filter((r) => r.heading === 'Ready to merge' && !hosted(r.report).green).map((r) => r.name)
  assert.deepEqual([...new Set(held.map((n) => n.replace(/^\w+, /, '')))], ['flaky beside a pass'])
})
