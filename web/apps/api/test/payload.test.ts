import assert from 'node:assert/strict'
import { it } from 'node:test'
import { object, text } from '../src/payload.ts'

it('reads records but treats arrays and scalar payloads as empty', () => {
  const record = { status: 'pass' }
  assert.equal(object(record), record)
  for (const value of [null, undefined, [], [record], false, 0, 'text']) assert.deepEqual(object(value), {})
})

it('checks the length after trimming and never truncates', () => {
  assert.equal(text(' abc ', 3), 'abc')
  for (const value of ['abcd', '   ', [], null, undefined, 123]) assert.equal(text(value, 3), null)
})
