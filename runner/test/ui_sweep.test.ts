import { after, before, describe, test as run } from 'node:test';
import assert from 'node:assert/strict';
import { AsyncLocalStorage } from 'node:async_hooks';
import { createServer } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { startDefectApp, DEFECTS, type DefectApp } from './fixtures/uidefects/server.ts';
import { limitCalls, openWindow, setOpening, shut } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { repeated, sentTwice, sweep, type SweepRun, trackPosts } from '../src/ui/sweep.ts';
import { rate, wilson } from '../src/ui/stats.ts';

let browser: Browser; let broken: DefectApp; let healthy: DefectApp;
// One that stands still ends, and says at which step. The longest good one takes a little
// over a minute on a slow machine.
const STILL = 180_000; const steps = new AsyncLocalStorage<string[]>();
function test(name: string, act: () => unknown, limit = STILL + 30_000): void {
  run(name, { timeout: limit }, () => { const done: string[] = []; return steps.run(done, async () => {
    let timer: NodeJS.Timeout | undefined;
    const still = new Promise<never>((_, no) => { timer = setTimeout(() => no(new Error(`"${name}" was not over after ${STILL / 1_000} seconds. Its last steps: ${done.slice(-12).join(', ')}`)), STILL); });
    try { await Promise.race([act(), still]); } finally { clearTimeout(timer); }
  }); });
}
before(async () => { [browser, broken, healthy] = await Promise.all([chromium.launch(), startDefectApp(), startDefectApp([])]); });
after(async () => { await Promise.all([browser.close(), broken.close(), healthy.close()]); });
let windows = 0;
// Opened and closed as the inspection does it, with its limits.
const open = async () => {
  const done = steps.getStore() ?? []; const n = ++windows; const from = Date.now(); const at = (what: string) => { done.push(`window ${n} ${what} (${Date.now() - from} ms)`); };
  at('is opened');
  const w = await openWindow(() => browser.newContext(), async (c, step) => { const pw = await step('opening a tab', c.newPage()); limitCalls(pw); return { c, pw, watch: await step('listening to a tab', Watch.attach(c, pw)) }; });
  at('is open');
  for (const name of ['goto', 'route'] as const) { const does = w.pw[name].bind(w.pw) as (...a: unknown[]) => Promise<unknown>; Object.assign(w.pw, { [name]: async (...a: unknown[]) => { at(name); const r = await does(...a); at(`${name} done`); return r; } }); }
  const line = w.c.newCDPSession.bind(w.c); w.c.newCDPSession = async (p) => { at('asks for a line'); const r = await line(p); at('has a line'); return r; };
  return { pw: w.pw, watch: w.watch, close: async () => { at('is closed'); await shut(w.c); at('is gone'); } };
};
const kinds = (r: { observations: readonly { kind: string }[] }) => r.observations.map((o) => o.kind);

describe('pressing everything in a hurry', { concurrency: 3 }, () => {
  for (const [page, kind] of [['double-submit', 'double_submit'], ['race', 'stale_response'], ['unhydrated', 'dead_control']] as const) {
    test(`/${page} is ${kind}`, async () => assert.deepEqual(kinds(await sweep({ open, url: `${broken.url}/${page}`, seed: 's' })), [kind]));
  }
  for (const page of DEFECTS) test(`healthy /${page} reports nothing`, async () => assert.deepEqual((await sweep({ open, url: `${healthy.url}/${page}`, seed: 's' })).observations, []));
  // Whichever window does not open, the page is either judged or said not to be, and one
  // that is not said counts as looked at.
  test('a window that does not open is never kept quiet', async () => {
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
test('a request sent after the answer is a new one, and one sent before it is not', async () => {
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
}, 60_000);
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
  const press = async (control: string, body: string, answers: 'the same' | 'a new id' | 'created' = 'the same') => { let made = 0; let sent = 0; const r = await sweep({ seed: 's', url: 'http://app.test/', open: async () => {
    const p = await open();
    await p.pw.route('http://app.test/**', (r) => (r.request().method() === 'POST' && ++sent ? r.fulfill({ status: answers === 'created' ? 201 : 200, contentType: 'application/json', body: JSON.stringify(answers === 'a new id' ? { draft: { id: ++made } } : { invoices: [{ id: 7 }, { id: 8 }] }) })
      : r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><body>${control}<p id="o">Nothing yet.</p><script>let n=0;document.querySelector('button').onclick=async()=>{await fetch('/api/x',{method:'POST',body:${JSON.stringify(body)}});o.textContent='Here it is, '+(++n)}</script></body></html>` })));
    return p;
  } }); return { sent, r }; };
  const button = '<button>Invoices</button>'; const tab = '<div role="tablist"><button role="tab" aria-selected="false">Invoices</button></div>';
  for (const [name, control, body, want, answers] of [
    ['a tab that only asks', tab, '{"tab":"invoices"}', [], 'the same'], ['a tab that makes a draft each time', tab, '{"tab":"new"}', ['double_submit'], 'a new id'], ['a tab whose answer says created', tab, '{"tab":"new"}', ['double_submit'], 'created'],
    ['a button that sends the same', button, '{"tab":"invoices"}', ['double_submit'], 'the same'],
    ['a button that asks by GraphQL', button, '{"query":"{ invoices { id } }"}', [], 'the same'], ['a button that changes by GraphQL', button, '{"query":"mutation { pay }"}', ['double_submit'], 'the same'],
  ] as const) test(name, async () => {
    const { sent, r } = await press(control, body, answers); assert.deepEqual({ found: kinds(r), missing: r.missing }, { found: want, missing: [] });
    // Once by itself, twice in a hurry, and once to see what it asks for. Without this, one
    // that was never pressed would pass.
    assert.equal(sent, 4);
  });
});

// On a slow machine the second press comes late, or what a press sends does. Then the page
// is judged all the same, or it is said that it was not.
describe('two presses on a slow machine', { concurrency: 4 }, () => {
  /** slowly sweeps one page. html is told which opening of it this is: the first lists what
   *  is there, the second presses the first control once, and the third presses it twice. */
  const slowly = async (html: string | ((opened: number) => string), late: { readonly press?: number; readonly choice?: number } = {}, more: Pick<SweepRun, 'only' | 'maxControls'> = {}) => {
    let opened = 0;
    const r = await sweep({ ...more, seed: 's', url: 'http://app.test/', open: async () => {
      const p = await open(); const n = ++opened; const { mouse } = p.pw; const click = mouse.click.bind(mouse); const wait = p.pw.waitForTimeout.bind(p.pw); let presses = 0;
      if (late.press) mouse.click = async (...a) => { if (++presses === 2) await wait(late.press!); await click(...a); };
      // The pause between two quick choices, which nothing else is as long as.
      if (late.choice) p.pw.waitForTimeout = (ms) => wait(ms === 120 ? late.choice! : ms);
      await p.pw.route('http://app.test/**', (x) => { const { pathname } = new URL(x.request().url()); return x.fulfill(pathname === '/' ? { contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,"><h1>Shop</h1>${typeof html === 'string' ? html : html(n)}` } : { body: `List ${pathname.slice(6)}` }); });
      return p;
    } });
    return { found: kinds(r), missing: r.missing.join('\n') };
  };
  const pay = (then: string) => `<button id="b">Pay</button><p id="o"></p><script>const pay=()=>fetch('/pay',{method:'POST',body:'x'});b.onclick=()=>{${then}}</script>`;
  const lists = (then: string, shows = 't') => `<button onclick="go(1)">First</button><button onclick="go(2)">Second</button><p id="o"></p><script>const get=(n)=>fetch('/list/'+n).then((r)=>r.text()).then((t)=>{o.textContent=${shows}});const go=(n)=>{${then}}</script>`;
  const found = (kind: string) => ({ found: [kind], missing: '' });
  for (const [what, html, late, want] of [
    ['a second press that comes late still counts', pay('pay()'), { press: 1_500 }, found('double_submit')],
    ['a button that sends once is healthy, also when the second press comes late', pay('b.disabled=true;pay()'), { press: 1_500 }, { found: [], missing: '' }],
    ['two orders that differ only in a long number are two orders', pay("fetch('/pay',{method:'POST',body:'order '+(window.n=(window.n??9000000000)+1)})"), {}, { found: [], missing: '' }],
    ['what a press sends may leave late', pay('setTimeout(pay,1400)'), {}, found('double_submit')],
    ['what a press sends may leave later still while the page says that it works', pay("o.textContent='Saving...';setTimeout(pay,3000)"), {}, found('double_submit')],
    ['a choice may ask late', lists('setTimeout(()=>get(n),400)'), {}, found('stale_response')],
  ] as const) test(what, async () => assert.deepEqual(await slowly(html, late), want));
  for (const [what, html, late, says] of [
    ['a second press after the answer', pay('pay()'), { press: 12_000 }, /Could not compare two quick presses of "Pay" on http:\/\/app\.test\/: the first had been answered before the second came/],
    ['nothing sent, though one press sent something', (n: number) => pay(n === 3 ? 'setTimeout(pay,15000)' : 'pay()'), {}, /Could not compare two quick presses of "Pay" .*what a press sends did not come within 10 seconds/],
    ['nothing sent, though the page says that it works', (n: number) => pay(n === 3 ? "o.textContent='Saving...';setTimeout(pay,15000)" : "o.textContent='Saving...'"), {}, /Could not compare two quick presses of "Pay" .*what a press sends did not come within 10 seconds/],
    ['a page that shows something else each time', lists('get(n)', 't+Math.random()'), {}, /shows something different each time "First" and then "Second" are pressed on http:\/\/app\.test\//],
    ['a second choice after the answer', lists('get(n)'), { choice: 9_000 }, /Could not compare "First" and then "Second" .*the first had been answered before the second came/],
    ['a choice that asks for nothing in time', (n: number) => lists(n > 5 ? 'setTimeout(()=>get(n),15000)' : 'get(n)'), {}, /Could not press "First" before another choice on .*: what a press sends did not come within 10 seconds/],
  ] as const) test(`${what} is said`, async () => { const r = await slowly(html, late); assert.deepEqual(r.found, [], r.missing); assert.match(r.missing, says); });
  // Only what is asked about is pressed, and the target branch may have it further down.
  test('a control that is asked about is pressed wherever it stands', async () => {
    const html = `<button onclick="o.textContent='x'">Other</button>${pay('pay()')}`; const ask = (name: string) => slowly(html, {}, { maxControls: 1, only: { controls: new Set([name]), hurried: false, search: false } });
    assert.deepEqual((await ask('Pay')).found, ['double_submit']); assert.deepEqual((await ask('Other')).found, []);
  });
  test('asked about one choice, it is still known that the other asks something', async () => {
    const r = await slowly((n) => lists(n > 5 ? 'setTimeout(()=>get(n),15000)' : 'get(n)'), {}, { only: { controls: new Set(['Second']), hurried: true, search: false } });
    assert.deepEqual(r.found, [], r.missing); assert.match(r.missing, /Could not press "First" before another choice on .*: what a press sends did not come within 10 seconds/);
  });
});

// Each of them says that it is at work, and never sends anything.
test('a page full of buttons that only say that they are at work is waited for once', async () => {
  const names = Array.from({ length: 22 }, (_, i) => `Save ${String.fromCharCode(97 + i)}`);
  // A page that is waited for is asked again and again whether it is still at work.
  const asked: number[] = [];
  const r = await sweep({ seed: 's', url: 'http://app.test/', open: async () => {
    const p = await open(); const n = asked.push(0) - 1; const ask = p.pw.evaluate.bind(p.pw) as (...a: unknown[]) => Promise<unknown>;
    Object.assign(p.pw, { evaluate: (...a: unknown[]) => { asked[n]!++; return ask(...a); } });
    await p.pw.route('http://app.test/**', (x) => x.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,">${names.map((n) => `<button onclick="o.textContent='Saving...'">${n}</button>`).join('')}<button onclick="setTimeout(()=>fetch('/pay',{method:'POST',body:'x'}),1400)">Pay</button><p id="o"></p>` })); return p;
  } });
  assert.deepEqual(kinds(r), ['double_submit'], 'one that is known to send something is still waited for');
  // Four are pressed at a time, so four may wait before the first has waited for nothing.
  assert.ok(asked.filter((n) => n > 90).length <= 4, `asked: ${asked.join(', ')}`);
  assert.equal(r.missing.length, 1, r.missing.join('\n')); assert.equal(r.missing[0], `Could not compare two quick presses of ${names.slice(0, 20).map((n) => `"${n}"`).join(', ')} and 2 more on http://app.test/: ${AT_WORK}`);
});
const AT_WORK = 'the page says that it is at work, and what a press sends did not come within 10 seconds. After one of them the others were not waited for that long.';
test('one that was compared is not said to be left out, and one that was left out is named', async () => {
  const buttons = (names: readonly string[], then = '') => names.map((n) => `<button onclick="o.textContent='Saving...';${then}">${n}</button>`).join('');
  const send = "fetch('/pay',{method:'POST',body:this.textContent})"; const LATER = `setTimeout(()=>${send},3000)`; const SAVE = buttons(['Save a', 'Save b', 'Save c', 'Save d']);
  // One that sends with its second press was compared, and is waited for when it is pressed once.
  const SECOND = `this.n=(this.n??0)+1;if(this.n===2)${send}`; const OTHER = `<button onclick="document.title='Open'">Other</button>`;
  const one = async (html: string) => { const r = await sweep({ seed: 's', url: 'http://app.test/', open: async () => { const p = await open(); await p.pw.route('http://app.test/**', (x) => x.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,">${html}<p id="o"></p>` })); return p; } }); return { found: kinds(r), missing: r.missing }; };
  const [first, two, last, alone, both] = await Promise.all([one(buttons(['Pay'], LATER) + SAVE), one(buttons(['Pay', 'Order'], LATER) + SAVE), one(SAVE + buttons(['Pay'], LATER)), one(buttons(['Pay'], SECOND) + OTHER), one(buttons(['Pay', 'Order'], SECOND))]);
  const not = (names: string) => `Could not compare two quick presses of ${names} on http://app.test/: ${AT_WORK}`; const SAVES = '"Save a", "Save b", "Save c" and "Save d"';
  const tried = (names: string, why: string) => `Could not try ${names} before another choice on http://app.test/: the page says that it is at work, and ${why}`;
  assert.deepEqual(first, { found: ['double_submit'], missing: [not(SAVES), tried('"Pay"', 'after it had sent nothing for 10 seconds for another control, this one was not waited for that long.')] });
  assert.deepEqual(two, { found: ['double_submit', 'double_submit'], missing: [not(SAVES), tried('"Pay" and "Order"', 'after it had sent nothing for 10 seconds for another control, these were not waited for that long.')] });
  assert.deepEqual(last, { found: [], missing: [not('"Save a", "Save b", "Save c", "Save d" and "Pay"')] });
  assert.deepEqual(alone, { found: [], missing: [tried('"Pay"', 'what a press sends did not come within 10 seconds.')] });
  assert.deepEqual(both, { found: [], missing: [tried('"Pay" and "Order"', 'what a press sends did not come within 10 seconds. After one of them the others were not waited for that long.')] });
});

// A link can ask for its page before it is pressed, and a press before the answer
// does nothing that shows. A control that does nothing afterwards either is dead.
describe('a press while the page waits for an answer', { concurrency: 4 }, () => {
  const LINK = '<a href="/next">Environments</a>'; const DEAD = '<button>Environments</button>';
  /** at is when /slow is answered: after a time, or the moment the control is pressed, which
   *  is where a slow machine puts it. */
  const swept = async (control: string, asks: '/slow' | '/stream', at: { readonly ms?: number; readonly press?: boolean; readonly before?: boolean; readonly heard?: number; readonly load?: string; opened?: number; stalls?: boolean; stalled?: boolean } = { ms: 12_000 }) => {
    let pressed: () => void = () => undefined; let opened = 0;
    const s = createServer((q, r) => {
      // Longer than a page is given to settle and be pressed twice.
      if (/of=me/.test(q.url!) || q.headers['x-of'] === 'me') { r.end('me'); return; }
      if (q.url!.startsWith('/slow')) { const say = () => r.end('The environments'); if (at.ms) setTimeout(say, at.ms); if (at.press || at.before) { const was = pressed; pressed = () => { was(); say(); }; } }
      else if (q.url === '/stream') r.writeHead(200, { 'content-type': 'text/plain' }).write('first');
      else r.writeHead(200, { 'content-type': 'text/html' }).end(`<!doctype html><html lang="en"><title>Shop</title><body><nav>${control}</nav><main id="m">Network</main><script>
        addEventListener('pointerdown', () => window.pressed?.());
        const page = ${at.load ?? `fetch('${asks}')`}.then((r) => r.text()); const link = document.querySelector('a');
        if (link) link.onclick = async (e) => { e.preventDefault(); m.textContent = await page; history.pushState({}, '', '/next'); };
        else page.then((t) => { setTimeout(() => { m.textContent = t; }, ${at.before ? 300 : 0}); });</script></body></html>`);
    });
    await new Promise<void>((ok) => { s.listen(0, '127.0.0.1', ok); });
    const told = async () => {
      const p = await open(); at.opened = ++opened;
      // The answer comes when the control has been found, and is drawn a little later.
      if (at.before) { const { pw } = p; const ask = pw.evaluate.bind(pw) as (...a: unknown[]) => Promise<unknown>; let once = opened === 2; Object.assign(pw, { evaluate: async (...a: unknown[]) => {
        const r = await ask(...a); if (once && typeof a[1] === 'object' && a[1] !== null && 'mark' in a[1]) { once = false; const over = pw.waitForEvent('requestfinished', { predicate: (q) => q.url().endsWith('/slow') }); pressed(); await over; } return r;
      } }); }
      // A busy machine draws the answer first and tells us of it afterwards.
      if (at.heard) { const { pw } = p; const on = pw.on.bind(pw) as (e: string, f: (x: unknown) => void) => unknown; Object.assign(pw, { on: (e: string, f: (x: unknown) => void) => on(e, /^(?:response|requestfinished)$/.test(e) ? (x) => { setTimeout(() => f(x), at.heard); } : f) }); }
      // The machine stands still while the check waits for the answer, until it has come.
      if (at.stalls && opened === 3) {
        const { pw } = p; const over = pw.waitForEvent('requestfinished', { predicate: (q) => q.url().endsWith('/slow') }); const nap = pw.waitForTimeout.bind(pw);
        Object.assign(pw, { waitForTimeout: async (ms: number) => { if (at.stalled || !/\banswered\b/.test(new Error().stack ?? '')) return nap(ms); at.stalled = true; await over; } });
      }
      if (at.press) await p.pw.exposeFunction('pressed', () => pressed()); return p;
    };
    try { const r = await sweep({ open: told, url: `http://127.0.0.1:${(s.address() as AddressInfo).port}/`, seed: 's' }); return { found: kinds(r), missing: r.missing.join('\n') }; }
    finally { s.closeAllConnections(); s.close(); }
  };
  test('a link that waits for its page is not dead', async () => assert.deepEqual(await swept(LINK, '/slow'), { found: [], missing: '' }));
  test('a dead button on a page that waits is found', async () => assert.deepEqual(await swept(DEAD, '/slow'), { found: ['dead_control'], missing: '' }));
  test('a dead button beside a stream that never ends is found', async () => assert.deepEqual(await swept(DEAD, '/stream'), { found: ['dead_control'], missing: '' }));
  test('a dead button is found when the answer comes just as it is pressed', async () => assert.deepEqual(await swept(DEAD, '/slow', { ms: 8_000, press: true }), { found: ['dead_control'], missing: '' }));
  test('a button that works is not dead when the answer comes just as it is pressed', async () => assert.deepEqual(await swept(`<button onclick="document.title='Open'">Environments</button>`, '/slow', { ms: 8_000, press: true }), { found: [], missing: '' }));
  test('a machine that stands still just before the answer comes leaves no doubt about a button', async () => {
    for (const [control, found] of [[`<button onclick="document.title='Open'">Environments</button>`, []], [DEAD, ['dead_control']]] as const) {
      const at = { ms: 8_000, press: true, stalls: true, stalled: false };
      assert.deepEqual(await swept(control, '/slow', at), { found, missing: '' }, control); assert.ok(at.stalled, 'the machine did not stand still');
    }
  });
  test('a dead button is found when we hear of the answer only after it was drawn', async () => assert.deepEqual(await swept(DEAD, '/slow', { ms: 8_000, press: true, heard: 350 }), { found: ['dead_control'], missing: '' }));
  test('a dead button is found when the answer came just before it is pressed', async () => assert.deepEqual(await swept(DEAD, '/slow', { ms: 8_000, before: true }), { found: ['dead_control'], missing: '' }));
  // They go to one address, and are not one question asked twice. The second is asked when
  // the first has long been answered, or it could not be taken for a second time.
  for (const [what, load] of [['address', "fetch('/slow?of=me').then(GAP).then(() => fetch('/slow?of=orders'))"], ['body', "fetch('/slow',{method:'POST',headers:{'x-of':'me'},body:'{ me }'}).then(GAP).then(() => fetch('/slow',{method:'POST',body:'{ orders }'}))"]] as const) test(`a dead button is found when the second question differs only in its ${what}`, async () => assert.deepEqual(await swept(DEAD, '/slow', { ms: 8_000, press: true, load: load.replace('GAP', '(r) => r.text().then(() => new Promise((ok) => { setTimeout(ok, 100); }))') }), { found: ['dead_control'], missing: '' }));
  // Many pages put the time into a question they ask again and again.
  for (const [what, poll] of [['address', "fetch('/poll?t='+Date.now())"], ['body', "fetch('/poll',{method:'POST',body:JSON.stringify({query:'{ news }',at:Date.now()})})"]] as const) test(`a button that works is not pressed again for a question that is repeated with the time in its ${what}`, async () => {
    // The page is still being drawn while it asks for the first few times.
    const at = { opened: 0, load: `(setInterval(() => { ${poll}; }, 100), setTimeout(() => { m.textContent = 'Soon'; }, 300), new Promise((ok) => { setTimeout(() => ok(new Response('here')), 600); }))` };
    const r = await swept(`<button onclick="document.title='Open'">Environments</button>`, '/slow', at); assert.deepEqual(r, { found: [], missing: '' }); assert.equal(at.opened, 4);
  });
  test('a button that works is not pressed again for an answer that did not come', async () => {
    // The second leads to another page, and the browser gives up the question.
    await Promise.all(["document.title='Open'", "location.href='/next'"].map(async (does) => {
      const at = { ms: 12_000, opened: 0 }; const r = await swept(`<button onclick="${does}">Environments</button>`, '/stream', at); assert.deepEqual(r, { found: [], missing: '' }, does);
      // To list what is there, to press once, to press twice, and to see what it asks for.
      assert.equal(at.opened, 4, does);
    }));
  });
  test('a button that nobody can judge, because the answer comes only when it is pressed, is said', async () => {
    const r = await swept(DEAD, '/slow', { press: true }); assert.deepEqual(r.found, [], r.missing); assert.match(r.missing, /Could not press "Environments" on .*nobody can say what the press did/);
  });
});

// Now and then the browser never answers one question. Nobody waits for it without end.
test('a browser that leaves something unanswered does not hold the check', async () => {
  const never = () => new Promise<never>(() => undefined);
  const one = async (button: string, lose: (p: Awaited<ReturnType<typeof open>>) => void) => {
    const r = await sweep({ seed: 's', url: 'http://app.test/', open: async () => { const p = await open(); await p.pw.route('http://app.test/**', (x) => x.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,">${button}` })); lose(p); return p; } });
    return { found: kinds(r), missing: r.missing.join('\n') };
  };
  const line = (of: () => Promise<unknown>) => (p: Awaited<ReturnType<typeof open>>) => { p.pw.context().newCDPSession = of as never; };
  const PAY = `<button onclick="fetch('/pay',{method:'POST',body:'x'})">Pay</button>`; const DEAD = '<button>Pay</button>';
  setOpening(3_000);
  try {
    const silent = line(async () => ({ on: () => undefined, send: never, detach: never }));
    const [pay, dead, payUnheard, deadUnheard, held] = await Promise.all([one(PAY, line(never)), one(DEAD, line(never)), one(PAY, silent), one(DEAD, silent), one(PAY, (p) => { p.pw.route = never; })]);
    for (const r of [pay, payUnheard]) assert.deepEqual(r, { found: ['double_submit'], missing: '' });
    for (const r of [dead, deadUnheard]) assert.deepEqual(r, { found: ['dead_control'], missing: '' });
    assert.deepEqual(held.found, []); assert.match(held.missing, /Could not compare two quick presses of "Pay" .*did not finish holding requests within 3 seconds/);
  } finally { setOpening(); }
});
