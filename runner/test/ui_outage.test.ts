import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { limitCalls } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { duringOutage, outageOver } from '../src/ui/outage.ts';
import { probe } from '../src/ui/probe.ts';
import type { FlowState } from '../src/ui/map.ts';

// A server that renders from its database, in three tempers: one that copes,
// one that prints its insides, and one that never comes back.
type Temper = 'copes' | 'leaks' | 'dies' | 'lies' | 'patient';
async function site(temper: Temper) {
  let down = false; let dead = false; const asked: string[] = [];
  const server: Server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname;
    if (q.method === 'POST' && (path === '/break' || path === '/mend')) {
      if (q.headers.authorization !== 'Bearer t') { r.writeHead(401).end('no'); return; }
      asked.push(path); down = path === '/break'; if (down && temper === 'dies') dead = true; r.end('ok'); return;
    }
    const failing = down || dead; const html = (b: string, code = 200) => { r.writeHead(code, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><body>${b}</body></html>`); };
    if (path === '/api/save') { q.resume(); r.writeHead(failing ? 500 : 200).end(); return; }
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
      open: async () => { const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; },
    });
    return { kinds: [...new Set(r.observations.map((o) => o.kind))].sort(), missing: r.missing, asked: s.asked };
  } finally { s.close(); }
};

test('an outage is told apart by how the application takes it', { concurrency: true }, async (t) => {
  await Promise.all(([['copes', []], ['leaks', ['raw_error']], ['dies', ['no_recovery']], ['lies', ['false_success']], ['patient', []]] as const).map(([temper, want]) => t.test(temper, async () => {
    const r = await run(temper);
    // Together, so that a page nobody could watch says why.
    assert.deepEqual({ kinds: r.kinds, missing: r.missing }, { kinds: want, missing: [] });
    assert.deepEqual(r.asked, ['/break', '/mend'], 'what was stopped was started again');
  })));
  await t.test('an outage that was refused is said, not passed', async () => {
    const r = await run('copes', 'wrong');
    assert.deepEqual(r.kinds, []); assert.match(r.missing.join(), /was not stopped/);
  });
});
