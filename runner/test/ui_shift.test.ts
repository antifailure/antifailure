import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { holdsStill } from '../src/ui/shift.ts';
import { Watch } from '../src/ui/watch.ts';
import type { FlowState } from '../src/ui/map.ts';

// Each page puts what it asked for above something that is being read, or keeps
// the room for it. The answers come at once, which is when a page that jumps
// looks like one that does not.
const block = (h: number, id = '') => `<div${id ? ` id="${id}"` : ''} style="height:${h}px;background:#ccc">Read me</div>`;
// A string inside a script, which no tag in it can end.
const quoted = (s: string) => JSON.stringify(s).replace(/</g, '\\u003c');
const get = (path: string, then: string) => `fetch('${path}').then(r=>r.json()).then(()=>{${then}});`;
const PIXEL = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==';
const grow = (id: string, h: number) => `${id}.style.height='${h}px';`;
const PAGES: Record<string, string> = {
  '/late-list': `<div id="a"></div>${block(400)}<script>${get('/api/a', grow('a', 400))}</script>`,
  // Neither moves anything by itself. The first in the page only pushes the
  // second when it comes after it, in whichever order their names are.
  '/order-a-first': `<div id="a"></div><div id="b"></div><script>${get('/api/a', grow('a', 400))}${get('/api/b', `b.outerHTML=${quoted(block(400))};`)}</script>`,
  '/order-b-first': `<div id="b"></div><div id="a"></div><script>${get('/api/a', `a.outerHTML=${quoted(block(400))};`)}${get('/api/b', grow('b', 400))}</script>`,
  // The same two answers, asked for only when another has arrived. Let in as they
  // come, a is first and nothing moves.
  '/second-order': `<div id="a"></div><div id="b"></div><script>${get('/api/z', `${get('/api/a', grow('a', 400))}${get('/api/b', `b.outerHTML=${quoted(block(400))};`)}`)}</script>`,
  '/second-question': `<div id="a"></div>${block(400)}<script>${get('/api/a', get('/api/z', grow('a', 400)))}</script>`,
  '/by-timer': `<div id="a"></div>${block(400)}<script>setTimeout(()=>{${grow('a', 400)}},900)</script>`,
  '/late-picture': `<img src="/tall.png" alt="A chart" style="width:400px;display:block">${block(400)}`,
  '/after-a-press': `<button id="g">Open</button><div id="a"></div>${block(400)}<script>g.onclick=()=>{g.textContent='Opened';${get('/api/a', grow('a', 400))}}</script>`,
  // The press asks for another view, which stands elsewhere. That is what was
  // asked for, however long the answer takes.
  '/another-view': `<button id="g">Open</button><div id="a"></div>${block(400)}<script>g.onclick=()=>{${get('/api/a', `history.pushState(0,'','/another-view?open=1');${grow('a', 400)}${get('/api/b', "document.title='Ready'")}`)}}</script>`,
  '/room-kept': `<div style="height:400px"><div id="a"></div></div>${block(400)}<script>${get('/api/a', grow('a', 400))}${get('/api/b', "document.title='Ready'")}</script>`,
  '/picture-with-room': `<img src="/tall.png" alt="A chart" width="300" height="300" style="display:block">${block(400)}`,
  // Nothing is shown until all twelve are there, or three seconds are over. They
  // take four between them, one after the other, and it is not the three seconds
  // of this machine that count.
  '/shows-all-at-once': `<div id="m" style="visibility:hidden"><div id="a"></div>${block(400)}</div><script>let n=12;const show=()=>{m.style.visibility='visible'};setTimeout(show,1200);for(let i=0;i<12;i++)${get("/api/slow?'+i+'", "if(i===11)a.style.height='400px';if(--n===0)show()")}</script>`,
  '/below': `${block(400)}<div id="a"></div><script>${get('/api/a', grow('a', 400))}</script>`,
  '/keeps-asking': `${block(400)}<p id="a">Up to date</p><script>setInterval(()=>fetch('/api/poll'),150)</script>`,
  '/asks-nothing': block(400),
};
const JUMPS = ['/late-list', '/order-a-first', '/order-b-first', '/second-order', '/second-question', '/by-timer', '/late-picture', '/after-a-press'];
const STILL = ['/another-view', '/shows-all-at-once', '/room-kept', '/picture-with-room', '/below', '/keeps-asking', '/asks-nothing'];

let browser: Browser; let server: Server; let base = '';
before(async () => {
  server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname;
    if (path === '/api/slow') { setTimeout(() => { r.writeHead(200, { 'content-type': 'application/json' }); r.end('[]'); }, 350); return; }
    if (path.startsWith('/api')) { r.writeHead(200, { 'content-type': 'application/json' }); r.end('[]'); return; }
    if (path === '/tall.png') { r.writeHead(200, { 'content-type': 'image/png' }); r.end(Buffer.from(PIXEL, 'base64')); return; }
    r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>x</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><body style="margin:0">${PAGES[path] ?? ''}`);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  browser = await chromium.launch();
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });

async function measure(path: string, slowdown: number) {
  const press = ['/after-a-press', '/another-view'].includes(path) ? [{ kind: 'press' as const, name: 'Open', role: 'button' as const, nth: 0 }] : [];
  const state: FlowState = { id: path, place: path, url: base + path + (path === '/another-view' ? '?open=1' : ''), title: '', start: base + path, path: press };
  return holdsStill({ state, seed: 's', open: async () => {
    const c = await browser.newContext({ viewport: { width: 1280, height: 800 } }); const pw = await c.newPage(); const watch = await Watch.attach(c, pw);
    if (slowdown > 1) await (await c.newCDPSession(pw)).send('Emulation.setCPUThrottlingRate', { rate: slowdown });
    return { pw, watch, close: () => c.close() };
  } });
}

describe('a page is measured with its answers held, on a fast machine and a slow one', { concurrency: 3 }, () => {
  for (const path of JUMPS) test(`${path} jumps`, { timeout: 90_000 }, async () => {
    const got = await Promise.all([1, 6].map((s) => measure(path, s)));
    for (const r of got) assert.deepEqual(r.observations.map((o) => [o.kind, o.severity]), [['layout_shift', 'defect']]);
    assert.equal(got[0]!.observations[0]!.measured['shift'], got[1]!.observations[0]!.measured['shift'], 'and by as much on both');
  });
  for (const path of STILL) test(`${path} holds still`, { timeout: 90_000 }, async () => {
    for (const r of await Promise.all([1, 6].map((s) => measure(path, s)))) assert.deepEqual(r, { observations: [], missing: [] });
  });
});

// Starting a container beside the browser cuts off what it was asking for. The
// jump is still there when it is asked again.
test('a request this machine lost is asked again, and one it always loses is said', { timeout: 90_000 }, async () => {
  const state: FlowState = { id: 'a', place: '/late-list', url: `${base}/late-list`, title: '', start: `${base}/late-list`, path: [] };
  const losing = (times: number) => { let lost = 0; return holdsStill({ state, seed: 's', open: async () => {
    const c = await browser.newContext({ viewport: { width: 1280, height: 800 } }); const pw = await c.newPage(); const watch = await Watch.attach(c, pw);
    await c.route('**/api/a', (r) => (lost++ < times ? r.abort('internetdisconnected') : r.fallback()));
    return { pw, watch, close: () => c.close() };
  } }); };
  assert.deepEqual((await losing(2)).observations.map((o) => o.kind), ['layout_shift']);
  await assert.rejects(losing(Infinity), /network of this machine/);
});

// The document stays when a link only changes the address, and so does whatever
// was counted on it. Each page is walked to from the other by its link.
test('in one application, a page is not blamed for how the one before it moved', { timeout: 120_000 }, async () => {
  const late = '<div id=a></div><div style="height:400px;background:#ccc">Read me</div>'; const quiet = '<div style="height:400px;background:#ccc">Read me</div>';
  const app = `<nav><a href="/jumpy">Jumpy</a> <a href="/calm">Calm</a></nav><main></main><script>
    const show=()=>{const j=location.pathname==='/jumpy';document.querySelector('main').innerHTML='<h1>'+(j?'Jumpy':'Calm')+'</h1>'+(j?${JSON.stringify(late)}:${JSON.stringify(quiet)});if(j)fetch('/api/a').then(()=>{const a=document.getElementById('a');if(a)a.style.height='400px'})};
    document.querySelectorAll('a').forEach(l=>l.onclick=e=>{e.preventDefault();history.pushState(0,'',l.href);show()});show()</script>`;
  const at = async (from: string, to: string, slowdown: number) => (await holdsStill({ seed: 's',
    state: { id: to, place: `/${to.toLowerCase()}`, url: `${base}/${to.toLowerCase()}`, title: '', start: `${base}/${from.toLowerCase()}`, path: [{ kind: 'follow', name: to, role: 'link', nth: 0 }], addressed: false },
    open: async () => {
      const c = await browser.newContext({ viewport: { width: 1280, height: 800 } }); const pw = await c.newPage(); const watch = await Watch.attach(c, pw);
      await c.route(/\/(?:jumpy|calm)$/, (r) => r.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,"><body style="margin:0">${app}` }));
      if (slowdown > 1) await (await c.newCDPSession(pw)).send('Emulation.setCPUThrottlingRate', { rate: slowdown });
      return { pw, watch, close: () => c.close() };
    } })).observations.map((o) => [o.kind, new URL(o.url).pathname]);
  for (const slowdown of [1, 6]) {
    assert.deepEqual(await at('Jumpy', 'Calm', slowdown), [], 'only the one before it moves');
    assert.deepEqual(await at('Calm', 'Jumpy', slowdown), [['layout_shift', '/jumpy']], 'and only the second');
  }
});

// The page says what time it has when it starts and when its first answer comes.
// In between the clock is moved on by hand, by the same amount on every machine.
// Were it running by itself, a slower machine would show more, and the page's own
// timers would go off while the answers are still held.
test('the clock of a page stands still while its answers are held', { timeout: 90_000 }, async () => {
  const passed = async (slowdown: number) => {
    const app = createServer((q, r) => {
      if (q.url === '/api/a') { r.writeHead(200, { 'content-type': 'application/json' }); r.end('[]'); return; }
      r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Page</p><script>tell('start', Date.now(), performance.now());setTimeout(() => tell('timer', Date.now(), 0), 700);fetch('/api/a').then(() => tell('answer', Date.now(), performance.now()))</script>`);
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
    const visits: { what: string; page: number; real: number }[][] = [];
    try {
      await holdsStill({ state: { id: 'x', place: '/', url, title: '', start: url, path: [] }, seed: 's', open: async () => {
        const c = await browser.newContext(); const pw = await c.newPage(); const watch = await Watch.attach(c, pw); const said: (typeof visits)[number] = []; visits.push(said);
        await pw.exposeFunction('tell', (what: string, page: number) => { said.push({ what, page, real: Date.now() }); });
        if (slowdown > 1) await (await c.newCDPSession(pw)).send('Emulation.setCPUThrottlingRate', { rate: slowdown });
        return { pw, watch, close: () => c.close() };
      } });
    } finally { app.closeAllConnections(); app.close(); }
    return visits.map((v) => { const [a, b] = ['start', 'answer'].map((w) => v.find((x) => x.what === w)!); return { page: b!.page - a!.page, real: b!.real - a!.real, order: v.map((x) => x.what).slice(0, 2).join() }; });
  };
  const all = [...await passed(1), ...await passed(6)];
  assert.ok(all.length >= 4 && all.every((v) => v.real > 600), `the control: more real time went by. ${JSON.stringify(all)}`);
  assert.ok(all.every((v) => v.page === all[0]!.page && v.page < 600 && v.order === 'start,answer'), JSON.stringify(all));
});
