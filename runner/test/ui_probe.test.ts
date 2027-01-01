import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { startDefectApp, DEFECTS, type DefectApp } from './fixtures/uidefects/server.ts';
import { limitCalls } from '../src/ui/limit.ts';
import { focusWalk, probe } from '../src/ui/probe.ts';
import { stress } from '../src/ui/stress.ts';
import { placeholderIn, rawErrorIn } from '../src/ui/leak.ts';
import type { Reading } from '../src/ui/types.ts';
import { emptyWindow, tabOf } from './fixtures/window.ts';

let browser: Browser;
let broken: DefectApp;
let healthy: DefectApp;
before(async () => { [browser, broken, healthy] = await Promise.all([chromium.launch(), startDefectApp(), startDefectApp([])]); });
after(async () => { await Promise.all([browser.close(), broken.close(), healthy.close()]); });

async function on(target: { url?: string; html?: string }, act: (pw: import('playwright').Page) => Promise<Reading>, width = 390): Promise<Reading> {
  const ctx = await emptyWindow(browser, { viewport: { width, height: 844 } });
  const pw = await tabOf(ctx); limitCalls(pw);
  try {
    if (target.url) await pw.goto(target.url, { waitUntil: 'load' });
    else await pw.setContent(`<!doctype html><html lang="en"><body style="font:16px/1.5 sans-serif;margin:16px">${target.html}</body></html>`);
    return await act(pw);
  } finally { await ctx.close(); }
}
const kinds = (r: Reading) => [...new Set(r.observations.map((o) => o.kind))].sort();
const full = (pw: import('playwright').Page) => probe(pw, { touch: true });

describe('planted defects', { concurrency: 6 }, () => {
  for (const [page, kind] of [
    ['overflow', 'page_overflow'], ['clipped', 'text_clipped'], ['overlap', 'text_overlap'], ['covered', 'control_covered'],
    ['contrast', 'low_contrast'], ['placeholder', 'placeholder_text'], ['broken-image', 'broken_image'],
  ] as const) {
    test(`${page} is reported as ${kind} and as nothing else`, async () => {
      assert.deepEqual(kinds(await on({ url: `${broken.url}/${page}` }, full)), [kind]);
    });
  }
  for (const page of ['', ...DEFECTS]) {
    test(`healthy /${page} reports nothing`, async () => {
      const [a, b, c] = await Promise.all([on({ url: `${healthy.url}/${page}` }, full), on({ url: `${healthy.url}/${page}` }, full, 1280), on({ url: `${healthy.url}/${page}` }, (p) => focusWalk(p))]);
      assert.deepEqual([...a.observations, ...b.observations, ...c.observations], []);
    });
  }
});

/** sliding is a shade with a menu that is still past the left edge. */
// As Base UI draws it: the shade says nothing, and stands beside the list and not around it.
const picker = (list: string, entry: string, style = '') => `<button>Behind</button><div><div role="presentation" style="position:fixed;inset:0"></div><div style="position:absolute;left:40px;top:200px;${style}"><div role="${list}" aria-label="Team" style="background:#fff;width:200px"><div role="${entry}" tabindex="-1" style="padding:14px">Everybody</div><div role="${entry}" tabindex="-1" style="padding:14px">Design</div></div></div></div>`;
const sliding = (moves: string) => `<style>@keyframes s{to{transform:translateX(0)}}nav{position:fixed;left:0;top:0;width:260px;height:100%;background:#fff;transform:translateX(-100%);${moves && `animation:s steps(1) ${moves}`}}</style><button>Behind</button><div><div style="position:fixed;inset:0;background:#0008"></div><nav><a href="#websites" style="display:block;min-height:48px">Websites</a></nav></div>`;

describe('healthy pages a careless check gets wrong', { concurrency: 6 }, () => {
  const fine: Record<string, string> = {
    'a wide table in its own scroller': '<div style="overflow-x:auto"><table style="width:1200px"><tr><td>Wide</td></tr></table></div>',
    'text for screen readers only': '<span style="position:absolute;width:1px;height:1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap">Skip to the content</span><p>Hi there</p>',
    'a closed accordion': '<div style="height:0;overflow:hidden"><p>Hidden answer</p></div><p>Question</p>',
    'tight headings': '<h1 style="font-size:40px;line-height:1;margin:0;overflow:hidden">Tall glyphs jumping quickly</h1>',
    'an ellipsis with a title': '<div title="Alexandria Featherstonehaugh Montgomery" style="width:90px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">Alexandria Featherstonehaugh Montgomery</div>',
    'an opaque menu over text': '<p>Words under the menu that are long enough</p><div style="position:absolute;top:10px;left:10px;width:300px;height:80px;background:#fff">Menu item goes here</div>',
    'a sticky header over text': '<div style="position:sticky;top:0">Header words here</div><p style="margin-top:-30px">Scrolled words here</p>',
    'a covered control behind a dialog': '<button>Behind</button><div role="dialog" aria-modal="true" style="position:fixed;inset:0;background:#fff"><button>Close</button></div>',
    'a layer over the page with a form on it, and no word that it is a dialog': '<button>Behind</button><div style="position:fixed;inset:0;background:#0008"><form style="background:#fff;margin:60px;padding:20px"><label>Name <input style="min-height:44px"></label> <button style="min-height:48px">Create</button></form></div>',
    'a shade beside the dialog it belongs to': '<button>Behind</button><div><div style="position:fixed;inset:0;background:#0008"></div><section style="position:fixed;left:40px;top:200px;background:#fff;padding:20px"><button style="min-height:48px">Create</button></section></div>',
    'a menu that still slides in over its shade': sliding('60s'),
    ...Object.fromEntries([['listbox', 'option'], ['menu', 'menuitemradio'], ['menu', 'menuitemcheckbox'], ['tree', 'treeitem']].map(([list, entry]) => [`an open ${list} with a ${entry} beside its shade`, picker(list!, entry!)])),
    'a styled checkbox': '<label style="position:relative;display:inline-block;padding:12px"><input type="checkbox" style="position:absolute;left:12px"><span style="position:absolute;left:12px;width:20px;height:20px;background:#333"></span><span style="margin-left:30px">I agree</span></label>',
    'grey text on a disabled button': '<button disabled style="color:#bbb;background:#fff;height:44px">Save</button>',
    'prose about undefined': '<p>The value is undefined until the page loads, and null is returned.</p><pre>TypeError: x at /srv/app.js:1:2</pre>',
    'a small link in a sentence': '<p>Read <a href="#a">it</a> and <a href="#b">us</a> before you go any further today.</p>',
    'a button still fading in': '<style>@keyframes in{from{opacity:0}to{opacity:1}}</style><div style="animation:in 60s steps(1) both"><button style="min-height:48px;min-width:96px">Continue</button></div><p>Step one of four</p>',
    'white text on a dark panel': '<div style="background:#111;padding:8px"><div style="background:rgba(255,255,255,.05)"><p style="color:#fff">Fine to read</p></div></div>',
    'text scrolled out of its box, over the next heading': '<div style="height:48px;overflow:hidden"><div>First line of a list</div><div>Second line of a list</div><div>Third line of a list</div></div><h2 style="margin:0">The next heading</h2>',
    'text that is fading in': '<style>@keyframes f{from{opacity:.1}to{opacity:.2}}</style><p style="animation:f 60s">Arriving in a moment</p>',
    'superscripts': '<p>Water is H<sub>2</sub>O and area is m<sup>2</sup>.</p>',
  };
  for (const [name, html] of Object.entries(fine)) {
    test(name, async () => { assert.deepEqual((await on({ html }, full)).observations, []); });
  }
});

describe('defects the fixture does not carry', { concurrency: 6 }, () => {
  for (const [name, html] of Object.entries({
    'the shade of a picker that was closed': picker('listbox', 'option', 'display:none'),
    'the shade of a picker that lies over the picker too': picker('listbox', 'option', 'z-index:-1'),
    'a shade left behind with nothing on it': '<button>Behind</button><div><div style="position:fixed;inset:0"></div></div>',
    'a shade left behind over its own button': '<button>Behind</button><div><button style="min-height:48px">Create</button><div style="position:fixed;inset:0"></div></div>',
    'a shade whose menu has slid away for good': sliding(''),
    'a shade with something on it that never stops moving': sliding('60s infinite'),
    'a bar with a button of its own that lies on another one': '<button style="position:absolute;left:20px;top:20px;width:60px;height:44px">Behind</button><div style="position:fixed;left:0;top:0;width:100%;height:120px;background:#fff"><button style="min-height:48px;margin-left:200px">Accept</button></div>',
  })) test(name, async () => assert.ok((await on({ html }, full)).observations.some((o) => o.kind === 'control_covered' && o.control === 'Behind'), name));
  test('contrast over a gradient is said to be unmeasured, not passed', async () => {
    const r = await on({ html: '<div style="background:linear-gradient(#fff,#eee)"><p style="color:#ddd">Hard to say</p></div>' }, full);
    assert.deepEqual(r.observations, []);
    assert.match(r.missing.join(), /Contrast was not measured for 1/);
  });
  test('a page of faint text is one finding, named by its worst words', async () => {
    const r = await on({ html: '<p style="color:#aaa">Quite faint</p><p style="color:#d0d0d0">Very faint</p><p style="color:#eee">×</p>' }, full);
    assert.deepEqual(r.observations.map((o) => [o.kind, o.control, o.severity, o.measured['places']]), [['low_contrast', 'Very faint', 'defect', 3]]);
  });
  test('a line cut in half by its box', async () => assert.deepEqual(kinds(await on({ html: '<div style="height:60px;overflow:hidden"><p>First line of a list</p><p>Second line of a list</p><p>Third line of a list</p></div>' }, full)), ['text_clipped']));
  test('an ellipsis that hides the text for good', async () => assert.deepEqual(kinds(await on({ html: '<div style="width:90px;overflow:hidden;text-overflow:ellipsis;white-space:nowrap">Alexandria Featherstonehaugh Montgomery</div>' }, full)), ['text_truncated']));
  test('an icon button with no name', async () => assert.deepEqual(kinds(await on({ html: '<button style="width:44px;height:44px"><svg width="10" height="10"></svg></button>' }, full)), ['unnamed_control']));
  test('two tiny neighbours on a phone', async () => assert.deepEqual(kinds(await on({ html: '<div style="font-size:0"><button style="width:14px;height:14px;padding:0" aria-label="Up"></button><button style="width:14px;height:14px;padding:0" aria-label="Down"></button></div>' }, full)), ['small_target']));
  test('a focus ring that was removed', async () => assert.deepEqual(kinds(await on({ html: '<style>*{outline:none!important}</style><button>One</button><button>Two</button>' }, (p) => focusWalk(p))), ['focus_invisible']));
  test('a ring drawn on the wrapper counts', async () => assert.deepEqual(kinds(await on({ html: '<style>input{outline:none}label:focus-within{box-shadow:0 0 0 2px #00f}</style><label>Name <input></label>' }, (p) => focusWalk(p))), []));
  test('a date field is several stops and not a trap', async () => assert.deepEqual(kinds(await on({ html: '<label>Day <input type="date"></label><label>At <input type="datetime-local"></label><button>Book</button><a href="/">Home</a>' }, (p) => focusWalk(p))), []));
  test('Tab that never leaves', async () => {
    const html = `<button id="a">A</button><button id="b">B</button><button>C</button><script>b.onkeydown=e=>{if(e.key==='Tab'){e.preventDefault();a.focus()}}</script>`;
    assert.deepEqual(kinds(await on({ html }, (p) => focusWalk(p))), ['focus_trapped']);
  });
  test('a box that fits today and not a longer name', async () => {
    const html = '<div style="width:140px;overflow:hidden;white-space:nowrap">Save the changes</div>';
    assert.deepEqual((await on({ html }, full)).observations, []);
    assert.deepEqual(kinds(await on({ html }, (p) => stress(p, 'text_long'))), ['text_breaks_when_longer']);
  });
  test('a box that does not grow with the text size', async () => {
    const html = '<div style="height:26px;width:300px;overflow:hidden;font-size:1rem">Pay now</div>';
    assert.deepEqual(kinds(await on({ html }, (p) => stress(p, 'text_large'))), ['text_breaks_when_larger']);
  });
  // What a script can scroll and a person cannot.
  const list = (css: string) => `<button aria-expanded="true">Sort</button><div role="dialog" aria-label="Sort by" style="position:fixed;left:0;top:60px;width:300px;height:200px;background:#fff;${css}">${['Name', 'Date', 'Size', 'Owner', 'Kind', 'Place'].map((n) => `<p style="margin:0"><button style="height:48px">${n}</button></p>`).join('')}</div>`;
  test('a panel that hides its last choices', async () => assert.deepEqual((await on({ html: list('overflow:hidden') }, full)).observations.map((o) => [o.kind, o.control]), [['control_unreachable', 'Kind']]));
  test('the same panel when it scrolls', async () => assert.deepEqual((await on({ html: list('overflow:auto') }, full)).observations, []));
  test('a carousel whose next slide waits outside', async () => assert.deepEqual((await on({ html: '<div style="width:300px;overflow:hidden"><div style="display:flex;width:900px"><div style="width:300px"><a href="#a">One</a></div><div style="width:300px"><a href="#b">Two</a></div></div></div><button>Next</button>' }, full)).observations, []));
  test('a control lower down a page that scrolls inside a box', async () => assert.deepEqual((await on({ html: '<div style="height:300px;overflow:auto"><div style="height:900px">Rows</div><button>Load more</button></div>' }, full)).observations, []));

  // Read on a real phone, where the browser lays a page out wider than itself.
  const phone = async (meta: string, body: string) => {
    const ctx = await emptyWindow(browser, { viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true });
    const pw = await tabOf(ctx); limitCalls(pw);
    try { await pw.setContent(`<!doctype html><html lang="en"><head>${meta}</head><body style="margin:16px">${body}</body></html>`); return kinds(await full(pw)); } finally { await ctx.close(); }
  };
  const wide = '<div style="width:1400px;background:#eee">A wide plan</div>'; const sized = '<meta name="viewport" content="width=device-width, initial-scale=1">';
  test('a page never sized for a phone', async () => assert.deepEqual(await phone('', '<p>Hello there</p>'), ['not_sized_for_phones']));
  test('a page sized for a desktop on purpose', async () => assert.deepEqual(await phone('<meta name="viewport" content="width=1200">', '<p>Hello there</p>'), ['not_sized_for_phones']));
  test('a sized page stretched by its contents is that one problem', async () => assert.deepEqual(await phone(sized, wide), ['page_overflow']));
  test('a page sized for a phone', async () => assert.deepEqual(await phone(sized, '<p>Hello there</p>'), []));

  const rows = (first: string, second: string) => `<form style="line-height:20px"><input type="checkbox" id="m"><label for="${first}">Mail me</label><br><input type="checkbox" id="t"><label for="${second}">Text me</label></form>`;
  test('labels crossed between two tight rows', async () => assert.deepEqual(kinds(await on({ html: rows('t', 'm') }, (p) => probe(p, { touch: false }))), ['wrong_label']));
  test('labels on their own tight rows', async () => assert.deepEqual((await on({ html: rows('m', 't') }, (p) => probe(p, { touch: false }))).observations, []));
  test('labels above their fields, close to the field before', async () => assert.deepEqual((await on({ html: ['City', 'State', 'Country'].map((n) => `<div><label for="${n}" style="display:block;line-height:18px">${n}</label><input id="${n}" style="display:block;height:44px;margin-top:6px"></div>`).join('') }, (p) => probe(p, { touch: false }))).observations, []));

  test('a page that takes any text', async () => assert.deepEqual((await on({ html: '<p>Any length of text will wrap here.</p>' }, (p) => stress(p, 'text_long'))).observations, []));
});

test('words that leak and words that do not', () => {
  for (const s of ['Hello undefined, you have 3', 'Total: NaN', '[object Object]', 'Hi {{name}}', 'undefined', 'Price: null', 'Due Invalid Date', 'It\u00e2\u20ac\u2122s ready', 'Caf\u00c3\u00a9', 'Total \u00c2\u00a312', 'Jos\ufffd']) assert.ok(placeholderIn(s), s);
  for (const s of ['The value is undefined until load', 'Nanny', 'NaN-proof', 'a null hypothesis', 'default: undefined is returned', 'Hello Ada', 'It\u2019s ready at the Caf\u00e9', 'S\u00c3O PAULO', '\u00c2ngela']) assert.equal(placeholderIn(s), undefined, s);
  for (const s of ['error: relation "orders" does not exist', 'SQLSTATE[42P01]', 'at Object.run (/srv/app/db.js:41:11)', 'connect ECONNREFUSED 10.0.0.1:5432', 'Traceback (most recent call last):']) assert.ok(rawErrorIn(s), s);
  for (const s of ['Meet at 10:30:15', 'We could not load your orders. Try again.', 'Your relation to the applicant', 'See https://example.test:8080/a/b']) assert.equal(rawErrorIn(s), undefined, s);
});

test('a button no finger can see is reported, at rest and in a loop that never ends', async () => {
  const button = '<button style="min-height:48px;min-width:96px">Continue</button>';
  for (const html of [`<div style="opacity:0">${button}</div>`, `<style>@keyframes in{from{opacity:0}to{opacity:1}}</style><div style="animation:in 60s steps(1) infinite">${button}</div>`]) {
    assert.deepEqual(kinds(await on({ html }, full)), ['hidden_until_hover'], html);
  }
});
