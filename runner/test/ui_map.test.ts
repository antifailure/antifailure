import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { equip, follow } from '../src/ui/control.ts';
import { Watch } from '../src/ui/watch.ts';
import { diffMaps, goTo, mapFlows, mapper, template, type FlowMap } from '../src/ui/map.ts';

// A small shop with every shape a list of pages misses: a dialog, tabs, a
// wizard at one address, records that are one place, and a loop.
const html = (b: string) => `<!doctype html><html lang="en"><body>${b}</body></html>`;
const shop = (o: { invite: boolean }) => (path: string): string | undefined => {
  if (path === '/') return html('<h1>Home</h1><a href="/orders">Orders</a> <a href="/checkout">Checkout</a> <a href="/team">Team</a> <a href="https://example.test/">Partner</a>');
  if (path === '/orders') return html(`<h1>Orders</h1>${[17, 18, 19].map((n) => `<a href="/orders/${n}">Order ${n}</a>`).join(' ')} <a href="/">Home</a>`);
  if (/^\/orders\/\d+$/.test(path)) return html(`<h1>Order</h1><a href="/orders">Back</a><button>Delete order</button>`);
  if (path === '/team') return html(`<h1>Team</h1>${o.invite ? '<button onclick="d.showModal()">Invite</button>' : ''}<dialog id="d"><h2>Invite somebody</h2><button onclick="d.close()">Close</button></dialog>
    <div role="tab" tabindex="0" aria-selected="true" id="t1" onclick="s(1)">People</div><div role="tab" tabindex="0" aria-selected="false" id="t2" onclick="s(2)">Roles</div>
    <script>function s(n){t1.ariaSelected=String(n===1);t2.ariaSelected=String(n===2)}</script>`);
  if (path === '/checkout') return html(`<h1>Checkout</h1><form id="f"><label>Email <input type="email" name="e" required></label><button>Continue</button></form><div id="o"></div>
    <script>f.onsubmit=e=>{e.preventDefault();f.remove();o.innerHTML='<h2>Pay</h2><button onclick="done()">Pay now</button>'};function done(){o.innerHTML='<h2>Thank you</h2><a href="/">Home</a>'}</script>`);
  return undefined;
};
const serve = async (site: (p: string) => string | undefined): Promise<{ url: string; server: Server }> => {
  const server = createServer((q, r) => { const b = site(new URL(q.url!, 'http://x').pathname); r.writeHead(b ? 200 : 404, { 'content-type': 'text/html' }); r.end(b ?? ''); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, server };
};

let browser: Browser; const servers: Server[] = [];
const map = async (site: (p: string) => string | undefined): Promise<FlowMap> => {
  const { url, server } = await serve(site); servers.push(server);
  return mapFlows({
    starts: [`${url}/`], seed: 's', routes: ['/', '/orders', '/orders/[id]', '/checkout', '/team', '/admin/audit'],
    open: async () => { const c = await browser.newContext(); const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; },
  });
};
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser.close(); for (const s of servers) { s.closeAllConnections(); s.close(); } });

test('the map stands in every place, and says which it did not', async () => {
  const [a, again, without] = await Promise.all([map(shop({ invite: true })), map(shop({ invite: true })), map(shop({ invite: false }))]);
  const places = a.states.map((s) => s.place).sort();
  assert.deepEqual([...new Set(places)], ['/', '/checkout', '/orders', '/orders/:id', '/team [Invite somebody + People]', '/team [Invite somebody + Roles]', '/team [People]', '/team [Roles]']);
  assert.equal(places.filter((p) => p === '/checkout').length, 3, 'three steps at one address are three states');
  assert.deepEqual(a.unreached, ['/admin/audit']);
  assert.deepEqual(a.refused, ['"Delete order" on /orders/:id']);
  assert.deepEqual(a.missing, []);
  assert.ok(a.flows.some((f) => f.name === '/ > Checkout > Continue > Pay now > Home'), a.flows.map((f) => f.name).join('\n'));
  assert.ok(a.flows.some((f) => f.name === '/ > Checkout > Continue (left empty)'));
  // Every transition is on some flow.
  for (const t of a.transitions) assert.ok(a.flows.some((f) => f.steps.some((s) => s.name === t.action.name && s.kind === t.action.kind)), t.action.name);
  assert.deepEqual(again.flows.map((f) => f.name), a.flows.map((f) => f.name), 'one application gives one map');
  const d = diffMaps(a, without);
  assert.ok(d.gone.includes('/team [People] > Invite > /team [Invite somebody + People]'), d.gone.join('\n'));
  assert.deepEqual(d.added, []);
  assert.deepEqual(diffMaps(a, again), { gone: [], added: [] });
});

test('which parts of an address name a record', () => {
  for (const [url, want] of [['http://x/orders/17?a=1', '/orders/:id'], ['/u/3f2504e0-4f89-11d3-9a0c-0305e82c3301/edit', '/u/:id/edit'], ['/c/cus_9s6XKzkNRiz8i3', '/c/:id'], ['/blog/what-changed-in-2026', '/blog/what-changed-in-2026'], ['/', '/']] as const) assert.equal(template(url), want);
});

const opener = (viewport = { width: 1280, height: 800 }) => async () => { const c = await browser.newContext({ viewport }); const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };

test('the part that decides follows from the application and the change, and the rest goes on from it', async () => {
  const { url, server } = await serve(shop({ invite: true })); servers.push(server);
  const m = mapper({ starts: [`${url}/`], seed: 's', open: opener() });
  assert.deepEqual(await m.core(['/team'], Date.now() + 100_000), []);
  const at = (x: FlowMap) => { const by = new Map(x.states.map((s) => [s.id, s.place])); return x.transitions.map((t) => `${by.get(t.from)} > ${t.action.name}`); };
  const core = m.map();
  // Every control on the page that changed and on the start, and nothing else:
  // the page was found, so nobody went looking behind the others.
  assert.deepEqual(at(core).filter((w) => /^\/(?:orders|checkout)/.test(w)), []);
  for (const w of ['/ > Orders', '/ > Checkout', '/ > Team', '/team [People] > Invite', '/team [Invite somebody + People] > Close', '/team [Roles] > Invite']) assert.ok(at(core).includes(w), `${w} in ${at(core).join(', ')}`);
  await m.rest(Date.now() + 100_000);
  const whole = await map(shop({ invite: true }));
  assert.deepEqual([...new Set(at(m.map()))].sort(), [...new Set(at(whole))].sort(), 'both parts together are the whole map');
  assert.equal(new Set(at(core).concat(at(m.map()))).size, new Set(at(m.map())).size, 'nothing found in the first part is lost');
});

test('what the first part did not reach is named, and so is how much the rest did not', async () => {
  const { url, server } = await serve(shop({ invite: true })); servers.push(server);
  const m = mapper({ starts: [`${url}/`], seed: 's', open: opener() });
  assert.deepEqual(await m.core([], Date.now() + 100_000), []);
  // The start opens at once. Every page after it takes longer than there is.
  let opened = 0;
  const gone = mapper({ starts: [`${url}/`], seed: 's', open: async () => { if (opened++ > 0) await new Promise((r) => setTimeout(r, 12_000)); return opener()(); } });
  const late = await gone.core([], Date.now() + 10_000);
  assert.ok(late.length > 0 && late.every((l) => / on \/$/.test(l)), late.join());
  assert.equal(late.length, 3, 'all three links');
  await m.rest(Date.now()); assert.ok(m.map().untaken! > 0);
});

test('a menu is followed once, and known on every page it is on', async () => {
  const asked: string[] = []; const menu = '<nav><a href="/a">A</a> <a href="/b">B</a> <a href="/c">C</a></nav>';
  const site = (p: string) => { asked.push(p); return ['/a', '/b', '/c'].includes(p) ? html(`${menu}<h1>${p}</h1>`) : undefined; };
  const { url, server } = await serve(site); servers.push(server);
  const m = await mapFlows({ starts: [`${url}/a`], seed: 's', open: opener() });
  assert.equal(m.transitions.length, 9); assert.ok(m.transitions.every((t) => t.to));
  // The start is read once, and then each of the three links is walked from it.
  assert.equal(asked.filter((p) => p !== '/favicon.ico').length, 7, asked.join());
});

test('a page behind a menu that a phone hides is reached by its address, and one whose address lies is walked to', async () => {
  const menu = '<style>@media (max-width:600px){nav{display:none}}</style><nav><a href="/team">Team</a> <a href="/tab" onclick="event.preventDefault();history.pushState(0,\'\',\'/tab\');document.querySelector(\'h1\').textContent=\'Tab\'">Tab</a></nav>';
  const { url, server } = await serve((p) => (p === '/team' ? html(`${menu}<h1>Team</h1><button onclick="o.innerHTML='<dialog open><h2>Sure</h2><button>Yes</button></dialog>'">Leave</button><div id="o"></div>`) : p === '/' || p === '/tab' ? html(`${menu}<h1>Home</h1>`) : undefined)); servers.push(server);
  const m = await mapFlows({ starts: [`${url}/`], seed: 's', open: opener() });
  const there = async (place: string, phone: boolean) => { const p = await opener(phone ? { width: 390, height: 844 } : undefined)(); try { const ok = await goTo(p.pw, m.states.find((s) => s.place === place)!, 's').catch(() => false); return ok && await p.pw.evaluate(() => document.querySelector('h1')!.textContent); } finally { await p.close(); } };
  assert.equal(await there('/team', true), 'Team');
  assert.equal(await there('/team [Sure]', true), 'Team', 'and what a press opens on it');
  assert.equal(await there('/tab', false), 'Tab', 'the address alone shows Home');
});

test('a control that comes late is waited for', async () => {
  const { url, server } = await serve((p) => (p === '/' ? html('<h1>Home</h1><p id="o"></p><script>if(window.n!==1)setTimeout(()=>{o.innerHTML=\'<a href="/late">Late</a>\'},1500)</script>') : p === '/late' ? html('<h1>Late</h1>') : undefined)); servers.push(server);
  const p = await opener()();
  try { assert.ok(await goTo(p.pw, { start: `${url}/`, place: '/late', path: [{ kind: 'follow', name: 'Late', nth: 0 }] }, 's')); } finally { await p.close(); }
});

// The console's start page offers this once. Whoever takes it is remembered, and
// every later visit finds a page without it.
test('a place behind something offered only once is found again', async () => {
  let skipped = false;
  const { url, server } = await serve((p) => {
    if (p === '/api/skip') { skipped = true; return '{}'; }
    if (p === '/runs') return html('<h1>Runs</h1>');
    if (p === '/' && !skipped) return html(`<h1>Start</h1><button onclick="fetch('/api/skip').then(()=>{location.href='/home'})">Skip for now</button>`);
    return p === '/' || p === '/home' ? html('<h1>Home</h1><a href="/runs">Runs</a>') : undefined;
  }); servers.push(server);
  const m = await mapFlows({ starts: [`${url}/`], seed: 's', open: opener() });
  for (const place of ['/home', '/runs']) {
    const s = m.states.find((x) => x.place === place)!; assert.equal(s.path[0]!.name, 'Skip for now');
    for (let i = 0; i < 2; i++) { const p = await opener()(); try { assert.ok(await goTo(p.pw, s, 's'), `${place}, time ${i + 1}`); } finally { await p.close(); } }
  }
});

// A slow machine shows as an application that is slow in each of these ways. The
// page is linked from the start page, so it is stood on, or it is named.
test('a page linked from the start page is looked at, or named as one nobody saw', { concurrency: true, timeout: 240_000 }, async (t) => {
  type Late = 'the start page answers late' | 'the links come late' | 'one link comes later than the others' | 'the page answers late' | 'the click is handled late' | 'the page never loads' | 'the link does nothing' | 'the link has a long name' | 'the link has no name' | 'the link cannot be seen';
  const of = async (late: Late) => {
    const app = createServer((q, r) => {
      const html = (b: string, ms = 0) => setTimeout(() => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><body>${b}</body></html>`); }, ms);
      if (q.url === '/far') { if (late === 'the page never loads') { q.socket.destroy(); return; } html('<h1>Far</h1><p>Here at last</p>', late === 'the page answers late' ? 5_000 : 0); return; }
      if (q.url === '/near') { html('<h1>Near</h1>'); return; }
      const far = `<a id="far" href="/far"${late === 'the link cannot be seen' ? ' hidden' : ''}>${late === 'the link has a long name' ? 'All about the far away page, with a good many words in the card that leads to it, more than eighty' : late === 'the link has no name' ? '<svg width="30" height="30"></svg>' : 'Far'}</a>`; const near = '<a href="/near">Near</a>';
      const add = (h: string, ms: number) => `<nav></nav><script>setTimeout(() => { document.querySelector('nav').innerHTML = ${JSON.stringify(h).replace(/</g, '\\u003c')} }, ${ms})</script>`;
      html(`<h1>Start</h1>${late === 'the links come late' ? add(`${near} ${far}`, 4_000) : late === 'one link comes later than the others' ? `${near} ${add(far, 2_500)}` : `${near} ${far}`}
        ${late === 'the click is handled late' ? '<script>far.onclick = (e) => { e.preventDefault(); setTimeout(() => { location.href = "/far" }, 2_000) }</script>' : late === 'the link does nothing' ? '<script>far.onclick = (e) => e.preventDefault()</script>' : ''}`, late === 'the start page answers late' ? 6_000 : 0);
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const browser = await chromium.launch(); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
    try {
      const m = mapper({ open: async () => { const c = await browser.newContext(); await equip(c); const pw = await c.newPage(); follow(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; }, starts: [url], seed: 's' });
      const out = await m.core([], Date.now() + 120_000); const map = m.map();
      // Whatever became of it, the three numbers add up and nothing is without a reason.
      const reach = map.reach!; assert.equal(reach.linked, reach.opened + reach.notOpened.reduce((n, x) => n + x.places, 0)); assert.ok(reach.linked >= 2, JSON.stringify(reach)); assert.doesNotMatch(map.missing.join(), /nothing says why/);
      return { seen: map.states.some((s) => s.place === '/far'), lost: map.lost ?? [], said: map.missing, out, not: reach.notOpened };
    } finally { await browser.close(); app.closeAllConnections(); app.close(); }
  };
  for (const late of ['the start page answers late', 'the links come late', 'one link comes later than the others', 'the page answers late', 'the click is handled late', 'the link has a long name', 'the link has no name'] as const) await t.test(late, async () => { const r = await of(late); assert.deepEqual([r.seen, r.lost, r.out], [true, [], []], r.said.join('\n')); });
  await t.test('the page never loads', async () => { const r = await of('the page never loads'); assert.equal(r.seen, false); assert.equal(r.lost.length, 1); assert.match(r.lost[0]!.what, /^\/far, which nobody looked at \("Far" on \/: the page it leads to did not load\)/); });
  await t.test('the link does nothing', async () => { const r = await of('the link does nothing'); assert.equal(r.seen, false); assert.deepEqual(r.lost, []); assert.match(r.said.join('\n'), /Following "Far" on \/ led nowhere, so \/far was not seen/); });
  await t.test('the link cannot be seen', async () => { const r = await of('the link cannot be seen'); assert.equal(r.seen, false); assert.deepEqual(r.lost, []); assert.deepEqual(r.not, [{ why: 'nobody can see their link', places: 1 }]); assert.match(r.said.join('\n'), /^1 linked place was not opened \(nobody can see their link\): \/far from \/\.$/m); });
});

test('every linked place is counted once, as opened or not, with the reason', async () => {
  const app = createServer((q, r) => { r.writeHead(q.url === '/old' ? 302 : 200, { 'content-type': 'text/html', ...(q.url === '/old' ? { location: '/new' } : {}) }); r.end(html(q.url === '/' ? '<a href="/new">New</a> <a href="/old">Old</a> <a href="/delete-account">Delete account</a> <a href="/hidden" hidden>Hidden</a> <a href="/bare" style="display:inline-block;width:30px;height:30px"></a>' : `<h1>${['/new', '/delete-account', '/hidden', '/bare'].find((p) => p === q.url) ?? 'No such page'}</h1>`)); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const own = await mapFlows({ open: async () => { const c = await browser.newContext(); const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; }, starts: [`http://127.0.0.1:${(app.address() as { port: number }).port}/`], seed: 's' });
    for (const m of [await map(shop({ invite: true })), own]) {
      const reach = m.reach!; assert.equal(reach.linked, reach.opened + reach.notOpened.reduce((n, x) => n + x.places, 0));
      assert.ok(!reach.notOpened.some((x) => x.why === 'nothing says why'), m.missing.join('\n')); assert.deepEqual(m.lost, []);
      if (m === own) assert.deepEqual([reach.linked, reach.opened, reach.notOpened.map((x) => `${x.places} ${x.why}`).sort()], [5, 2, ['1 nobody can see their link', '1 their address leads to another place', '1 their control signs out or destroys something']]);
    }
  } finally { app.closeAllConnections(); app.close(); }
});
