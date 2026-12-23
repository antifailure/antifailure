// The inspection and the iOS driver against real applications: the notes app on
// a simulator and in Electron, well and broken, and the probe app through the
// runner itself.
//
// None of this can run everywhere. Without a device it is skipped by name, and
// AF_REQUIRE_NATIVE makes a skip a failure, which is what the workflow sets, so
// a machine that lost its simulator is red and not quietly green.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { execFile, spawn } from 'node:child_process';
import { mkdir, mkdtemp, readFile, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { promisify } from 'node:util';
import { inspectReal } from './fixtures/native/run.ts';
import type { NativeReport } from '../src/ui-native/types.ts';

const run = promisify(execFile);
const here = import.meta.dirname; const native = join(here, 'fixtures/native');
const required = (process.env['AF_REQUIRE_NATIVE'] ?? '').split(',');

/** One machine does one part, because a simulator is slow and three of them wait
 *  for nobody. A part that is not one of these would check nothing. */
const PARTS = ['healthy', 'broken', 'probe'] as const; const part = process.env['AF_NATIVE_PART'];
if (part !== undefined && !PARTS.some((p) => p === part)) throw new Error(`AF_NATIVE_PART is ${part}, and the parts are ${PARTS.join(', ')}`);

function ready(t: TestContext, what: 'ios' | 'electron', name: string, mine: typeof PARTS[number]): boolean {
  if (part !== undefined && part !== mine) { t.skip(`another machine does the ${mine} part`); return false; }
  if (process.env[name]) return true;
  if (required.includes(what)) assert.fail(`${name} is not set, so ${what} was not checked`);
  t.skip(`${name} is not set, so ${what} was not checked`);
  return false;
}

async function backend(t: TestContext): Promise<string> {
  const child = spawn(process.execPath, [join(native, 'server.mjs')], { stdio: ['ignore', 'pipe', 'inherit'] });
  t.after(() => child.kill());
  return new Promise((ok) => child.stdout.once('data', (d: Buffer) => ok(String(d).trim())));
}

async function report(name: string, r: NativeReport): Promise<readonly string[]> {
  const dir = process.env['AF_NATIVE_REPORTS'];
  if (dir) { await mkdir(dir, { recursive: true }); await writeFile(join(dir, `${name}.json`), JSON.stringify(r, null, 1)); }
  console.log(`${name}: ${r.verdict} in ${Math.round(r.durationMs / 1_000)} s. ${r.detail}`);
  for (const f of r.findings) console.log(`  ${f.severity} ${f.kind} ${f.control ?? ''} ${f.condition ?? ''}: ${f.detail}`);
  for (const m of [...r.missing, ...r.unfinished.map((u) => `UNFINISHED ${u}`), r.leftOut]) console.log(`  . ${m}`);
  return r.findings.map((f) => f.kind);
}

/** What both broken copies carry, each a line in the application. */
const PLANTED = ['crashed', 'dead_control', 'no_way_back', 'unnamed_control', 'false_empty', 'false_success', 'double_submit', 'low_contrast', 'lost_input', 'control_unreachable'];

for (const kind of ['electron', 'ios'] as const) {
  const needs = kind === 'ios' ? 'AF_IOS_DEVICE' : 'AF_ELECTRON_BINARY';
  const open = async (t: TestContext, env: Readonly<Record<string, string>>) => {
    const path = kind === 'ios' ? (await run('bash', [join(native, 'ios/build.sh'), join(native, 'ios/App.swift'), 'Notes', 'dev.antifailure.notes', await mkdtemp(join(tmpdir(), 'af-notes-'))], { timeout: 300_000 })).stdout.trim() : join(native, 'electron');
    return inspectReal(kind, path, { base: await backend(t), id: 'dev.antifailure.notes', env });
  };
  test(`a healthy ${kind} application has nothing wrong with it`, async (t) => {
    if (!ready(t, kind, needs, 'healthy')) return;
    const r = await open(t, {}); await report(`${kind}-healthy`, r);
    assert.deepEqual(r.findings, []); assert.deepEqual(r.unfinished, []); assert.equal(r.verdict, 'pass');
    assert.ok(r.map.refused.some((x) => x.includes('Delete all')), 'what was left alone is said');
    assert.ok(r.conditions.includes('api_error') && r.conditions.includes('offline'), 'the backend was made to fail');
  });
  test(`every planted mistake in the broken ${kind} application is found`, async (t) => {
    if (!ready(t, kind, needs, 'broken')) return;
    const r = await open(t, { NOTES_BROKEN: '1' }); const kinds = await report(`${kind}-broken`, r);
    assert.deepEqual(PLANTED.filter((k) => !kinds.includes(k)), []); assert.equal(r.verdict, 'fail');
  });
}

test('the probe application passes, fails and proves nothing, through the runner itself', async (t) => {
  if (!ready(t, 'ios', 'AF_IOS_DEVICE', 'probe')) return;
  const dir = await mkdtemp(join(tmpdir(), 'af-probe-'));
  const built = (await run('bash', [join(here, '../../examples/mobile-probe/ios/build.sh'), dir], { timeout: 300_000 })).stdout.trim();
  const job = { surface: 'ios', artifacts: process.env['AF_NATIVE_REPORTS'] ?? dir, mobile: { id: 'dev.antifailure.probe', app: built, device: process.env['AF_IOS_DEVICE'] }, workflows: [
    { name: 'sign in', description: 'Sign in and see the greeting.', expect: ['Welcome back'] },
    { name: 'delete the account', description: 'Press Delete Account.', expect: ['The account was deleted'] },
    { name: 'order history', description: 'See the order history.', expect: ['Your order history'] },
  ] };
  await mkdir(job.artifacts, { recursive: true });
  const child = spawn(process.execPath, ['--experimental-strip-types', '--no-warnings', join(here, '../src/main.ts')], { stdio: ['pipe', 'pipe', 'pipe'] });
  const out = { stdout: '', stderr: '' };
  child.stdout.on('data', (d: Buffer) => { out.stdout += d; }); child.stderr.on('data', (d: Buffer) => { out.stderr += d; });
  child.stdin.end(JSON.stringify(job));
  await new Promise((r) => child.once('close', r));
  let doc: { results: { workflow: string; outcome: { verdict: string; detail: string }; evidence: { video?: string } }[] };
  try { doc = JSON.parse(out.stdout); } catch { assert.fail(`the runner gave no result: ${out.stdout.slice(0, 500)} ${out.stderr.slice(-2_000)}`); }
  for (const r of doc.results) console.log(`${r.workflow}: ${r.outcome.verdict} ${r.outcome.detail}`);
  assert.deepEqual(doc.results.map((r) => r.outcome.verdict), ['pass', 'fail', 'unverified']);
  assert.ok((await readFile(doc.results[0]!.evidence.video!)).length > 0, 'a recording is kept');
});
