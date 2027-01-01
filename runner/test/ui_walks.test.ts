import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { Watch } from '../src/ui/watch.ts';
import { mapFlows, type FlowMap, type FlowState, type Transition } from '../src/ui/map.ts';
import { answerWithin, limitCalls } from '../src/ui/limit.ts';
import { changedStates, endlessWalks, everyWalk, takeWalks, walkName } from '../src/ui/walks.ts';
import { windowOf } from './fixtures/window.ts';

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
// Opened with the limits the inspection has. Without them a page that never answers
// holds this file, and with it the whole job on Windows, until somebody cancels it.
const open = async () => { const { c, pw } = await windowOf(browser); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => answerWithin('closing', 30_000, c.close()) }; };
const LONG = { timeout: 300_000 };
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
after(async () => { await answerWithin('closing the browser', 60_000, browser.close()); server.closeAllConnections(); server.close(); });

// Everybody walks with the same account. Once one of them has turned the timer on, the
// button is gone for the rest, on a page that also lists a run that failed last week.
// What the page says late, it says when told to: after the walk has read what stood there
// before its last step. On a clock a slow machine read it too late, and it was old.
test('a button that did its work earlier is not broken because the page lists an old failure', LONG, async () => {
  const run = async (later: string) => {
    let on = false;
    const app = createServer((q, r) => {
      if (q.url === '/api/on') { on = true; r.end('{}'); return; }
      const late = `<script>window.late=()=>{o.textContent='${later}'}</script>`;
      r.writeHead(200, { 'content-type': 'text/html' });
      r.end(`<!doctype html><html lang="en"><body>${q.url === '/alerts' ? `<h1>Alerts</h1><p>Monday: the run failed.</p><p id="o"></p>${on ? `<button>Turn off</button>${later ? late : ''}` : `<button onclick="fetch('/api/on').then(()=>location.reload())">Turn on</button>`}` : '<h1>Home</h1><a href="/alerts">Alerts</a>'}</body></html>`);
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
    try {
      const map = await mapFlows({ open, starts: [`http://127.0.0.1:${(app.address() as { port: number }).port}/`], seed: 's' });
      const t = map.transitions.find((x) => x.action.name === 'Turn on')!; assert.ok(on && t?.to, 'the control: the map turned it on');
      const told = async () => {
        const w = await open(); const [did, read] = [w.watch.did.bind(w.watch), w.pw.evaluate.bind(w.pw) as (f: () => unknown) => Promise<unknown>]; let due = false;
        w.watch.did = (action: string) => { did(action); due = true; };
        w.pw.evaluate = (async (f: () => unknown) => { const got = await read(f); if (due) { due = false; await read(() => (window as unknown as { late?: () => void }).late?.()); } return got; }) as typeof w.pw.evaluate;
        return w;
      };
      const r = await takeWalks({ open: told, map: { ...map, transitions: [t] }, changed: ['/alerts'], seed: 's', known: new Set(), maxMs: 60_000, maxWalks: 1 });
      assert.equal(r.walks, 1, 'the control: the walk was taken');
      return r.observations.map((f) => `${f.kind} ${f.control ?? ''}`);
    } finally { app.closeAllConnections(); app.close(); }
  };
  assert.deepEqual(await run(''), []);
  assert.deepEqual(await run('Somebody changed this timer after you opened it. Your changes are not saved.'), [], 'the page noticed the other one, as it should');
  assert.deepEqual(await run('Something went wrong.'), ['breaks_after Turn on'], 'a failure that is new is still one');
});

test('a change that works and breaks something three steps away', LONG, async () => {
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

// A list where one row failed long ago, and a link on it that leads to another page.
// Once the map is made, the link does what the case says instead.
for (const [what, press, times, found, again] of [
  ['did nothing, beside a failure that was there before', '', Infinity, 0, false],
  ['failed once and led there the second time', "said.textContent='Could not open it.'", 1, 0, true],
  ['fails every time', "said.textContent='Could not open it.'", Infinity, 1, false],
] as const) {
  test(`a link that ${what} is ${found ? '' : 'not '}reported`, LONG, async () => {
    let left = 0;
    const app = createServer((q, r) => {
      r.writeHead(200, { 'content-type': 'text/html' });
      const page = (b: string) => r.end(`<!doctype html><html lang="en"><body>${b}</body></html>`);
      if (q.url === '/list') page(`<h1>List</h1><p>Run 3: could not finish</p><a href="/load"${left-- > 0 ? ` onclick="event.preventDefault();${press}"` : ''}>Load</a><p id="said"></p>`);
      else page(q.url === '/load' ? '<h1>Load</h1><p>All good</p>' : '<h1>Home</h1><a href="/list">List</a>');
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
    const at = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
    try {
      const map = await mapFlows({ open, starts: [`${at}/`], seed: 's' });
      left = times;
      const r = await takeWalks({ open, map, changed: ['/list'], seed: 's', known: new Set(), maxMs: 60_000, maxWalks: 1 });
      assert.equal(r.walks, 1); assert.ok(left < times || times === Infinity, 'the link was never pressed in that state');
      assert.equal(r.observations.filter((f) => f.kind === 'breaks_after').length, found, JSON.stringify(r));
      assert.equal(/could the second/.test(r.missing.join()), again, r.missing.join());
      assert.doesNotMatch(r.missing.join(), /could not be followed/);
    } finally { app.closeAllConnections(); app.close(); }
  });
}

// The map can be wrong about a link: it looked before a slow page had changed. The page
// it leads to says "failed" in its list, as one of runs does.
for (const [what, said, runs, found] of [
  ['the map saw leading nowhere arrives at its own page', 'list', '<h1>Runs</h1><p>Run 3 failed</p>', 0],
  ['the map saw leading nowhere arrives at an empty page', 'list', '', 1],
  ['is passed on to another page stays on its own with a failure', 'all', '<h1>Runs</h1><p>Could not load the runs</p>', 1],
] as const) {
  test(`a link that ${what} is ${found ? '' : 'not '}reported`, LONG, async () => {
    let broken = false;
    const app = createServer((q, r) => {
      if (q.url === '/runs' && !broken) { r.writeHead(302, { location: '/all' }); r.end(); return; }
      r.writeHead(200, { 'content-type': 'text/html' });
      r.end(`<!doctype html><html lang="en"><body>${q.url === '/runs' ? runs : q.url === '/all' ? '<h1>All</h1><p>Two runs</p>' : q.url === '/list' ? '<h1>List</h1><a href="/runs">Runs</a>' : '<h1>Home</h1><a href="/list">List</a>'}</body></html>`);
    });
    await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
    const at = `http://127.0.0.1:${(app.address() as { port: number }).port}`;
    try {
      const map = await mapFlows({ open, starts: [`${at}/`], seed: 's' });
      const list = map.states.find((s) => s.place === '/list')!; const to = map.states.find((s) => s.place === `/${said}`)!;
      const t = map.transitions.find((x) => x.from === list.id && x.action.name === 'Runs')!;
      assert.equal(map.states.find((s) => s.id === t.to)?.place, '/all', 'the link was not seen passing on');
      broken = true;
      const r = await takeWalks({ open, map: { ...map, transitions: map.transitions.map((x) => (x === t ? { ...x, to: to.id } : x)) }, changed: ['/list'], seed: 's', known: new Set(), maxMs: 60_000, maxWalks: 1 });
      assert.equal(r.walks, 1); assert.doesNotMatch(r.missing.join(), /could not be followed/);
      assert.deepEqual(r.observations.filter((f) => f.kind === 'breaks_after').map((f) => f.control), found ? ['Runs'] : [], JSON.stringify(r));
    } finally { app.closeAllConnections(); app.close(); }
  });
}
