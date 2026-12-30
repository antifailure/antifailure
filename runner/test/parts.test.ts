// The suite in parts: no file left out, none run twice, and no part that is green for
// having run nothing. The second half runs the real scripts on a small folder of tests.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { company, deal, readPart } from '../scripts/part.mjs';
import { problems } from '../scripts/partscheck.mjs';

test('the longest files are dealt out first, each into the part with least to do', () => {
  const { parts } = deal(['a', 'b', 'c', 'd', 'e'], { a: 10, b: 90, c: 50, d: 45, e: 5 }, 2);
  assert.deepEqual(parts, [{ files: ['a', 'b'], seconds: 100 }, { files: ['c', 'd', 'e'], seconds: 100 }]);
});

test('every file is in exactly one part, whatever is known about it', () => {
  const files = Array.from({ length: 41 }, (_, i) => `f${i}`);
  for (const seconds of [{}, { f1: 500 }, Object.fromEntries(files.map((f, i) => [f, i % 7])), Object.fromEntries(files.map((f) => [f, 0]))]) {
    for (const count of [1, 2, 3]) {
      const { parts } = deal(files, seconds, count);
      assert.deepEqual(parts.flatMap((p) => p.files).sort(), [...files].sort());
      assert.ok(parts.every((p) => p.files.length > 0), 'no part is empty');
    }
  }
});

test('a file with no time goes to the shorter part, and is named, and so is a time with no file', () => {
  const seconds = { a: 1, b: 7, c: 100, old: 3 };
  const { parts, unknown, gone, average } = deal(['a', 'b', 'c', 'new'], seconds, 2);
  assert.deepEqual({ unknown, gone, average }, { unknown: ['new'], gone: ['old'], average: 36 });
  assert.deepEqual(parts, [{ files: ['c'], seconds: 100 }, { files: ['a', 'b', 'new'], seconds: 44 }]);
  // Dealt by its average it would come before a and b, when no part is the shorter one yet.
  const even = deal(['a', 'b', 'c', 'new'], { a: 30, b: 20, c: 45 }, 2);
  assert.deepEqual(even.parts.map((p) => p.files), [['c', 'new'], ['a', 'b']]);
  // Several new files do not all go to one part.
  const many = deal(['a', 'b', 'n1', 'n2', 'n3', 'n4'], { a: 10, b: 10 }, 2);
  assert.deepEqual(many.parts.map((p) => p.files.length), [3, 3]);
});

test('a part that is not one of its number is refused', () => {
  assert.deepEqual(readPart('2/3'), { part: 2, of: 3 });
  for (const bad of ['', '0/2', '3/2', '1', '1/0', '1/2/3', 'a/b', ' 1/2', '-1/2', '1.5/2']) assert.throws(() => readPart(bad), /a part is written 1\/2/, bad);
});

test('adding up names each way a part can be missing or wrong', () => {
  const files = ['a', 'b', 'c'];
  const one = { part: 1, of: 2, status: 0, seconds: { a: 1, b: 1 } };
  const two = { part: 2, of: 2, status: 0, seconds: { c: 1 } };
  assert.deepEqual(problems([one, two], files), []);
  assert.deepEqual(problems([], files), ['no part left a report, so nothing ran']);
  assert.deepEqual(problems([one], files), ['part 2/2 left no report: it was cancelled, was skipped or never started', 'c ran in no part']);
  assert.deepEqual(problems([one, { ...two, status: 1 }], files), ['part 2/2 failed']);
  assert.deepEqual(problems([one, { ...two, seconds: {} }], files), ['part 2/2 ran no file', 'c ran in no part']);
  assert.deepEqual(problems([one, { ...two, seconds: { c: 1, a: 1 } }], files), ['a ran 2 times']);
  assert.deepEqual(problems([one, { ...two, seconds: { c: 1, z: 1 } }], files), ['z ran and is not in the test folder']);
  assert.deepEqual(problems([one, two, two], files), ['part 2/2 reported 2 times', 'c ran 2 times']);
  assert.deepEqual(problems([one, { ...two, of: 3 }], files), ['the parts do not agree on how many there are: 2 and 3']);
});

const scripts = fileURLToPath(new URL('../scripts/', import.meta.url));
const made: string[] = [];
after(() => { for (const d of made) rmSync(d, { recursive: true, force: true }); });

function folder(files: Record<string, string>): string {
  const dir = mkdtempSync(join(tmpdir(), 'parts-')); made.push(dir); mkdirSync(join(dir, 'test'));
  for (const [name, text] of Object.entries(files)) writeFileSync(join(dir, 'test', name), text);
  return dir;
}
// This test runs inside a test run, and its marks would make the inner one a part of it.
const inherited = { ...process.env };
for (const k of ['NODE_TEST_CONTEXT', 'NODE_OPTIONS', 'AF_RUNNER_PART', 'AF_RUNNER_PART_REPORT']) delete inherited[k];
function run(dir: string, script: string, args: string[], env: Record<string, string> = {}): { status: number | null; said: string } {
  const r = spawnSync(process.execPath, [join(scripts, script), ...args], { cwd: dir, env: { ...inherited, ...env }, encoding: 'utf8' });
  return { status: r.status, said: r.stdout + r.stderr };
}
const passes = (name: string) => `import { test } from 'node:test'; test('${name} ran', () => {});`;
const four = { 'a.test.mjs': passes('a'), 'b.test.mjs': passes('b'), 'c.test.mjs': passes('c'), 'd.test.mjs': passes('d') };
const pattern = 'test/*.test.mjs';

test('two real parts run every file once between them, and without a part all of them run', () => {
  const dir = folder({ ...four, 'times.json': JSON.stringify({ seconds: { 'test/a.test.mjs': 9, 'test/b.test.mjs': 4, 'test/gone.test.mjs': 2, 'test/c.test.mjs': 4 } }) });
  const said = [1, 2].map((n) => {
    const r = run(dir, 'part.mjs', [pattern], { AF_RUNNER_PART: `${n}/2`, AF_RUNNER_PART_REPORT: 'reports' });
    assert.equal(r.status, 0, r.said);
    assert.match(r.said, /test\/d\.test\.mjs has no time in test\/times\.json and is counted as 5\.7 s, the average/);
    assert.match(r.said, /has a time for test\/gone\.test\.mjs, which is not there/);
    return ['a', 'b', 'c', 'd'].filter((f) => r.said.includes(`${f} ran`)).join('');
  });
  assert.deepEqual([...said.join('')].sort(), ['a', 'b', 'c', 'd'], `the parts ran ${said.join(' and ')}`);
  const sum = run(dir, 'partscheck.mjs', ['reports', pattern]);
  assert.equal(sum.status, 0, sum.said); assert.match(sum.said, /4 files, each in exactly one of 2 parts/);
  // Asked where a file is, it names the part that ran it.
  for (const f of ['a', 'b', 'c', 'd']) {
    const found = run(dir, 'part.mjs', ['--find', `test/${f}.test.mjs`, '2', pattern]);
    assert.equal(found.status, 0, found.said); assert.equal(found.said, `${said.findIndex((p) => p.includes(f)) + 1}\n`);
  }
  const all = run(dir, 'part.mjs', [pattern]);
  assert.equal(all.status, 0, all.said);
  for (const f of ['a', 'b', 'c', 'd']) assert.match(all.said, new RegExp(`${f} ran`));
  // A file that comes after the parts were dealt out is one nobody ran.
  writeFileSync(join(dir, 'test', 'late.test.mjs'), passes('late'));
  const late = run(dir, 'partscheck.mjs', ['reports', pattern]);
  assert.equal(late.status, 1); assert.match(late.said, /test\/late\.test\.mjs ran in no part/);
});

test('a test that fails makes its part red, and the sum as well', () => {
  const dir = folder({ 'a.test.mjs': `import { test } from 'node:test'; test('a', () => { throw new Error('broken'); });`, 'b.test.mjs': passes('b') });
  const status = [1, 2].map((n) => run(dir, 'part.mjs', [pattern], { AF_RUNNER_PART: `${n}/2`, AF_RUNNER_PART_REPORT: 'reports' }).status);
  assert.deepEqual(status.sort(), [0, 1]);
  const sum = run(dir, 'partscheck.mjs', ['reports', pattern]);
  assert.equal(sum.status, 1); assert.match(sum.said, /part \d\/2 failed/);
});

test('a run that would examine nothing is a failure', () => {
  const dir = folder({ 'a.test.mjs': passes('a') });
  for (const [args, env, why] of [
    [['test/*.nothing.mjs'], {}, /matches no test file/], [[], {}, /no pattern was given/],
    [[pattern], { AF_RUNNER_PART: '2/2' }, /part 2\/2 has no file/], [[pattern], { AF_RUNNER_PART: 'two' }, /a part is written 1\/2/],
    [['--measure', pattern], { AF_RUNNER_PART: '1/2' }, /a part cannot be measured/],
    [['--find', 'test/no.test.mjs', '2', pattern], {}, /test\/no\.test\.mjs is in no part/],
    [['--find', 'test/a.test.mjs', 'two', pattern], {}, /a part is written 1\/2/],
  ] as [string[], Record<string, string>, RegExp][]) {
    const r = run(dir, 'part.mjs', args, env);
    assert.equal(r.status, 2, r.said); assert.match(r.said, why);
  }
  mkdirSync(join(dir, 'reports'));
  assert.equal(run(dir, 'partscheck.mjs', ['reports', pattern]).status, 1);
  assert.equal(run(dir, 'partscheck.mjs', ['no-such-folder', pattern]).status, 2);
});

test('the times are written by a run, for every file in it', () => {
  const slow = `import { test } from 'node:test'; test('slow', async () => { await new Promise((ok) => { setTimeout(ok, 1200); }); });`;
  const dir = folder({ 'a.test.mjs': passes('a'), 'slow.test.mjs': slow });
  const r = run(dir, 'part.mjs', ['--measure', pattern]);
  assert.equal(r.status, 0, r.said); assert.ok(existsSync(join(dir, 'test', 'times.json')));
  const { seconds } = JSON.parse(readFileSync(join(dir, 'test', 'times.json'), 'utf8')) as { seconds: Record<string, number> };
  assert.deepEqual(Object.keys(seconds), ['test/a.test.mjs', 'test/slow.test.mjs']);
  assert.ok(seconds['test/slow.test.mjs']! >= 1.2 && seconds['test/slow.test.mjs']! < 30, JSON.stringify(seconds));
  assert.ok(seconds['test/a.test.mjs']! < seconds['test/slow.test.mjs']!, JSON.stringify(seconds));
});

test('no result is lost, however slowly the results are read', { timeout: 120_000 }, async () => {
  const long = "import { test } from 'node:test'; for (let i = 0; i < 200; i++) test(i + ' ' + 'x'.repeat(2000), () => {});";
  const dir = folder(Object.fromEntries(Array.from({ length: 16 }, (_, i) => [`t${i}.test.mjs`, long])));
  const child = spawn(process.execPath, [join(scripts, 'part.mjs'), pattern], { cwd: dir, env: inherited, stdio: ['ignore', 'pipe', 'inherit'] });
  const ended = new Promise<number | null>((ok) => { child.on('close', ok); });
  let said = '';
  // A piece can end inside the three bytes of a tick.
  child.stdout.setEncoding('utf8');
  // Every piece is taken a moment late, so the pipe is full when the run is over.
  child.stdout.on('data', (piece: string) => { said += piece; child.stdout.pause(); setTimeout(() => child.stdout.resume(), 5); });
  assert.equal(await ended, 0, said.slice(-2000));
  assert.equal(said.match(/^. \d+ x{2000} /gm)?.length, 3200);
  assert.match(said.slice(-2000), /tests 3200\b/);
});

test('a file whose results were cut off is red and says so', () => {
  // cork holds back what is written after it, so on every machine it is still waiting at the end.
  const r = run(folder({ 'a.test.mjs': passes('a'), 'b.test.mjs': `${passes('b')} process.stdout.cork();` }), 'part.mjs', [pattern]);
  assert.match(r.said, /a ran/); assert.doesNotMatch(r.said, /b ran/);
  assert.equal(r.status, 1, r.said);
  assert.match(r.said, /bytes of the results were never written/);
});

test('a run whose own output was cut off is red and says so', () => {
  const dir = folder({ 'a.test.mjs': passes('a') });
  // Only the run that collects the results holds back, not the files and not part.mjs.
  writeFileSync(join(dir, 'hold.cjs'), "if (process.execArgv.includes('--test') && !process.env.NODE_TEST_CONTEXT) process.stdout.cork();");
  const r = run(dir, 'part.mjs', [pattern], { NODE_OPTIONS: '--require ./hold.cjs' });
  assert.doesNotMatch(r.said, /a ran/);
  assert.equal(r.status, 1, r.said);
  assert.match(r.said, /bytes of the results were never written/);
});

test('on Windows two files run beside each other, and elsewhere as many as Node wants', () => {
  assert.deepEqual([company('win32'), company('linux'), company('darwin')], [['--test-concurrency=2'], [], []]);
});
