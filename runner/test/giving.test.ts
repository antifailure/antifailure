// Every way a workflow gives something to a page, against every kind of page it can meet,
// with an ordinary value and with one of the person it signs in as.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, readdirSync } from 'node:fs';
import { chromium, type Browser, type Frame, type Page } from 'playwright';
import { Barriers, CannotUse } from '../src/barriers.ts';
import { Giver, mayGive, personal, type Handle } from '../src/giving.ts';
import { FIELDS, serve } from './fixtures/controls/server.ts';

const SECRET = 'Harbour-lights-7';
const EMAIL = 'af@example.test';
let site: Awaited<ReturnType<typeof serve>>;
let browser: Browser;
let pay = '';
let bank = '';
before(async () => {
  site = await serve();
  const port = new URL(site.url).port;
  pay = `http://pay.example:${port}`;
  bank = `http://bank.example:${port}`;
  browser = await chromium.launch({ headless: true, args: ['--host-resolver-rules=MAP *.example 127.0.0.1'] });
});
after(async () => { await browser.close(); await site.close(); });

async function open(): Promise<{ page: Page; giver: Giver; barriers: Barriers }> {
  const context = await browser.newContext();
  const page = await context.newPage();
  const barriers = new Barriers(context, page);
  const giver = new Giver(barriers, {
    own: (u) => u.startsWith(site.url), allowed: (u) => u.startsWith(pay), person: () => [SECRET, EMAIL],
  });
  giver.watch(page);
  await giver.ready(page);
  await page.goto(`${site.url}/off`);
  return { page, giver, barriers };
}

/** frame puts a frame in a page and gives it back once it has its fields. */
async function frame(inside: Page | Frame, set: Record<string, string>): Promise<Frame> {
  const holder = (await inside.evaluateHandle(([set, html]) => {
    const f = document.createElement('iframe');
    for (const [k, v] of Object.entries(set)) f.setAttribute(k, v === 'blob:' ? URL.createObjectURL(new Blob([html], { type: 'text/html' })) : v);
    document.body.append(f);
    if (!set['src'] && !set['srcdoc']) f.contentDocument!.write(html);
    return f;
  }, [set, FIELDS] as const)).asElement()!;
  const made = (await holder.contentFrame())!;
  await made.waitForSelector('#picture');
  return made;
}

const LIE = '<script>Object.defineProperty(self, "origin", { get: () => parent.location.ancestorOrigins[0] })</script>';
const inTheBank = async (page: Page, set: Record<string, string>) => frame(await frame(page, { src: `${bank}/fields` }), set);

type Whose = 'own' | 'allowed' | 'foreign';
const PLACES: readonly [string, Whose, (page: Page) => Promise<Frame>][] = [
  ['a frame of the application', 'own', (p) => frame(p, { src: '/fields' })],
  ['a srcdoc frame of the application', 'own', (p) => frame(p, { srcdoc: FIELDS })],
  ['a frame the application wrote', 'own', (p) => frame(p, {})],
  ['a blob: frame of the application', 'own', (p) => frame(p, { src: 'blob:' })],
  ['an allowed frame', 'allowed', (p) => frame(p, { src: `${pay}/fields` })],
  ['a srcdoc frame in an allowed one', 'allowed', async (p) => frame(await frame(p, { src: `${pay}/fields` }), { srcdoc: FIELDS })],
  ['a foreign frame', 'foreign', (p) => frame(p, { src: `${bank}/fields` })],
  ['a srcdoc frame in a foreign one', 'foreign', (p) => inTheBank(p, { srcdoc: FIELDS })],
  ['one there that lies about its origin', 'foreign', (p) => inTheBank(p, { srcdoc: LIE + FIELDS })],
  ['a blob: frame in a foreign one', 'foreign', (p) => inTheBank(p, { src: 'blob:' })],
  ['a frame of the application in a foreign one', 'own', (p) => inTheBank(p, { src: `${site.url}/fields` })],
  ['a data: frame', 'foreign', (p) => frame(p, { src: `data:text/html,${encodeURIComponent(FIELDS)}` })],
  ['a sandboxed frame of the application', 'foreign', (p) => frame(p, { src: '/fields', sandbox: 'allow-scripts' })],
  ['a sandboxed srcdoc frame', 'foreign', (p) => frame(p, { srcdoc: FIELDS, sandbox: 'allow-scripts' })],
];

const at = async (f: Frame, id: string) => (await f.$(`#${id}`)) as Handle;
const value = (f: Frame, id: string) => f.$eval(`#${id}`, (e) => (e as HTMLInputElement).value);
const file = (text: string) => ({ name: 'a.txt', mimeType: 'text/plain', generic: false, buffer: Buffer.from(text) });
const given = (f: Frame) => f.$eval('#picture', (e) => (e as HTMLInputElement).files!.length > 0);

/** WAYS gives a value and says whether it arrived. */
const WAYS: readonly [string, 'ordinary' | 'personal', (g: Giver, f: Frame, page: Page) => Promise<void>, (f: Frame) => Promise<boolean>][] = [
  ['type text', 'ordinary', async (g, f) => g.fill(await at(f, 'note'), 'Note', 'hello'), async (f) => await value(f, 'note') !== ''],
  ['type into a password field', 'personal', async (g, f) => g.fill(await at(f, 'password'), 'Password', 'x'), async (f) => await value(f, 'password') !== ''],
  ['type a password into another field', 'personal', async (g, f) => g.fill(await at(f, 'note'), 'Note', `It is ${SECRET}`), async (f) => await value(f, 'note') !== ''],
  ['choose', 'ordinary', async (g, f) => g.choose(await at(f, 'size'), 'Size', 'L'), async (f) => await value(f, 'size') === 'L'],
  ['choose an address', 'personal', async (g, f) => g.choose(await at(f, 'mail'), 'Reply to', EMAIL), async (f) => await value(f, 'mail') === EMAIL],
  ['tick', 'ordinary', async (g, f) => { const a = await at(f, 'agree'); await g.tick(a, 'Agree', () => a.check()); }, (f) => f.$eval('#agree', (e) => (e as HTMLInputElement).checked)],
  ['attach', 'ordinary', async (g, f) => g.attach(await at(f, 'picture'), 'Picture', file('a')), given],
  ['attach a file about the person', 'personal', async (g, f) => g.attach(await at(f, 'picture'), 'Picture', file(`email\n${EMAIL}`)), given],
  ['answer a file picker', 'ordinary', async (g, f, page) => {
    const [chooser] = await Promise.all([page.waitForEvent('filechooser'), f.click('#picture')]);
    await g.attach(chooser.element() as Handle, 'Picture', file('a'), chooser);
  }, given],
  ['press a key', 'ordinary', async (g, f, page) => { await f.focus('#note'); await g.key(page, 'a'); }, async (f) => await value(f, 'note') === 'a'],
];

for (const [where, whose, make] of PLACES) {
  test(`${where} is ${whose}, for every way of giving it something`, async () => {
    const { page, giver } = await open();
    try {
      const f = await make(page);
      assert.equal((await giver.site(f)).whose, whose);
      for (const [way, what, give, arrived] of WAYS) {
        await f.evaluate(() => { for (const e of document.querySelectorAll('input, select')) { const i = e as HTMLInputElement; if (i.type === 'checkbox') i.checked = false; else if (e.matches('select')) (e as HTMLSelectElement).selectedIndex = 0; else i.value = ''; } });
        const may = whose === 'own' || (whose === 'allowed' && what === 'ordinary');
        const said = await give(giver, f, page).then(() => undefined, (err: unknown) => err);
        assert.equal(await arrived(f), may, `${way}: ${String(said)}`);
        if (!may) assert.ok(said instanceof CannotUse, `${way}: ${String(said)}`);
      }
    } finally { await page.context().close(); }
  });
}

const ASKS: readonly [string, 'ordinary' | 'personal', string, string][] = [
  ['confirm', 'ordinary', 'Go on?', ''], ['prompt', 'ordinary', 'Name the project', 'Harbour'],
  ['prompt', 'personal', 'Your password', 'x'], ['prompt', 'personal', 'What is it?', SECRET],
];

test('a dialog is answered by whose page it is on', async () => {
  const pages: readonly [string, Whose][] = [
    [`${site.url}/fields`, 'own'], [`${pay}/fields`, 'allowed'], [`${bank}/fields`, 'foreign'], ['data:text/html,<p>x</p>', 'foreign'], ['about:blank', 'foreign'],
  ];
  for (const [address, whose] of pages) {
    const { page, giver, barriers } = await open();
    await page.goto(address);
    await asked(page.mainFrame(), giver, barriers, address, whose);
    await page.context().close();
  }
});

test('a dialog of a frame is answered by whose frame it is, though it looks like the page asked', async () => {
  for (const [where, whose, make] of PLACES) {
    const { page, giver, barriers } = await open();
    const f = await make(page);
    // One that nobody looked at yet gets nothing.
    await asked(f, giver, barriers, `${where}, not looked at`, 'foreign');
    for (const each of page.frames()) await giver.site(each);
    await asked(f, giver, barriers, where, whose);
    await page.context().close();
  }
});

async function asked(f: Frame, giver: Giver, barriers: Barriers, where: string, whose: Whose): Promise<void> {
  for (const [type, what, message, text] of ASKS) {
    barriers.answerWith((d, q) => giver.answer(d, q, async () => ({ accept: true, text })), async () => undefined);
    const got = await f.evaluate(([type, message]) => (type === 'confirm' ? confirm(message) : prompt(message)), [type, message] as const);
    const may = whose === 'own' || (whose === 'allowed' && what === 'ordinary');
    assert.equal(got, may ? (type === 'confirm' ? true : text) : type === 'confirm' ? false : null, `${type} "${message}" on ${where}`);
  }
}

test('of many tabs three are named', async () => {
  const { page, barriers } = await open();
  barriers.began('press');
  const all = new Promise<void>((done) => { let n = 0; page.context().on('page', () => { if (++n === 5) done(); }); });
  await page.evaluate(() => { for (let i = 0; i < 5; i++) window.open(`/said?text=${i}`, `t${i}`); });
  await all;
  assert.equal((await barriers.standing()).filter((b) => b.what.startsWith('the new tab at')).length, 3);
  await page.context().close();
});

test('what a field asks for is told by its name and its type', () => {
  for (const name of ['Email', 'E-mail address', 'Password', 'User name', 'One-time code', 'Verification code', 'Phone', 'Your name', 'Name']) assert.ok(personal(name), name);
  for (const name of ['Card number', 'Name on card', 'Cardholder name', 'Card verification code', 'CVC', 'ZIP', 'Message', 'Project name', 'Discount code']) assert.ok(!personal(name), name);
  assert.ok(personal('Contact', 'email'));
  assert.ok(!personal('Email me the news', 'checkbox'));
  assert.ok(!mayGive({ whose: 'allowed', why: '' }, true));
});

// A new way that goes past Giver would ask nobody.
test('no other file of a workflow gives a page anything', () => {
  const src = new URL('../src/', import.meta.url);
  const gives = /\.(?:setInputFiles|setFiles|selectOption|pressSequentially|insertText)\(|keyboard\.(?:press|type|down)\(|dialog\.accept\(\S*text|\bat\.(?:fill|type|press)\(/;
  const found = readdirSync(src).filter((f) => f.endsWith('.ts') && gives.test(readFileSync(new URL(f, src), 'utf8')));
  assert.deepEqual(found, ['giving.ts']);
});
