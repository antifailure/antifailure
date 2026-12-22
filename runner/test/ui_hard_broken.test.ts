import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ALL, inspectHard, wrong } from './fixtures/uihard/check.ts';

// Thirty two pages that look right in a screenshot and are wrong to use. Each
// has to be found for its own reason, and nothing else may be said about any.
test('every hard defect is found for its own cause and nothing is invented', { timeout: 960_000 }, async () => {
  assert.deepEqual(wrong(await inspectHard(ALL), ALL), []);
});
