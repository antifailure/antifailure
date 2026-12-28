import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type RequestListener } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser, type Page } from 'playwright';
import { inspectUI } from '../src/ui/inspect.ts';
import { arrive, goTo, mapFlows, type FlowMap, type FlowState } from '../src/ui/map.ts';
import { answerWithin, limitCalls, openWindow, shut } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { retryNetworkChange } from '../src/navigate.ts';

// Every check stands a page in a place the map found. When that failed the check
// had no answer, and the report could not tell whether the change was fine.
let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => answerWithin('closing the browser', 60_000, browser.close()));

const page = (title: string, body: string) => `<!doctype html><html lang="en"><head><title>${title}</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px/1.5 sans-serif"><h1>${title}</h1>${body}</body></html>`;
const serve = async <T>(answer: RequestListener, act: (url: string) => Promise<T>): Promise<T> => {
  const app = createServer(answer); await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try { return await act(`http://127.0.0.1:${(app.address() as AddressInfo).port}/`); } finally { app.closeAllConnections(); app.close(); }
};
const html = (body: string): RequestListener => (_, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(body); };
// Opened with the limits the inspection has. Without them one call the browser never
// answers takes the whole time of the test, and the test cannot say which call it was.
const open = (width = 1280) => () => openWindow(() => browser.newContext({ viewport: { width, height: 800 } }), async (c, step) => {
  c.setDefaultTimeout(5_000); c.setDefaultNavigationTimeout(30_000);
  const pw = await step('opening a tab', c.newPage()); limitCalls(pw); const go = pw.goto.bind(pw); pw.goto = (to, how) => retryNetworkChange(() => go(to, how));
  return { pw, watch: await step('listening to a tab', Watch.attach(c, pw)), close: () => shut(c) };
});
const map = (url: string): Promise<FlowMap> => mapFlows({ open: open(), starts: [url], seed: 's' });
const at = (m: FlowMap, place: string): FlowState => { const s = m.states.find((x) => x.place === place); assert.ok(s, `${place} is not on the map: ${m.states.map((x) => x.place).join()}`); return s; };
const stand = async <T>(state: FlowState, see: (pw: Page) => Promise<T>, width = 1280): Promise<T> => { const p = await open(width)(); try { assert.equal(await goTo(p.pw, state, 's'), true, state.place); return await see(p.pw); } finally { await p.close(); } };
const says = (pw: Page) => pw.evaluate(() => document.body.innerText);

test('a welcome box that shows once is not needed again to reach what is behind it', { timeout: 120_000 }, async () => {
  let welcomed = false;
  await serve((q, r) => {
    if (q.url === '/api/seen') { welcomed = true; r.end('{}'); return; }
    if (q.url === '/runs') { html(page('Runs', '<p>Three runs.</p>'))(q, r); return; }
    html(page('Home', `<p>Your work.</p><a href="/runs">Runs</a> <button onclick="d.showModal()">Invite</button><dialog id="d"><h2>Invite somebody</h2><button onclick="d.close()">Close</button></dialog>
      ${welcomed ? '' : `<dialog id="w"><h2>Welcome</h2><button onclick="fetch('/api/seen',{method:'POST'}).then(()=>w.close())">Skip for now</button></dialog><script>w.showModal()</script>`}`))(q, r);
  }, async (url) => {
    const m = await map(url); assert.equal(welcomed, true, 'the control: it was closed once, and does not come back');
    assert.deepEqual(m.missing, []);
    assert.ok(at(m, '/ [Invite somebody]').path.some((a) => a.name === 'Skip for now'), 'the control: the map went through the box');
    for (const place of ['/', '/runs', '/ [Invite somebody]']) await stand(at(m, place), async () => undefined);
  });
});

// Every check has the same account. The first one turned the thing on, and eleven others
// said they could not get to a page that was standing in front of them.
test('a button whose effect lasts is not needed again to stand where it led', { timeout: 120_000 }, async () => {
  let on = false; let broken = false;
  await serve((q, r) => {
    if (q.url === '/api/on') { on = true; r.end('{}'); return; }
    html(page('Alerts', `<p>Checks on a timer.</p><form onsubmit="event.preventDefault();fetch('/api/on',{method:'POST'}).then(()=>location.reload())">${broken ? '<p>Not now.</p>' : on ? '<button>Save</button> <button type="button">Turn off</button>' : '<button>Turn on</button>'}</form>`))(q, r);
  }, async (url) => {
    const m = await map(url); assert.equal(on, true, 'the control: it was turned on, and stays on');
    const there = m.states.find((s) => s.path.some((a) => a.name === 'Turn on')); assert.ok(there, 'the control: the map pressed it');
    // A copy is a way nobody has gone yet, so the button that is gone is waited for.
    const took = async (s: FlowState) => { const began = Date.now(); await stand(s, async (pw) => { assert.match(await says(pw), /Turn off/); }); return Date.now() - began; };
    const fresh = structuredClone(there); const [first, next] = [await took(fresh), await took(fresh)];
    assert.ok(first > 3_000 && next < first - 1_500, `only the first one waits: ${first} ms, then ${next} ms`);
    broken = true; await assert.rejects(stand(there, async () => undefined), /"Turn on" is not on the page/);
  });
});

test('a first page that is skipped once and leads elsewhere is not needed again either', { timeout: 120_000 }, async () => {
  let skipped = false;
  await serve((q, r) => {
    if (q.url === '/api/skip') { skipped = true; r.end('{}'); return; }
    if (q.url === '/' && !skipped) { html(page('Start', `<button onclick="fetch('/api/skip',{method:'POST'}).then(()=>{location.href='/home'})">Skip for now</button>`))(q, r); return; }
    const menu = '<nav><a href="/home">Home</a> <a href="/runs">Runs</a></nav>';
    html(q.url === '/runs' ? page('Runs', `${menu}<button onclick="d.showModal()">Filter</button><dialog id="d"><h2>Choose</h2><button onclick="d.close()">Done</button></dialog>`) : page('Home', menu))(q, r);
  }, async (url) => {
    const m = await map(url); assert.equal(skipped, true, 'the control'); assert.deepEqual(m.missing, []);
    for (const place of ['/home', '/runs', '/runs [Choose]']) await stand(at(m, place), async () => undefined);
  });
});

// With many checks at once the application itself is slow. Its page had not drawn its
// heading when the address was given up, and the box that led there was long gone.
test('a page that draws late is still reached by its address when the way there is gone', { timeout: 180_000 }, async () => {
  let skipped = false; let late = 0; let title = 'Runs';
  await serve((q, r) => {
    if (q.url === '/api/skip') { skipped = true; r.end('{}'); return; }
    if (q.url === '/' && !skipped) { html(page('Start', `<button onclick="fetch('/api/skip',{method:'POST'}).then(()=>{location.href='/home'})">Skip for now</button>`))(q, r); return; }
    const drawn = page(title, '<p>Three runs.</p>');
    if (q.url === '/runs' && late) { html(page('Loading', `<script>setTimeout(()=>{document.title='${title}';document.body.innerHTML='<h1>${title}</h1><p>Three runs.</p>'},${late})</script>`))(q, r); return; }
    // Home names no way to it any more, so nothing but the address is left.
    html(q.url === '/runs' ? drawn : page('Home', late ? '<p>Your work.</p>' : '<a href="/runs">Runs</a>'))(q, r);
  }, async (url) => {
    const m = await map(url); assert.equal(skipped, true, 'the control'); late = 3_000;
    assert.match(await stand(at(m, '/runs'), says), /Three runs/);
    title = 'Sign in';
    await assert.rejects(stand(at(m, '/runs'), says), /is not on the page/, 'another page at that address is never taken for it');
  });
});

test('a page is still known by its controls when its heading has changed', { timeout: 120_000 }, async () => {
  let gone = false;
  await serve((q, r) => html(q.url === '/runs' ? page(gone ? 'Good evening' : 'Good morning', '<p>Three runs.</p><button>Start a run</button>')
    : page('Home', gone ? '<p>Your work.</p>' : '<a href="/runs">Runs</a>'))(q, r), async (url) => {
    const m = await map(url); gone = true;
    assert.match(await stand(at(m, '/runs'), says), /Good evening/);
  });
});

test('a page whose menu entry a phone folds away is reached on a phone', { timeout: 120_000 }, async () => {
  const menu = '<style>@media(max-width:700px){nav{display:none}}</style><nav><a href="/runs">Runs</a></nav>';
  await serve((q, r) => html(q.url === '/runs' ? page('Runs', `${menu}<p>Three runs.</p>`) : page('Home', menu))(q, r), async (url) => {
    const m = await map(url); assert.match(await stand(at(m, '/runs'), says, 390), /Three runs/);
  });
});

// The address alone shows an empty basket under the same heading. A check that
// took that for the page would have judged another one, and said nothing of it.
test('a page that only the way leads to is walked to', { timeout: 120_000 }, async () => {
  await serve((q, r) => html(q.url === '/basket' ? page('Basket', `<div id="o"></div><script>o.innerHTML=sessionStorage.n?'<p>One lamp.</p><button>Pay</button>':'<p>Nothing in it.</p>'</script>`)
    : page('Shop', `<button onclick="sessionStorage.n=1;location.href='/basket'">Buy the lamp</button>`))(q, r), async (url) => {
    const m = await map(url); assert.match(await stand(at(m, '/basket'), says), /One lamp/);
  });
});

test('a control that is really gone is said to be, and never counted as closed', { timeout: 180_000 }, async () => {
  let now: 'whole' | 'no button' | 'no way out' = 'whole';
  await serve((_, r) => html(page('Home', `<p>Your work.</p>${now === 'no button' ? '' : '<button onclick="d.showModal()">Invite</button>'}<dialog id="d"><h2>Invite somebody</h2><button onclick="d.close()">Close</button></dialog>
    <dialog id="w"><h2>Welcome</h2>${now === 'no way out' ? '<p>Hello.</p>' : '<button onclick="w.close()">Skip for now</button>'}</dialog><script>w.showModal()</script>`))(_, r), async (url) => {
    const m = await map(url); const state = at(m, '/ [Invite somebody]'); await stand(state, async () => undefined);
    for (const [how, name] of [['no button', 'Invite'], ['no way out', 'Skip for now']] as const) {
      now = how; const p = await open()();
      try { await assert.rejects(goTo(p.pw, state, 's'), new RegExp(`"${name}" is not on the page`), how); } finally { await p.close(); }
    }
  });
});

// On a busy computer the next page can come after the step that leads to it is over.
test('a page that comes late is waited for, and another one is never taken for it', { timeout: 120_000 }, async () => {
  let late = 0; let to = '/runs';
  await serve((q, r) => html(page('Home', `<p><button onclick="setTimeout(()=>{history.pushState({},'','${to}');document.querySelector('h1').textContent='Runs';this.remove()},${late})">Open</button></p>`))(q, r), async (url) => {
    const state = { start: url, place: '/runs', path: [{ kind: 'press' as const, name: 'Open', role: 'button' as const, nth: 0 }] };
    const go = async (act: (pw: Page) => Promise<unknown>) => { const p = await open()(); try { await act(p.pw); } finally { await p.close(); } };
    late = 3_000; await go(async (pw) => assert.equal(await goTo(pw, state, 's'), false, 'the control: one look comes too early'));
    await go((pw) => arrive(pw, state, 's'));
    late = 0; to = '/login'; await go((pw) => assert.rejects(arrive(pw, state, 's', 1_000), /the way to \/runs did not lead there again, it ended at \/login$/));
  });
});

// The pages of the change and the others are told apart by what the server is
// asked. One check of a changed page takes long, and nothing else may start
// beside it.
test('the pages a change touches are checked to the end before the others begin', { timeout: 400_000 }, async () => {
  const asked: { readonly at: number; readonly path: string; readonly phone: boolean }[] = [];
  await serve((q, r) => {
    asked.push({ at: Date.now(), path: q.url!, phone: /iPhone/.test(q.headers['user-agent'] ?? '') });
    if (q.url === '/api/a') { r.end('{}'); return; }
    html(q.url === '/a' ? page('Changed', `<p id="o">Your orders are on the way.</p><script>fetch('/api/a').then((r)=>{if(!r.ok)throw 0}).catch(()=>{o.textContent='This could not be loaded. Try again.'})</script>`)
      : q.url === '/' ? page('Home', '<p><a href="/a">Changed</a></p><p><a href="/b">Other</a></p><p><a href="/c">Third</a></p>') : page(q.url === '/b' ? 'Page b' : 'Page c', '<p>Nothing new here.</p>'))(q, r);
  }, async (url) => {
    const r = await inspectUI({ baseURL: url.slice(0, -1), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, changed: ['/a', '/'], maxMs: 240_000 } });
    const last = Math.max(...asked.filter((x) => x.path === '/a').map((x) => x.at)); const others = asked.filter((x) => x.phone && /^\/[bc]$/.test(x.path)).map((x) => x.at);
    assert.ok(others.length > 0, 'the control: the others were checked as well'); assert.ok(Math.min(...others) > last, `an other page was begun ${last - Math.min(...others)} ms before the end`);
    assert.deepEqual(r.missing.filter((m) => /Did not finish|time ran out/.test(m)), []);
  });
});

// Half a minute was kept for the report, whatever the time was. With less than that
// not one check began, and the inspection had nothing to say about any page.
test('an inspection that is given twenty seconds still checks the page', { timeout: 120_000 }, async () => {
  await serve(html(page('Prices', '<p style="color:#ccc;background:#fff">Ten dollars a month.</p>')), async (url) => {
    const r = await inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], maxMs: 20_000 } });
    assert.ok(r.findings.some((f) => f.kind === 'low_contrast'), `nothing was checked: ${r.missing.join(' ')}`);
  });
});
