import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { inspectUI } from '../src/ui/inspect.ts';
import type { UIJobDoc, UIReport } from '../src/ui/types.ts';
import { startSteadyApp, type SteadyOptions } from './fixtures/uisteady/server.ts';

const inspect = async (app: SteadyOptions, doc: Pick<UIJobDoc, 'maxMs' | 'changed' | 'maxPages' | 'everywhere'>): Promise<UIReport> => {
  const a = await startSteadyApp(app);
  try { return await inspectUI({ baseURL: a.url, artifacts: '/tmp', personas: [], doc: { seed: 'ui', users: 2, stepsPerUser: 2, maxWalks: 12, ...doc } }); } finally { await a.close(); }
};
const defects = (r: UIReport) => r.findings.filter((f) => f.severity === 'defect' && !f.extra).map((f) => `${f.kind} ${f.url}`).sort();
const CHANGED = ['/orders', '/invite', '/team'];

// The first has more time than it needs. The second has less than the work that
// decides just took on this machine, which is what a much slower one would have,
// and does it all the same.
test('how much time there is does not change what decides', { timeout: 600_000 }, async () => {
  const long = await inspect({}, { maxMs: 200_000, changed: CHANGED, maxPages: 4 });
  const short = await inspect({}, { maxMs: Math.round(long.decidedMs * 0.6), changed: CHANGED, maxPages: 6 });
  for (const r of [short, long]) {
    assert.deepEqual(r.unfinished, []);
    assert.deepEqual(defects(r), ['layout_shift /orders', 'server_error /invite']);
    assert.equal(r.verdict, 'fail');
  }
  // Its time is over before the rest of the application has its turn, and the
  // report says so in one sentence.
  assert.match(short.leftOut, /^The time left over did not reach \d+ of \d+ further checks( or \d+ controls on other pages)?\.$/);
});

test('the same pages with nothing wrong in them pass', { timeout: 600_000 }, async () => {
  const r = await inspect({ planted: false }, { maxMs: 200_000, changed: CHANGED, maxPages: 4 });
  assert.deepEqual([r.verdict, defects(r), r.unfinished], ['pass', [], []]);
});

// Every page takes a second and a half to answer, and it is stopped after fifteen.
test('an application too slow to be judged has not passed, and what is missing is named', { timeout: 300_000 }, async () => {
  const began = Date.now();
  const r = await inspect({ planted: false, slowMs: 1_500 }, { maxMs: 5_000, changed: CHANGED });
  assert.equal(r.verdict, 'blocked'); assert.ok(r.unfinished.length > 0);
  assert.ok(r.unfinished.some((u) => /^(?:following|pressing) "/.test(u)), `what the map had not done is named as well: ${r.unfinished.join(' ; ')}`);
  assert.match(r.detail, /too slow to be judged/); assert.ok(r.detail.includes(r.unfinished[0]!), r.detail);
  assert.ok(Date.now() - began < 90_000, 'and it was stopped');
});

test('a defect met only in the time left over is shown, marked, and does not decide', { timeout: 600_000 }, async () => {
  // Nothing says what changed, so only the start page is always looked at.
  const r = await inspect({}, { maxMs: 300_000, maxPages: 2 });
  const extra = r.findings.filter((f) => f.severity === 'defect');
  assert.ok(extra.some((f) => f.url === '/invite' && f.kind === 'server_error'), JSON.stringify(extra));
  assert.ok(extra.every((f) => f.extra)); assert.equal(r.verdict, 'pass');
});

// One place gets every check. The other two that the change touches get the core
// ones, are named, and still decide.
test('a touched page past the limit is still looked at and still decides', { timeout: 600_000 }, async () => {
  const r = await inspect({}, { maxMs: 200_000, changed: CHANGED, maxPages: 1 });
  assert.deepEqual(defects(r), ['layout_shift /orders', 'server_error /invite']); assert.equal(r.verdict, 'fail');
  assert.equal(r.coreOnly.length, 3, r.coreOnly.join()); assert.deepEqual(r.unfinished, []);
});

test('a change that names no page is looked for on every page, and what is found decides', { timeout: 600_000 }, async () => {
  const r = await inspect({}, { maxMs: 200_000, everywhere: true, maxPages: 1 });
  assert.deepEqual(defects(r), ['layout_shift /orders', 'server_error /invite']); assert.equal(r.verdict, 'fail');
  assert.equal(new Set(r.coreOnly).size, 11); assert.deepEqual(r.unfinished, []);
});

// The one that stops the database is asked and takes until the time is up. The
// sign out comes after it, so neither was done and both have to be said.
test('an outage that could not be made and a sign out nobody had time for are named', { timeout: 300_000 }, async () => {
  const app = createServer((q, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><title>Notes</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>${q.url === '/out' ? 'Signed out' : 'Notes'}</h1><p><a href="/out">Sign out</a></p></body></html>`); });
  const maxMs = 25_000; const until = Date.now() + maxMs * 3 + 2_000;
  const gate = createServer((_, r) => { setTimeout(() => { r.writeHead(500); r.end('no container to stop'); }, Math.max(0, until - Date.now())); });
  const at = async (s: typeof app) => { await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok)); return `http://127.0.0.1:${(s.address() as { port: number }).port}`; };
  try {
    const r = await inspectUI({ baseURL: await at(app), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxPages: 1, conditions: [], viewports: [{ name: 'laptop', width: 1280, height: 800, mobile: false }], maxMs, outage: { url: await at(gate), token: 't' } } });
    assert.ok(r.unfinished.some((u) => u.startsWith('signing out from /')), r.unfinished.join());
    assert.ok(r.unfinished.some((u) => /The database was not stopped|stopping the real database/.test(u)), r.unfinished.join());
    assert.equal(r.verdict, 'blocked');
  } finally { for (const s of [app, gate]) { s.closeAllConnections(); s.close(); } }
});

test('a database nobody had time to stop is named, and is left running', { timeout: 300_000 }, async () => {
  const app = await startSteadyApp({ planted: false, slowMs: 1_500 }); let stopped = 0;
  const gate = createServer((_, r) => { stopped++; r.end('ok'); }); await new Promise<void>((ok) => gate.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: app.url, artifacts: '/tmp', personas: [], doc: { seed: 'ui', users: 0, maxWalks: 12, maxMs: 5_000, changed: CHANGED, outage: { url: `http://127.0.0.1:${(gate.address() as { port: number }).port}`, token: 't' } } });
    assert.ok(r.unfinished.includes('stopping the real database'), r.unfinished.join()); assert.equal(stopped, 0); assert.equal(r.verdict, 'blocked');
  } finally { await app.close(); gate.closeAllConnections(); gate.close(); }
});
