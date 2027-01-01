// The shared browser, proven live: one Chromium process serves many sessions,
// and each session stays isolated in its own context. Every test here starts a
// real browser from the cached Chromium and talks to a local server.

import { test } from 'node:test';
import { execFileSync } from 'node:child_process';
import assert from 'node:assert/strict';
import { createServer as createHTTP, type Server as HTTPServer } from 'node:http';
import { mkdtempSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium, type Browser } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { launchLimitFor, run, type WorkflowResult } from '../src/execute.ts';

/** A small site: a page that writes a cookie and storage, a page that reads them
 *  back into its title, and a text asset whose requests the server counts, so a
 *  shared HTTP cache shows up as a missing request. */
function site(delayHomeMs = 0): { server: HTTPServer; url: Promise<string>; assetHits: () => number } {
  let assetHits = 0;
  const server = createHTTP((req, res) => {
    const path = req.url ?? '/';
    if (path === '/asset.txt') {
      assetHits++;
      res.writeHead(200, { 'content-type': 'text/plain', 'cache-control': 'max-age=3600' });
      res.end('asset');
      return;
    }
    if (path === '/set') {
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(`<html><head><title>set</title></head><body><p>set</p><script>
        document.cookie = 'who=first; path=/';
        localStorage.setItem('who', 'first');
        sessionStorage.setItem('who', 'first');
        fetch('/asset.txt');
      </script></body></html>`);
      return;
    }
    if (path === '/read') {
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(`<html><head><title>read</title></head><body><p>read</p><script>
        document.title = 'cookie=' + document.cookie
          + '|local=' + localStorage.getItem('who')
          + '|session=' + sessionStorage.getItem('who');
      </script></body></html>`);
      return;
    }
    const reply = () => {
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end('<html><head><title>home</title></head><body><h1>Welcome home</h1><p>You are signed in.</p></body></html>');
    };
    if (delayHomeMs > 0) setTimeout(reply, delayHomeMs); else reply();
  });
  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(typeof addr === 'object' && addr ? `http://127.0.0.1:${addr.port}` : '');
    });
  });
  return { server, url, assetHits: () => assetHits };
}

/** Chromium processes started below this process. Mirrors the counting in
 *  browser.test.ts: pgrep and ps where they exist, the process table on Windows. */
function browsersBelow(pid: number): number[] {
  if (process.platform === 'win32') {
    const table = execFileSync('powershell', [
      '-NoProfile', '-Command',
      'Get-CimInstance Win32_Process | ForEach-Object { "$($_.ProcessId) $($_.ParentProcessId) $($_.Name)" }',
    ], { encoding: 'utf8' });
    const rows = table.split(/\r?\n/).map((l) => l.trim().split(' '))
      .filter((r) => r.length >= 3)
      .map(([id, parent, ...name]) => ({ id: Number(id), parent: Number(parent), name: name.join(' ') }));
    const below: number[] = [];
    const seen = new Set<number>([pid]);
    const walk = (p: number) => {
      for (const r of rows) {
        if (r.parent !== p || seen.has(r.id)) continue;
        seen.add(r.id);
        if (/chrom/i.test(r.name)) below.push(r.id);
        walk(r.id);
      }
    };
    walk(pid);
    return below;
  }
  let children: number[] = [];
  try {
    children = execFileSync('pgrep', ['-P', String(pid)], { encoding: 'utf8' })
      .split('\n').map((l) => Number(l.trim())).filter((n) => n > 0);
  } catch {
    // pgrep exits 1 when there are none.
  }
  return children.flatMap((c) => {
    let command = '';
    try { command = execFileSync('ps', ['-o', 'command=', '-p', String(c)], { encoding: 'utf8' }); } catch { /* gone */ }
    return [...(/chrom/i.test(command) ? [c] : []), ...browsersBelow(c)];
  });
}

/** browsersLeftBelow polls briefly, since a browser closing in the background
 *  is still on its way out for a moment. */
async function browsersLeftBelow(pid: number, withinMs = 30_000): Promise<number[]> {
  const until = Date.now() + withinMs;
  let left = browsersBelow(pid);
  while (left.length > 0 && Date.now() < until) {
    await new Promise((resolve) => setTimeout(resolve, 100));
    left = browsersBelow(pid);
  }
  return left;
}

/** contextsDrained waits, up to a bound, for the browser to hold no context. A
 *  context a stop refused while it was still being made is closed the moment
 *  Playwright hands it back, which can be after the open has already rejected. */
async function contextsDrained(browser: Browser, withinMs = 5_000): Promise<number> {
  const until = Date.now() + withinMs;
  let open = browser.contexts().length;
  while (open > 0 && Date.now() < until) {
    await new Promise((resolve) => setTimeout(resolve, 50));
    open = browser.contexts().length;
  }
  return open;
}

/** launchCounter wraps the real launch so a test can count the browser processes
 *  started through Playwright. The wrapper is restored by the caller's finally. */
function launchCounter(): { count: () => number; restore: () => void } {
  const launch = chromium.launch.bind(chromium);
  let launches = 0;
  chromium.launch = (async (options?: Parameters<typeof launch>[0]) => {
    launches++;
    return launch(options);
  }) as typeof chromium.launch;
  return {
    count: () => launches,
    restore: () => { chromium.launch = launch as typeof chromium.launch; },
  };
}

test('two sessions on one host share a browser but not cookies, storage or the HTTP cache', { timeout: 120_000 }, async () => {
  const app = site();
  const base = await app.url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-iso-'));
  const host = new BrowserHost({ headless: true });
  const first = await Session.open({ artifacts, host });
  const second = await Session.open({ artifacts, host });
  try {
    // The first session writes a cookie, a localStorage and a sessionStorage value,
    // and fetches an asset the server caches for an hour.
    await first.page().goto(`${base}/set`);
    assert.equal(app.assetHits(), 1, 'the first session did not fetch the asset');

    // The second session sees none of them.
    await second.page().goto(`${base}/read`);
    assert.equal(
      (await second.snapshot()).title,
      'cookie=|local=null|session=null',
      'the second session saw state written by the first',
    );

    // The first session still sees its own state.
    await first.page().goto(`${base}/read`);
    assert.equal(
      (await first.snapshot()).title,
      'cookie=who=first|local=first|session=first',
      'the first session lost its own state',
    );

    // The asset the first session cached is not served from a shared cache: the
    // second session's own fetch reaches the server.
    await second.page().goto(`${base}/set`);
    assert.equal(app.assetHits(), 2, 'the second session was served the first session\'s cached asset');

    // Closing the first session leaves the second fully usable.
    await first.close('isolation-first');
    await second.page().goto(`${base}/`);
    const home = await second.snapshot();
    assert.equal(home.title, 'home', 'the second session could not navigate after the first closed');
    assert.ok(home.text.includes('Welcome home'), 'the second session could not read its page after the first closed');
  } finally {
    await first.close('isolation-first');
    await second.close('isolation-second');
    await host.close();
    app.server.close();
  }
});

test('three sessions on one host start one browser, and without a host each starts its own', { timeout: 120_000 }, async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-one-'));
  const app = site();
  const base = await app.url;
  try {
    // With a host the three opens start together and share one launch.
    const counter = launchCounter();
    const host = new BrowserHost({ headless: true });
    try {
      const sessions = await Promise.all([
        Session.open({ artifacts, host }),
        Session.open({ artifacts, host }),
        Session.open({ artifacts, host }),
      ]);
      for (const s of sessions) await s.page().goto(base);
      for (const s of sessions) await s.close('one-process');
      assert.equal(counter.count(), 1, `three sessions on one host launched ${counter.count()} browsers`);
    } finally {
      counter.restore();
      await host.close();
    }

    // Without a host, every session launches and closes its own browser.
    const plain = launchCounter();
    try {
      for (let i = 0; i < 3; i++) {
        const s = await Session.open({ artifacts });
        await s.page().goto(base);
        await s.close('one-process-plain');
      }
      assert.equal(plain.count(), 3, `three sessions without a host launched ${plain.count()} browsers`);
    } finally {
      plain.restore();
    }
  } finally {
    app.server.close();
  }
});

test('each session on a shared browser records its own video and trace', { timeout: 120_000 }, async () => {
  const app = site();
  const base = await app.url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-rec-'));
  const host = new BrowserHost({ headless: true });
  try {
    const one = await Session.open({ artifacts, host });
    const two = await Session.open({ artifacts, host });
    await one.page().goto(base);
    await two.page().goto(base);
    const first = await one.close('record-one');
    const second = await two.close('record-two');
    assert.ok(first.video && second.video, 'a session on the shared browser returned no video');
    assert.ok(first.trace && second.trace, 'a session on the shared browser returned no trace');
    assert.notEqual(first.video, second.video, 'two sessions returned the same video');
    assert.notEqual(first.trace, second.trace, 'two sessions returned the same trace');
    for (const file of [first.video!, second.video!, first.trace!, second.trace!]) {
      assert.ok(statSync(file).size > 0, `${file} is empty`);
    }
  } finally {
    await host.close();
    app.server.close();
  }
});

test('a crash of the shared browser is survived: the next get starts a fresh one and a session works', { timeout: 120_000 }, async () => {
  const app = site();
  const base = await app.url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-crash-'));
  const host = new BrowserHost({ headless: true });
  try {
    const before = await host.get();
    // The browser goes away from outside the host, as a crash would take it.
    await before.close();
    assert.equal(before.isConnected(), false, 'closing the browser did not disconnect it');

    const after = await host.get();
    assert.notEqual(after, before, 'the host handed back the browser that had gone away');
    assert.equal(after.isConnected(), true, 'the fresh browser is not connected');

    const session = await Session.open({ artifacts, host });
    await session.page().goto(base);
    const snap = await session.snapshot();
    assert.equal(snap.title, 'home', 'a session on the fresh browser could not load the page');
    await session.close('crash-survived');
  } finally {
    await host.close();
    app.server.close();
  }
});

test('an open stopped at each stage of the open rejects, leaves the shared browser usable and no context open', { timeout: 120_000 }, async () => {
  // Stops are fired at named points inside the open rather than after a delay,
  // so every stage is hit on every run, whatever the speed of the machine. A
  // delay hits a different stage each time, and a mutation could pass by luck.
  const app = site();
  const base = await app.url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-stop-'));
  const host = new BrowserHost({ headless: true });
  try {
    const warm = await host.get();
    const stages = ['before the open', 'as the context is asked for', 'after the context exists', 'after tracing started'] as const;
    for (const stage of stages) {
      const stop = new AbortController();
      const makeContext = warm.newContext.bind(warm);
      let patchedContext: { tracing: { start: (...a: unknown[]) => Promise<unknown> }; newPage: (...a: unknown[]) => Promise<unknown> } | undefined;
      warm.newContext = (async (o?: Parameters<typeof makeContext>[0]) => {
        if (stage === 'as the context is asked for') stop.abort();
        const context = await makeContext(o);
        patchedContext = context as unknown as typeof patchedContext;
        if (stage === 'after the context exists') stop.abort();
        if (stage === 'after tracing started') {
          const start = context.tracing.start.bind(context.tracing);
          context.tracing.start = (async (...a: Parameters<typeof start>) => {
            const done = await start(...a);
            stop.abort();
            return done;
          }) as typeof context.tracing.start;
        }
        return context;
      }) as typeof warm.newContext;
      if (stage === 'before the open') stop.abort();
      const outcome = await Session.open({ artifacts, host, stop: stop.signal }).then(
        async (session) => { await session.close(`stage-${stage}`); return 'a session'; },
        () => 'refused',
      );
      warm.newContext = makeContext as typeof warm.newContext;
      void patchedContext;
      assert.equal(outcome, 'refused', `an open stopped ${stage} did not reject`);
      assert.equal(warm.isConnected(), true, `a stop ${stage} closed the shared browser`);
      assert.equal(await contextsDrained(warm), 0, `a stop ${stage} left a context open`);
    }

    const later = await Session.open({ artifacts, host });
    await later.page().goto(base);
    assert.equal((await later.snapshot()).title, 'home', 'the shared browser was not usable after the stops');
    await later.close('after-stops');
  } finally {
    await host.close();
    app.server.close();
  }
});

test('a page that opens while the stop is still closing its context is refused, not handed over', { timeout: 120_000 }, async () => {
  // The close is held back until the page exists, so the page wins every time.
  // It won by luck on one Windows run, and the caller got a session whose
  // context was already being closed.
  const host = new BrowserHost({ headless: true });
  try {
    const shared = await host.get();
    const stop = new AbortController();
    const makeContext = shared.newContext.bind(shared);
    let opened = false;
    shared.newContext = (async (o?: Parameters<typeof makeContext>[0]) => {
      const context = await makeContext(o);
      let pageExists: () => void = () => undefined;
      const page = new Promise<void>((resolve) => { pageExists = resolve; });
      const close = context.close.bind(context);
      const newPage = context.newPage.bind(context);
      const start = context.tracing.start.bind(context.tracing);
      context.tracing.start = (async (...a: Parameters<typeof start>) => {
        const done = await start(...a);
        stop.abort();
        return done;
      }) as typeof context.tracing.start;
      context.newPage = (async () => {
        const made = await newPage();
        opened = true;
        setTimeout(pageExists, 200);
        return made;
      }) as typeof context.newPage;
      context.close = (async (...a: Parameters<typeof close>) => {
        await page;
        return close(...a);
      }) as typeof context.close;
      return context;
    }) as typeof shared.newContext;
    const artifacts = mkdtempSync(join(tmpdir(), 'af-host-stop-page-'));
    const outcome = await Session.open({ artifacts, host, stop: stop.signal }).then(
      async (session) => { await session.close('stop-after-page'); return 'a session'; },
      () => 'refused',
    );
    shared.newContext = makeContext as typeof shared.newContext;
    assert.equal(opened, true, 'the page never opened, so this proved nothing');
    assert.equal(outcome, 'refused');
    assert.equal(await contextsDrained(shared), 0, 'the stop left a context open');
  } finally {
    await host.close();
  }
});

test('a stop that lands inside the context call closes that context and rejects', { timeout: 120_000 }, async () => {
  const app = site();
  const base = await app.url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-stop-ctx-'));
  const host = new BrowserHost({ headless: true });
  try {
    const shared = await host.get();
    const stop = new AbortController();
    const makeContext = shared.newContext.bind(shared);
    shared.newContext = (async (o?: Parameters<typeof makeContext>[0]) => {
      // The stop lands synchronously, as the context is being asked for.
      const making = makeContext(o);
      stop.abort();
      return making;
    }) as typeof shared.newContext;
    let outcome: string;
    try {
      outcome = await Session.open({ artifacts, host, stop: stop.signal }).then(
        async (session) => { await session.close('stop-in-context'); return 'a session'; },
        () => 'refused',
      );
    } finally {
      shared.newContext = makeContext as typeof shared.newContext;
    }
    assert.ok(stop.signal.aborted, 'the stop never fired, so this checked nothing');
    assert.equal(outcome, 'refused', 'an open stopped inside the context call still produced a session');
    assert.equal(await contextsDrained(shared), 0, 'the context made after the stop was left open');
    assert.equal(shared.isConnected(), true, 'the stop closed the shared browser');
  } finally {
    await host.close();
    app.server.close();
  }
});

test('host.close is idempotent, and a session closed after it does not throw', { timeout: 120_000 }, async () => {
  const artifacts = mkdtempSync(join(tmpdir(), 'af-host-close-'));
  const host = new BrowserHost({ headless: true });
  const session = await Session.open({ artifacts, host });
  await host.close();
  await host.close();
  await assert.rejects(host.get(), /closed/, 'a closed host handed out a browser');
  await assert.doesNotReject(session.close('closed-host'), 'a session closed after its host threw');
});

test('a run starts one browser for every attempt of every workflow, and leaves none running', { timeout: 120_000 }, async () => {
  const app = site();
  const base = await app.url;
  const counter = launchCounter();
  try {
    const results: WorkflowResult[] = await run({
      baseURL: base,
      artifacts: mkdtempSync(join(tmpdir(), 'af-host-run-')),
      headless: true,
      personas: [],
      attempts: 1,
      concurrency: 2,
      workflows: [
        { name: 'home-a', description: 'the home page', expect: ['Welcome home'], maxSteps: 2, independent: true },
        { name: 'home-b', description: 'the home page', expect: ['Welcome home'], maxSteps: 2, independent: true },
      ],
    });
    assert.equal(results.length, 2);
    for (const r of results) assert.equal(r.outcome.cause, 'succeeded', JSON.stringify(r.outcome, null, 2));
    assert.equal(counter.count(), 1, `two workflows in one run launched ${counter.count()} browsers`);
  } finally {
    counter.restore();
    app.server.close();
  }
  const left = await browsersLeftBelow(process.pid);
  assert.deepEqual(left, [], 'a browser started by the run is still running after it returned');
});

test('a budget spent while the shared browser is starting leaves no browser running', { timeout: 120_000 }, async () => {
  // The same budget case browser.test.ts proves for an owned browser, now through
  // the run's shared host: the launch goes on after the budget has been spent,
  // and the run must still close the browser it produced before it returns.
  const app = site(8_000);
  const base = await app.url;
  try {
    const [result] = await run({
      baseURL: base,
      artifacts: mkdtempSync(join(tmpdir(), 'af-host-late-')),
      headless: true,
      personas: [],
      attempts: 1,
      workflows: [{ name: 'late-home', description: 'the home page', expect: ['Welcome home'], maxSteps: 2, maxMs: 50 }],
    });
    assert.equal(result!.outcome.cause, 'budget-exhausted', JSON.stringify(result!.outcome, null, 2));
    const left = await browsersLeftBelow(process.pid);
    assert.deepEqual(left, [], 'a shared browser started for a workflow its budget stopped is still running');
  } finally {
    app.server.close();
  }
});

test('two concurrent workflows with different budgets share one launch, and the short budget does not fail the long one', { timeout: 120_000 }, async () => {
  // The shared launch is bounded by the run's longest budget, not by the short
  // one, so a 50 ms budget cannot fail the launch under a 60 s workflow.
  const app = site();
  const base = await app.url;
  const counter = launchCounter();
  try {
    const results: WorkflowResult[] = await run({
      baseURL: base,
      artifacts: mkdtempSync(join(tmpdir(), 'af-host-budgets-')),
      headless: true,
      personas: [],
      attempts: 1,
      concurrency: 2,
      workflows: [
        { name: 'short', description: 'the home page', expect: ['Welcome home'], maxSteps: 2, maxMs: 50, independent: true },
        { name: 'long', description: 'the home page', expect: ['Welcome home'], maxSteps: 2, maxMs: 60_000, independent: true },
      ],
    });
    const [short, long] = results;
    assert.ok(short && long, 'a workflow returned no result');
    assert.ok(
      ['succeeded', 'budget-exhausted'].includes(short!.outcome.cause),
      `the 50 ms workflow ended as ${short!.outcome.cause}: ${JSON.stringify(short!.outcome)}`,
    );
    assert.notEqual(long!.outcome.cause, 'runner-failure', `the long workflow failed as the runner: ${JSON.stringify(long!.outcome)}`);
    assert.equal(long!.outcome.cause, 'succeeded', JSON.stringify(long!.outcome, null, 2));
    assert.equal(counter.count(), 1, `the two workflows launched ${counter.count()} browsers`);
  } finally {
    counter.restore();
    app.server.close();
  }
});

test('the run limit is the longest budget plus the grace, and none when a workflow has no budget', () => {
  const wf = (maxMs?: number) => ({
    name: 'w', description: 'd', expect: [], maxSteps: 1, ...(maxMs === undefined ? {} : { maxMs }),
  }) as Parameters<typeof launchLimitFor>[0][number];
  assert.equal(launchLimitFor([wf(50), wf(60_000), wf(1_000)]), 60_000 + 250);
  assert.equal(launchLimitFor([wf(50), wf(), wf(60_000)]), undefined, 'a budgetless workflow still set a limit');
  assert.equal(launchLimitFor([]), undefined);
});

test('the host passes its launch limit to the launcher, with the 1 ms floor', async () => {
  const seen: Array<number | undefined> = [];
  const make = (launchWithinMs?: number) => new BrowserHost({
    headless: true,
    // A stub browser: this test reads the options the launch was given, and a
    // real launch under a 1 ms limit would simply time out.
    launch: async (o) => {
      seen.push(o.timeout);
      return { isConnected: () => true, close: async () => undefined } as unknown as Browser;
    },
    ...(launchWithinMs === undefined ? {} : { launchWithinMs }),
  });
  for (const limit of [5_000, 0.4, undefined]) {
    const host = make(limit);
    try {
      await host.get();
    } finally {
      await host.close();
    }
  }
  assert.deepEqual(seen, [5_000, 1, undefined]);
});
