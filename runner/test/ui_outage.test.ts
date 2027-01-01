import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { duringOutage, outageOver } from '../src/ui/outage.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { probe } from '../src/ui/probe.ts';
import type { FlowState } from '../src/ui/map.ts';
import { watchedWindow } from './fixtures/window.ts';

// A server that renders from its database, in three tempers: one that copes,
// one that prints its insides, and one that never comes back.
type Temper = 'copes' | 'leaks' | 'dies' | 'lies' | 'patient' | 'stays away' | 'slow back' | 'hangs back' | 'listens' | 'slow before' | 'one address' | 'asked twice' | 'other number' | 'signs in' | 'blank';
async function site(temper: Temper) {
  let down = false; let dead = false; let back = false; let nth = 0; const asked: string[] = [];
  const server: Server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname;
    if (q.method === 'POST' && (path === '/break' || path === '/mend')) {
      if (q.headers.authorization !== 'Bearer t') { r.writeHead(401).end('no'); return; }
      asked.push(path); if (path === '/mend' && temper === 'stays away') { r.writeHead(500).end('fault: starting db again: the port is taken'); return; }
      down = path === '/break'; back = !down; if (down && temper === 'dies') dead = true; r.end('ok'); return;
    }
    const failing = down || dead; const html = (b: string, code = 200) => { r.writeHead(code, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><body>${b}</body></html>`); };
    // It asks to sign in when the server cannot say who is there, and is empty on the way.
    if (path === '/login') { html(`<main id="o"></main><script>setTimeout(()=>{o.innerHTML='<label>Username <input name="u"></label><label>Password <input type="password" name="p"></label><button>Login</button>'},4_000)</script>`); return; }
    if (temper === 'signs in' || temper === 'blank') {
      if (path === '/api/me') { r.writeHead(failing ? 500 : 200).end('{}'); return; }
      html(`<main id="o">Loading</main><script>fetch('/api/me').then((r)=>{if(r.ok)o.innerHTML='<h1>Orders</h1><p>You have 3 orders on the way to you this week, and 2 that arrived.</p><p>The last one was sent on Monday, from the shop in the high street.</p>';else{o.textContent='';${temper === 'blank' ? '' : "location.href='/login'"}}})</script>`); return;
    }
    if (path === '/api/save') { q.resume(); r.writeHead(failing ? 500 : 200).end(); return; }
    // Its first answer is slow, or it asks one address for everything, once for
    // news and once for the orders, or twice for the same. After the outage the
    // answer that people wait for never comes, and nothing says so.
    if (temper === 'slow before' || temper === 'one address' || temper === 'asked twice' || temper === 'other number') {
      if (path === '/api/me' || path === '/graphql') {
        let body = ''; q.on('data', (c) => { body += c; }); q.on('end', () => { if (temper === 'other number' ? (body === 'item 1') !== back : body === 'alike' ? nth++ % 2 === 0 || back : body.startsWith('news') ? !back : back) return; setTimeout(() => r.writeHead(failing ? 500 : 200).end('{}'), temper === 'slow before' && !failing ? 9_000 : 0); }); return;
      }
      const ask = temper === 'slow before' ? "fetch('/api/me')" : temper === 'other number' ? "fetch('/graphql',{method:'POST',body:'item 1'});fetch('/graphql',{method:'POST',body:'item 2'})" : temper === 'asked twice' ? "const g=()=>fetch('/graphql',{method:'POST',body:'alike'});g();g()" : "fetch('/graphql',{method:'POST',body:'news '+Date.now()});fetch('/graphql',{method:'POST',body:'orders '+Date.now()})";
      html(`<h1>Orders</h1><p id="o"></p><script>${ask}.then(a=>{o.textContent=a.ok?'You have 3 orders on the way to you this week.':'Something went wrong on our side. Try again in a minute.'})</script>`); return;
    }
    if (temper === 'slow back' || temper === 'hangs back' || temper === 'listens') {
      if (path === '/events') return; // held until there is news
      if (path === '/api/me') { if (back && temper === 'hangs back') return; setTimeout(() => r.writeHead(failing ? 500 : 200).end('{}'), back && temper === 'slow back' ? 6_500 : 0); return; }
      html(`<main id="o"><h1>Orders</h1><p>Loading your orders</p></main><script>fetch('/api/me').then(a=>{o.innerHTML=a.ok?'<h1>Orders</h1><p>You have 3 orders on the way to you this week.</p>':'<h1>Orders</h1><p>Something went wrong on our side. Try again in a minute.</p>'});${temper === 'listens' ? "fetch('/events',{method:'POST',body:'since '+Date.now()}).then(a=>a.text())" : ''}</script>`); return;
    }
    // Its script comes late, as on a slow machine, and then waits a while itself.
    if (temper === 'patient') {
      if (path === '/late.js') { setTimeout(() => { r.writeHead(200, { 'content-type': 'text/javascript' }); r.end("const t=setTimeout(()=>{o.textContent='Something went wrong on our side. Try again in a minute.'},1500);fetch('/api/me').then(()=>{clearTimeout(t);o.innerHTML='<h1>Orders</h1><p>You have 3 orders on the way to you this week.</p>'})"); }, 2_500); return; }
      if (path === '/api/me') { if (!failing) r.end('{}'); return; }
      html('<main id="o"></main><script src="/late.js"></script>'); return;
    }
    if (!failing || (temper === 'lies' && path === '/')) { html(`<h1>Orders</h1><p>You have 3 orders on the way to you this week.</p><form id="f"><label>Full name <input name="n"></label><button>Save name</button></form><p id="o"></p><script>f.onsubmit=async e=>{e.preventDefault();const r=await fetch('/api/save',{method:'POST'});o.textContent=${temper === 'lies' ? "'Name saved.'" : "r.ok?'Name saved.':'We could not save that. Try again.'"}}</script>`); return; }
    if (temper === 'leaks') html('<pre style="all:unset">error: connect ECONNREFUSED 10.0.0.4:5432</pre><p>at Pool.connect (/srv/app/db.js:12:9)</p>', 500);
    else html('<h1>Orders</h1><p>Something went wrong on our side. Try again in a minute.</p>', 500);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, asked, close: () => { server.closeAllConnections(); server.close(); } };
}
let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const run = async (temper: Temper, token = 't') => {
  const s = await site(temper);
  try {
    const state: FlowState = { id: 'a', place: '/', url: `${s.url}/`, title: '', path: [], start: `${s.url}/` };
    const r = await duringOutage({
      outage: outageOver({ url: s.url, token }), states: [state], seed: 's', waitMs: 3_000, recoverMs: 4_000, readText: (pw) => probe(pw, { touch: false }),
      open: () => watchedWindow(browser),
    });
    return { kinds: [...new Set(r.observations.map((o) => o.kind))].sort(), missing: r.missing.map((m) => m.replaceAll(s.url, '')), asked: s.asked, unjudged: r.unjudged, stillGone: r.stillGone };
  } finally { s.close(); }
};

// Opening all fourteen tabs at once can exhaust the browser's opening time on Windows.
test('an outage is told apart by how the application takes it', { concurrency: 4 }, async (t) => {
  await Promise.all(([['copes', []], ['leaks', ['raw_error']], ['dies', ['no_recovery']], ['lies', ['false_success']], ['patient', []], ['slow back', []], ['hangs back', ['no_recovery']], ['listens', []], ['slow before', ['no_recovery']], ['one address', ['no_recovery']], ['asked twice', ['no_recovery']], ['other number', ['no_recovery']], ['blank', ['blank_page']], ['signs in', ['silent_failure']]] as const).map(([temper, want]) => t.test(temper, async () => {
    const r = await run(temper);
    // Together, so that a page nobody could watch says why.
    assert.deepEqual({ kinds: r.kinds, missing: r.missing }, { kinds: want, missing: temper === 'listens' ? ['POST /events on / had no answer after the database came back. A request like it had none before either, so it was taken for one that waits for news.'] : [] });
    assert.deepEqual(r.asked, ['/break', '/mend'], 'what was stopped was started again');
  })));
  await t.test('a database that could not be started again is not held against the pages', async () => {
    const gone = await run('stays away');
    assert.deepEqual(gone.kinds, []);
    assert.deepEqual(gone.asked, ['/break', '/mend']);
    assert.match(gone.stillGone ?? '', /the port is taken/);
    assert.match(gone.unjudged ?? '', /could not be started again \(.*the port is taken.*whether the pages come back is not known/);
    const dies = await run('dies');
    assert.deepEqual([dies.kinds, dies.unjudged, dies.stillGone], [['no_recovery'], undefined, undefined], 'one that came back is');
  });
  await t.test('an outage that was refused is said, not passed', async () => {
    const r = await run('copes', 'wrong');
    assert.deepEqual(r.kinds, []); assert.match(r.missing.join(), /was not stopped/);
  });
});

// On a machine that is busy a page sometimes had not loaded when its time was over. It had
// asked for nothing by then, and that was read as a page that does not need the database.
test('a page that did not load during the outage is looked at again, and never taken for one that noticed nothing', { concurrency: true, timeout: 240_000 }, async () => {
  const go = async (stuck: number, reads = true) => {
    let down = false; let opened = 0;
    const app = createServer((q, r) => {
      if (q.method === 'POST') { down = q.url === '/break'; r.end('ok'); return; }
      if (q.url === '/data') { r.writeHead(down ? 500 : 200).end('3'); return; }
      r.writeHead(200, { 'content-type': 'text/html' }).end(`<!doctype html><h1>Orders</h1><p id="o">You have orders.</p>${reads ? '<script>fetch("/data").then(async (r)=>{o.textContent=r.ok?"You have "+await r.text()+" orders.":"You have 0 orders."})</script>' : ''}`);
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
    try {
      const r = await duringOutage({
        outage: outageOver({ url, token: 't' }), states: [{ id: 'a', place: '/', url: `${url}/`, title: '', path: [], start: `${url}/` }], seed: 's', waitMs: 3_000, recoverMs: 4_000,
        open: async () => {
          const p = await watchedWindow(browser);
          if (down && opened++ < stuck) p.pw.goto = (_, how) => new Promise((_ok, no) => setTimeout(() => no(new Error('Timeout')), how?.timeout));
          return p;
        },
      });
      return { opened, kinds: [...new Set(r.observations.map((x) => x.kind))], missing: r.missing.map((m) => m.replaceAll(url, '')), unjudged: r.unjudged?.replaceAll(url, '') };
    } finally { app.closeAllConnections(); app.close(); }
  };
  const [well, once, never, quiet] = await Promise.all([go(0), go(1), go(Infinity), go(0, false)]);
  assert.ok(well.kinds.length > 0, 'the control has to find it'); assert.equal(well.opened, 1);
  assert.deepEqual({ ...once, opened: 1 }, well, 'the second look finds what the first would have');
  assert.deepEqual(never.kinds, []); assert.deepEqual(never.missing, ['Did not finish watching / during the outage: the page did not answer within 20 seconds (loading the page)']);
  assert.match(never.unjudged ?? '', /what people see then is not known/);
  assert.deepEqual(quiet, { opened: 1, kinds: [], missing: ['No page noticed the database stopping. Either none of them reads it, or what they show was cached.'], unjudged: undefined }, 'a page that loaded and asked for nothing is still said to have noticed nothing');
});

test('nothing is judged after a database that could not be started again', { timeout: 240_000 }, async () => {
  const seen = async (returns: boolean) => {
    let down = false; let left = 0;
    const app = createServer((q, r) => {
      const at = q.url ?? '';
      if (at === '/break') { down = true; r.end('ok'); return; }
      if (at === '/mend') { if (returns) down = false; r.writeHead(returns ? 200 : 500).end('fault: starting db again: the port is taken'); return; }
      if (at === '/logout') { left++; r.writeHead(204).end(); return; }
      if (at === '/data') { r.writeHead(down ? 500 : 200, { 'content-type': 'text/plain' }); r.end(down ? '' : '3'); return; }
      r.writeHead(at === '/' ? 200 : 404, { 'content-type': 'text/html' });
      r.end('<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"><title>Orders</title></head><body style="font:16px sans-serif"><h1>Orders</h1><p id="o">Loading</p><button id="b" type="button" style="font:16px sans-serif;padding:12px">Sign out</button><script>b.onclick=()=>fetch("/logout",{method:"POST"}).then(()=>{document.body.innerHTML="<h1>You are signed out</h1>"});fetch("/data").then(async a=>{o.textContent=a.ok?`You have ${await a.text()} orders on the way.`:"Something went wrong on our side. Try again in a minute."})</script></body></html>');
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok)); const url = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
    try {
      const r = await inspectUI({ baseURL: url, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxMs: 100_000, outage: { url, token: 't' } } });
      return { verdict: r.verdict, left: left > 0, kinds: r.findings.filter((f) => f.kind === 'no_recovery').map((f) => f.kind), detail: r.detail, missing: r.missing.filter((m) => /signing out/.test(m)) };
    } finally { app.closeAllConnections(); app.close(); }
  };
  const [back, away] = await Promise.all([seen(true), seen(false)]);
  assert.equal(back.left, true, `the control signs out at the end: ${JSON.stringify(back)}`);
  assert.deepEqual(back.missing, []);
  assert.deepEqual(away.kinds, []);
  assert.equal(away.left, false);
  assert.deepEqual(away.missing, ['Did not check signing out, because the database could not be started again.']);
  assert.match(away.detail, /could not be started again \(.*the port is taken/);
  assert.equal(away.verdict, 'blocked', away.detail);
});
