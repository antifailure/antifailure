// A filtered environment is not a sandbox. This file documents the one limit the
// allowlist in childenv.ts does not close on Linux.
//
// The runner starts a program with only PATH, HOME, LANG and the names it is told
// to keep. The program itself does not hold the runner's credentials in its own
// environment. But the program runs as the same user as the runner, and on Linux
// any process of one user can read /proc/<pid>/environ of its parent. The program's
// parent is the runner process, which does hold the credentials. So a program the
// runner starts can still read them from /proc, even though its own environment is
// clean.
//
// This test records that CURRENT behavior on purpose. It is not a claim that the
// limit is acceptable. It is here so the limit stays visible, and so that a future
// fix flips it on purpose:
//
//   - When the program is isolated from its parent's /proc (a separate PID namespace,
//     a separate user, a hidepid mount, or a runner whose own environment is filtered
//     before the credentials are loaded), the read of the parent's environment must
//     fail or come back without the token. At that point the assertion on
//     parentEnvironHasToken must flip to false and this test must be renamed to drop
//     the words DOCUMENTS CURRENT LIMIT.
//   - Until then, a passing run here means the limit is still present, not that the
//     program is isolated.
//
// How the runner is stood in for. Setting process.env inside a test does not reach
// /proc/<pid>/environ, because that file shows the environment the process was
// started with, not later assignments. So the test starts a stand-in runner as a
// child process with the fake credentials in its launch environment. The stand-in
// runs the same pipe-mode terminal workflow through the real driver, so the program
// it starts has the stand-in as its parent, exactly as the real runner's programs do.
//
// The filter itself is still checked: the program's own environment must not carry
// the token, and that assertion stays strict.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { execPath } from 'node:process';
import { fileURLToPath } from 'node:url';
import { dirname, resolve } from 'node:path';

const FAKE_DB = 'postgres://u:p@h/db';
// Built at run time so the repository scan does not see a key shaped literal.
const FAKE_TOKEN = ['ghp', 'FAKE0123456789012345678901234567890123'].join('_');

const here = dirname(fileURLToPath(import.meta.url));
const TERMINAL = resolve(here, '../src/drivers/terminal.ts');

/** The program under test. It reads its parent's environment through /proc with
 *  fs and prints one JSON line. A read failure is reported as an error field with
 *  parentEnvironHasToken false. */
const PROGRAM = [
  "const fs = require('node:fs');",
  'let parentEnvironHasToken = false;',
  'let error;',
  'try {',
  "  const parentEnviron = fs.readFileSync('/proc/' + process.ppid + '/environ', 'utf8');",
  "  parentEnvironHasToken = parentEnviron.includes('GITHUB_TOKEN=');",
  '} catch (e) {',
  "  error = String((e && e.code) || (e && e.message) || e);",
  '}',
  'const report = {',
  '  ownHasToken: process.env.GITHUB_TOKEN !== undefined,',
  '  parentEnvironHasToken,',
  '};',
  'if (error !== undefined) report.error = error;',
  'console.log(JSON.stringify(report));',
].join('\n');

/** The stand-in runner. It is started with the fake credentials in its launch
 *  environment. It runs the program through the real terminal driver and prints the
 *  verdict and the program's steps as one JSON line. The program source arrives as
 *  process.argv[1], because node -e passes trailing arguments that way. */
const STAND_IN = [
  `const { runTerminal } = await import(${JSON.stringify(TERMINAL)});`,
  'const results = await runTerminal({',
  '  workflows: [{',
  "    name: 'read-parent-environment',",
  '    command: process.execPath,',
  "    args: ['-e', process.argv[1]],",
  "    expect: ['\"ownHasToken\"'],",
  '  }],',
  '});',
  'process.stdout.write(JSON.stringify({',
  '  verdict: results[0].outcome.verdict,',
  '  detail: results[0].outcome.detail,',
  '  steps: results[0].steps,',
  "}) + '\\n');",
].join('\n');

test('DOCUMENTS CURRENT LIMIT: a filtered environment does not hide the runner environment from /proc/<ppid>/environ', {
  skip: process.platform !== 'linux' ? 'reads /proc, which only Linux has' : false,
}, () => {
  const standIn = spawnSync(
    execPath,
    ['--experimental-strip-types', '-e', STAND_IN, PROGRAM],
    {
      encoding: 'utf8',
      timeout: 60_000,
      // The stand-in's launch environment is the runner environment the program's
      // parent exposes through /proc. Only the fake credentials and what the driver
      // needs to start node are passed.
      env: {
        PATH: process.env.PATH ?? '/usr/bin:/bin',
        HOME: process.env.HOME ?? '/tmp',
        DATABASE_URL: FAKE_DB,
        GITHUB_TOKEN: FAKE_TOKEN,
      },
    },
  );
  assert.equal(standIn.error, undefined, `the stand-in did not start: ${standIn.error?.message}`);
  assert.equal(standIn.status, 0, `the stand-in exited ${standIn.status}: ${standIn.stderr}`);

  const outcome = JSON.parse(standIn.stdout.trim().split('\n').pop() ?? '{}') as {
    verdict: string;
    detail: string;
    steps: string[];
  };
  assert.equal(outcome.verdict, 'pass', outcome.detail);

  const shown = outcome.steps.join('\n');
  const line = shown.match(/\{"ownHasToken":[^\n]*\}/);
  assert.ok(line, `the program did not print its report line; it showed: ${shown}`);
  const report = JSON.parse(line[0]) as {
    ownHasToken: boolean;
    parentEnvironHasToken: boolean;
    error?: string;
  };
  assert.ok(!shown.includes(FAKE_DB), 'the database address reached the program');
  assert.equal(report.ownHasToken, false, 'the filter failed: the token is in the program own environment');
  // CURRENT behavior, documented. When the program is isolated from its parent this
  // must become false, and the test must be renamed (see the comment at the top).
  assert.equal(
    report.parentEnvironHasToken,
    true,
    `the parent environment no longer shows the token (error: ${report.error ?? 'none'}); ` +
    'the limit may be closed: flip this assertion and rename the test',
  );
});
