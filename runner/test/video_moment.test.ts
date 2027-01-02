// The second a result names has to be that second of the video, so the video
// itself is asked: the page turns red when it is pressed, and nowhere else.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { BrowserHost, FILM_START_MS, Session } from '../src/browser.ts';
import { run, type SessionLike } from '../src/execute.ts';

const listen = async (html: string) => {
  const s = createServer((_q, r) => { r.setHeader('content-type', 'text/html'); r.end(html); });
  await new Promise<void>((done) => s.listen(0, '127.0.0.1', done));
  return { url: `http://127.0.0.1:${(s.address() as { port: number }).port}`, close: () => { s.closeAllConnections(); s.close(); } };
};
const PAGE = `<body style="background:#fff"><button onclick="document.body.style.background='#f00';this.remove()">Continue</button></body>`;
const workflow = (expect: string) => [{ name: 'w', description: 'Press continue.', persona: '', expect: [expect], startPath: '/', maxSteps: 2 }] as never;
const job = (baseURL: string, expect: string) =>
  ({ baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-moment-')), workflows: workflow(expect), personas: [], attempts: 1 });

// The video began somewhere inside the call that opened the page, so a named second can
// be early by up to that long.
const EARLY = FILM_START_MS / 1_000;

/** lateHost is a browser whose pages are handed over some time after their video began. */
const lateHost = (ms: number) => new BrowserHost({ launch: async (o) => {
  const browser = await chromium.launch(o);
  const context = browser.newContext.bind(browser);
  browser.newContext = async (...a) => {
    const c = await context(...a); const page = c.newPage.bind(c);
    c.newPage = async () => { const from = performance.now(); const p = await page(); await new Promise((r) => setTimeout(r, Math.max(0, ms - (performance.now() - from)))); return p; };
    return c;
  };
  return browser;
} });

/** named runs a workflow until its seconds are known. When a page takes over a second
 *  to open, none is named, and a busy machine does that now and then. */
async function named(go: () => ReturnType<typeof run>): Promise<Awaited<ReturnType<typeof run>>[number]> {
  for (let tries = 0; tries < 3; tries++) { const [r] = await go(); if (r!.evidence.stepsAt) return r!; }
  return assert.fail('no second was named in three runs');
}

/** coloursAt is the colour of the page in the video at each second, or at its last
 *  picture when the video ends before that. Past the end by more than EARLY is a second
 *  that was named outside the video. */
async function coloursAt(video: string, seconds: number[]): Promise<string[]> {
  const browser = await chromium.launch();
  try {
    const page = await browser.newPage();
    return await page.evaluate(async ({ src, seconds, early }) => {
      const v = document.createElement('video'); v.muted = true; v.src = src;
      await new Promise((ok, no) => { v.onloadeddata = ok; v.onerror = no; });
      await new Promise((ok) => { v.onseeked = ok; v.currentTime = 1e6; });
      const end = v.currentTime;
      const c = document.createElement('canvas'); c.width = c.height = 1; const x = c.getContext('2d')!; const out: string[] = [];
      // `seeked` can come while the video still hands out the picture it had before, so
      // this waits until the one of that second is there.
      const show = (s: number) => new Promise<void>((ok, no) => {
        const late = setTimeout(() => no(new Error(`the video showed no picture of second ${s}`)), 10_000);
        const wait = () => v.requestVideoFrameCallback((_, picture) => { if (Math.abs(picture.mediaTime - s) < 0.1) { clearTimeout(late); ok(); } else wait(); });
        wait(); v.currentTime = s;
      });
      for (const s of seconds) {
        if (s > end + early) throw new Error(`second ${s - early} was named, and the video ends at ${end}`);
        await show(Math.min(s, end - 0.05));
        x.drawImage(v, v.videoWidth / 2, v.videoHeight / 2, 1, 1, 0, 0, 1, 1);
        // A video keeps colours roughly, so each part counts as on or off.
        out.push([...x.getImageData(0, 0, 1, 1).data].slice(0, 3).map((part) => (part > 128 ? 'f' : '0')).join(''));
      }
      return out;
    }, { src: `data:video/webm;base64,${readFileSync(video).toString('base64')}`, seconds, early: EARLY });
  } finally { await browser.close(); }
}

test('the second a failed workflow names is that second of its video', { timeout: 120_000 }, async () => {
  // The clock starts with the process and the video does not. In a young process
  // the two are close enough to be taken for each other.
  await new Promise((r) => setTimeout(r, Math.max(0, 8_000 - performance.now())));
  const app = await listen(PAGE);
  try {
    const r = await named(() => run(job(app.url, '"Never shown"')));
    const { video, stepsAt, failedAt } = r!.evidence;
    assert.notEqual(r!.outcome.verdict, 'pass');
    assert.equal(stepsAt?.length, r!.steps.length);
    assert.equal(failedAt, stepsAt!.at(-1));
    const pressed = stepsAt![r!.steps.findIndex((s) => s.startsWith('Press'))]!;
    assert.deepEqual(await coloursAt(video!, [Math.max(0, pressed - 3), pressed + EARLY]), ['fff', 'f00'], `pressed at ${pressed}`);
  } finally { app.close(); }
});

test('a workflow that passed names no failing second', { timeout: 120_000 }, async () => {
  // The button the task names has to be there: text that shows before the press proves nothing.
  const app = await listen(`<button onclick="document.body.textContent='Shown'">Continue</button>`);
  try {
    const r = await named(() => run(job(app.url, '"Shown"')));
    assert.equal(r!.outcome.verdict, 'pass', r!.outcome.detail);
    assert.ok(r!.evidence.stepsAt!.length > 0);
    assert.equal('failedAt' in r!.evidence, false);
  } finally { app.close(); }
});

test('steps of an attempt that is not on the video get no second', { timeout: 120_000 }, async () => {
  const app = await listen(PAGE); let opened = 0;
  try {
    const [r] = await run({ ...job(app.url, '"Never shown"'), attempts: 2, open: async (o) => {
      const s = await Session.open(o);
      if (++opened === 1) return s;
      return Object.assign(Object.create(s), { page: () => { throw new Error('broke'); }, filmed: () => s.filmed(), reached: () => s.reached(), fault: () => s.fault(), errors: () => s.errors(),
        markSignedIn: () => s.markSignedIn(), snapshot: () => s.snapshot(), close: (...a: Parameters<Session['close']>) => s.close(...a) }) as SessionLike;
    } });
    if (opened === 2) { assert.ok(r!.evidence.video); assert.ok(r!.steps.length > 0); assert.equal('stepsAt' in r!.evidence || 'failedAt' in r!.evidence, false); }
    else assert.fail('the second attempt was not made');
  } finally { app.close(); }
});

test('a flaky workflow names the second of the attempt that failed, on its own video', { timeout: 180_000 }, async () => {
  // The first try is slow, turns red and shows nothing. The second is quick and
  // passes, so its second is one where the first video is still white.
  let tries = 0;
  const server = createServer((q, r) => {
    if (q.url !== '/') { r.writeHead(404).end(); return; }
    const second = ++tries > 1;
    setTimeout(() => {
      r.setHeader('content-type', 'text/html');
      r.end(`<body style="background:#fff"><button onclick="document.body.style.background='${second ? '#0f0' : '#f00'}';${second ? "document.body.append('Done');" : ''}this.remove()">Continue</button></body>`);
    }, second ? 0 : 4_000);
  });
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
  try {
    const r = await named(() => { tries = 0; return run({ ...job(`http://127.0.0.1:${(server.address() as { port: number }).port}`, '"Done"'), attempts: 2 }); });
    assert.equal(r!.outcome.verdict, 'flaky', r!.outcome.detail);
    const { video, stepsAt, failedAt } = r!.evidence;
    assert.equal(failedAt, stepsAt!.at(-1));
    const pressed = stepsAt![r!.steps.findIndex((s) => s.startsWith('Press'))]!;
    assert.deepEqual(await coloursAt(video!, [pressed + EARLY]), ['f00'], `pressed at ${pressed}`);
  } finally { server.closeAllConnections(); server.close(); }
});

test('an attempt whose video was lost does not put its seconds on an earlier one', { timeout: 120_000 }, async () => {
  const app = await listen(PAGE); let opened = 0;
  try {
    const [r] = await run({ ...job(app.url, '"Never shown"'), attempts: 2, open: async (o) => {
      const s = await Session.open(o);
      if (++opened === 2) { const close = s.close.bind(s); s.close = async (...a) => { await close(...a); throw new Error('the video was lost'); }; }
      return s;
    } });
    assert.equal(opened, 2, 'the control: there was a second attempt');
    assert.ok(r!.evidence.video);
    assert.equal('stepsAt' in r!.evidence || 'failedAt' in r!.evidence, false);
  } finally { app.close(); }
});

test('workflows beside each other in one browser each name the second of their own video', { timeout: 180_000 }, async (t) => {
  // Each page answers much later than the one before and turns its own colour, so a
  // second taken from a neighbour's video, or from the browser's start, shows
  // the wrong page. The last one has to wait for a place, and starts late.
  const colours = ['f00', '0f0', '00f', '0ff', 'f0f'];
  let open = 0; let most = 0; const took: number[] = [];
  const server = createServer((q, r) => {
    const n = Number(q.url!.slice(2));
    if (!q.url!.startsWith('/w')) { r.writeHead(404).end(); return; }
    setTimeout(() => {
      r.setHeader('content-type', 'text/html');
      r.end(`<body style="background:#fff"><button onclick="document.body.style.background='#${colours[n]}';this.remove()">Continue</button></body>`);
    }, 500 + n * 2_500);
  });
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
  try {
    const results = await run({
      ...job(`http://127.0.0.1:${(server.address() as { port: number }).port}`, ''), concurrency: 4,
      workflows: colours.map((_, n) => ({ name: `w${n}`, description: 'Press continue.', persona: '', expect: ['"Never shown"'], startPath: `/w${n}`, maxSteps: 2, independent: true })) as never,
      open: async (o) => {
        const from = performance.now(); const s = await Session.open(o); took.push(performance.now() - from);
        most = Math.max(most, ++open);
        const close = s.close.bind(s);
        s.close = async (...a) => { try { return await close(...a); } finally { open--; } };
        return s;
      },
    });
    assert.equal(most, 4, 'the control: four did run at once');
    // One whose page took too long to open names no second, and only such a one.
    const slow = results.filter((r) => !r.evidence.stepsAt).length;
    assert.ok(slow <= took.filter((ms) => ms > FILM_START_MS).length, `${slow} without a second, opened in ${took.map(Math.round).join(', ')} ms`);
    if (slow === colours.length) { t.skip('this machine needed over a second to open each page, so no second was named'); return; }
    for (const [n, r] of results.entries()) {
      if (!r.evidence.stepsAt) continue;
      const pressed = r.evidence.stepsAt[r.steps.findIndex((s) => s.startsWith('Press'))]!;
      // Before the page arrives the video is white or black, by how far the browser was.
      const [before, after] = await coloursAt(r.evidence.video!, [Math.max(0, pressed - 2.5), pressed + EARLY]);
      assert.equal(after, colours[n], `w${n} pressed at ${pressed}`); assert.notEqual(before, colours[n], `w${n} pressed at ${pressed}, and shown long before`);
    }
  } finally { server.closeAllConnections(); server.close(); }
});

test('a video that began well before the page was handed over still shows the press at its second', { timeout: 120_000 }, async () => {
  const app = await listen(PAGE); const host = lateHost(700);
  try {
    const r = await named(() => run({ ...job(app.url, '"Never shown"'), open: (o) => Session.open({ ...o, host }) }));
    const { video, stepsAt } = r!.evidence; const pressed = stepsAt![r!.steps.findIndex((s) => s.startsWith('Press'))]!;
    assert.deepEqual(await coloursAt(video!, [Math.max(0, pressed - 3), pressed + EARLY]), ['fff', 'f00'], `pressed at ${pressed}`);
  } finally { await host.close(); app.close(); }
});

test('a video whose start is not known gets no second', { timeout: 120_000 }, async () => {
  const app = await listen(PAGE);
  const host = lateHost(1_200);
  try {
    const [r] = await run({ ...job(app.url, '"Never shown"'), open: (o) => Session.open({ ...o, host }) });
    assert.ok(r!.evidence.video);
    assert.ok(r!.steps.length > 0);
    assert.equal('stepsAt' in r!.evidence || 'failedAt' in r!.evidence, false);
  } finally { await host.close(); app.close(); }
});
