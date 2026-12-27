import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { answerWithin, limitCalls } from '../src/ui/limit.ts';
import { onPhones } from '../src/ui/use.ts';
import { Watch } from '../src/ui/watch.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => answerWithin('closing', 30_000, browser.close()).catch(() => undefined));

const LIMIT = { timeout: 240_000 };
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };
const LINKS = '<a href="/boards">Boards</a> <a href="/links">Links</a> <a href="/pixels">Pixels</a>';
// The links stand beside the page on a laptop, and are behind a button on a phone.
const page = (body: string, script = '') => `<style>.n{display:block}.m{display:none}@media(max-width:600px){.n{display:none}.m{display:block}}</style><h1>Websites</h1><nav class="n">${LINKS}</nav>${body}<script>${script}</script>`;
const menu = (ms: number, links = LINKS) => page('<div class="m"><button id="b">Menu</button><div id="d"></div></div>', `b.onclick=()=>{setTimeout(()=>{d.innerHTML='${links}'},${ms})};addEventListener('keydown',(e)=>{if(e.key==='Escape')d.innerHTML=''})`);

/** phones compares one page. html is told how many times the page was opened before. */
/** counts is how often each of them was heard of at the server. */
const counts = new WeakMap<object, Record<string, number>>();
/** details is what the finding says. */
const details = new WeakMap<object, string>();
/** waits is how often the comparison looked again whether a menu had come. */
const waits = new WeakMap<object, number>();
async function phones(html: string | ((opened: number, phone: boolean) => string)) {
  let opened = 0; let looks = 0; let waited = 0; const pressed = new Set<string>(); const times: Record<string, number> = {};
  const open = async (o: { viewport?: typeof PHONE } = {}) => {
    const phone = o.viewport !== undefined; if (phone) looks++; const v = o.viewport ?? { width: 1280, height: 800, mobile: false };
    const c = await browser.newContext({ viewport: { width: v.width, height: v.height }, isMobile: v.mobile, hasTouch: v.mobile }); const pw = await c.newPage(); limitCalls(pw); const wait = pw.waitForTimeout.bind(pw); pw.waitForTimeout = (ms) => { if (ms === 250) waited++; return wait(ms); };
    await pw.route('http://app.test/**', (r) => { const { pathname } = new URL(r.request().url()); if (pathname.startsWith('/did/')) { const it = pathname.slice(5); pressed.add(it); times[it] = (times[it] ?? 0) + 1; } return r.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,">${typeof html === 'string' ? html : html(opened++, phone)}` }); });
    return { pw, watch: await Watch.attach(c, pw), close: async () => { await answerWithin('closing', 30_000, c.close()).catch(() => undefined); } };
  };
  const r = await onPhones({ open, state: { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' }, seed: 's', phone: PHONE });
  const all = { looks, found: r.observations.map((x) => `${x.kind} ${x.measured?.missing}`), missing: r.missing, pressed: [...pressed] }; counts.set(all, times); waits.set(all, waited); details.set(all, r.observations.map((x) => x.detail).join('\n')); return all;
}
const NOTHING = { found: [], missing: [], pressed: [] as string[] };
const THREE = { ...NOTHING, found: ['gone_on_phone 3'] };
const said = (r: Awaited<ReturnType<typeof phones>>, why: RegExp) => { assert.deepEqual(r.found, []); assert.equal(r.missing.length, 1); assert.match(r.missing[0]!, /^\/ could not be compared between a laptop and a phone: /); assert.match(r.missing[0]!, why); };

describe('what a laptop has and a phone does not', { concurrency: 3 }, () => {
  for (const ms of [0, 300, 1_000, 3_000]) test(`a menu that opens after ${ms} ms has everything`, LIMIT, async () => {
    const { looks, ...r } = await phones(menu(ms)); assert.deepEqual(r, NOTHING); if (ms !== 300) assert.equal(looks, ms > 300 ? 2 : 1);
  });
  for (const ms of [0, 3_000]) test(`a menu that opens after ${ms} ms and lacks them is found, with the same number`, LIMIT, async () => {
    const all = await Promise.all([1, 2].map(() => phones(menu(ms, '<a href="/">Websites</a>')))); for (const { looks, ...r } of all) { assert.deepEqual(r, THREE); assert.equal(looks, 2); }
  });
  test('what a laptop shows only once is not missing on a phone', LIMIT, async () => {
    const { looks, ...r } = await phones((opened, phone) => `<h1>News</h1><a href="/about">About</a>${phone || opened > 1 ? '' : '<a href="/flash">Flash</a>'}`); assert.deepEqual(r, NOTHING); assert.equal(looks, 2);
  });
  test('something left unopened makes the comparison unfinished', LIMIT, async () => {
    const [many, moving] = await Promise.all([
      phones(page(Array.from({ length: 13 }, (_, i) => `<button type="button">Tile ${String.fromCharCode(65 + i)}</button>`).join(''))),
      phones(page('<style>@keyframes m{from{margin-left:0}to{margin-left:90px}}</style><button class="m" style="animation:m .3s infinite alternate linear">Menu</button>')),
    ]);
    said(many, /only 12 of the 13 buttons/); said(moving, /"Menu" could not be pressed on the phone/);
  });
  test('a menu that stays open does not hide the next one from being pressed', LIMIT, async () => {
    const stays = (id: string, links: string) => `<div role="button" tabindex="0" aria-expanded="false" onclick="this.ariaExpanded='true';${id}.hidden=false">${id} menu</div><p id="${id}" hidden>${links}</p>`;
    const { looks: _, ...r } = await phones(page(`<div class="m">${stays('first', '<a href="/boards">Boards</a>')}${stays('second', '<a href="/links">Links</a>')}${stays('third', '<a href="/pixels">Pixels</a>')}</div>`)); assert.deepEqual(r, NOTHING);
  });
  const icon = (which: string, more = '') => `<button type="button" onclick="fetch('/did/${which}').then(()=>{d.hidden=false})" ${more}><svg width="20" height="20"><path d="${which}"/></svg></button>`;
  const held = (links = '') => `<div id="d" hidden>${links}</div>`;
  const plain = (names: readonly string[], does = "fetch('/did/'+this.textContent.slice(-1))") => names.map((n) => `<button type="button" onclick="${does}">${n}</button>`).join('');
  const LATE = `<button type="button" onclick="setTimeout(()=>{d.hidden=false},3000)">Browse</button>`;
  test('buttons that do not say that they open anything share one wait', LIMIT, async () => {
    const r = await phones(page(plain(Array.from({ length: 12 }, (_, i) => `Add ${String.fromCharCode(97 + i)}`)))); assert.deepEqual(r.found, ['gone_on_phone 3']); assert.deepEqual(Object.values(counts.get(r)!), Array(12).fill(1));
    // Five seconds are looked at every 250 ms. A dozen of them would be 240.
    assert.ok(waits.get(r)! <= 20, `${waits.get(r)} waits`); assert.match(details.get(r)!, /, even with everything opened: /);
  });
  test('a menu that comes late behind one of several such buttons is found', LIMIT, async () => {
    const all = await Promise.all([LATE + plain(['Add a', 'Add b', 'Add c']), plain(['Add a', 'Add b']) + LATE + plain(['Add c']), plain(['Add a', 'Add b', 'Add c']) + LATE].map((b) => phones(page(`<div class="m">${b}</div>${held(LINKS)}`))));
    for (const r of all) assert.deepEqual([r.found, r.missing], [[], []]);
  });
  test('one that could not be waited for is named beside the finding', LIMIT, async () => {
    const leaves = plain(['Tour'], "location.href='/tour'"); const [one, two] = await Promise.all([LATE + leaves, LATE + plain(['Add a']) + leaves].map((b) => phones(page(`<div class="m">${b}</div>${held(LINKS)}`))));
    for (const r of [one!, two!]) { assert.deepEqual([r.found, r.missing], [['gone_on_phone 3'], []]); assert.doesNotMatch(details.get(r)!, /everything opened/); }
    assert.match(details.get(one!)!, / "Browse" was pressed there and not waited for to the end, because the page had to be opened again, and they may be behind it\.$/);
    assert.match(details.get(two!)!, / "Browse" and "Add a" were pressed there and not waited for to the end, because the page had to be opened again, and they may be behind one of them\.$/);
  });
  test('a menu button without a name that is there at every width is opened when it says that it is one', LIMIT, async () => {
    const [toggle, expanded, bin, word] = await Promise.all([
      phones(page(`${icon('M3', 'class="sidebar-toggle"')}${held(LINKS)}`)), phones(page(`${icon('M3', 'id="b" aria-expanded="true"')}${held(LINKS)}`, "if(innerWidth<700)b.ariaExpanded='false'")),
      phones(page(`${icon('gone', 'class="menu" data-action="delete"')}${held(LINKS)}`)), phones(page(`<button type="button" class="menu" onclick="fetch('/did/gone')"><svg width="20" height="20"><path d="M3"/></svg><span class="n">Delete</span></button>${held(LINKS)}`)),
    ]);
    for (const r of [toggle, expanded]) assert.deepEqual([r.found, r.missing, r.pressed], [[], [], ['M3']]);
    // The word on the laptop's button is missing on the phone as well.
    assert.deepEqual([bin.found, bin.pressed, word.found, word.pressed], [['gone_on_phone 3'], [], ['gone_on_phone 4'], []]);
  });
  // Most phone menus are three lines and no name. Only what is written on them says so.
  test('a menu button without a name that only the phone has is opened', LIMIT, async () => {
    const [all, two] = await Promise.all([LINKS, '<a href="/boards">Boards</a> <a href="/links">Links</a>'].map((l) => phones(page(`<div class="m">${icon('M3 6h18', 'class="menu-toggle"')}</div>${held(l)}`))));
    const { looks: _, ...rest } = all!; assert.deepEqual(rest, { ...NOTHING, pressed: ['M3%206h18'] });
    assert.deepEqual([two!.found, two!.missing], [['gone_on_phone 1'], []]);
  });
  // The same links, drawn as buttons beside the page and as links in the menu.
  test('a link that is drawn as a button on one of them is the same link', LIMIT, async () => {
    const as = (l: string) => l.replaceAll('<a ', '<a role="button" ');
    const both = (laptop: string, phone: string) => phones((_, phone_) => page(phone_ ? `<button type="button" onclick="d.hidden=false">Menu</button>${held(phone)}` : laptop).replace(`<nav class="n">${LINKS}</nav>`, ''));
    const [desk, hand, lacks, views] = await Promise.all([both(as(LINKS), LINKS), both(LINKS, as(LINKS)), both(as(LINKS), '<a href="/boards">Boards</a>'), both('<a href="/one">View</a> <a href="/two">View</a>', '<a href="/one">View</a>')]);
    for (const r of [desk, hand]) assert.deepEqual([r.found, r.missing], [[], []]);
    assert.deepEqual([lacks.found, views.found], [['gone_on_phone 2'], ['gone_on_phone 1']]);
    // A button is known by its words alone, so a link that says the same stands for it, also
    // when it leads somewhere else. Without such a link it is missing.
    const [other, none] = await Promise.all(['<a href="/help">Delete</a>', '<a href="/help">Help</a>'].map((l) => both('<button type="button">Delete</button>', l)));
    assert.deepEqual([other!.found, other!.missing, none!.found, none!.missing], [[], [], ['gone_on_phone 1'], []]);
  });
  test('one that a laptop has too is left alone, and the finding says that they may be behind it', LIMIT, async () => {
    const [had, none, one] = await Promise.all([phones(page(`${icon('M4 7h16')}${held()}`)), phones(page('')), phones(`<style>@media(max-width:600px){.n{display:none}}</style><h1>Shop</h1><a class="n" href="/boards">Boards</a>${icon('M4 7h16')}<div id="d"></div>`)]);
    for (const r of [had, none]) { const { looks: _, ...rest } = r; assert.deepEqual(rest, THREE); }
    assert.deepEqual([one.found, one.missing, one.pressed], [['gone_on_phone 1'], [], []]);
    const LEFT = 'A button without a name was not opened there, because nobody can tell what it does, and';
    assert.match(details.get(had)!, new RegExp(`cannot be reached from it on a phone: .*\\. ${LEFT} they may be behind it\\.$`)); assert.match(details.get(one)!, new RegExp(`^1 thing .* on a phone: .*\\. ${LEFT} it may be behind it\\.$`));
    assert.match(details.get(none)!, /cannot be reached from it on a phone, even with everything opened: /); assert.doesNotMatch(details.get(none)!, /without a name/);
  });
  test('one that may destroy something, or that nobody can tell from others, is not pressed', LIMIT, async () => {
    const phone = (buttons: string, both = '') => phones(page(`${both}<div class="m">${buttons}</div>${held(LINKS)}`));
    const all = await Promise.all([
      phone(icon('M5', 'data-testid="deleteRow"')), phone(icon('M5', 'class="btn-trash"')), phone(icon('M5').replace('<path', '<use href="/icons.svg#trash-2"/><path')),
      phone(icon('M5', 'class="menu"') + icon('M5', 'class="menu"')), phone(icon('M4 7h16', 'class="menu"'), `<button type="button">Delete <svg width="20" height="20"><path d="M4 7h16"/></svg></button>`),
    ]);
    for (const r of all) { said(r, /a button that is only on the phone has no name and was not pressed/); assert.deepEqual(r.pressed, []); }
  });
  const only = (buttons: string, script = '') => phones(page(`<div class="m">${buttons}</div>${held(LINKS)}`, script));
  for (const [what, more] of [
    ['its handler', 'class="menu" onclick="deleteAccount()"'], ['its handler, after other words', 'class="menu" onclick="return leaveWorkspace(this)"'], ['formaction', 'class="menu" formaction="/account/delete"'], ['data-action', 'class="menu" data-action="row#destroy"'],
    ['any other data attribute', 'class="menu" data-anything="removeMember"'], ['the name of an attribute', 'class="menu" data-delete-url="/rows/1"'], ['the attribute of a library', 'class="menu" hx-delete="/rows/1"'],
  ] as const) test(`a button without a name is not pressed when ${what} says that it destroys`, LIMIT, async () => {
    const gone = "addEventListener('click',(e)=>{if(e.target.closest('.m button'))fetch('/did/gone')})";
    const r = await only(`<button type="button" ${more}><svg width="20" height="20"><path d="M5"/></svg></button>`, gone);
    assert.deepEqual(r.pressed, []); said(r, /no name and was not pressed/);
  });
  const S = '<svg width="20" height="20"><path d="M5"/></svg>'; const gone = "addEventListener('click',(e)=>{if(e.target.closest('.m button'))fetch('/did/gone')})";
  // Each says that it opens a menu as well, and harm counts for more.
  for (const [what, button, script] of [
    ['a hidden word', `<button type="button" class="menu">${S}<span hidden>Delete</span></button>`], ['a word that only a wide screen shows', `<button type="button" class="menu">${S}<span class="n">Delete</span></button>`],
    ['the description of its picture', '<button type="button" class="menu"><svg width="20" height="20"><desc>Delete</desc><path d="M5"/></svg></button>'], ['what describes it', `<button type="button" class="menu" aria-describedby="t">${S}</button><i id="t" hidden>Delete row</i>`],
    ['what it stands in', `<span data-action="delete-row"><button type="button" class="menu">${S}</button></span>`],
    ['that it belongs to a form', `<button form="f" class="menu">${S}</button>`, "document.body.insertAdjacentHTML('beforeend','<form id=f></form>');f.onsubmit=(e)=>{e.preventDefault();fetch('/did/gone')}"],
    ['that it stands in a form it sends', `<form id="f"><input name="a" value="1"><button type="button" class="menu" onclick="this.form.requestSubmit()">${S}</button></form>`, "f.onsubmit=(e)=>{e.preventDefault();fetch('/did/gone')}"],
  ] as const) test(`a button without a name is left alone for ${what}`, LIMIT, async () => {
    const r = await only(button, script ?? gone); assert.deepEqual(r.pressed, []); said(r, /no name and was not pressed/);
  });
  for (const what of ['onclick="window.pay?.()"', 'onclick="window.placeOrder?.()"', 'onclick="window.unsubscribe?.()"', 'class="toggle"', '']) test(`a button without a name is left alone when nothing says that it opens: ${what || 'nothing on it'}`, LIMIT, async () => {
    const r = await only(`<button type="button" ${what}>${S}</button>`, gone); assert.deepEqual(r.pressed, []); said(r, /no name and was not pressed/);
  });
  test('a button with a name that does not say that it opens is pressed once and no more', LIMIT, async () => {
    const all = await Promise.all(['Add to cart', 'Place order', 'Pay $10', 'Invite'].map((name) => phones(page(`<button type="button" onclick="fetch('/did/gone')">${name}</button>`))));
    // The links are missing, so there were two looks at each.
    for (const r of all) { assert.deepEqual([r.found, r.looks, counts.get(r)], [['gone_on_phone 3'], 2, { gone: 1 }]); }
    const links = await phones(page(`<div class="m"><button type="button" onclick="fetch('/did/more').then(()=>{d.hidden=false})">Browse</button></div>${held(LINKS)}`));
    assert.deepEqual([links.found, links.missing, counts.get(links)], [[], [], { more: 1 }]);
    const none = await phones(`<h1>Shop</h1><a href="/about">About</a><button type="button" onclick="fetch('/did/gone')">Pay</button>`); assert.deepEqual([none.found, none.looks, none.pressed], [[], 1, []]);
  });
  test('a menu button without a name is opened by whatever says that it is one', LIMIT, async () => {
    const burger = (more = '') => `<button id="b" type="button" ${more}><svg width="20" height="20"><path d="M3 6h18"/></svg></button>`;
    const opens = "b.addEventListener('click',()=>{d.hidden=false})";
    const all = await Promise.all([
      ...['aria-expanded="false"', 'aria-haspopup="dialog"', 'aria-controls="d"', 'data-nav', 'class="swiper disabled:opacity-50 hamburger"', 'data-testid="openSidebar"', 'id="b" class="drawer-toggle"'].map((x) => only(burger(x), opens)),
      only(burger().replace('<svg', '<svg class="lucide lucide-menu"'), opens), only(`<details id="b"><summary>${S}</summary></details>`, "b.addEventListener('toggle',()=>{d.hidden=false})"),
      only(burger(`class="burger" onclick="d.classList.remove('shut');d.removeAttribute('hidden')"`)),
    ]);
    for (const { looks: _, ...r } of all) assert.deepEqual(r, NOTHING);
  });
  // The one that deletes says so, and counts at the server when it is pressed after all.
  const BIN = icon('gone', 'id="bin" class="menu" data-action="delete"'); const BURGER = icon('M3', 'id="burger"');
  test('buttons that change places after they were looked at are told apart', LIMIT, async () => {
    // onclick is read when the buttons are looked at, and at no other time.
    const { looks: _, ...r } = await only(BURGER + BIN, "let once=true;Object.defineProperty(bin,'onclick',{get(){if(once){once=false;setTimeout(()=>burger.before(bin))}return null}})");
    assert.deepEqual(r, { ...NOTHING, pressed: ['M3'] });
  });
  test('a button that becomes another one under the hand is not pressed', LIMIT, async () => {
    const turns = (into: string) => only(icon('M3', 'id="burger" onpointerover="turn()"'), `const turn=()=>{${into}}`);
    const [bin, other] = await Promise.all([turns("burger.dataset.action='delete';burger.setAttribute('onclick',\"fetch('/did/gone')\")"), turns("if(!burger.innerHTML.includes('M9'))burger.innerHTML=burger.innerHTML.replace('M3','M9');burger.setAttribute('onclick',\"fetch('/did/gone')\")")]);
    for (const r of [bin!, other!]) { assert.deepEqual(r.pressed, []); said(r, /a button without a name could not be pressed/); }
  });
  test('a button that moves when another is pressed is not passed over', LIMIT, async () => {
    const { looks: _, ...r } = await only(`<button type="button" id="first" aria-haspopup="menu" onclick="first.before(burger)">Filter</button>${BURGER}${BIN}`); assert.deepEqual(r, { ...NOTHING, pressed: ['M3'] });
  });
  test('nothing more is pressed on a page that has other buttons each time', LIMIT, async () => {
    const r = await phones((opened) => page(`<div class="m"><button type="button" onclick="this.textContent='Hide'">Filter</button><button type="button" onclick="fetch('/did/after')">Tile ${'x'.repeat(opened + 1)}</button></div>`));
    said(r, /has other buttons on the phone each time/); assert.deepEqual(r.pressed, []);
  });
  test('what destroys something is not pressed, and does not stop the comparison', LIMIT, async () => {
    const { looks: _, ...r } = await phones(page('<button onclick="document.body.innerHTML=\'\'">Delete account</button>')); assert.deepEqual(r, THREE);
  });
});
