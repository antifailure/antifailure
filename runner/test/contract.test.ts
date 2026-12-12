import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { CommandInbox, type Message, type SessionBundle } from '../src/inbox.ts';

const __filename = fileURLToPath(import.meta.url);
const __dirname = dirname(__filename);
const testdataDir = join(__dirname, '..', '..', 'engine', 'internal', 'cli', 'testdata');

function readGolden(name: string): string {
  return readFileSync(join(testdataDir, name), 'utf8');
}

test('CommandInbox.list returns messages with correct seq and code from inbox_list.golden.json', async () => {
  const golden = readGolden('inbox_list.golden.json');
  let callCount = 0;
  const inbox = new CommandInbox(async (args) => {
    callCount++;
    assert.deepEqual(args, ['inbox', 'list', '--limit', '200', '--reveal', '-o', 'json']);
    return golden;
  });

  const messages = await inbox.list(200);
  assert.equal(callCount, 1);
  assert.equal(messages.length, 2);
  // Use at() which returns undefined if out of bounds, then assert
  const msg0 = messages.at(0);
  assert.ok(msg0);
  assert.equal(msg0.seq, 2);
  const code0 = msg0.code;
  assert.ok(code0);
  assert.equal(code0, 'GOLDEN-CODE-123456');
  const msg1 = messages.at(1);
  assert.ok(msg1);
  assert.equal(msg1.seq, 1);
  const link1 = msg1.link;
  assert.ok(link1);
  assert.equal(link1, 'https://app.example.test/magic?token=GOLDEN-TOKEN-ABCDEF');
});

test('CommandInbox.issue returns object with golden seq, code, link and passes correct args', async () => {
  const golden = readGolden('inbox_wait.golden.json');
  let capturedArgs: readonly string[] | null = null;
  const inbox = new CommandInbox(async (args) => {
    capturedArgs = args;
    return golden;
  });

  const message = await inbox.issue('owner@example.test', 1, 5000);
  assert.ok(capturedArgs);
  assert.deepEqual(capturedArgs, [
    'inbox', 'wait', '--to', 'owner@example.test', '--since', '1', '--timeout', '5s', '--reveal', '-o', 'json'
  ]);
  assert.equal(message.seq, 2);
  const code = message.code;
  assert.ok(code);
  assert.equal(code, 'GOLDEN-CODE-123456');
  const text = message.text;
  assert.ok(text);
  assert.equal(text, 'Your verification code is GOLDEN-CODE-123456.');
});

test('CommandInbox.issue rejects inbox_list.golden.json (array) with EngineOutputError or Error', async () => {
  const golden = readGolden('inbox_list.golden.json');
  const inbox = new CommandInbox(async () => golden);

  await assert.rejects(
    () => inbox.issue('owner@example.test', 0, 5000),
    (err: unknown) => {
      assert.ok(err instanceof Error);
      assert.match(err.message, /shape the runner does not know/);
      return true;
    },
  );
});

test('CommandInbox.session returns golden bundle and passes correct args', async () => {
  const golden = readGolden('personas_session.golden.json');
  let capturedArgs: readonly string[] | null = null;
  const inbox = new CommandInbox(async (args) => {
    capturedArgs = args;
    return golden;
  });

  const bundle = await inbox.session('owner');
  assert.ok(capturedArgs);
  assert.deepEqual(capturedArgs, ['personas', 'session', 'owner', '-o', 'json']);
  assert.equal(bundle.storage, 'cookie');
  assert.equal(bundle.items.length, 1);
  const item = bundle.items.at(0);
  assert.ok(item);
  const kind = item.kind;
  assert.ok(kind);
  assert.equal(kind, 'cookie');
  const name = item.name;
  assert.ok(name);
  assert.equal(name, 'sb-abcdefghijklmnopqrst-auth-token');
  const value = item.value;
  assert.ok(value);
  assert.equal(value, 'base64-GOLDEN');
});