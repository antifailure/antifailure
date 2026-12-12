import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { CommandInbox, EngineOutputError } from '../src/inbox.ts';

const dir = join(dirname(fileURLToPath(import.meta.url)), '..', '..', 'engine', 'internal', 'cli', 'testdata');
const redacted = readFileSync(join(dir, 'inbox_list_redacted.golden.json'), 'utf8');

// The engine prints "[redacted]" for every code, link and body unless asked to
// reveal them. A runner that does not ask, or an engine that ignores the ask,
// must fail loudly rather than type the stand in into a sign in form.
test('a redacted inbox listing is refused with a clear error', async () => {
  const inbox = new CommandInbox(async () => redacted);
  await assert.rejects(() => inbox.list(200), (e: unknown) =>
    e instanceof EngineOutputError && /redacted/.test(e.message) && /--reveal/.test(e.message));
});

test('a redacted wait result is refused with a clear error', async () => {
  const one = JSON.stringify((JSON.parse(redacted) as unknown[])[0]);
  const inbox = new CommandInbox(async () => one);
  await assert.rejects(() => inbox.issue('owner@example.test', 0, 1000), EngineOutputError);
});

test('the runner asks for the values with --reveal on both inbox calls', async () => {
  const seen: string[][] = [];
  const inbox = new CommandInbox(async (args) => { seen.push([...args]); return '[]'; });
  await inbox.list(5);
  await inbox.issue('a@b.test', 0, 1000).catch(() => undefined);
  assert.equal(seen.length, 2);
  for (const args of seen) assert.ok(args.includes('--reveal'), args.join(' '));
});
