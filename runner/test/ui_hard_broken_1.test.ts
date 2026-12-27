import { test } from 'node:test';
import assert from 'node:assert/strict';
import { inspectHard, part, wrong } from './fixtures/uihard/check.ts';

// Pages that look right in a screenshot and are wrong to use. Each has to be
// found for its own reason, and nothing else may be said about any.
test('every hard defect of part 1 is found for its own cause and nothing is invented', { timeout: 960_000 }, async () => {
  const dir = part(1);
  assert.deepEqual(wrong(await inspectHard(dir, dir), dir), []);
});
