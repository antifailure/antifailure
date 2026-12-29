import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser, type Page } from 'playwright';
import { limitCalls } from '../src/ui/limit.ts';
import { heldBack, Watch } from '../src/ui/watch.ts';
import { sweep } from '../src/ui/sweep.ts';

let browser: Browser; let server: Server; let base = '';
const ASKS: Record<string, string> = {
  '/steady': `setInterval(()=>fetch('/api/feed?t='+Date.now()),150)`,
  '/loop': `const go=()=>fetch('/api/feed').then(go);go()`,
  '/every-second': `setInterval(()=>fetch('/api/feed'),1000)`,
  '/a-burst': `for(let i=0;i<8;i++)fetch('/api/row/'+i%2)`,
  '/late': `setTimeout(()=>{throw new Error('later on')},300)`,
};
before(async () => {
  server = createServer((q, r) => { const path = new URL(q.url!, 'http://x').pathname; r.writeHead(200, { 'content-type': path.startsWith('/api') ? 'application/json' : 'text/html' }); r.end(path.startsWith('/api') ? '[]' : `<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Activity</p><script>${ASKS[path] ?? ''}</script>`); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
  browser = await chromium.launch();
});
after(async () => { await browser.close(); server.closeAllConnections(); server.close(); });

// rounds is how often it waited, not for how long: a machine that stands still for
// some seconds makes a round longer and adds none.
async function heard(path: string): Promise<{ first: string[]; all: string[]; rounds: number }> {
  const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
  try {
    limitCalls(pw); await pw.goto(base + path); await pw.waitForTimeout(600);
    const first = (await w.take()).observations.map((o) => o.kind);
    let rounds = 0; const wait = pw.waitForTimeout.bind(pw); pw.waitForTimeout = (ms) => { rounds++; return wait(ms); };
    await w.listen();
    return { first, all: [...first, ...(await w.take()).observations.map((o) => o.kind)], rounds };
  } finally { await c.close(); }
}

// Asked at once, a steady poll has not yet asked often enough to be told from a
// page that is loading. The first reading has to be empty for this to mean much.
test('a steady poll is counted although it takes a while to show', async () => {
  const r = await heard('/steady');
  assert.deepEqual(r.first, []);
  assert.deepEqual(r.all, ['request_storm']);
});
test('a request that starts the next one', async () => assert.deepEqual((await heard('/loop')).all, ['request_storm']));
test('a poll every second, and a burst that ends, are neither', async () => {
  const [poll, burst] = await Promise.all([heard('/every-second'), heard('/a-burst')]);
  assert.deepEqual([poll.all, burst.all], [[], []]);
  // A burst is over a second and a half after it, which is eight rounds. Sixteen is all there are.
  assert.ok(burst.rounds < 10, `a burst that has ended was waited on for ${burst.rounds} rounds`);
});
test('a page that asks nothing costs no time', async () => assert.equal((await heard('/quiet')).rounds, 0));

// A browser drops what it is loading when the network of its own machine
// changes, which a container that starts next door is enough for. On a harmless
// change that was one finding, for one visitor of twelve, and it stopped a merge.
test('a file this machine lost is not a finding, nor is what the page did without it, and a file the server cut off is', { timeout: 60_000 }, async () => {
  const visit = async (how: 'connectionreset' | 'internetdisconnected') => {
    const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw);
    let lose = true;
    const kinds = async () => { const r = await w.take(); return { kinds: r.observations.map((o) => o.kind).sort(), missing: r.missing }; };
    try {
      await c.route('**/shop', (r) => r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Shop</p><script src="/app.js"></script><script>fetch("/api/broken");start()</script>' }));
      await c.route('**/api/broken', (r) => r.fulfill({ status: 500, body: '' }));
      await c.route('**/app.js', (r) => (lose ? r.abort(how) : r.fulfill({ contentType: 'text/javascript', body: '' })));
      await pw.goto(`${base}/shop`); await pw.waitForTimeout(300); const first = await kinds();
      await pw.evaluate(() => { setTimeout(() => { throw new Error('still without its file'); }, 0); }); await pw.waitForTimeout(200); const still = await kinds();
      lose = false; await pw.goto(`${base}/shop`); await pw.waitForTimeout(300);
      return { first, still, next: await kinds() };
    } finally { await c.close(); }
  };
  const machine = await visit('internetdisconnected');
  assert.deepEqual(machine.first.kinds, ['server_error'], 'the server answered 500 all the same');
  assert.deepEqual(machine.first.missing, ['The network of this machine changed while a page was loading, so what broke on that visit was not judged: /shop lost its script /app.js.']);
  assert.deepEqual(machine.still, { kinds: [], missing: [] }, 'said once, and the page is still without its file');
  assert.deepEqual(machine.next, { kinds: ['uncaught_error'], missing: [] }, 'the next load has its file and is judged');
  assert.deepEqual((await visit('connectionreset')).first.kinds, ['script_failed', 'server_error', 'uncaught_error']);
});

test('nor is what a page did without an answer that this machine lost, and without one the server cut off it is', { timeout: 60_000 }, async () => {
  const visit = async (how: 'connectionreset' | 'internetdisconnected') => {
    const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw);
    try {
      await c.route('**/shop', (r) => r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Shop</p><script>fetch("/api/cart");fetch("/api/cart")</script>' }));
      await c.route('**/api/cart', (r) => r.abort(how));
      await pw.goto(`${base}/shop`); await pw.waitForTimeout(400); const r = await w.take();
      return [r.observations.map((o) => o.kind).sort(), r.missing];
    } finally { await c.close(); }
  };
  assert.deepEqual(await visit('internetdisconnected'), [[], ['The network of this machine changed while a page was loading, so what broke on that visit was not judged: /shop lost its request /api/cart.']]);
  // Both requests are lost in one line of the page, at two places, and each is an error of its own.
  assert.deepEqual(await visit('connectionreset'), [['server_error', 'uncaught_error', 'uncaught_error'], []]);
});

// A handler that dies takes its connection along. The page is told of no status, and nothing
// was said of it.
test('a server that closes the connection without an answer is a server error', { timeout: 60_000 }, async () => {
  let asked = 0;
  const shop = createServer((q, r) => {
    const at = new URL(q.url!, 'http://x').pathname;
    if (at === '/api/order' || at === '/orders') { asked++; q.socket.destroy(); return; }
    // Answered, and then cut off in the middle of what it was saying.
    if (at === '/api/feed') { r.writeHead(200, { 'content-type': 'text/plain', 'content-length': '900' }); r.write('one'); setTimeout(() => q.socket.resetAndDestroy(), 100); return; }
    r.writeHead(200, { 'content-type': 'text/html' }); r.end('<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Shop</p>');
  });
  await new Promise<void>((ok) => shop.listen(0, '127.0.0.1', ok));
  const at = `http://127.0.0.1:${(shop.address() as { port: number }).port}`;
  const c = await browser.newContext(); const pw = await c.newPage(); const w = await Watch.attach(c, pw);
  const ask = (path: string, method = 'GET') => pw.evaluate(([path, method]) => fetch(path!, { method: method! }).then((r) => r.text()).then(() => 'answered', () => 'failed'), [path, method]);
  const said = async () => (await w.take()).observations.map((o) => [o.kind, o.severity, new URL(o.url).pathname, o.control, o.measured['cut']]);
  try {
    await pw.goto(at); w.did('pressing "Order"');
    assert.equal(await ask('/api/order', 'POST'), 'failed');
    const [order] = (await w.take()).observations;
    assert.deepEqual([order?.kind, order?.severity, order?.url, order?.control], ['server_error', 'defect', `${at}/`, 'POST /api/order']);
    assert.equal(order?.detail, 'POST /api/order was cut off without an answer while pressing "Order", with nothing made to fail on purpose.');
    await pw.goto(`${at}/orders`).catch(() => undefined);
    // The browser's own error page still has to come, and would interrupt the next one.
    while (!pw.url().startsWith('chrome-error:')) await pw.waitForTimeout(50);
    assert.deepEqual(await said(), [['server_error', 'defect', '/orders', 'GET /orders', 1]]);
    assert.ok(asked >= 2);

    // What is no answer of the server's: ours, this machine's, and a page that moved on.
    await pw.goto(at); w.injecting = true; assert.equal(await ask('/api/order', 'PUT'), 'failed'); w.injecting = false;
    await pw.route('**/api/owned', async (r) => { w.owns(r.request()); await r.abort('connectionreset'); }); assert.equal(await ask('/api/owned'), 'failed');
    for (const how of ['internetdisconnected', 'aborted', 'timedout', 'connectionrefused'] as const) { await pw.route(`**/api/${how}`, (r) => r.abort(how)); assert.equal(await ask(`/api/${how}`), 'failed'); }
    await pw.route('http://elsewhere.test/**', (r) => r.abort('connectionreset')); assert.equal(await ask('http://elsewhere.test/api'), 'failed');
    assert.equal(await ask('/api/feed'), 'failed', 'an answer that was begun is another matter');
    assert.deepEqual(await said(), []);
  } finally { await c.close(); shop.closeAllConnections(); shop.close(); }
});

test('one message thrown in two places is two errors, and in one place it is one', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw);
  const script = 'function first(){throw new Error("no such row")}\nfunction second(){throw new Error("no such row")}\nfor (const f of [first, first, second]) setTimeout(f, 10);';
  try {
    await c.route('**/*', (r) => (r.request().url().endsWith('.js') ? r.fulfill({ contentType: 'text/javascript', body: script }) : r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Page</p><script src="/rows-BxYqWzKp.js"></script>' })));
    await pw.goto(base); await pw.waitForTimeout(400); const got = (await w.take()).observations;
    assert.deepEqual(got.map((o) => [o.kind, o.control, /at (\w+) /.exec(o.detail)?.[1]]), [['uncaught_error', 'no such row', 'first'], ['uncaught_error', 'no such row', 'second']]);
  } finally { await c.close(); }
});

test('one page asking, then another, is not one page asking too much', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw);
  try {
    await c.route('**/*', (r) => (r.request().url().includes('/api') ? r.fulfill({ contentType: 'application/json', body: '[]' }) : r.fulfill({ contentType: 'text/html', body: "<!doctype html><title>x</title><link rel=\"icon\" href=\"data:,\"><script>for(let i=0;i<10;i++)fetch('/api/feed?'+i)</script>" })));
    for (const at of ['/a', '/b']) { await pw.goto(base + at); await pw.waitForTimeout(200); }
    assert.deepEqual((await w.take()).observations, []);
  } finally { await c.close(); }
});

// The requests of the page before are still being heard of when the next one is
// there. What tells them apart is the address each request itself names as the
// one that asked, so here a page says of its requests that the one before made them.
test('a storm is laid at the page that made it, and not at the next one', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw);
  try {
    await c.route('**/*', (r) => (r.request().url().includes('/api') ? r.fulfill({ contentType: 'application/json', body: '[]' }) : r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><p>Page</p>' })));
    await pw.goto(`${base}/before`); await pw.goto(`${base}/next`);
    await pw.evaluate(() => { for (let i = 0; i < 30; i++) void fetch(`/api/feed?${i}`, { referrer: '/before', referrerPolicy: 'unsafe-url' }); });
    // Half a second was not enough for a busy machine to hear of them. The rest is waited
    // for after the first as well, so that a second page that is named wrongly is seen.
    const seen = [...(await w.take()).observations];
    for (const end = Date.now() + 10_000; seen.length === 0 && Date.now() < end;) { await pw.waitForTimeout(100); seen.push(...(await w.take()).observations); }
    await pw.waitForTimeout(500); seen.push(...(await w.take()).observations);
    assert.deepEqual(seen.map((o) => [o.kind, new URL(o.url).pathname]), [['request_storm', '/before']]);
  } finally { await c.close(); }
});

/** visited is a small site whose every page has a link to /orders, and /orders asks and
 *  asks. It answers with the policy that says what a request may tell of its page. */
async function visited(orders: string, policy: string | undefined, act: (pw: Page) => Promise<unknown>, more: Record<string, [string, string, number?]> = {}) {
  const site = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname; const head = policy === undefined ? {} : { 'referrer-policy': policy };
    const [type, body, status] = more[path] ?? (path.startsWith('/api') ? ['application/json', '[]'] : ['text/html', `<!doctype html><title>x</title><link rel="icon" href="data:,"><a href="/orders">Orders</a>${path === '/orders' ? orders : ''}`]);
    r.writeHead(status ?? 200, { 'content-type': type, ...head }); r.end(body);
  });
  await new Promise<void>((ok) => site.listen(0, '127.0.0.1', ok));
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw); const said: (string | undefined)[] = [];
  pw.on('request', (q) => { if (q.url().includes('/api')) said.push(q.headers()['referer']?.replace(/^http:\/\/[^/]+/, '')); });
  try {
    await pw.goto(`http://127.0.0.1:${(site.address() as { port: number }).port}/`); await act(pw); await pw.waitForTimeout(900);
    // Every visit here has something to be found, and a machine that is busy starts a worker late.
    const seen = [...(await w.take()).observations];
    for (const end = Date.now() + 10_000; seen.length === 0 && Date.now() < end;) { await pw.waitForTimeout(200); seen.push(...(await w.take()).observations); }
    return { found: seen.map((o) => [o.kind, new URL(o.url).pathname]), said: [...new Set(said)] };
  } finally { await c.close(); site.closeAllConnections(); site.close(); }
}
const STORM = "for(let i=0;i<30;i++)fetch('/api/feed?'+i)";

test('a storm is laid at its page, whatever the page lets its requests say', async () => {
  // What the request said is checked as well, or a browser that ignored the policy would pass.
  for (const [policy, says] of [['origin', '/'], ['strict-origin', '/'], ['no-referrer', ''], [undefined, '/orders']] as const) {
    const r = await visited(`<script>${STORM}</script>`, policy, (pw) => pw.click('text=Orders'));
    assert.deepEqual(r, { found: [['request_storm', '/orders']], said: [says] }, String(policy));
  }
});

test('a page that changes its own address is named by the new one', async () => {
  for (const policy of ['origin', undefined]) {
    const r = await visited('', policy, (pw) => pw.evaluate(`history.pushState({}, '', '/orders/17'); ${STORM}`));
    if (policy === undefined) assert.deepEqual(r, { found: [['request_storm', '/orders/17']], said: ['/orders/17'] });
    else assert.deepEqual(r.found, [['request_storm', '/orders/17']]);
  }
});

// A module names itself, and not the page, as the one that asks for the next module.
test('what a script, a worker or a frame asks for is laid at the page', async () => {
  const js = 'text/javascript';
  const module = await visited('<script type="module" src="/app.js"></script>', undefined, (pw) => pw.click('text=Orders'), { '/app.js': [js, "import('/chunk.js').catch(()=>{})"], '/chunk.js': ['text/html', 'gone', 404] });
  assert.deepEqual(module.found, [['script_failed', '/orders']]);
  const worker = await visited("<script>new Worker('/work.js')</script>", undefined, (pw) => pw.click('text=Orders'), { '/work.js': [js, STORM] });
  assert.deepEqual(worker, { found: [['request_storm', '/orders']], said: ['/work.js'] });
  const frame = await visited('<iframe src="/inside"></iframe>', undefined, (pw) => pw.click('text=Orders'), { '/inside': ['text/html', 'broken', 500] });
  assert.deepEqual(frame.found, [['server_error', '/orders']]);
});

test('an animation between two views that the browser left out is no error, and what the new view throws is', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const w = await Watch.attach(c, pw); const thrown: string[] = [];
  pw.on('pageerror', (e) => thrown.push(e.message));
  const see = async (script: string) => {
    await pw.goto(base + '/quiet'); thrown.length = 0; await w.take(); await pw.evaluate(script);
    for (const end = Date.now() + 10_000; thrown.length === 0 && Date.now() < end;) await pw.waitForTimeout(100);
    return (await w.take()).observations.map((o) => [o.kind, o.control]);
  };
  try {
    assert.deepEqual(await see("void document.startViewTransition(() => {}); void document.startViewTransition(() => { document.title = 'Next' })"), []);
    assert.ok(thrown.some((m) => /Transition was skipped/.test(m)), `the control: the browser says so itself, and said ${thrown.join()}`);
    assert.deepEqual(await see("void Promise.reject(new DOMException('Transition was aborted because of invalid state', 'InvalidStateError'))"), []);
    assert.ok(thrown.length > 0, 'the control');
    assert.deepEqual(await see("void Promise.reject(new Error('Transition was refused by the bank'))"), [['uncaught_error', 'Transition was refused by the bank']]);
  } finally { await c.close(); }
});

test('only the load whose answer was held back goes unjudged for moving, and the next one in the same window is judged', async () => {
  const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw);
  const moves = { judged: new Set<string>(), held: new Set<string>() }; const w = await Watch.attach(c, pw, moves);
  try {
    await c.route('**/*', (r) => r.fulfill({ contentType: 'text/html', body: '<!doctype html><title>x</title><link rel="icon" href="data:,"><div id="a"></div><div style="height:500px;background:#ccc">Read me</div><script>setTimeout(()=>{a.style.height="400px"},200)</script>' }));
    const seen = async (path: string, held: boolean) => { await pw.goto(base + path); if (held) await heldBack(pw, async () => undefined); await pw.waitForTimeout(700); return (await w.take()).observations.map((o) => o.kind); };
    assert.deepEqual([await seen('/one', true), await seen('/two', false)], [[], ['layout_shift']]);
    assert.deepEqual([[...moves.held], [...moves.judged]], [[`${base}/one`], [`${base}/two`]]);
  } finally { await c.close(); }
});

// A press that waits for a file the page asked for earlier does nothing until that
// file is there, and this inspection may be who keeps it waiting.
test('a press is not called dead while the inspection holds the answer it waits for, and one that waits for nothing is', { timeout: 90_000 }, async () => {
  const pressed = async (held: boolean, wired: boolean) => {
    const open = async () => {
      const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); const watch = await Watch.attach(c, pw);
      await c.route('**/*', (r) => (r.request().url().endsWith('/data')
        ? heldBack(pw, async () => { await new Promise((ok) => setTimeout(ok, held ? 15_000 : 0)); await r.fulfill({ body: 'x' }).catch(() => undefined); })
        : r.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,"><button>Open</button><p></p><script>const d=fetch('/data');document.querySelector('button').onclick=()=>{${wired ? "d.then(()=>{document.querySelector('p').textContent='Opened'})" : ''}}</script>` })));
      return { pw, watch, close: () => c.close() };
    };
    return (await sweep({ open, url: `${base}/press`, seed: 's' })).observations.map((o) => o.kind).filter((k) => k === 'dead_control');
  };
  assert.deepEqual(await Promise.all([pressed(true, true), pressed(true, false), pressed(false, true)]), [[], ['dead_control'], []]);
});
