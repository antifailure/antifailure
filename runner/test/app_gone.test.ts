// A change that crashes the application is a failure of the change.
//
// The browser throws when nothing answers, and everything thrown was put down to
// the runner, so a crash was reported as blocked. Real programs that really end, and
// a real browser, because what a connection to a dead program looks like is theirs.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, type ChildProcess } from 'node:child_process';
import { once } from 'node:events';
import { createServer as http, type Server } from 'node:http';
import { createServer } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run, type Job } from '../src/execute.ts';
import { useGate } from '../src/gate.ts';
import type { Workflow } from '../src/workflow.ts';

const APP = `
require('node:http').createServer((q, r) => {
  if (q.url === '/crash') process.exit(1);
  if (q.url === '/reset-crash') { q.socket.resetAndDestroy(); process.exit(1); }
  if (q.url === '/reset') { q.socket.resetAndDestroy(); return; }
  r.writeHead(200, { 'content-type': 'text/html' });
  r.end({
    '/shop': '<h1>Shop</h1><a href="/crash">Checkout</a>',
    '/call': '<h1>Shop</h1><button onclick="fetch(\\'/crash\\').catch(() => {})">Checkout</button>',
    '/orders': '<h1>Orders</h1><p>paid</p>',
  }[q.url] ?? '');
}).listen(Number(process.argv[1] ?? 0), '127.0.0.1', function () { console.log(this.address().port); });`;

// What publishes a container's port: it takes every connection, and drops the ones
// nobody behind it wants.
const PUBLISHED = `
const { connect, createServer } = require('node:net');
createServer((from) => {
  const to = connect(Number(process.argv[1]), '127.0.0.1');
  from.on('error', () => to.destroy()).pipe(to).on('error', () => from.resetAndDestroy()).pipe(from);
}).listen(0, '127.0.0.1', function () { console.log(this.address().port); });`;

/** gateThat stands in for the engine's gate, whose way to the environment's sidecar
 *  answers what it is told to. Returns what it was asked after the browser's own. */
async function gateThat(answers: string, own: string) {
  const asked: string[] = [];
  const server = createServer((from) => {
    from.on('error', () => undefined).once('data', (d) => {
      const head = String(d);
      const mine = /gate\.antifailure\.invalid/.test(head);
      if (/^GET http/.test(head) && !mine && !/^Host:/im.test(head)) asked.push(head);
      from.end(`HTTP/1.1 ${!/^Proxy-Authorization:/im.test(head) ? '407 Asked\r\nProxy-Authenticate: Basic realm="x"'
        : mine ? '204 No Content' : answers}\r\nContent-Length: 0\r\nConnection: close\r\n\r\n`);
    });
  });
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  useGate({ proxy: `http://127.0.0.1:${(server.address() as { port: number }).port}`, username: 'u', password: 'p', own: [own] });
  return { asked, close: () => { useGate(undefined); server.close(); } };
}

async function drive(workflows: readonly Partial<Workflow>[], more: Partial<Job> & { ended?: boolean; published?: boolean; gate?: string; asked?: string[] } = {}) {
  const app = spawn(process.execPath, ['-e', APP], { stdio: ['ignore', 'pipe', 'inherit'] });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-gone-'));
  const { ended, published, gate: answers, asked, ...job } = more;
  let gate: Awaited<ReturnType<typeof gateThat>> | undefined;
  let front: ChildProcess | undefined;
  try {
    const [port] = await once(app.stdout, 'data') as [Buffer];
    let at = Number(String(port));
    if (published) {
      front = spawn(process.execPath, ['-e', PUBLISHED, String(at)], { stdio: ['ignore', 'pipe', 'inherit'] });
      at = Number(String((await once(front.stdout!, 'data') as [Buffer])[0]));
    }
    if (answers) gate = await gateThat(answers, `127.0.0.1:${at}`);
    if (ended) {
      app.kill('SIGKILL');
      await once(app, 'exit');
    }
    return (await run({
      baseURL: `http://127.0.0.1:${at}`, artifacts, personas: [], headless: true,
      workflows: workflows.map((w, i) => ({ name: `w${i}`, description: 'Check out', expect: ['The order was placed'], ...w })),
      ...job,
    })).map((r) => r.outcome);
  } finally {
    if (gate) asked?.push(...gate.asked);
    gate?.close();
    app.kill('SIGKILL');
    front?.kill('SIGKILL');
    rmSync(artifacts, { recursive: true, force: true });
  }
}

test('a press that crashes the application fails, and the workflow after it is blocked and names it', async () => {
  const [pressed, after] = await drive([{ startPath: '/shop' }, { startPath: '/orders', expect: ['"paid"'] }]);
  assert.equal(pressed!.verdict, 'fail', pressed!.detail);
  assert.equal(pressed!.cause, 'application-error');
  assert.match(pressed!.detail, /\/crash/);
  assert.equal(after!.verdict, 'blocked', after!.detail);
  assert.equal(after!.cause, 'environment-incomplete');
  assert.match(after!.detail, /went away while the task w0 ran/);
});

test('a page that crashes the application when it is opened fails', async () => {
  const [opened] = await drive([{ startPath: '/crash' }]);
  assert.equal(opened!.verdict, 'fail', opened!.detail);
  assert.match(opened!.detail, /no answer for \/crash/);
});

test('a reset on the first page followed by a refused connection identifies the crashing workflow', async () => {
  const [opened, after] = await drive([{ startPath: '/reset-crash' }, { startPath: '/orders' }], { concurrency: 1 });
  assert.equal(opened!.verdict, 'fail', opened!.detail);
  assert.equal(opened!.cause, 'application-error');
  assert.match(opened!.detail, /no answer for \/reset-crash \(ERR_CONNECTION_RESET\)/);
  assert.equal(after!.verdict, 'blocked', after!.detail);
  assert.match(after!.detail, /went away while the task w0 ran/);
});

test('a reset alone is not evidence that the first workflow crashed the application', async () => {
  const [reset] = await drive([{ startPath: '/reset' }]);
  assert.equal(reset!.verdict, 'blocked', reset!.detail);
  const [published] = await drive([{ startPath: '/orders' }], { published: true, ended: true });
  assert.equal(published!.verdict, 'blocked', published!.detail);
});

test('after a healthy workflow only the workflow whose reset ends the application fails', async () => {
  const orders = { startPath: '/orders', expect: ['"paid"'] };
  const all = await drive([orders, { startPath: '/reset-crash' }, orders], { concurrency: 1 });
  assert.deepEqual(all.map((o) => o.verdict), ['pass', 'fail', 'blocked']);
  assert.equal(all[1]!.cause, 'application-error');
  assert.match(all[1]!.detail, /no answer for \/reset-crash/);
  assert.match(all[2]!.detail, /went away while the task w1 ran/);
});

test('after a healthy workflow a reset alone does not count as a crash', async () => {
  const orders = { startPath: '/orders', expect: ['"paid"'] };
  const all = await drive([orders, { startPath: '/reset' }, orders], { concurrency: 1 });
  assert.deepEqual(all.map((o) => o.verdict), ['pass', 'blocked', 'pass']);
  assert.notEqual(all[1]!.cause, 'application-error');
});

test('a call that crashes the application behind a page that stays fails on the first attempt', async () => {
  const [called] = await drive([{ startPath: '/call' }], { attempts: 1 });
  assert.equal(called!.verdict, 'fail', called!.detail);
  assert.equal(called!.cause, 'application-error');
});

test('a crash behind a published port, which still takes connections, fails too', async () => {
  const [pressed, after] = await drive([{ startPath: '/shop' }, { startPath: '/orders', expect: ['"paid"'] }], { published: true });
  assert.equal(pressed!.verdict, 'fail', pressed!.detail);
  assert.equal(after!.verdict, 'blocked', after!.detail);
  assert.match(after!.detail, /went away while the task w0 ran/);
});

test('a page that ends the application each time fails, also where something starts it anew', async () => {
  const [pressed, after] = await started(500, [{ startPath: '/shop' }, { startPath: '/orders', expect: ['"paid"'] }]);
  assert.equal(pressed!.verdict, 'fail', pressed!.detail);
  assert.notEqual(after!.verdict, 'fail', after!.detail);
});

test('workflows that did nothing wrong never fail while an application that crashed is started again', async () => {
  const [crashed, ...healthy] = await started(12_000, [{ startPath: '/crash' }, ...Array.from({ length: 3 }, () => ({ startPath: '/orders', expect: ['"paid"'] }))]);
  assert.equal(crashed!.verdict, 'fail', crashed!.detail);
  for (const one of healthy) assert.ok(['pass', 'blocked'].includes(one!.verdict), `${one!.verdict} ${one!.detail}`);
  assert.ok(healthy.some((o) => o!.verdict === 'blocked' && /went away while the task w0 ran/.test(o!.detail)), JSON.stringify(healthy));
});

test('of workflows that run side by side only the one that ended the application fails', async () => {
  // The others have their page already when it ends, and look for a word that is not there.
  const all = await drive([{ startPath: '/call' }, { startPath: '/orders', expect: ['"nothing"'] }, { startPath: '/orders' }], { concurrency: 3, attempts: 2 });
  assert.equal(all[0]!.verdict, 'fail', all[0]!.detail);
  assert.ok(all.slice(1).every((o) => o!.cause !== 'application-error'), JSON.stringify(all));
});

/** started runs workflows one after the other on an application that something starts
 *  again, so many milliseconds after each crash. */
async function started(after: number, workflows: readonly Partial<Workflow>[]) {
  let restart: NodeJS.Timeout | undefined;
  const start = (port: number) => spawn(process.execPath, ['-e', APP, String(port)], { stdio: ['ignore', 'pipe', 'inherit'] });
  let app = start(0);
  let at: number;
  function again() {
    restart = setTimeout(() => {
      app = start(at);
      app.once('exit', again);
    }, after);
  }
  const artifacts = mkdtempSync(join(tmpdir(), 'af-gone-'));
  try {
    at = Number(String((await once(app.stdout, 'data') as [Buffer])[0]));
    app.once('exit', again);
    return (await run({ baseURL: `http://127.0.0.1:${at}`, artifacts, personas: [], headless: true, attempts: 1, concurrency: 1,
      workflows: workflows.map((w, i) => ({ name: `w${i}`, description: 'Check out', expect: ['"placed"'], ...w })) })).map((r) => r.outcome);
  } finally {
    clearTimeout(restart);
    app.off('exit', again);
    if (app.kill('SIGKILL')) await once(app, 'exit');
    rmSync(artifacts, { recursive: true, force: true });
  }
}

// A development server starts again when a file changed, and whoever asks meanwhile
// is refused.
for (const away of [800, 5_000]) test(`a server that is away for ${away} ms while it starts again is not blamed`, async () => {
  let up = createHTTP(); let port = 0; let over: NodeJS.Timeout | undefined; let done = false;
  function createHTTP() {
    return http((q, r) => {
      r.writeHead(200, { 'content-type': 'text/html', connection: 'close' });
      r.end(q.url === '/save' ? '<h1>Saved</h1>' : q.url === '/orders' ? '<h1>Orders</h1><p>paid</p>' : '<h1>Shop</h1><a href="/save">Save</a>');
      if (q.url === '/save' && !done) { done = true; setTimeout(() => { up.close(); up.closeAllConnections(); over = setTimeout(() => { up = createHTTP(); up.listen(port, '127.0.0.1'); }, away); }, 100); }
    });
  }
  up.listen(0, '127.0.0.1'); await once(up, 'listening'); port = (up.address() as { port: number }).port;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-gone-'));
  try {
    const all = (await run({ baseURL: `http://127.0.0.1:${port}`, artifacts, personas: [], headless: true, workflows: [
      { name: 'save', description: 'Press Save', expect: ['"Saved"'], startPath: '/' }, { name: 'orders', description: 'Orders', expect: ['"paid"'], startPath: '/orders' }] })).map((r) => r.outcome);
    for (const o of all) assert.ok(!['fail', 'flaky'].includes(o.verdict) || o.cause !== 'application-error', `${o.verdict} ${o.detail}`);
    assert.equal(all[0]!.verdict, 'pass', all[0]!.detail); assert.notEqual(all[1]!.verdict, 'fail', all[1]!.detail);
  } finally { clearTimeout(over); up.closeAllConnections(); up.close(); rmSync(artifacts, { recursive: true, force: true }); }
});

test('the run waits once for an application that has gone, and not for every workflow', async () => {
  const from = Date.now();
  const all = await drive([{ startPath: '/shop' }, ...Array.from({ length: 5 }, () => ({ startPath: '/orders', expect: ['"paid"'] }))], { concurrency: 1 });
  assert.equal(all[0]!.verdict, 'fail', all[0]!.detail);
  for (const one of all.slice(1)) assert.equal(one!.verdict, 'blocked', one!.detail);
  assert.match(all[0]!.detail, /asked 6 more times in 1[5-9] seconds/);
  assert.match(all[5]!.detail, /went away while the task w0 ran/);
  // The first one takes about 20 seconds, and each of the ten attempts after it about 2.
  assert.ok(Date.now() - from < 60_000, `${Date.now() - from} ms`);
});

test('an application that only talks to browsers is asked by one', async () => {
  // It is away for 2.5 seconds, and closes the connection of everything that is no browser.
  let up: Server; let port = 0; let over: NodeJS.Timeout | undefined; let done = false;
  const start = () => http((q, r) => {
    if (!/Mozilla/.test(q.headers['user-agent'] ?? '')) { q.socket.destroy(); return; }
    r.writeHead(200, { 'content-type': 'text/html', connection: 'close' });
    r.end(q.url === '/orders' ? '<h1>Orders</h1><p>nothing</p>' : '<h1>Shop</h1><a href="/orders">Orders</a>');
  });
  const away = http((q) => { q.socket.destroy(); });
  let stopped = false;
  up = http((q, r) => {
    if (q.url === '/orders' && !done) {
      done = true; q.socket.destroy(); up.close(); up.closeAllConnections();
      away.listen(port, '127.0.0.1');
      over = setTimeout(() => { away.close(() => { if (!stopped) { up = start(); up.listen(port, '127.0.0.1'); } }); away.closeAllConnections(); }, 2_500);
      return;
    }
    r.writeHead(200, { 'content-type': 'text/html', connection: 'close' }); r.end('<h1>Shop</h1><a href="/orders">Orders</a>');
  });
  up.listen(0, '127.0.0.1'); await once(up, 'listening'); port = (up.address() as { port: number }).port;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-gone-'));
  try {
    const [one] = await run({ baseURL: `http://127.0.0.1:${port}`, artifacts, personas: [], headless: true, attempts: 1,
      workflows: [{ name: 'orders', description: 'Press Orders', expect: ['"paid"'], startPath: '/' }] });
    assert.notEqual(one!.outcome.cause, 'application-error', one!.outcome.detail);
    assert.doesNotMatch(one!.outcome.detail, /did not answer/);
  } finally {
    stopped = true;
    clearTimeout(over);
    away.closeAllConnections(); away.close();
    up.closeAllConnections(); up.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
});

test('an application that was never there is still blocked, and one that is there is not blamed', async () => {
  const [never] = await drive([{ startPath: '/shop' }], { ended: true });
  assert.equal(never!.verdict, 'blocked', never!.detail);
  const [there] = await drive([{ startPath: '/orders' }]);
  assert.equal(there!.verdict, 'unverified', there!.detail);
});

// To the runner a Docker that stopped is a crashed application: every connection is
// refused. The engine's gate reaches another container of the same environment, and
// says so when it cannot.
test('an environment whose machine went away is blocked, and the change is not blamed', async () => {
  const [pressed, after] = await drive([{ startPath: '/shop' }, { startPath: '/orders', expect: ['"paid"'] }],
    { gate: '502 Bad Gateway\r\nX-Antifailure-Decision: unavailable' });
  for (const one of [pressed!, after!]) {
    assert.equal(one.verdict, 'blocked', one.detail);
    assert.equal(one.cause, 'environment-incomplete');
    assert.match(one.detail, /says nothing about the change/);
  }
});

test('an application that crashed beside a container that still answers has failed', async () => {
  const asked: string[] = [];
  const [pressed] = await drive([{ startPath: '/shop' }], { gate: '400 Bad Request', asked });
  assert.equal(pressed!.verdict, 'fail', pressed!.detail);
  assert.ok(asked.length > 0, 'the gate was never asked');
});
