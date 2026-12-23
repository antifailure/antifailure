import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { Watch } from '../src/ui/watch.ts';
import { mapFlows, type FlowMap, type FlowState, type Transition } from '../src/ui/map.ts';
import { changedStates, endlessWalks, everyWalk, takeWalks, walkName } from '../src/ui/walks.ts';

const state = (id: string): FlowState => ({ id, place: `/${id}`, url: `http://x/${id}`, title: id, path: [], start: 'http://x/a' });
const go = (from: string, to: string, more: Partial<Transition> = {}): Transition => ({ from, to, action: { kind: 'follow', name: to, nth: 0 }, result: 'moved', ...more });
const graph = (states: string[], transitions: Transition[]): FlowMap => ({ states: states.map(state), transitions, flows: [], unreached: [], refused: [], missing: [] });
const loop = graph(['a', 'b', 'c'], [go('a', 'b'), go('b', 'a'), go('b', 'c'), go('c', 'a')]);
const first = <T>(g: Generator<T>, n: number): T[] => { const out: T[] = []; for (const x of g) { out.push(x); if (out.length === n) break; } return out; };

test('every walk has its turn, none comes twice, and there is always another', () => {
  // All walks of up to four steps, worked out separately from the generator.
  const names = new Set<string>();
  const edges: Record<string, string[]> = { a: ['b'], b: ['a', 'c'], c: ['a'] };
  const extend = (path: string[], trail: string[], back: string | undefined): void => {
    if (path.length > 0) names.add(`/a > ${path.join(' > ')}`);
    if (path.length === 4) return;
    const at = trail.at(-1)!;
    for (const to of edges[at]!) extend([...path, to], [...trail, to], at);
    if (back) extend([...path, 'Back'], [...trail, back], undefined);
  };
  extend([], ['a'], undefined);
  const got = first(endlessWalks(loop, ['/a'], 's'), 3000).map(walkName);
  assert.equal(got.length, 3000);
  assert.equal(new Set(got).size, 3000);
  for (const n of names) assert.ok(got.includes(n), n);
  assert.deepEqual(first(endlessWalks(loop, ['/a'], 's'), 200).map(walkName), got.slice(0, 200), 'the same seed walks the same way');
  assert.notDeepEqual(first(endlessWalks(loop, ['/a'], 't'), 200).map(walkName), got.slice(0, 200));
  assert.equal(first(everyWalk(loop, ['/a']), 5000).length, 5000);
});

test('the walks begin at the change', () => {
  assert.deepEqual(changedStates(loop, ['/b']).map((s) => s.id), ['b']);
  assert.ok(first(endlessWalks(loop, ['/b'], 's'), 50).every((w) => w.from.id === 'b'));
  assert.deepEqual(changedStates(loop, []).map((s) => s.id), ['a'], 'with nothing named it begins at the start');
});

test('a place that reads what the change writes is visited sooner', () => {
  const ways = ['p', 'q', 'r', 's', 't', 'u'];
  const joined = (reads: boolean) => graph(['a', 'h', ...ways], [go('a', 'h', { writes: ['orders'] }), go('h', 'a'), ...ways.map((w) => go('h', w, w === 'u' && reads ? { reads: ['orders'] } : {})), ...ways.map((w) => go(w, 'h'))]);
  const count = (reads: boolean) => first(endlessWalks(joined(reads), ['/a'], 's'), 120).filter((w) => w.steps.some((t) => t.to === 'u')).length;
  assert.ok(count(true) > count(false), `${count(true)} against ${count(false)}`);
});

let browser: Browser; let server: Server; let url = '';
before(async () => {
  const html = (b: string) => `<!doctype html><html lang="en"><body>${b}</body></html>`;
  // Inviting works. Orders works. Orders after an invite does not, because the
  // invite leaves something behind that Orders does not expect. fixed=1 is the twin.
  server = createServer((q, r) => {
    const u = new URL(q.url!, 'http://x'); const fixed = u.pathname.startsWith('/fixed'); const p = u.pathname.replace('/fixed', '') || '/'; const b = fixed ? '/fixed' : '';
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end(p === '/team' ? html(`<h1>Team</h1><button id="i" onclick="localStorage.invited='${fixed ? '[]' : 'yes'}';o.textContent='Invited.'">Invite</button><p id="o"></p><a href="${b}/">Home</a>`)
      : p === '/orders' ? html(`<h1>Orders</h1><p id="o"></p><a href="${b}/">Home</a><script>o.textContent=JSON.parse(localStorage.invited||'[]').length+' orders'</script>`)
        : html(`<h1>Home</h1><a href="${b}/team">Team</a> <a href="${b}/orders">Orders</a>`));
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  url = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  browser = await chromium.launch();
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });

test('a change that works and breaks something three steps away', async () => {
  const open = async () => { const c = await browser.newContext(); const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
  const run = async (base: string) => {
    const map = await mapFlows({ open, starts: [`${url}${base}/`], seed: 's' });
    return takeWalks({ open, map, changed: [`${base}/team`], seed: 's', known: new Set(), maxMs: 100_000, maxWalks: 24 });
  };
  const [bad, good] = await Promise.all([run(''), run('/fixed')]);
  const hit = bad.observations.find((f) => f.kind === 'uncaught_error');
  assert.ok(hit, JSON.stringify(bad));
  assert.match(String(hit.measured['walk']), /^\/team > Invite > .*Orders$/);
  assert.deepEqual(good.observations, []);
  assert.equal(good.walks, 24); assert.equal(good.ended, 'budget');
  assert.ok(good.unseen > 0 && good.unseen <= 1);
});

// On a busy machine a page stands still for a while after a press. This one has
// a sentence about a failure on it, so read as the page the link led to it looks
// like one that broke.
test('a page that had not gone yet is not read as the one it led to', { timeout: 120_000 }, async () => {
  let slow = false;
  const app = createServer((q, r) => {
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end(`<!doctype html><html lang="en"><body>${q.url === '/team' ? '<h1>Team</h1><p>Three people</p>' : `<h1>Home</h1><p>Something went wrong with your order last week. It is on its way now.</p><a href="/team">Team</a>${slow ? '<script>document.querySelector("a").onclick = (e) => { e.preventDefault(); setTimeout(() => { location.href = "/team"; }, 5_000); }</script>' : ''}`}</body></html>`);
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const open = async () => { const c = await browser.newContext(); const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
    const start = `http://127.0.0.1:${(app.address() as { port: number }).port}/`;
    const map = await mapFlows({ open, starts: [start], seed: 's' }); assert.ok(map.states.some((s) => s.place === '/team'));
    slow = true; const got = await takeWalks({ open, map, changed: [], seed: 's', known: new Set(), maxMs: 60_000, maxWalks: 2 });
    assert.deepEqual(got.observations, []); assert.match(got.missing.join(), /could not be finished the first time and could the second/, 'the control: it was too slow the first time');
  } finally { app.closeAllConnections(); app.close(); }
});
