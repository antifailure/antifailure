import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { inspectUI } from '../src/ui/inspect.ts';
import { begin, type Answer } from '../src/ui/start.ts';
import type { UIJobDoc, UIReport } from '../src/ui/types.ts';

const at = (path: string) => `http://x${path}`;
const HTML = 'text/html'; const JSON_ = 'application/json';
/** says is an application in one line per address: its status, its type and whether it leads on. */
function says(pages: Record<string, readonly [number, string, boolean?]>) {
  const asked: string[] = [];
  const ask = async (url: string): Promise<Answer> => {
    const path = new URL(url).pathname; asked.push(path); const p = pages[path];
    if (!p) throw new Error('no answer');
    return { url, status: p[0], type: p[1], leads: p[2] ?? false };
  };
  return { ask, asked };
}

test('an address that answers is taken as it is, and no workflow is asked', async () => {
  const web = says({ '/': [200, HTML] });
  assert.deepEqual(await begin(web.ask, [at('/')], [at('/customers')], false), { starts: [at('/')], observations: [], missing: [] });
  assert.deepEqual(web.asked, ['/']);
  const api = await begin(says({ '/': [200, JSON_] }).ask, [at('/')], [], false);
  assert.equal(api.skipped, '/ answers with application/json rather than a page, so there is no interface to inspect.');
  // A server that fails is not one without pages.
  assert.deepEqual((await begin(says({ '/': [500, HTML] }).ask, [at('/')], [at('/customers')], false)).starts, [at('/')]);
});

test('a first address that is missing gives way to what the workflows start from', async () => {
  const bare = [404, HTML] as const;
  const data = await begin(says({ '/': bare, '/customers': [200, JSON_] }).ask, [at('/')], [at('/customers')], false);
  assert.equal(data.skipped, '/ answers 404 and leads nowhere, and /customers answers with application/json rather than a page, so there is no interface to inspect.');
  assert.deepEqual([data.observations, data.absent], [[], 404]);
  const mixed = await begin(says({ '/': bare, '/customers': [200, JSON_], '/admin': [200, HTML] }).ask, [at('/')], [at('/customers'), at('/admin')], false);
  assert.deepEqual([mixed.starts, mixed.skipped, mixed.observations, mixed.absent], [[at('/admin')], undefined, [], 404]);
  // The page of a host that serves the whole application with a 404 is one people use.
  assert.deepEqual((await begin(says({ '/': [404, HTML, true] }).ask, [at('/')], [at('/customers')], false)).starts, [at('/')]);
});

test('an error is not an answer with data', async () => {
  const no = await begin(says({ '/': [404, HTML], '/customers': [404, JSON_], '/orders': [200, JSON_] }).ask, [at('/')], [at('/customers'), at('/orders')], false);
  assert.equal(no.skipped, undefined);
  assert.equal(no.blocked, '/ answers 404 and leads nowhere, and /customers answers 404, so nobody can tell whether there is an interface.');
  const quiet = await begin(says({ '/': [404, HTML] }).ask, [at('/')], [at('/customers')], false);
  assert.match(quiet.blocked!, /\/customers did not answer/);
  // One that fails is looked at, and its error is found there.
  assert.deepEqual((await begin(says({ '/': [404, HTML], '/customers': [500, HTML] }).ask, [at('/')], [at('/customers')], false)).starts, [at('/customers')]);
  assert.match((await begin(says({ '/': [404, HTML], '/customers': [500, JSON_] }).ask, [at('/')], [at('/customers')], false)).blocked!, /\/customers answers 500/);
  assert.equal((await begin(says({ '/': [500, 'text/plain'] }).ask, [at('/')], [at('/customers')], false)).blocked, '/ answers 500, so nobody can tell whether there is an interface.');
  const some = await begin(says({ '/': [404, HTML], '/customers': [403, HTML], '/admin': [200, HTML] }).ask, [at('/')], [at('/customers'), at('/admin')], false);
  assert.deepEqual([some.starts, some.missing], [[at('/admin')], ['Did not look at a page a workflow starts from: /customers answers 403.']]);
});

test('with no other address to start from, it says so and passes nothing', async () => {
  const alone = await begin(says({ '/': [404, HTML] }).ask, [at('/')], [], false);
  assert.equal(alone.skipped, undefined);
  assert.equal(alone.blocked, '/ answers 404 and leads nowhere, and no workflow names another address to start from. Add a workflow whose start_path is a page.');
});

test('with no workflow, a page found in the code is a beginning', async () => {
  const bare = [404, HTML] as const; const go = (pages: Record<string, readonly [number, string, boolean?]>, listed: string[], workflows: string[] = []) => { const s = says(pages); return begin(s.ask, [at('/')], workflows.map(at), false, listed.map(at)).then((r) => ({ ...r, asked: s.asked })); };
  // One is enough: the others are found from it, or named.
  const site = await go({ '/': bare, '/login': [200, HTML], '/team': [200, HTML] }, ['/customers/[id]', '/login', '/team']);
  assert.deepEqual([site.starts, site.absent, site.asked], [[at('/login')], 404, ['/', '/login']]);
  const second = await go({ '/': bare, '/login': [403, HTML], '/feed': [200, JSON_], '/team': [200, HTML] }, ['/login', '/feed', '/team']);
  assert.deepEqual([second.starts, second.missing], [[at('/team')], ['Did not look at a page found in the code: /login answers 403.', 'Did not look at a page found in the code: /feed answers 200 with application/json.']]);
  assert.deepEqual((await go({ '/': bare, '/shop': [200, HTML] }, ['/shop/[[...rest]]'])).starts, [at('/shop')]);
  // What the workflows say comes first, and one that reads data hides no page.
  assert.deepEqual((await go({ '/': bare, '/admin': [200, HTML], '/login': [200, HTML] }, ['/login'], ['/admin'])).asked, ['/', '/admin']);
  assert.deepEqual((await go({ '/': bare, '/customers': [200, JSON_], '/login': [200, HTML] }, ['/login'], ['/customers'])).starts, [at('/login')]);
  // None of them answers with a page. Then nobody knows.
  const none = await go({ '/': [404, JSON_] }, ['/a', '/b', '/c', '/d', '/e', '/f']);
  assert.deepEqual([none.skipped, none.blocked], [undefined, '/ answers 404 and leads nowhere, and /a did not answer, /b did not answer, /c did not answer, /d did not answer and 2 more addresses are no better, so nobody can tell whether there is an interface.']);
});

test('data at the first address and no page anywhere is no interface', async () => {
  for (const [status, absent] of [[404, 404], [401, undefined]] as const) {
    const api = await begin(says({ '/': [status, JSON_] }).ask, [at('/')], [], false, []);
    assert.deepEqual([api.skipped, api.blocked, api.absent], [`/ answers ${status} with application/json, and no page was found in the code or in a workflow, so there is no interface to inspect.`, undefined, absent]);
  }
  assert.match((await begin(says({ '/': [404, 'text/plain'] }).ask, [at('/')], [], false)).skipped!, /no interface/);
  // A refusal in plain text is what a proxy or a development server says too.
  assert.match((await begin(says({ '/': [403, 'text/plain'] }).ask, [at('/')], [], false)).blocked!, /no workflow names another/);
  // A page that needs a value is a page all the same.
  for (const workflows of [[], [at('/customers')]]) {
    const shut = await begin(says({ '/': [404, JSON_], '/customers': [200, JSON_] }).ask, [at('/')], workflows, false, [at('/customers/[id]')]);
    assert.deepEqual([shut.skipped, shut.blocked], [undefined, '/ answers 404 and leads nowhere, and a page found in the code needs a value in its address: /customers/[id]. Add a workflow whose start_path is a page.']);
  }
});

test('a home page that is missing is a defect when the project says there is one', async () => {
  const pages = { '/': [404, HTML], '/customers': [200, JSON_] } as const;
  const starts = await begin(says(pages).ask, [at('/')], [at('/'), at('/customers')], false);
  assert.deepEqual(starts.observations.map((o) => [o.kind, o.severity, o.url, o.detail]), [['dead_link', 'defect', at('/'), '/ answers 404. A workflow of this project starts there.']]);
  assert.deepEqual([starts.skipped, starts.blocked, starts.absent, starts.starts], [undefined, undefined, undefined, [at('/')]]);
  const was = await begin(says(pages).ask, [at('/')], [at('/customers')], true);
  assert.equal(was.observations[0]?.detail, '/ answers 404. The code has a page there, or had one before this change.');
  assert.equal(was.skipped, undefined);
  // A page that leads on is still missing, and one that answers with text is as well.
  assert.equal((await begin(says({ '/': [404, HTML, true] }).ask, [at('/')], [at('/')], false)).observations.length, 1);
  const text = await begin(says({ '/': [404, 'text/plain'] }).ask, [at('/')], [at('/')], false);
  assert.deepEqual([text.observations.length, text.starts, text.skipped], [1, [], undefined]);
  // Refused is not missing: the person who looks may just not be let in.
  assert.equal((await begin(says({ '/': [403, HTML] }).ask, [at('/')], [at('/')], false)).observations.length, 0);
});

test('a page that is expected and cannot be looked at is said', async () => {
  // Refused with data: neither missing nor a page, and nothing else is known.
  for (const [workflows, home] of [[[at('/')], false], [[at('/'), at('/customers')], false], [[], true]] as [string[], boolean][]) {
    const r = await begin(says({ '/': [403, JSON_], '/customers': [200, JSON_] }).ask, [at('/')], workflows, home);
    assert.deepEqual([r.starts, r.skipped, r.blocked], [[], undefined, '/ answers 403 with application/json, so the page expected there could not be inspected.']);
  }
  // The code has a page there, and what answers is data.
  const data = await begin(says({ '/': [200, JSON_] }).ask, [at('/')], [], true);
  assert.deepEqual([data.skipped, data.blocked], [undefined, '/ answers 200 with application/json, so the page expected there could not be inspected.']);
  // A workflow may well start by reading data.
  assert.match((await begin(says({ '/': [200, JSON_] }).ask, [at('/')], [at('/')], false)).skipped!, /no interface to inspect/);
});

test('no answer of an application leaves nothing to look at without a word', async () => {
  const answers: (readonly [number, string, boolean?])[] = [];
  for (const status of [200, 401, 403, 404, 410, 418, 429, 500, 503]) for (const type of [HTML, JSON_, 'text/plain']) for (const leads of [true, false]) answers.push([status, type, leads]);
  for (const root of answers) for (const other of [undefined, ...answers]) for (const starts of [[], [at('/')], [at('/x')], [at('/'), at('/x')]]) for (const home of [true, false]) for (const listed of [[], [at('/x')], [at('/[id]')]]) {
    const r = await begin(says({ '/': root, ...(other ? { '/x': other } : {}) }).ask, [at('/')], starts, home, listed);
    assert.ok(r.starts.length > 0 || r.observations.length > 0 || r.skipped !== undefined || r.blocked !== undefined, JSON.stringify({ root, other, starts, home, listed }));
  }
});

// The same three applications, for real. The page a framework answers with when an address is
// missing has no viewport and nothing on it, which is what was reported as a defect.
const BARE = '<!doctype html><html lang="en"><head><title>Not Found</title></head><body><h1>Not Found</h1><p>The requested resource was not found on this server.</p></body></html>';
const PAGE = '<!doctype html><html lang="en"><head><title>Orders</title><meta name="viewport" content="width=device-width"><link rel="icon" href="data:,"></head><body style="font:16px sans-serif"><h1>Orders</h1><p>There are no orders yet.</p></body></html>';
async function inspected(pages: Record<string, string>, doc: Partial<UIJobDoc>, root = 200): Promise<UIReport> {
  const server = createServer((q, r) => {
    const body = pages[new URL(q.url!, 'http://x').pathname];
    if (root !== 200) { r.writeHead(root, { 'content-type': JSON_ }); r.end('{"error":"not found"}'); return; }
    r.writeHead(body === undefined ? 404 : 200, { 'content-type': body?.startsWith('[') ? JSON_ : HTML }); r.end(body ?? BARE);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  try {
    return await inspectUI({ baseURL: `http://127.0.0.1:${(server.address() as { port: number }).port}`, artifacts: '/tmp', personas: [], doc: { seed: 's', users: 0, maxWalks: 2, maxMs: 60_000, ...doc } });
  } finally { server.closeAllConnections(); server.close(); }
}
const DATA = '[{"name":"Alan Turing","spent_cents":0}]';

test('an application that only answers with data is not inspected', { timeout: 120_000 }, async () => {
  const r = await inspected({ '/customers': DATA }, { workflowStarts: ['/customers'] });
  assert.deepEqual([r.verdict, r.findings, r.homeMissing], ['skipped', [], 404], JSON.stringify(r, null, 1));
  assert.match(r.detail, /\/customers answers with application\/json rather than a page/);
});

test('a page only a workflow leads to is inspected', { timeout: 120_000 }, async () => {
  const r = await inspected({ '/customers': DATA, '/orders': PAGE }, { workflowStarts: ['/customers', '/orders'] });
  assert.deepEqual([r.verdict, r.pages, r.findings.filter((f) => f.severity === 'defect')], ['pass', ['/orders'], []], JSON.stringify(r, null, 1));
});

test('one of several services is told apart by what its code lists, without a workflow', { timeout: 180_000 }, async () => {
  const api = await inspected({}, {}, 404);
  assert.deepEqual([api.verdict, api.findings], ['skipped', []], JSON.stringify(api, null, 1));
  const site = await inspected({ '/orders': PAGE }, { routes: ['/orders', '/orders/[id]'] });
  assert.deepEqual([site.verdict, site.pages], ['pass', ['/orders']], JSON.stringify(site, null, 1));
  const shut = await inspected({}, { routes: ['/orders/[id]'] }, 404);
  assert.equal(shut.verdict, 'blocked'); assert.match(shut.detail, /needs a value in its address: \/orders\/\[id\]/);
});

test('a home page that a change broke is found', { timeout: 120_000 }, async () => {
  for (const doc of [{ workflowStarts: ['/', '/customers'] }, { workflowStarts: ['/customers'], home: true }, { workflowStarts: ['/customers'], routes: ['/'] }]) {
    const r = await inspected({ '/customers': DATA }, doc);
    assert.equal(r.verdict, 'fail', JSON.stringify(r, null, 1));
    assert.deepEqual(r.findings.filter((f) => f.kind === 'dead_link').map((f) => [f.url, f.severity]), [['/', 'defect']]);
  }
});

test('a missing home page with no other start is said, not passed', { timeout: 120_000 }, async () => {
  const r = await inspected({}, {});
  assert.equal(r.verdict, 'blocked'); assert.match(r.detail, /\/ answers 404 and leads nowhere, and no workflow names another address/);
});
