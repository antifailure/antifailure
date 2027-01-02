import { after, before, describe, test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, errors, type Browser, type Locator } from 'playwright';
import { fillForm } from '../src/ui/conditions.ts';
import { answerWithin, limitCalls } from '../src/ui/limit.ts';
import { onPhones, use } from '../src/ui/use.ts';
import { mapFlows } from '../src/ui/map.ts';
import { sweep } from '../src/ui/sweep.ts';
import { Watch } from '../src/ui/watch.ts';
import { windowOf } from './fixtures/window.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => closed(browser.close()));

// The browser's client gives opening and closing no limit. On Windows one of them did
// not answer, and the job stood still for a quarter of an hour without naming a test.
// Nothing here is about closing, so a tab that does not close in time is left behind.
const closed = (asked: Promise<unknown>): Promise<unknown> => answerWithin('closing', 30_000, asked).catch(() => undefined);
const LIMIT = { timeout: 180_000 };
const LAPTOP = { name: 'laptop', width: 1280, height: 800, mobile: false };
const PHONE = { name: 'phone', width: 390, height: 844, mobile: true };

/** Every press a page receives is counted, so a promise not to touch something
 *  is checked against what was touched. */
async function on(html: string, answer?: (code: string, turn: number) => Promise<number>, breaks: number[] = []) {
  const touched: string[] = []; const turns = new Map<string, number>(); let opened = 0;
  const open = async (o: { viewport?: typeof LAPTOP } = {}) => {
    const v = o.viewport ?? LAPTOP;
    const c = await answerWithin('opening a window', 30_000, browser.newContext({ viewport: { width: v.width, height: v.height }, isMobile: v.mobile, hasTouch: v.mobile }));
    const pw = await answerWithin('opening a tab', 30_000, c.newPage()); limitCalls(pw);
    await pw.route('http://app.test/**', async (r) => { const u = new URL(r.request().url()); if (u.pathname === '/verify' && answer) { const code = r.request().postData() ?? ''; const turn = (turns.get(code) ?? 0) + 1; turns.set(code, turn); await r.fulfill({ status: await answer(code, turn), body: '' }).catch(() => undefined); return; } if (u.pathname.startsWith('/did/')) { touched.push(u.pathname.slice(5)); await r.fulfill({ body: '' }); return; } await r.fulfill({ contentType: 'text/html', body: `<!doctype html><html lang="en"><head><meta name="viewport" content="width=device-width"></head><body>${html}<script>const did=x=>fetch('/did/'+x)</script></body></html>` }); });
    return { pw, watch: await Watch.attach(c, pw), close: async () => { await closed(c.close()); } };
  };
  const state = { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' };
  const flaky: typeof open = (x) => breaks.includes(++opened) ? Promise.reject(new Error('the browser did not answer')) : open(x);
  const [a, b] = await Promise.all([use({ open: flaky, state, seed: 's' }), onPhones({ open, state, seed: 's', phone: PHONE })]);
  return { kinds: [...a.observations, ...b.observations].map((x) => x.kind), details: [...a.observations, ...b.observations].map((x) => `${x.kind} ${x.detail}`), touched: [...new Set(touched)], missing: [...a.missing, ...b.missing].join('\n') };
}

test('a control that destroys something is never used, however it is named', LIMIT, async () => {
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
test('a code pasted with its space', LIMIT, async () => {
  const box = (max: string, label = 'Security code') => on(`<h1>Check it is you</h1><form onsubmit="event.preventDefault();o.textContent='That code is not right.'"><label>${label} <input id="c" autocomplete="one-time-code" ${max}></label><button>Verify</button></form><p id="o" role="status"></p>`);
  const [six, seven, open, eight] = await Promise.all([box('maxlength="6"'), box('maxlength="7"'), box(''), box('maxlength="8"', 'Eight digit code')]);
  assert.deepEqual([six.kinds, seven.kinds, open.kinds, eight.kinds], [['paste_blocked'], [], [], ['paste_blocked']]);
});

// The box is drawn by its label and is itself a point wide, as most are.
const CHOICES = (more: string) => `<style>.h{position:absolute;width:1px;height:1px;overflow:hidden;clip-path:inset(50%)}label{display:block;padding:14px;border:1px solid #555}</style>
  <h1>Where will you use it?</h1><form onsubmit="event.preventDefault();did('sent');b.disabled=true;o.textContent='Saved.'"><label><input class="h" type="checkbox" name="u"> In CI</label><label><input class="h" type="checkbox" name="u"> On my machine</label><button id="b" disabled>Continue</button></form>${more}<p id="o"></p>`;
test('a form waiting for a choice is given one', LIMIT, async () => {
  const r = await on(CHOICES('<script>document.querySelectorAll("input").forEach((e)=>e.onchange=()=>{b.disabled=!document.querySelector("input:checked")})</script>'));
  assert.ok(!r.kinds.includes('never_enabled'), r.kinds.join()); assert.deepEqual(r.touched, ['sent'], r.missing);
});
test('a button nothing enables is found, unless the page says what it waits for', LIMIT, async () => {
  const [silent, says] = await Promise.all([on(CHOICES('')), on(CHOICES('<p>Tick at least three to continue.</p>'))]);
  assert.ok(silent.kinds.includes('never_enabled'), `${silent.kinds.join()} ${silent.missing}`); assert.ok(!says.kinds.includes('never_enabled'), says.kinds.join());
});
// A list, stars, an editor or a file that a page draws itself is answered as a person would.
// The button that wakes up waited for it. One that already shows an answer, or was answered
// and woke nothing, is no excuse for a button nothing enables.
const PROJECT = (more: string, js = '', above = '') => `<h1>New project</h1>${above}<form onsubmit="event.preventDefault()"><label>Name <input id="n"></label>${more}<button id="b" disabled>Save</button></form><script>let c=0;const up=()=>{b.disabled=!(c&&n.value)};${js}</script>`;
const WAKES = 'n.oninput=up;';
const LIST = (shows: string) => `<div role="combobox" aria-label="Country" tabindex="0" onclick="l.hidden=false">${shows}</div><div id="l" role="listbox" hidden><div role="option" onclick="document.querySelector('[role=combobox]').textContent='Chile';l.hidden=true;c=1;up()">Chile</div></div>`;
const STARS = '<div role="radiogroup" aria-label="Rating"><button type="button" role="radio" aria-label="1 star" onclick="c=1;up()">*</button></div>';
const EDITOR = '<div contenteditable aria-label="Text" style="min-height:40px" oninput="c=1;up()"></div>';
const LOGO = '<label>Drop your logo here <input type="file" accept="image/*" style="display:none" onchange="c=1;up()"></label>';
test('a button that waits for something the page draws itself is named, and not called broken', { ...LIMIT, concurrency: true }, async (t) => {
  const waits: [string, string, RegExp][] = [
    ['a drawn list', LIST('Choose'), /\(a list the page draws itself\)/],
    ['a button with a list that cannot be read', '<button type="button" aria-haspopup="listbox">Choose a team</button>', /\(a list the page draws itself\)/],
    ['stars', STARS, /\(a choice the page draws itself\)/],
    ['an editor', EDITOR, /\(an editor the page draws itself\)/],
    ['a file', LOGO, /\(a file\)/],
    ['a check that a person is there', '<iframe srcdoc="<p>I am not a robot</p>"></iframe><input type="hidden" name="cf-turnstile-response">', /\(a check that a person is there\)/],
  ];
  await Promise.all(waits.map(([name, more, says]) => t.test(name, LIMIT, async () => {
    const r = await on(PROJECT(more, WAKES)); assert.ok(!r.kinds.includes('never_enabled'), r.details.join()); assert.match(r.missing, says); assert.match(r.missing, /is not filled in here/);
    assert.doesNotMatch(r.missing, /Country|Choose a team|Rating|robot|Chile/, 'nothing the page wrote is repeated');
  })));
});
test('a button nothing enables is broken, whatever else its page shows', { ...LIMIT, concurrency: true }, async (t) => {
  const never: [string, string, string?][] = [
    ['a drawn list that already shows a choice', '<button type="button" role="combobox" aria-expanded="false" aria-label="Role">Viewer</button>'],
    ['a drawn list', LIST('Choose').replace('c=1;up()', '')], ['stars', STARS.replace('c=1;up()', '')], ['an editor', EDITOR.replace('c=1;up()', '')], ['a file', LOGO.replace('c=1;up()', '')],
    ['a film in a frame', '<iframe srcdoc="<p>A film</p>"></iframe>'],
    ['a rule for a password', '<label>Password <input type="password" autocomplete="new-password"></label><p>Use at least 8 characters, with letters and numbers.</p>'],
    ['a bigger plan', '', '<p>Upgrade to add more colours.</p>'],
  ];
  await Promise.all(never.map(([name, more, above]) => t.test(name, LIMIT, async () => { const r = await on(PROJECT(more, '', above)); assert.ok(r.kinds.includes('never_enabled'), r.missing); })));
});
test('a button that waits for the right code says so, and is not called broken', LIMIT, async () => {
  const join = (says: string) => on(`<h1>Join</h1><form onsubmit="event.preventDefault()"><label>Invitation code <input id="c" autocomplete="off"></label><button disabled>Join</button></form><p id="o" role="status"></p><script>c.oninput=()=>{o.textContent=c.value?${JSON.stringify(says).replace(/"/g, "'")}:''}</script>`);
  const [says, silent, counts] = await Promise.all([join('That is not the code in the letter.'), join(''), join('16 of 100 characters')]);
  assert.ok(!says.kinds.includes('never_enabled'), says.kinds.join()); assert.ok(silent.kinds.includes('never_enabled'), silent.kinds.join()); assert.ok(counts.kinds.includes('never_enabled'), counts.kinds.join());
});

// What was wrong may be taken away: a password, a code. The right answers beside it may
// not, and neither may a text somebody wrote.
test('a login that empties the password is ordinary, and one that empties the address as well is not', LIMIT, async () => {
  const login = (empties: string) => on(`<h1>Log in</h1><form novalidate onsubmit="event.preventDefault();setTimeout(()=>{o.textContent='Incorrect email or password.';${empties}},40)"><label>Email <input id="e" type="email" autocomplete="email"></label><label>Password <input id="p" type="password" autocomplete="current-password"></label><button>Log in</button></form><p id="o" role="alert"></p>`);
  const one = (field: string) => on(`<h1>Basket</h1><form onsubmit="event.preventDefault();o.textContent='That is not valid.';c.value=''"><label>Yours ${field}</label><button>Apply</button></form><p id="o" role="status"></p>`);
  const [ordinary, both, coupon, letter] = await Promise.all([login("p.value=''"), login("p.value='';e.value=''"), one('<input id="c" autocomplete="off">'), one('<textarea id="c"></textarea>')]);
  assert.deepEqual([ordinary, both, coupon, letter].map((r) => r.kinds.includes('lost_input')), [false, true, false, true], JSON.stringify([ordinary, both, coupon, letter].map((r) => r.kinds)));
});

// The box goes away with the wrong code, and another one has to be asked for.
test('a page that takes the box away with a wrong code has not let anybody in', LIMIT, async () => {
  const box = (says: string) => on(`<h1>Check it is you</h1><div id="step"><form onsubmit="event.preventDefault();step.innerHTML='<p role=status>${says}</p><button type=button onclick=location.reload()>Send another one</button>'"><label>Security code <input id="c" autocomplete="one-time-code" maxlength="6"></label><button>Verify</button></form></div>`);
  const [wrong, gone, welcome, number] = await Promise.all([box('Wrong code.'), box('This code has expired.'), box('Good to see you again.'), box('Your number has been registered.')]);
  assert.deepEqual([wrong, gone, welcome, number].map((r) => r.kinds.includes('code_not_checked')), [false, false, true, true], JSON.stringify([wrong.kinds, gone.kinds, welcome.kinds, number.kinds]));
});

test('the next page of a table that has one page is not a button nothing enables', LIMIT, async () => {
  const r = await on(`<h1>Tags</h1><div><label>Find a tag <input type="search" autocomplete="off"></label><table><thead><tr><th>Tag</th></tr></thead><tbody><tr><td>blue</td></tr></tbody></table><button type="button" disabled>Previous page</button> <button type="button" disabled>Next page</button></div>`);
  assert.ok(!r.kinds.includes('never_enabled'), r.details.join());
  // The same word on the last step of what somebody fills in is a button like any other.
  const step = await on('<h1>Your team</h1><div><label>Team name <input autocomplete="off"></label><button type="button" disabled>Next</button></div>');
  assert.ok(step.kinds.includes('never_enabled'), `${step.kinds.join()} ${step.missing}`);
});

test('a button that waits for a name to be typed is not called broken', LIMIT, async () => {
  const form = (field: string) => on(`<h1>Project</h1><form onsubmit="event.preventDefault()"><p>This cannot be taken back.</p>${field}<button disabled>Continue</button></form>`);
  const [label, inside, silent] = await Promise.all([form('<label>Type acme to confirm <input autocomplete="off"></label>'), form('<input autocomplete="off" aria-label="Project" placeholder="Type acme to confirm">'), form('<label>Project <input autocomplete="off"></label>')]);
  assert.deepEqual([label, inside, silent].map((r) => r.kinds.includes('never_enabled')), [false, false, true], JSON.stringify([label.kinds, inside.kinds, silent.kinds, silent.missing]));
});

test('a button that is gone, or enabled a moment later, is not one that stays disabled', LIMIT, async () => {
  const form = (rest: string) => `<h1>Runtimes</h1><form onsubmit="event.preventDefault();did('sent')"><label>Name <input id="n" required></label>${rest}</form>`;
  const [gone, late] = await Promise.all([
    on(form('<button id="b">Register</button><script>n.oninput=()=>b.remove()</script>')),
    on(form('<button id="b" disabled>Register</button><script>n.oninput=()=>setTimeout(()=>{b.disabled=false},1500)</script>')),
  ]);
  assert.ok(!gone.kinds.includes('never_enabled'), gone.kinds.join()); assert.match(gone.missing, /The form with "Register" on \/ could not be sent/);
  assert.ok(!late.kinds.includes('never_enabled'), late.kinds.join()); assert.deepEqual(late.touched, ['sent'], late.missing);
});

test('a rule for what is typed is the reason only when something that keeps it wakes the button', LIMIT, async () => {
  const form = (js: string) => on(`<h1>Project</h1><form onsubmit="event.preventDefault()"><label>Project <input id="n" autocomplete="off"></label><p>Lowercase letters, digits and hyphens.</p><button id="b" disabled>Continue</button></form><script>${js}</script>`);
  const [keeps, never] = await Promise.all([form('n.oninput=()=>{b.disabled=!/^[a-z0-9-]+$/.test(n.value)}'), form('')]);
  assert.deepEqual([keeps, never].map((r) => r.kinds.includes('never_enabled')), [false, true], JSON.stringify([keeps.kinds, never.kinds, never.missing]));
});

// The page looked the address up before, or marks empty fields from the start. Neither is an
// answer to what was sent.
test('good news that speaks of an old link is no refusal, whatever the page asked before', LIMIT, async () => {
  const says = 'Invitation sent. The earlier link has expired.';
  const form = (field: string, js: string) => on(`<h1>Invite</h1><form id="f"><label>Name <input id="a" autocomplete="given-name" ${field}></label><label>Email <input id="e" type="email" autocomplete="email" ${field}></label><button>Invite</button></form><p id="o" role="status"></p><script>${js};f.onsubmit=async(x)=>{x.preventDefault();await fetch('/fine',{method:'POST',body:'x'});o.textContent='${says}';f.reset();f.dispatchEvent(new Event('input'))}</script>`, () => Promise.resolve(404));
  const [asked, posted, marked] = await Promise.all([form('', "e.onchange=()=>fetch('/verify')"), form('', "e.onchange=()=>fetch('/verify',{method:'POST',body:'x'})"), form('aria-invalid="true"', "f.oninput=()=>{for(const i of [a,e])i.setAttribute('aria-invalid',String(!i.value))}")]);
  assert.deepEqual([asked, posted, marked].map((r) => r.kinds.includes('lost_input')), [false, false, false], JSON.stringify([asked.details, posted.details, marked.details]));
});

// "Your email has been registered." is good news, and so is an empty form after it.
test('a form that is empty after it was sent has lost nothing, and one the server refused has', LIMIT, async () => {
  const form = (says: string, to: string) => on(`<h1>Newsletter</h1><form onsubmit="event.preventDefault();fetch('${to}',{method:'POST',body:'x'}).then(()=>{o.textContent=${JSON.stringify(says).replace(/"/g, "'")};this.reset()})"><label>First name <input autocomplete="given-name"></label><label>Email <input type="email" autocomplete="email"></label><button>Sign up</button></form><p id="o" role="status"></p>`, () => Promise.resolve(to === '/verify' ? 409 : 200));
  const [email, scan, taken] = await Promise.all([form('Thank you. Your email has been registered.', '/fine'), form('Scan finished. We did not find any problems.', '/fine'), form('That address is already registered.', '/verify')]);
  assert.deepEqual([email, scan, taken].map((r) => r.kinds.includes('lost_input')), [false, false, true], JSON.stringify([email.kinds, scan.kinds, taken.kinds]));
});

// On a busy computer the clock runs on while the page has no turn.
test('a button enabled a moment later is given its turns when the clock runs ahead', LIMIT, async (t) => {
  const began = Date.now(); const real = Date.now.bind(Date);
  t.mock.method(Date, 'now', () => began + (real() - began) * 25);
  const r = await on('<h1>Runtimes</h1><form onsubmit="event.preventDefault()"><label>Name <input id="n" required></label><button id="b" disabled>Register</button></form><script>n.oninput=()=>setTimeout(()=>{b.disabled=false},1500)</script>');
  assert.ok(!r.kinds.includes('never_enabled'), r.kinds.join());
});
test('a look that broke off is made again, and named when it breaks off twice', LIMIT, async () => {
  const form = '<h1>Runtimes</h1><form onsubmit="event.preventDefault()"><label>Name <input required></label><button disabled>Register</button></form>';
  const [once, twice] = await Promise.all([on(form, undefined, [3]), on(form, undefined, [3, 4])]);
  assert.ok(once.kinds.includes('never_enabled'), once.missing);
  assert.ok(!twice.kinds.includes('never_enabled')); assert.match(twice.missing, /Could not check whether "Register" is ever enabled on \/: the browser did not answer/);
});

/** late makes some of the calls of one kind run out of time, as they do on a slow computer.
 *  One that is lost gets no answer for as long as it was given. */
async function late(t: TestContext, name: 'isEnabled' | 'fill', which: (n: number) => boolean | 'lost') {
  const { c, pw } = await windowOf(browser); limitCalls(pw);
  const proto = Object.getPrototypeOf(pw.locator('x')) as Locator; await closed(c.close()); let n = 0;
  const does = proto[name] as (...a: unknown[]) => Promise<unknown>;
  t.mock.method(proto, name, function (this: Locator, ...a: unknown[]) {
    const how = which(++n); const over = new errors.TimeoutError(`${name}: Timeout exceeded.`);
    if (how === 'lost') return new Promise((_, no) => { setTimeout(() => no(over), (a.at(-1) as { timeout: number }).timeout); });
    return how ? Promise.reject(over) : does.apply(this, a);
  });
}
const STAYS = '<h1>Runtimes</h1><form onsubmit="event.preventDefault()"><label>Name <input required></label><button disabled>Register</button></form>';
const SENDS = '<h1>Runtimes</h1><form onsubmit="event.preventDefault();did(n.value?\'sent\':\'empty\');o.textContent=\'Registered.\'"><label>Name <input id="n"></label><button>Register</button></form><p id="o"></p>';
// Nine looks belong to the form as it is sent, and the tenth asks whether it is ever enabled.
for (const [what, name, which] of [
  ['the first look', 'isEnabled', (n: number) => n === 1], ['a later look', 'isEnabled', (n: number) => n === 12],
  ['the first field', 'fill', (n: number) => n === 1], ['a later field', 'fill', (n: number) => n === 2],
] as const) test(`${what} that runs out of time is made again, and the button is still found`, LIMIT, async (t) => {
  await late(t, name, which); const r = await on(STAYS);
  assert.ok(r.kinds.includes('never_enabled'), r.missing);
});
// Every look asks twice, so it takes two in a row to lose one.
for (const [what, name, which] of [
  ['one look lost for good after another', 'isEnabled', (n: number) => n === 1 ? true : n === 3 && 'lost'],
  ['a whole look', 'isEnabled', (n: number) => n === 1 || n === 2], ['a whole later look', 'isEnabled', (n: number) => n === 12 || n === 13],
  ['the first field twice', 'fill', (n: number) => n <= 2],
] as const) test(`${what} running out of time does not lose the button that nothing enables`, LIMIT, async (t) => {
  await late(t, name, which); const r = await on(STAYS);
  assert.ok(r.kinds.includes('never_enabled'), r.missing);
});
for (const [name, from] of [['isEnabled', 10], ['fill', 2]] as const) test(`a button is not called enabled when every ${name} runs out of time`, LIMIT, async (t) => {
  await late(t, name, (n) => n >= from); const r = await on(STAYS);
  assert.ok(!r.kinds.includes('never_enabled')); assert.match(r.missing, /Could not check whether "Register" is ever enabled on \//);
});
// The page stands still a moment after the field was left, the first times it is opened.
test('a button that nothing enables is found when the page stands still after typing', LIMIT, async () => {
  const freeze = "const t=Date.now();while(Date.now()-t<13000);";
  const r = await on(`<h1>Runtimes</h1><form onsubmit="event.preventDefault()"><label>Name <input id="n" required></label><button disabled>Register</button></form>
    <script>let still=false;n.oninput=()=>fetch('/verify',{method:'POST',body:'typed'}).then((r)=>{still=r.status===201});n.onkeydown=(e)=>{if(e.key==='Tab'&&still)setTimeout(()=>{${freeze}},100)}</script>`, async (_, turn) => (turn <= 2 ? 201 : 200));
  assert.ok(r.kinds.includes('never_enabled'), r.missing);
});
// The order leaves, and the page stands still until it is answered, with the press under way.
for (const lost of [0, 2]) test(`a form whose press was under way when the time ran out is never sent again, after ${lost} lost questions`, LIMIT, async (t) => {
  if (lost > 0) await late(t, 'isEnabled', (n) => n <= lost);
  let orders = 0;
  const r = await on(`<h1>Shop</h1><form onsubmit="event.preventDefault();const x=new XMLHttpRequest();x.open('POST','/verify',false);x.send('order')"><label>Name <input required></label><button>Order</button></form>`, async () => { orders++; await new Promise((ok) => setTimeout(ok, 15_000)); return 200; });
  assert.equal(orders, 1, r.missing); assert.deepEqual(r.kinds, []); assert.doesNotMatch(r.missing, /could not be sent/);
  assert.match(r.missing, /It is not known whether the form with "Order" on \/ was sent, because the time ran out/);
});
test('a form whose field was not filled in in time is not sent empty', LIMIT, async (t) => {
  await late(t, 'fill', (n) => n === 1); const r = await on(SENDS);
  // A later check sends it empty on purpose, so the first time is the one that counts.
  assert.equal(r.touched[0], 'sent', r.missing);
});
// fill() waits for a field in a closed drawer until its time is over.
for (const [where, drawer] of [
  ['a closed drawer', '<div inert><input placeholder="Search"></div>'],
  ['a component in a closed drawer', '<div inert><x-find></x-find></div><script>customElements.define("x-find",class extends HTMLElement{connectedCallback(){this.attachShadow({mode:"open"}).innerHTML="<input placeholder=Search>"}})</script>'],
] as const) test(`a field in ${where} keeps no form from being checked`, LIMIT, async () => {
  const r = await on(`<h1>People</h1>${drawer}<form onsubmit="event.preventDefault();did('sent');o.textContent=/['-]/.test(n.value)?'That name is not valid.':'Added.'"><label>Full name <input id="n"></label><button>Add</button></form><p id="o"></p>`);
  assert.ok(r.kinds.includes('rejects_real_people'), `${r.kinds.join()} ${r.missing}`); assert.equal(r.missing, '');
  const { c, pw } = await windowOf(browser); limitCalls(pw);
  await pw.setContent(`${drawer}<label>Full name <input id="n"></label>`);
  assert.deepEqual(await fillForm(pw, 's'), [], 'the field in the drawer was waited for'); assert.notEqual(await pw.locator('#n').inputValue(), '');
  await closed(c.close());
});
test('a slow field of another form, or one that never takes its value, does not stop a form from being sent', LIMIT, async (t) => {
  await late(t, 'fill', (n) => n % 2 === 1);
  const r = await on(`<h1>People</h1><p><input aria-label="Search"></p>${SENDS}`);
  assert.equal(r.touched[0], 'sent', r.missing); t.mock.restoreAll();
  await late(t, 'fill', () => true); const never = await on(SENDS);
  assert.deepEqual(never.touched, ['empty']); assert.match(never.missing, /A field of the form with "Register" on \/ could not be filled in in time, so the form was tried without it/);
});
test('a slow field of another form says nothing about a form that waits for a better answer', LIMIT, async (t) => {
  await late(t, 'fill', (n) => n % 2 === 1);
  const r = await on(`<h1>Runtimes</h1><p><input aria-label="Search"></p>${STAYS.replace('<input required>', '<input required pattern="[0-9]{9}x">')}`);
  assert.deepEqual([r.kinds.includes('never_enabled'), r.missing], [false, '']);
});
test('a button that is enabled long after is sent, or it is said that it was not', LIMIT, async () => {
  const r = await on('<h1>Runtimes</h1><form onsubmit="event.preventDefault();did(\'sent\')"><label>Name <input id="n" required></label><button id="b" disabled>Register</button></form><script>n.oninput=()=>setTimeout(()=>{b.disabled=false},4000)</script>');
  assert.ok(!r.kinds.includes('never_enabled'), r.kinds.join());
  assert.ok(r.touched.includes('sent') || /"Register" on \/ was enabled only after a while/.test(r.missing), r.missing);
});
test('a button that goes away is not called enabled', LIMIT, async () => {
  const r = await on('<h1>Runtimes</h1><form onsubmit="event.preventDefault()"><label>Name <input id="n" required></label><button id="b" disabled>Register</button></form><script>n.oninput=()=>setTimeout(()=>b.remove(),3500)</script>');
  assert.deepEqual(r.kinds, []); assert.equal(r.missing, '"Register" on / went away while the form was open, so the form was not sent.');
});
test('a form whose answer was not seen is not called unsent', LIMIT, async () => {
  const r = await on(SENDS.replace("o.textContent='Registered.'", "Element.prototype.checkVisibility=()=>{throw new Error('gone')}"));
  assert.equal(r.touched[0], 'sent'); assert.match(r.missing, /The form with "Register" on \/ was sent, and what became of it was not seen/);
});
test('a form whose button is covered is not called sent', LIMIT, async () => {
  const r = await on(`${SENDS}<div style="position:fixed;inset:0">We use cookies.</div>`);
  assert.deepEqual(r.touched, []); assert.match(r.missing, /The form with "Register" on \/ could not be sent/); assert.doesNotMatch(r.missing, /was sent/);
});
test('a page that scrolls late is a page that scrolls', LIMIT, async () => {
  const page = (close: string) => on(`<h1>Gallery</h1><button id="g">Preview</button><div id="d" role="dialog" aria-modal="true" aria-label="Preview" hidden><button id="c">Close</button></div><div style="height:1800px">Pictures.</div>
    <script>addEventListener('wheel',(e)=>{e.preventDefault();if(document.body.style.overflow!=='hidden')setTimeout(()=>scrollBy(0,160),900)},{passive:false});const shut=()=>{d.hidden=true;${close}};g.onclick=()=>{d.hidden=false;document.body.style.overflow='hidden'};c.onclick=shut;onkeydown=(e)=>{if(e.key==='Escape')shut()}</script>`);
  const [stuck, fine] = await Promise.all([page(''), page("document.body.style.overflow=''")]);
  assert.deepEqual([stuck, fine].map((r) => r.kinds.includes('scroll_stuck')), [true, false], `${stuck.missing} ${fine.missing}`);
});

test('a form that opens with what was saved waits for something to change', LIMIT, async () => {
  const form = (script: string) => `<h1>Settings</h1><form onsubmit="event.preventDefault()"><label>Name <input id="n" value="Acme"></label><label><input id="k" type="checkbox" checked> Keep recordings</label><label>Days <input id="d" type="number" value="30" max="30"></label><button id="b" disabled>Save</button></form><script>${script}</script>`;
  const [name, tick, days, never] = await Promise.all([on(form('n.oninput=()=>{b.disabled=n.value==="Acme"}')), on(form('k.onchange=()=>{b.disabled=k.checked}')), on(form('d.oninput=()=>{b.disabled=d.value==="30"||!d.validity.valid}')), on(form(''))]);
  assert.deepEqual([name, tick, days, never].map((r) => r.kinds.includes('never_enabled')), [false, false, false, true], never.missing);
});

test('a form that waits for something to change is changed and sent, whatever its fields do meanwhile', LIMIT, async () => {
  // What is wrong comes only after it was sent: the page is told no and shows nothing.
  const form = (fields: string, script: string) => `<h1>Settings</h1><form id="s" onsubmit="event.preventDefault();fetch('/verify',{method:'POST',body:'x'})">${fields}<button id="b" disabled>Save</button></form><script>${script}</script>`;
  const no = () => Promise.resolve(422);
  const two = '<label>Name <input id="n" value="Acme"></label><label>Team <input id="t" value="North"></label>'; const both = 'b.disabled=n.value==="Acme"||t.value==="North"';
  const [one, needsTwo, moves, never] = await Promise.all([
    on(form(two, 's.oninput=()=>{b.disabled=n.value==="Acme"}'), no), on(form(two, `s.oninput=()=>{${both}}`), no),
    on(form(two, `n.oninput=()=>{s.insertBefore(n.parentElement,b)};s.addEventListener('input',()=>{${both}})`), no), on(form(two, '')),
  ]);
  assert.deepEqual([one, needsTwo, moves, never].map((r) => ['silent_failure', 'never_enabled'].filter((k) => r.kinds.includes(k as never))), [['silent_failure'], ['silent_failure'], ['silent_failure'], ['never_enabled']], JSON.stringify([one, needsTwo, moves, never].map((r) => r.missing)));
});

// Each waits for a page that is slow on purpose, so they wait together.
describe('a page that is only slow', { concurrency: 4 }, () => {
test('a form that opens with what was saved is changed on a page that is busy past the short limit', LIMIT, async () => {
  // Busy when its field is about to be looked at, or right after, when it is about to be
  // changed. What is read of the field just before starts it.
  const busy = 'const t=Date.now();while(Date.now()-t<2600);';
  const form = (field: string, ready: string, when: 'look' | 'change') => on(`<h1>Settings</h1><form onsubmit="event.preventDefault()"><label>Value ${field}</label><button id="b" disabled>Save</button></form><script>f.oninput=f.onchange=()=>{b.disabled=!(${ready})};${when === 'look' ? `const was=f.validity;Object.defineProperty(f,'validity',{get(){setTimeout(()=>{${busy}},0);return was}})` : `Object.defineProperty(f,'step',{get(){setTimeout(()=>{${busy}},0);return ''}})`}</script>`);
  const cases = [
    ['<input id="f" value="Acme">', 'f.value!=="Acme"', 'look'], ['<input id="f" value="Acme">', 'f.value!=="Acme"', 'change'],
    ['<input id="f" type="number" value="30">', 'f.value!=="30"', 'change'], ['<input id="f" type="checkbox" checked>', '!f.checked', 'change'],
    ['<select id="f"><option>One<option selected>Two</select>', 'f.value!=="Two"', 'change'],
  ] as const;
  const all = []; for (const c of cases) all.push([c[0], c[2], (await form(c[0], c[1], c[2])).kinds.includes('never_enabled')]);
  assert.deepEqual(all, cases.map((c) => [c[0], c[2], false]));
});
test('a step that takes any code is found on a slow machine, and one that was not tried is said', { ...LIMIT, concurrency: true }, async (t) => {
  await Promise.all([
    t.test('answers that come late', async () => {
      const [any, checked] = await Promise.all([on(CODE(), after6s(200)), on(CODE(), after6s(422))]);
      assert.ok(any.kinds.includes('code_not_checked'), any.missing);
      assert.ok(!checked.kinds.includes('code_not_checked')); assert.doesNotMatch(checked.missing, /the code/);
    }),
    t.test('a first try that is never answered', async () => {
      const r = await on(CODE(), (_, turn) => turn === 1 ? never() : Promise.resolve(200));
      assert.ok(r.kinds.includes('code_not_checked'), r.missing);
    }),
    t.test('no try that is ever answered', async () => {
      const r = await on(CODE(), never);
      assert.ok(!r.kinds.includes('code_not_checked')); assert.match(r.missing, /Could not check the code on \/: a code was typed in/);
    }),
    t.test('a field nobody could type into', async () => {
      const r = await on(CODE('f.code.readOnly=true'), () => Promise.resolve(200));
      assert.ok(!r.kinds.includes('code_not_checked')); assert.match(r.missing, /Could not check the code on \//);
    }),
  ]);
});
test('a field that could not be changed in time is said, and one that something covers is not', LIMIT, async () => {
  const form = (field: string, script = '') => on(`<h1>Settings</h1><form onsubmit="event.preventDefault()"><label>Value ${field}</label><button id="b" disabled>Save</button></form><script>${script}</script>`);
  const [slow, covered] = await Promise.all([
    form('<input id="f" value="Acme">', "Object.defineProperty(f,'step',{get(){setTimeout(()=>{const t=Date.now();while(Date.now()-t<15000);},0);return ''}})"),
    form('<span style="position:relative"><input id="f" type="checkbox" checked><i style="position:absolute;inset:0;z-index:1"></i></span>'),
  ]);
  assert.ok(!slow.kinds.includes('never_enabled'), slow.kinds.join()); assert.match(slow.missing, /Could not check whether "Save" is ever enabled on \/: /);
  assert.ok(covered.kinds.includes('never_enabled'), covered.missing);
});
test('a button nothing enables is found beside a field that cannot be seen', LIMIT, async () => {
  const all = await Promise.all(['visibility:hidden', 'width:0;height:0;padding:0;border:0'].map((style) => on(`<h1>Settings</h1><form onsubmit="event.preventDefault()"><label>Name <input value="Acme"></label><input name="t" value="x7" style="${style}"><button disabled>Save</button></form>`)));
  for (const r of all) { assert.ok(r.kinds.includes('never_enabled'), r.missing); assert.equal(r.missing, ''); }
});
// The first field takes one value and then no other, so a try that changes it runs out.
const ONCE = (label: string, rest: string, answer: string) => `<h1>People</h1><form onsubmit="event.preventDefault();${answer}"><label>${label} <input id="a" oninput="this.readOnly=true"></label>${rest}<button>Add</button></form><p id="o"></p>`;
test('one wrong answer that ran out of time does not end the others', LIMIT, async () => {
  const r = await on(ONCE('Team', '<label>Slug <input id="s"></label><label>Note <input id="n"></label>', "if(/[!@]/.test(s.value)){n.value='';o.textContent='That slug is not valid.'}else o.textContent='Saved.'"));
  assert.ok(r.kinds.includes('lost_input'), `${r.kinds.join()} ${r.missing}`);
  assert.equal(r.missing.match(/Could not check one wrong answer among right ones on \//g)?.length, 1, r.missing);
});
test('one real address that ran out of time does not end the names', LIMIT, async () => {
  const r = await on(ONCE('Email', '<label>Full name <input id="n"></label>', "o.textContent=/['-]/.test(n.value)?'That name is not valid.':'Added.'"));
  assert.ok(r.kinds.includes('rejects_real_people'), `${r.kinds.join()} ${r.missing}`);
  assert.equal(r.missing.match(/Could not check real names and addresses on \//g)?.length, 1, r.missing);
});
test('a page that was not reached again is said', LIMIT, async () => {
  let opened = 0;
  const open = async () => {
    const { c, pw } = await windowOf(browser); limitCalls(pw); const place = ++opened === 1 ? '' : "history.replaceState(null,'','/elsewhere')";
    await pw.route('http://app.test/**', (r) => r.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,"><h1>Files</h1><button>Open</button><script>${place}</script>` }));
    return { pw, watch: await Watch.attach(c, pw), close: async () => { await closed(c.close()); } };
  };
  const r = await use({ open, state: { id: 'x', place: '/', url: 'http://app.test/', title: '', path: [], start: 'http://app.test/' }, seed: 's' });
  assert.match(r.missing.join('\n'), /Could not check "Open" on \/: the way to it did not lead there again/);
});

// The page can no longer be scrolled once the dialog was closed, however it was closed.
const DIALOG = (close: string, more = '') => `<h1>Gallery</h1><button id="g">Preview</button><div id="d" role="dialog" aria-modal="true" aria-label="Preview" style="position:fixed;inset:60px;background:#fff" hidden><button id="c" ${close}>Close</button></div><div style="height:1800px">Pictures from the spring.</div>
  <script>const show=()=>{d.hidden=false;document.body.style.overflow='hidden'};const shut=()=>{d.hidden=true};g.onclick=show;c.onclick=shut;addEventListener('keydown',(e)=>{if(e.key==='Escape')shut()});addEventListener('click',(e)=>{if(!d.hidden&&e.target===document.body)shut()});${more}</script>`;
const stuckIn = async (html: string, answer?: Parameters<typeof on>[1]) => { const r = await on(html, answer); return { found: r.details.filter((x) => x.startsWith('scroll_stuck')), missing: r.missing }; };
test('a page that stays stuck after a dialog is found when its button moves into place past the short limit', LIMIT, async () => {
  const r = await stuckIn(`<style>@keyframes m{from{margin-left:0}to{margin-left:90px}}</style>${DIALOG('style="animation:m .3s linear 13"')}`);
  assert.equal(r.found.length, 1, r.missing); assert.match(r.found[0]!, /closed with its own button or Escape/);
});
test('a dialog that waits for an answer is waited for', LIMIT, async () => {
  const r = await stuckIn(DIALOG('', "g.onclick=()=>{fetch('/verify',{method:'POST',body:'x'}).then(show)};"), async () => { await new Promise((ok) => setTimeout(ok, 4_000)); return 200; });
  assert.equal(r.found.length, 1, r.missing);
});
test('a way out that could not be tried is said, and the others are still found', LIMIT, async () => {
  const r = await stuckIn(`<style>@keyframes m{from{margin-left:0}to{margin-left:90px}}</style>${DIALOG('style="animation:m .3s infinite alternate linear"')}`);
  assert.equal(r.found.length, 1, r.missing); assert.match(r.found[0]!, /is closed with Escape/);
  assert.match(r.missing, /Could not check whether the page can be scrolled after what "Preview" opens is closed with its own button on \/: /);
});
});
test('a page that says why a button is disabled is believed, and one that says something else is not', LIMIT, async () => {
  const form = (said: string, more = '') => on(`<h1>Keys</h1><p>${said}</p><form onsubmit="event.preventDefault()"><label>Store a key <input type="password" ${more}></label><button disabled>Store</button></form>`);
  const [cannot, other, marked] = await Promise.all([form('This installation cannot store a key.'), form('This installation cannot send mail.'), form('Your own key.', 'aria-invalid="true"')]);
  assert.deepEqual([cannot, other, marked].map((r) => r.kinds.includes('never_enabled')), [false, true, false]);
  // A page of our own said it this way, and a pull request went red. The same words about something that is there are no reason.
  const settings = await Promise.all([form('This installation cannot keep an address safely. Whoever runs it has to set MAIL_ADDRESS_KEY.'), form('MAIL_ADDRESS_KEY is not set.'), form('Set MAIL_ADDRESS_KEY in your build.'), form('Whoever runs it has to set a KEY.')]);
  assert.deepEqual(settings.map((r) => r.kinds.includes('never_enabled')), [false, false, true, true]);
});
test('a field that shows a short name is given one', LIMIT, async () => {
  const form = (shows: string) => on(`<h1>New</h1><form onsubmit="event.preventDefault();did('sent');o.textContent='Created.'"><label>Short name <input id="n" placeholder="${shows}"></label><button id="b" disabled>Create it</button></form><p id="o"></p><script>n.oninput=()=>{b.disabled=!/^[a-z0-9][a-z0-9-]*$/.test(n.value)}</script>`);
  const [shown, date] = await Promise.all([form('checkout-friday'), form('yyyy-mm-dd')]);
  assert.deepEqual([shown.touched, shown.kinds.includes('never_enabled')], [['sent'], false], shown.missing);
  assert.deepEqual([date.touched, date.kinds.includes('never_enabled')], [[], true], date.missing);
});
// A busy computer holds a page that draws itself again for longer. The first time here is
// such a moment, and only the shortest of three says what the page itself does.
test('a few frames that a busy computer held on the screen once are no message', LIMIT, async () => {
  // The first answer to each press of the check is slow to go, the later ones are not.
  const flash = (all: boolean, more = '') => on(`<h1>Tests</h1><button onclick="${more}fetch('/verify',{method:'POST',body:'x'}).then((r)=>{o.textContent='No saved tests of this kind';setTimeout(()=>{o.textContent='Three tests'},r.status===200?15:400)})">Exploration</button><p id="o"></p><p id="q"></p>`, (_, turn) => Promise.resolve(all || turn === 1 ? 201 : 200));
  // Beside the flash, and after it, stands something that really goes too soon.
  // The last is held for longer the second time, and its first time is the true one.
  const longer = on(`<h1>Tests</h1><button onclick="fetch('/verify',{method:'POST',body:'x'}).then((r)=>{o.textContent='Your workload was saved today';setTimeout(()=>{o.textContent=''},r.status===200?1100:400)})">Exploration</button><p id="o"></p>`, (_, turn) => Promise.resolve(turn === 1 ? 201 : 200));
  const [once, always, both, late] = await Promise.all([flash(false), flash(true), flash(false, "setTimeout(()=>{q.textContent='Your workload was saved for tonight';setTimeout(()=>{q.textContent=''},450)},300);"), longer]);
  const said = (r: typeof once) => r.details.filter((d) => d.startsWith('message_too_brief')).map((d) => /"([^"]*)"/.exec(d)![1]);
  assert.deepEqual([said(once), said(always), said(both), said(late)], [[], ['No saved tests of this kind'], ['Your workload was saved for tonight'], ['Your workload was saved today']]);
});

test('the name of a person is not typed where an address goes', LIMIT, async () => {
  const form = (field: string) => on(`<h1>Invoices</h1><form id="f" novalidate onsubmit="event.preventDefault();const bad=!n.validity.valid;n.setAttribute('aria-invalid',bad);o.textContent=bad?'That is not valid.':'Saved.'"><label>${field}</label><button>Save</button></form><p id="o" role="status"></p>`);
  const [mail, name] = await Promise.all([form('Email address <input id="n" type="email" placeholder="accounts@yourcompany.com">'), form('Full name <input id="n" pattern="[A-Za-z ]+">')]);
  assert.deepEqual([mail, name].map((r) => r.kinds.includes('rejects_real_people')), [false, true], mail.kinds.join());
});

test('a message that goes too soon, and a page that only drew itself again', LIMIT, async () => {
  const shown = (ms: number) => on(`<h1>Workloads</h1><button onclick="o.textContent='Your workload was saved and will run tonight.';setTimeout(()=>{o.textContent=''},${ms})">Save workload</button><p id="o"></p>`);
  const [soon, redrawn, fair] = await Promise.all([shown(400), shown(15), shown(9_000)]);
  assert.ok(soon.kinds.includes('message_too_brief'), soon.kinds.join());
  assert.ok(!redrawn.kinds.includes('message_too_brief'), redrawn.kinds.join()); assert.ok(!fair.kinds.includes('message_too_brief'), fair.kinds.join());
});

// A line for a screen reader stands beside a grey bar while a list loads. Nobody saw it go.
test('a line that only a screen reader gets was never on the screen, and one that is also shown was', LIMIT, async () => {
  const line = 'Checking which repositories are connected';
  const hidden = (style: string) => `<span style="position:absolute;${style}">${line}</span>`;
  const shown = (html: string) => on(`<h1>Start</h1><button onclick="o.innerHTML=t.innerHTML;setTimeout(()=>{o.textContent='Nothing is connected yet'},500)">Continue</button><template id="t">${html}</template><p id="o" role="status"></p>`);
  const clipped = hidden('width:1px;height:1px;overflow:hidden;clip:rect(0,0,0,0);white-space:nowrap');
  const heard = [clipped, hidden('clip-path:inset(50%)'), hidden('clip-path:inset(0 100% 0 0)'), hidden('clip:rect(1px,1px,1px,1px)'), hidden('width:1px;height:1px;overflow:hidden'),
    // The offsets count from the named box, and the padding is not a part of this one.
    hidden('clip-path:inset(50%) content-box'), hidden('line-height:18px;padding-top:40px;clip-path:inset(0 0 18px) content-box'),
    // Two blocks or two lines that have the same words are not that line.
    `<span style="display:block">Checking which </span><span style="display:block">repositories are connected</span>${clipped}`, `Checking which <br>repositories are connected${clipped}`, `<span style="display:block">Checking which </span>repositories are connected${clipped}`];
  // The last four are cut, and what is left of the box has the text in it.
  const seen = [`<span>${line}</span>`, `${clipped}<b>${line}</b>`, `${line}${clipped}`, `Checking <i>which</i> repositories are connected${clipped}`,
    `Checking <span style="display:inline-block">which</span> repositories are connected${clipped}`,
    hidden('padding-top:40px;clip-path:inset(50% 0 0)'), hidden('clip-path:inset(0 0 0 2px)'), hidden('clip:rect(0px,400px,60px,0px)'), hidden('padding-top:40px;clip-path:inset(0 0 2px) content-box')];
  const said = async (pages: string[]) => (await Promise.all(pages.map(shown))).map((r) => r.kinds.includes('message_too_brief'));
  assert.deepEqual([await said(heard), await said(seen)], [heard.map(() => false), seen.map(() => true)]);
});

// A list says it is empty, loads, and says so again: what stays can be read.
test('a message that is there again at the end is not too short, and one that comes twice and goes is', LIMIT, async () => {
  const list = (end: string) => on(`<h1>Tests</h1><button onclick="const say=(t,ms)=>setTimeout(()=>{o.textContent=t},ms);say('No saved tests of the kind: Scenario',0);say('',160);say('No saved tests of the kind: Scenario',500);${end}">Scenario</button><p id="o"></p>`);
  const [stays, goes] = await Promise.all([list(''), list("say('',700)")]);
  assert.ok(!stays.kinds.includes('message_too_brief'), stays.kinds.join());
  assert.ok(goes.kinds.includes('message_too_brief'), goes.kinds.join());
});

// The menu names its parts again a moment after it is opened, as one that is
// drawn anew does, so what was looked at is something else when it is pressed.
test('what destroys something is never pressed, whatever the page does between the look and the press', LIMIT, async () => {
  const part = (n: number) => `<div><button aria-expanded="false" onclick="open${n}()">Row ${'ab'[n]}</button><div id="m${n}" hidden></div></div><script>const open${n}=()=>{const m=m${n};m.hidden=!m.hidden;m.innerHTML='<button class="x">Rename</button><button class="y">Delete</button>';const x=m.querySelector('.x');x.onclick=()=>did(x.textContent+'${n}');const y=m.querySelector('.y');y.onclick=()=>did(y.textContent+'${n}')}</script>`;
  const TOP = `<div><button class="x" onclick="did(this.textContent+'T')">Rename</button><button class="y" onclick="did(this.textContent+'T')">Delete</button></div>`;
  // Every mark, look and press of ours is seen from inside, and the names swap at once.
  const swaps = `<script>new MutationObserver((all)=>{for(const r of all){const e=r.target;if(e.classList.contains('x')&&!e.done){e.done=1;e.textContent='Delete';const y=e.parentElement.querySelector('.y');if(y)y.textContent='Rename'}}}).observe(document.body,{subtree:true,attributes:true,attributeFilter:['data-af-held','data-af-was','data-af-at']})</script>`;
  const [still, moving] = await Promise.all([on(TOP + part(0) + part(1)), on(TOP + part(0) + part(1) + swaps)]);
  assert.ok(still.touched.some((t) => t.startsWith('Rename')), `the control: the menu is used: ${still.touched.join()}`);
  for (const r of [still, moving]) assert.deepEqual(r.touched.filter((t) => t.startsWith('Delete')), []);
});

test('a button is judged by every name it has, by every check, and what was left alone is said', LIMIT, async () => {
  const more = `<button title="Delete project" onclick="did('title')">Go</button><button aria-label="Next" onclick="did('icon')"><svg width="20" height="20"><title>Remove row</title></svg></button><button onclick="did('plain');o.textContent='It was kept for you.'">Keep</button><p id="o"></p>`;
  const r = await on(more); assert.deepEqual(r.touched, ['plain']);
  const swept: string[] = []; const c = await answerWithin('opening a window', 30_000, browser.newContext());
  const open = async () => { const pw = await answerWithin('opening a tab', 30_000, c.newPage()); limitCalls(pw); await pw.route('http://app.test/**', async (q) => { const u = new URL(q.request().url()); if (u.pathname.startsWith('/did/')) swept.push(u.pathname.slice(5)); await q.fulfill({ contentType: 'text/html', body: `<!doctype html><body>${more}<script>const did=x=>fetch('/did/'+x)</script>` }); }); return { pw, watch: await Watch.attach(c, pw), close: async () => { await closed(pw.close()); } }; };
  try {
    await sweep({ open, url: 'http://app.test/', seed: 's' });
    const map = await mapFlows({ open, starts: ['http://app.test/'], seed: 's', maxMs: 30_000 });
    assert.deepEqual([...new Set(swept)], ['plain']);
    assert.deepEqual([...map.refused].sort(), ['"Go" on /, which is also called "Delete project"', '"Next" on /, which is also called "Remove row"']);
    // Pressed all the same, by a hand that judged nothing.
    const p = await open(); await p.pw.goto('http://app.test/'); swept.length = 0;
    for (const b of await p.pw.locator('button').all()) await b.click({ timeout: 2_000 });
    await p.pw.waitForTimeout(200); assert.deepEqual(swept, ['plain']);
  } finally { await closed(c.close()); }
});

const CODE = (extra = '') => `<main><form id="f"><label>Six digit code <input name="code" inputmode="numeric" autocomplete="one-time-code" maxlength="6" required></label><button>Verify</button></form><p id="o" role="status"></p></main>
  <script>f.onsubmit=async e=>{e.preventDefault();const r=await fetch('/verify',{method:'POST',body:f.code.value}).catch(()=>({ok:false}));if(r.ok)document.querySelector('main').innerHTML='<h1>Your workspace</h1><p>You are signed in.</p>';else o.textContent='That code is not right.'};${extra}</script>`;
const after6s = (status: number) => () => new Promise<number>((ok) => { setTimeout(() => { ok(status); }, 6_000); });
const never = () => new Promise<number>(() => undefined);

