import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type RequestListener } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser, type Page } from 'playwright';
import { inspectUI } from '../src/ui/inspect.ts';
import { arrive, fewer, goTo, mapFlows, type FlowMap, type FlowState } from '../src/ui/map.ts';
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
/** fixed answers from pages made before anybody asks. Nothing of what is asked for is in an answer. */
const fixed = (pages: Record<string, string>): RequestListener => { const all = new Map(Object.entries(pages).map(([path, body]) => [path, page(path, body)])); const none = page('Page not found', ''); return (q, r) => { const at = all.get(q.url ?? ''); r.writeHead(at ? 200 : 404, { 'content-type': 'text/html' }); r.end(at ?? none); }; };
const each = (names: readonly string[], body: (name: string) => string): Record<string, string> => Object.fromEntries(names.map((n) => [`/${n}`, body(n)]));
const linked = (names: readonly string[]) => names.map((l) => `<a href="/${l}">${l}</a>`).join(' ');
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

test('a welcome page that is skipped once is not needed again when the address does not show the page', { timeout: 120_000 }, async () => {
  // The first page leads to the welcome page, and once that was skipped to the runs. The
  // runs have another heading and another button each time, so their address is not known again.
  let skipped = false; let turn = 0;
  await serve((q, r) => {
    if (q.url === '/api/skip') { skipped = true; r.end('{}'); return; }
    if (q.url === '/') { r.writeHead(302, { location: skipped ? '/runs' : '/start' }); r.end(); return; }
    if (q.url === '/start') { html(page('Start', `<button onclick="fetch('/api/skip',{method:'POST'}).then(()=>{location.href='/runs'})">Skip for now</button>`))(q, r); return; }
    if (q.url === '/other') { html(page('Other', '<p>Nothing here</p>'))(q, r); return; }
    turn++; html(page(`Runs ${'x'.repeat(turn)}`, `<button>Run ${'y'.repeat(turn)}</button>`))(q, r);
  }, async (url) => {
    const m = await map(url); assert.equal(skipped, true, 'the control');
    const runs = at(m, '/runs'); assert.deepEqual(runs.path.map((a) => a.name), ['Skip for now'], 'the control');
    await stand(runs, async (pw) => assert.equal(new URL(pw.url()).pathname, '/runs'));
    // Where skipping did not lead, the button that is missing is still said to be missing.
    const p = await open()(); try { await assert.rejects(goTo(p.pw, { ...runs, addressed: false, start: `${url}other` }, 's'), /"Skip for now" is not on the page/); } finally { await p.close(); }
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

// On a phone the links are folded away, so the page has other controls than on the map.
// Its address was opened first, was not believed, and then the whole way was walked, for
// every one of a hundred windows.
test('on a phone a page is opened by its address once the way has led to the same page', { timeout: 120_000 }, async () => {
  let home = 0; let runs = 0; let told = false;
  const nav = '<style>@media(max-width:700px){nav{display:none}nav.on{display:block}}@media(min-width:701px){#m{display:none}}</style><button id="m" aria-expanded="false" onclick="n.classList.add(\'on\')">Menu</button><nav id="n"><a href="/">Home</a> <a href="/runs">Runs</a></nav>';
  await serve((q, r) => {
    if (q.url === '/') home++; else if (q.url === '/runs') runs++;
    const more = told && q.headers.referer ? '<p><button>Only by the way</button></p>' : '';
    html(page(q.url === '/runs' ? 'Runs' : 'Home', `${nav}<p>Words.</p>${q.url === '/runs' ? more : ''}`))(q, r);
  }, async (url) => {
    const s = at(await map(url), '/runs');
    const visits = async (state: FlowState) => { const was = home; await stand(state, async (pw) => { assert.match(await says(pw), /Runs/); }, 390); return home - was; };
    const twice = structuredClone(s);
    assert.deepEqual([await visits(twice), await visits(twice)], [1, 0], 'the first walks from the start, and the second does not');
    // The control: an address that shows less than the way does is not believed.
    told = true; const less = structuredClone(s);
    assert.deepEqual([await visits(less), await visits(less)], [1, 1]);
    // Two answers are enough, and after them its address is not asked again.
    runs = 0; await visits(less); assert.equal(runs, 1, 'the way alone');
  });
});

test('a page that still says "Loading" is never remembered as the page, and a laptop always walks', { timeout: 180_000 }, async () => {
  let home = 0; let slow = false; let grown = false; const nav = '<nav><a href="/">Home</a> <a href="/runs">Runs</a></nav>';
  const late = '<script>const h=document.querySelector("h1"),was=h.textContent;h.textContent="Loading";setTimeout(()=>{h.textContent=was},7000)</script>';
  await serve((q, r) => { if (q.url === '/') home++; html(page(q.url === '/runs' ? 'Runs' : 'Home', `${nav}<p>Words.</p>${q.url === '/runs' ? `${grown ? '<button>New</button>' : ''}${slow ? late : ''}` : ''}`))(q, r); }, async (url) => {
    const s = at(await map(url), '/runs'); const visits = async (state: FlowState, width: number) => { const was = home; await stand(state, async () => undefined, width); return home - was; };
    // The menu is the same while it loads, so the way and the address show the same "Loading".
    slow = true; grown = true; const loading = structuredClone(s); assert.deepEqual([await visits(loading, 390), await visits(loading, 390)], [1, 1]);
    slow = false; const laptop = structuredClone(s); assert.deepEqual([await visits(laptop, 1280), await visits(laptop, 1280)], [1, 1]);
    const phone = structuredClone(s); assert.deepEqual([await visits(phone, 390), await visits(phone, 390)], [1, 0], 'the control: loaded, a phone needs the way once');
  });
});

test('the plain look on a phone goes the way first, and takes the address when the way is gone', { timeout: 120_000 }, async () => {
  let home = 0; let gone = false;
  await serve((q, r) => { if (q.url === '/') home++; html(page(q.url === '/runs' ? 'Runs' : 'Home', q.url === '/' && gone ? '<a href="/">Runs</a>' : '<nav><a href="/">Home</a> <a href="/runs">Runs</a></nav>'))(q, r); }, async (url) => {
    const s = at(await map(url), '/runs'); const p = await open(390)();
    const visits = async (onFoot: boolean) => { const was = home; await arrive(p.pw, s, 's', 1_000, undefined, onFoot); assert.match(await says(p.pw), /^Runs/); return home - was; };
    try {
      assert.deepEqual([await visits(false), await visits(true), await visits(true)], [0, 1, 1], 'its address shows the same, and only the plain look does not use it');
      gone = true; assert.ok(await visits(true) > 0, 'the way ends somewhere else, and the address is still good');
    } finally { await p.close(); }
  });
});

test('the inspection goes the way on a phone once for each page', { timeout: 200_000 }, async () => {
  const from: string[] = [];
  await serve((q, r) => {
    if (/iPhone/.test(q.headers['user-agent'] ?? '') && q.url === '/runs') from.push(q.headers.referer ? 'way' : 'address');
    html(page(q.url === '/runs' ? 'Runs' : 'Home', '<nav><a href="/">Home</a> <a href="/runs">Runs</a></nav>'))(q, r);
  }, async (url) => {
    await inspectUI({ baseURL: url.slice(0, -1), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, conditions: [], maxMs: 120_000 } });
    assert.ok(from.includes('way'), `the plain look: ${from}`); assert.ok(from.includes('address'), `the control: the others open the address: ${from}`);
  });
});

test('what the map could not do in company is tried again by a few at once, and not by all', { timeout: 180_000 }, async () => {
  assert.deepEqual([20, 10, 5, 3, 30].map(fewer), [8, 4, 2, 2, 12]);
  // The buttons are there for the first visitor only, so every one has to be tried twice.
  let loads = 0; let now = 0; let most = 0; let opened = 0; const names = ['Ant', 'Bee', 'Cat', 'Dog', 'Elk', 'Fox'];
  await serve((q, r) => { html(page('Home', loads++ === 0 ? names.map((n) => `<button onclick="this.after('!')">${n}</button>`).join(' ') : '<p>Nothing.</p>'))(q, r); }, async (url) => {
    const m = await mapFlows({ starts: [url], seed: 's', atOnce: 12, open: async () => {
      const p = await open()(); opened++; now++; if (opened > 1 + names.length) most = Math.max(most, now);
      return { ...p, close: async () => { now--; await p.close(); } };
    } });
    assert.equal(opened, 1 + 2 * names.length, 'the control: each was tried twice');
    assert.equal(m.missing.filter((x) => x.startsWith('Could not take')).length, names.length, m.missing.join('\n'));
    assert.equal(most, 5);
  });
});

// The map went on for as long as it had, to see where the actions of the last places led,
// while no further place could be added and no page had been checked yet.
test('a map with every place taken stops there, and takes the other actions when asked again', { timeout: 180_000 }, async () => {
  const links = ['a', 'b', 'c', 'd'];
  await serve(fixed({ '/': linked(links), ...each(links, (l) => `<a href="/${l}2">On</a>`), ...each(links.map((l) => `${l}2`), (l) => `<a href="/${l[0]}3">On</a>`), ...each(links.map((l) => `${l}3`), () => '<p>The last one.</p>') }), async (url) => {
    const run = (maxStates: number) => mapFlows({ open: open(), starts: [url], seed: 's', maxStates, maxDepth: 3 });
    const first = await run(3); const ways = (m: FlowMap) => m.transitions.map((t) => t.action.name);
    assert.equal(first.states.length, 3); assert.deepEqual(ways(first), links, 'what the start leads to and nothing after it');
    assert.ok(first.more, 'it says that there is more');
    const rest = await first.more(60_000);
    assert.deepEqual(ways(rest), [...links, 'On', 'On']); assert.equal(rest.more, undefined);
    assert.match(rest.missing.join('\n'), /The map stopped at 3 states, and 4 ways led to others/);
    const late = await (await run(3)).more!(0);
    assert.match(late.missing.join('\n'), /The time ran out with 2 known actions never taken/, 'without time it says what it did not take');
    assert.deepEqual(late.untaken?.map((u) => [new URL(u.state.url).pathname, u.actions]), [['/a', 1], ['/b', 1]], 'and on which pages'); assert.deepEqual(rest.untaken, []);
    const wide = await run(60); assert.equal(wide.more, undefined, 'the control: with a place for all, all are taken at once'); assert.ok(ways(wide).filter((n) => n === 'On').length >= 4);
  });
});

// Every action of a level was taken although the last place had long been given away.
test('a map with every place taken stops inside a level, and asks only the pages of the change on', { timeout: 180_000 }, async () => {
  const links = Array.from({ length: 24 }, (_, i) => `p${String.fromCharCode(97 + i)}`);
  await serve(fixed({ '/': linked(links), ...each([...links, 'pz'], (l) => `<a href="/">Home</a>${l === 'pb' ? '<a href="/pz">Far</a>' : ''}`) }), async (url) => {
    const run = (wanted?: string) => mapFlows({ open: open(), starts: [url], seed: 's', maxStates: 4, maxDepth: 3, atOnce: 2, ...(wanted ? { wanted: (all: readonly FlowState[]) => all.filter((s) => s.url.endsWith(wanted)) } : {}) });
    const names = (m: FlowMap) => m.transitions.map((t) => t.action.name);
    const first = await run(); assert.deepEqual(first.states.map((s) => new URL(s.url).pathname), ['/', '/pa', '/pb', '/pc']);
    assert.deepEqual(names(first), links.slice(0, 8), 'eight are a slice for two windows');
    const near = await run('/pb'); assert.deepEqual(names(near), [...links.slice(0, 8), 'Home', 'Far'], 'the page of the change is asked on, and no other');
    const all = await near.more!(120_000);
    assert.deepEqual(names(all).sort(), [...links, 'Home', 'Home', 'Home', 'Far'].sort(), 'nothing is left out and nothing taken twice'); assert.equal(all.states.length, 4);
  });
});

test('an application with more pages than places is checked first, near the change, and then mapped to the end', { timeout: 400_000 }, async () => {
  const abc = 'abcdefghij'; const links = Array.from({ length: 70 }, (_, i) => `p${abc[Math.floor(i / 10)]}${abc[i % 10]}`); const phone = new Set<string>();
  const pages = fixed({ '/': linked(links), ...each(links, (l) => `<a href="/${l === 'pad' ? 'pea' : ''}">On</a>`) });
  await serve((q, r) => {
    if (/iPhone/.test(q.headers['user-agent'] ?? '')) phone.add(q.url!);
    pages(q, r);
  }, async (url) => {
    const r = await inspectUI({ baseURL: url.slice(0, -1), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, changed: ['/pad'], maxPages: 2, conditions: [], maxMs: 300_000 } });
    assert.equal(r.map.states, 60); assert.deepEqual([...phone].filter((p) => p !== '/' && !p.includes('.')).sort(), ['/pad', '/pea'], 'the page of the change and the one it leads to');
    assert.equal(r.map.transitions, 70 + 59, 'each link of the first page, and the one on every page with a place');
    assert.ok(r.missing.some((m) => /stopped at 60 states/.test(m))); assert.deepEqual(r.missing.filter((m) => /time ran out/.test(m)), []);
  });
});

test('the rest of the map takes no more than the share the map has, however much time is left', { timeout: 260_000 }, async () => {
  // Sixty places with sixty links each: more than any machine presses in the time.
  const name = (i: number) => String.fromCharCode(97 + Math.floor(i / 26)) + String.fromCharCode(97 + (i % 26)); const names = Array.from({ length: 60 }, (_, i) => name(i));
  await serve(fixed({ '/': linked(names), ...each(names, () => linked(names)) }), async (url) => {
    const r = await inspectUI({ baseURL: url.slice(0, -1), artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxPages: 1, conditions: [], maxMs: 200_000 } });
    assert.ok(r.missing.some((m) => /time ran out with \d+ known actions never taken/.test(m)), `the control: there was more to press: ${r.missing.join(' ')}`);
    assert.ok(r.durationMs < 138_000, `the map has 60 seconds and one page is checked, and it took ${r.durationMs} ms`);
  });
});
