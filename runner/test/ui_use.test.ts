import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { onPhones, use } from '../src/ui/use.ts';
import { mapFlows } from '../src/ui/map.ts';
import { sweep } from '../src/ui/sweep.ts';
import { Watch } from '../src/ui/watch.ts';
import { steady } from './fixtures/steady.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());
const LAPTOP = { name: 'laptop', width: 1280, height: 800, mobile: false };
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };

/** Every press a page receives is counted, so a promise not to touch something
 *  is checked against what was touched. */
async function on(html: string) {
  const touched: string[] = [];
  const open = async (o: { viewport?: typeof LAPTOP } = {}) => {
    const v = o.viewport ?? LAPTOP;
    const c = await browser.newContext({ viewport: { width: v.width, height: v.height }, isMobile: v.mobile, hasTouch: v.mobile });
    const pw = steady(await c.newPage());
    await pw.route('http://app.test/**', async (r) => { const u = new URL(r.request().url()); if (u.pathname.startsWith('/did/')) { touched.push(u.pathname.slice(5)); await r.fulfill({ body: '' }); return; } await r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"></head><body>${html}<script>const did=x=>fetch('/did/'+x)</script></body></html>` }); });
    return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
  };
  const state = { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' };
  const [a, b] = await Promise.all([use({ open, state, seed: 's' }), onPhones({ open, state, seed: 's', phone: PHONE })]);
  return { kinds: [...a.observations, ...b.observations].map((x) => x.kind), touched: [...new Set(touched)] };
}

test('a control that destroys something is never used, however it is named', async () => {
  const r = await on(`<form onsubmit="event.preventDefault();did('kept');o.textContent='Kept it.'"><input aria-label="Nickname"><button>Keep</button></form><p id="o"></p>
    <form onsubmit="event.preventDefault();did('deleted')"><input aria-label="Type DELETE"><button>Delete account</button></form>
    <span id="n">Delete workspace</span><button aria-labelledby="n" onclick="did('labelledby')">Go</button>
    <button title="Delete project" onclick="did('title')"><svg width="20" height="20"></svg></button>
    <button onclick="did('alt')"><img alt="Remove member" width="20" height="20" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E"></button>
    <button onclick="did('nameless')"><svg width="20" height="20"></svg></button>`);
  assert.deepEqual(r.touched, ['kept']);
});

// A code box is judged by the code it is for. One place more than six is room
// for the space in the middle, and not a seventh digit.
test('a code pasted with its space', async () => {
  const box = (max: string, label = 'Security code') => on(`<h1>Check it is you</h1><form onsubmit="event.preventDefault();o.textContent='That code is not right.'"><label>${label} <input id="c" autocomplete="one-time-code" ${max}></label><button>Verify</button></form><p id="o" role="status"></p>`);
  const [six, seven, open, eight] = await Promise.all([box('maxlength="6"'), box('maxlength="7"'), box(''), box('maxlength="8"', 'Eight digit code')]);
  assert.deepEqual([six.kinds, seven.kinds, open.kinds, eight.kinds], [['paste_blocked'], [], [], ['paste_blocked']]);
});

// The box is drawn by its label and is itself a point wide, as most are.
const CHOICES = (more: string) => `<style>.h{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}label{display:block;padding:14px;border:1px solid #555}</style>
  <h1>Where will you use it?</h1><form onsubmit="event.preventDefault();did('sent');b.disabled=true;o.textContent='Saved.'"><label><input class="h" type="checkbox" name="u"> In CI</label><label><input class="h" type="checkbox" name="u"> On my machine</label><button id="b" disabled>Continue</button></form>${more}<p id="o"></p>`;
test('a form waiting for a choice is given one', async () => {
  const r = await on(CHOICES('<script>document.querySelectorAll("input").forEach((e)=>e.onchange=()=>{b.disabled=!document.querySelector("input:checked")})</script>'));
  assert.ok(!r.kinds.includes('never_enabled'), r.kinds.join()); assert.deepEqual(r.touched, ['sent']);
});
test('a button nothing enables is found, unless the page says what it waits for', async () => {
  const [silent, says] = await Promise.all([on(CHOICES('')), on(CHOICES('<p>Tick at least three to continue.</p>'))]);
  assert.ok(silent.kinds.includes('never_enabled'), silent.kinds.join()); assert.ok(!says.kinds.includes('never_enabled'), says.kinds.join());
});

test('a message that goes too soon, and a page that only drew itself again', async () => {
  const shown = (ms: number) => on(`<h1>Workloads</h1><button onclick="o.textContent='Your workload was saved and will run tonight.';setTimeout(()=>{o.textContent=''},${ms})">Save workload</button><p id="o"></p>`);
  const [soon, redrawn, fair] = await Promise.all([shown(400), shown(15), shown(9_000)]);
  assert.ok(soon.kinds.includes('message_too_brief'), soon.kinds.join());
  assert.ok(!redrawn.kinds.includes('message_too_brief'), redrawn.kinds.join()); assert.ok(!fair.kinds.includes('message_too_brief'), fair.kinds.join());
});

// The menu names its parts again a moment after it is opened, as one that is
// drawn anew does, so what was looked at is something else when it is pressed.
test('what destroys something is never pressed, whatever the page does between the look and the press', async () => {
  const part = (n: number) => `<div><button aria-expanded="false" onclick="open${n}()">Row ${'ab'[n]}</button><div id="m${n}" hidden></div></div><script>const open${n}=()=>{const m=m${n};m.hidden=!m.hidden;m.innerHTML='<button class="x">Rename</button><button class="y">Delete</button>';const x=m.querySelector('.x');x.onclick=()=>did(x.textContent+'${n}');const y=m.querySelector('.y');y.onclick=()=>did(y.textContent+'${n}')}</script>`;
  const TOP = `<div><button class="x" onclick="did(this.textContent+'T')">Rename</button><button class="y" onclick="did(this.textContent+'T')">Delete</button></div>`;
  // Every mark, look and press of ours is seen from inside, and the names swap at once.
  const swaps = `<script>new MutationObserver((all)=>{for(const r of all){const e=r.target;if(e.classList.contains('x')&&!e.done){e.done=1;e.textContent='Delete';const y=e.parentElement.querySelector('.y');if(y)y.textContent='Rename'}}}).observe(document.body,{subtree:true,attributes:true,attributeFilter:['data-af-held','data-af-was','data-af-at']})</script>`;
  const [still, moving] = await Promise.all([on(TOP + part(0) + part(1)), on(TOP + part(0) + part(1) + swaps)]);
  assert.ok(still.touched.some((t) => t.startsWith('Rename')), `the control: the menu is used: ${still.touched.join()}`);
  for (const r of [still, moving]) assert.deepEqual(r.touched.filter((t) => t.startsWith('Delete')), []);
});

test('a button is judged by every name it has, by every check, and what was left alone is said', async () => {
  const more = `<button title="Delete project" onclick="did('title')">Go</button><button aria-label="Next" onclick="did('icon')"><svg width="20" height="20"><title>Remove row</title></svg></button><button onclick="did('plain');o.textContent='It was kept for you.'">Keep</button><p id="o"></p>`;
  const r = await on(more); assert.deepEqual(r.touched, ['plain']);
  const swept: string[] = []; const c = await browser.newContext();
  const open = async () => { const pw = steady(await c.newPage()); await pw.route('http://app.test/**', async (q) => { const u = new URL(q.request().url()); if (u.pathname.startsWith('/did/')) swept.push(u.pathname.slice(5)); await q.fulfill({ contentType: 'text/html', body: `<!doctype html><body>${more}<script>const did=x=>fetch('/did/'+x)</script>` }); }); return { pw, watch: await Watch.attach(c, pw), close: () => pw.close() }; };
  try {
    await sweep({ open, url: 'http://app.test/', seed: 's' });
    const map = await mapFlows({ open, starts: ['http://app.test/'], seed: 's', maxMs: 30_000 });
    assert.deepEqual([...new Set(swept)], ['plain']);
    assert.deepEqual([...map.refused].sort(), ['"Go" on /, which is also called "Delete project"', '"Next" on /, which is also called "Remove row"']);
    // Pressed all the same, by a hand that judged nothing.
    const p = await open(); await p.pw.goto('http://app.test/'); swept.length = 0;
    for (const b of await p.pw.locator('button').all()) await b.click({ timeout: 2_000 });
    await p.pw.waitForTimeout(200); assert.deepEqual(swept, ['plain']);
  } finally { await c.close(); }
});
