import { test } from 'node:test';
import assert from 'node:assert/strict';
import { inspectHard, wrong } from './fixtures/uihard/check.ts';

// The same pages with the defects taken out. An inspection that cries wolf is
// turned off, so one finding here is as bad as one missed there.
test('the same pages without their defects have nothing said about them', { timeout: 960_000 }, async () => {
  assert.deepEqual(wrong(await inspectHard([]), []), []);
});
