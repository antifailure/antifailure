// A run quits only a macOS application it started. `open -a` on an
// application that is already running brings the person's own copy forward
// instead of starting another, and the driver then found that copy, drove
// it, and sent it SIGTERM at the end of the run, taking whatever the person
// had open in it.
//
// No real application is involved. The accessibility reader is replaced by a
// script at the path the driver caches its compiled reader under, `open` by
// a script earlier on PATH, and "the application" by a sleeping process. The
// driver runs in a child Node process, so HOME and PATH are that process's
// own and nothing here changes this one's.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const MACAX = fileURLToPath(new URL('../src/drivers/macax.ts', import.meta.url));
const SWIFT = fileURLToPath(new URL('../src/drivers/axhelper.swift', import.meta.url));

function alive(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch {
    return false;
  }
}

/** A HOME holding a fake reader where the driver looks for its compiled
 *  one, and a PATH whose `open` starts a sleeping "application" unless one
 *  is already recorded as running. */
function fakeMac(t: TestContext): { home: string; bin: string; pidfile: string } {
  const root = mkdtempSync(join(tmpdir(), 'af-macax-close-'));
  const home = join(root, 'home');
  const bin = join(root, 'bin');
  const pidfile = join(root, 'app.pid');
  const key = createHash('sha256').update(readFileSync(SWIFT, 'utf8')).digest('hex').slice(0, 16);
  const cache = join(home, 'Library', 'Caches', 'antifailure');
  mkdirSync(cache, { recursive: true });
  mkdirSync(bin);
  const reader = join(cache, `axhelper-${key}`);
  writeFileSync(reader, [
    '#!/usr/bin/env node',
    "const fs = require('fs');",
    'const req = JSON.parse(process.argv[2]);',
    `const pidfile = ${JSON.stringify(pidfile)};`,
    "const pid = fs.existsSync(pidfile) ? Number(fs.readFileSync(pidfile, 'utf8')) : undefined;",
    'const out = (o) => process.stdout.write(JSON.stringify(o));',
    "if (req.op === 'trust') out({ ok: true, trusted: true, locked: false });",
    "else if (req.op === 'apps') out({ ok: true, apps: pid ? [{ name: 'Notes', pid, bundleId: 'com.apple.Notes', active: true }] : [] });",
    'else out({ ok: true });',
  ].join('\n'));
  chmodSync(reader, 0o755);
  // `open` starts a new "application" only when none is running, which is
  // what `open -a` does.
  writeFileSync(join(bin, 'open'), [
    '#!/bin/sh',
    `[ -s '${pidfile}' ] && exit 0`,
    `nohup sleep 300 >/dev/null 2>&1 &`,
    `echo $! > '${pidfile}'`,
  ].join('\n'));
  chmodSync(join(bin, 'open'), 0o755);
  t.after(() => {
    if (existsSync(pidfile)) {
      try { process.kill(Number(readFileSync(pidfile, 'utf8')), 'SIGKILL'); } catch { /* gone */ }
    }
    rmSync(root, { recursive: true, force: true });
  });
  return { home, bin, pidfile };
}

/** Opens Notes through the driver and closes it again, in a child process. */
function openAndClose(fake: { home: string; bin: string }): void {
  const script = [
    `const { openMac } = await import(${JSON.stringify(MACAX)});`,
    "const surface = await openMac({ kind: 'macos', bundlePath: '/System/Applications/Notes.app', name: 'Notes', readyTimeoutMs: 5000 });",
    'await surface.close();',
    "console.log('closed');",
  ].join('\n');
  const run = spawnSync(process.execPath, ['--experimental-strip-types', '--input-type=module', '-e', script], {
    env: { ...process.env, HOME: fake.home, PATH: `${fake.bin}:${process.env.PATH}` },
    encoding: 'utf8',
    timeout: 30_000,
  });
  assert.equal(run.status, 0, `the driver did not open and close: ${run.stderr}`);
  assert.match(run.stdout, /closed/);
}

async function stillAliveAfter(pid: number, ms: number): Promise<boolean> {
  await new Promise((r) => setTimeout(r, ms));
  return alive(pid);
}

const mac = process.platform === 'darwin';

test('an application the person already had open is left running', { skip: !mac }, async (t) => {
  const fake = fakeMac(t);
  const theirs = spawn('sleep', ['300'], { stdio: 'ignore', detached: true });
  theirs.unref();
  writeFileSync(fake.pidfile, String(theirs.pid));
  openAndClose(fake);
  assert.ok(await stillAliveAfter(theirs.pid!, 300), 'the run quit an application it did not start');
});

test('an application the run started is quit when it ends', { skip: !mac }, async (t) => {
  const fake = fakeMac(t);
  openAndClose(fake);
  const ours = Number(readFileSync(fake.pidfile, 'utf8'));
  assert.ok(ours > 0, 'open never started the application');
  assert.equal(await stillAliveAfter(ours, 300), false, 'an application the run started outlived it');
});
