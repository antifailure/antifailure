// What an exploration makes of somebody else's site, in a real browser: a second
// server on another host name, made up and pointed at this machine, so nothing
// here can reach the internet. What may be reached at all is the egress rules'
// business. Here everything may be, which is the harder case.
import { after, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, request, type Server } from 'node:http';
import { connect } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { explore, type Exploration } from '../src/explore.ts';
import { gateAnswer, gateArgs, useGate } from '../src/gate.ts';

const host = new BrowserHost({
  launch: (o) => chromium.launch({ ...o, args: ['--host-resolver-rules=MAP *.test 127.0.0.1'] }),
});
after(() => host.close());

const listen = (server: Server) => new Promise<number>((resolve) => {
  server.listen(0, '127.0.0.1', () => {
    const at = server.address();
    resolve(typeof at === 'object' && at ? at.port : 0);
  });
});

/** outsider is somebody else's server, and everything that reached it. */
async function outsider() {
  const hits: string[] = [];
  const server = createServer((req, res) => {
    hits.push(`${req.method} ${req.url}`);
    res.setHeader('access-control-allow-origin', '*');
    if (req.url === '/refused') { res.writeHead(403).end(); return; }
    if (req.url === '/app.js') { res.setHeader('content-type', 'text/javascript'); res.end('window.got = true;'); return; }
    res.setHeader('content-type', 'text/html');
    res.end('<title>Outside</title><p>OUTSIDE-MARK</p><label>Email<input></label><button></button>');
  });
  server.on('upgrade', (req, socket) => { hits.push(`WS ${req.url}`); socket.destroy(); });
  const port = await listen(server);
  return { hits, at: `outside.test:${port}`, close: () => { server.closeAllConnections(); server.close(); } };
}

/** visit explores an application whose front page is body, and says what came
 *  of it and what reached the outsider. */
async function visit(
  body: (outside: string) => string,
  more: { maxSteps?: number } = {},
): Promise<{ x: Exploration; hits: string[] }> {
  const outside = await outsider();
  const app = createServer((req, res) => {
    if (req.url === '/away') {
      res.writeHead(302, { location: `http://${outside.at}/redirected` });
      res.end();
      return;
    }
    res.setHeader('content-type', req.url === '/worker.js' ? 'text/javascript' : 'text/html');
    if (req.url === '/worker.js') res.end(`fetch('http://${outside.at}/worker')`);
    else if (req.url === '/inside') res.end('<title>Inside</title><p>Our own page.</p><a href="/">Home</a>');
    else res.end(`<title>Home</title><p>Welcome to the report shelf.</p><a href="/inside">Inside</a>${body(outside.at)}`);
  });
  const port = await listen(app);
  try {
    const [x] = await explore({
      baseURL: `http://127.0.0.1:${port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')),
      personas: [],
      // Nothing here is about time, so a busy machine is not a finding.
      goals: [{ name: 'g', goal: 'Buy the quarterly report.', seed: 's', maxSteps: more.maxSteps ?? 8, slowMs: 60_000 }],
      open: (options) => Session.open({ ...options, host }),
    });
    assert.equal(x!.outcome.cause, 'explored', x!.outcome.detail);
    return { x: x!, hits: outside.hits };
  } finally {
    app.closeAllConnections(); app.close(); outside.close();
  }
}

const WAYS: Record<string, (outside: string) => string> = {
  'a link': (o) => `<a href="http://${o}/link">Leave</a>`,
  'a redirect': () => '<a href="/away">Leave</a>',
  'a popup that redirects': () => '<a href="/away" target="_blank">Leave</a>',
  'a window a script opens': (o) => `<button onclick="window.open('http://${o}/window')">Leave</button>`,
  'a form post': (o) => `<form method="post" action="http://${o}/post"><button>Leave</button></form>`,
};
for (const [way, body] of Object.entries(WAYS)) {
  test(`${way} to somebody else is listed, and nothing there is read, typed into or judged`, { timeout: 120_000 }, async () => {
    const { x, hits } = await visit(body);
    assert.ok(hits.length > 0, 'the control: the other site was there to be read');
    assert.ok(x.journey.some((m) => m.kind === 'click' && m.control === 'Leave'), 'it was pressed');
    assert.ok(!x.journey.some((m) => m.kind === 'fill'));
    assert.ok(x.visited.includes('/inside'), 'a link of our own still works');
    assert.deepEqual([...x.visited].sort(), ['/', '/inside']);
    assert.equal(x.missing.filter((m) => m.includes('"Leave" on / leads to outside.test')).length, 1, x.missing.join(' | '));
    assert.deepEqual(x.findings, []);
    assert.ok(!JSON.stringify(x.evidence).includes('OUTSIDE-MARK'));
  });
}

test('a link that opens our own page in a new tab did something, and a dead button did not', { timeout: 120_000 }, async () => {
  const { x } = await visit(() => '<a href="/inside" target="_blank">Guide</a><button>Dead</button>');
  assert.ok(x.journey.some((m) => m.kind === 'click' && m.control === 'Guide'), 'it was pressed');
  assert.deepEqual(x.findings.filter((f) => f.kind === 'no_effect').map((f) => f.control), ['Dead']);
});

// Port 1 answers nobody, which is what a refused host looks like to a page.
const REFUSED: Record<string, string> = {
  script: '<script src="http://outside.test:1/app.js"></script>',
  data: "<script>fetch('http://outside.test:1/data').catch(() => {})</script>",
  socket: "<script>new WebSocket('ws://outside.test:1/socket')</script>",
};
for (const [part, tag] of Object.entries(REFUSED)) {
  test(`a page that did not get its ${part} from another site is not judged`, { timeout: 120_000 }, async () => {
    const { x } = await visit(() => `<button>Dead</button>${tag}`);
    assert.deepEqual(x.findings, []);
    assert.equal(x.missing.filter((m) => m.includes('did not get a part of itself from outside.test')).length, 1, x.missing.join(' | '));
  });
}

test('a page whose data was refused with an answer is not judged either', { timeout: 120_000 }, async () => {
  const { x } = await visit((o) => `<button>Dead</button><script>fetch('http://${o}/refused')</script>`);
  assert.deepEqual(x.findings, []);
  assert.equal(x.missing.filter((m) => m.includes('did not get a part of itself from outside.test')).length, 1, x.missing.join(' | '));
});

test('a page that got its script, or only missed a picture and a font, is judged', { timeout: 120_000 }, async () => {
  for (const tag of [(o: string) => `<script src="http://${o}/app.js"></script>`,
    () => '<style>@font-face{font-family:F;src:url(http://outside.test:1/f.woff2)}p{font-family:F}</style><img alt="" src="http://outside.test:1/i.png">']) {
    const { x } = await visit((o) => `<button>Dead</button>${tag(o)}`);
    assert.deepEqual(x.findings.filter((f) => f.kind === 'no_effect').map((f) => f.control), ['Dead'], x.missing.join(' | '));
  }
});

test('a page that leaves by itself after a delay is not judged or kept', { timeout: 240_000 }, async () => {
  let reached = 0;
  for (const ms of [0, 40, 400, 520, 640, 900]) {
    const { x, hits } = await visit(
      (o) => `<button>Wait</button><script>setTimeout(() => { location.href = 'http://${o}/later' }, ${ms})</script>`,
      { maxSteps: 5 },
    );
    reached += hits.length;
    assert.ok(!JSON.stringify([x.evidence, x.findings]).includes('OUTSIDE-MARK'), `${ms} ms`);
    assert.ok(!x.findings.some((f) => f.kind === 'unnamed_control'), `${ms} ms: ${JSON.stringify(x.findings)}`);
    assert.ok(!x.journey.some((m) => m.kind === 'fill'), `${ms} ms`);
    assert.ok(x.visited.every((u) => !u.includes('later')), `${ms} ms: ${x.visited.join(' ')}`);
  }
  assert.ok(reached > 0, 'the control: the outside page really was reached');
});

test('what was captured says where it came from, and no value from the address', { timeout: 120_000 }, async () => {
  const app = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end('<p>Hello</p>'); });
  const base = `http://127.0.0.1:${await listen(app)}`;
  const look = async (application?: string) => {
    const s = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')), host, ...(application ? { application } : {}) });
    await s.page().goto(`${base}/in?token=PLANTED0123#PLANTED0123`);
    await s.snapshot();
    return s.close('x');
  };
  try {
    const kept = await look(base);
    assert.equal(kept.dom.length, 1);
    assert.deepEqual(kept.domFrom, [{ url: '/in?token=' }]);
    assert.equal(kept.responses.length, 1);
    assert.deepEqual(kept.responsesFrom, [{ method: 'GET', url: '/in?token=' }]);
    const workflow = await look();
    assert.equal('domFrom' in workflow || 'responsesFrom' in workflow, false, 'a workflow carries neither');
  } finally { app.closeAllConnections(); app.close(); }
});

// Behind the egress rules, which is how the engine starts every browser. The
// stand in refuses as the sidecar does, and carries on for a host with a rule.

interface Gate { readonly asked: string[]; readonly heard: string[]; readonly close: () => Promise<void>; readonly host: BrowserHost }

/** gate puts every browser opened from here on behind the rules. */
async function gate(own: string, allow: readonly string[] = []): Promise<Gate> {
  const asked: string[] = []; const heard: string[] = [];
  const server = createServer((req, res) => {
    const to = new URL(req.url!); asked.push(to.host);
    const body: Buffer[] = [];
    req.on('data', (b: Buffer) => body.push(b)).on('end', () => {
      heard.push(`${req.url} ${Buffer.concat(body).toString()}`);
      if (!allow.includes(to.hostname)) {
        res.writeHead(403, { 'x-antifailure-decision': 'block', 'content-type': 'text/html' }).end();
        return;
      }
      const on = request({ host: '127.0.0.1', port: to.port, path: to.pathname + to.search, method: req.method, headers: req.headers },
        (got) => { res.writeHead(got.statusCode!, got.headers); got.pipe(res); });
      on.end(Buffer.concat(body));
    });
  });
  server.on('connect', (req, socket) => {
    const [name, port] = req.url!.split(':'); asked.push(req.url!);
    socket.on('error', () => undefined);
    if (!allow.includes(name!)) { socket.end('HTTP/1.1 403 Forbidden\r\n\r\n'); return; }
    const on = connect(Number(port), '127.0.0.1', () => { socket.write('HTTP/1.1 200 OK\r\n\r\n'); on.pipe(socket).pipe(on); });
    on.on('error', () => socket.destroy());
  });
  useGate({ proxy: `http://127.0.0.1:${await listen(server)}`, own: [own] });
  const walled = new BrowserHost({
    launch: (o) => chromium.launch({ ...o, args: [...gateArgs(), '--host-resolver-rules=MAP *.test 127.0.0.1'] }),
  });
  return { asked, heard, host: walled, close: async () => { useGate(undefined); await walled.close(); server.closeAllConnections(); server.close(); } };
}

const EVERY = (o: string) => `
  <a href="http://${o}/link">Link</a> <a href="/away">Redirect</a> <a href="/away?popup" target="_blank">Popup</a>
  <button type="button" onclick="window.open('http://${o}/window')">Window</button>
  <form method="post" action="http://${o}/post"><button>Post</button></form>
  <link rel="preconnect" href="http://${o}"><link rel="stylesheet" href="http://${o}/style">
  <img alt="" src="http://${o}/image"><script src="http://${o}/script"></script>
  <script>fetch('http://${o}/data').catch(() => {}); new WebSocket('ws://${o}/socket'); new Worker('/worker.js');
  navigator.sendBeacon('http://${o}/beacon', 'x')</script>`;
const ARRIVES = ['GET /link', 'GET /redirected', 'GET /window', 'POST /post', 'GET /style', 'GET /image', 'GET /script',
  'GET /data', 'WS /socket', 'GET /worker', 'POST /beacon'];

for (const ruled of [false, true]) {
  test(ruled ? 'with a rule for it, every way out arrives' : 'without a rule, no way out arrives, not even a connection', { timeout: 180_000 }, async () => {
    const hits: string[] = []; let connections = 0;
    const outside = createServer((req, res) => { hits.push(`${req.method} ${req.url}`); res.setHeader('access-control-allow-origin', '*'); res.end('<p>Outside</p>'); });
    outside.on('connection', () => { connections++; });
    outside.on('upgrade', (req, socket) => { hits.push(`WS ${req.url}`); socket.destroy(); });
    const o = `outside.test:${await listen(outside)}`;
    const app = createServer((req, res) => {
      if (req.url!.startsWith('/away')) { res.writeHead(302, { location: `http://${o}/redirected` }).end(); return; }
      res.setHeader('content-type', req.url === '/worker.js' ? 'text/javascript' : 'text/html');
      res.end(req.url === '/worker.js' ? `fetch('http://${o}/worker')` : `<title>Home</title><p>The report shelf.</p>${EVERY(o)}`);
    });
    const at = `127.0.0.1:${await listen(app)}`;
    const g = await gate(at, ruled ? ['outside.test'] : []);
    try {
      const [x] = await explore({
        baseURL: `http://${at}`, artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')), personas: [],
        goals: [{ name: 'g', goal: 'Buy the quarterly report.', seed: 's', maxSteps: 14, slowMs: 60_000 }],
        open: (options) => Session.open({ ...options, host: g.host }),
      });
      assert.equal(x!.outcome.cause, 'explored', x!.outcome.detail);
      for (const c of ['Link', 'Redirect', 'Popup', 'Window', 'Post']) {
        assert.ok(x!.journey.some((m) => m.kind === 'click' && m.control === c), `${c} was pressed`);
        assert.equal(x!.missing.filter((m) => m.includes(`"${c}" on / leads to outside.test`)).length, 1, `${c}: ${x!.missing.join(' | ')}`);
      }
      assert.deepEqual(x!.visited, ['/']);
      assert.deepEqual(x!.findings, []);
      if (ruled) assert.deepEqual(ARRIVES.filter((way) => !hits.includes(way)), []);
      else { assert.deepEqual(hits, []); assert.equal(connections, 0); assert.ok(g.asked.length >= ARRIVES.length, 'the control: the rules were asked'); }
    } finally { await g.close(); for (const s of [app, outside]) { s.closeAllConnections(); s.close(); } }
  });
}

test('a link to another port of this machine that the rules refuse is a way out, not a dead end', { timeout: 120_000 }, async () => {
  const other = await outsider();
  const port = other.at.split(':')[1];
  const app = createServer((_req, res) => { res.setHeader('content-type', 'text/html'); res.end(`<p>The report shelf.</p><a href="http://127.0.0.1:${port}/x">Other</a><a href="/">Home</a>`); });
  const at = `127.0.0.1:${await listen(app)}`;
  const g = await gate(at);
  try {
    const [x] = await explore({
      baseURL: `http://${at}`, artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')), personas: [],
      goals: [{ name: 'g', goal: 'Buy the quarterly report.', seed: 's', maxSteps: 6, slowMs: 60_000 }],
      open: (options) => Session.open({ ...options, host: g.host }),
    });
    assert.deepEqual(x!.findings, []);
    assert.deepEqual(x!.visited, ['/']);
    assert.equal(x!.missing.filter((m) => m.includes('"Other" on / leads to 127.0.0.1')).length, 1, x!.missing.join(' | '));
    assert.deepEqual(other.hits, []);
  } finally { other.close(); await g.close(); app.closeAllConnections(); app.close(); }
});

const PASSWORD = 'correct-horse-battery';
const FORM = '<form method="post"><label>Email<input name="e"></label><label>Password<input name="p" type="password"></label><button>Sign in</button></form>';

/** filed is what the runner tells the engine the rules kept the exploration from. The
 *  engine writes the rule to add out of it. */
const filed = () => gateAnswer().gate!.refused['explore-g'] ?? [];

/** signInOutside signs a persona in to an application that keeps its sign in on
 *  another site. */
async function signInOutside(o: { allow?: string[]; secure?: boolean } = {}) {
  const posted: string[] = []; let home = '';
  const other = createServer((req, res) => {
    const body: Buffer[] = [];
    req.on('data', (b: Buffer) => body.push(b)).on('end', () => {
      if (req.method === 'POST') { posted.push(Buffer.concat(body).toString()); res.writeHead(303, { location: `http://${home}/back` }).end(); return; }
      res.setHeader('content-type', 'text/html'); res.end(FORM);
    });
  });
  const outside = `outside.test:${await listen(other)}`;
  const app = createServer((req, res) => {
    if (req.url === '/back') { res.writeHead(302, { location: '/', 'set-cookie': 's=1; Path=/' }).end(); return; }
    if (/s=1/.test(req.headers.cookie ?? '')) { res.setHeader('content-type', 'text/html'); res.end('<p>Welcome back.</p><button>Sign out</button>'); return; }
    res.writeHead(302, { location: `http${o.secure ? 's' : ''}://${outside}/sign-in` }).end();
  });
  home = `127.0.0.1:${await listen(app)}`;
  const g = await gate(home, o.allow);
  const job = {
    baseURL: `http://${home}`, artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')),
    personas: [{ name: 'owner', email: 'owner@example.test', password: PASSWORD, login: 'password' as const }],
    open: (options: Parameters<typeof Session.open>[0]) => Session.open({ ...options, host: g.host }),
  };
  try {
    const [r] = await explore({ ...job, goals: [{ name: 'g', goal: 'Buy the quarterly report.', seed: 's', maxSteps: 2, slowMs: 60_000 }] });
    return { outcome: r!.outcome, posted, heard: g.heard, asked: g.asked, refused: filed(), port: Number(outside.split(':')[1]) };
  } finally { await g.close(); for (const s of [app, other]) { s.closeAllConnections(); s.close(); } }
}

for (const secure of [false, true]) {
  test(`an outside sign in${secure ? ' over https' : ''} without a rule sends no password, and the engine is told the host`, { timeout: 180_000 }, async () => {
    const { outcome, posted, heard, asked, refused, port } = await signInOutside({ secure });
    assert.equal(outcome.verdict, 'blocked', outcome.detail);
    assert.equal(outcome.cause, 'environment-incomplete', outcome.detail);
    assert.ok(asked.some((h) => h.startsWith('outside.test')), 'the control: the sign in did go there');
    assert.deepEqual(refused, [{ host: 'outside.test', port, kind: 'document', needed: 'yes' }]);
    assert.deepEqual(posted, []);
    assert.ok(!JSON.stringify([heard, outcome]).includes(PASSWORD));
  });
}
test('an outside sign in with a rule works', { timeout: 120_000 }, async () => {
  const { outcome, posted } = await signInOutside({ allow: ['outside.test'] });
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.equal(posted.length, 1);
  assert.ok(posted[0]!.includes(PASSWORD));
});

/** behind explores one page behind rules that allow nothing, and says what the engine
 *  is told was refused. */
async function behind(body: string) {
  const app = createServer((req, res) => {
    if (req.url === '/no') { res.writeHead(403, { 'x-antifailure-decision': 'block', 'content-type': 'text/html' }).end('<p>Not for you.</p><a href="/">Home</a>'); return; }
    res.setHeader('content-type', 'text/html'); res.end(`<title>Home</title><p>The report shelf.</p>${body}`);
  });
  const at = `127.0.0.1:${await listen(app)}`;
  const g = await gate(at);
  try {
    const [x] = await explore({
      baseURL: `http://${at}`, artifacts: mkdtempSync(join(tmpdir(), 'af-outside-')), personas: [],
      goals: [{ name: 'g', goal: 'Buy the quarterly report.', seed: 's', maxSteps: 6, slowMs: 60_000 }],
      open: (options) => Session.open({ ...options, host: g.host }),
    });
    assert.equal(x!.outcome.cause, 'explored', x!.outcome.detail);
    return { x: x!, refused: filed(), asked: g.asked };
  } finally { await g.close(); app.closeAllConnections(); app.close(); }
}

test('a link that was pressed is no gap in the setup, and a script the page lacks is', { timeout: 180_000 }, async () => {
  for (const link of ['<a href="http://outside.test/x" target="_blank">Leave</a>', '<a href="https://outside.test/x" target="_blank">Leave</a>', '<a href="http://outside.test/x">Leave</a>']) {
    const { x, refused, asked } = await behind(link);
    assert.ok(asked.some((h) => h.startsWith('outside.test')), 'the control: the rules were asked');
    assert.equal(x.missing.filter((m) => m.includes('"Leave" on / leads to outside.test')).length, 1, x.missing.join(' | '));
    assert.deepEqual(refused, [], link);
  }
  const { refused } = await behind('<script src="http://outside.test/app.js"></script><a href="http://outside.test/x" target="_blank">Leave</a>');
  assert.deepEqual(refused.map((r) => r.host), ['outside.test']);
});

test('a page that only lacks a script that measures is judged', { timeout: 120_000 }, async () => {
  const { x, asked } = await behind('<button>Dead</button><script src="http://www.googletagmanager.com/gtm.js"></script>');
  assert.ok(asked.some((host) => host === 'www.googletagmanager.com'), 'the control: the page asked for it');
  assert.deepEqual(x.findings.map((f) => `${f.kind} ${f.control}`), ['no_effect Dead'], x.missing.join(' | '));
});

test('a refusal the application sends itself is a page of its own', { timeout: 120_000 }, async () => {
  const { x } = await behind('<a href="/no">Members</a>');
  assert.ok(x.visited.includes('/no'), x.visited.join(' '));
  assert.deepEqual(x.missing.filter((m) => m.includes('leads to')), []);
});
