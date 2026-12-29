import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { chromium, type Browser } from 'playwright';
import { diffMaps, mapFlows, template, type FlowMap } from '../src/ui/map.ts';
import { watchedWindow } from './fixtures/window.ts';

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
const map = async (site: (p: string) => string | undefined): Promise<FlowMap> => {
  const { url, server } = await serve(site); servers.push(server);
  return mapFlows({
    starts: [`${url}/`], seed: 's', routes: ['/', '/orders', '/orders/[id]', '/checkout', '/team', '/admin/audit'],
    open: () => watchedWindow(browser),
  });
};
before(async () => { browser = await chromium.launch(); });
after(async () => { await browser.close(); for (const s of servers) { s.closeAllConnections(); s.close(); } });

test('the map stands in every place, and says which it did not', async () => {
  const [a, again, without] = await Promise.all([map(shop({ invite: true })), map(shop({ invite: true })), map(shop({ invite: false }))]);
  for (const [n, m] of [['a', a], ['again', again], ['without', without]] as const) console.log(`MAP ${n} flows ${m.flows.length} missing ${JSON.stringify(m.missing)} from checkout ${JSON.stringify(m.transitions.filter((t) => /checkout/.test(m.states.find((s) => s.id === t.from)!.url)).map((t) => [t.action.kind, t.action.name, t.result, t.detail]))}`);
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
test('a step that cannot be taken is named, and the map goes on', { timeout: 60_000 }, async () => {
  const page = (body: string) => `<!doctype html><title>x</title><body>${body}</body>`;
  const m = await map((path) => (path === '/' ? page('<h1>Home</h1><button id="b">Under a cover</button><a href="/orders">Orders</a><div style="position:fixed;left:0;top:300px;width:300px;height:200px"></div><style>#b{position:absolute;top:340px;left:20px}</style>') : path === '/orders' ? page('<h1>Orders</h1>') : undefined));
  console.log(`MAP cover missing ${JSON.stringify(m.missing)}`);
  assert.ok(m.missing.some((s) => s.startsWith('Could not take "Under a cover" on /: ')), m.missing.join('\n'));
  assert.ok(m.states.some((s) => s.place === '/orders'));
});

test('which parts of an address name a record', () => {
  for (const [url, want] of [['http://x/orders/17?a=1', '/orders/:id'],['/account_settings', '/account_settings'], ['/password_resets/new', '/password_resets/new'], ['/user_profile', '/user_profile'], ['/Payment_Methods', '/Payment_Methods'], ['/c/cus_NffrFeUfNV2Hib', '/c/:id'], ['/c/usr_01h9x8', '/c/:id'], ['/c/acct_kLmNoPqR', '/c/:id'], ['/u/3f2504e0-4f89-11d3-9a0c-0305e82c3301/edit', '/u/:id/edit'], ['/c/cus_9s6XKzkNRiz8i3', '/c/:id'], ['/blog/what-changed-in-2026', '/blog/what-changed-in-2026'], ['/u/anna@example.com', '/u/:id'], ['/u/Anna%20Smith/edit', '/u/:id/edit'], ['/u/Smith,Anna', '/u/:id'], ['/%D0%BE-%D0%BD%D0%B0%D1%81', '/%D0%BE-%D0%BD%D0%B0%D1%81'], ['/', '/']] as const) assert.equal(template(url), want);
});
