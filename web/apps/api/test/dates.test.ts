import assert from 'node:assert/strict'
import { it } from 'node:test'
import { asDate, asDay, asIso, nullableIso } from '../src/dates.ts'

it('keeps SQL calendar days but normalizes timestamps to UTC', () => {
  const instant = new Date('2026-04-14T19:00:00-05:00')
  assert.equal(asDate(instant), instant)
  assert.equal(asIso('2026-04-14 19:00:00-05'), '2026-04-15T00:00:00.000Z')
  assert.equal(asDay(instant), '2026-04-15')
  assert.equal(asDay('2026-04-14'), '2026-04-14')
  assert.equal(nullableIso(null), null)
  assert.equal(nullableIso(instant), instant.toISOString())
  assert.throws(() => asIso('invalid'), RangeError)
})
