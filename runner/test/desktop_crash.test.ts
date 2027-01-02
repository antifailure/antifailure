// A desktop application that crashes while a workflow uses it has failed. It was
// reported as blocked, because everything a driver throws was put down to the runner
// or to the machine, and a change that crashed the application passed the gate.
//
// Nothing here opens an application. The Electron one is a small Node process behind a
// stand in for Playwright's launch, and the macOS one is a sleeping process behind a
// stand in for the accessibility reader, as in macax_close.test.ts.

import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { EventEmitter, once } from 'node:events';
import { chmodSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { _electron } from 'playwright';
import { runDesktop } from '../src/drivers/desktop.ts';
import { AxError } from '../src/drivers/macax.ts';
import type { AxSurface } from '../src/drivers/surface.ts';

const PRESS = { name: 'pay', description: 'Press Pay.', expect: ['"Paid"'] };
const CLOSED = 'Target page, context or browser has been closed';

class FakePage extends EventEmitter {}
/** nothing is a part of the page this test never uses. It has no prototype, because the
 *  limit on every call into a page is put on the prototype of each part. */
const nothing = (): object => Object.create(null) as object;

/** electronThat stands in for an Electron application with one button, and pressing it
 *  does what is asked of its real process. */
function electronThat(t: TestContext, pressed: (child: ReturnType<typeof spawn>, page: EventEmitter) => void): void {
  t.mock.method(_electron, 'launch', async () => {
    const child = spawn(process.execPath, ['-e', 'process.on("message", (c) => process.exit(c)); process.send("up")'],
      { stdio: ['ignore', 'ignore', 'ignore', 'ipc'] });
    await once(child, 'message');
    const page = new FakePage();
    let gone = false;
    let hung = false;
    page.on('crash', () => { hung = true; });
    child.on('exit', () => { gone = true; page.emit('close'); });
    t.after(() => child.kill('SIGKILL'));
    // A renderer that crashed never answers, which is what Chromium was seen to do.
    const alive = async <T>(value: T): Promise<T> => {
      if (hung) return new Promise<T>(() => {});
      if (gone) throw new Error(CLOSED);
      return value;
    };
    const nodes = [
      { nodeId: '1', role: { value: 'RootWebArea' }, name: { value: 'Shop' }, childIds: ['2'] },
      { nodeId: '2', role: { value: 'button' }, name: { value: 'Pay' } },
    ];
    const context = Object.assign(new EventEmitter(), {
      pages: () => [], newCDPSession: async () => ({ send: async () => alive({ nodes }) }),
    });
    return {
      process: () => child,
      close: async () => { child.kill('SIGKILL'); },
      firstWindow: async () => Object.assign(page, {
        waitForLoadState: async () => undefined,
        isClosed: () => gone,
        title: async () => 'Shop',
        keyboard: nothing(), mouse: nothing(), touchscreen: nothing(), mainFrame: nothing, locator: nothing,
        evaluate: async () => alive([]),
        context: () => context,
        getByRole: () => ({ first: () => ({
          click: async () => {
            pressed(child, page);
            // The connection is seen to break before the exit is, or after it.
            await new Promise((r) => setTimeout(r, 20));
          },
        }) }),
      }),
    } as never;
  });
}

const shop = () => runDesktop({
  app: { kind: 'electron', executablePath: 'unused' }, settle: { budgetMs: 200, quietMs: 10 }, workflows: [PRESS],
});

test('an Electron application that crashes under a press has failed', async (t) => {
  // On a busy machine Pay is pressed again while the process is still ending.
  electronThat(t, (child) => { if (child.connected) child.send(7); });
  const [r] = await shop();
  assert.equal(r!.outcome.verdict, 'fail', r!.outcome.detail);
  assert.equal(r!.outcome.cause, 'application-error');
  assert.match(r!.outcome.detail, /crashed.*code 7/);
});

test('an Electron window that crashes has failed, and does not hold the run', { timeout: 20_000 }, async (t) => {
  electronThat(t, (_child, page) => { page.emit('crash'); });
  const [r] = await shop();
  assert.equal(r!.outcome.verdict, 'fail', r!.outcome.detail);
  assert.match(r!.outcome.detail, /window crashed/);
});

for (const [what, end] of [
  ['quits by itself', (c: ReturnType<typeof spawn>) => { if (c.connected) c.send(0); }],
  ['is stopped from outside', (c: ReturnType<typeof spawn>) => { c.kill('SIGKILL'); }],
] as const) test(`an Electron application that ${what} has not crashed`, async (t) => {
  electronThat(t, end);
  const [r] = await shop();
  assert.equal(r!.outcome.verdict, 'blocked', r!.outcome.detail);
});

test('a reader that breaks under a running application is still not its fault', async () => {
  const surface: AxSurface = {
    snapshot: async () => { throw new AxError('The accessibility reader could not run.'); },
    fill: async () => undefined, check: async () => undefined, click: async () => undefined, close: async () => undefined,
    ended: async () => undefined,
  };
  const [r] = await runDesktop({ app: { kind: 'macos', name: 'Notes' }, open: async () => surface, workflows: [PRESS] });
  assert.equal(r!.outcome.verdict, 'blocked');
  assert.equal(r!.outcome.cause, 'environment-incomplete');
});

/** macPress runs a workflow that presses one button of a stand in for a macOS
 *  application, in a process with its own HOME, and returns the result. */
function macPress(t: TestContext, button: string, ends: boolean): { verdict: string; cause: string; detail: string } {
  const root = mkdtempSync(join(tmpdir(), 'af-mac-crash-'));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  const drivers = fileURLToPath(new URL('../src/drivers/', import.meta.url));
  const cache = join(root, 'Library', 'Caches', 'antifailure');
  mkdirSync(cache, { recursive: true });
  // Not a child of this process, which is busy below and would leave a zombie.
  const pid = Number(spawnSync('sh', ['-c', 'sleep 60 >/dev/null 2>&1 & echo $!'], { encoding: 'utf8' }).stdout);
  t.after(() => { try { process.kill(pid, 'SIGKILL'); } catch { /* It ended. */ } });
  const key = createHash('sha256').update(readFileSync(join(drivers, 'axhelper.swift'), 'utf8')).digest('hex').slice(0, 16);
  const reader = join(cache, `axhelper-${key}`);
  writeFileSync(reader, [
    '#!/usr/bin/env node',
    'const req = JSON.parse(process.argv[2]);',
    'const out = (o) => process.stdout.write(JSON.stringify(o));',
    `const pid = ${pid}, button = ${JSON.stringify(button)}, ends = ${ends};`,
    'const flag = __dirname + "/pressed";',
    'const pressed = require("fs").existsSync(flag);',
    'if (req.op === "trust") out({ ok: true, trusted: true, locked: false });',
    'else if (req.op === "apps") out({ ok: true, apps: [{ name: "Notes", pid, bundleId: "x", active: true }] });',
    'else if (req.op === "act") { require("fs").writeFileSync(flag, ""); if (ends) process.kill(pid, "SIGKILL"); out({ ok: true }); }',
    // What the real reader says of a process that is not there.
    'else if (req.op === "snapshot" && pressed) out({ ok: false, noWindow: true, error: "The application has no window open yet." });',
    'else if (req.op === "snapshot") out({ ok: true, window: "Notes", tree: { role: "AXWindow", name: "Notes", ref: "", children: [{ role: "AXButton", name: button, ref: "0" }] } });',
    'else out({ ok: true });',
  ].join('\n'));
  chmodSync(reader, 0o755);
  writeFileSync(join(root, 'go.mjs'), [
    `const { runDesktop } = await import(${JSON.stringify(join(drivers, 'desktop.ts'))});`,
    `const [r] = await runDesktop({ app: { kind: 'macos', name: 'Notes' }, settle: { budgetMs: 200, quietMs: 10 },`,
    `  workflows: [{ name: 'w', description: ${JSON.stringify(`Press ${button}.`)}, expect: ['"Paid"'] }] });`,
    'console.log(JSON.stringify(r.outcome));',
  ].join('\n'));
  const run = spawnSync(process.execPath, [join(root, 'go.mjs')], {
    env: { ...process.env, HOME: root }, encoding: 'utf8', timeout: 30_000,
  });
  assert.equal(run.status, 0, run.stderr);
  return JSON.parse(run.stdout);
}

const mac = process.platform === 'darwin';

// Nobody but macOS knows how it ended: it may have crashed, or been asked to end.
test('a macOS application that is gone after a press is blocked', { skip: !mac }, (t) => {
  for (const name of ['Pay', 'Restart to update', 'Quit Notes']) assert.equal(macPress(t, name, true).verdict, 'blocked', name);
});

test('a macOS application that is running with no window is still blocked', { skip: !mac }, (t) => {
  assert.equal(macPress(t, 'Pay', false).verdict, 'blocked');
});
