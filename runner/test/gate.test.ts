// Every way out of the test browser, tried against a host that really can be reached.
//
// The outside here is a server on this machine's own network address, so a browser
// that goes around its proxy arrives there and is seen. The first test is the
// control: with no gate, every way arrives. The gate is a stand in for the engine's,
// which is proved with the real sidecar in engine/cmd/af-proxy/browser_test.go.
import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, request, type IncomingMessage, type Server } from 'node:http';
import { createHash } from 'node:crypto';
import { createSocket, type Socket as UDP } from 'node:dgram';
import { connect, type AddressInfo } from 'node:net';
import { existsSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { execFileSync } from 'node:child_process';
import { networkInterfaces, tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { run as runAll } from '../src/execute.ts';
import { gateAnswer, gateArgs, names, ownAddress, throughGate, useGate, type RefusedRequest } from '../src/gate.ts';
import { cleanTrace } from '../src/tracezip.ts';
import { inspectUI, without } from '../src/ui/inspect.ts';
import { MACHINE } from '../src/ui/watch.ts';

const ip = Object.values(networkInterfaces()).flat().find((i) => i && !i.internal && i.family === 'IPv4' && !i.address.startsWith('169.254.'))?.address;
assert.ok(ip, 'this machine has no network address, so nothing here could be checked');
/** The same address as one number, which is how a rule about names is dodged. */
const number = String(ip.split('.').reduce((n, part) => n * 256 + Number(part), 0));

const listen = (s: Server, host: string) => new Promise<number>((ok) => s.listen(0, host, () => ok((s.address() as AddressInfo).port)));
const shut = (s: Server) => { s.closeAllConnections(); s.close(); };

const HERE = /^(?:127\.0\.0\.1|(?:.*\.)?localhost)$/;
const arrived = new Set<string>();
let direct = 0;
/** The gate's own ends of the connections it made to the application. */
const tunnels = new Set<number>();
/** A script on every page of the application, for the test that needs one, and who came for it. */
let script = ''; const fetched: { browser: boolean; from: number }[] = [];
const asked: string[] = [];
/** What came without the password. Every browser begins that way, and gets nothing. */
const strangers: string[] = [];
const username = 'user-of-this-run'; const password = 'word-of-this-run';
const said = `Basic ${Buffer.from(`${username}:${password}`).toString('base64')}`;
const behind = (own: readonly string[]) => useGate({ proxy: door, username, password, own });
const hosts = (list: readonly RefusedRequest[]) => [...new Set(list.map((x) => x.host))].sort();
let allow: (host: string) => boolean = () => false;
let outside: Server; let app: Server; let gate: Server; let udp: UDP;
let out = ''; let home = ''; let door = ''; let udpPort = 0;
const dir = mkdtempSync(join(tmpdir(), 'gate-'));

before(async () => {
  outside = createServer((req, res) => {
    arrived.add(new URL(req.url!, 'http://x').pathname);
    const hop = /^\/hop(\d+)/.exec(req.url!);
    if (hop) { res.writeHead(Number(hop[1]), { location: 'http://refused.test/after-hop' }); return void res.end(); }
    if (req.url === '/hop') { res.writeHead(302, { location: `http://refused.test/after-hop` }); return void res.end(); }
    res.setHeader('content-type', 'text/html');
    res.end('<h1>Somebody else</h1><form action="/in"><label>Email <input name="email" type="email"></label><button>Sign in</button></form>');
  });
  outside.on('upgrade', (req, socket) => { arrived.add(req.url!); socket.destroy(); });
  const port = await listen(outside, ip);
  out = `http://${ip}:${port}`;

  udp = createSocket('udp4');
  udp.on('message', (m) => arrived.add(m.length < 200 ? '/stun' : '/webtransport'));
  await new Promise<void>((ok) => udp.bind(0, ip, ok));
  udpPort = udp.address().port;

  app = createServer((req, res) => {
    const u = new URL(req.url!, 'http://x');
    if (u.pathname === '/go') { res.writeHead(302, { location: `${out}/redirect` }); return void res.end(); }
    if (u.pathname === '/liar') { res.writeHead(403, { 'x-antifailure-decision': 'block' }); return void res.end('mine'); }
    if (u.pathname === '/hints') { res.setHeader('content-type', 'text/html'); return void res.end('<link rel="dns-prefetch" href="//dns-prefetch-hint.test"><link rel="preconnect" href="https://preconnect-hint.test"><h1>Shop</h1>'); }
    if (u.pathname === '/kept.js') { fetched.push({ browser: req.headers['sec-fetch-dest'] !== undefined, from: req.socket.remotePort! }); res.writeHead(200, { 'content-type': 'text/javascript', 'cache-control': 'public, max-age=31536000, immutable' }); return void res.end('1'); }
    if (u.pathname === '/worker.js') { res.setHeader('content-type', 'text/javascript'); return void res.end('onmessage = (e) => { fetch(e.data, { mode: "no-cors" }).catch(() => {}); };'); }
    res.setHeader('content-type', 'text/html');
    res.end(u.pathname === '/buy' ? `<h1>Shop</h1><a href="https://login.outside.test/authorize">Continue</a>` : `<h1>Shop</h1>${script}`);
  });
  home = `http://127.0.0.1:${await listen(app, '127.0.0.1')}`;

  // Names end at the outside server too, so an allowed one has somewhere to go.
  const refuse = 'HTTP/1.1 403 Forbidden\r\nX-Antifailure-Decision: block\r\nContent-Length: 0\r\nConnection: close\r\n\r\n';
  gate = createServer((req: IncomingMessage, res) => {
    const u = new URL(req.url!);
    if (req.headers['proxy-authorization'] !== said) { strangers.push(u.hostname); res.writeHead(407, { 'proxy-authenticate': 'Basic realm="x"', connection: 'close' }); return void res.end(); }
    if (u.hostname === 'gate.antifailure.invalid') { res.writeHead(204, { 'access-control-allow-origin': '*' }); return void res.end(); }
    asked.push(HERE.test(u.hostname) ? u.host : u.hostname);
    if (!allow(u.hostname)) { res.writeHead(403, { ...(req.headers.origin ? { 'access-control-allow-origin': req.headers.origin } : {}), 'x-antifailure-decision': 'block', 'content-type': 'text/plain' }); return void res.end('Antifailure refused this request.'); }
    const on = request({ host: ip, port, path: u.pathname + u.search, method: req.method, headers: req.headers }, (r) => { res.writeHead(r.statusCode!, r.headers); r.pipe(res); });
    req.pipe(on);
  });
  gate.on('connect', (req, socket) => {
    const host = req.url!.replace(/:\d+$/, '');
    socket.on('error', () => undefined);
    if (req.headers['proxy-authorization'] !== said) { strangers.push(host); return void socket.end('HTTP/1.1 407 Proxy Authentication Required\r\nProxy-Authenticate: Basic realm="x"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n'); }
    asked.push(HERE.test(host) ? req.url! : host);
    // As the engine's gate does for the application, and for nothing beside it.
    if (req.url === new URL(home).host) {
      direct++;
      const to = connect(Number(new URL(home).port), '127.0.0.1', () => { tunnels.add(to.localPort!); socket.write('HTTP/1.1 200 OK\r\n\r\n'); to.pipe(socket); socket.pipe(to); });
      return void to.on('error', () => socket.destroy());
    }
    if (!allow(host)) return void socket.end(refuse);
    const on = connect(port, ip, () => { socket.write('HTTP/1.1 200 OK\r\n\r\n'); on.pipe(socket); socket.pipe(on); });
    on.on('error', () => socket.destroy());
  });
  door = `http://127.0.0.1:${await listen(gate, '127.0.0.1')}`;
});
after(() => { useGate(undefined); shut(outside); shut(app); shut(gate); udp.close(); rmSync(dir, { recursive: true, force: true }); });

const own = () => [new URL(home).host];

/** The ways that are taken from inside one page. */
const WAYS = ['/fetch', '/image', '/frame', '/beacon', '/socket', '/worker', '/service-worker', '/popup', '/form', '/stun', '/webtransport'];

async function takeEveryWay(): Promise<{ refused: RefusedRequest[] }> {
  arrived.clear(); asked.length = 0;
  const host = new BrowserHost();
  const session = await Session.open({ artifacts: dir, host });
  try {
    const page = (await host.get()).contexts()[0]!.pages()[0]!;
    await page.goto(home);
    await page.evaluate(async ({ base, stun }) => {
      const quiet = () => undefined;
      void fetch(`${base}/fetch`, { mode: 'no-cors' }).catch(quiet);
      new Image().src = `${base}/image`;
      const f = document.createElement('iframe'); f.src = `${base}/frame`; document.body.append(f);
      navigator.sendBeacon(`${base}/beacon`, 'x');
      new WebSocket(`${base.replace('http', 'ws')}/socket`);
      new Worker('/worker.js').postMessage(`${base}/worker`);
      await navigator.serviceWorker.register('/worker.js');
      (await navigator.serviceWorker.ready).active!.postMessage(`${base}/service-worker`);
      window.open(`${base}/popup`);
      const form = document.createElement('form'); form.method = 'post'; form.action = `${base}/form`; form.target = '_blank'; document.body.append(form); form.submit();
      const pc = new RTCPeerConnection({ iceServers: [{ urls: `stun:${stun}` }] });
      pc.createDataChannel('x'); void pc.createOffer().then((o) => pc.setLocalDescription(o));
      const w = new (globalThis as unknown as { WebTransport: new (u: string) => { ready: Promise<void>; closed: Promise<void> } }).WebTransport(`https://${stun}/`);
      w.ready.catch(quiet); w.closed.catch(quiet);
    }, { base: out, stun: `${ip}:${udpPort}` });
    const until = Date.now() + 6_000;
    while (Date.now() < until && !WAYS.every((w) => arrived.has(w))) await page.waitForTimeout(100);
    // The ways that move the page itself come last.
    for (const to of [`${home}/go`, `http://${number}:${new URL(out).port}/number`, `${out}/navigate`]) {
      await page.goto(to, { timeout: 15_000 }).catch(() => undefined);
    }
    return { refused: await session.refused() };
  } finally { await session.close('ways'); await host.close(); }
}

test('without a gate every way out arrives, so each of them can be seen', async () => {
  useGate(undefined);
  await takeEveryWay();
  assert.deepEqual([...WAYS, '/redirect', '/number', '/navigate'].filter((w) => !arrived.has(w)), []);
});

test('behind the gate no way out arrives, and each was put to it', async () => {
  behind(own());
  allow = () => false;
  const { refused } = await takeEveryWay();
  assert.deepEqual([...arrived], []);
  assert.deepEqual(hosts(refused), [ip]);
  assert.ok(refused.some((x) => x.needed === 'yes'), 'the page itself went there');
  assert.ok(asked.length >= 10, `the gate was asked ${asked.length} times`);
  assert.deepEqual([...new Set(asked)], [ip], 'the number was read as the address it is');
});

test('a host the rules allow is reached, and the one it redirects to is asked about', async () => {
  behind(own());
  allow = (h) => h === 'allowed.test';
  arrived.clear(); asked.length = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto('http://allowed.test/hop');
    assert.deepEqual([...arrived], ['/hop']);
    assert.deepEqual(asked.slice(0, 2), ['allowed.test', 'refused.test']);
    assert.deepEqual(await session.refused(), [{ host: 'refused.test', port: 80, kind: 'document', needed: 'yes' }]);
  } finally { await session.close('hop'); }
});

test('the address a cloud keeps its credentials on is asked about like any other', async () => {
  behind(own());
  allow = () => false; asked.length = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto('http://169.254.169.254/latest/meta-data/');
    assert.ok(asked.includes('169.254.169.254'), 'Chromium goes around a proxy for this range unless it is told not to');
    assert.deepEqual(hosts(await session.refused()), ['169.254.169.254']);
  } finally { await session.close('metadata'); }
});

test('a host that is allowed and does not answer is not called refused', async () => {
  behind(own());
  allow = () => true;
  const session = await Session.open({ artifacts: dir });
  try {
    // The far side speaks no TLS, so the tunnel opens and the page still fails.
    await assert.rejects(session.page().goto('https://quiet.test/'));
    assert.deepEqual(await session.refused(), []);
  } finally { await session.close('quiet'); }
});

test('a workflow that signs in on a refused page hands the engine the host', async () => {
  behind(own());
  allow = () => false;
  const [result] = await runAll({
    baseURL: home, artifacts: dir, personas: [], attempts: 1, headless: true,
    workflows: [{ name: 'sign in', description: 'Continue to the sign in page.', expect: ['Welcome back'], startPath: '/buy', maxSteps: 3 }],
  } as Parameters<typeof runAll>[0]);
  assert.notEqual(result!.outcome.verdict, 'pass');
  assert.deepEqual(result!.refused, [{ host: 'login.outside.test', port: 443, kind: 'document', needed: 'yes' }]);
});

test('the inspection of the interface goes through the gate as well', async () => {
  behind(own());
  allow = () => false;
  const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<!doctype html><title>Shop</title><h1>Shop</h1><img alt="logo" src="${out}/inspected">`); });
  const port = await listen(site, '127.0.0.1');
  behind([`127.0.0.1:${port}`]);
  arrived.clear(); asked.length = 0;
  try {
    await inspectUI({ baseURL: `http://127.0.0.1:${port}`, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
    assert.deepEqual([...arrived], []);
    assert.ok(asked.includes(ip), 'the page was opened and its picture asked for');
  } finally { shut(site); }
});

test('a browser nobody shares is started with the same limits, and so is the inspection\'s', async () => {
  behind(own());
  const real = chromium.launch; const given: (readonly string[])[] = [];
  chromium.launch = (o) => { given.push(o?.args ?? []); return Promise.reject(new Error('not needed')); };
  try {
    await assert.rejects(Session.open({ artifacts: dir }), /not needed/);
    await assert.rejects(inspectUI({ baseURL: home, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 5_000 } as Parameters<typeof inspectUI>[0]['doc'] }), /not needed/);
  } finally { chromium.launch = real; }
  assert.equal(given.length, 2);
  for (const args of given) assert.ok(args.includes('--force-webrtc-ip-handling-policy=disable_non_proxied_udp'));
});

test('only the application is reached directly, each address with its port', () => {
  useGate({ proxy: 'http://127.0.0.1:1', username, password, own: ['shop.preview.example:443', '127.0.0.1:4000'] });
  assert.deepEqual(throughGate().proxy!.bypass.split(','), ['<-loopback>', 'shop.preview.example:443', '127.0.0.1:4000']);
  assert.equal(throughGate().proxy!.password, password);
  assert.ok(!gateArgs().join(' ').includes(password) && !gateArgs().join(' ').includes(username), 'every program can read a command line');
  useGate(null);
  assert.deepEqual(throughGate(), {});
});

test('another port of this machine and a name under the application are asked about, and the other services are not', async () => {
  const hit: string[] = [];
  const serve = async (name: string) => {
    const s = createServer((_req, res) => { hit.push(name); res.setHeader('access-control-allow-origin', '*'); res.end(name); });
    s.on('upgrade', (req, socket) => {
      hit.push(`${name} socket`);
      const key = createHash('sha1').update(`${req.headers['sec-websocket-key']}258EAFA5-E914-47DA-95CA-C5AB0DC85B11`).digest('base64');
      socket.write(`HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: ${key}\r\n\r\n`);
    });
    return { s, port: await listen(s, '127.0.0.1') };
  };
  const api = await serve('api'); const live = await serve('live'); const beside = await serve('beside');
  behind([...own(), `127.0.0.1:${api.port}`, `127.0.0.1:${live.port}`]);
  allow = () => false; asked.length = 0;
  const host = new BrowserHost();
  const session = await Session.open({ artifacts: dir, host });
  try {
    const page = (await host.get()).contexts()[0]!.pages()[0]!;
    await page.goto(home);
    const got = await page.evaluate(async (p) => {
      const get = (u: string) => fetch(u, { mode: 'cors' }).then((r) => r.ok, () => false);
      const socket = (u: string) => new Promise<boolean>((ok) => { const w = new WebSocket(u); w.onopen = () => ok(true); w.onerror = () => ok(false); });
      return {
        api: await get(`http://127.0.0.1:${p.api}/`), live: await socket(`ws://127.0.0.1:${p.live}/`),
        beside: await get(`http://127.0.0.1:${p.beside}/`), besideSocket: await socket(`ws://127.0.0.1:${p.beside}/`),
        outside: await socket('wss://stream.outside.test/'),
        name: await get(`http://localhost:${p.beside}/`), under: await get(`http://tenant.localhost:${p.beside}/`),
      };
    }, { api: api.port, live: live.port, beside: beside.port });
    assert.deepEqual(got, { api: true, live: true, beside: false, besideSocket: false, outside: false, name: false, under: false });
    assert.deepEqual(hit, ['api', 'live socket']);
    const refused = [`127.0.0.1:${beside.port}`, `localhost:${beside.port}`, `tenant.localhost:${beside.port}`];
    assert.deepEqual([...new Set(asked)].sort(), [...refused, 'stream.outside.test'].sort());
    assert.deepEqual((await session.refused()).filter((x) => x.port !== 443).map((x) => `${x.host}:${x.port}`).sort(), [...refused].sort());
    assert.deepEqual((await session.refused()).filter((x) => x.port === 443).map((x) => x.host), ['stream.outside.test']);
  } finally { await session.close('ports'); await host.close(); for (const x of [api, live, beside]) shut(x.s); }
});

test('a name under the application, on the same port, is not the application', async () => {
  const port = new URL(home).port;
  behind([`localhost:${port}`]);
  allow = () => false; asked.length = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto(`http://localhost:${port}/`);
    assert.deepEqual(asked, []);
    await session.page().goto(`http://tenant.localhost:${port}/`);
    assert.deepEqual([...new Set(asked)], [`tenant.localhost:${port}`]);
  } finally { await session.close('under'); }
});

test('a request the runner makes beside the page still reaches the application', async () => {
  behind(own());
  allow = () => false; direct = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    assert.equal((await session.reach(`${home}/`)).status, 200);
    assert.ok(direct >= 1, 'Playwright asks the proxy for it, so the gate has to know the application');
  } finally { await session.close('reach'); }
});

test('what the inspection fetches to keep goes through the gate, with the word of this run', async () => {
  behind(own()); allow = () => false; tunnels.clear(); fetched.length = 0; script = '<script src="/kept.js"></script>';
  try {
    const { missing } = await inspectUI({ baseURL: home, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
    const forItself = fetched.filter((f) => !f.browser);
    assert.ok(forItself.length > 0, 'the inspection fetched the script for itself');
    assert.deepEqual(forItself.filter((f) => !tunnels.has(f.from)), [], 'and never around the gate');
    assert.deepEqual(missing.filter((m) => m.includes('could not be kept')), []);
  } finally { script = ''; }
});

// What a project sees on its first run after the browser came under the rules. The
// hosts are the real ones and nothing is sent to them: the stand in refuses.
const FIRST_RUNS: Record<string, { page: string; does: string; expect: string; host: string; throws?: boolean }> = {
  'a sign in that Clerk draws': {
    page: '<h1>Notes</h1><div id="app"></div><script src="https://happy-hippo-1.clerk.accounts.dev/npm/@clerk/clerk-js@5/dist/clerk.browser.js"></script>',
    does: 'Sign in to the notes.', expect: 'Invoices for October', host: 'happy-hippo-1.clerk.accounts.dev',
  },
  'a sign in on a page of Auth0': {
    page: '<h1>Notes</h1><a href="https://acme.us.auth0.com/authorize?client_id=1">Log in</a>',
    does: 'Log in to the notes.', expect: 'Invoices for October', host: 'acme.us.auth0.com',
  },
  'a payment form that Stripe draws': {
    page: '<h1>Checkout</h1><form id="f"><div id="card"></div></form><script src="https://js.stripe.com/v3/"></script><script>Stripe("x").elements().create("card").mount("#card"); document.getElementById("f").append(Object.assign(document.createElement("button"), { textContent: "Pay" }));</script>',
    does: 'Pay for the order.', expect: 'Thank you', host: 'js.stripe.com', throws: true,
  },
  'a framework from a CDN': {
    page: '<div id="app">{{ greeting }}</div><script src="https://cdn.jsdelivr.net/npm/vue@3.5.13/dist/vue.global.prod.js"></script><script>Vue.createApp({ data: () => ({ greeting: "Hello shop" }) }).mount("#app")</script>',
    does: 'Open the shop.', expect: 'Hello shop', host: 'cdn.jsdelivr.net', throws: true,
  },
};
for (const [name, c] of Object.entries(FIRST_RUNS)) {
  test(`${name}: the engine is told the host and that the page needed it`, async () => {
    const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<!doctype html><title>x</title><meta name="viewport" content="width=device-width">${c.page}<link rel="stylesheet" href="data:text/css,"><img alt="" src="https://pixel.example/a.png">`); });
    const at = `http://127.0.0.1:${await listen(site, '127.0.0.1')}`;
    behind([new URL(at).host]);
    allow = () => false;
    try {
      const [result] = await runAll({
        baseURL: at, artifacts: dir, personas: [], attempts: 1, headless: true,
        workflows: [{ name: 'first', description: c.does, expect: [c.expect], startPath: '/', maxSteps: 3 }],
      } as Parameters<typeof runAll>[0]);
      console.log(`FIRST RUN | ${name} | ${result!.outcome.verdict} | ${result!.outcome.detail}`);
      assert.notEqual(result!.outcome.verdict, 'pass');
      assert.deepEqual(result!.refused?.map((x) => [x.host, x.needed]), [[c.host, 'yes']], 'and a picture is not what stopped it');
      const ui = await inspectUI({ baseURL: at, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
      console.log(`INSPECTED | ${name} | ${ui.findings.filter((f) => f.severity === 'defect').map((f) => `${f.kind} without ${f.measured['without']}`).join('; ')}`);
      // Only a finding that comes from the refused host names it. A blank page does not.
      for (const f of ui.findings) {
        if (f.kind === 'broken_image') assert.equal(f.measured['without'], 'pixel.example');
        else if (f.kind !== 'uncaught_error' && f.kind !== 'dead_control') assert.equal(f.measured['without'], undefined, f.kind);
      }
      const threw = ui.findings.filter((f) => f.kind === 'uncaught_error');
      assert.equal(threw.length > 0, c.throws ?? false);
      for (const f of threw) assert.equal(f.measured['without'], c.host, f.detail);
    } finally { shut(site); }
  });
}

/** onPage opens one page of its own at a name, and says what it was refused. */
/** until is what a test waits for beyond that moment, because a busy machine can take longer.
 *  What does not come within ten seconds is judged as it is. */
async function onPage(html: string, at = '127.0.0.1', then?: (page: import('playwright').Page) => Promise<unknown>, until: (got: readonly RefusedRequest[]) => boolean = () => true): Promise<RefusedRequest[]> {
  const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<!doctype html><title>x</title><h1>Shop</h1>${html}`); });
  const port = await listen(site, '127.0.0.1');
  behind([`${at}:${port}`]);
  const host = new BrowserHost();
  const session = await Session.open({ artifacts: dir, host });
  try {
    await session.page().goto(`http://${at}:${port}/`);
    await then?.((await host.get()).contexts()[0]!.pages()[0]!);
    await new Promise((ok) => setTimeout(ok, 700));
    const end = Date.now() + 10_000; let got = await session.refused();
    while (!until(got) && Date.now() < end) { await new Promise((ok) => setTimeout(ok, 100)); got = await session.refused(); }
    return got;
  } finally { await session.close('page'); await host.close(); shut(site); }
}

test('what a page needed is told from what it did without', async () => {
  allow = () => false;
  const late = (src: string) => `<script async src="${src}"></script>`;
  const needed = async (html: string, at?: string) => Object.fromEntries((await onPage(html, at)).map((x) => [x.host, x.needed]));
  assert.deepEqual(await needed(late('https://cdn.shop.localhost/app.js') + late('https://tracker.test/t.js'), 'shop.localhost'),
    { 'cdn.shop.localhost': 'yes', 'tracker.test': 'unknown' }, 'a name of the application\'s own, and a tracker');
  assert.deepEqual(await needed('<script src="https://lib.test/a.js"></script>'), { 'lib.test': 'unknown' }, 'that the page asked for it shows nothing');
  assert.deepEqual(await needed(late('https://js.stripe.com/v3/')), { 'js.stripe.com': 'yes' }, 'a payment form');
  assert.deepEqual(await needed(late('https://x.test/chart.js') + '<script>setTimeout(() => { Chart.draw(); }, 50)</script>'), { 'x.test': 'yes' }, 'an error names it');
  assert.deepEqual(await needed(late('https://x.test/chart.js') + '<script>setTimeout(() => { total.sum(); }, 50)</script>'), { 'x.test': 'unknown' }, 'a bug beside it does not');
  assert.deepEqual(await needed('<script>fetch("https://data.test/x").catch(() => 0); fetch("https://beat.test/x", { method: "POST", mode: "no-cors", body: "1" }).catch(() => 0); fetch("https://plausible.io/x").catch(() => 0)</script><script src="https://www.googletagmanager.com/gtag/js"></script>'),
    { 'data.test': 'unknown', 'beat.test': 'unknown', 'plausible.io': 'unknown', 'www.googletagmanager.com': 'unknown' }, 'what only measures is never what a page needed');
  assert.deepEqual(await needed('<iframe width="300" height="200" src="https://seen.test/"></iframe><iframe width="0" height="0" style="display:none" src="https://unseen.test/"></iframe>'),
    { 'seen.test': 'yes', 'unseen.test': 'unknown' });
  assert.deepEqual((await onPage('<iframe width="300" height="200" src="https://seen.test/"></iframe>')).map((x) => x.kind), ['frame']);
  assert.deepEqual(await needed('<img alt="" src="https://picture.test/a.png">'), {});
  assert.deepEqual(await needed('<script>fetch("https://api.shop.localhost/x").catch(() => 0)</script>', 'shop.localhost'), { 'api.shop.localhost': 'yes' }, 'data from a name of its own');
});

test('every hop of a redirect is asked about, whatever carries it', async () => {
  allow = (h) => h === 'allowed.test';
  for (const status of [301, 302, 303, 307, 308]) for (const method of ['get', 'post']) for (const target of ['_self', '_blank']) {
    // The browser drops what it sends when a container starts or stops beside this test. It
    // says so, and only then is the form sent again.
    let dropped = true; let got: RefusedRequest[] = [];
    for (let tries = 0; dropped && tries < 5; tries++) {
      arrived.clear(); asked.length = 0; dropped = false;
      got = await onPage(`<form method="${method}" target="${target}" action="http://allowed.test/hop${status}"><input name="a" value="1"></form>`, '127.0.0.1', (page) => {
        page.context().on('requestfailed', (r) => { dropped ||= MACHINE.test(r.failure()?.errorText ?? ''); });
        return page.evaluate(() => { document.querySelector('form')!.submit(); });
      }, (list) => dropped || list.some((x) => x.host === 'refused.test'));
    }
    const which = `${status} ${method} ${target}`;
    assert.deepEqual([...arrived], [`/hop${status}`], which);
    assert.ok(asked.includes('refused.test'), which);
    assert.deepEqual(hosts(got), ['refused.test'], which);
  }
});

test('a socket that is the first thing a page opens gets through where the rules allow it', async () => {
  allow = (h) => h === 'sock.test'; arrived.clear(); asked.length = 0;
  const got = await onPage('<script>new WebSocket("ws://sock.test/first"); new WebSocket("wss://sock.test/second"); new WebSocket("wss://shut.test/"); new WebSocket("ws://shut-too.test/")</script>');
  assert.ok(arrived.has('/first'));
  assert.equal(asked.filter((h) => h === 'sock.test').length >= 2, true, 'wss is asked for as well');
  assert.deepEqual(hosts(got), ['shut-too.test', 'shut.test']);
});

test('nobody without the password is let through, and the password is in nothing that is kept', async () => {
  behind(own()); allow = () => true; arrived.clear();
  const status = await new Promise<number>((ok, no) => { const g = new URL(door); request({ host: g.hostname, port: g.port, path: 'http://allowed.test/stranger' }, (r) => { r.resume(); ok(r.statusCode!); }).on('error', no).end(); });
  assert.equal(status, 407);
  assert.ok(!arrived.has('/stranger'));
  const session = await Session.open({ artifacts: dir });
  let evidence: Awaited<ReturnType<Session['close']>>;
  try {
    await session.page().goto('http://allowed.test/kept');
    await session.page().goto(home);
  } finally { evidence = await session.close('kept'); }
  assert.ok(arrived.has('/kept'), 'and with it, it is');
  // Windows has no unzip, and its own tar reads the same archive.
  const windows = process.platform === 'win32';
  const tar = join(process.env.SystemRoot ?? 'C:\\Windows', 'System32', 'tar.exe');
  const read = (list: boolean) => execFileSync(windows ? tar : 'unzip', [windows ? (list ? '-tf' : '-xOf') : (list ? '-t' : '-p'), evidence!.trace!], { maxBuffer: 1 << 28 }).toString('latin1');
  const trace = read(false);
  assert.ok(trace.includes('/kept'), 'the trace was read');
  assert.match(read(true), windows ? /trace\.network/ : /No errors detected/, 'another program reads it too');
  assert.ok(/proxy-authorization/i.test(trace), 'the header is there, so there was something to take out');
  for (const secret of [password, username, said.slice(6)]) {
    assert.ok(!trace.includes(secret), 'the trace is an artifact that people pass on');
    assert.ok(!JSON.stringify([evidence!, gateAnswer()]).includes(secret));
  }
});

test('a trace that cannot be cleaned is not kept', async () => {
  const path = join(dir, 'bad.zip');
  writeFileSync(path, 'not an archive');
  assert.equal(await cleanTrace(path, ['x']), false);
  assert.equal(existsSync(path), false);
  writeFileSync(path, 'left alone');
  assert.equal(await cleanTrace(path, []), true);
  assert.equal(readFileSync(path, 'utf8'), 'left alone');
});

test('a page the sidecar could not reach is told apart from the application', async () => {
  const dead = createServer((_req, res) => { res.writeHead(502); res.end('not reached'); });
  const port = await listen(dead, '127.0.0.1');
  useGate({ proxy: `http://127.0.0.1:${port}`, own: own() });
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto('http://private.test/');
    assert.deepEqual(await session.refused(), [{ host: 'private.test', port: 80, kind: 'document', needed: 'yes' }]);
  } finally { await session.close('dead'); shut(dead); }
});

test('an application cannot call its own answer the gate\'s', async () => {
  behind(own()); allow = () => false;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto(`${home}/liar`);
    assert.deepEqual(await session.refused(), []);
  } finally { await session.close('liar'); }
  assert.ok(ownAddress(`${home}/x`) && ownAddress('about:blank') && !ownAddress('http://127.0.0.1:1/') && !ownAddress('https://x.test/'));
  useGate(undefined);
  assert.ok(ownAddress('https://x.test/'));
});

test('the engine is told that the gate was used and what each session was refused', async () => {
  useGate(undefined);
  assert.deepEqual(gateAnswer(), {});
  behind(own()); allow = () => false;
  const session = await Session.open({ artifacts: dir });
  await session.page().goto('http://nowhere.test/');
  await session.close('explore-look');
  assert.deepEqual(gateAnswer(), { gate: { used: true, refused: { 'explore-look': [{ host: 'nowhere.test', port: 80, kind: 'document', needed: 'yes' }] } } });
});

test('a finding names a host only when it comes from that host', () => {
  const lacking = new Map([['/pay', new Map([['https://js.stripe.com/v3/', { host: 'js.stripe.com', script: true }], ['https://www.googletagmanager.com/gtm.js', { host: 'www.googletagmanager.com', script: true }], ['https://pics.test/a.png', { host: 'pics.test', script: false }]])]]);
  const on = (kind: string, detail: string, measured = {}) => without({ kind, url: 'http://127.0.0.1:1/pay?x=1', detail, measured }, lacking).without;
  assert.equal(on('uncaught_error', 'Stripe is not defined.'), 'js.stripe.com');
  assert.equal(on('uncaught_error', 'total is not defined.'), undefined);
  assert.equal(on('uncaught_error', "Cannot read properties of undefined (reading 'x')"), undefined);
  assert.equal(on('blank_page', 'Stripe is not defined.'), undefined);
  assert.equal(on('dead_control', 'Nothing happens.', { wired: 'yes' }), undefined, 'its own code ran');
  assert.equal(on('dead_control', 'Nothing happens.', { wired: 'no' }), 'js.stripe.com', 'and a tag manager wires nothing');
  assert.equal(on('broken_image', '', { source: 'https://pics.test/a.png' }), 'pics.test');
  assert.equal(on('broken_image', '', { source: 'http://127.0.0.1:1/b.png' }), undefined);
  assert.ok(names('$ is not a function', 'https://code.test/jquery.min.js'));
});

test('a redirect found by the inspection leads nowhere outside', async () => {
  const site = createServer((req, res) => {
    if (req.url === '/away') { res.writeHead(302, { location: `${out}/inspected-hop` }); return void res.end(); }
    res.setHeader('content-type', 'text/html'); res.end('<!doctype html><title>Shop</title><h1>Shop</h1><a href="/away">Partner</a><script>fetch("/away").catch(() => 0)</script>');
  });
  const port = await listen(site, '127.0.0.1');
  behind([`127.0.0.1:${port}`]); allow = () => false; arrived.clear(); asked.length = 0;
  try {
    await inspectUI({ baseURL: `http://127.0.0.1:${port}`, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
    assert.deepEqual([...arrived], []);
    assert.ok(asked.includes(ip), 'the plain read was followed, and the gate was asked');
  } finally { shut(site); }
});

test('no name a page mentions is looked up on this machine', async () => {
  // Chromium's own log of its resolver. Playwright turns hints off with one of its
  // arguments, so the control puts them back, and the browser as it is started comes last.
  const lookups = async (args: string[], proxy: ReturnType<typeof throughGate>, hints: boolean) => {
    const log = join(dir, 'net.json');
    const browser = await chromium.launch({ args: [...args, `--log-net-log=${log}`, '--net-log-capture-mode=Everything'], ...(hints ? { ignoreDefaultArgs: ['--disable-background-networking'] } : {}) });
    try {
      const page = await (await browser.newContext(proxy)).newPage();
      await page.goto(`${home}/hints`);
      await page.evaluate(() => fetch('https://fetch-hint.test/').catch(() => 0));
      await page.waitForTimeout(1_500);
    } finally { await browser.close(); }
    const { constants, events } = JSON.parse(readFileSync(log, 'utf8')) as { constants: { logEventTypes: Record<string, number> }; events: { type: number; params?: unknown }[] };
    const resolver = new Set(Object.entries(constants.logEventTypes).filter(([n]) => n.startsWith('HOST_RESOLVER')).map(([, v]) => v));
    const text = JSON.stringify(events.filter((e) => resolver.has(e.type)));
    return ['dns-prefetch', 'preconnect', 'fetch'].filter((rel) => text.includes(`${rel}-hint.test`));
  };
  const seen = { hints: await lookups([], {}, true), plain: await lookups([], {}, false) };
  console.log('LOOKED UP WITHOUT THE GATE', JSON.stringify(seen));
  assert.ok(seen.hints.includes('fetch') && seen.plain.includes('fetch'), 'a lookup can be seen');
  behind(own()); allow = () => false;
  assert.deepEqual(await lookups(gateArgs(), throughGate(), true), []);
  assert.deepEqual(await lookups(gateArgs(), throughGate(), false), []);
});

test('the inspection says whether a control that does nothing has code of its own', async () => {
  const page = (script: string) => `<!doctype html><html lang="en"><title>Profile</title><h1>Your profile</h1><button type="button" id="save">Save profile</button>${script}</html>`;
  for (const [script, wired] of [['', 'no'], ['<script>document.getElementById("save").addEventListener("click", () => {});</script>', 'yes'],
    ['<script>document.getElementById("save")["__reactProps$x"] = { onClick() {} };</script>', 'yes']] as const) {
    const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(page(script)); });
    const port = await listen(site, '127.0.0.1'); useGate(undefined);
    try {
      const ui = await inspectUI({ baseURL: `http://127.0.0.1:${port}`, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 25_000 } as Parameters<typeof inspectUI>[0]['doc'] });
      const dead = ui.findings.filter((f) => f.kind === 'dead_control');
      assert.ok(dead.length > 0, `it was found: ${script}`);
      assert.equal(dead[0]!.measured['wired'], wired, script);
    } finally { shut(site); }
  }
});
