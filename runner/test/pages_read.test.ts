// The page reader in a real browser, against a small shop that signs people in.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { randomUUID } from 'node:crypto';
import { readPages, safe, type PagesDoc, type Read } from '../src/pages/read.ts';
import type { Fact } from '../src/pages/facts.ts';
import { setPatience } from '../src/ui/limit.ts';

let server: Server; let base = ''; const asked: string[] = []; let slow = false; let asks = 0; let polite = 0; let made = 0;
const OURS = '3f2a91bc4d5e6f708192a3b4c5d6e7f801234567'; const THEIRS = '77aa01bc4d5e6f708192a3b4c5d6e7f801234567';
const row = (id: number, name: string, total: string) => `<tr><td><a href="/orders/${id}">${name}</a></td><td>${total}</td></tr>`;

before(async () => {
  server = createServer((q, r) => {
    const path = q.url ?? '/'; const user = /who=(\w+)/.exec(q.headers.cookie ?? '')?.[1]; asked.push(`${user ?? '-'} ${q.method} ${path}`);
    const html = (body: string, status = 200) => { r.writeHead(status, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>Shop</title><body>${body}</body>`); };
    if (q.method === 'POST' && path === '/login') {
      let sent = ''; q.on('data', (d) => { sent += String(d); }); q.on('end', () => {
        if (sent.includes('bob')) { html('<h1>Sign in</h1><p>Incorrect password</p>'); return; }
        r.writeHead(303, { location: '/orders', 'set-cookie': 'who=ann; Path=/' }); r.end();
      }); return;
    }
    if (path === '/login') { html('<h1>Sign in</h1><form method="post" action="/login"><label>Email <input type="email" name="e"></label><label>Password <input type="password" name="p"></label><button>Sign in</button></form>'); return; }
    if (path === '/frozen') { html('<h1>Frozen</h1><script>addEventListener("load", () => setTimeout(() => { for (;;); }, 50));</script>'); return; }
    if (path.startsWith('/limited/') && user === undefined) { if (++polite > 2) { r.writeHead(429); r.end(); return; } html('<h1>Fine</h1>'); return; }
    if (path === '/made') { made++; const id = made % 2 ? OURS : THEIRS; html(`<h1>About</h1><dl><dt>Commit</dt><dd>${id.slice(0, 8)}</dd><dt>All</dt><dd>${id}</dd><dt>Described</dt><dd>v2.1-1${made}-g${id.slice(0, 7)}</dd><dt>Started</dt><dd>${new Date(Date.now() - made * 60_000).toISOString()}</dd><dt>Another</dt><dd>9e8d7c6${made}</dd><dt>Short</dt><dd>${id.slice(0, 6)}</dd><dt>Released</dt><dd>${made % 2 ? '2019-04-01' : '2019-04-02'}</dd></dl>`); return; }
    if (path === '/busy') { r.writeHead(429); r.end(); return; }
    if (path === '/gone') { q.socket.destroy(); return; }
    if (path === '/told') { html('<h1>Orders</h1><p>We couldn&rsquo;t find any orders</p><p>You can&rsquo;t see invoices</p><p>Could not load the shops</p>'); return; }
    if (path === '/about') { asks++; html(`<h1>About</h1><ul><li><strong>Version:</strong> dev</li><li><strong>Commit:</strong> ${asks % 2 ? '3f2a91bc' : 'Unknown (no history)'}</li><li>Shop: Harbour</li><li>Shop: Station</li></ul>`); return; }
    if (path === '/net') { html(['172.18.0.1', '10.0.3.7:41230', '192.168.65.1', '::ffff:172.31.0.9', '127.0.0.1:8080', '172.32.0.1', '8.8.4.4', '10.0.3', '1.10.0.3.7'].map((a, i) => `<p>${'abcdefghi'[i]} is ${a}</p>`).join('') + '<table><thead><tr><th>IP Address</th></tr></thead><tbody><tr><td>172.19.0.1</td></tr></tbody></table>'); return; }
    if (path === '/late') { html(`<style>main{display:none}</style><main>${'Sign in to go on. '.repeat(20)}</main><script>setTimeout(() => document.querySelector('style').remove(), 1500)</script>`); return; }
    if (path === '/none') { html('<h1>Orders</h1><table><thead><tr><th>Customer</th><th>Total</th></tr></thead><tbody></tbody></table><p>No orders yet</p><h2>Notes</h2><ul></ul>'); return; }
    if (path === '/orders') {
      if (!user) { html('<h1>Orders</h1><p>Sign in first</p><a href="/login">Sign in</a>'); return; }
      html(`<h1>Orders</h1><p>Hello ${user}</p><dl><dt>Revenue</dt><dd>$1,250.00</dd></dl>
        <table><thead><tr><th>Customer</th><th>Total</th></tr></thead><tbody>${row(1, 'Harbour', '10.00')}${row(2, 'Station', '20.00')}${row(3, 'Orchard', '30.00')}${row(4, 'Meadow', '40.00')}${row(5, 'Quarry', '50.00')}</tbody></table>
        <h2>Points</h2><table><tr><th>Anna Smith</th><td>7</td></tr></table>
        <p>Updated 3 minutes ago at ${new Date().toISOString()}</p><p>Founded 2019-04-01</p><p>Trial: 14 days left</p><p>Quota 9 hours remaining</p><p>Trace ${randomUUID()}</p><p>Seen ${asked.length} times</p><p>Here is ${base}/orders</p>
        <a href="/logout">Sign out</a><a href="/orders/1/delete">Remove it</a><a href="https://elsewhere.test/x">Partner</a><button onclick="fetch('/pressed')">Press</button>`); return;
    }
    if (/^\/orders\/\d$/.test(path)) { html(`<h1>Order ${path.slice(8)}</h1><p>Paid by card</p>`); return; }
    if (path === '/slow' && slow) { setTimeout(() => { html('<h1>Slow</h1>'); }, 1_500); return; }
    html('<h1>Home</h1><a href="/orders">Orders</a>');
  });
  await new Promise<void>((done) => { server.listen(0, '127.0.0.1', done); });
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
});
after(() => { server.closeAllConnections(); server.close(); });

const ann = { name: 'ann', login: 'password', email: 'ann@example.test', password: 'pw-ann-1', signInPath: '/login' } as never;
const read = (doc: Partial<PagesDoc>, personas: readonly never[] = []) => readPages({ baseURL: base, artifacts: mkdtempSync(join(tmpdir(), 'pages-')), personas, doc: { most: 20, max_ms: 40_000, ...doc } });
const only = async (address: string, person = ''): Promise<readonly Read[]> => (await read({ visits: [{ person, address }] }, person ? [ann] : [])).visits[0]!.reads;
const value = (r: Read, label: string) => r.facts.filter((f: Fact) => f.label === label).map((f) => f.value);

test('a page that freezes after it opened ends as one that gave no answer', { timeout: 60_000 }, async () => {
  setPatience(700);
  try { assert.deepEqual((await only('/frozen')).map((r) => r.answer), ['none', 'none']); } finally { setPatience(); }
});

test('it signs in, opens each page twice, and follows links as that person', async () => {
  asked.length = 0;
  const got = await read({ starts: ['/'] }, [ann]);
  assert.deepEqual(got.absent, {});
  const seen = got.visits.map((v) => `${v.person} ${v.address}`).sort();
  assert.ok(seen.includes(' /orders') && seen.includes('ann /orders') && seen.includes('ann /orders/1'), seen.join());
  assert.ok(!seen.includes(' /orders/1'), 'a visitor was given the pages of a person');
  assert.equal(seen.filter((s) => /^ann \/orders\/\d$/.test(s)).length, 5);
  for (const v of got.visits) assert.equal(v.reads.length, 2, v.address);
  const orders = got.visits.find((v) => v.person === 'ann' && v.address === '/orders')!;
  assert.match(orders.reads[0]!.text, /Hello ann/);
  assert.deepEqual([orders.route, got.visits.find((v) => v.address === '/orders/1')!.route], ['/orders', '/orders/:id']);
  assert.match(got.visits.find((v) => v.person === '' && v.address === '/orders')!.reads[0]!.text, /Sign in first/);
});

test('it never signs out, deletes, presses or sends anything', () => {
  assert.deepEqual(asked.filter((a) => /logout|delete|pressed/.test(a)), []);
  assert.deepEqual(asked.filter((a) => a.includes('POST')), ['- POST /login']);
  assert.equal(safe('Orders', '/orders'), true);
  assert.equal(safe('Leave', '/log-out'), false);
  assert.equal(safe('Delete order', '/orders/1'), false);
});

test('with a list it opens that list and nothing else', async () => {
  const got = await read({ visits: [{ person: 'ann', address: '/orders' }, { person: '', address: '/' }] }, [ann]);
  assert.deepEqual(got.visits.map((v) => `${v.person} ${v.address}`).sort(), [' /', 'ann /orders']);
});

test('it reads tables and labels, and leaves out what no two copies share', async () => {
  const [a, b] = await only('/orders', 'ann') as [Read, Read];
  assert.deepEqual(value(a, 'Revenue'), ['$1,250.00']);
  const named = (l: string) => a.facts.find((f) => f.label === l)?.named;
  assert.deepEqual([named('Total'), named('Revenue'), named('Anna Smith')], [true, undefined, undefined], 'only the head of a column is no person');
  assert.deepEqual(value(a, 'Anna Smith'), ['7']);
  assert.deepEqual(value(a, 'Total').slice(0, 2), ['10.00', '20.00']);
  const lines = a.facts.filter((f) => f.kind === 'line').map((f) => `${f.label} | ${f.value}`);
  assert.ok(lines.includes('Updated (time) at (time) | -'), lines.join('\n'));
  assert.ok(lines.includes('Trace (key) | -'), lines.join('\n'));
  assert.ok(lines.includes('Here is /orders | -'), lines.join('\n'));
  assert.ok(lines.some((l) => l.startsWith('Founded') && l.includes('2019')), 'a date that is long ago is a fact');
  // What is left of something is counted by the application, and a change can break it.
  assert.deepEqual(value(a, 'Trial'), ['14 days left']);
  assert.ok(lines.includes('Quota # hours remaining | 9'), lines.join('\n'));
  // What the page counts by itself differs between the two, and only that.
  const say = (r: Read) => r.facts.map((f) => JSON.stringify(f));
  assert.deepEqual(say(a).filter((f) => !say(b).includes(f)).map((f) => (JSON.parse(f) as Fact).label), ['Seen # times']);
});

test('an address in the network of a copy is no fact, and any other is', async () => {
  const [a] = await only('/net') as [Read, Read];
  assert.deepEqual(value(a, 'IP Address'), ['(address)']);
  const lines = a.facts.filter((f) => f.kind === 'line').map((f) => `${f.label} | ${f.value}`);
  for (const l of ['a', 'b', 'c', 'd', 'e']) assert.ok(lines.includes(`${l} is (address) | -`), `${l}: ${lines.join('\n')}`);
  for (const v of ['172.32.0.1', '8.8.4.4', '10.0.3', '1.10.0.3.7']) assert.ok(lines.some((l) => l.endsWith(`| ${v}`)), `${v}: ${lines.join('\n')}`);
});

test('each kind of page is opened once before a second one of any', async () => {
  const kinds = await read({ starts: ['/orders/1', '/orders/2', '/orders/3', '/orders/4', '/none', '/told'], most: 3 });
  assert.deepEqual(kinds.visits.map((v) => v.address).sort(), ['/none', '/orders/1', '/told']);
});

test('a row with a label of its own stays that row when its value is another', async () => {
  const [a, b] = await only('/about') as [Read, Read];
  const rows = (r: Read) => [...new Set(r.facts.flatMap((f) => f.row ?? []))];
  assert.deepEqual(rows(a), ['Version', 'Commit', 'Shop: Harbour', 'Shop: Station'], 'a label that is there twice names nothing');
  assert.deepEqual(rows(b), rows(a)); assert.notDeepEqual(a.facts, b.facts);
});

test('the commit of a copy and the moment it began are no facts, and another date is', async () => {
  // One opening is of our copy and the other of theirs, so each is told its own commit.
  const read1 = async (commit: string, which: number) => (await read({ visits: [{ person: '', address: '/made' }], commit })).visits[0]!.reads[which]!;
  const ours = await read1(OURS, 0); const theirs = await read1(THEIRS, 1);
  const labels = ['Commit', 'All', 'Described', 'Started', 'Another', 'Short', 'Released'];
  assert.deepEqual(labels.filter((l) => value(ours, l).join() !== value(theirs, l).join()), ['Another', 'Short', 'Released']);
  assert.deepEqual([value(ours, 'Commit'), value(ours, 'Described'), value(theirs, 'Commit')], [['(key)'], ['v2.1(key)'], ['(key)']]);
});

test('a page that is not drawn yet stands still, so one seen without its text is waited for', async () => {
  const late = async (how: object) => (await read({ visits: [{ person: '', address: '/late', ...how }] })).visits[0]!.reads;
  for (const r of await late({})) { assert.equal(r.text, ''); assert.ok(r.ms > 0 && r.ms < 1_500, String(r.ms)); }
  for (const r of await late({ enough: 41, wait_ms: 6_000 })) { assert.match(r.text, /Sign in to go on/); assert.ok(r.ms >= 1_500, String(r.ms)); }
  const began = Date.now(); for (const r of await late({ enough: 9_999, wait_ms: 3_000 })) assert.match(r.text, /Sign in/);
  assert.ok(Date.now() - began < 15_000, 'and no longer than it is told');
});

test('it says that there is nothing, or that something broke', async () => {
  const [none] = await only('/none') as [Read, Read];
  assert.deepEqual(none.empty, ['No orders yet']);
  const [home] = await only('/') as [Read, Read];
  assert.deepEqual([home.empty, home.failure], [[], []]);
  // Only words about loading and errors say that it broke. The others can be meant.
  const [told] = await only('/told') as [Read, Read];
  assert.deepEqual([told.empty, told.failure], [['We couldn\u2019t find any orders', 'You can\u2019t see invoices'], ['Could not load the shops']]);
});

test('a server that hangs up is told apart from one that nobody reached', async () => {
  assert.equal((await only('/gone'))[0]!.answer, 'not_met');
  const dead = await readPages({ baseURL: 'http://127.0.0.1:9', artifacts: mkdtempSync(join(tmpdir(), 'pages-')), personas: [], doc: { visits: [{ person: '', address: '/' }], most: 1, max_ms: 9_000 } });
  assert.equal(dead.visits[0]!.reads[0]!.answer, 'none');
});

test('it stops when the application asks for fewer requests, and when the time is over', async () => {
  const got = await read({ starts: ['/orders/1', '/limited/1', '/limited/2', '/limited/3', '/limited/4'], most: 60 }, [ann]);
  // Nobody is refused twice, a refused page is not one that was opened, and ann goes on.
  assert.ok(polite <= 6, `${polite - 2} requests were refused, and four at once is the most`);
  assert.deepEqual(Object.keys(got.too_fast), ['']); const { page, left, more } = got.too_fast['']!;
  assert.deepEqual([page, left, more >= 1], ['/limited/:id', [], true]);
  assert.ok(got.visits.every((v) => v.reads.length === 2 && v.reads.every((r) => r.status === 200)), 'a refusal was read as a page');
  assert.equal(got.visits.filter((v) => v.person === '').length + more, 5); assert.deepEqual([got.left, got.alike], [[], 0]);
  assert.ok(got.visits.some((v) => v.person === 'ann'));
  assert.deepEqual((await read({ starts: ['/busy'] })).too_fast, { '': { page: '/busy', left: ['/busy'], more: 0 } });
  slow = true;
  const late = await read({ visits: [...Array(12).keys()].map((n) => ({ person: '', address: `/slow` + (n ? `?n=${n}` : '') })), most: 12, max_ms: 1 });
  assert.ok(late.visits.length < 12);
});

test('somebody who cannot sign in is named, and the others are still read', async () => {
  const bob = { name: 'bob', login: 'password', email: 'bob@example.test', password: 'pw-bob-1', signInPath: '/login' } as never;
  const got = await read({ visits: [{ person: 'bob', address: '/' }, { person: 'ann', address: '/orders' }] }, [bob, ann]);
  assert.ok(got.absent['bob']); assert.ok(!JSON.stringify(got).includes('pw-bob-1'));
  assert.deepEqual(got.visits.map((v) => v.person), ['ann']);
});

test('it says which pages and people were left out', async () => {
  const some = await read({ starts: ['/none', '/orders'], most: 1 }, [ann]);
  assert.deepEqual([some.left, some.alike], [['/none', '/orders', '/orders/:id'], 0]);
  const one = await read({ starts: ['/orders/1', '/orders/2', '/orders/3'], most: 1 });
  assert.deepEqual([one.left, one.alike], [[], 2], 'two more of a kind that was opened');
  const all = await read({ starts: ['/orders'] }, [ann]);
  assert.deepEqual([all.left, all.alike, all.left_people], [[], 0, []], 'with time left every page is opened');
  assert.equal(all.visits.filter((v) => v.route === '/orders/:id').length, 5);
  const five = ['b', 'c', 'd', 'e'].map((name) => ({ ...(ann as object), name }) as never);
  assert.deepEqual((await read({ visits: [{ person: '', address: '/' }] }, [ann, ...five])).left_people, ['e']);
});
