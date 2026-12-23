import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { answered, cause, gather, hideCut, inspectUI, merge, notLooked, sameHouse, seenTwice, undisturbed, type Found } from '../src/ui/inspect.ts';
import type { UIKind } from '../src/ui/types.ts';

const found = (kind: UIKind, severity: 'defect' | 'advice', control: string, more: Partial<Found> = {}, measured: Found['o']['measured'] = {}): Found =>
  ({ o: { kind, severity, url: 'http://x/spend', control, confidence: 'high', detail: '', fix: '', measured }, path: [], ...more });

test('a defect has to happen twice, and a second try that failed takes nothing away', () => {
  const [dead, other, faint] = [found('dead_control', 'defect', 'Save'), found('dead_control', 'defect', 'Send'), found('enter_does_nothing', 'advice', 'Go')];
  assert.deepEqual(seenTwice([dead, other, faint], [dead]), { kept: [dead, faint], once: [other] });
  assert.deepEqual(seenTwice([dead], []), { kept: [], once: [dead] });
  assert.deepEqual(seenTwice([dead], undefined), { kept: [dead], once: [] });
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

test('what the time left over met is marked, and never makes worse what was always looked at', () => {
  const crowd = { users: { affected: 1, exposed: 4, low: 0, high: 0.7, first: 1 } };
  const one = (...all: Found[]) => { const got = merge(all); assert.equal(got.length, 1); return [got[0]!.severity, got[0]!.extra ?? false, got[0]!.users?.affected ?? 0]; };
  const [mild, bad] = [(more: Partial<Found> = {}) => found('layout_shift', 'advice', '', more), (more: Partial<Found> = {}) => found('layout_shift', 'defect', '', more)];
  assert.deepEqual(one(bad({ extra: true }), mild()), ['advice', false, 0]);
  assert.deepEqual(one(bad(crowd), mild()), ['advice', false, 1], 'and says who else met it');
  assert.deepEqual(one(bad(crowd)), ['defect', true, 1]);
  assert.deepEqual(one(bad({ extra: true }), bad()), ['defect', false, 0]);
  // Three pages have it, and the first of them was only reached by luck.
  const on = (page: string, extra: boolean) => ({ kind: 'back_ignored' as const, severity: 'defect' as const, url: `http://x/${page}`, confidence: 'high' as const, detail: '', fix: '', measured: {}, viewports: [], reproduction: [], ...(extra ? { extra } : {}) });
  assert.deepEqual(gather([on('a', true), on('b', false), on('c', true)]).map((f) => [f.url, f.extra]), [['http://x/b', undefined]]);
});

test('a table whose every row breaks with longer words is said once', () => {
  const row = (n: string, page = 'audit') => ({ ...found('text_breaks_when_longer', 'advice', n), o: { ...found('text_breaks_when_longer', 'advice', n).o, url: `http://x/${page}` } });
  assert.deepEqual(merge([row('a'), row('b'), row('c'), row('d', 'runs')]).map((f) => [f.url, f.control, f.detail]), [['http://x/audit', 'a', ' 2 other places on this page have the same.'], ['http://x/runs', 'd', '']]);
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
  const app: Server = createServer((q, r) => { if (/^\/(?:go|send)/.test(q.url!)) { r.writeHead(q.url!.startsWith('/go') ? 303 : 307, { location: `${there}${q.url}` }); r.end(); return; } r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Cart</h1><button onclick="location.href='${there}/checkout'">Go to payment</button><form method="post" action="${there}/order"><label>Name <input name="n"></label><button>Order there</button></form><button onclick="fetch('${there}/track',{method:'POST',body:'x'}).catch(()=>{o.textContent='Could not tell them.'})">Tell them</button><form method="post" action="/go"><button>Pay with them</button></form><form method="post" action="/send"><label>Note <input name="m"></label><button>Send it on</button></form><form method="post" action="/send-window" target="_blank"><button>In a new window</button></form><a href="/go-window" target="_blank">Partner window</a><button onclick="try{new WebSocket('${there.replace('http', 'ws')}/live')}catch{}o.textContent='Live.'">Go live</button><p id="o"></p></body></html>`); });
  other.on('upgrade', (q, socket) => { got.push(`UPGRADE ${q.url}`); socket.destroy(); });
  await new Promise<void>((ok) => app.listen(0, '127.0.0.1', ok));
  // The name is made to lead to the other server, or nothing could ever arrive
  // and the count would be nought whatever the inspection did.
  const { chromium } = await import('playwright'); const control = await chromium.launch({ args: ['--host-resolver-rules=MAP not-ours.test 127.0.0.1'] });
  try {
    const pw = await control.newPage(); await pw.goto(`${there}/control`); assert.deepEqual(got, ['GET /control']); got.length = 0;
    // One page on one screen: every way out is on it, and a crowd or a second
    // screen would take the same ones past the same guard.
    const r = await inspectUI({ baseURL: `http://127.0.0.1:${(app.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], browserArgs: ['--host-resolver-rules=MAP not-ours.test 127.0.0.1'], doc: { seed: 's', users: 0, maxWalks: 0, maxPages: 1, conditions: [], viewports: [{ name: 'laptop', width: 1280, height: 800, mobile: false }], maxMs: 38_000 } });
    const taken = r.map.flows.join('\n');
    for (const way of ['Go to payment', 'Order there', 'Tell them', 'Pay with them', 'Send it on', 'In a new window', 'Partner window', 'Go live']) assert.ok(taken.includes(`/ > ${way}`), `${way} was tried, in ${taken}`);
    assert.deepEqual(got, []);
  } finally { await control.close(); for (const s of [app, other]) { s.closeAllConnections(); s.close(); } }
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

test('a check that mostly could not press has not looked, and one press that failed is a note', () => {
  const r = (failed: number, tried: number | undefined, why = '"Runs" is not on the page') => ({ observations: [], missing: Array.from({ length: failed }, (_, i) => `Could not press "${i}" on /a: ${why}`), ...(tried === undefined ? {} : { tried }) });
  assert.equal(notLooked(r(1, 3)), undefined);
  assert.equal(notLooked(r(2, 20)), undefined);
  assert.match(notLooked(r(3, 20))!, /^3 of 20 attempts failed/);
  const covered = r(9, 10, '<div> intercepts pointer events'); const on = (kind: UIKind, url = 'http://x/a') => [{ o: { kind, severity: 'defect' as const, url, confidence: 'high' as const, detail: '', fix: '', measured: {} } }];
  assert.match(notLooked(covered)!, /^9 of 10/, 'a reason does not make a check one that has looked');
  assert.ok(answered(covered.missing, on('control_covered'), '/a'), 'the page is reported for just that');
  assert.ok(!answered(covered.missing, [], '/a'), 'nobody was told'); assert.ok(!answered(covered.missing, on('control_covered', 'http://x/b'), '/a'), 'told of another page'); assert.ok(!answered(covered.missing, on('low_contrast'), '/a'), 'told of something else');
  assert.ok(!answered([...covered.missing, 'Could not check c on /a: Timeout'], on('control_covered'), '/a'), 'one of them has no reason');
  for (const why of ['element is not stable', 'element was detached from the DOM']) assert.ok(!answered(r(9, 10, why).missing, on('control_covered'), '/a'), why);
  assert.equal(notLooked({ observations: [], missing: ['/a could not be reached again, so it was not used.'] }), '/a could not be reached again, so it was not used.');
});

test('what this machine disturbed is done again, whatever came of it', async () => {
  const run = (times: number, fails = false) => { let n = 0; return undisturbed(async () => { n++; if (fails) throw new Error('page gone'); return n; }, () => n <= times, 1); };
  assert.equal(await run(0), 1); assert.equal(await run(2), 3);
  await assert.rejects(run(3), /network of this machine changed each time/);
  await assert.rejects(run(1, true), /page gone/, 'undisturbed, the error is the page\'s own');
});

test('a run that could not judge says what was in the way', () => {
  assert.equal(cause({ late: true, redone: 0, refused: 0 }), 'The application was too slow to be judged.');
  assert.match(cause({ late: true, redone: 3, refused: 0 }), /^The application could not be judged\. The network of this machine changed .* 3 checks/);
  assert.doesNotMatch(cause({ late: true, redone: 1, refused: 2 }), /too slow/); assert.match(cause({ late: false, redone: 0, refused: 2 }), /429/);
});
