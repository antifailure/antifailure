import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { diffMaps, mapFlows, template, type FlowMap } from '../src/ui/map.ts';
import { watchedWindow, windowOf } from './fixtures/window.ts';

// A small shop with every shape a list of pages misses: a dialog, tabs, a
// wizard at one address, records that are one place, and a loop.
const html = (b: string) => `<!doctype html><html lang="en"><body>${b}</body></html>`;
const shop = (o: { invite: boolean }) => (path: string): string | undefined => {
  if (path === '/') return html('<h1>Home</h1><a href="/orders">Orders</a> <a href="/checkout">Checkout</a> <a href="/team">Team</a> <a href="https://example.test/">Partner</a>');
  if (path === '/orders') return html(`<h1>Orders</h1>${[17, 18, 19].map((n) => `<a href="/orders/${n}">Order ${n}</a>`).join(' ')} <a href="/">Home</a>`);
  if (/^\/orders\/\d+$/.test(path)) return html(`<h1>Order</h1><a href="/orders">Back</a><button>Delete order</button>`);
  if (path === '/team') return html(`<h1>Team</h1>${o.invite ? '<button onclick="d.showModal()">Invite</button>' : ''}<dialog id="d"><h2>Invite somebody</h2><button onclick="d.close()">Close</button></dialog>
    <div role="tab" tabindex="0" aria-selected="true" id="t1" onclick="s(1)">People</div><div role="tab" tabindex="0" aria-selected="false" id="t2" onclick="s(2)">Roles</div>
    <script>function s(n){t1.ariaSelected=String(n===1);t2.ariaSelected=String(n===2)}</script>`);
  if (path === '/checkout') return html(`<h1>Checkout</h1><form id="f"><label>Email <input type="email" name="e" required></label><button>Continue</button></form><div id="o"></div>
    <script>f.onsubmit=e=>{e.preventDefault();f.remove();o.innerHTML='<h2>Pay</h2><button onclick="done()">Pay now</button>'};function done(){o.innerHTML='<h2>Thank you</h2><a href="/">Home</a>'}</script>`);
  return undefined;
};
const serve = async (site: (p: string) => string | undefined): Promise<{ url: string; server: Server }> => {
  const server = createServer((q, r) => { const b = site(new URL(q.url!, 'http://x').pathname); r.writeHead(b ? 200 : 404, { 'content-type': 'text/html' }); r.end(b ?? ''); });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  return { url: `http://127.0.0.1:${(server.address() as { port: number }).port}`, server };
};

let browser: Browser; const servers: Server[] = [];
const once = async (site: (p: string) => string | undefined): Promise<FlowMap> => {
  const { url, server } = await serve(site); servers.push(server);
  return mapFlows({
    starts: [`${url}/`], seed: 's', routes: ['/', '/orders', '/orders/[id]', '/checkout', '/team', '/admin/audit'],
    open: () => watchedWindow(browser),
  });
};
/** map makes the map again when it says that the browser did not open a tab. The map is
 *  honest then and shorter than the application, and that is not what is asked here. It is
 *  made again for two minutes at most, and the last one counts whatever it says. */
const map = async (site: (p: string) => string | undefined): Promise<FlowMap> => {
  for (const began = Date.now(); ;) {
    const m = await once(site); const unopened = m.missing.find((s) => s.includes('the browser did not finish'));
    if (unopened === undefined || Date.now() - began > 120_000) return m;
    process.stderr.write(`${unopened}, so the map is made again\n`);
  }
};
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser.close(); for (const s of servers) { s.closeAllConnections(); s.close(); } });

test('the map stands in every place, and says which it did not', async () => {
  const [a, again, without] = await Promise.all([map(shop({ invite: true })), map(shop({ invite: true })), map(shop({ invite: false }))]);
  const places = a.states.map((s) => s.place).sort();
  assert.deepEqual([...new Set(places)], ['/', '/checkout', '/orders', '/orders/:id', '/team [Invite somebody + People]', '/team [Invite somebody + Roles]', '/team [People]', '/team [Roles]']);
  assert.equal(places.filter((p) => p === '/checkout').length, 3, 'three steps at one address are three states');
  assert.deepEqual(a.unreached, ['/admin/audit']);
  assert.deepEqual(a.refused, ['"Delete order" on /orders/:id']);
  assert.deepEqual(a.missing, []);
  assert.ok(a.flows.some((f) => f.name === '/ > Checkout > Continue > Pay now > Home'), a.flows.map((f) => f.name).join('\n'));
  assert.ok(a.flows.some((f) => f.name === '/ > Checkout > Continue (left empty)'));
  // Every transition is on some flow.
  for (const t of a.transitions) assert.ok(a.flows.some((f) => f.steps.some((s) => s.name === t.action.name && s.kind === t.action.kind)), t.action.name);
  assert.deepEqual(again.flows.map((f) => f.name), a.flows.map((f) => f.name), 'one application gives one map');
  const d = diffMaps(a, without);
  assert.ok(d.gone.includes('/team [People] > Invite > /team [Invite somebody + People]'), d.gone.join('\n'));
  assert.deepEqual(d.added, []);
  assert.deepEqual(diffMaps(a, again), { gone: [], added: [] });
});

// The name of the step used to be read from a variable that was not there, and the
// whole inspection ended with the first step nobody could take.
test('a step that cannot be taken is named, and the map goes on', { timeout: 240_000 }, async () => {
  const page = (body: string) => `<!doctype html><title>x</title><body>${body}</body>`;
  const m = await map((path) => (path === '/' ? page('<h1>Home</h1><button id="b">Under a cover</button><a href="/orders">Orders</a><div style="position:fixed;left:0;top:300px;width:300px;height:200px"></div><style>#b{position:absolute;top:340px;left:20px}</style>') : path === '/orders' ? page('<h1>Orders</h1>') : undefined));
  assert.ok(m.missing.some((s) => s.startsWith('Could not take "Under a cover" on /: ')), m.missing.join('\n'));
  assert.ok(m.states.some((s) => s.place === '/orders'));
});

const end = '/ > Checkout > Continue > Pay now > Home';
/** ways is what a map found, and what it says it did not. */
const ways = (m: FlowMap): string => [...m.flows.map((f) => f.name), 'missing:', ...m.missing].join('\n');

// On a machine that is busy a field sometimes takes no value in its time. The form was sent
// without it, the page refused it, and the map ended there as if nothing came after.
test('a field that could not be filled in in time is tried again, and then said', { timeout: 120_000 }, async (t) => {
  const probe = await windowOf(browser); const proto = Object.getPrototypeOf(probe.pw.locator('x')) as { fill: (...a: unknown[]) => Promise<void> }; await probe.c.close();
  const fill = proto.fill; t.after(() => { proto.fill = fill; });
  const slow = (times: number) => { let left = times; proto.fill = function (this: unknown, ...a) { return left-- > 0 ? Promise.reject(Object.assign(new Error('Timeout 5000ms exceeded.'), { name: 'TimeoutError' })) : fill.apply(this, a); }; };
  slow(1); const once = await map(shop({ invite: false }));
  assert.ok(once.flows.some((f) => f.name === end), ways(once)); assert.deepEqual(once.missing, []);
  slow(Infinity); const never = await map(shop({ invite: false }));
  assert.ok(!never.flows.some((f) => f.name === end)); assert.deepEqual(never.missing, ['A field on /checkout could not be filled in in time, so "Continue" was tried without it.']);
});

// Whether the field can be typed into at all was asked next, and on the same busy machine
// that question can run out of time as well. No answer counted as a no: the form was sent
// without the field, and the map ended there without a word.
test('a field that is asked about in vain is still one that was not filled in', { timeout: 120_000 }, async (t) => {
  const probe = await windowOf(browser); const proto = Object.getPrototypeOf(probe.pw.locator('x')) as Record<'fill' | 'isEditable', (...a: unknown[]) => Promise<unknown>>; await probe.c.close();
  const { fill, isEditable } = proto; t.after(() => { Object.assign(proto, { fill, isEditable }); });
  const late = () => Promise.reject(Object.assign(new Error('Timeout 5000ms exceeded.'), { name: 'TimeoutError' }));
  proto.isEditable = late;
  let left = 1; proto.fill = function (this: unknown, ...a) { return left-- > 0 ? late() : fill.apply(this, a); };
  const once = await map(shop({ invite: false }));
  assert.ok(once.flows.some((f) => f.name === end), ways(once)); assert.deepEqual(once.missing, []);
  proto.fill = late;
  const never = await map(shop({ invite: false }));
  assert.deepEqual(never.missing, ['A field on /checkout could not be filled in in time, so "Continue" was tried without it.']);
});

// A field that takes nothing on purpose, or that went away meanwhile, is no slow one.
test('a field that is read only, or gone, is not one that was too slow', { timeout: 120_000 }, async (t) => {
  type Field = { evaluate: (f: (e: Element) => void) => Promise<void> };
  const probe = await windowOf(browser); const proto = Object.getPrototypeOf(probe.pw.locator('x')) as Record<'fill', (...a: unknown[]) => Promise<unknown>>; await probe.c.close();
  const { fill } = proto; t.after(() => { proto.fill = fill; });
  const page = '<!doctype html><title>x</title><body><h1>x</h1><form onsubmit="event.preventDefault();o.textContent=\'Saved\'"><label>Code <input name="a"></label><button>Save</button></form><p id="o"></p></body>';
  for (const meanwhile of [(e: Element) => { (e as HTMLInputElement).readOnly = true; }, (e: Element) => { e.remove(); }]) {
    proto.fill = async function (this: unknown) { await (this as Field).evaluate(meanwhile); throw Object.assign(new Error('Timeout 5000ms exceeded.'), { name: 'TimeoutError' }); };
    const m = await map((path) => (path === '/' ? page : undefined));
    assert.deepEqual(m.missing, []);
    assert.ok(m.transitions.some((x) => x.action.kind === 'submit' && x.result !== 'failed'));
  }
});

test('which parts of an address name a record', () => {
  for (const [url, want] of [['http://x/orders/17?a=1', '/orders/:id'],['/account_settings', '/account_settings'], ['/password_resets/new', '/password_resets/new'], ['/user_profile', '/user_profile'], ['/Payment_Methods', '/Payment_Methods'], ['/c/cus_NffrFeUfNV2Hib', '/c/:id'], ['/c/usr_01h9x8', '/c/:id'], ['/c/acct_kLmNoPqR', '/c/:id'], ['/u/3f2504e0-4f89-11d3-9a0c-0305e82c3301/edit', '/u/:id/edit'], ['/c/cus_9s6XKzkNRiz8i3', '/c/:id'], ['/blog/what-changed-in-2026', '/blog/what-changed-in-2026'], ['/u/anna@example.com', '/u/:id'], ['/u/Anna%20Smith/edit', '/u/:id/edit'], ['/u/Smith,Anna', '/u/:id'], ['/%D0%BE-%D0%BD%D0%B0%D1%81', '/%D0%BE-%D0%BD%D0%B0%D1%81'], ['/', '/']] as const) assert.equal(template(url), want);
});
