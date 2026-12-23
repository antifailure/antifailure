import { test } from 'node:test'
import assert from 'node:assert/strict'
import { add } from '../lib/add.js'
test('adds', () => assert.equal(add(2, 2), 4))
