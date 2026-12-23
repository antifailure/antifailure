// The pull request comment has one answer.
//
// The engine's report says whether the change may merge, and the state of the
// check says whether it is green. They are different questions: on 2026-12-22 a
// green run had left 207 of 261 interface checks undone, and the comment said
// "Every check passed" above "Could not tell".

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { describe, it } from 'node:test'
import { commentBody, type CommentInput } from '../src/github/render.ts'

const READY = 'Ready to merge'
const NOT_READY = 'Not ready to merge'
const UNKNOWN = 'Could not tell if this is ready to merge'

function body(state: CommentInput['state'], answer: string | null): string {
  return commentBody({
    state,
    timedOut: false,
    headSha: 'a'.repeat(40),
    attempt: 1,
    detail: '19 passed, 0 failed.',
    reportMarkdown: answer === null ? null : `<!-- antifailure:report -->\n### Antifailure: ${answer}\n\nMore.\n`,
    envId: null,
    teardown: 'none',
    consoleBase: null,
    checksUnavailable: null,
  })
}

const headings = (text: string) => text.match(/^### .*$/gm) ?? []

describe('the pull request comment', () => {
  it('has the report answer as its only heading when the check is green', () => {
    for (const answer of [READY, NOT_READY, UNKNOWN]) {
      const text = body('passed', answer)
      assert.deepEqual(headings(text), [`### Antifailure: ${answer}`])
      assert.doesNotMatch(text, /Every check passed|Nothing here blocks the merge/)
      assert.match(text, /This is about commit `aaaaaaa`\. The Antifailure check is green/)
    }
  })

  it('says that a check which is not green holds the merge', () => {
    for (const answer of [NOT_READY, UNKNOWN]) {
      const text = body('failed', answer)
      assert.deepEqual(headings(text), [`### Antifailure: ${answer}`])
      assert.match(text, /check is not green, so a branch rule requiring it will hold the merge/)
    }
  })

  it('never lets a report say ready above a check that is not green', () => {
    for (const state of ['failed', 'blocked', 'unverified', 'cancelled'] as const) {
      assert.notEqual(headings(body(state, READY))[0], `### Antifailure: ${READY}`, state)
    }
  })

  it('does not lead with an answer while a newer run is going', () => {
    for (const answer of [READY, NOT_READY, UNKNOWN]) {
      assert.match(headings(body('running', answer))[0]!, /Building the environment/)
    }
  })

  it('keeps its own title for a report without an answer', () => {
    assert.equal(headings(body('passed', 'Server error on /runs'))[0], '### Antifailure: Every check passed')
    assert.deepEqual(headings(body('passed', null)), ['### Antifailure: Every check passed'])
  })

  // A new wording in the engine would quietly bring the second heading back.
  it('knows the answers the engine writes', () => {
    const engine = readFileSync(new URL('../../../../engine/internal/report/readiness.go', import.meta.url), 'utf8')
    for (const answer of [READY, NOT_READY, UNKNOWN]) {
      assert.ok(engine.includes(`readiness = "${answer}"`), answer)
    }
  })
})
