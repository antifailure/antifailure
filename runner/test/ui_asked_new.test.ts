import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ask, blocking, name } from './ui_asked_app.ts';

test('what it does not have is new, and without it there is nothing to ask', { timeout: 400_000 }, async () => {
  const found = await blocking({}); assert.deepEqual(await ask({ clean: true }, {}, found), Object.fromEntries(found.map((f) => [name(f), 'not seen'])));
  assert.deepEqual(await blocking({ clean: true }), []);
});
for (const [planted, fresh] of [['low_contrast', 'low_contrast Words that are hard to read'], ['server_error', 'server_error GET /api/extra'], ['false_empty', 'false_empty'], ['double_submit', 'double_submit Flag it'], ['uncaught_error', 'uncaught_error the new one broke'], ['page_overflow', 'page_overflow A line that is far too wide for a phone']] as const) {
  test(`a new ${planted} on a page that has an old one is new`, { timeout: 400_000 }, async () => {
    const found = await blocking({ planted }); assert.ok(found.some((f) => name(f) === fresh), JSON.stringify(found.map(name)));
    const said = await ask({}, { planted }, found);
    assert.deepEqual(said, Object.fromEntries(found.map((f) => [name(f), name(f) === fresh ? 'not seen' : 'seen'])));
  });
}
