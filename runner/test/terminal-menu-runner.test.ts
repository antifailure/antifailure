import assert from 'node:assert/strict';
import { execFileSync, spawnSync } from 'node:child_process';
import { existsSync, mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const runner = fileURLToPath(new URL('../src/main.ts', import.meta.url));
const reader = fileURLToPath(new URL('./fixtures/reader-menu.c', import.meta.url));
const job = { heading: 'Reader', checks: { 'Next page': 'Page two', Contents: 'Chapter list' } };

function run(cwd: string, doc: unknown) {
  return spawnSync(process.execPath, ['--experimental-strip-types', runner, '--terminal-menu'], {
    cwd, input: JSON.stringify(doc), encoding: 'utf8', timeout: 30_000,
  });
}

test('terminal menu mode refuses a command, input or normal runner job', () => {
  for (const extra of [{ command: 'other' }, { input: ['7'] }, { terminal: [] }, { cols: 8000 }]) {
    const result = run(process.cwd(), { ...job, ...extra });
    assert.equal(result.status, 1);
    assert.match(result.stderr, /Supply a heading/);
  }
});

test('af-runner discovers a reader, replays both choices and blocks a changed menu', {
  skip: process.platform !== 'linux' || !existsSync('/usr/bin/bwrap') || !existsSync('/usr/bin/cc'),
}, t => {
  const cwd = mkdtempSync(join(tmpdir(), 'af-reader-'));
  t.after(() => rmSync(cwd, { recursive: true, force: true }));
  execFileSync('/usr/bin/cc', ['-static', reader, '-o', 'terminal-test-app'], { cwd });
  const first = run(cwd, job);
  assert.equal(first.status, 0, first.stderr + first.stdout);
  const { passed, replay, results } = JSON.parse(first.stdout);
  assert.equal(passed, 2);
  assert.equal(replay.opening, 'Reader\n7. Contents\n3. Next page');
  assert.deepEqual(results.map((r: { workflow: string }) => r.workflow), ['Contents', 'Next page']);
  const repeat = run(cwd, { ...job, replay });
  assert.equal(repeat.status, 0, repeat.stderr);
  assert.equal(JSON.parse(repeat.stdout).passed, 2);

  const wrong = run(cwd, { ...job, checks: { ...job.checks, 'Next page': 'Page three' }, replay });
  assert.notEqual(wrong.status, 0);
  const report = JSON.parse(wrong.stdout);
  assert.equal(report.failed, 1);
  assert.match(report.results[1].outcome.detail, /Page two/);
  assert.match(report.results[1].outcome.detail, /Page three/);

  const changed = run(cwd, { ...job, replay: { ...replay, opening: replay.opening.replace('7.', '5.') } });
  assert.equal(JSON.parse(changed.stdout).blocked, 2);
  assert.doesNotMatch(changed.stdout, /Type |Chapter list|Page two/);
});
