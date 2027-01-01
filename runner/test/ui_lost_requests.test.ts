// A request that this machine lost, because its own network changed, says nothing about the
// application: not that a link leads to another site, and not that a page does not come back
// after its database stopped. What the application does wrong is still found beside it.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type RequestListener } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { hear, mapFlows, type FlowMap } from '../src/ui/map.ts';
import { duringOutage, outageOver } from '../src/ui/outage.ts';
import { inBatches } from '../src/ui/sweep.ts';
import { watchedWindow } from './fixtures/window.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

const WHY = 'the network of the machine that ran this check changed meanwhile, which says nothing about the application';
const serve = async <T>(answer: RequestListener, act: (url: string) => Promise<T>): Promise<T> => {
  const app = createServer(answer); await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try { return await act(`http://127.0.0.1:${(app.address() as AddressInfo).port}`); } finally { app.closeAllConnections(); app.close(); }
};
const page = (body: string) => `<!doctype html><html lang="en"><head><title>Shop</title><link rel="icon" href="data:,"></head><body>${body}</body></html>`;
/** losing opens windows in which this machine drops what `drops` picks. */
const losing = (drops: (path: string, method: string) => boolean) => async () => {
  const p = await watchedWindow(browser);
  await p.pw.route('**/*', (r) => { const { pathname, search } = new URL(r.request().url()); return drops(pathname + search, r.request().method()) ? r.abort('internetdisconnected') : r.continue(); });
  return p;
};

const SHOP: Record<string, string> = { '/': '<h1>Home</h1><a href="/menu">Menu</a>', '/menu': '<h1>Our menu</h1><a href="/dishes">Dishes</a>', '/dishes': '<h1>Dishes</h1>' };
const shop = (pages = SHOP, cut = ''): RequestListener => (q, r) => {
  if (q.url === cut) { q.socket.destroy(); return; }
  const body = pages[new URL(q.url!, 'http://x').pathname]; r.writeHead(body ? 200 : 404, { 'content-type': 'text/html' }).end(page(body ?? 'Not found'));
};
const mapped = async (lost: string, times: number, app = shop()): Promise<{ m: FlowMap; tries: number; places: string[] }> => {
  let tries = 0;
  const m = await serve(app, (url) => mapFlows({ open: losing((path) => path === lost && tries++ < times), starts: [`${url}/`], seed: 's', atOnce: 2 }));
  return { m, tries, places: m.states.map((s) => s.place).sort() };
};
const ALL = ['/', '/dishes', '/menu'];

test('a page this machine lost behind a link is opened once more, and then named', { timeout: 240_000 }, async () => {
  const [well, once, never] = await Promise.all([mapped('/menu', 0), mapped('/menu', 1), mapped('/menu', Infinity)]);
  for (const r of [well, once]) { assert.deepEqual(r.places, ALL); assert.deepEqual(r.m.missing, []); }
  assert.deepEqual(never.places, ['/']); assert.equal(never.tries, 2, 'one more try and no third');
  assert.deepEqual(never.m.missing, [`Did not finish opening /menu, where "Menu" on / leads: ${WHY}.`]);
  assert.deepEqual(never.m.transitions.map((t) => t.result), ['failed'], 'it is no other site');
});

test('a page another way led to was looked at, and only the lost way is named', { timeout: 120_000 }, async () => {
  const { m, places } = await mapped('/menu?from=foot', Infinity, shop({ ...SHOP, '/': '<h1>Home</h1><a href="/menu">Menu</a> <a href="/menu?from=foot">All dishes</a>' }));
  assert.deepEqual(places, ALL); assert.deepEqual(m.missing, [`Could not take "All dishes" on /: ${WHY}.`]);
});

test('a page the application itself cuts off is no other site, and is not put down to this machine', { timeout: 120_000 }, async () => {
  const { m } = await mapped('', 0, shop(SHOP, '/menu'));
  assert.deepEqual(m.missing, ['Could not take "Menu" on /: /menu did not open (net::ERR_EMPTY_RESPONSE)']);
  assert.deepEqual(m.transitions.map((t) => t.result), ['failed']);
});

test('a page that opened after all, once the browser asked again, was not lost', { timeout: 120_000 }, async () => {
  let tries = 0;
  const open = losing((path) => path === '/menu' && tries++ % 2 === 0);
  const m = await serve(shop(), (url) => mapFlows({ starts: [`${url}/`], seed: 's', atOnce: 1, open: async () => {
    const p = await open(); p.pw.on('requestfailed', (r) => { setTimeout(() => void p.pw.goto(r.url()).catch(() => undefined), 50); }); return p;
  } }));
  assert.ok(tries >= 2, 'the control: it was lost first'); assert.deepEqual(m.states.map((s) => s.place).sort(), ALL); assert.deepEqual(m.missing, []);
});

test('a first page that this machine lost is opened once more, and then named', { timeout: 120_000 }, async () => {
  const [once, never] = await Promise.all([mapped('/', 1), mapped('/', Infinity)]);
  assert.deepEqual(once.places, ALL); assert.deepEqual(once.m.missing, []);
  assert.deepEqual(never.places, []); assert.equal(never.tries, 2); assert.deepEqual(never.m.missing, [`Did not finish opening /: ${WHY}.`]);
});

// A page of another site that does not open is that other site, and no gap. Our own rule stops
// what is sent away from the application, and this machine can lose such a page as well. The
// map leaves a plain link to another site alone, so there it is a button.
for (const [name, body, why, kind] of [
  ['a form that sends to another site, which we stop', '<form method="post" action="http://pay.test/pay"><button>Pay</button></form>', 'blockedbyclient', 'submit'],
  ['a button that goes to another site, which this machine lost', `<button onclick="location.href='http://pay.test/pay'">Pay</button>`, 'internetdisconnected', 'press'],
  ['a page of its own that leads on to another site, which does not open', '<a href="/checkout">Pay</a>', undefined, 'follow'],
] as const) test(`${name}, leads to that site and is no gap`, { timeout: 120_000 }, async () => {
  // Nothing listens there any more. A rule for requests is not asked about a redirect, so the browser really goes there.
  const closed = await serve(shop(), async (url) => url); const to = why ? 'http://pay.test' : closed;
  const open = async () => { const p = await watchedWindow(browser); await p.pw.route('http://pay.test/**', (r) => r.abort(why)); return p; };
  const site: RequestListener = (q, r) => { if (q.url === '/checkout') r.writeHead(302, { location: `${closed}/pay` }).end(); else shop({ '/': `<h1>Cart</h1>${body}` })(q, r); };
  await serve(site, async (url) => {
    const m = await mapFlows({ open, starts: [`${url}/`], seed: 's', atOnce: 1 }); const paid = m.transitions.filter((t) => t.action.kind === kind);
    const again = await hear(open, m.states[0]!, paid[0]!.action, 's');
    assert.deepEqual({ map: m.missing, went: paid.map((t) => [t.result, t.detail]), again: again.missing }, { map: [], went: [['left', to]], again: [] });
  });
});

test('a step that is taken again to listen says when this machine lost its page', { timeout: 120_000 }, async () => {
  await serve(shop(), async (url) => {
    const state = { id: 'a', place: '/', url: `${url}/`, title: 'Home', path: [], start: `${url}/` }; const step = { kind: 'follow' as const, name: 'Menu', role: 'link' as const, nth: 0 };
    assert.deepEqual((await hear(losing(() => false), state, step, 's')).missing, []);
    assert.deepEqual((await hear(losing((p) => p === '/menu'), state, step, 's')).missing, [`Did not finish opening /menu: ${WHY}.`]);
  });
});

type When = 'before' | 'during' | 'after';
interface Shape { /** bad is what the page does when its request fails. */ readonly bad?: 'blank' | 'dead'; readonly cut?: boolean; readonly form?: 'honest' | 'lies'; /** waits is a button that is off until the name is another one, or for good. */ readonly waits?: 'change' | 'never'; /** asks makes the text above the form come from the database. */ readonly asks?: boolean; /** late is a page that asks once more after its first request failed. */ readonly late?: boolean; readonly loses?: readonly [When, string, number] }
const outage = async (s: Shape) => {
  let now: When = 'before'; let tries = 0; let began = 0; let lasted = 0;
  const app: RequestListener = (q, r) => {
    if (q.url === '/break' || q.url === '/mend') { if (q.url === '/break') { now = 'during'; began = Date.now(); } else { now = 'after'; lasted = Date.now() - began; } r.end('ok'); return; }
    const failing = now === 'during' || (now === 'after' && s.bad === 'dead');
    if (q.url === '/api/news') { r.end('{}'); return; }
    if (q.url?.startsWith('/api/')) { q.resume(); if (failing && s.cut) q.socket.destroy(); else r.writeHead(failing ? 500 : 200).end('{}'); return; }
    if (q.url === '/app.js') {
      r.writeHead(200, { 'content-type': 'text/javascript' });
      r.end(`const wrong='Something went wrong on our side. Try again in a minute.';fetch('/api/news').catch(()=>{});
        const no=()=>{o.innerHTML=${s.bad === 'blank' ? "''" : "'<h1>Orders</h1><p>'+wrong+'</p>'"}};
        ${s.form ? '' : `fetch('/api/me').then((a)=>{if(a.ok)o.innerHTML='<h1>Orders</h1><p>You have 3 orders on the way to you this week, and 2 that arrived.</p><p>The last one was sent on Monday, from the shop in the high street.</p>';else ${s.late ? "{o.textContent='Loading';setTimeout(()=>fetch('/api/late').then(no,()=>{o.innerHTML=''}),5000)}" : 'no()'}}).catch(no);`}
        ${s.asks ? "fetch('/api/me').then((a)=>{if(!a.ok)no()}).catch(no);" : ''}
        const f=document.getElementById('f');${s.waits === 'change' ? "if(f)f.oninput=()=>{f.querySelector('button').disabled=f.n.value==='Ada'};" : ''}if(f)f.onsubmit=async(e)=>{e.preventDefault();const a=await fetch('/api/save',{method:'POST'}).catch(()=>({ok:false}));said.textContent=a.ok||${s.form === 'lies'}?'Saved':wrong}`); return;
    }
    r.writeHead(200, { 'content-type': 'text/html' }).end(page(`<main id="o">${s.form ? '<h1>Your name</h1><p>It stands on every order that you send to somebody else.</p>' : ''}</main>${s.form ? `<form id="f"><label>Full name <input name="n"${s.waits ? ' value="Ada"' : ''}></label><button${s.waits ? ' disabled' : ''}>Save name</button></form><p id="said"></p>` : ''}<script src="/app.js"></script>`));
  };
  return serve(app, async (url) => {
    const [when, what, times] = s.loses ?? ['before', '', 0];
    const r = await duringOutage({
      outage: outageOver({ url, token: 't' }), states: [{ id: 'a', place: '/', url: `${url}/`, title: '', path: [], start: `${url}/` }], seed: 's', waitMs: 3_000, recoverMs: 4_000,
      open: losing((path) => now === when && path === what && tries++ < times),
    });
    assert.equal(r.unjudged, undefined, 'the rest of the inspection is not stopped by it');
    return { kinds: [...new Set(r.observations.map((o) => o.kind))].sort(), missing: r.missing.map((m) => m.replaceAll(url, '')), tries, lasted };
  });
};
const told = async (cases: readonly (readonly [string, Shape, readonly string[], readonly string[]])[]) => {
  // They mostly wait, each for a site of its own, so three go at once.
  await inBatches([...cases], 3, async ([name, shape, kinds, missing]) => {
    const r = await outage(shape); assert.deepEqual([r.kinds, r.missing], [kinds, missing], name);
    if (shape.loses) assert.ok(r.tries > 0, `${name}: the control, something was lost`);
  });
};
const DURING = [`Did not finish watching / during the outage: ${WHY}`]; const AFTER = [`Did not finish watching / after the database came back: ${WHY}`];

test('a request lost while the database is stopped is asked again, and never the fault of the page', { timeout: 600_000 }, () => told([
  ['the control', {}, [], []],
  ['its data, once', { loses: ['during', '/api/me', 1] }, [], []],
  ['its data, always', { loses: ['during', '/api/me', Infinity] }, [], DURING],
  ['its script, once', { loses: ['during', '/app.js', 1] }, [], []],
  ['its script, always', { loses: ['during', '/app.js', Infinity] }, [], DURING],
  ['a later request, once', { late: true, loses: ['during', '/api/late', 1] }, [], []],
  ['the page itself, once', { loses: ['during', '/', 1] }, [], []],
  ['the page itself, always', { loses: ['during', '/', Infinity] }, [], DURING],
]));
test('a page that stays blank is found, also with another request lost beside it', { timeout: 600_000 }, () => told([
  ['the control', { bad: 'blank' }, ['blank_page'], []],
  ['the connection cut by the outage', { bad: 'blank', cut: true }, ['blank_page'], []],
  ['another request lost', { bad: 'blank', loses: ['during', '/api/news', 1] }, ['blank_page'], []],
  ['another request lost each time', { bad: 'blank', loses: ['during', '/api/news', Infinity] }, [], DURING],
]));
test('a request lost after the database came back is asked again, and a page that does not come back is found', { timeout: 600_000 }, () => told([
  ['once', { loses: ['after', '/api/me', 1] }, [], []],
  ['always', { loses: ['after', '/api/me', Infinity] }, [], AFTER],
  ['the control', { bad: 'dead' }, ['no_recovery'], []],
  ['the connection cut', { bad: 'dead', cut: true }, ['no_recovery'], []],
  ['another request lost', { bad: 'dead', loses: ['after', '/api/news', 1] }, ['no_recovery'], []],
  // The page would pass by what it shows, and nobody knows what the lost one held.
  ['another request of a good page, always', { loses: ['after', '/api/news', Infinity] }, [], AFTER],
]));
test('a look that this machine spoiled ends there, and is not waited out', { timeout: 120_000 }, async () => {
  const r = await outage({ bad: 'blank', loses: ['during', '/api/me', Infinity] }); assert.deepEqual([r.kinds, r.missing], [[], DURING]);
  // Waited out, the two looks take 3 and 20 seconds.
  assert.ok(r.lasted < 15_000, `the outage lasted ${r.lasted} ms`);
});
test('a page is made ready again when this machine lost some of it', { timeout: 600_000 }, () => told([
  ['once', { bad: 'blank', loses: ['before', '/api/me', 1] }, ['blank_page'], []],
  ['always', { bad: 'blank', loses: ['before', '/api/me', Infinity] }, [], DURING],
  ['the page itself, always', { bad: 'blank', loses: ['before', '/', Infinity] }, [], DURING],
]));
test('a form whose answer this machine lost is sent once more from a new page', { timeout: 600_000 }, () => told([
  ['the control', { form: 'honest' }, [], []],
  ['once', { form: 'honest', loses: ['during', '/api/save', 1] }, [], []],
  ['the page is another one by now', { form: 'honest', asks: true, loses: ['during', '/api/save', 1] }, [], DURING],
  ['a form that lies', { form: 'lies' }, ['false_success'], []],
  ['a form that lies, once', { form: 'lies', loses: ['during', '/api/save', 1] }, ['false_success'], []],
  ['a form that lies, always', { form: 'lies', loses: ['during', '/api/save', Infinity] }, [], DURING],
]));
// A "Save" that is off until something is different was pressed on the new page while it was off.
test('a form that waits for a change is made ready on the first page and on the new one', { timeout: 600_000 }, () => told([
  ['the control', { form: 'lies', waits: 'change' }, ['false_success'], []],
  ['its answer, once', { form: 'lies', waits: 'change', loses: ['during', '/api/save', 1] }, ['false_success'], []],
  ['its answer, always', { form: 'lies', waits: 'change', loses: ['during', '/api/save', Infinity] }, [], DURING],
  ['its script before the outage, once', { form: 'lies', waits: 'change', loses: ['before', '/app.js', 2] }, ['false_success'], []],
  ['a button that is never on', { form: 'honest', waits: 'never', asks: true }, [], ['The form with "Save name" on / was not sent during the outage, because it stays disabled with what the agents type.']],
]));
