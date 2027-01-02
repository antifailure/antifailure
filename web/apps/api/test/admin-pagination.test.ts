import assert from 'node:assert/strict'
import { test } from 'node:test'
import { cursorTime, pageOf } from '../src/admin/pagination.ts'

test('empty, short and exactly full pages have no next cursor', () => {
  for (const rows of [[], [1], [1, 2]]) {
    const page = pageOf(rows, 2, () => assert.fail('unexpected cursor'), String)
    assert.deepEqual(page, { rows: rows.map(String), nextCursor: null })
  }
})

test('only visible rows are mapped and the cursor uses the last visible source row', () => {
  const mapped: number[] = []
  const page = pageOf(
    [{ id: 3 }, { id: 2 }, { id: 1 }],
    2,
    (row) => String(row.id),
    (row) => {
      mapped.push(row.id)
      return { label: 'visible' }
    },
  )
  assert.deepEqual(mapped, [3, 2])
  assert.deepEqual(page, { rows: [{ label: 'visible' }, { label: 'visible' }], nextCursor: '2' })
})

test('cursor times preserve database precision and serialize Date values in UTC', () => {
  const timestamp = '2026-01-01 09:00:00.123456+02'
  assert.equal(cursorTime(timestamp), timestamp)
  assert.equal(cursorTime(new Date('2026-01-01T09:00:00.123+02:00')), '2026-01-01T07:00:00.123Z')
})
