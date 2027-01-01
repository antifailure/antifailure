// A browser with too much to do has left a window or a tab unopened for as long as
// anybody waited. Nothing here waits for it for ever, and what was not opened is said.
import { after, afterEach, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser, type BrowserContext } from 'playwright';
import { inspectUI } from '../src/ui/inspect.ts';
import { answerWithin, limitCalls, NotOpened, openWindow, PageSilent, setOpening, shut } from '../src/ui/limit.ts';
import { mapFlows } from '../src/ui/map.ts';
import { begin } from '../src/ui/start.ts';
import type { Watched } from '../src/ui/sweep.ts';
import { takeWalks } from '../src/ui/walks.ts';
import { Watch } from '../src/ui/watch.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => answerWithin('closing the browser', 60_000, browser.close()));
afterEach(() => setOpening());

const never = <T>() => new Promise<T>(() => undefined);
const soon = (ms: number) => new Promise<void>((ok) => { setTimeout(ok, ms); });
/** A window that says whether it was closed. */
const pane = (closing: () => Promise<void> = async () => undefined) => { const w = { closed: 0, close: () => { w.closed++; return closing(); } }; return w; };

test('what does not open is tried twice, and then named', { timeout: 20_000 }, async (t) => {
  // Put back after every part, so each part sets it.
  await t.test('a window', async () => {
    setOpening(50);
    let asked = 0;
    await assert.rejects(openWindow(() => { asked++; return never<ReturnType<typeof pane>>(); }, async () => 1), (e) => e instanceof NotOpened && !(e instanceof PageSilent) && /did not finish opening a window within 50 ms/.test(e.message));
    assert.equal(asked, 2);
  });
  await t.test('a tab, and the window it was meant for is closed', async () => {
    setOpening(50);
    const all: ReturnType<typeof pane>[] = [];
    await assert.rejects(openWindow(async () => { const w = pane(); all.push(w); return w; }, (_, step) => step('opening a tab', never())), /did not finish opening a tab within 50 ms/);
    assert.deepEqual(all.map((w) => w.closed), [1, 1]);
  });
  await t.test('a tab in a window that does not close either', async () => {
    setOpening(50);
    await assert.rejects(openWindow(async () => pane(never), (_, step) => step('opening a tab', never())), /opening a tab/);
  });
});

test('a window that opens the second time is used, and the late one is closed when it comes', { timeout: 20_000 }, async () => {
  setOpening(50);
  const [late, good] = [pane(), pane()]; let n = 0;
  const got = await openWindow(async () => { if (n++ > 0) return good; await soon(300); return late; }, async (w) => w);
  assert.equal(got, good); assert.equal(late.closed, 0, 'the control: it has not come yet');
  await soon(600);
  assert.deepEqual([late.closed, good.closed], [1, 0]);
});

test('an error that is no waiting is passed on at once, and its window is closed', { timeout: 20_000 }, async () => {
  const w = pane(); let asked = 0;
  await assert.rejects(openWindow(async () => { asked++; return w; }, async () => { throw new Error('no such colour'); }), /no such colour/);
  assert.deepEqual([asked, w.closed], [1, 1]);
});

test('a window that never closes holds nobody up, and one that cannot be closed says so', { timeout: 20_000 }, async () => {
  setOpening(50);
  await shut(pane(never));
  await assert.rejects(shut(pane(async () => { throw new Error('the browser is gone'); })), /the browser is gone/);
});

const site = async <T>(act: (url: string) => Promise<T>): Promise<T> => {
  const page = (title: string, body: string) => `<!doctype html><html lang="en"><head><title>${title}</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px/1.5 sans-serif"><h1>${title}</h1>${body}</body></html>`;
  const app = createServer((q, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(q.url === '/prices' ? page('Prices', '<p style="color:#ccc;background:#fff">Ten dollars a month.</p>') : page('Home', '<a href="/prices">Prices</a>')); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try { return await act(`http://127.0.0.1:${(app.address() as AddressInfo).port}/`); } finally { app.closeAllConnections(); app.close(); }
};

test('a map goes on when one page of it could not be opened', { timeout: 120_000 }, async () => {
  const open = async (): Promise<Watched> => { const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
  const failing = (which: (n: number) => boolean) => { let n = 0; return async () => { if (which(++n)) throw new NotOpened('opening a tab', 15_000); return open(); }; };
  await site(async (url) => {
    const once = await mapFlows({ open: failing((n) => n === 2), starts: [url], seed: 's' });
    assert.deepEqual(once.states.map((s) => s.place), ['/', '/prices'], 'it is tried again alone'); assert.deepEqual(once.missing, []);
    const always = await mapFlows({ open: failing((n) => n > 1), starts: [url], seed: 's' });
    assert.deepEqual(always.states.map((s) => s.place), ['/']); assert.match(always.missing.join(), /Could not take "Prices" on \/: the browser did not finish opening a tab/);
    const first = await mapFlows({ open: failing((n) => n === 1), starts: [url, url], seed: 's' });
    assert.match(first.missing.join(), /Could not open .*: the browser did not finish opening a tab/); assert.deepEqual(first.states.map((s) => s.place), ['/', '/prices']);
  });
});

/** leaving runs an inspection in a browser that never answers some of what it is asked. */
type Asked = { newContext: number; newPage: number; close: number };
const leaving = async <T>(ms: number, unanswered: (what: keyof Asked, n: number) => boolean, act: (asked: Asked) => Promise<T>): Promise<T> => {
  const c = await browser.newContext(); const [ofBrowser, ofContext] = [Object.getPrototypeOf(browser) as Browser, Object.getPrototypeOf(c) as BrowserContext]; await c.close();
  const had = { newContext: ofBrowser.newContext, newPage: ofContext.newPage, close: ofContext.close };
  const asked: Asked = { newContext: 0, newPage: 0, close: 0 };
  setOpening(ms);
  ofBrowser.newContext = function (this: Browser, ...a) { return unanswered('newContext', ++asked.newContext) ? never() : had.newContext.apply(this, a); };
  ofContext.newPage = function (this: BrowserContext) { return unanswered('newPage', ++asked.newPage) ? never() : had.newPage.apply(this); };
  ofContext.close = function (this: BrowserContext, ...a) { return unanswered('close', ++asked.close) ? never() : had.close.apply(this, a); };
  try { return await act(asked); } finally { Object.assign(ofBrowser, { newContext: had.newContext }); Object.assign(ofContext, { newPage: had.newPage, close: had.close }); }
};
const inspected = (url: string, maxMs: number) => inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], maxMs } });
// The engine reads what begins like this as unfinished, and nothing else.
const unfinished = (missing: readonly string[]) => missing.filter((m) => /^(?:Did not finish |The time ran out before )/.test(m));

test('an inspection whose browser leaves a window, a tab and a closing unanswered still finishes', { timeout: 240_000 }, async () => {
  const at: Asked = { newContext: 3, newPage: 5, close: 2 };
  await leaving(5_000, (what, n) => n === at[what], (asked) => site(async (url) => {
    const r = await inspected(url, 150_000);
    assert.ok(asked.newContext > 5 && asked.newPage > 5 && asked.close > 2, `the control: each of them was left unanswered once, ${JSON.stringify(asked)}`);
    assert.ok(r.findings.some((f) => f.kind === 'low_contrast'), `the page was not checked: ${r.missing.join(' ')}`);
    assert.deepEqual(r.missing.filter((m) => /Did not finish|Could not|time ran out|did not finish/.test(m)), []);
  }));
});

test('a page that nobody could open is not one that passed', { timeout: 240_000 }, async () => {
  // The first two are the start. The four after them are both tries at the page with the
  // defect, and both windows of each.
  await leaving(3_000, (what, n) => what === 'newPage' && n >= 3 && n <= 6, (asked) => site(async (url) => {
    const r = await inspected(url, 150_000);
    assert.ok(asked.newPage > 6, `the control: it went on after them, ${JSON.stringify(asked)}`);
    assert.ok(!r.findings.some((f) => f.kind === 'low_contrast'), 'the control: the page with the defect was not looked at');
    assert.match(unfinished(r.missing).join(), /Did not finish every check, because the browser did not finish opening a tab within 3 seconds, 2 times\./);
  }));
});

test('a known defect that the target branch got no tab for is not called new, old or gone', { timeout: 240_000 }, async () => {
  // Whoever tries the button in the check of the sum carries on without a word when
  // there is no tab for it. The second check beside it opens its own.
  const html = `<!doctype html><html lang="en"><head><title>Basket</title><link rel="icon" href="data:,"></head><body><h1>Basket</h1><ul><li><span>Tea</span> <span id="tea">$5.00</span></li><li><span>Total</span> <span>$5.00</span></li></ul>
    <button onclick="tea.textContent = '$' + (parseFloat(tea.textContent.slice(1)) + 5).toFixed(2)">Add one</button></body></html>`;
  // The change shows it both times that it is looked at again.
  const again = createServer((q, r) => { let body = ''; q.on('data', (d) => { body += d; }).on('end', () => {
    const { asks } = JSON.parse(body) as { asks: { ask: { sights: { parts: string[] }[] } }[] };
    r.end(JSON.stringify(asks.map(({ ask }) => { const all = [...ask.sights[0]!.parts, '']; return { looks: [all, all], names: {} }; })));
  }); });
  const app = createServer((_, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(html); });
  for (const s of [again, app]) await new Promise<void>((ok) => s.listen(0, '127.0.0.1', ok));
  const at = (s: typeof app) => `http://127.0.0.1:${(s.address() as AddressInfo).port}/`;
  try {
    const found = (await inspected(at(app), 100_000)).findings.find((f) => f.kind === 'does_not_add_up'); assert.ok(found?.ask, 'the control: it is found');
    const ask = (unanswered: (n: number) => boolean) => leaving(3_000, (what, n) => what === 'newContext' && unanswered(n), async (asked) => {
      const r = await inspectUI({ baseURL: at(app), artifacts: '/tmp', personas: [], doc: { seed: 's', maxMs: 100_000, asks: [{ key: 'k', ask: found.ask! }], again: { url: at(again), token: 't' } } });
      return { answer: r.answers?.[0], windows: asked.newContext };
    });
    const seen = await ask(() => false); assert.equal(seen.answer?.answer, 'seen', JSON.stringify(seen));
    // One look opens four windows: to read the page, and for the sum, for going back
    // and for what the button says. The second is not answered, nor is its second try,
    // which is the fifth. After the first look one more sees whether the page is there.
    const start = seen.windows - 4;
    const none = await ask((n) => [2, 5, 8, 11, 13, 16].includes(n - start));
    assert.equal(none.windows - start, 16, 'the control: three looks, and each lost the same window');
    assert.deepEqual([none.answer?.answer, none.answer?.aside, none.answer?.why], ['no answer', undefined, 'the target branch or this change could not be looked at in the same way']);
  } finally { for (const s of [again, app]) { s.closeAllConnections(); s.close(); } }
});

test('an address is not said to be silent when no tab opened for it', async () => {
  const page = (url: string, status: number) => ({ url, status, type: 'text/html', leads: false });
  const ask = (why: Error) => async (url: string) => { const p = new URL(url).pathname; if (p === '/') return page(url, 404); if (p === '/b') return page(url, 200); throw why; };
  const run = async (why: Error) => (await begin(ask(why), ['http://x/'], ['http://x/a', 'http://x/b'], false)).missing.join();
  const listed = async (why: Error) => (await begin(ask(why), ['http://x/'], [], false, ['http://x/a', 'http://x/b'])).missing.join();
  for (const missing of [run, listed]) {
    assert.match(await missing(new NotOpened('opening a tab', 15_000)), /\/a was not asked, because the browser did not finish opening a tab within 15 seconds/);
    assert.match(await missing(new Error('net::ERR_CONNECTION_REFUSED')), /\/a did not answer/);
  }
});

test('a walk without a tab is neither a walk that was taken nor the fault of the application', { timeout: 180_000 }, async () => {
  // Orders breaks after an invite, which leaves something behind that it does not expect.
  const html = (b: string) => `<!doctype html><html lang="en"><body>${b}</body></html>`;
  const app = createServer((q, r) => {
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end(q.url === '/orders' ? html(`<h1>Orders</h1><p>3 orders</p><script>if (localStorage.invited) location.replace('/oops')</script>`)
      : q.url === '/oops' ? html('<h1>Oops</h1><p>Something went wrong.</p>') : html(`<h1>Home</h1><button onclick="localStorage.invited='yes'">Invite</button><a href="/orders">Orders</a>`));
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  const open = async (): Promise<Watched> => { const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
  try {
    const url = `http://127.0.0.1:${(app.address() as AddressInfo).port}/`;
    const map = await mapFlows({ open, starts: [url], seed: 's' });
    const to = map.transitions.find((t) => t.action.name === 'Orders')!; const from = map.states.find((s) => s.id === to.from)!;
    assert.ok(to.to, 'the control: the map went there');
    // The browser that walks has been invited, so the one step breaks each time.
    const invited = (which: (n: number) => boolean) => { let n = 0; return async () => { if (which(++n)) throw new NotOpened('opening a tab', 15_000); const p = await open(); await p.pw.context().addInitScript(() => { localStorage.setItem('invited', 'yes'); }); return p; }; };
    const walk = (which: (n: number) => boolean) => takeWalks({ open: invited(which), map: { ...map, states: map.states.filter((s) => s.id === from.id || s.id === to.to), transitions: [to] }, changed: ['/'], seed: 's', known: new Set(), maxMs: 60_000, maxWalks: 1 });
    const whole = await walk(() => false);
    assert.deepEqual([whole.walks, whole.observations.map((f) => f.kind), unfinished(whole.missing)], [1, ['breaks_after'], []], 'the control: it breaks, twice');
    const second = await walk((n) => n > 1);
    assert.deepEqual([second.walks, second.observations.length], [0, 0]);
    assert.match(unfinished(second.missing).join(), /Did not finish a walk that went wrong once, because no tab opened to try again: \/ > Orders\./);
    const none = await walk(() => true);
    assert.equal(none.walks, 0); assert.match(unfinished(none.missing).join(), /Did not finish a walk, because no tab opened for it\./);
    assert.doesNotMatch([...second.missing, ...none.missing].join(), /led somewhere else|could the second/);
  } finally { app.closeAllConnections(); app.close(); }
});
