// A macOS application under test is not trusted, so it must not receive the
// runner's keys. `open` hands its own environment on to what it starts, which
// is easy to miss, because `open` itself is a program of the system.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { execFileSync } from 'node:child_process';
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { launchBundle } from '../src/drivers/macax.ts';

const NOT_A_KEY = 'made-up-for-this-test';
const keys = {
  ANTHROPIC_API_KEY: NOT_A_KEY, AF_WORKFLOW_TOKEN: NOT_A_KEY, DATABASE_URL: NOT_A_KEY,
  GITHUB_TOKEN: NOT_A_KEY, AWS_SECRET_ACCESS_KEY: NOT_A_KEY, AF_LAUNCH_PROBE: NOT_A_KEY,
};

/** names waits for a program to write the names of its variables, one a line.
 *  The program moves the finished file into place, so a half is never read. */
async function names(file: string): Promise<string[]> {
  const deadline = Date.now() + 20_000;
  while (!existsSync(file) && Date.now() < deadline) await new Promise((r) => setTimeout(r, 50));
  assert.ok(existsSync(file), 'the program never started');
  return readFileSync(file, 'utf8').split('\n').filter(Boolean);
}

/** program is a shell script that writes the names of its variables, and never
 *  a value. */
function program(path: string, out: string): void {
  writeFileSync(path, `#!/bin/sh\n/usr/bin/env | /usr/bin/cut -d= -f1 > "${out}.part"\n/bin/mv "${out}.part" "${out}"\n`);
  chmodSync(path, 0o755);
}

function checkNames(got: string[]): void {
  for (const key of Object.keys(keys)) assert.ok(!got.includes(key), `the application received ${key}`);
  assert.ok(got.includes('PATH'), 'PATH is missing');
  assert.ok(got.includes('HOME'), 'HOME is missing');
}

test('the command that opens an application is not given the keys of the runner', {
  skip: process.platform === 'win32' ? 'a shell script stands in for open' : false,
}, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'af-open-'));
  try {
    const out = join(dir, 'names');
    program(join(dir, 'open'), out);
    launchBundle('/Applications/Anything.app', { ...process.env, ...keys, PATH: `${dir}:${process.env.PATH}` });
    checkNames(await names(out));
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
});

test('a real macOS application is not given the keys of the runner', {
  skip: process.platform === 'darwin' ? false : 'only macOS opens an application bundle',
}, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'af-bundle-'));
  const bundle = join(dir, 'AfLaunchProbe.app');
  try {
    const out = join(dir, 'names');
    mkdirSync(join(bundle, 'Contents', 'MacOS'), { recursive: true });
    program(join(bundle, 'Contents', 'MacOS', 'AfLaunchProbe'), out);
    writeFileSync(join(bundle, 'Contents', 'Info.plist'), '<?xml version="1.0" encoding="UTF-8"?>\n'
      + '<plist version="1.0"><dict><key>CFBundleExecutable</key><string>AfLaunchProbe</string>'
      + '<key>CFBundleIdentifier</key><string>dev.antifailure.launchprobe</string>'
      + '<key>CFBundlePackageType</key><string>APPL</string><key>LSBackgroundOnly</key><true/></dict></plist>\n');
    launchBundle(bundle, { ...process.env, ...keys });
    checkNames(await names(out));
  } finally {
    // macOS remembers every application it has opened. This one is forgotten again.
    try {
      execFileSync('/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister', ['-u', bundle], { stdio: 'ignore' });
    } catch { /* it was never registered */ }
    rmSync(dir, { recursive: true, force: true });
  }
});
