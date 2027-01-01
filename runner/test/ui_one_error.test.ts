// One error that several pages throw is one error, and two errors never are. The engine says
// it once by what is worked out here, from pages that really throw.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { merge } from '../src/ui/inspect.ts';
import type { Met } from '../src/ui/asked.ts';
import { rate } from '../src/ui/stats.ts';
import { check } from './ui_asked_app.ts';
import { watchedWindow } from './fixtures/window.ts';

let browser: Browser; let url = '';
const inline = '<script>throw new Error("The list is empty")</script>';
const PAGES: Record<string, string> = {
  '/a': '<script src="/shared.js"></script><script>menu(12)</script>', '/b': '<script src="/shared.js"></script><script>menu(7345)</script>',
  '/words': '<script src="/shared.js"></script><script>say("Orders are gone")</script>', '/other': '<script src="/shared.js"></script><script>say("Prices are gone")</script>',
  '/404': '<script src="/shared.js"></script><script>say("The answer was HTTP 404")</script>', '/500': '<script src="/shared.js"></script><script>say("The answer was HTTP 500")</script>',
  '/here': '<script src="/shared.js"></script><script>menu(1)</script>', '/there': '<script src="/shared.js"></script><script>list(1)</script>',
  '/x1': '<script src="/shared.js"></script><script>one()</script>', '/x2': '<script src="/shared.js"></script><script>two()</script>',
  '/old': '<script src="/shared.js?v=1"></script><script>menu(12)</script>', '/new': '<script src="/shared.js?v=2"></script><script>menu(12)</script>',
  '/missing': '<script src="/shared.js"></script><script>say("Request failed (404)")</script>', '/failed': '<script src="/shared.js"></script><script>say("Request failed (500)")</script>',
  '/p1': inline, '/p2': inline,
  '/bare': '<script>setTimeout(()=>{throw "The list is empty"})</script>', '/bare-too': '<script>setTimeout(()=>{throw "The list is empty"})</script>',
};
// Started from a timer, so that the way to the error is in the shared file alone.
const SHARED = `const menu=(n)=>setTimeout(run,0,n);
function run(n){throw new Error('Order '+n+' is not there')}
const list=(n)=>setTimeout(draw,0,n);
function draw(n){throw new Error('Order '+n+' is not there')}
const say=(what)=>setTimeout(tell,0,what);
function tell(what){throw new Error(what)}
function helper(){throw new Error('No answer')}
function first(){helper()}
function second(){helper()}
const one=()=>setTimeout(first,0);const two=()=>setTimeout(second,0);`;
const app = createServer((q, r) => {
  if (q.url?.split('?')[0] === '/shared.js') { r.writeHead(200, { 'content-type': 'text/javascript' }).end(SHARED); return; }
  r.writeHead(200, { 'content-type': 'text/html' }).end(`<!doctype html><html lang="en"><head><title>Shop</title><link rel="icon" href="data:,"></head><body><h1>Shop</h1>${PAGES[q.url!] ?? ''}</body></html>`);
});
before(async () => { browser = await chromium.launch(); await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); url = `http://127.0.0.1:${(app.address() as AddressInfo).port}`; });
after(async () => { await browser.close(); app.closeAllConnections(); app.close(); });

const thrown = async (path: string): Promise<Met> => {
  const p = await watchedWindow(browser);
  try {
    await p.pw.goto(url + path, { waitUntil: 'load' });
    for (let i = 0; i < 100; i++) { const o = (await p.watch.take()).observations.find((f) => f.kind === 'uncaught_error'); if (o) return { o }; await p.pw.waitForTimeout(50); }
    throw new Error(`${path} threw nothing`);
  } finally { await p.close(); }
};
const found = (all: readonly Met[]) => merge(all.map((m) => ({ ...m, path: [] })), { at: `${url}/`, seed: 's' });
const both = async (one: string, two: string) => { const all = found(await Promise.all([thrown(one), thrown(two)])); assert.equal(all.length, 2, 'each page keeps its own answer'); return all.map((f) => f.same); };

test('one error of a shared script is the same on two pages, whatever number it names', { timeout: 60_000 }, async () => {
  const [a, b] = await both('/a', '/b'); assert.ok(a); assert.equal(a, b);
});
test('one shared error keeps every affected page even under one route', async () => {
  const a = await thrown('/a');
  const pages = ['/orders/12', '/orders/34', '/orders/56'];
  const all = found(pages.map((page, i) => ({
    ...a, o: { ...a.o, url: url + page, control: i ? 'Order 34 is missing' : 'Order 12 is missing' },
  })));
  assert.deepEqual(all.map((f) => f.url), pages.map((page) => url + page));
  assert.ok(all[0]!.same && all.every((f) => f.same === all[0]!.same));
});
test('each filter address reaches the engine for its own ignore rules', async () => {
  const m = await thrown('/a');
  const views = ['sort=date&page=2', 'page=2&sort=date', 'page=3&sort=date'];
  const all = found(views.map((query) => ({ ...m, o: { ...m.o, url: m.o.url + '?' + query } })));
  assert.equal(all.length, views.length);
  assert.equal(new Set(all.map((f) => f.same)).size, 1);
});

test('a direct check cannot answer for a shared error during a visit', async () => {
  const { o } = await thrown('/a');
  const all = found([
    { o, origin: check('opening'), screen: 'phone' },
    { o: { ...o, control: 'Order 99 is not there' }, origin: { by: 'user', user: 1, starts: [url], steps: 2 }, screen: 'phone' },
  ]);
  assert.equal(all.length, 1);
  assert.deepEqual(all[0]!.ask?.sights.map((s) => s.from.map((f) => f.by)), [['check'], ['user']]);
});
test('two errors are never the same', { timeout: 120_000 }, async () => {
  for (const [name, one, two] of [
    ['other words from one place', '/words', '/other'], ['another status', '/404', '/500'], ['the same words from another place', '/here', '/there'],
    ['request status in parentheses', '/missing', '/failed'],
    ['two versions of one script', '/old', '/new'],
    ['one helper that two parts call', '/x1', '/x2'], ['a script of each page, whose names differ in a number only', '/p1', '/p2'],
  ] as const) { const [a, b] = await both(one, two); assert.ok(a && b, name); assert.notEqual(a, b, name); }
});
test('an error whose place nobody knows is not said to be the same as any', { timeout: 60_000 }, async () => {
  assert.deepEqual(await both('/bare', '/bare-too'), [undefined, undefined]);
  // Once with a place and once without, on one page.
  const [a, bare] = await Promise.all([thrown('/a'), thrown('/bare')]);
  const once: Met = { o: { ...bare.o, url: a.o.url, control: a.o.control! } };
  const all = found([a, once]); assert.equal(all.length, 1); assert.equal(all[0]!.same, undefined);
});
test('an error while something is made to fail is not the one without that', { timeout: 60_000 }, async () => {
  const [a, b] = await Promise.all([thrown('/a'), thrown('/b')]);
  const [x, y] = found([a, { ...b, condition: 'api_error' }]).map((f) => f.same); assert.ok(x && y); assert.notEqual(x, y);
});
test('one error that names another number each time is one finding on a page, with one question', { timeout: 60_000 }, async () => {
  const again = async (path: string, control: string, more: Partial<Met> = {}): Promise<Met> => { const m = await thrown(path); return { ...m, ...more, o: { ...m.o, url: `${url}/a`, control } }; };
  const met = await Promise.all(['Order 12 is not there', 'Order 7 is not there', 'Order 9 is not there'].map((c, i) => again('/a', c, { screen: 'phone', origin: { by: 'user', user: i, starts: [url], steps: 2 } })));
  const found = (all: readonly Met[]) => merge(all.map((m) => ({ ...m, path: [], users: rate([(m.origin as { user: number }).user], 12) })), { at: `${url}/`, seed: 's' });
  const all = found(met); assert.equal(all.length, 1); assert.equal(all[0]!.ask?.sights.length, 1);
  assert.deepEqual(all[0]!.users, { ...rate([0, 1, 2], 12), first: 0 }, 'three people met it, and not one');
  // The same words from two places are two errors, here as well.
  const there = await again('/there', 'Order 3 is not there', { screen: 'phone', origin: { by: 'user', user: 5, starts: [url], steps: 2 } });
  assert.equal(found([...met, there]).length, 2);
});
