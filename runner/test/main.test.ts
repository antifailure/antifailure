import { driverFor } from '../src/drivers/driver.ts';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync, writeFileSync, readFileSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';
import type { Outcome } from '../src/verdict.ts';
import { checkSetup } from './platform-cases.ts';

// Nothing anywhere drove main.ts until this file existed, and that is how a
// defect that made `af explore` impossible on every machine survived.
//
// The engine marshals its job document from Go, where a nil slice becomes
// null and an empty one becomes []. The exploration path never sets
// `workflows`, so every `af explore` run sent `"workflows": null`, and
// main.ts read `doc.workflows.length` before it looked at the goals. The
// command exited AF-AGT-003 with a TypeError every time.
//
// Both halves worked. The runner's own suite tests `explore()` directly, and
// the one Go test that reaches a real subprocess replaces `node` with a shell
// script. The document between them was never sent by anything but the
// product, and the product is what broke.
//
// So this drives the real entry point with the real document shapes. It needs
// no browser: a document with no goals and no workflows must produce two empty
// lists and exit cleanly, which is exactly the line that used to throw.

const here = dirname(fileURLToPath(import.meta.url));
const main = join(here, '..', 'src', 'main.ts');

interface RunnerOutput {
  results: unknown[];
  explorations: unknown[];
}

async function runMain(doc: Record<string, unknown>, environment = process.env): Promise<{
  code: number | null;
  stdout: string;
  stderr: string;
}> {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-main-'));
  const child = spawn(process.execPath, ['--experimental-strip-types', main], {
    stdio: ['pipe', 'pipe', 'pipe'],
    env: environment,
  });
  let stdout = '';
  let stderr = '';
  child.stdout.setEncoding('utf8');
  child.stderr.setEncoding('utf8');
  child.stdout.on('data', (c: string) => {
    stdout += c;
  });
  child.stderr.on('data', (c: string) => {
    stderr += c;
  });
  child.stdin.end(JSON.stringify({ artifacts, headless: true, ...doc }));
  const code: number | null = await new Promise((resolve) => {
    child.on('close', (c) => resolve(c));
  });
  return { code, stdout, stderr };
}

test('a document whose workflows are null is a document with no workflows', async () => {
  // This is the exact shape Go sends for every exploration. Before the fix it
  // produced "TypeError: Cannot read properties of null (reading 'length')"
  // and no output at all, which the engine reports as AF-AGT-003.
  const { code, stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:1',
    workflows: null,
    goals: [],
    personas: null,
  });
  assert.equal(code, 0, `the runner exited ${code}: ${stderr}`);
  const doc = JSON.parse(stdout) as RunnerOutput;
  assert.deepEqual(doc.results, []);
  assert.deepEqual(doc.explorations, []);
});

test('a runner with no workflows does not claim it is using a model', async () => {
  const result = await runMain({
    base_url: 'http://127.0.0.1:1', workflows: [], goals: [], personas: [],
  }, { ...process.env, ANTHROPIC_API_KEY: 'AF_FAKE_UNUSED_MODEL_KEY' });
  if (result.code !== 0) throw new Error(result.stderr);
  assert.doesNotMatch(result.stderr, /reading pages with/);
});

test('a document with no workflows key at all is the same answer', async () => {
  const { code, stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:1',
    goals: [],
  });
  assert.equal(code, 0, `the runner exited ${code}: ${stderr}`);
  const doc = JSON.parse(stdout) as RunnerOutput;
  assert.deepEqual(doc.results, []);
  assert.deepEqual(doc.explorations, []);
});

test('a saved report is not a job, even with an output directory', async () => {
  const artifacts = join(mkdtempSync(join(tmpdir(), 'af-report-')), 'output');
  const report = { results: [{ workflow: 'checkout', outcome: { verdict: 'fail' } }], failed: 1 };
  for (const input of [
    { ...report, artifacts: undefined },
    { ...report, artifacts },
    { results: [], explorations: [], artifacts },
    { explorations: [], artifacts },
  ]) {
    const { code, stdout, stderr } = await runMain(input);
    assert.equal(code, 2, stderr);
    assert.equal(stdout, '');
    assert.match(stderr, /saved report, not a job/);
    assert.equal(existsSync(artifacts), false);
  }
});

test('the runner still says nothing on stdout when the document is not JSON', async () => {
  // The engine treats silence as the runner's own failure and reports the
  // stderr, so this asserts the contract rather than a message: something on
  // stderr, nothing on stdout, and a non zero exit.
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-main-'));
  const child = spawn(process.execPath, ['--experimental-strip-types', main], {
    stdio: ['pipe', 'pipe', 'pipe'],
  });
  let stdout = '';
  let stderr = '';
  child.stdout.setEncoding('utf8');
  child.stderr.setEncoding('utf8');
  child.stdout.on('data', (c: string) => {
    stdout += c;
  });
  child.stderr.on('data', (c: string) => {
    stderr += c;
  });
  child.stdin.end('not a document at all');
  const code: number | null = await new Promise((resolve) => {
    child.on('close', (c) => resolve(c));
  });
  assert.notEqual(code, 0);
  assert.equal(stdout, '');
  assert.ok(stderr.includes('af-runner:'), stderr);
  assert.ok(artifacts.length > 0);
});

// The desktop surface, at the entry point.
//
// These exist because of the shape of the bug that was nearly shipped here.
// While the desktop driver was scaffolded, main.ts sent every non-web,
// non-terminal surface through assertAvailable, which threw. The moment the
// driver became available that same line stopped throwing and NOTHING took its
// place: `results` stayed the empty array it is initialised to and the run
// returned zero of everything with exit code zero. A surface that cannot be
// driven must fail, and a surface that can be driven must actually be driven.
// An available driver with no call site is the same green nothing as an
// unavailable one, and it is quieter.

test('a desktop run that names no application is refused, not reported as a clean run', async () => {
  const { code, stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:1',
    surface: 'desktop',
    workflows: [{ name: 'anything', description: 'Do something.', expect: ['anything'] }],
    personas: [],
  });
  assert.notEqual(code, 0, `a desktop run with no application exited cleanly: ${stdout}`);
  assert.match(stderr, /names no application to drive/);
});

/** addressRecorder is a stand-in for an Electron binary that writes the
 *  AF_BASE_URL it was started with to `seen` and exits. Playwright starts it
 *  with Electron's own flags in front of whatever arguments it is given, so it
 *  has to be something that ignores those.
 *
 *  On Unix that is a shell script. Windows will not start a script as an
 *  executable, so there it is cmd.exe running a batch file: cmd reads its
 *  command line for /c and runs what follows. */
function addressRecorder(dir: string, seen: string): { executablePath: string; args?: string[] } {
  if (process.platform !== 'win32') {
    const fake = join(dir, 'electron');
    writeFileSync(fake, `#!/bin/sh\nprintf '%s' "$AF_BASE_URL" > '${seen}'\n`, { mode: 0o755 });
    return { executablePath: fake };
  }
  const batch = join(dir, 'electron.cmd');
  writeFileSync(batch, `@<nul set /p ="%AF_BASE_URL%" > "${seen}"\r\n`);
  return { executablePath: process.env.ComSpec ?? 'C:\\Windows\\System32\\cmd.exe', args: ['/d', '/c', batch] };
}

test('a desktop run launches the application with the environment address', async () => {
  // Proved at the entry point, through the job document the engine sends,
  // because the defect this guards lived in the wiring and not in a helper:
  // main.ts handed runDesktop the application and never the address, so an
  // Electron client under test could only reach its own configured backend.
  //
  // The "application" is a script that writes the AF_BASE_URL it was started
  // with to a file and exits. That is not Electron, so the launch then fails
  // and the run is blocked, which is fine: the file is written by the child
  // process the runner really spawned, so it says exactly what that process
  // was given, and nothing else in this test could have written it.
  const dir = mkdtempSync(join(tmpdir(), 'af-runner-desktop-address-'));
  const seen = join(dir, 'seen');
  const { executablePath, args } = addressRecorder(dir, seen);
  const { stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:39000',
    surface: 'desktop',
    desktop: { kind: 'electron', executablePath, args, timeoutMs: 5000 },
    workflows: [{ name: 'reads the address', description: 'Do something.', expect: ['anything'] }],
    personas: [],
  }, { ...process.env, AF_BASE_URL: 'https://ledger.example.com' });
  assert.ok(existsSync(seen), `the application was never started, so this proved nothing: ${stdout}\n${stderr}`);
  // The environment's address, and NOT the one the runner's own environment
  // carried, which stands in for a stale export in a developer's shell.
  assert.equal(readFileSync(seen, 'utf8'), 'http://127.0.0.1:39000');
});

test('a desktop application that dies while starting is a blocked run, not a crashed runner', async () => {
  // Playwright waits on several lines of the child's output at once and awaits
  // only one, so a child that exits first rejects the others with nobody
  // listening, and an unhandled rejection ends the runner. It then wrote no
  // document at all. Reproduced on macOS with this exact program, and on
  // Windows with a path that does not exist.
  const dir = mkdtempSync(join(tmpdir(), 'af-runner-desktop-dies-'));
  let executablePath: string;
  let args: string[] | undefined;
  if (process.platform === 'win32') {
    executablePath = process.env.ComSpec ?? 'C:\\Windows\\System32\\cmd.exe';
    args = ['/d', '/c', 'exit 1'];
  } else {
    executablePath = join(dir, 'electron');
    writeFileSync(executablePath, '#!/bin/sh\nexit 1\n', { mode: 0o755 });
  }
  const { stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:1',
    surface: 'desktop',
    desktop: { kind: 'electron', executablePath, ...(args ? { args } : {}), timeoutMs: 5000 },
    workflows: [{ name: 'dies at startup', description: 'Do something.', expect: ['anything'] }],
    personas: [],
  });
  assert.notEqual(stdout.trim(), '', `the runner crashed and wrote no document. It said: ${stderr}`);
  const parsed = JSON.parse(stdout) as { results: { outcome: { verdict: string; detail: string } }[] };
  assert.equal(parsed.results[0]!.outcome.verdict, 'blocked', parsed.results[0]!.outcome.detail);
  assert.match(parsed.results[0]!.outcome.detail, /did not start/);
});

test('a desktop run reaches the desktop driver rather than returning nothing', async () => {
  // An Electron binary that does not exist. The point is not the launch, it is
  // that the run REACHED a driver: the failure has to come from the desktop
  // driver saying it could not start that application, which is a blocked
  // result with a reason, and not from an empty result list with a zero exit.
  const { code, stdout, stderr } = await runMain({
    base_url: 'http://127.0.0.1:1',
    surface: 'desktop',
    desktop: { kind: 'electron', executablePath: join(tmpdir(), 'nonexistent', 'not-an-electron'), timeoutMs: 5000 },
    workflows: [{ name: 'reaches the driver', description: 'Do something.', expect: ['anything'] }],
    personas: [],
  });
  assert.notEqual(stdout.trim(), '', `the runner wrote no document at all. It said: ${stderr}`);
  const parsed = JSON.parse(stdout) as {
    results: { workflow: string; outcome: Outcome }[];
    blocked: number; passed: number; failed: number;
  };
  // One result, for the one workflow. An empty list here is the whole defect.
  assert.equal(parsed.results.length, 1, `the desktop surface produced no result at all: ${stdout}`);
  assert.equal(parsed.results[0]!.workflow, 'reaches the driver');
  // Blocked, never failed: an application that will not start is the
  // environment's debt and not evidence about anything under test.
  checkSetup(parsed.results[0]!.outcome, /not-an-electron/);
  assert.equal(parsed.blocked, 1);
  assert.equal(parsed.failed, 0);
  assert.equal(parsed.passed, 0);
  assert.match(parsed.results[0]!.outcome.detail, /did not start/);
  // Zero, and deliberately. exitCodeFor exits zero on blocked, because a
  // blocked run has already said what was missing and failing the build on it
  // would make an incomplete environment indistinguishable from a broken
  // application. The desktop surface obeys that rule like every other one,
  // which is the point of returning WorkflowResult rather than a shape of its
  // own: the exit code does not know which surface ran.
  assert.equal(code, 0, 'a blocked desktop run should exit zero, like every other blocked run');
});

// The mobile surfaces, at the entry point, guarding the one failure that is
// quieter than the scaffold it replaced.
//
// While a surface is scaffolded main.ts sends it through assertAvailable,
// which THROWS. The moment `available` becomes true that throw stops, and if
// no dispatch takes its place the run falls through with `results` still the
// empty array it was initialised to: zero passed, zero failed, and EXIT CODE
// ZERO, because exitCodeFor only fails a run when a verdict counts against the
// application. A customer would be told a mobile run passed by a run that
// drove nothing. These three cases are the ones that can reach that state.

for (const surface of ['ios', 'android'] as const) {
  test(`missing ${surface} tools block each requested workflow before Appium`, {
    skip: !driverFor(surface).available,
  }, async t => {
    const empty = mkdtempSync(join(tmpdir(), 'af-missing-tools-'));
    t.after(() => rmSync(empty, { recursive: true, force: true }));
    const names = ['sign in', 'place order'];
    const { code, stdout, stderr } = await runMain({
      surface, decisions: {}, base_url: 'http://unused.invalid', personas: [],
      mobile: { id: 'dev.antifailure.probe' },
      workflows: names.map(name => ({ name, description: name, expect: ['Done'] })),
    }, { ...process.env, PATH: empty, ANDROID_HOME: empty });
    assert.equal(code, 1);
    const dependency = surface === 'ios' ? /Xcode/ : /Android SDK platform-tools/;
    assert.match(stderr, dependency);
    assert.ok(!stdout.includes(empty));
    const out = JSON.parse(stdout);
    assert.equal(out.blocked, 2);
    assert.equal(out.pathEvents.length, 2);
    assert.equal(out.failed, 0);
    assert.equal(out.passed, 0);
    assert.equal(out.results.length, 2);
    for (const [i, result] of out.results.entries()) {
      assert.equal(result.workflow, names[i]);
      assert.equal(result.outcome.verdict, 'blocked');
      assert.equal(result.outcome.cause, 'environment-incomplete');
      assert.match(result.outcome.detail, dependency);
      assert.deepEqual(result.steps, []);
    }
  });
}

test('an iOS install error is not reported as missing Xcode', { skip: process.platform === 'win32' }, async t => {
  const tools = mkdtempSync(join(tmpdir(), 'af-install-error-'));
  t.after(() => rmSync(tools, { recursive: true, force: true }));
  writeFileSync(join(tools, 'xcrun'), `#!/bin/sh
if [ "$2" = install ]; then echo "invalid bundle" >&2; exit 1; fi
exit 0
`, { mode: 0o755 });
  const { code, stdout, stderr } = await runMain({
    surface: 'ios', base_url: 'http://unused.invalid', personas: [],
    mobile: { id: 'dev.antifailure.probe', device: 'test', app: 'bad.app' },
    workflows: [{ name: 'sign in', description: 'Sign in.', expect: ['Welcome'] }],
  }, { ...process.env, PATH: tools });
  assert.equal(code, 1);
  assert.match(stderr, /invalid bundle/);
  assert.equal(stdout, '');
});

test('an ios run with workflows reaches the driver rather than returning nothing', async () => {
  // A device that does not exist, so this needs no simulator and still proves
  // the dispatch was REACHED: reaching it is what tries to prepare the device
  // and fails. The empty-green path would instead exit zero with two empty
  // lists, which is exactly what this asserts against.
  const { code, stdout, stderr } = await runMain({
    surface: 'ios',
    base_url: 'http://unused.invalid',
    mobile: { id: 'dev.antifailure.probe', device: 'not-a-real-udid' },
    workflows: [{ name: 'sign in', description: 'Sign in.', expect: ['Welcome'] }],
    personas: [],
  });
  assert.notEqual(code, 0, 'a mobile run that could not reach a device exited zero');
  // AND THE FAILURE CAME FROM THE DRIVER, not from the guard that catches a
  // missing dispatch. Both exit non zero, so asserting only the exit code
  // cannot tell "the dispatch ran and the device was absent" from "there is no
  // dispatch at all", and mutation testing proved it: deleting the ios branch
  // left this test green because main.ts's own `driven` check refused the run
  // instead. The distinction is the whole point of the test.
  assert.doesNotMatch(stderr, /nothing in \S+ drives it/,
    'the ios branch is gone and only the missing-dispatch guard refused the run');
  if (stdout.trim()) {
    const out = JSON.parse(stdout) as RunnerOutput & { passed: number };
    assert.notDeepEqual(
      { results: out.results, passed: out.passed }, { results: [], passed: 0 },
      'the run reported an empty, passing document having driven nothing');
  }
});

test('an ios run with no workflows is refused rather than reported as passing', async () => {
  const { code, stdout } = await runMain({
    surface: 'ios',
    base_url: 'http://unused.invalid',
    mobile: { id: 'dev.antifailure.probe' },
    workflows: [],
    personas: [],
  });
  assert.notEqual(code, 0, 'a mobile run with nothing to drive exited zero');
  assert.equal(stdout.trim(), '', 'a refused run still emitted a result document');
});

test('an Android run reaches the driver and names a missing SDK', async () => {
  const sdk = mkdtempSync(join(tmpdir(), 'af-no-sdk-'));
  const { code, stderr } = await runMain({
    surface: 'android',
    base_url: 'http://unused.invalid',
    mobile: { id: 'dev.antifailure.probe' },
    workflows: [{ name: 'sign in', description: 'Sign in.', expect: ['Welcome'] }],
    personas: [],
  }, { ...process.env, ANDROID_HOME: sdk });
  assert.notEqual(code, 0);
  assert.match(stderr, /Android SDK platform-tools/);
});

test('the addresses that a page check was shown go to the private pipe', { timeout: 120_000 }, async () => {
  // No link leads to the receipt. Only the button asks for it.
  const server = createServer((q, r) => {
    const say = (status: number, type: string, body: string, headers = {}) => { r.writeHead(status, { 'content-type': type, ...headers }); r.end(body); };
    const page = (body: string) => `<!doctype html><html lang="en"><head><title>Shop</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body>${body}</body></html>`;
    if (q.url === '/login') return say(200, 'text/html', page('<form onsubmit="document.cookie=\'sid=1\';location.href=\'/\';return false"><label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button type="submit">Sign in</button></form>'));
    if (!q.headers.cookie?.includes('sid=1')) return say(302, 'text/plain', '', { location: '/login' });
    if (q.url === '/') return say(200, 'text/html', page('<h1>Home</h1><button onclick="fetch(\'/api/receipts/88\').then((x)=>x.json()).then((j)=>{o.textContent=j.item});fetch(\'/api/gone/7\')">Show the receipt</button><button>Sign out</button><p id="o" role="status"></p>'));
    if (q.url === '/api/receipts/88') return say(200, 'application/json', '{"item":"Phone case"}');
    return say(404, 'application/json', '{}');
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  try {
    const host = `127.0.0.1:${(server.address() as AddressInfo).port}`;
    const child = spawn(process.execPath, ['--experimental-strip-types', main], { stdio: ['pipe', 'pipe', 'ignore', 'pipe'] });
    let told = '';
    child.stdout!.resume();
    child.stdio[3]!.on('data', (c: Buffer) => { told += c.toString(); });
    child.stdin!.end(JSON.stringify({
      artifacts: mkdtempSync(join(tmpdir(), 'af-runner-seen-')), headless: true, base_url: `http://${host}`, workflows: null,
      gate: { proxy: 'http://127.0.0.1:9', own: [host], seen: true },
      personas: [{ name: 'buyer', email: 'b@example.test', login: 'password', password: 'pw', signInPath: '/login' }],
      ui: { seed: 's', users: 0, maxWalks: 1, maxMs: 40_000 },
    }));
    await new Promise((done) => child.on('close', done));
    const seen = told.trim().split('\n').filter(Boolean).map((line) => JSON.parse(line) as unknown);
    assert.deepEqual(seen, [{ seen: { persona: 'buyer', path: '/api/receipts/88', data: true } }]);
  } finally { server.closeAllConnections(); server.close(); }
});

test('terminal decisions detect private output changes on replay', async t => {
  const dir = mkdtempSync(join(tmpdir(), 'af-terminal-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  const file = join(dir, 'receipt');
  const run = async (receipt: string, expected?: string[]) => {
    writeFileSync(file, receipt);
    const { code, stdout, stderr } = await runMain({
      surface: 'terminal', base_url: 'http://unused.invalid', personas: [], workflows: [],
      decisions: { expected },
      terminal: [{ name: 'private task', command: process.execPath,
        args: ['-e', 'console.log("Received", require("fs").readFileSync(process.argv[1], "utf8"))', file], expect: ['"Received"'] }],
    });
    assert.equal(code, 0, stderr);
    return JSON.parse(stdout).pathEvents as string[];
  };
  const saved = await run('private receipt');
  assert.equal(saved.length, 2);
  assert.doesNotMatch(JSON.stringify(saved), /private/);
  assert.deepEqual(await run('private receipt', saved), saved);
  const changed = await run('different receipt', saved);
  assert.equal(changed[0], saved[0]);
  assert.notEqual(changed[1], saved[1]);
});

test('terminal discovery resolves only unique visible choices', async () => {
  const { menuKey } = await import('../src/drivers/terminal.ts');
  const menu = 'Reader\n7. Contents\n3. Next page';
  assert.equal(menuKey(menu, 'Next page'), '3');
  assert.equal(menuKey(menu, 'Contents'), '7');
  assert.equal(menuKey(menu, 'Unknown'), undefined);
  assert.equal(menuKey(menu + '\n4. Next page', 'Next page'), undefined);
  assert.equal(menuKey(menu + '\n3. Delete', 'Next page'), undefined);
});

test('missing terminal executable blocks both written screens and discovered goals', async () => {
  for (const control of [undefined, 'Next page']) {
    const { code, stdout, stderr } = await runMain({
      surface: 'terminal', base_url: 'http://unused.invalid', personas: [], workflows: [],
      decisions: {},
      terminal: [{ name: 'reader', command: './absent-reader-binary', screen: { rows: 12, cols: 50 },
        control, expect: ['"Page two"'] }],
    });
    assert.equal(code, 0, stderr);
    const result = JSON.parse(stdout).results[0];
    assert.equal(result.outcome.verdict, 'blocked');
    assert.equal(result.outcome.cause, 'environment-incomplete');
    assert.match(result.outcome.detail, /executable/);
  }
});

test('unsupported drivers cannot ignore approved opening choices', async () => {
  const { code, stdout, stderr } = await runMain({
    surface: 'terminal', base_url: 'http://127.0.0.1:1',
    workflows: [{ name: 'shop', control: 'Pickup', alternativeControls: ['Delivery'], expect: ['Paid'] }],
  });
  assert.equal(code, 2);
  assert.equal(stdout, '');
  assert.match(stderr, /does not support alternative_controls/);
});

test('saved decisions replay only a currently approved link across fresh ports', { timeout: 120_000 }, async t => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-approved-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const listen = async (server: ReturnType<typeof createServer>) => {
    await new Promise<void>(ok => server.listen(0, '127.0.0.1', ok));
    t.after(() => { server.closeAllConnections(); server.close(); });
    return '127.0.0.1:' + (server.address() as AddressInfo).port;
  };
  let calls = 0;
  let target = 'View seats';
  const stub = await listen(createServer((req, res) => {
    calls++;
    req.resume();
    const content = JSON.stringify({ action: 'click', target, why: 'private explanation' });
    res.end(JSON.stringify({ choices: [{ message: { content } }] }));
  }));
  const label = '<a href="/seats">View seats</a>';
  const approvals = JSON.stringify({ capacity: [{ name: target, path: '/seats' }] });
  const run = async (html: string, setting?: string, expected?: string[], receipt?: string, openingStatus = 200) => {
    const visits: string[] = [];
    const host = await listen(createServer((req, res) => {
      visits.push(req.url!);
      res.writeHead(req.url === '/' ? openingStatus : receipt ? 200 : 503, { 'Content-Type': 'text/html' });
      res.end(req.url === '/' ? html + '<a href="/other">Other</a>' : (receipt ?? 'Unavailable'));
    }));
    const { stdout, stderr } = await runMain({
      artifacts, base_url: 'http://' + host, attempts: 1, decisions: { expected },
      gate: { proxy: 'http://127.0.0.1:1', own: [host] },
      workflows: [{ name: 'capacity', description: 'Find the private capacity.', expect: ['"Seats 5"'] }],
    }, {
      ...process.env, ANTHROPIC_API_KEY: '', OPENAI_API_KEY: 'AF_FAKE_LOCAL_STUB', OPENAI_BASE_URL: 'http://' + stub,
      AF_DECISION_LINKS: setting, AF_MODEL_CASSETTE: '',
    });
    assert.doesNotMatch(stdout + stderr, /private capacity|private explanation|View seats/);
    const doc = JSON.parse(stdout);
    return { visits, events: doc.pathEvents as string[], outcome: doc.results[0].outcome };
  };
  const ordinary = await run(label);
  assert.deepEqual(ordinary.visits, ['/']);
  assert.equal(calls, 0);
  const unavailable = await run(label, approvals, undefined, undefined, 503);
  assert.equal(unavailable.outcome.cause, 'application-error');
  assert.deepEqual(unavailable.visits, ['/']);
  assert.equal(calls, 0);
  const menu = Array.from({ length: 32 }, (_, i) => `<a href="/other">Other ${i}</a>`).join('');
  const saved = await run(menu + label, approvals);
  assert.equal(calls, 1);
  assert.deepEqual(saved.visits, ['/', '/seats']);
  assert.equal(saved.outcome.cause, 'application-error');
  assert.match(saved.outcome.detail, /HTTP 503/);
  assert.ok(saved.events.some(event => /^click advised [a-f0-9]{64}$/.test(event)));
  const replay = await run(menu + label, approvals, saved.events);
  assert.deepEqual(replay.events, saved.events);
  assert.deepEqual(replay.visits, saved.visits);
  assert.equal(replay.outcome.cause, 'application-error');
  assert.match(replay.outcome.detail, /HTTP 503/);
  for (const [html, setting] of [
    [label, undefined], [label, approvals.replace(']}', ',{"name":"Other","path":"/other"}]}')],
    [label + label, approvals], [label.replace('/seats', '/other'), approvals], [label.replace('View', 'Show'), approvals],
  ] as const) {
    const result = await run(html, setting, saved.events);
    assert.deepEqual(result.visits, ['/']);
    assert.equal(result.outcome.verdict, 'blocked');
  }
  assert.equal(calls, 1);
  const stale = await run(label, approvals, undefined, '<p>Seats 5</p><p>Network error</p>');
  assert.equal(stale.outcome.cause, 'expectation-not-met');
  assert.equal(calls, 2);
  target = 'Other';
  const refused = await run(label, approvals);
  assert.equal(calls, 3);
  assert.deepEqual(refused.visits, ['/']);
  assert.equal(refused.outcome.verdict, 'blocked');
});
