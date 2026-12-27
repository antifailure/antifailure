// A button that a person would have pressed is pressed, however slow the machine
// is, and one that something stops is not waited for.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser, type Page } from 'playwright';
import { click, find, patiently, ranOut } from '../src/ui/control.ts';
import { drawUser, population } from '../src/ui/population.ts';
import { sweep } from '../src/ui/sweep.ts';
import { Watch } from '../src/ui/watch.ts';
import type { OpenOptions } from '../src/ui/types.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser.close(); });

const html = (body: string) => `<!doctype html><html lang="en"><title>Shop</title><link rel="icon" href="data:,"><meta name="viewport" content="width=device-width"><body>${body}</body></html>`;
const SAVE = `<button id="b" style="width:120px;height:48px">Save</button><p id="o">Nothing yet.</p>`;
const COVER = '<div style="position:fixed;inset:0;background:#fff"></div>';
/** marked runs a script the moment the button is about to be pressed, after it was
 *  listed and before anybody waits for it. */
const marked = (js: string) => `<script>let once=true;new MutationObserver(()=>{if(once){once=false;setTimeout(()=>{${js}},0)}}).observe(b,{attributes:true,attributeFilter:['data-af-at']})</script>`;
const busy = (ms: number) => `const t=Date.now();while(Date.now()-t<${ms});`;
/** heldUp makes a page busy and presses in the same breath. The browser takes the two in
 *  this order, so the page is busy when the press comes, however slow the machine is. A
 *  timer in the page could be over by then, and then the press simply worked. */
function heldUp<T>(pw: Page, ms: number, press: () => Promise<T>): Promise<T> {
  void pw.evaluate((ms) => { const t = Date.now(); while (Date.now() - t < ms); }, ms).catch(() => undefined);
  return press();
}
const PRESSED = `<script>let n=0;b.onclick=()=>{fetch('/pressed');o.textContent='Saved '+(++n)}</script>`;

/** acts counts how often a control is tried when its first time ran out. */
async function acts(body: string, o: Parameters<typeof patiently>[3] = {}, first?: (pw: Page) => Promise<unknown>): Promise<number[]> {
  const pw = await (await browser.newContext({ viewport: { width: 600, height: 400 } })).newPage(); const given: number[] = [];
  try {
    await pw.setContent(html(body)); await first?.(pw);
    await patiently(pw.locator('#b'), async (timeout) => { given.push(timeout); if (given.length === 1) throw new Error('time ran out'); }, 100, o).catch((e: Error) => assert.equal(e.message, 'time ran out'));
    return given;
  } finally { await pw.context().close(); }
}

test('what nothing stops is tried again, and what something stops is not', async () => {
  const again = {
    'a free button': SAVE,
    'one that is busy for a while': `${SAVE}<script>setTimeout(()=>{${busy(1_500)}},0)</script>`,
    'one below the fold': `<div style="height:3000px"></div>${SAVE}`,
    'one with a picture in it': '<button id="b"><svg width="60" height="60"><rect width="60" height="60"/></svg></button>',
    'a box pressed by its label': '<label style="position:relative;display:block;width:200px;height:40px"><input id="b" type="checkbox"><span style="position:absolute;inset:0;background:#eee">Agree</span></label>',
  };
  for (const [what, body] of Object.entries(again)) assert.equal((await acts(body)).length, 2, what);
  const inside = (cover: string) => `<x-box id="host"></x-box>${cover}<script>host.attachShadow({mode:'open'}).innerHTML='<button id="b" style="width:120px;height:48px">Save</button>'</script>`;
  assert.equal((await acts(inside(''))).length, 2, 'inside a web component');
  const never = {
    'a covered one': SAVE + COVER, 'a covered one in a web component': inside(COVER),
    'a disabled one': SAVE.replace('<button', '<button disabled'), 'one that says it is disabled': SAVE.replace('<button', '<button aria-disabled="true"'),
    'one that cannot be seen': SAVE.replace('width:120px', 'visibility:hidden;width:120px'), 'one that is gone': '<p>Nothing</p>',
  };
  for (const [what, body] of Object.entries(never)) assert.equal((await acts(body)).length, 1, what);
  assert.equal((await acts(SAVE + COVER, { by: 'keyboard' })).length, 2, 'nothing lies in the way of a keyboard');
  for (const how of ['disabled', 'hidden']) assert.equal((await acts(SAVE.replace('<button', `<button ${how}`), { by: 'keyboard' })).length, 1, `a ${how} one takes no key either`);
});

// Every styled box in a form took the long time each, so a healthy form took two minutes.
test('what Playwright found something in front of is not tried for longer', async () => {
  const pw = await (await browser.newContext()).newPage();
  const tries = async (body: string) => {
    await pw.setContent(html(body)); let n = 0; let e: unknown;
    await patiently(pw.locator('#b'), (timeout) => { n++; return pw.locator('#b').click({ timeout, trial: true }); }, 600, { until: Date.now() + 2_000 }).catch((x: unknown) => { e = x; });
    assert.match(String(e), /intercepts pointer events/); return n;
  };
  try {
    const box = (over: string) => `<label style="position:relative;display:block;width:200px;height:40px"><input id="b" type="checkbox" style="position:absolute;left:0;top:0;width:20px;height:20px"></label>${over}`;
    assert.equal(await tries(box('<label for="b" style="position:absolute;left:0;top:0;width:200px;height:60px;background:#eee">Agree</label>')), 1, 'under its own label');
    // Gone as soon as the page is asked, and still it was there for every look.
    assert.equal(await tries(`${SAVE}${COVER.replace('<div', '<div id="v"')}<script>const from=document.elementFromPoint;document.elementFromPoint=function(...a){const r=from.apply(document,a);return new Error().stack.includes('blocked')?b:r}</script>`), 1, 'under a cover that is gone when asked');
  } finally { await pw.context().close(); }
});

// Thirty controls that never stand still took the long time each, which is minutes.
// They get the product's own time here: in 3.5 s a slow machine may not have looked often
// enough to see that one moves, and then it rightly says that its time ran out.
test('after two controls that never stand still the others on that page get the short time', { timeout: 120_000 }, async () => {
  const MOVING = '<style>@keyframes m{from{margin-left:0}to{margin-left:90px}}#b{animation:m .3s infinite alternate linear}</style>';
  const c = await browser.newContext(); const pw = await c.newPage();
  const tries = async (path: string, body: string, busyMs = 0) => {
    await c.unrouteAll(); await c.route('http://shop.test/**', (r) => r.fulfill({ contentType: 'text/html', body: html(body) })); await pw.goto(`http://shop.test${path}`);
    let n = 0; let e: unknown; const press = (timeout: number) => pw.locator('#b').click({ timeout, trial: true });
    await patiently(pw.locator('#b'), (timeout) => (++n === 1 && busyMs > 0 ? heldUp(pw, busyMs, () => press(timeout)) : press(timeout)), 700).catch((x: unknown) => { e = x; });
    return [n, e !== undefined, ranOut(e)];
  };
  try {
    const all = []; for (const path of ['/a', '/a?page=2', '/a', '/b']) all.push(await tries(path, MOVING + SAVE));
    assert.deepEqual(all, [[2, true, false], [2, true, false], [1, true, false], [2, true, false]], 'and it is the page that moves, not a machine that is slow');
    // One that is only busy is still given its time where others moved.
    assert.deepEqual(await tries('/a', SAVE, 1_500), [2, false, false]);
  } finally { await c.close(); }
});

test('time that ran out is told from something that is in the way', { timeout: 60_000 }, async () => {
  const pw = await (await browser.newContext()).newPage();
  const how = async (body: string, ms = 1_500, busyMs = 0) => {
    await pw.setContent(html(body)); let n = 0; let e: unknown; const press = (timeout: number) => pw.locator('#b').click({ timeout, trial: true });
    await patiently(pw.locator('#b'), (timeout) => (++n === 1 && busyMs > 0 ? heldUp(pw, busyMs, () => press(timeout)) : press(timeout)), 300, { until: Date.now() + ms }).catch((x: unknown) => { e = x; });
    return [e !== undefined, ranOut(e)];
  };
  try {
    for (const ms of [1_500, 0]) assert.deepEqual(await how(SAVE + COVER, ms), [true, false], 'covered');
    assert.deepEqual(await how(SAVE, 1_500, 4_000), [true, true], 'busy to the end');
    assert.equal(ranOut(new Error('Input of type "date" cannot be filled')), false);
  } finally { await pw.context().close(); }
});

test('nothing is tried past the end', async () => {
  assert.equal((await acts(SAVE, { until: Date.now() - 1 })).length, 1);
  const until = Date.now() + 6_000; const given = await acts(SAVE, { until });
  assert.equal(given.length, 2); assert.ok(given[1]! <= 6_000, String(given[1]));
  assert.equal((await acts(SAVE))[1]! > 5_000, true, 'without an end it has the long limit');
});

test('a press that was under way when its time ran out is not made again', { timeout: 60_000 }, async () => {
  const pw = await (await browser.newContext()).newPage();
  try {
    await pw.setContent(html(`${SAVE}<script>window.n=0;b.onclick=()=>{window.n++;${busy(3_000)}}</script>`));
    await assert.rejects(click(await find(pw, { name: 'Save' }), 1_000), /performing click action/);
    await pw.waitForTimeout(500);
    assert.equal(await pw.evaluate(() => (window as unknown as { n: number }).n), 1);
  } finally { await pw.context().close(); }
});

/** shop is one page, and how often its button was pressed in each visit. */
function shop(body: string) {
  const pressed: number[] = [];
  return { pressed, open: async (o?: OpenOptions) => {
    const c = await browser.newContext(o ? { viewport: { width: o.viewport.width, height: o.viewport.height }, isMobile: o.viewport.mobile, hasTouch: o.viewport.mobile } : {});
    const mine = pressed.push(0) - 1;
    await c.route('http://shop.test/**', (r) => { if (r.request().url().endsWith('/pressed')) { pressed[mine]!++; return r.fulfill({ contentType: 'application/json', body: '{}' }); } return r.fulfill({ contentType: 'text/html', body: html(body) }); });
    const pw = await c.newPage(); return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
  } };
}
/** SEED draws a finger, a mouse and a keyboard among the first four visitors. */
const inputs = (seed: string) => [0, 1, 2, 3].map((i) => drawUser(seed, i).input);
const SEED = Array.from({ length: 500 }, (_, i) => `patience-${i}`).find((s) => new Set(inputs(s)).size === 3)!;
async function visitors(body: string) {
  const s = shop(body);
  const r = await population({ open: s.open, starts: ['http://shop.test/'], seed: SEED, users: 4, steps: 3 });
  assert.equal(r.users, 4, r.missing.join(' '));
  // Visits open in any order, so what each did is read from its own choices.
  return { by: r.choices.map((all, i) => ({ input: inputs(SEED)[i]!, not: all.filter((c) => c === 'could not press Save').length, tried: all.filter((c) => /^press (?:twice )?Save$/.test(c)).length })), pressed: s.pressed };
}

test('a visitor presses a free button on a page that is busy past the short limit', { timeout: 120_000 }, async () => {
  const r = await visitors(SAVE + PRESSED + marked(busy(4_000)));
  for (const v of r.by) { assert.equal(v.not, 0, JSON.stringify(r)); assert.ok(v.tried > 0, JSON.stringify(r)); }
  assert.ok(r.pressed.every((n) => n > 0), JSON.stringify(r));
});

test('a visitor still says that a covered or a disabled button could not be pressed', { timeout: 120_000 }, async () => {
  for (const [what, body] of [['covered', SAVE + PRESSED + COVER], ['disabled', SAVE + PRESSED + marked('b.disabled=true')]] as const) {
    const r = await visitors(body);
    // Once it is disabled it is no longer in the list, so nobody tries it again.
    for (const v of r.by) if (v.input !== 'keyboard') { assert.ok(v.not > 0, `${what} ${JSON.stringify(r)}`); assert.equal(v.not, v.tried, what); }
  }
});

test('a button that does nothing is found on a page that is busy past the short limit', { timeout: 60_000 }, async () => {
  // Busy from the moment the sweep begins to watch what a press does.
  const s = shop(`${SAVE}<script>let once=true;Object.defineProperty(window,'__afEffect',{get(){return this.__is},set(v){this.__is=v;if(once){once=false;setTimeout(()=>{${busy(4_500)}},0)}}})</script>`);
  const r = await sweep({ open: () => s.open(), url: 'http://shop.test/', seed: 's' });
  assert.deepEqual(r.missing, []);
  assert.deepEqual(r.observations.map((o) => o.kind), ['dead_control']);
});
