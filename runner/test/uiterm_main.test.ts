import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import { fileURLToPath } from 'node:url';
import { AF } from './fixtures/uiterm/check.ts';

const main = fileURLToPath(new URL('../src/main.ts', import.meta.url));
const run = (doc: object) => spawnSync(execPath, ['--experimental-strip-types', '--no-warnings', main], { input: JSON.stringify(doc), encoding: 'utf8', timeout: 120_000 });

// The document the engine sends, through the door it sends it to.
test('a job that asks for the programs to be inspected gets that and nothing else', { skip: process.platform !== 'linux' ? 'only Linux can keep a program in' : false }, () => {
  const dir = mkdtempSync(join(tmpdir(), 'uiterm-main-'));
  try {
    writeFileSync(join(dir, 'tool.mjs'), `console.log(process.argv[2]==='--help'?'Usage: tool [options]\\n\\nOptions:\\n  --since <date>  only later ones\\n  --all  every one':process.argv.includes('--since')?(console.error('error: unknown option --since'),process.exit(2)):'done')`);
    const job = { base_url: 'http://127.0.0.1:1', artifacts: join(dir, 'artifacts'), work_dir: dir, af: AF, headless: true, surface: 'terminal', workflows: null, terminal: [{ name: 'tool', command: execPath, args: ['tool.mjs'], expect: ['"done"'], cwd: dir }] };
    const r = run({ ...job, ui: { seed: 'ui', maxMs: 60_000 } }); assert.equal(r.status, 0, r.stderr);
    const out = JSON.parse(r.stdout) as { results: unknown[]; passed: number; ui: { surface: string; verdict: string; findings: { kind: string; control: string }[] } };
    assert.equal(out.ui.surface, 'terminal'); assert.equal(out.ui.verdict, 'fail'); assert.ok(out.ui.findings.some((f) => f.kind === 'option_does_not_work' && f.control === '--since'), r.stdout);
    assert.deepEqual(out.results, []); assert.equal(out.passed, 0);
    // Without the question it is a workflow, as it always was.
    const plain = JSON.parse(run(job).stdout) as { results: unknown[]; passed: number; ui?: unknown }; assert.equal(plain.passed, 1); assert.equal(plain.ui, undefined);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test('a surface that nothing can inspect is refused and not passed over', () => {
  const dir = mkdtempSync(join(tmpdir(), 'uiterm-main-'));
  try {
    const r = run({ base_url: 'http://127.0.0.1:1', artifacts: dir, surface: 'ios', ui: { seed: 'ui' } });
    assert.notEqual(r.status, 0); assert.equal(r.stdout, ''); assert.match(r.stderr, /ios surface has no inspection/);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});
