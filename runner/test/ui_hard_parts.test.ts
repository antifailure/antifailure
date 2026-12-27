import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { ALL, PARTS, part } from './fixtures/uihard/check.ts';

// A page that no file inspects would pass for ever, and nothing would say so.
test('every hard page is in one part, and every part is run with and without its defects', () => {
  const parts = Array.from({ length: PARTS }, (_, i) => i + 1);
  assert.deepEqual(parts.flatMap(part).sort(), [...ALL].sort());
  for (const n of parts) for (const half of ['broken', 'healthy']) {
    const text = readFileSync(new URL(`./ui_hard_${half}_${n}.test.ts`, import.meta.url), 'utf8');
    assert.match(text, new RegExp(`part\\(${n}\\)`), `ui_hard_${half}_${n} runs another part`);
  }
});
