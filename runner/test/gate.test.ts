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
import { mkdtempSync, rmSync } from 'node:fs';
import { networkInterfaces, tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { run as runAll } from '../src/execute.ts';
import { throughGate, useGate, type Refused } from '../src/gate.ts';
import { inspectUI } from '../src/ui/inspect.ts';

const ip = Object.values(networkInterfaces()).flat().find((i) => i && !i.internal && i.family === 'IPv4' && !i.address.startsWith('169.254.'))?.address;
assert.ok(ip, 'this machine has no network address, so nothing here could be checked');
/** The same address as one number, which is how a rule about names is dodged. */
const number = String(ip.split('.').reduce((n, part) => n * 256 + Number(part), 0));

const listen = (s: Server, host: string) => new Promise<number>((ok) => s.listen(0, host, () => ok((s.address() as AddressInfo).port)));
const shut = (s: Server) => { s.closeAllConnections(); s.close(); };

const HERE = /^(?:127\.0\.0\.1|(?:.*\.)?localhost)$/;
const arrived = new Set<string>();
let direct = 0;
const asked: string[] = [];
let allow: (host: string) => boolean = () => false;
let outside: Server; let app: Server; let gate: Server; let udp: UDP;
let out = ''; let home = ''; let door = ''; let udpPort = 0;
const dir = mkdtempSync(join(tmpdir(), 'gate-'));

before(async () => {
  outside = createServer((req, res) => {
    arrived.add(new URL(req.url!, 'http://x').pathname);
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
    if (u.pathname === '/worker.js') { res.setHeader('content-type', 'text/javascript'); return void res.end('onmessage = (e) => { fetch(e.data, { mode: "no-cors" }).catch(() => {}); };'); }
    res.setHeader('content-type', 'text/html');
    res.end(u.pathname === '/buy' ? `<h1>Shop</h1><a href="https://login.outside.test/authorize">Continue</a>` : '<h1>Shop</h1>');
  });
  home = `http://127.0.0.1:${await listen(app, '127.0.0.1')}`;

  // Names end at the outside server too, so an allowed one has somewhere to go.
  const refuse = 'HTTP/1.1 403 Forbidden\r\nX-Antifailure-Decision: block\r\nContent-Length: 0\r\nConnection: close\r\n\r\n';
  gate = createServer((req: IncomingMessage, res) => {
    const u = new URL(req.url!); asked.push(HERE.test(u.hostname) ? u.host : u.hostname);
    if (!allow(u.hostname)) { res.writeHead(403, { ...(req.headers.origin ? { 'access-control-allow-origin': req.headers.origin } : {}), 'x-antifailure-decision': 'block', 'content-type': 'text/plain' }); return void res.end('Antifailure refused this request.'); }
    const on = request({ host: ip, port, path: u.pathname + u.search, method: req.method, headers: req.headers }, (r) => { res.writeHead(r.statusCode!, r.headers); r.pipe(res); });
    req.pipe(on);
  });
  gate.on('connect', (req, socket) => {
    const host = req.url!.replace(/:\d+$/, ''); asked.push(HERE.test(host) ? req.url! : host);
    socket.on('error', () => undefined);
    // As the engine's gate does for the application, and for nothing beside it.
    if (req.url === new URL(home).host) {
      direct++;
      const to = connect(Number(new URL(home).port), '127.0.0.1', () => { socket.write('HTTP/1.1 200 OK\r\n\r\n'); to.pipe(socket); socket.pipe(to); });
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

async function takeEveryWay(): Promise<{ refused: Refused }> {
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
    return { refused: session.refused() };
  } finally { await session.close('ways'); await host.close(); }
}

test('without a gate every way out arrives, so each of them can be seen', async () => {
  useGate(undefined);
  await takeEveryWay();
  assert.deepEqual([...WAYS, '/redirect', '/number', '/navigate'].filter((w) => !arrived.has(w)), []);
});

test('behind the gate no way out arrives, and each was put to it', async () => {
  useGate({ proxy: door, own: own() });
  allow = () => false;
  const { refused } = await takeEveryWay();
  assert.deepEqual([...arrived], []);
  assert.deepEqual(refused, { needed: [ip], local: [] });
  assert.ok(asked.length >= 10, `the gate was asked ${asked.length} times`);
  assert.deepEqual([...new Set(asked)], [ip], 'the number was read as the address it is');
});

test('a host the rules allow is reached, and the one it redirects to is asked about', async () => {
  useGate({ proxy: door, own: own() });
  allow = (h) => h === 'allowed.test';
  arrived.clear(); asked.length = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto('http://allowed.test/hop');
    assert.deepEqual([...arrived], ['/hop']);
    assert.deepEqual(asked.slice(0, 2), ['allowed.test', 'refused.test']);
    assert.deepEqual(session.refused().needed, ['refused.test']);
  } finally { await session.close('hop'); }
});

test('the address a cloud keeps its credentials on is asked about like any other', async () => {
  useGate({ proxy: door, own: own() });
  allow = () => false; asked.length = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    await session.page().goto('http://169.254.169.254/latest/meta-data/');
    assert.ok(asked.includes('169.254.169.254'), 'Chromium goes around a proxy for this range unless it is told not to');
    assert.deepEqual(session.refused().needed, ['169.254.169.254']);
  } finally { await session.close('metadata'); }
});

test('a host that is allowed and does not answer is not called refused', async () => {
  useGate({ proxy: door, own: own() });
  allow = () => true;
  const session = await Session.open({ artifacts: dir });
  try {
    // The far side speaks no TLS, so the tunnel opens and the page still fails.
    await assert.rejects(session.page().goto('https://quiet.test/'));
    assert.deepEqual(session.refused(), { needed: [], local: [] });
  } finally { await session.close('quiet'); }
});

test('a workflow that signs in on a refused page names the host and the rule to add', async () => {
  useGate({ proxy: door, own: own() });
  allow = () => false;
  const [result] = await runAll({
    baseURL: home, artifacts: dir, personas: [], attempts: 1, headless: true,
    workflows: [{ name: 'sign in', description: 'Continue to the sign in page.', expect: ['Welcome back'], startPath: '/buy', maxSteps: 3 }],
  } as Parameters<typeof runAll>[0]);
  assert.notEqual(result!.outcome.verdict, 'pass');
  assert.ok(result!.outcome.detail.startsWith('The egress rules kept the test browser from login.outside.test. If this workflow needs it, '
    + 'add - { host: login.outside.test, mode: allow } under egress.rules in antifailure.yaml.'), result!.outcome.detail);
});

test('the inspection of the interface goes through the gate as well', async () => {
  useGate({ proxy: door, own: own() });
  allow = () => false;
  const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<!doctype html><title>Shop</title><h1>Shop</h1><img alt="logo" src="${out}/inspected">`); });
  const port = await listen(site, '127.0.0.1');
  useGate({ proxy: door, own: [`127.0.0.1:${port}`] });
  arrived.clear(); asked.length = 0;
  try {
    await inspectUI({ baseURL: `http://127.0.0.1:${port}`, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
    assert.deepEqual([...arrived], []);
    assert.ok(asked.includes(ip), 'the page was opened and its picture asked for');
  } finally { shut(site); }
});

test('a browser nobody shares is started with the same limits, and so is the inspection\'s', async () => {
  useGate({ proxy: door, own: own() });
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
  useGate({ proxy: 'http://127.0.0.1:1', own: ['shop.preview.example:443', '127.0.0.1:4000'] });
  assert.deepEqual(throughGate().proxy!.bypass.split(','), ['<-loopback>', 'shop.preview.example:443', '127.0.0.1:4000']);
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
  useGate({ proxy: door, own: [...own(), `127.0.0.1:${api.port}`, `127.0.0.1:${live.port}`] });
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
    assert.deepEqual(session.refused(), { needed: ['stream.outside.test'], local: refused });
  } finally { await session.close('ports'); await host.close(); for (const x of [api, live, beside]) shut(x.s); }
});

test('a name under the application, on the same port, is not the application', async () => {
  const port = new URL(home).port;
  useGate({ proxy: door, own: [`localhost:${port}`] });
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
  useGate({ proxy: door, own: own() });
  allow = () => false; direct = 0;
  const session = await Session.open({ artifacts: dir });
  try {
    assert.equal((await session.reach(`${home}/`)).status, 200);
    assert.equal(direct, 1, 'Playwright asks the proxy for it, so the gate has to know the application');
  } finally { await session.close('reach'); }
});

// What a project sees on its first run after the browser came under the rules. The
// hosts are the real ones and nothing is sent to them: the stand in refuses.
const FIRST_RUNS = {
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
    does: 'Pay for the order.', expect: 'Thank you', host: 'js.stripe.com',
  },
  'a framework from a CDN': {
    page: '<div id="app">{{ greeting }}</div><script src="https://cdn.jsdelivr.net/npm/vue@3.5.13/dist/vue.global.prod.js"></script><script>Vue.createApp({ data: () => ({ greeting: "Hello shop" }) }).mount("#app")</script>',
    does: 'Open the shop.', expect: 'Hello shop', host: 'cdn.jsdelivr.net',
  },
};
for (const [name, c] of Object.entries(FIRST_RUNS)) {
  test(`${name}: the result opens with the host and the rule`, async () => {
    const site = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<!doctype html><title>x</title><meta name="viewport" content="width=device-width">${c.page}<link rel="stylesheet" href="data:text/css,"><img alt="" src="https://pixel.example/a.png">`); });
    const at = `http://127.0.0.1:${await listen(site, '127.0.0.1')}`;
    useGate({ proxy: door, own: [new URL(at).host] });
    allow = () => false;
    try {
      const [result] = await runAll({
        baseURL: at, artifacts: dir, personas: [], attempts: 1, headless: true,
        workflows: [{ name: 'first', description: c.does, expect: [c.expect], startPath: '/', maxSteps: 3 }],
      } as Parameters<typeof runAll>[0]);
      console.log(`FIRST RUN | ${name} | ${result!.outcome.verdict} | ${result!.outcome.detail}`);
      assert.notEqual(result!.outcome.verdict, 'pass');
      assert.ok(result!.outcome.detail.startsWith(`The egress rules kept the test browser from ${c.host}. If this workflow needs it, add - { host: ${c.host}, mode: allow } `), result!.outcome.detail);
      assert.ok(!result!.outcome.detail.includes('pixel.example'), 'a picture is not what stopped it');
      const ui = await inspectUI({ baseURL: at, artifacts: dir, personas: [], doc: { seed: 'gate', maxMs: 20_000 } as Parameters<typeof inspectUI>[0]['doc'] });
      console.log(`INSPECTED | ${name} | ${ui.findings.filter((f) => f.severity === 'defect').map((f) => `${f.kind} without ${f.measured['without']}`).join('; ')}`);
      // Every defect of a page that lacks what it was built on names what it lacks.
      for (const f of ui.findings.filter((x) => x.severity === 'defect')) assert.match(String(f.measured['without']), f.kind === 'broken_image' ? /^pixel\.example$/ : new RegExp(`^${c.host.replaceAll('.', '\\.')}$`), `${f.kind}: ${f.detail}`);
    } finally { shut(site); }
  });
}
