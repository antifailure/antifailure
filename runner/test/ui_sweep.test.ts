import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { startDefectApp, DEFECTS, type DefectApp } from './fixtures/uidefects/server.ts';
import { limitCalls } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { repeated, sentTwice, sweep, trackPosts } from '../src/ui/sweep.ts';
import { rate, wilson } from '../src/ui/stats.ts';

let browser: Browser; let broken: DefectApp; let healthy: DefectApp;
before(async () => { [browser, broken, healthy] = await Promise.all([chromium.launch(), startDefectApp(), startDefectApp([])]); });
after(async () => { await Promise.all([browser.close(), broken.close(), healthy.close()]); });
const open = async () => { const c = await browser.newContext(); const pw = await c.newPage(); limitCalls(pw); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() }; };
const kinds = (r: { observations: readonly { kind: string }[] }) => r.observations.map((o) => o.kind);

describe('pressing everything in a hurry', { concurrency: 3 }, () => {
  for (const [page, kind] of [['double-submit', 'double_submit'], ['race', 'stale_response'], ['unhydrated', 'dead_control']] as const) {
    test(`/${page} is ${kind}`, async () => assert.deepEqual(kinds(await sweep({ open, url: `${broken.url}/${page}`, seed: 's' })), [kind]));
  }
  for (const page of DEFECTS) test(`healthy /${page} reports nothing`, async () => assert.deepEqual((await sweep({ open, url: `${healthy.url}/${page}`, seed: 's' })).observations, []));
  // Whichever window does not open, the page is either judged or said not to be, and one
  // that is not said counts as looked at.
  test('a window that does not open is never kept quiet', { timeout: 180_000 }, async () => {
    const page = '<!doctype html><title>x</title><link rel="icon" href="data:,"><h1>Lists</h1><button onclick="go(1)">First</button><button onclick="go(2)">Second</button><p id="o"></p><script>const go=(n)=>fetch("/list/"+n).then((r)=>r.text()).then((t)=>{o.textContent=t})</script>';
    const run = async (lost: number) => {
      let n = 0;
      const r = await sweep({ seed: 's', url: 'http://app.test/', open: async () => {
        if (++n === lost) throw new Error('no window');
        const p = await open(); await p.pw.route('http://app.test/**', (x) => { const { pathname } = new URL(x.request().url()); return x.fulfill(pathname === '/' ? { contentType: 'text/html', body: page } : { body: `List ${pathname.slice(6)}` }); }); return p;
      } });
      return { n, r };
    };
    const { n, r: well } = await run(0); assert.deepEqual([kinds(well), well.missing], [['stale_response'], []]);
    const quiet: number[] = []; const all = Array.from({ length: n - 1 }, (_, i) => i + 2);
    for (let i = 0; i < all.length; i += 4) await Promise.all(all.slice(i, i + 4).map(async (k) => { const { r } = await run(k); if (!r.missing.some((m) => m.includes('no window'))) quiet.push(k); }));
    assert.deepEqual(quiet, []);
  });
  test('a form that refuses to send has answered, and a button beside it has not', async () => {
    const one = async (html: string) => sweep({ seed: 's', url: 'http://app.test/', open: async () => { const p = await open(); await p.pw.route('http://app.test/', (r) => r.fulfill({ contentType: 'text/html', body: `<!doctype html><body>${html}` })); return p; } });
    const js = '<script>document.forms[0].onsubmit=(e)=>e.preventDefault()</script>';
    const [required, jumps, dead] = await Promise.all([
      one(`<form><label>Email <input type="email" required></label><button>Invite</button></form>${js}`),
      one('<input id="i"><button onclick="i.focus()">Edit</button>'),
      one('<input id="i"><button>Edit</button>'),
    ]);
    assert.deepEqual(kinds(required), []); assert.deepEqual(kinds(jumps), []); assert.deepEqual(kinds(dead), ['dead_control']);
  });
  test('the tab that is open does nothing when it is pressed, and a dead tab is still found', async () => {
    const one = async (html: string) => kinds(await sweep({ seed: 's', url: 'http://app.test/', open: async () => { const p = await open(); await p.pw.route('http://app.test/', (r) => r.fulfill({ contentType: 'text/html', body: `<!doctype html><body>${html}<p id="o">Page 1</p>` })); return p; } }));
    const other = `<button class="tab" onclick="o.textContent='Page '+Math.random()">Body</button>`;
    const got = await Promise.all([
      one(`<div><button class="tab active">Parameters</button>${other}</div>`),
      one(`<ul><li class="is-active"><button>Parameters</button></li><li><button onclick="o.textContent='Page '+Math.random()">Body</button></li></ul>`),
      one(`<div><button class="tab">Parameters</button>${other}</div>`),
      one('<div><button class="tab active">Parameters</button></div>'),
      one(`<div><button class="btn active">Parameters</button><button class="link" onclick="o.textContent='Page '+Math.random()">Help</button></div>`),
      one(`<div><button class="tab active">Parameters</button><button class="tab active">Headers</button></div>`),
      one(`<ul><li class="is-active"><button>Archive</button><button onclick="o.textContent='Page '+Math.random()">Open</button></li><li><button onclick="o.textContent='Page '+Math.random()">Body</button></li></ul>`),
    ]);
    assert.deepEqual(got, [[], [], ['dead_control'], ['dead_control'], ['dead_control'], ['dead_control', 'dead_control'], ['dead_control']]);
  });
  test('the server agrees about how many orders there were', async () => {
    for (const [planted, want] of [[['double-submit'], 2], [[], 1]] as const) {
      const app = await startDefectApp(planted); const p = await open();
      try {
        await p.pw.goto(`${app.url}/double-submit`);
        const b = (await p.pw.getByRole('button').boundingBox())!;
        await p.pw.mouse.dblclick(b.x + 20, b.y + 20); await p.pw.waitForTimeout(600);
        assert.equal(app.ledger.orders, want);
      } finally { await p.close(); await app.close(); }
    }
  });
});

test('what counts as sending it twice', () => {
  const p = { method: 'POST', path: '/a', body: '1', key: '', began: 10, ended: 100 };
  const later = { ...p, began: 70, ended: 160 };
  assert.equal(repeated([p, later])?.times, 2);
  assert.equal(repeated([p, { ...later, began: 101 }]), undefined, 'the first had been answered, so this is a second order');
  assert.equal(repeated([p, { ...later, body: '2' }]), undefined);
  assert.equal(repeated([{ ...p, key: 'k' }, { ...later, key: 'k' }]), undefined);
});
// The page has its answer, takes the next press for a new one, and only then does the answer
// end. The end was taken for the answer. The server holds the order here, so that a machine
// of any speed sees the same: the first answer ends, or begins, when the second request came.
test('a request sent after the answer is a new one, and one sent before it is not', { timeout: 60_000 }, async () => {
  for (const [waits, want, why] of [[true, undefined, 'the page had its answer before it sent again'], [false, 2, 'the page sent again without an answer']] as const) {
    let second = () => {}; let heard = () => false; let saves = 0; const came = new Promise<void>((ok) => { second = ok; });
    const shop = createServer((q, r) => { void (async () => {
      if (q.url !== '/api/save') { r.writeHead(200, { 'content-type': 'text/html' }); r.end(`<!doctype html><title>x</title><link rel="icon" href="data:,"><button>Save</button>`); return; }
      if (++saves === 2) second();
      const first = saves === 1; if (first && !waits) await came;
      // It ends after we have heard of the second, because both heard in one millisecond
      // are not one during the other, and a busy browser tells of the second late.
      r.writeHead(200, { 'content-type': 'text/plain' }); r.write('o'); if (first) { await came; while (!heard()) await new Promise((ok) => setTimeout(ok, 5)); } r.end('k');
    })(); });
    await new Promise<void>((ok) => shop.listen(0, '127.0.0.1', ok));
    const p = await open();
    try {
      await p.pw.goto(`http://127.0.0.1:${(shop.address() as { port: number }).port}/`);
      const posts = await trackPosts(p.pw);
      heard = () => posts.sent.length === 2 && Date.now() > posts.sent[1]!.began;
      await p.pw.evaluate(async (waits) => { const save = () => fetch('/api/save', { method: 'POST', body: 'x' }); const one = save(); if (waits) await one; await Promise.all([one, save()].map(async (r) => (await r).text())); }, waits);
      while (posts.sent.some((s) => s.ended === undefined)) await p.pw.waitForTimeout(20);
      assert.equal(repeated(posts.sent)?.times, 2, 'the control: by the times we heard of them they overlap');
      assert.equal((await sentTwice(posts, 'button'))?.times, want, why);
      // A busy browser tells of all of it in one millisecond. Its own clock still knows.
      for (const s of posts.sent) Object.assign(s, { began: 1, ended: 1 });
      assert.equal(repeated(posts.sent), undefined, 'the control: by these times nothing overlaps');
      assert.equal((await sentTwice(posts, 'button'))?.times, want, `${why}, and we heard of both at once`);
    } finally { await p.close(); shop.closeAllConnections(); shop.close(); }
  }
});
test('rates carry their doubt', () => {
  const near = (a: number, b: number) => assert.ok(Math.abs(a - b) < 0.001, `${a} is not ${b}`);
  near(wilson(0, 10).low, 0); near(wilson(0, 10).high, 0.2775);
  near(wilson(10, 10).low, 0.7225); near(wilson(10, 10).high, 1);
  near(wilson(3, 40).low, 0.0258); near(wilson(3, 40).high, 0.1986);
  assert.deepEqual(wilson(0, 0), { low: 0, high: 1 });
  assert.equal(rate([7, 2, 9], 40).first, 2);
});

// Two presses that ask the same question are not two orders. The same request
// from a button that may make something still is.
describe('what is asked twice and what is sent twice', { concurrency: 4 }, () => {
  const press = async (control: string, body: string, answers: 'the same' | 'a new id' | 'created' = 'the same') => { let made = 0; return kinds(await sweep({ seed: 's', url: 'http://app.test/', open: async () => {
    const p = await open();
    await p.pw.route('http://app.test/**', (r) => (r.request().method() === 'POST' ? r.fulfill({ status: answers === 'created' ? 201 : 200, contentType: 'application/json', body: JSON.stringify(answers === 'a new id' ? { draft: { id: ++made } } : { invoices: [{ id: 7 }, { id: 8 }] }) })
      : r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><body>${control}<p id="o">Nothing yet.</p><script>let n=0;document.querySelector('button').onclick=async()=>{await fetch('/api/x',{method:'POST',body:${JSON.stringify(body)}});o.textContent='Here it is, '+(++n)}</script></body></html>` })));
    return p;
  } })); };
  const button = '<button>Invoices</button>'; const tab = '<div role="tablist"><button role="tab" aria-selected="false">Invoices</button></div>';
  for (const [name, control, body, want, answers] of [
    ['a tab that only asks', tab, '{"tab":"invoices"}', [], 'the same'], ['a tab that makes a draft each time', tab, '{"tab":"new"}', ['double_submit'], 'a new id'], ['a tab whose answer says created', tab, '{"tab":"new"}', ['double_submit'], 'created'],
    ['a button that sends the same', button, '{"tab":"invoices"}', ['double_submit'], 'the same'],
    ['a button that asks by GraphQL', button, '{"query":"{ invoices { id } }"}', [], 'the same'], ['a button that changes by GraphQL', button, '{"query":"mutation { pay }"}', ['double_submit'], 'the same'],
  ] as const) test(name, async () => assert.deepEqual(await press(control, body, answers), want));
});

// A link can ask for its page before it is pressed, and a press before the answer
// does nothing that shows. A control that does nothing afterwards either is dead.
describe('a press while the page waits for an answer', { concurrency: 3 }, () => {
  const LINK = '<a href="/next">Environments</a>'; const DEAD = '<button>Environments</button>';
  const swept = async (control: string, asks: '/slow' | '/stream') => {
    const s = createServer((q, r) => {
      // Longer than a page is given to settle and be pressed twice.
      if (q.url === '/slow') setTimeout(() => r.end('The environments'), 12_000);
      else if (q.url === '/stream') r.writeHead(200, { 'content-type': 'text/plain' }).write('first');
      else r.writeHead(200, { 'content-type': 'text/html' }).end(`<!doctype html><html lang="en"><title>Shop</title><body><nav>${control}</nav><main id="m">Network</main><script>
        const page = fetch('${asks}').then((r) => r.text()); const link = document.querySelector('a');
        if (link) link.onclick = async (e) => { e.preventDefault(); m.textContent = await page; history.pushState({}, '', '/next'); };
        else page.then((t) => { m.textContent = t; });</script></body></html>`);
    });
    await new Promise<void>((ok) => { s.listen(0, '127.0.0.1', ok); });
    try { return kinds(await sweep({ open, url: `http://127.0.0.1:${(s.address() as AddressInfo).port}/`, seed: 's' })); }
    finally { s.closeAllConnections(); s.close(); }
  };
  test('a link that waits for its page is not dead', async () => assert.deepEqual(await swept(LINK, '/slow'), []));
  test('a dead button on a page that waits is found', async () => assert.deepEqual(await swept(DEAD, '/slow'), ['dead_control']));
  test('a dead button beside a stream that never ends is found', async () => assert.deepEqual(await swept(DEAD, '/stream'), ['dead_control']));
});
