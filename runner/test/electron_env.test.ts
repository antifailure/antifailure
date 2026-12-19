// The application under test is untrusted code the runner starts. It must
// never start with the runner's own environment, which holds the model key
// and whatever credentials the runner was given. Playwright starts an
// Electron process with the caller's whole process environment whenever it
// is handed none, so the driver always hands it one.
//
// The "application" here is a shell script that writes down the environment
// it was started with and exits. The launch fails, because no window ever
// opens, and the file it wrote is the evidence.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmodSync, existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

const PLANTED: Record<string, string> = {
  ANTHROPIC_API_KEY: 'sk-ant-planted-for-this-test',
  DATABASE_URL: 'postgres://u:planted-password@db/x',
  GITHUB_TOKEN: 'ghp_plantedForThisTest',
};

const DRIVERS = fileURLToPath(new URL('../src/drivers/', import.meta.url));

/** environmentSeen starts the fake application the way the runner would and
 *  returns the environment it was started with.
 *
 *  The launch runs in a child Node process holding the planted credentials,
 *  which is the runner's position exactly. It runs there rather than in this
 *  process because a failed Electron launch leaves a rejection Playwright
 *  never awaited, and the driver absorbs it with a process level listener
 *  that the test runner's own listener reports first. */
function environmentSeen(address: string | undefined, direct: boolean): string {
  const dir = mkdtempSync(join(tmpdir(), 'af-electron-env-'));
  try {
    const dump = join(dir, 'env.txt');
    const app = join(dir, 'app.sh');
    writeFileSync(app, `#!/bin/sh\nenv > '${dump}'\nexit 0\n`);
    chmodSync(app, 0o755);
    const launcher = join(dir, 'launch.mjs');
    writeFileSync(launcher, [
      `const { openElectron } = await import(${JSON.stringify(join(DRIVERS, 'electron.ts'))});`,
      `const { withEnvironmentAddress } = await import(${JSON.stringify(join(DRIVERS, 'desktop.ts'))});`,
      `const app = ${JSON.stringify(app)};`,
      `const target = ${direct} ? { executablePath: app } : withEnvironmentAddress({ kind: 'electron', executablePath: app }, ${JSON.stringify(address ?? null)} ?? undefined);`,
      `try { await openElectron({ ...target, timeoutMs: 5000 }); console.log('opened'); }`,
      `catch (err) { console.log('refused: ' + err.name); }`,
    ].join('\n'));
    const run = spawnSync(process.execPath, ['--experimental-strip-types', launcher], {
      env: { ...process.env, ...PLANTED }, encoding: 'utf8', timeout: 30_000,
    });
    assert.equal(run.status, 0, `the launcher itself failed: ${run.stderr}`);
    assert.match(run.stdout, /refused: ElectronError/, 'a script that opens no window is not an application that started');
    assert.ok(existsSync(dump), 'the application was never started');
    return readFileSync(dump, 'utf8');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }
}

function assertNoneReached(seen: string, how: string): void {
  for (const [name, value] of Object.entries(PLANTED)) {
    assert.ok(!seen.includes(value), `${name} reached the application ${how}`);
  }
  assert.match(seen, /^PATH=/m, `the application ${how} was started with no PATH`);
}

const posix = process.platform !== 'win32';

test('an application launched with no environment address gets no credential the runner holds', { skip: !posix }, () => {
  // The engine sends an empty address when the environment has no web
  // service, which is the ordinary case for a desktop only application.
  assertNoneReached(environmentSeen('', false), 'with an empty address');
  assertNoneReached(environmentSeen(undefined, false), 'with no address');
});

test('an application launched with an address gets the address and no credential', { skip: !posix }, () => {
  const seen = environmentSeen('http://127.0.0.1:39000', false);
  assertNoneReached(seen, 'with an address');
  assert.match(seen, /^AF_BASE_URL=http:\/\/127\.0\.0\.1:39000$/m);
});

test('a caller that opens the driver directly cannot hand over the runner environment either', { skip: !posix }, () => {
  assertNoneReached(environmentSeen(undefined, true), 'through openElectron with no env');
});
