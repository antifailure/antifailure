import { after, afterEach, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { answerWithin, limitCalls, NotOpened, openWindow, PageSilent, shut } from '../src/ui/limit.ts';
import { onPhones, setLooking } from '../src/ui/use.ts';
import { Watch } from '../src/ui/watch.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); void keepAsking().catch(() => undefined); });
after(async () => { over = true; await answerWithin('closing', 30_000, browser.close()).catch(() => undefined); });

const LIMIT = { timeout: 240_000 };
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };
const LINKS = '<a href="/boards">Boards</a> <a href="/links">Links</a> <a href="/pixels">Pixels</a>';
// The links stand beside the page on a laptop, and are behind a button on a phone.
const page = (body: string, script = '') => `<style>.n{display:block}.m{display:none}@media(max-width:600px){.n{display:none}.m{display:block}}</style><h1>Websites</h1><nav class="n">${LINKS}</nav>${body}<script>${script}</script>`;
const menu = (ms: number, links = LINKS) => page('<div class="m"><button id="b">Menu</button><div id="d"></div></div>', `b.onclick=()=>{setTimeout(()=>{d.innerHTML='${links}'},${ms})};addEventListener('keydown',(e)=>{if(e.key==='Escape')d.innerHTML=''})`);

/** counts is how often each of them was heard of at the server. */
const counts = new WeakMap<object, Record<string, number>>();
/** details is what the finding says. */
const details = new WeakMap<object, string>();
/** waits is how often the comparison looked again whether a menu had come. */
const waits = new WeakMap<object, number>();
/** STOOD is how long the browser may leave the plainest question unanswered. Here a menu
 *  that opens three seconds late must still be to come when the next button is pressed. */
const STOOD = 1_000;
/** answers are the times an empty tab of the same browser took to say anything, by when
 *  each came. It is asked all the time, and asked is when the open question was put. */
const answers: { readonly at: number; readonly ms: number }[] = []; let asked = Date.now(); let over = false;
async function keepAsking(): Promise<void> {
  const tab = await openWindow(() => browser.newContext(), async (c, step) => step('opening a tab', c.newPage()));
  for (; !over; await new Promise((ok) => setTimeout(ok, 50))) { asked = Date.now(); await tab.evaluate(() => 1); answers.push({ at: Date.now(), ms: Date.now() - asked }); asked = Infinity; }
  await shut(tab.context());
}
/** stoodStill is the longest that the browser gave no answer, since then. */
const stoodStill = (since: number) => Math.max(Date.now() - asked, ...answers.filter((a) => a.at >= since).map((a) => a.ms));
/** phones compares one page. html is told how many times the page was opened before.
 *
 *  A Windows machine that is busy stands still for many seconds. A menu that should still
 *  be to come is open by then, and a button cannot be pressed in its time. What the
 *  comparison says is true of that, and it is not what the test asked. A tab that did not
 *  open or never answered says nothing about the page either, and the others can answer all
 *  the while. So it is measured again, for two minutes at most, and the last answer counts
 *  whatever the machine did. */
async function phones(html: Parameters<typeof once>[0]): ReturnType<typeof once> {
  for (const began = Date.now(); ;) {
    const since = Date.now(); const got = await once(html).then((r) => ({ r }), (e: unknown) => ({ e })); const ms = stoodStill(since);
    const failed = 'e' in got && (got.e instanceof NotOpened || got.e instanceof PageSilent) ? got.e.message : '';
    if ((ms < STOOD && failed === '') || Date.now() - began > 120_000) { if ('e' in got) throw got.e; return got.r; }
    process.stderr.write(`${failed || `the browser stood still for ${ms} ms`}, so the comparison is made again\n`);
  }
}
async function once(html: string | ((opened: number, phone: boolean) => string)) {
  let opened = 0; let looks = 0; let waited = 0; const pressed = new Set<string>(); const times: Record<string, number> = {};
  const open = async (o: { viewport?: typeof PHONE } = {}) => {
    const phone = o.viewport !== undefined; if (phone) looks++; const v = o.viewport ?? { width: 1280, height: 800, mobile: false };
    // Opened with the limits the inspection has. Without them one call the browser never
    // answers takes the whole time of the test, and the test cannot say which call it was.
    return openWindow(() => browser.newContext({ viewport: { width: v.width, height: v.height }, isMobile: v.mobile, hasTouch: v.mobile }), async (c, step) => {
      const pw = await step('opening a tab', c.newPage()); limitCalls(pw); const wait = pw.waitForTimeout.bind(pw); pw.waitForTimeout = (ms) => { if (ms === 250) waited++; return wait(ms); };
      await step('answering for the application', pw.route('http://app.test/**', (r) => { const { pathname } = new URL(r.request().url()); if (pathname.startsWith('/did/')) { const it = pathname.slice(5); pressed.add(it); times[it] = (times[it] ?? 0) + 1; } return r.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,">${typeof html === 'string' ? html : html(opened++, phone)}` }); }));
      return { pw, watch: await step('listening to a tab', Watch.attach(c, pw)), close: () => shut(c) };
    });
  };
  const r = await onPhones({ open, state: { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' }, seed: 's', phone: PHONE });
  const all = { looks, found: r.observations.map((x) => `${x.kind} ${x.measured?.missing}`), missing: r.missing, pressed: [...pressed] }; counts.set(all, times); waits.set(all, waited); details.set(all, r.observations.map((x) => x.detail).join('\n')); return all;
}
const NOTHING = { found: [], missing: [], pressed: [] as string[] };
const THREE = { ...NOTHING, found: ['gone_on_phone 3'] };
const said = (r: Awaited<ReturnType<typeof phones>>, why: RegExp) => { assert.deepEqual(r.found, []); assert.equal(r.missing.length, 1); assert.match(r.missing[0]!, /^\/ could not be compared between a laptop and a phone: /); assert.match(r.missing[0]!, why); };

describe('what a laptop has and a phone does not', { concurrency: 3 }, () => {
  // None of these is about the clock, and a slow machine needs longer than the 25 seconds.
  before(() => setLooking(120_000)); after(() => setLooking());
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
    assert.ok(waits.get(r)! <= 20, `${waits.get(r)} waits`); assert.doesNotMatch(details.get(r)!, /everything opened/);
    // Nothing was pressed after the last one, so it was waited for alone.
    assert.match(details.get(r)!, / "Add a", "Add b", .*"Add j" and "Add k" did nothing at first, and other buttons were pressed after that\. What is missing may be behind one of them, if it opens slowly and closes when another button is pressed\.$/);
    const one = await phones(page(plain(['Add a']))); assert.deepEqual(one.found, ['gone_on_phone 3']); assert.match(details.get(one)!, /, even with everything opened: /);
  });
  // It gives up what is still to come when it is told to close.
  const slowly = (ms: number, closes: string, links = LINKS) => page(`<div class="m"><button type="button" id="b">Browse</button>${plain(['Add a'])}</div>${held(links)}`, `let on=false;const end=()=>{on=false;d.hidden=true};b.onclick=()=>{on=!on;if(!on)return end();setTimeout(()=>{if(on)d.hidden=false},${ms})};${closes}`);
  test('a menu that is still to come is not closed again before it is there', LIMIT, async () => {
    const all = await Promise.all([500, 1_500].map((ms) => phones(slowly(ms, "addEventListener('keydown',(e)=>{if(e.key==='Escape')end()})"))));
    for (const r of all) assert.deepEqual([r.found, r.missing], [[], []]);
  });
  test('a menu that the next press closes is named beside the finding', LIMIT, async () => {
    const r = await phones(slowly(2_500, "addEventListener('click',(e)=>{if(e.target!==b)end()})")); assert.deepEqual([r.found, r.missing], [['gone_on_phone 3'], []]);
    assert.doesNotMatch(details.get(r)!, /everything opened/); assert.match(details.get(r)!, / "Browse" did nothing at first, and other buttons were pressed after that\. What is missing may be behind it, if it opens slowly/);
  });
  test('a button that a late menu lies on is named, or not needed', LIMIT, async () => {
    // It comes between the look at the next button and the press on it.
    const covers = (links: string) => page(`<div class="m"><button type="button" id="b">Browse</button><button type="button" id="next">Add a</button>${plain(['Add b'])}</div><div id="d" hidden style="position:fixed;inset:0;background:#fff">${links}</div>`,
      "let on=false;b.onclick=()=>{on=true};new MutationObserver(()=>{if(on)d.hidden=false;on=false}).observe(next,{attributeFilter:['data-af-held']});addEventListener('keydown',(e)=>{if(e.key==='Escape')d.hidden=true})");
    const [some, every] = await Promise.all([covers('<a href="/boards">Boards</a>'), covers(LINKS)].map((x) => phones(x)));
    said(some!, /: "Add a" could not be pressed on the phone\.$/); assert.deepEqual([every!.found, every!.missing], [[], []]);
    // The menu is closed after that, and the one after it is pressed.
    assert.deepEqual([some!.pressed, every!.pressed], [['b'], ['b']]);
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

// setLooking counts for everything that runs, so these run one after another.
describe('when the time for looking behind the buttons is up', () => {
  afterEach(() => setLooking());
  const ROWS = Array.from({ length: 11 }, (_, i) => `Row ${String.fromCharCode(97 + i)}`);
  const rows = (names = ROWS, last = '') => names.map((n, i) => `<button type="button" aria-haspopup="menu" onclick="fetch('/did/${n.slice(-1)}');${i === names.length - 1 ? last : ''}">${n}</button>`).join('');
  const lacking = (body: string, script = '') => `<style>@media(max-width:600px){.n{display:none}}</style><h1>Shop</h1><a class="n" href="/help">Help</a>${body}<p id="t">0</p><script>${script}</script>`;
  const UP = /the [\d.]+ seconds for looking behind its buttons were up\. Not found by then: "\/help"\. Not opened, or not waited for to the end: (.*)\.$/;
  const named = (r: Awaited<ReturnType<typeof phones>>) => { said(r, UP); return UP.exec(r.missing[0]!)![1]!; };
  test('a link is not missing when a dozen that say that they open were not all looked behind', LIMIT, async () => {
    setLooking(2_500, 300); const r = await phones(lacking(`<button type="button">Add</button>${rows()}`)); const names = named(r);
    // Add was passed over in the first look, and of the others those at the end were not reached.
    const reached = r.pressed.length; assert.ok(reached < ROWS.length, `${reached} were pressed`);
    assert.match(names, /^"Add", ("Row [a-j]", )*("Row j" )?and "Row k"$/); for (const row of ROWS.slice(reached)) assert.ok(names.includes(`"${row}"`), `${row} in ${names}`);
    assert.equal(r.looks, 1);
  });
  test('what is under way when the time is up is given up at once', LIMIT, async () => {
    setLooking(6_000, 90_000); const t = Date.now(); const r = await phones(lacking(rows(['Row a', 'Row b']))); assert.equal(named(r), '"Row a" and "Row b"');
    assert.ok(Date.now() - t < 60_000, `${Date.now() - t} ms`);
  });
  test('those that share one wait are named when it was not over', LIMIT, async () => {
    setLooking(8_000, 90_000); const r = await phones(lacking('<button type="button">Add a</button><button type="button">Add b</button>')); assert.equal(named(r), '"Add a" and "Add b"'); assert.equal(r.looks, 2);
  });
  test('both looks have one time together', LIMIT, async () => {
    // A page that never stands still is waited for seven seconds at each press.
    setLooking(11_000, 100); assert.equal(named(await phones(lacking(rows(['Row a']), 'setInterval(()=>{t.textContent=Number(t.textContent)+1},40)'))), '"Row a"');
  });
  test('twenty buttons are named, and how many more there are', LIMIT, async () => {
    setLooking(1); assert.match(named(await phones(lacking(rows(Array.from({ length: 30 }, (_, i) => `Row ${i + 1}`)) + '<button type="button">Delete account</button>'))), /^"Row 1", "Row 2", .*"Row 20" and 10 more$/);
    assert.equal(named(await phones(lacking('<button type="button" aria-haspopup="menu"><svg width="20" height="20"><path d="M3"/></svg></button>'))), 'a button without a name');
  });
  test('a page that was looked at to the end keeps its finding', LIMIT, async () => {
    setLooking(200_000, 100); const { looks, ...r } = await phones(lacking(rows())); assert.deepEqual([r.found, r.missing, r.pressed.length, looks], [['gone_on_phone 1'], [], ROWS.length, 2]);
  });
  test('nothing is said when the link is found in time', LIMIT, async () => {
    const help = "d.innerHTML='<a href=/help>Help</a>'"; const d = '<div id="d"></div>';
    setLooking(200_000, 100); const last = await phones(lacking(rows(ROWS, help) + d)); assert.deepEqual([last.found, last.missing, last.pressed.length], [[], [], ROWS.length]);
    // Found behind the first, and the time is up long before the last.
    setLooking(5_000, 100); const early = await phones(lacking(rows(['Row z'], help) + rows() + d)); assert.deepEqual([early.found, early.missing], [[], []]); assert.ok(early.pressed.length < 12, `${early.pressed.length} were pressed`);
  });
});
