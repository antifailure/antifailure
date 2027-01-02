// No driver repeats a secret, whatever a program does to it on the way out.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import { fileURLToPath } from 'node:url';
import type { WorkflowResult } from '../src/execute.ts';
import { finish, hideSecrets, plain, quiet, type Finished } from '../src/finish.ts';
import { runDesktop } from '../src/drivers/desktop.ts';
import { runMobile } from '../src/drivers/mobile.ts';
import { nullSink } from '../src/live.ts';
import { failureSentence } from '../src/workflow.ts';

const KEY = 'Zq7PlantedAlphaKey9xKw4'; const PASS = 'Af-made0up1quirkyx2!1'; const DB = 'DbPw77PlantedBravo55';
const PIN = '8k+q2'; const known = { secrets: [KEY], short: [PIN], personal: [PASS] };
/** half is the longest part of a planted value that can still be read. */
function readable(text: string): string | undefined {
  const flat = text.replace(/\\u001b|\u001b/g, '\u001b').replace(/\u001b\[[0-9;]*m/g, '').replace(/\\r|\\n|\\|\s/g, '');
  for (const v of [KEY, PASS, DB]) for (let i = 0; i + 7 <= v.length; i++) if (flat.includes(v.slice(i, i + 7))) return v.slice(i, i + 7);
  return undefined;
}
const result = (text: string, steps: string[]): WorkflowResult => ({
  workflow: 'w', outcome: { verdict: 'fail', cause: 'expectation-not-met', detail: text, reproduction: [text], attempts: [{ cause: 'expectation-not-met', detail: text, durationMs: 1 }] } as never,
  steps, evidence: { console: [text], failed: [text], video: '/a/b.webm' }, durationMs: 1, startedAt: 'a', finishedAt: 'b',
});
const WAYS: Record<string, string> = {
  whole: `key ${KEY} end`, password: `login ${PASS} end`, colour: `key ${KEY.slice(0, 9)}\u001b[31m${KEY.slice(9)}\u001b[0m end`, 'line break': `key ${KEY.slice(0, 9)}\r\n${KEY.slice(9)} end`,
  title: `key ${KEY.slice(0, 5)}\u001b]0;hello\u0007${KEY.slice(5)} end`, 'zero width': `key ${KEY.slice(0, 5)}\u200b${KEY.slice(5)} end`, 'other case': `key ${KEY.toUpperCase()} end`, twice: `${KEY}${KEY} end`, address: `postgres://app:${DB}@db.internal:5432/orders end`,
};

test('every way a program can print a secret is hidden in every field', () => {
  for (const [name, text] of Object.entries(WAYS)) {
    const out = finish(result(text, text.split('\n')), known); const said = JSON.stringify(out);
    assert.equal(readable(said), undefined, `${name}: ${said}`); if (name !== 'address') assert.match(out.outcome.detail, /\[redacted\]/, name); assert.match(out.outcome.detail, /end$/, `${name}: the rest is still there`);
    assert.equal(out.steps.length, text.split('\n').length, `${name}: a step went missing`); assert.equal(out.evidence.video, '/a/b.webm');
  }
});
test('what is going to be quoted has no password of an address, and no cut inside a word', () => {
  assert.equal(hideSecrets(`at postgres://app:${DB}@db/orders`, known), 'at postgres://app:[redacted]@db/orders');
  const words = Array.from({ length: 60 }, (_, i) => `word${i}x`); const said = failureSentence(`Something went wrong ${words.join(' ')}`)!;
  assert.match(said, /\.\.\.$/); assert.ok(said.length <= 300 && said.length > 250); assert.ok(words.includes(said.slice(0, -3).split(' ').at(-1)!), said);
});
test('a short secret is hidden where it stands by itself, and not inside a word', () => {
  const out = finish(result(`pin ${PIN}, x${PIN} (${PIN})`, [`is ${PIN}`]), known); assert.equal(out.outcome.detail, `pin [redacted], x${PIN} ([redacted])`); assert.deepEqual(out.steps, ['is [redacted]']);
});
test('every field of a result comes through, and each that holds text is hidden', () => {
  const full: Required<WorkflowResult> = { ...result(`key ${KEY} end`, ['s']), scheduling: { start: 2, rank: 0 }, controlVerdicts: ['pass', 'fail'], controlLeaves: [{ labels: [KEY], status: 'fail' }], alternatives: [KEY], personality: 'calm', usage: { calls: 1 } as never, visited: [`http://a.test/${KEY}/x`], requests: [{ method: 'GET', path: `/v/${PASS}` }], refused: [{ host: 'pay.test', port: 443, kind: 'script', needed: 'yes' }], serverErrors: [{ page: `/r/${KEY}`, status: 500 }] };
  const out = finish(full, known); assert.deepEqual(Object.keys(out).sort(), Object.keys(full).sort()); assert.equal(readable(JSON.stringify(out)), undefined, JSON.stringify(out));
  assert.deepEqual(out.scheduling, full.scheduling);
  assert.deepEqual(out.controlVerdicts, full.controlVerdicts);
  assert.deepEqual(out.refused, full.refused, 'the engine looks the host up as it was asked for');
  assert.deepEqual(Object.keys(finish(result('x', []), known)).includes('visited'), false, 'an absent field stays absent');
});
test('the seconds of a video come through, and an absent one stays absent', () => {
  const timed = result('a\nb', ['a', 'b']);
  const out = finish({ ...timed, evidence: { ...timed.evidence, stepsAt: [0, 2.5], failedAt: 2.5 } }, known);
  assert.deepEqual(out.evidence.stepsAt, [0, 2.5]); assert.equal(out.evidence.failedAt, 2.5); assert.equal(out.steps.length, 2);
  // The very start is a second too.
  assert.equal(finish({ ...timed, evidence: { ...timed.evidence, stepsAt: [0], failedAt: 0 } }, known).evidence.failedAt, 0);
  assert.deepEqual(Object.keys(finish(timed, known).evidence).sort(), ['console', 'failed', 'video']);
});
test('the address and the action of a step are hidden too', () => {
  const heard: object[] = []; const sink = quiet({ ...nullSink(), step: (_, e) => { heard.push(e); } }, known);
  sink.step('a', { text: 'Open it', url: `http://a.test/v/${KEY}?t=${PASS}`, action: `press ${KEY}` }); sink.step('a', { text: 'plain' });
  assert.equal(readable(JSON.stringify(heard)), undefined, JSON.stringify(heard)); assert.equal((heard[0] as { url: string }).url, '/v/:token?t='); assert.deepEqual(heard[1], { text: 'plain' });
});
test('a text without a secret is left alone, and twice is the same as once', () => {
  const plainText = 'Total 12.00 for 3 orders.\n\tProduct line, planted alpha key'; assert.equal(hideSecrets(plainText, known), plainText); assert.equal(plain('a\tb\nc'), 'a\tb\nc');
  assert.deepEqual(finish(result(plainText, ['one', 'two']), known).steps, ['one', 'two']);
  const once = finish(result(Object.values(WAYS).join(' '), Object.values(WAYS)), known); assert.deepEqual(finish(once, known), once);
});
test('a watcher is told no secret either, also when its halves are two steps', () => {
  const heard: string[] = []; const sink = quiet({ ...nullSink(), step: (a, e) => { heard.push(`${a}:${e.text}`); } }, known); const desc = { id: 'a', surface: 'terminal' as const };
  sink.step('a', { text: 'hello' }); assert.deepEqual(heard, ['a:hello'], 'an ordinary step does not wait');
  sink.step('a', { text: `key ${KEY.slice(0, 10)}` }); sink.step('b', { text: 'other' }); assert.deepEqual(heard, ['a:hello', 'b:other']);
  sink.step('a', { text: `${KEY.slice(10)} more` }); assert.equal(heard.length, 4); assert.equal(readable(heard.join('\n')), undefined, heard.join('|')); assert.match(heard[3]!, /more$/);
  sink.step('a', { text: `key ${KEY.slice(0, 12)}` }); sink.agent(desc, 'ended', 'fail'); assert.equal(heard.length, 5); assert.equal(readable(heard[4]!), undefined, heard[4]);
  sink.step('a', { text: `ends in ${KEY.slice(0, 4)}` }); sink.done({ passed: 0, failed: 0, flaky: 0, blocked: 0, unverified: 0 }); assert.equal(heard[5], `a:ends in ${KEY.slice(0, 4)}`, 'a few letters are no secret');
});
test('a result that went around the last step does not compile', () => {
  const raw = result('x', []);
  // @ts-expect-error a driver has to go through finish(). When this line stops being an error, the type no longer guards the document.
  const around: Finished = raw; const through: Finished = finish(raw, known); assert.ok(around && through);
});

/** main runs the real program the engine starts, and what a watcher hears. */
async function main(job: object): Promise<{ said: string; live: string; doc: { results: WorkflowResult[] } }> {
  const dir = mkdtempSync(join(tmpdir(), 'af-fin-')); const at = process.platform === 'win32' ? `\\\\.\\pipe\\af-fin-${process.pid}-${Date.now()}` : join(dir, 's'); let live = '';
  const server = createServer((c) => { c.on('error', () => undefined); c.on('data', (d) => { live += d.toString(); }); }); await new Promise<void>((r) => server.listen(at, r));
  try {
    const kid = spawn(execPath, ['--experimental-strip-types', '--no-warnings', fileURLToPath(new URL('../src/main.ts', import.meta.url))], { stdio: ['pipe', 'pipe', 'inherit'] }); let said = '';
    kid.stdout.on('data', (d: Buffer) => { said += d.toString(); });
    kid.stdin.end(JSON.stringify({ base_url: 'http://127.0.0.1:1', artifacts: dir, work_dir: dir, workflows: [], live: at, headless: true, secrets: [KEY], personas: [{ name: 'p', email: 'p@example.test', login: 'password', password: PASS }], ...job }));
    await new Promise((r) => { kid.on('close', r); }); return { said, live, doc: JSON.parse(said) as { results: WorkflowResult[] } };
  } finally { server.close(); rmSync(dir, { recursive: true, force: true }); }
}
const print = (text: string, more = '') => ({ name: 'w', description: 'Run it.', command: execPath, args: ['-e', `process.stdout.write(Buffer.from('${Buffer.from(text).toString('base64')}','base64').toString()+'\\n')${more}`], expect: ['"never printed"'] });

test('the terminal driver, through the real program: a pipe', async () => {
  const cut = `${KEY.slice(0, 11)}\n${KEY.slice(11)} ${'word '.repeat(28)}`; const failed = `Error: ${'why '.repeat(66)}${KEY.slice(0, 14)}\n${KEY.slice(14)}`;
  const { said, live, doc } = await main({ surface: 'terminal', terminal: [...Object.values(WAYS), cut, failed].map((t, i) => ({ ...print(t), name: `w${i}` })) });
  assert.equal(doc.results.length, 11); assert.ok(doc.results.every((r) => r.outcome.verdict === 'fail' && r.steps.length > 1), said); assert.equal(readable(said), undefined, said); assert.ok(live.length > 1000); assert.equal(readable(live), undefined, live);
});
test('the terminal driver, through the real program: a narrow screen', { skip: process.platform === 'win32' ? 'a Windows terminal draws the lines itself' : false }, async () => {
  const { said, live, doc } = await main({ surface: 'terminal', terminal: [{ ...print(`reached ${KEY}`, ';setTimeout(()=>{},700)'), screen: { rows: 24, cols: 20 } }] });
  assert.match(doc.results[0]!.outcome.detail, /reached/, said); assert.equal(readable(said), undefined, said); assert.equal(readable(live), undefined, live);
});
test('the desktop driver', async () => {
  const [raw] = await runDesktop({ app: { kind: 'electron', command: 'x' } as never, workflows: [{ name: 'w', description: 'Open it.', expect: ['"x"'] }] as never, open: () => Promise.reject(new Error(`It said ${KEY} and left`)) } as never);
  assert.ok(readable(JSON.stringify(raw)), 'the control: the driver itself does not hide it'); const said = JSON.stringify(finish(raw!, known)); assert.match(said, /and left/); assert.equal(readable(said), undefined, said);
});
test('the mobile driver', async () => {
  const heard: string[] = []; const live = quiet({ ...nullSink(), step: (_, e) => { heard.push(e.text); } }, known);
  const [raw] = await runMobile({ platform: { surface: 'ios' } as never, workflows: [{ name: 'w', description: 'Open it.', expect: ['"x"'] }] as never, serverURL: `http://app:${DB}@127.0.0.1:1/${KEY}`, artifacts: '/tmp', live });
  assert.ok(readable(JSON.stringify(raw)), 'the control: the driver itself does not hide it'); const said = JSON.stringify(finish(raw!, known)); assert.match(said, /Appium/); assert.equal(readable(said), undefined, said);
  const job = {
    platform: { surface: 'android' } as never,
    workflows: [{ name: 'w', description: 'Open it.', expect: ['"x"'] }] as never,
    artifacts: '/tmp', live,
  };
  // Android refuses an address with a password in it before anything is reported.
  await assert.rejects(runMobile({ ...job, serverURL: `http://app:${DB}@127.0.0.1:1/${KEY}` }),
    (err: Error) => /local Android test endpoint/.test(err.message) && readable(err.message) === undefined);
  const [local] = await runMobile({ ...job, serverURL: `http://127.0.0.1:1/${KEY}` });
  assert.ok(local);
  assert.equal(local.outcome.verdict, 'blocked');
  assert.match(local.outcome.detail, /Appium server is listening at http:\/\/127\.0\.0\.1:1,/);
  assert.equal(readable(JSON.stringify([local, heard])), undefined);
  const shown = JSON.stringify(finish(local, known));
  assert.match(shown, /Appium/);
  assert.equal(readable(shown), undefined);
});
