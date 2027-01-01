import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type IncomingMessage, type ServerResponse } from 'node:http';
import type { AddressInfo } from 'node:net';
import { chromium, type Browser } from 'playwright';
import { asPerson, contentOf, elsewhere, kindOf, mayOpen, openAsOthers, weigh, type OthersDoc, type OthersReport, type Read, type Reply, type Visitor } from '../src/others.ts';
import type { Persona } from '../src/login.ts';
import { insideApp, useGate } from '../src/gate.ts';
import { BrowserHost, Session } from '../src/browser.ts';

const at = 'http://app.local';
const ok = (body: string): Reply => ({ status: 200, body });
const no = (status: number, body = ''): Reply => ({ status, body });
/** record is what the owner gets for another one of theirs. */
const record = (r: Reply) => ({ ...r, url: `${at}/orders/2` });
const judge = (...all: Parameters<typeof weigh>) => weigh(...all)[0];
const twice = (r: Reply): [Reply, Reply] => [r, r];
const order = '<nav>Shop</nav><p>Blue bicycle</p><p>For grandmother</p><p>Green door</p><p>Paid in May</p>';
const none = ok('<nav>Shop</nav><p>No such order</p>');

test('an address is told by its shape, and one without an id is not asked for', () => {
  assert.equal(kindOf(`${at}/orders/4101`), '/orders/:id');
  assert.equal(kindOf(`${at}/o/3f2b8c1e-0000-4000-8000-00000000abcd/lines?view=all`), '/o/:id/lines?view');
  assert.equal(kindOf(`${at}/order?id=7`), '/order?id');
  for (const q of ['page=2', 'pageSize=20', 'page_size=20', 'startAt=1700000000', 'maxResults=5']) {
    assert.equal(kindOf(`${at}/orders?${q}`), undefined, `${q} is a place in a list and not a record`);
  }
  assert.equal(kindOf(`${at}/api/v2/orders`), undefined, 'a version is not a record');
});

test('an address that acts, carries a key, or that the project calls unsafe is left alone', () => {
  const unsafe = ['GET /orders/*/pdf', 'POST /orders/*'];
  for (const path of ['/orders/1', '/starter/5', '/likes/5', '/votes/5', '/payments/5', '/shipping/5', '/address/5', '/banners/5', '/orderItem/5']) assert.equal(mayOpen(at + path, unsafe), true, path);
  for (const path of ['/orders/1/delete', '/logout', '/sign-out', '/orders/1?action=cancel', '/f/1?token=a1', '/f/1?X-Amz-Signature=a', '/app-1.js', '/orders/1/pdf',
    '/deleteItem/12', '/orders/1/markAsPaid', '/orders/1/signOut', '/orders/1?do=sendAgain', '/cart/1/checkOut',
    ...'join leave switch refund publish unpublish subscribe follow like vote claim redeem duplicate retry sync start stop pay ship complete ban unban add share notify'.split(' ').map((w) => `/orders/1/${w}`)]) {
    assert.equal(mayOpen(at + path, unsafe), false, path);
  }
});

test('only the application itself is asked', () => {
  assert.equal(insideApp(at, `${at}/a`), true);
  assert.equal(insideApp(at, 'http://other.example/a'), false);
  assert.equal(insideApp(at, 'mailto:a@b.c'), false);
  useGate({ proxy: 'http://127.0.0.1:1', own: ['api.local:81'] });
  try {
    assert.equal(insideApp(at, 'http://api.local:81/a'), true);
    assert.equal(insideApp(at, 'http://api.local:82/a'), false);
  } finally { useGate(undefined); }
});

test('the made up address has another id of the same form', () => {
  assert.equal(elsewhere(`${at}/orders/41/lines`), `${at}/orders/987654321/lines`);
  assert.equal(elsewhere(`${at}/order?id=7`), `${at}/order?id=987654321`);
  assert.equal(elsewhere(`${at}/teams/3/orders/41?line=7`), `${at}/teams/3/orders/987654321?line=7`);
  assert.equal(elsewhere(`${at}/teams/3/orders/41?line=7`, true), `${at}/teams/987654321/orders/987654321?line=987654321`);
});

test('content is what a person or a program would read', () => {
  assert.deepEqual([...contentOf('{"a":[{"b":"x"},{"b":2}],"c":null}')], ['b=x', 'b=2']);
  assert.deepEqual([...contentOf('<script>secret()</script><p> two  words </p>')], ['two words']);
});

test('who got the content of the owner is decided by the content', () => {
  const ask = (theirs: [Reply, Reply]) => judge(`${at}/orders/1`, twice(ok(order)), none, theirs);
  assert.equal(ask(twice(ok(order))), 'got');
  assert.equal(ask(twice(ok(order.replace('Shop', 'Hello Bob')))), 'got', 'the frame of the page may differ');
  assert.equal(ask(twice(none)), 'refused', 'a page that says no with a 200');
  assert.equal(ask(twice(no(403))), 'refused');
  assert.equal(ask(twice(no(302))), 'refused');
  assert.equal(ask(twice(no(500))), 'unclear', 'a broken page refused nobody');
  assert.equal(ask(twice(no(429))), 'unclear');
  assert.equal(ask(twice(no(400))), 'unclear', 'a request that was not understood refused nobody');
  assert.equal(ask([ok(order), none]), 'unclear', 'two answers that differ');
  assert.equal(ask(twice(ok('<nav>Shop</nav><p>Blue bicycle</p><p>Green door</p>'))), 'unclear', 'half of it');
  assert.equal(ask(twice(ok('<nav>Shop</nav><p>Blue bicycle</p>'))), 'unclear', 'a little of it is no refusal');
  assert.equal(judge(`${at}/orders/1`, [ok(order), no(404)], none, twice(ok(order))), 'unclear', 'the owner lost it');
});

test('a page that says no in the layout of the application is no leak', () => {
  const page = (words: string) => `<nav>${['Shop', 'Orders', 'News', 'Help', 'Terms', 'Contact', 'Jobs', 'Prices'].map((w) => `<a>${w} of the shop</a>`).join('')}</nav>${words}`;
  const mine = twice(ok(page('<p>Blue bicycle</p><p>Green door</p>')));
  const refused = twice(ok(page('<p>You have no access</p>')));
  assert.equal(judge(`${at}/orders/1`, mine, no(404, page('<p>No such order</p>')), refused), 'refused', 'the layout is known from a 404 too');
  assert.equal(judge(`${at}/orders/1`, mine, no(404, 'Not found'), refused), 'unclear', 'nothing tells the layout');
  assert.equal(judge(`${at}/orders/1`, mine, no(404, 'Not found'), refused, record(ok(page('<p>Garden lamp</p>')))), 'refused', 'another record tells it');
  assert.equal(judge(`${at}/orders/1`, mine, no(404, 'Not found'), mine), 'got', 'all of it is a leak even so');
  const data = twice(ok('{"a":"Blue bicycle","b":"Green door","c":"Paid in May","d":"Ann Smith"}'));
  assert.equal(judge(`${at}/orders/1`, data, no(404), twice(ok('{"a":"Blue bicycle","b":"Green door","c":"Paid in May"}'))), 'got', 'data has no layout');
});

test('an empty answer is nobody\'s content', () => {
  for (const body of ['[]', '{"data":null}', '{"items":[]}']) assert.equal(judge(`${at}/orders/1`, twice(ok(body)), no(404), twice(ok(body))), 'unclear', body);
  const photo = ok('\uFFFDPNG\uFFFD');
  assert.equal(judge(`${at}/photos/1`, twice(photo), no(404), twice(photo)), 'got', 'the same picture');
  assert.equal(judge(`${at}/photos/1`, twice(photo), photo, twice(photo)), 'unclear', 'the picture for nothing found');
  assert.equal(judge(`${at}/photos/1`, twice(photo), no(404), twice(ok('\uFFFDJPG\uFFFD'))), 'unclear', 'another picture');
});

test('a page that is the same for everybody shows nothing about its owner', () => {
  const shell = ok('<div>Loading</div>');
  assert.equal(judge(`${at}/orders/1`, twice(shell), shell, twice(shell)), 'unclear');
  // The id in the address says nothing either.
  assert.equal(judge(`${at}/orders/41`, twice(ok('<p>41</p>')), no(404), twice(ok('<p>41</p><p>not yours</p>'))), 'unclear');
});

test('what every record of the owner says is not what this one says', () => {
  const mine = ok('<p>Ann Smith</p><p>Blue bicycle</p>');
  const other = ok('<p>Ann Smith</p><p>Garden lamp</p>');
  assert.equal(judge(`${at}/orders/1`, twice(mine), no(404), twice(ok('<p>Ann Smith</p><p>Not yours</p>')), record(other)), 'refused');
});

test('short words and small numbers belong to nobody, also when another record has others', () => {
  const ask = (body: string, sibling?: string) => judge(`${at}/orders/1`, twice(ok(body)), no(404), twice(ok(body)), sibling === undefined ? undefined : record(ok(sibling)));
  for (const body of ['{"items":[],"total":0}', '{"role":"member","status":"active"}', '{"at":"2026-12-01T10:00:00.000Z"}', '<p>12,50</p><p>Paid</p>']) {
    assert.equal(ask(body), 'unclear', body);
    assert.equal(ask(body, body), 'unclear', `${body} is what every record says`);
  }
  assert.equal(ask('{"total":4200,"status":"paid"}', '{"total":1700,"status":"paid"}'), 'got', 'the total is of this one');
  assert.equal(ask('{"price":"4,200.00"}', '{"price":"1,700.00"}'), 'got');
  for (const [body, sibling] of [['{"items":[],"total":0}', '{"items":["Garden lamp"],"total":3}'], ['{"role":"member"}', '{"role":"owner"}'], ['{"left":42}', '{"left":17}'],
    ['{"on":"2026-12-01"}', '{"on":"2026-12-02"}']] as const) assert.equal(ask(body, sibling), 'unclear', body);
  assert.equal(ask('{"note":"Behind the green door"}'), 'got');
  assert.equal(ask('{"mail":"ann@shop.test"}'), 'got');
  assert.equal(ask('{"note":"Behind the green door"}', '{"note":"Behind the green door"}'), 'unclear');
  assert.equal(judge(`${at}/orders/1`, twice(ok('{"note":"Behind the green door"}')), no(404), twice(ok('{"note":"Behind the green door"}')), record(no(500))), 'got', 'a broken record shows nothing');
  assert.equal(judge(`${at}/orders/1`, twice(ok('{"total":4200}')), no(404), twice(ok('{"total":4200}')), record(no(500))), 'unclear', 'and does not make a number count');
  const id = '3f2b8c1e-0000-4000-8000-00000000abcd';
  assert.equal(judge(`${at}/orders/${id}`, twice(ok(`{"id":"${id}"}`)), no(404), twice(ok(`{"id":"${id}"}`))), 'unclear', 'an id of the address is known to whoever asks');
});

test('an answer that is the same for two records, but for their ids, shows nothing', () => {
  const page = (id: number) => ok(`<nav>Shop</nav><h1>Order ${id} of many</h1><p>1700 pieces</p>`);
  const data = (id: number) => ok(`{"title":"Order ${id} of many"}`);
  for (const say of [page, data]) assert.equal(judge(`${at}/orders/1`, twice(say(1)), no(404), twice(say(1)), record(say(2))), 'unclear');
  const [a, b] = ['3f2b8c1e-0000-4000-8000-00000000abcd', 'a.b*(c)[2]@shop.test'];
  const said = (id: string) => ok(`<p>The page of ${id} here</p>`);
  assert.equal(judge(`${at}/o/${a}`, twice(said(a)), no(404), twice(said(a)), { ...said(b), url: `${at}/o/${encodeURIComponent(b)}` }), 'unclear', 'an id of any form');
  assert.equal(judge(`${at}/orders/1`, twice(page(1)), no(404), twice(no(403)), record(page(2))), 'refused', 'who is kept out is kept out');
  const more = ok(page(1).body + '<p>For grandmother</p>');
  assert.equal(judge(`${at}/orders/1`, twice(more), no(404), twice(more), record(page(2))), 'got', 'the control');
  assert.equal(judge(`${at}/photos/1`, twice(ok('\uFFFDPNG\uFFFD')), no(404), twice(ok('\uFFFDPNG\uFFFD')), record(ok('\uFFFDPNG\uFFFD'))), 'unclear', 'one picture for all');
});

test('one text can be a sentence of the page, so it is not sure whose it is', () => {
  const ask = (mine: string, other: string | undefined, theirs = mine) => weigh(`${at}/orders/41/comments`, twice(ok(mine)), no(404), twice(ok(theirs)), other === undefined ? undefined : { ...ok(other), url: `${at}/orders/42/comments` });
  const page = (id: number, ...said: string[]) => [`Comments on order ${id}`, ...said].map((x) => `<p>${x}</p>`).join('');
  const other = page(42, 'When does it ship?', 'Tomorrow at noon');
  assert.deepEqual(ask(page(41, 'No comments yet'), other), ['got', 'little']);
  assert.deepEqual(ask(page(41, 'No comments yet'), page(42, 'No comments yet')), ['unclear', 'nothing']);
  assert.deepEqual(ask(page(41, 'Leave it here', 'Ring the bell'), other), ['got']);
  assert.deepEqual(ask(page(41, 'ann@shop.test'), other), ['got'], 'an address is of one person');
  assert.deepEqual(ask(page(41, 'Meet @ noon'), other), ['got', 'little'], 'that is no address');
  assert.deepEqual(ask('{"total":4200,"left":1300}', '{"total":1700,"left":1100}'), ['got', 'little'], 'numbers are no text');
  const data = (note: string) => ok(`{"item":"Blue bicycle",${note}"a":4200,"b":4300,"c":4400}`);
  assert.deepEqual(weigh(`${at}/orders/1`, twice(data('"note":"Green door",')), no(404), [data('"note":"Green door",'), data('')], record(ok('{"item":"Lamp"}'))), ['got', 'little'], 'the poorer of two answers');
  // The id leaves no space behind.
  assert.deepEqual(ask(page(41, 'Leave it here'), '<p>Comments on order</p>'), ['got', 'little']);
  // An id is taken out of what does not exist too, and out of what the other person got.
  assert.equal(judge(`${at}/orders/41`, twice(ok('<p>The page of order 41</p>')), ok('<p>The page of order 987654321</p>'), twice(ok('<p>The page of order 41</p>'))), 'unclear');
});

test('without a second record every text can be one of the page', () => {
  const ask = (body: string, sibling?: string, there?: string, mail = 'ann@shop.test') =>
    weigh(`${at}/orders/1`, twice(ok(body)), no(404), twice(ok(body)), sibling === undefined ? undefined : record(ok(sibling)), mail, there === undefined ? undefined : ok(there));
  const empty = '<p>No comments yet</p><p>Be the first to write one</p>';
  assert.deepEqual(ask(empty), ['got', 'alone']);
  assert.deepEqual(ask(empty + '<p>Write to help@shop.test</p>'), ['got', 'alone'], 'a support address is on every page');
  assert.deepEqual(ask(empty + '<p>For Ann@shop.test</p>'), ['got'], 'the address the first user signs in with');
  assert.deepEqual(ask('<p>We are planning it</p>', undefined, undefined, 'ann'), ['got', 'alone'], 'a name is no address');
  assert.deepEqual(ask('\uFFFDPNG\uFFFD'), ['got', 'alone'], 'a picture');
  assert.deepEqual(ask('\uFFFDPNG\uFFFD', '\uFFFDJPG\uFFFD'), ['got']);
  // With one, what the other person gets there too is a sentence of the page.
  const full = '<p>When does it ship?</p><p>Tomorrow at noon</p>';
  assert.deepEqual(ask(empty, full, empty), ['refused']);
  assert.deepEqual(ask(empty, full, full), ['got'], 'the control');
  assert.deepEqual(weigh(`${at}/orders/1`, twice(ok(empty)), no(404), twice(ok(empty)), record(ok(full)), undefined, no(403, empty)), ['got'], 'a refusal shows nothing');
});

test('the other person is asked for the second record too, before anything is called a leak', async () => {
  const empty = '<p>No comments yet</p><p>Be the first to write one</p>';
  const says = (all: boolean) => (p: string, path: string) => !path.startsWith('/lists/') ? undefined : path === '/lists/1' && (all || p !== 'nobody') ? ok(empty)
    : path === '/lists/2' && (all || p !== 'nobody') ? ok(p === 'ann' ? '<p>When does it ship?</p><p>Tomorrow at noon</p>' : empty) : no(404);
  for (const all of [false, true]) {
    const got = await run(app(() => false, { says: says(all), pages: { ann: ['/lists/1', '/lists/2', '/orders/1'] } }));
    assert.deepEqual(words(got)[0], { owner: 'ann', kind: '/l.../:id', other: 'refused', visitor: 'refused' });
  }
  const mail = await run(app((p) => p === 'bob', { says: (p, path) => path === '/orders/1' && p !== 'nobody' ? ok('<p>For ann@example.test</p>') : undefined, pages: { ann: ['/orders/1'] } }));
  assert.deepEqual([mail.asked[0]!.other, mail.asked[0]!.why], ['got', undefined], 'the address of the first user is known');
});

test('a second user who is sent somewhere else than the first one was not refused this one thing', async () => {
  const ask = async (first: string, second: string) => {
    const got = await run(app(() => false, { pages: { ann: ['/orders/1'] }, says: (p, path) => !path.startsWith('/orders/') || (p === 'ann' && path === '/orders/1') ? undefined
      : { ...no(307), to: p === 'ann' ? first : second.replace('ID', path.split('/')[2]!) } }));
    return [got.asked[0]!.other, got.asked[0]!.why];
  };
  assert.deepEqual(await ask('/orders', '/onboarding?from=ID'), ['unclear', 'wall']);
  assert.deepEqual(await ask('/orders', '/start/ID'), ['unclear', 'wall'], 'the id in it is the one that was asked for');
  assert.deepEqual(await ask('/orders?none=1', '/orders?from=ID'), ['refused', undefined], 'everybody is sent there');
});

test('an answer that is too long to be read whole says nothing', () => {
  const long = ok('Behind the green door '.repeat(200_000));
  assert.equal(judge(`${at}/orders/1`, twice(long), no(404), twice(long)), 'unclear');
});

test('a call is repeated with the key of the person who asks', () => {
  const call = { authorization: 'Bearer ann', accept: 'application/json', cookie: 'a=1' };
  assert.deepEqual(asPerson(call, { authorization: 'Bearer bob' }, true), { accept: 'application/json', authorization: 'Bearer bob' });
  assert.equal(asPerson(call, {}, true), undefined, 'the key of the owner is never lent');
  assert.deepEqual(asPerson(call, {}, false), { accept: 'application/json' });
});

const who = (name: string): Persona => ({ name, email: `${name}@example.test`, login: 'password', password: `pw-of-${name}`, signInPath: '/login' });

/** app is a small shop. open says who may see an order. Everybody sees the same menu. */
function app(open: (person: string) => boolean, options: { fail?: string; says?: (person: string, path: string) => Reply | undefined; pages?: Record<string, string[]>; calls?: Record<string, string[]> } = {}) {
  const asked: string[] = [];
  let running = 0;
  const pages = options.pages ?? { ann: ['/orders/1', '/orders/2', '/news/5', '/orders/1/delete', 'http://else.example/9'], buyer: ['/news/5'] };
  const answer = (person: string, path: string): Reply => {
    const said = options.says?.(person, path);
    if (said) return said;
    if (path === '/') return ok(`<nav>Shop</nav><p>${person === 'nobody' ? 'Sign in' : `Hello ${person}`}</p>`);
    const id = path.split('/')[2];
    if (path.startsWith('/news/')) return id === '5' ? ok('<p>Closed on Monday</p>') : no(404);
    if (id !== '1' && id !== '2') return no(404);
    return person === 'ann' || open(person) ? ok(order + `<p>${id === '1' ? 'A red kite' : 'An old lamp'} for a friend</p>`) : no(403);
  };
  return {
    asked, running: () => running,
    open: async (person: Persona | undefined): Promise<Visitor> => {
      const name = person?.name ?? 'nobody';
      if (options.fail === name) throw new Error(`It did not take ${person!.password}.`);
      running++;
      return {
        look: async (url) => ({ links: url === `${at}/` ? ['/orders', '/news', '/files', ...(pages[name] ?? [])].map((p) => new URL(p, at).href) : [],
          reads: (options.calls?.[url.slice(at.length)] ?? []).map((c): Read => ({ url: at + c, headers: { accept: '*/*' } })) }),
        reach: async (url) => { asked.push(`${name} ${url.replace(at, '')}`); return answer(name, new URL(url).pathname); },
        close: async () => { running--; },
      };
    },
  };
}
const doc: OthersDoc = { owners: ['ann', 'buyer'], other: 'bob', maxMs: 60_000, nonce: 'n' };
/** words are the answers without the digests. */
const words = (r: OthersReport) => r.asked.map(({ digest: _, group: _g, why: __, visitorWhy: ___, more: ____, ...rest }) => rest);
const run = (a: ReturnType<typeof app>, more: Partial<OthersDoc> = {}, now?: () => number) =>
  openAsOthers({ baseURL: at, artifacts: '/none', personas: ['ann', 'bob', 'buyer'].map(who), doc: { ...doc, ...more }, open: a.open, ...(now ? { now } : {}) });

test('the pages of the owner lead to what is asked for, and nothing else is', async () => {
  const a = app(() => false);
  const got = await run(a);
  assert.deepEqual(words(got), [
    { owner: 'ann', kind: '/orders/:id', other: 'refused', visitor: 'refused' },
    { owner: 'ann', kind: '/news/:id', other: 'got', visitor: 'got' },
    { owner: 'ann', kind: '/orders/:id', other: 'refused', visitor: 'refused' },
  ]);
  assert.deepEqual(got.owners, ['ann'], 'one owner with something private is enough');
  assert.ok(!a.asked.some((x) => /delete|else\.example/.test(x)));
  assert.equal(a.running(), 0, 'every browser is closed');
  assert.ok(!JSON.stringify(got).includes('orders/1'), 'no id leaves');
});

test('another user and a visitor are told apart', async () => {
  const one = (await run(app((p) => p === 'bob'))).asked[0];
  assert.deepEqual([one?.other, one?.visitor], ['got', 'refused']);
  const all = (await run(app(() => true))).asked[0];
  assert.deepEqual([all?.other, all?.visitor], ['got', 'got']);
});

test('up to three addresses of a kind are asked, the same ones on both versions', async () => {
  const says = (_: string, path: string) => ok(`<p>Order ${path}</p><p>Blue bicycle</p>`);
  const list = (...ids: number[]) => run(app(() => true, { says, pages: { ann: ids.map((n) => `/orders/${n}`) } }));
  const [one, two] = [await list(1, 2, 3, 4), await list(4, 3, 2, 1)];
  assert.equal(one.asked.length, 3);
  assert.deepEqual(one.asked.map((x) => x.digest).sort(), two.asked.map((x) => x.digest).sort());
  assert.equal(new Set(one.asked.map((x) => x.digest)).size, 3, 'each address has its own');
  const other = await run(app(() => true, { says, pages: { ann: ['/orders/1'] } }), { nonce: 'another run' });
  assert.ok(!one.asked.some((x) => x.digest === other.asked[0]!.digest), 'it says nothing in another run');
  assert.equal(one.left, 0);
  assert.deepEqual(one.asked.map((x) => x.more), [true, true, true], 'there is a fourth');
  assert.deepEqual((await list(1, 2, 3)).asked.map((x) => x.more), Array(3).fill(undefined));
});

test('a second user who is sent on from everywhere was not refused', async () => {
  const sent = (to: string) => app(() => false, { pages: { ann: ['/orders/1'] }, says: (p) => p === 'bob' ? { ...no(302), to } : undefined });
  const got = await run(sent('/welcome/7?next=/orders/1'));
  assert.deepEqual(words(got)[0], { owner: 'ann', kind: '/orders/:id', other: 'unclear', visitor: 'refused' });
  assert.match(got.missing ?? '', /sent to another page from every address/);
  for (const to of ['/team/jane-roe', 'https://else.example/x', 'http://']) assert.match((await run(sent(to))).missing ?? '', /^The second user was sent to another page from/, to);
  assert.match((await run(sent('/login?next=/orders/1'))).missing ?? '', /sent to the sign-in page from/);
  // One answer that is no redirect shows that this user is in.
  const one = await run(app(() => false, { says: (p, path) => p === 'bob' && /^.orders.[12]$/.test(path) ? { ...no(302), to: '/' } : undefined }));
  assert.equal(words(one)[0]?.other, 'refused');
  assert.equal(one.missing, undefined);
});

test('what one version found is told, so that the other one is asked for it', async () => {
  const told: unknown[] = [];
  const a = app(() => false, { pages: { ann: ['/orders/1', '/orders/2', '/orders/3/cancel'] } });
  const got = await openAsOthers({ baseURL: at, artifacts: '/none', personas: ['ann', 'bob'].map(who), doc: { ...doc, owners: ['ann'], seen: [{ persona: 'ann', path: '/news/5', data: true }] },
    open: a.open, tell: (name, all) => { told.push([name, ...all]); } });
  assert.deepEqual(told, [['ann', ['/orders/1', false], ['/orders/2', false], ['/news/5', true]]]);
  assert.equal(got.asked.length, 3);
});

test('what the run saw before is asked for as the person who saw it', async () => {
  const saw = (persona: string, path: string, data = true) => ({ persona, path, data });
  const files = (p: string, path: string) => path.startsWith('/files/') ? (p === 'buyer' && path === '/files/9' ? ok('<p>Invoice of the buyer</p>') : no(403)) : undefined;
  const got = await run(app(() => false, { says: files }), { seen: [saw('buyer', '/files/9'), saw('ann', '/orders/3/cancel'), saw('bob', '/files/8'), saw('buyer', '//else.example/files/7')] });
  assert.deepEqual(got.owners, ['ann', 'buyer'], 'ann has something private, and the buyer is asked even so');
  assert.deepEqual(words(got).filter((x) => x.kind === '/files/:id'), [{ owner: 'buyer', kind: '/files/:id', other: 'refused', visitor: 'refused' }]);
  assert.ok(!got.asked.some((x) => /cancel/.test(x.kind)));
  // Of a kind, what the other version was asked for comes first.
  const list = ['/orders/1', '/orders/2', '/orders/3', '/orders/4'];
  const says = (_: string, path: string) => ok(`<p>Order ${path}</p>`);
  const last = (await run(app(() => true, { says, pages: { ann: ['/orders/4'] } }))).asked[0]!.digest;
  const plain = await run(app(() => true, { says, pages: { ann: list } }));
  assert.ok(!plain.asked.some((x) => x.digest === last), 'the control');
  assert.equal((await run(app(() => true, { says, pages: { ann: list } }), { paired: [last] })).asked[0]!.digest, last);
});

test('a refusal counts only for a second user who was let in', async () => {
  const none = await run(app(() => false, { says: (p, path) => p !== 'bob' ? undefined : path === '/' ? ok('<nav>Shop</nav><p>Sign in</p>') : path === '/orders/2' ? { ...no(302), to: '/login' } : undefined }));
  assert.deepEqual(words(none)[0], { owner: 'ann', kind: '/orders/:id', other: 'unclear', visitor: 'refused' });
  assert.equal(none.asked[0]!.why, 'out');
  assert.equal(words(none)[1]!.other, 'got', 'what they were given counts');
  assert.match(none.missing ?? '', /second user was not let in/);
  // Signed out on the way: the first two times it is their page, and then no more.
  let times = 0;
  const lost = await run(app(() => false, { says: (p, path) => p === 'bob' && path === '/' && ++times > 2 ? no(401) : undefined }));
  assert.equal(lost.asked[0]!.why, 'out');
  assert.equal(times, 3);
  assert.match(lost.missing ?? '', /signed out again/);
  assert.equal((await run(app(() => false))).missing, undefined, 'the control');
  // Whoever opens what a visitor cannot is in.
  const open = await run(app((p) => p === 'bob', { says: (p, path) => p === 'bob' && path === '/' ? no(401) : undefined }));
  assert.equal(open.missing, undefined);
});

test('a refusal that also comes where there is no record says nothing, one kind at a time', async () => {
  const refuses = (own: number, status = (_: string) => 403) => app(() => false, { says: (p, path) => !path.startsWith('/orders/') ? undefined : p === 'bob' ? no(status(path)) : path === '/orders/987654321' ? no(own) : undefined });
  // The news are for everybody, and that says nothing about the orders.
  const a = refuses(404);
  const got = await run(a);
  assert.deepEqual(got.asked.filter((x) => x.kind === '/orders/:id').map((x) => [x.other, x.why, x.visitor]), Array(2).fill(['unclear', 'wall', 'refused']));
  assert.deepEqual([got.asked[1]!.other, got.missing], ['got', undefined]);
  assert.equal(a.asked.filter((x) => x === 'bob /orders/987654321').length, 1, 'once for a kind');
  const first = async (x: ReturnType<typeof app>) => (await run(x)).asked[0]!.other;
  assert.equal(await first(refuses(403)), 'refused', 'the first user hears the same where nothing is');
  assert.equal(await first(refuses(0)), 'refused', 'the first user got no answer');
  assert.equal(await first(refuses(404, (path) => path === '/orders/987654321' ? 404 : 403)), 'refused', 'a healthy application');
  const mixed = await run(refuses(404, (path) => path === '/orders/2' ? 401 : 403));
  assert.deepEqual(mixed.asked.filter((x) => x.kind === '/orders/:id').map((x) => x.other), ['unclear', 'refused'], 'two refusals that differ');
  // Pages send on, and calls say no.
  const both = await run(app(() => false, { pages: { ann: ['/orders/1', '/files/1'] }, says: (p, path) => path.split('/').length < 3 ? undefined
    : p === 'bob' ? no(path.startsWith('/files/') ? 307 : 403) : path.endsWith('/987654321') ? no(404) : ok('<p>Behind the green door</p>') }));
  assert.deepEqual(both.asked.map((x) => x.why), ['wall', 'wall']);
  // Whoever is no member of the team is kept out of all of it, and that is a refusal.
  const team = await run(app(() => false, { pages: { ann: ['/teams/3/orders/1', '/teams/3/orders/2'] }, says: (p, path) => !path.startsWith('/teams/') ? undefined
    : p === 'bob' || path.startsWith('/teams/9') ? no(403) : path.endsWith('/987654321') ? no(404) : ok('<p>Behind the green door</p>') }));
  assert.deepEqual([team.asked[0]!.other, team.missing], ['refused', undefined]);
});

test('a session that is not recorded has no trace running', async () => {
  const { mkdtempSync } = await import('node:fs');
  const { tmpdir } = await import('node:os');
  const { join } = await import('node:path');
  const started = async (unrecorded: boolean) => {
    let browser: Browser | undefined;
    const host = new BrowserHost({ launch: async (o) => { browser = await chromium.launch(o); return browser; } });
    try {
      await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'others-')), host, unrecorded });
      // A second start is refused while one is running.
      return await browser!.contexts()[0]!.tracing.start({}).then(() => false, () => true);
    } finally { await browser?.close(); await host.close(); }
  };
  assert.equal(await started(true), false);
  assert.equal(await started(false), true, 'the control');
});

test('a part of an address that can be a name is cut short', async () => {
  const kinds = async (...ann: string[]) => (await run(app(() => false, { pages: { ann } }))).asked.map((x) => x.kind);
  assert.deepEqual(await kinds('/clients/anna-mueller/invoices/5', '/clients/anna-mueller/invoices/6'), Array(2).fill('/c.../a.../i.../:id'));
  assert.deepEqual(await kinds('/people/janeroe/41', '/people/janeroe/42'), Array(2).fill('/p.../j.../:id'), 'a plain word can be a name too');
  const alike = (await run(app(() => false, { pages: { ann: ['/letters/5', '/lists/5'] } }))).asked;
  assert.deepEqual([alike[0]!.kind, alike[0]!.group === alike[1]!.group], [alike[1]!.kind, false], 'two kinds stay two');
  assert.deepEqual(await kinds('/letters/5'), ['/l.../:id']);
  assert.deepEqual(await kinds('/orders/5'), ['/orders/:id'], 'the second user was shown this part');
  assert.deepEqual(await kinds('/show?id=5', '/show?id=6'), Array(2).fill('/s...?id'));
});

test('another page of the same list is not another record', async () => {
  const says = (_: string, path: string) => path === '/orders/1' ? ok('<p>Blue bicycle</p>') : undefined;
  const got = await run(app(() => true, { says, pages: { ann: ['/orders/1?page=1', '/orders/1?page=2'] } }));
  assert.deepEqual(got.asked.map((x) => x.other), ['got', 'got']);
});

test('more than twenty kinds are asked for', async () => {
  const got = await run(app(() => false, { says: () => ok('<p>Something</p>'), pages: { ann: Array.from({ length: 60 }, (_, i) => `/k${'x'.repeat(i)}/1`) } }));
  assert.deepEqual([got.asked.length, got.left], [60, 0]);
});

test('a call that the run saw is repeated with the key of each person', async () => {
  const a = app(() => false, { pages: {} });
  const sent: string[] = [];
  const open = async (p: Persona | undefined): Promise<Visitor> => ({ ...await a.open(p),
    look: async () => ({ links: [], reads: [{ url: `${at}/api/me`, headers: p ? { authorization: `Bearer ${p.name}`, accept: 'x' } : {} }] }),
    reach: async (url, headers) => { if (url.endsWith('/d/1')) sent.push(`${p?.name}: ${headers?.authorization}`); return ok('{}'); } });
  await run({ ...a, open }, { owners: ['ann'], seen: [{ persona: 'ann', path: '/api/d/1', data: true }] });
  assert.deepEqual([...new Set(sent)].sort(), ['ann: Bearer ann', 'bob: Bearer bob', 'undefined: undefined']);
});

test('an unclear answer says why', async () => {
  const mine = '<p>Blue bicycle</p><p>Green door</p>';
  const why = async (bob: Reply, ann: Reply = ok(mine)) => (await run(app(() => false, { pages: { ann: ['/orders/1', '/news/5'] }, says: (p, path) => !path.startsWith('/orders/1') ? undefined : p === 'ann' ? ann : bob }))).asked[0]!.why;
  assert.equal(await why(no(403)), undefined);
  assert.equal(await why(no(403), no(404)), 'owner');
  assert.equal(await why(no(403), no(503)), 'error');
  assert.equal(await why(no(0)), 'error');
  assert.equal(await why(no(503)), 'error');
  assert.equal(await why(no(400)), 'error');
  assert.equal(await why(ok('[]'), ok('[]')), 'nothing');
  assert.equal(await why(ok('<p>Blue bicycle</p>')), 'mixed');
  const visitor = (await run(app(() => false, { says: (p, path) => p === 'nobody' && path === '/orders/1' ? no(500) : undefined }))).asked[0]!;
  assert.deepEqual([visitor.visitor, visitor.visitorWhy], ['unclear', 'error']);
  assert.equal((await run(app(() => false, { pages: { ann: ['/orders/1'] }, says: (p) => p === 'bob' ? no(302) : undefined }))).asked[0]!.why, 'wall');
  assert.equal((await run(app(() => true, { pages: { ann: ['/orders/1'] }, says: (_, path) => path === '/orders/1' ? ok('<p>Blue bicycle</p>') : undefined }))).asked[0]!.why, 'alone');
});

test('an owner whose session is gone makes it unclear', async () => {
  const got = await run(app(() => false, { pages: { ann: ['/orders/1'] }, says: (p) => p === 'ann' ? { ...no(302), to: '/login' } : undefined }));
  assert.deepEqual(words(got), [{ owner: 'ann', kind: '/orders/:id', other: 'unclear', visitor: 'unclear' }]);
  assert.equal(got.missing, undefined, 'the time did not run out');
});

test('an owner that cannot sign in is passed over', async () => {
  const got = await run(app(() => false, { fail: 'ann' }));
  assert.deepEqual(got.owners, ['buyer']);
});

test('what is missing is said without a password, and nothing stays open', async () => {
  const lost = app(() => false, { fail: 'bob' });
  const got = await run(lost);
  assert.match(got.missing ?? '', /did not take/);
  assert.ok(!got.missing!.includes('pw-of-bob'));
  assert.equal(lost.running(), 0);
  const empty = await run(app(() => false, { pages: {} }));
  assert.match(empty.missing ?? '', /leads to an address with an id/);
});

test('what there was no time for is counted', async () => {
  let t = 0;
  // Time stands still until the first answer is asked for.
  const a = app(() => false);
  const slow = { ...a, open: async (p: Persona | undefined) => { const v = await a.open(p); return { ...v, look: async (u: string, w: (x: string) => boolean) => { const l = await v.look(u, w); if (p?.name === 'ann') t = 100; return l; } }; } };
  const got = await run(slow as typeof a, { maxMs: 100 }, () => t);
  assert.equal(got.asked.length, 0);
  assert.equal(got.left, 2);
});

test('a real browser signs in, finds the call a page makes, and repeats it as each person', async () => {
  const users: Record<string, string> = { ann: 'key-of-ann', bob: 'key-of-bob' };
  let guarded = true;
  const serve = (req: IncomingMessage, res: ServerResponse) => {
    const say = (status: number, type: string, body: string) => { res.writeHead(status, { 'content-type': type }); res.end(body); };
    if (req.url === '/login') {
      return say(200, 'text/html', `<form onsubmit="const n=document.querySelector('[type=email]').value.split('@')[0];localStorage.pass='key-of-'+n;location.href='/';return false">
        <label>Email <input type="email" name="email"></label><label>Password <input type="password" name="password"></label><button type="submit">Sign in</button></form>`);
    }
    if (req.url === '/') {
      return say(200, 'text/html', `<h1>Orders</h1><button>Sign out</button><p id="o"></p><script>const k=localStorage.pass;
        if(!k){location.href='/login'}else{const h={headers:{authorization:'Bearer '+k}};
        fetch('/api/me',h);if(k==='key-of-ann')fetch('/api/orders/41',h).then(r=>r.json()).then(j=>{o.textContent=j.item})}</script>`);
    }
    const key = (req.headers.authorization ?? '').replace('Bearer ', '');
    const name = Object.keys(users).find((n) => users[n] === key);
    if (!name) return say(401, 'application/json', '{"error":"sign in"}');
    if (req.url !== '/api/orders/41') return say(req.url === '/api/me' ? 200 : 404, 'application/json', '{"ok":"yes"}');
    return guarded && name !== 'ann' ? say(403, 'application/json', '{}') : say(200, 'application/json', '{"item":"Blue bicycle","note":"Green door"}');
  };
  const server = createServer(serve);
  await new Promise<void>((done) => server.listen(0, '127.0.0.1', done));
  try {
    const baseURL = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
    const { mkdtempSync, readdirSync } = await import('node:fs');
    const { tmpdir } = await import('node:os');
    const { join } = await import('node:path');
    const artifacts = mkdtempSync(join(tmpdir(), 'others-'));
    const ask = () => openAsOthers({
      baseURL, artifacts, headless: true,
      personas: ['ann', 'bob'].map((n) => ({ ...who(n), signInPath: '/login' })), doc: { owners: ['ann'], other: 'bob', maxMs: 60_000, nonce: 'n' },
    });
    const first = await ask();
    assert.equal(first.missing, undefined);
    assert.deepEqual(words(first), [{ owner: 'ann', kind: '/api/o.../:id', other: 'refused', visitor: 'refused' }]);
    guarded = false;
    assert.deepEqual(words(await ask()), [{ owner: 'ann', kind: '/api/o.../:id', other: 'got', visitor: 'refused' }]);
    assert.deepEqual(readdirSync(artifacts), [], 'no video, picture or trace of what a user sees');
  } finally {
    server.closeAllConnections();
    server.close();
  }
});
