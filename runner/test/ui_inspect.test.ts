import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { checksAtOnce, gather, hideCut, inspectUI, merge, sameHouse, seenTwice, type Found } from '../src/ui/inspect.ts';
import type { UIKind } from '../src/ui/types.ts';

const found = (kind: UIKind, severity: 'defect' | 'advice', control: string, more: Partial<Found> = {}, measured: Found['o']['measured'] = {}): Found =>
  ({ o: { kind, severity, url: 'http://x/spend', control, confidence: 'high', detail: '', fix: '', measured }, path: [], ...more });

test('a machine with more processors looks at more at once', () => {
  assert.deepEqual([1, 2, 4, 8, 16, 24, 64].map(checksAtOnce), [3, 5, 10, 20, 30, 30, 30]);
});

test('a defect has to happen twice, and a second try that failed takes nothing away', () => {
  const [dead, other, faint] = [found('dead_control', 'defect', 'Save'), found('dead_control', 'defect', 'Send'), found('enter_does_nothing', 'advice', 'Go')];
  assert.deepEqual(seenTwice([dead, other, faint], [dead]), { kept: [dead, faint], once: [other] });
  assert.deepEqual(seenTwice([dead], []), { kept: [], once: [dead] });
  assert.deepEqual(seenTwice([dead], undefined), { kept: [dead], once: [] });
});

test('a page that goes blank is one finding, whichever button was pressed', () => {
  const at = (control: string, more: Partial<Found> = {}) => { const f = found('blank_page', 'defect', control, { condition: 'api_error', ...more }); return { ...f, o: { ...f.o, detail: 'It went blank.' } }; };
  const both = merge([at('Links'), at('Boards'), at('Pixels'), at('Links'), at('Links', { condition: 'offline' })]);
  assert.deepEqual(both.map((f) => [f.condition, f.control, f.detail]), [['api_error', 'Links', 'It went blank. So do 2 other controls there.'], ['offline', 'Links', 'It went blank.']]);
  assert.equal(merge([found('dead_control', 'defect', 'Links'), found('dead_control', 'defect', 'Boards')]).length, 2, 'two dead buttons are two');
});

test('one crash met by the crowd and explained by a walk says both', () => {
  const [one, ...rest] = merge([
    found('uncaught_error', 'defect', 'boom', { users: { affected: 6, exposed: 8, low: 0.4, high: 0.9, first: 2 } }),
    found('uncaught_error', 'defect', 'boom', { path: ['/invite > Invite > Spend'] }, { walk: '/invite > Invite > Spend' }),
  ]);
  assert.equal(rest.length, 0);
  // The engine reads walk to know that the change reached this page.
  assert.equal(one!.measured['walk'], '/invite > Invite > Spend');
  assert.equal(one!.users?.affected, 6);
});

test('a link to nowhere is named as one, on the page it is on', { timeout: 120_000 }, async () => {
  const server: Server = createServer((q, r) => { const home = q.url === '/'; r.writeHead(home ? 200 : 404, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>${home ? 'Home' : 'Page not found'}</h1><p><a href="${home ? '/prices' : '/'}">${home ? 'Prices' : 'Back home'}</a></p></body></html>`); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 2, maxMs: 60_000 } });
    assert.deepEqual(r.findings.map((f) => [f.kind, f.url, f.control]), [['dead_link', '/', 'Prices']]);
  } finally { server.closeAllConnections(); server.close(); }
});

test('what every page shares is said once, and what each page has is not', () => {
  const on = (kind: UIKind, ...pages: string[]) => pages.map((p) => ({ kind, severity: 'defect' as const, url: `http://x/${p}`, confidence: 'high' as const, detail: 'It does.', fix: '', measured: {}, viewports: [], reproduction: [] }));
  assert.deepEqual(gather(on('new_tab_ignored', 'a', 'b', 'c')).map((f) => [f.url, f.detail]), [['http://x/a', 'It does. 2 other pages have the same.']]);
  assert.equal(gather(on('new_tab_ignored', 'a', 'b')).length, 2);
  assert.equal(gather(on('dead_control', 'a', 'b', 'c')).length, 3);
});

test('a crash the change causes on another page is laid at the change', { timeout: 120_000 }, async () => {
  const html = (b: string) => `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${b}</body></html>`;
  const server: Server = createServer((q, r) => {
    const p = new URL(q.url!, 'http://x').pathname; r.writeHead(200, { 'content-type': 'text/html' });
    r.end(p === '/invite' ? html(`<h1>Invite</h1><button onclick="localStorage.invited='yes';o.textContent='Invited.'">Invite somebody</button><p id="o"></p><p><a href="/spend">Spend</a></p>`)
      : html(`<h1>Spend</h1><p id="o">None yet</p><p><a href="/invite">Invite</a></p><script>o.textContent=JSON.parse(localStorage.invited||'[]').length+' invited'</script>`));
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', startPaths: ['/invite'], changed: ['/invite'], maxMs: 60_000 } });
    const crash = r.findings.filter((f) => f.kind === 'uncaught_error');
    assert.deepEqual(crash.map((f) => f.url), ['/spend'], JSON.stringify(r.findings, null, 1));
    assert.match(String(crash[0]!.measured['walk']), /Invite somebody/);
    assert.deepEqual(r.findings.filter((f) => f.kind === 'breaks_after'), [], 'one crash is one finding');
  } finally { server.closeAllConnections(); server.close(); }
});

test('a secret cut in half is still one', () => {
  assert.equal(hideCut('typed correct-horse-bat', ['correct-horse-battery']), 'typed [redacted]');
  assert.equal(hideCut('a correct answer', ['correct-horse-battery-staple']), 'a correct answer');
});

test('whose site it is', () => {
  const of = (base: string, url: string) => sameHouse(base)(new URL(url));
  for (const [base, url] of [['http://127.0.0.1:3000', 'http://localhost:4000/api'], ['https://app.shop.example', 'https://app.shop.example/a'], ['https://app.shop.example', 'https://api.app.shop.example/a'], ['http://localhost:3000', 'data:text/plain,x'], ['https://shop.example', 'https://api.shop.example/a']] as const) assert.ok(of(base, url), `${base} ${url}`);
  for (const [base, url] of [['http://127.0.0.1:3000', 'https://checkout.stripe.com/pay'], ['https://app.shop.example', 'https://shop.example.evil.test/'], ['https://one.vercel.app', 'https://two.vercel.app/'], ['https://pr-12.preview.shop.example', 'https://api.shop.example/'], ['http://localhost:3000', 'http://10.0.0.5/'], ['https://shop.co.uk', 'https://bank.co.uk/'], ['https://a.shop.co.uk', 'https://bank.co.uk/'], ['https://mine.eastus.azurecontainerapps.io', 'https://theirs.eastus.azurecontainerapps.io/'], ['https://a.s3.amazonaws.com', 'https://b.s3.amazonaws.com/']] as const) assert.ok(!of(base, url), `${base} ${url}`);
});

// Another site, really listening, so that what it was sent is counted there and
// not on the page's word for it.
test('nothing is sent to a site that is not the application', { timeout: 120_000 }, async () => {
  const got: string[] = []; const other: Server = createServer((q, r) => { got.push(`${q.method} ${q.url}`); r.writeHead(200, { 'content-type': 'text/html' }); r.end('<form method="post" action="/paid"><label>Card <input name="c"></label><button>Pay</button></form>'); });
  await new Promise<void>((ok) => other.listen(0, '127.0.0.1', ok)); const there = `http://not-ours.test:${(other.address() as { port: number }).port}`;
  const app: Server = createServer((q, r) => { if (/^\/(?:go|send)/.test(q.url!)) { r.writeHead(q.url === '/go' ? 303 : 307, { location: `${there}${q.url}` }); r.end(); return; } r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Cart</h1><button onclick="location.href='${there}/checkout'">Go to payment</button><form method="post" action="${there}/order"><label>Name <input name="n"></label><button>Order there</button></form><button onclick="fetch('${there}/track',{method:'POST',body:'x'}).catch(()=>{o.textContent='Could not tell them.'})">Tell them</button><form method="post" action="/go"><button>Pay with them</button></form><form method="post" action="/send"><label>Note <input name="m"></label><button>Send it on</button></form><form method="post" action="/send" target="_blank"><button>In a new window</button></form><a href="/go" target="_blank">Partner window</a><button onclick="try{new WebSocket('${there.replace('http', 'ws')}/live')}catch{}o.textContent='Live.'">Go live</button><p id="o"></p></body></html>`); });
  other.on('upgrade', (q, socket) => { got.push(`UPGRADE ${q.url}`); socket.destroy(); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  // The name is made to lead to the other server, or nothing could ever arrive
  // and the count would be nought whatever the inspection did.
  const { chromium } = await import('playwright'); const control = await chromium.launch({ args: ['--host-resolver-rules=MAP not-ours.test 127.0.0.1'] });
  try {
    const pw = await control.newPage(); await pw.goto(`${there}/control`); assert.deepEqual(got, ['GET /control']); got.length = 0;
    await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], browserArgs: ['--host-resolver-rules=MAP not-ours.test 127.0.0.1'], doc: { seed: 's', users: 4, stepsPerUser: 4, maxWalks: 6, maxMs: 60_000 } });
    assert.deepEqual(got, []);
  } finally { await control.close(); for (const s of [app, other]) { s.closeAllConnections(); s.close(); } }
});

// Such a window's first request has no frame yet, and asking for it ended the inspection.
test('a payment page that opens in a window of its own is not opened, and the inspection goes on', { timeout: 120_000 }, async () => {
  let got = 0; const other: Server = createServer((_q, r) => { got++; r.end('<p>Pay</p>'); });
  await new Promise<void>((ok) => other.listen(0, '127.0.0.1', ok)); const there = `http://not-ours.test:${(other.address() as { port: number }).port}/pay`;
  const app: Server = createServer((_q, r) => { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><title>Cart</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Cart</h1><button style="padding:12px" onclick="window.open('${there}')">Pay in a window</button></body></html>`); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], browserArgs: ['--host-resolver-rules=MAP not-ours.test 127.0.0.1'], doc: { seed: 's', users: 0, maxWalks: 1, maxMs: 40_000, conditions: [] } });
    assert.equal(got, 0); assert.ok(!r.findings.some((f) => f.kind === 'dead_control'), r.findings.map((f) => f.kind).join());
  } finally { for (const s of [app, other]) { s.closeAllConnections(); s.close(); } }
});

// It refuses by count and not by time. A limit of so many a second was met on a
// fast machine and never on a slow one, where this proved nothing.
const limited = async (forever: boolean): Promise<{ readonly kinds: string[]; readonly missing: string[]; readonly refused: number; readonly pressed: number }> => {
  let asked = 0; let refused = 0; let pressed = 0;
  const app: Server = createServer((q, r) => {
    if (q.url === '/app.js') {
      if (forever || ++asked % 3 === 0) { refused++; r.writeHead(429, { 'retry-after': '1', 'content-type': 'application/json' }); r.end('{"error":"Too many requests."}'); return; }
      r.writeHead(200, { 'content-type': 'text/javascript' }); r.end("document.querySelector('button').onclick=()=>{fetch('/api/hi',{method:'POST'});document.querySelector('p').textContent='Hello to you.'}"); return;
    }
    if (q.url === '/api/hi') { pressed++; r.writeHead(200, { 'content-type': 'application/json' }); r.end('{}'); return; }
    r.writeHead(200, { 'content-type': 'text/html' });
    r.end('<!doctype html><html lang="en"><head><title>Hello</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Hello</h1><button style="min-height:48px;min-width:96px">Greet</button><p role="status"></p><script src="/app.js"></script></body></html>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 2, stepsPerUser: 2, maxWalks: 2, maxMs: 40_000 } });
    return { kinds: r.findings.filter((f) => f.severity === 'defect').map((f) => f.kind), missing: r.missing.filter((m) => m.includes('429')), refused, pressed };
  } finally { app.closeAllConnections(); app.close(); }
};
test('an application that says it is asked too fast is waited for, not blamed', { timeout: 90_000 }, async () => {
  const r = await limited(false);
  assert.ok(r.refused > 0, 'the control: the limit was met');
  assert.ok(!r.kinds.includes('script_failed'), r.kinds.join()); assert.ok(!r.kinds.includes('dead_control'), r.kinds.join());
  assert.ok(r.pressed > 0, 'the script arrived and ran'); assert.equal(r.missing.length, 1); assert.doesNotMatch(r.missing[0]!, /to the end/);
});
test('one that never stops refusing is said to be unjudged, and still not blamed for the file', { timeout: 120_000 }, async () => {
  const r = await limited(true);
  assert.ok(r.refused > 1, 'it was asked again'); assert.ok(!r.kinds.includes('script_failed'), r.kinds.join());
  assert.equal(r.missing.length, 1); assert.match(r.missing[0]!, /to the end/);
});

// Like a page that hides what stands below a late answer, and gives up after a while.
const jumps = async (refuse: (load: number) => boolean, late = 0) => {
  const loads = new Set<string>(); let refused = 0;
  const app: Server = createServer((q, r) => {
    if (q.url?.startsWith('/data')) {
      const again = loads.has(q.url); loads.add(q.url);
      if (!again && refuse(loads.size)) { refused++; r.writeHead(429, { 'retry-after': '1' }); r.end(); return; }
      setTimeout(() => { r.writeHead(200, { 'content-type': 'application/json', 'cache-control': 'no-store' }); r.end('{}'); }, late); return;
    }
    r.writeHead(q.url === '/' ? 200 : 404, { 'content-type': 'text/html' });
    r.end('<!doctype html><html lang="en"><head><title>Orders</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Orders</h1><div id="a"></div><p style="height:500px">You have three orders on the way to you this week.</p><script>const t=Date.now();fetch("/data?"+Math.random()).then(()=>{if(Date.now()-t>600)a.style.height="400px"})</script></body></html>');
  });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  try {
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 0, maxMs: 40_000, conditions: [] } });
    return { refused, seen: [r.findings.some((f) => f.kind === 'layout_shift'), r.missing.filter((m) => /^How far .*not judged/.test(m)).length] };
  } finally { app.closeAllConnections(); app.close(); }
};
test('a page that jumps because the inspection held its answer back is not blamed, and that is said once', { timeout: 90_000 }, async () => {
  const r = await jumps(() => true); assert.ok(r.refused > 1, 'the control: more than one load was held'); assert.deepEqual(r.seen, [false, 1]);
});
test('a page that jumps by itself is reported', { timeout: 90_000 }, async () => assert.deepEqual((await jumps(() => false, 1_000)).seen, [true, 0]));
test('and also when only its first load was held', { timeout: 90_000 }, async () => {
  const r = await jumps((n) => n === 1, 1_000); assert.equal(r.refused, 1, 'the control'); assert.deepEqual(r.seen, [true, 0]);
});

test('a page counts as inspected only when nothing on it was left out', { timeout: 600_000 }, async () => {
  // Time is what this is not about: a page the time ran out on is not inspected
  // either, and a slow machine needs more than a minute for one page.
  // The words on /cover lie over a gradient, so their contrast cannot be measured.
  const body: Record<string, string> = {
    '/': '<h1>Home</h1><p><a href="/plain">Plain</a> <a href="/cover">Cover</a></p>',
    '/plain': '<h1>Plain</h1><p><a href="/">Back home</a></p>',
    '/cover': '<h1>Cover</h1><div style="background:linear-gradient(#fff,#000);padding:40px"><p>Words over a gradient</p></div><p><a href="/">Back home</a></p>',
  };
  const server: Server = createServer((q, r) => { const b = body[q.url ?? '']; r.writeHead(b ? 200 : 404, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif">${b ?? '<h1>Page not found</h1>'}</body></html>`); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  const inspect = (more: object) => inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 1, ...more } });
  try {
    const all = await inspect({ maxMs: 240_000 });
    assert.deepEqual([...all.pages].sort(), ['/', '/cover', '/plain']);
    assert.deepEqual([...all.inspected].sort(), ['/', '/plain'], all.missing.join('\n'));
    // Three pages are mapped and one is inspected.
    const one = await inspect({ maxMs: 150_000, maxPages: 1 });
    assert.equal(one.pages.length, 3);
    assert.equal(one.inspected.length, 1);
    // A page with something behind a button that was left out is not finished.
    body['/'] = '<h1>Home</h1><p><button onclick="document.getElementById(\'d\').hidden=false">Edit profile</button></p><div id="d" hidden><h2>Your profile</h2><p><label>Name <input name="n"></label></p><p><button onclick="document.getElementById(\'d\').hidden=true">Close profile</button></p></div>';
    const behind = await inspect({ maxMs: 150_000, maxPages: 1 });
    assert.deepEqual([...behind.pages], ['/']);
    assert.ok(behind.missing.some((m) => m.includes('mapped and not inspected')), behind.missing.join('\n'));
    assert.deepEqual([...behind.inspected], []);
  } finally { server.closeAllConnections(); server.close(); }
});
