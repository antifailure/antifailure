import assert from 'node:assert/strict'
import { it } from 'node:test'
import { formatDate } from '../components/pages/blog/utils.js'

it('prints the UTC day on cards, bylines and changelog rows', () => {
  assert.equal(formatDate('2026-08-09'), 'Aug 09, 2026')
  assert.equal(formatDate('2026-01-01T01:00:00+02:00'), 'Dec 31, 2025')
  assert.equal(formatDate('2024-02-29'), 'Feb 29, 2024')
})

it('keeps rendering when an editor has not finished entering a date', () => {
  assert.equal(formatDate(''), 'Invalid Date')
  assert.equal(formatDate('not a date'), 'Invalid Date')
})
