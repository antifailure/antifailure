import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium } from 'playwright';
import { question, type Ask, type Met, type Origin } from '../src/ui/asked.ts';
import { standing } from '../src/ui/inspect.ts';
import { Watch } from '../src/ui/watch.ts';
import type { FlowState } from '../src/ui/map.ts';
import { answers, ask, between, blocking, inspect, met, name, o, only, state } from './ui_asked_app.ts';
import { windowOf } from './fixtures/window.ts';

const OLD = ['double_submit Star it', 'false_empty', 'low_contrast Words that are hard to read', 'server_error GET /api/totals', 'uncaught_error the old one broke'];
test('what the target branch has as well was there before', { timeout: 400_000 }, async () => {
  const found = await blocking({}); assert.deepEqual(found.map(name).sort(), OLD);
  assert.deepEqual(await ask({}, {}, found), Object.fromEntries(found.map((f) => [name(f), 'seen'])));
});
test('other rows in the same faint list are the same defect', { timeout: 400_000 }, async () => {
  const listed = { rows: ['Apples', 'Pears', 'Plums', 'Grapes', 'Lemons'] };
  const found = (await blocking(listed)).filter((f) => f.kind === 'low_contrast'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({ rows: ['Carrots', 'Onions', 'Beans', 'Peas'] }, listed, found)), ['seen']);
  assert.deepEqual(Object.values(await ask({}, listed, found)), ['not seen'], 'a list that was not there is new');
});
test('a page that was never sized for phones is not new because one sentence changed', { timeout: 200_000 }, async () => {
  const words = ['<p>Customers and invoices.</p>', '<p>All your customers and invoices in one place.</p>'] as const;
  const said = await between(...words, ['not_sized_for_phones'], 90_000, false, false);
  assert.deepEqual(only(said), { 'not_sized_for_phones body': 'seen' });
});
test('a page that scrolled sideways is not new because the rows of its wide table changed places', { timeout: 300_000 }, async () => {
  const table = (names: readonly string[], width = 1900) => `<table style="width:${width}px">${names.map((n) => `<tr><td>${n}</td><td>open</td></tr>`).join('')}</table>`;
  const asked = async (now: string) => Object.values(only(await between(table(['Northwind order', 'Acme order', 'Globex order']), now, ['page_overflow'])));
  assert.deepEqual(await asked(table(['Globex order', 'Northwind order', 'Acme order'])), ['seen']);
  assert.deepEqual(await asked(table(['Globex order', 'Northwind order', 'Acme order'], 3600)), ['not seen'], 'much wider than before is worse');
});
test('a button on the way that the target branch does not have is an answer, and a server that is down is none', { timeout: 120_000 }, async () => {
  const browser = await chromium.launch(); let body = ''; let status = 200;
  const server = createServer((_, r) => { r.writeHead(status, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>Board</title><link rel="icon" href="data:,"><h1>Board</h1><button>Help</button>${body}`); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  const url = `http://127.0.0.1:${(server.address() as { port: number }).port}/`;
  const open = async () => { const { c, pw } = await windowOf(browser); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
  const state: FlowState = { id: 'x', place: 'behind the button', url, title: 'Board', start: url, path: [{ kind: 'press', name: 'More', nth: 0 }] };
  try {
    assert.equal(await standing(open, state, 's'), 'absent');
    // A computer that is slow draws the button late, and the page behind it later still.
    body = `<script>setTimeout(() => { const b = document.createElement('button'); b.textContent = 'More'; b.onclick = () => setTimeout(() => { const d = document.createElement('dialog'); d.innerHTML = '<h2>Choose</h2>'; document.body.append(d); d.showModal(); }, 7000); document.body.append(b); }, 5000)</script>`;
    assert.equal(await standing(open, { ...state, place: '/ [Choose]' }, 's'), 'there', 'late is not absent');
    body = '<button>More</button>'; assert.equal(await standing(open, state, 's'), 'unknown', 'it is there and leads elsewhere');
    status = 503; assert.equal(await standing(open, state, 's'), 'unknown');
  } finally { await browser.close(); server.closeAllConnections(); server.close(); }
});
test('an old defect is still old on a slow computer, and a new one new', { timeout: 400_000 }, async () => {
  const found = (await blocking({})).filter((f) => name(f) === 'double_submit Star it'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({ slow: true }, {}, found)), ['seen']);
  assert.deepEqual(Object.values(await ask({ clean: true, button: true }, { slow: true }, found)), ['not seen']);
});
test('a person who could not press something did not go the same way', { timeout: 200_000 }, async () => {
  const [f] = (await blocking({})).filter((f) => f.kind === 'low_contrast'); assert.ok(f?.ask);
  const again = createServer((q, r) => { let body = ''; q.on('data', (d) => { body += d; }).on('end', () => {
    const { asks } = JSON.parse(body) as { asks: { ask: Ask }[] };
    r.end(JSON.stringify(asks.map(({ ask }) => { const all = [...ask.sights[0]!.parts, '']; return { looks: [all, all], names: {} }; })));
  }); });
  let over = ''; const target = createServer((_, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>Board</title><link rel="icon" href="data:,"><h1>Board</h1><button>Help</button>${over}`); });
  for (const s of [again, target]) await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
  const at = (s: Server) => `http://127.0.0.1:${(s.address() as { port: number }).port}`;
  const went: Ask = { ...f.ask, sights: [{ ...f.ask.sights[0]!, from: [{ by: 'user', user: 0, starts: [`${new URL(f.ask.at).origin}/board`], steps: 4 }] }] };
  const answer = async () => (await inspect(at(target), { asks: [{ key: 'k', ask: went }], again: { url: at(again), token: 't' }, maxMs: 90_000 })).answers?.[0]?.answer;
  try {
    assert.equal(await answer(), 'not seen', 'the control: nothing was in the way');
    over = '<div style="position:fixed;inset:0"></div>'; assert.equal(await answer(), 'no answer');
  } finally { for (const s of [again, target]) { s.closeAllConnections(); s.close(); } }
});
// Without its database an application answers 404 or 500 for what it has. That called old
// defects new, because the target branch seemed not to have the page.
test('nothing asked after a database that did not come back is an answer', { timeout: 200_000 }, async () => {
  for (const back of [true, false]) {
    let stopped = false;
    const target = createServer((q, r) => {
      if (q.url === '/break') { stopped = true; r.end(); return; }
      if (q.url === '/mend') { r.writeHead(back ? 200 : 500).end(back ? '' : 'it did not start'); return; }
      r.writeHead(stopped ? 404 : 200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>Board</title><link rel="icon" href="data:,"><h1>${stopped ? 'Not found' : 'Board'}</h1><p>Words that are here in any case</p>`);
    });
    await new Promise<void>((ok) => target.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(target.address() as { port: number }).port}`;
    const board = { ...state, url: `${url}/board`, start: `${url}/board` };
    const q = (origin: Origin, condition?: string): Ask => question([met(o('dead_control', 'Save', 'It did nothing.', { url: `${url}/board` }), { origin, ...(condition ? { condition: condition as Met['condition'] & string } : {}) })], url, 'ui')!;
    try {
      const got = await inspect(url, { asks: [{ key: 'outage', ask: q({ by: 'outage', states: [board] }, 'database_down') }, { key: 'exit', ask: q({ by: 'exit', state: board, name: 'Sign out' }) }], outage: { url, token: 't' }, maxMs: 90_000 });
      const said = got.answers?.map((a) => a.answer);
      if (back) assert.ok(said?.includes('not seen'), `the control: the page is gone from the target branch: ${JSON.stringify(got.answers)}`); else assert.deepEqual(said, ['no answer', 'no answer'], JSON.stringify(got.answers));
    } finally { target.closeAllConnections(); target.close(); }
  }
});
