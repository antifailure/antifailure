import assert from 'node:assert/strict'
import { it } from 'node:test'
import { flag, reasonFor } from '../src/operator-input.ts'

it('takes the first named value and distinguishes an absent option', () => {
  const args = ['--label', 'first', '--label', 'second']
  assert.equal(flag(args, 'label'), 'first')
  assert.equal(flag(args, 'url'), undefined)
})

it('prefers the database reason and falls back to the wrapper or thrown value', () => {
  assert.equal(reasonFor(new Error('query', { cause: new Error('constraint') })), 'constraint')
  assert.equal(reasonFor(new Error('query', { cause: new Error() })), 'query')
  assert.equal(reasonFor('offline'), 'offline')
})
