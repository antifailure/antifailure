// A failed accessibility reader is described by what happened to it, never
// by its command line. The reader's argument is the whole request, and for a
// fill that includes the value being typed. Node's message for a failed
// command is `Command failed:` and the command line, and that message was the
// run's reported detail whenever the reader said nothing on stderr: a crash,
// a signal, or the timeout against a hung application.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { chmodSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { readerFailure } from '../src/drivers/macax.ts';

const TYPED = 'Typed-value-that-must-not-be-reported-1!';
const REQUEST = JSON.stringify({ op: 'act', pid: 1, ref: [0], action: 'setValue', value: TYPED });

type ExecError = Error & { code?: unknown; killed?: boolean; signal?: unknown };

/** Runs a real command the way the driver runs its reader and returns the
 *  error Node hands back, so the error is the real shape and not a guess. */
function failing(file: string, args: string[], timeout?: number): Promise<{ err: ExecError; stderr: string }> {
  return new Promise((resolve, reject) => {
    execFile(file, args, timeout ? { timeout } : {}, (err, _stdout, stderr) => {
      if (!err) reject(new Error('the command was expected to fail'));
      else resolve({ err: err as ExecError, stderr });
    });
  });
}

const posix = process.platform !== 'win32';

function script(body: string): { path: string; done: () => void } {
  const dir = mkdtempSync(join(tmpdir(), 'af-reader-'));
  const path = join(dir, 'reader');
  writeFileSync(path, `#!/bin/sh\n${body}\n`);
  chmodSync(path, 0o755);
  return { path, done: () => rmSync(dir, { recursive: true, force: true }) };
}

test('a reader that exits with nothing on stderr is described by its exit, not its command line', { skip: !posix }, async () => {
  const reader = script('exit 1');
  try {
    const { err, stderr } = await failing(reader.path, [REQUEST]);
    assert.match(err.message, new RegExp(TYPED), 'the premise: Node quotes the command line');
    const said = readerFailure(err, stderr);
    assert.equal(said, 'it exited 1 and said nothing.');
    assert.doesNotMatch(said, new RegExp(TYPED));
  } finally {
    reader.done();
  }
});

test('a reader stopped at its timeout says so, not its command line', { skip: !posix }, async () => {
  const reader = script('sleep 5');
  try {
    const { err, stderr } = await failing(reader.path, [REQUEST], 100);
    const said = readerFailure(err, stderr);
    assert.match(said, /did not answer within \d+ ms and was stopped/);
    assert.doesNotMatch(said, new RegExp(TYPED));
  } finally {
    reader.done();
  }
});

test('a reader killed by a signal names the signal', { skip: !posix }, async () => {
  const reader = script('kill -KILL $$');
  try {
    const { err, stderr } = await failing(reader.path, [REQUEST]);
    assert.equal(readerFailure(err, stderr), 'it was stopped by SIGKILL and said nothing.');
  } finally {
    reader.done();
  }
});

test('a reader that cannot be started names why', async () => {
  const { err, stderr } = await failing(join(tmpdir(), 'af-no-such-reader'), [REQUEST]);
  const said = readerFailure(err, stderr);
  assert.equal(said, 'it could not be started (ENOENT).');
  assert.doesNotMatch(said, new RegExp(TYPED));
});

test('what the reader printed to stderr is its own account, and is kept', { skip: !posix }, async () => {
  const reader = script('echo "AXError -25204: the application did not respond" >&2; exit 1');
  try {
    const { err, stderr } = await failing(reader.path, [REQUEST]);
    assert.equal(readerFailure(err, stderr), 'AXError -25204: the application did not respond');
  } finally {
    reader.done();
  }
});
