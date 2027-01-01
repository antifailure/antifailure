import { test, type TestContext } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { Session } from '../src/browser.ts';
import { endsBy, explore, type Goal } from '../src/explore.ts';
import { prompt } from '../src/model.ts';
import { SIGNS_OUT, submitters, withNames } from '../src/names.ts';
import { inspectUI } from '../src/ui/inspect.ts';
import { begin } from '../src/ui/start.ts';
import { anchored, DeterministicPlanner, freshIdentity, type Action, type Snapshot } from '../src/workflow.ts';

const LIMIT = { timeout: 240_000 };
const PIXEL = `src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg'/%3E" width="20" height="20"`;

/** serve answers with pages by path, and remembers every address that was asked. */
async function serve(t: TestContext, pages: (path: string, cookie: string) => { readonly body: string; readonly set?: string; readonly to?: string }) {
  const asked: string[] = [];
  const server = createServer((q, r) => {
    const path = new URL(q.url!, 'http://x').pathname; asked.push(path);
    const p = pages(path, q.headers.cookie ?? '');
    r.writeHead(p.to ? 302 : 200, { 'content-type': 'text/html', ...(p.set ? { 'set-cookie': p.set } : {}), ...(p.to ? { location: p.to } : {}) }); r.end(p.body);
  });
  await new Promise<void>((ok) => server.listen(0, '127.0.0.1', ok));
  t.after(() => { server.closeAllConnections(); server.close(); });
  return { asked, url: `http://127.0.0.1:${(server.address() as { port: number }).port}` };
}
const did = (asked: readonly string[]) => asked.filter((p) => p.startsWith('/did/')).map((p) => p.slice(5));

/** Each kind of control, what the browser calls it, and what is told when it is pressed. */
const CONTROLS: readonly (readonly [name: string, what: string, html: string])[] = [
  ['Logout', 'content', `<button title="Logged in as Bob" DID>Logout</button>`],
  ['Send application', 'value', `<form onsubmit="return false"><input type="submit" value="Send application" DID></form>`],
  ['Pay now', 'labelledby', `<span id="l">Pay now</span><button aria-labelledby="l" aria-label="Button" title="Checkout" DID>x</button>`],
  ['Open settings', 'alt', `<button title="Gear" DID><img alt="Open settings" ${PIXEL}></button>`],
  ['Refresh', 'title', `<button title="Refresh" DID><svg width="20" height="20"></svg></button>`],
  ['Print', 'arialabel', `<button aria-label="Print" title="Paper" DID>P</button>`],
  ['Search', 'svgtitle', `<button title="Glass" DID><svg width="20" height="20"><title>Search</title></svg></button>`],
  ['Members', 'font', `<style>.i::before{content:"\\f0c0"}</style><button title="Members" DID><i class="i"></i></button>`],
  ['Save draft', 'hidden', `<button DID><span aria-hidden="true">*</span><span style="display:none">Busy</span><b>Save</b><div>draft</div></button>`],
];
const BOARD = `<!doctype html><title>Board</title><main>${CONTROLS.map(([, what, html]) => html.replace('DID', `onclick="fetch('/did/${what}')"`)).join('\n')}<button><svg width="20" height="20"></svg></button></main>`;

test('a control is offered by the name the browser gives it, and can be pressed by that name', LIMIT, async (t) => {
  const { asked, url } = await serve(t, () => ({ body: BOARD }));
  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-names-')) });
  try {
    await session.page().goto(`${url}/`);
    const seen = await session.snapshot();
    for (const [name, what] of CONTROLS) assert.ok(seen.controls.includes(name), `${what}: "${name}" is missing from ${seen.controls.join(', ')}`);
    assert.equal(seen.controls.length, CONTROLS.length, seen.controls.join(', '));
    assert.equal(seen.unnamed, 1, 'only the button that says nothing anywhere has no name');
    assert.deepEqual(seen.submits, ['Send application']);
    assert.ok(seen.also?.['Logout']?.includes('Logged in as Bob'), JSON.stringify(seen.also));
    for (const [name, what] of CONTROLS) {
      asked.length = 0; await session.page().click(anchored(name));
      assert.deepEqual(did(asked), [what], `pressing "${name}"`);
    }
  } finally { await session.close('names').catch(() => undefined); }
});

test('a desktop window is told which of its buttons send a form, by their names', LIMIT, async () => {
  const browser = await chromium.launch();
  try {
    const pw = await browser.newPage();
    await pw.setContent(`<form><input type="submit" value="Sign in"><button title="Sends it">Send</button><button type="button">Help</button><button disabled>Later</button></form>`);
    assert.deepEqual(await pw.evaluate(withNames(submitters)), ['Sign in', 'Send']);
  } finally { await browser.close(); }
});

test('an address that signs out is told from a page about it', () => {
  for (const yes of ['/logout', '/users/sign_out', '/auth/log-off', '/logout.php', '/logout?next=/', 'http://x.test/signout/', '/session?action=logout', '/session?logout=1']) assert.ok(SIGNS_OUT.test(yes), yes);
  for (const no of ['/', '/help/how-to-log-out', '/logouts', '/docs/logout-guide', '/settings/sessions', '/blog/signoffs-in-review', '/login?next=/logout', '/catalog/output', '/session?action=login']) assert.ok(!SIGNS_OUT.test(no), no);
});

test('what else a control is called decides whether it is left alone, and the model is asked the same question', () => {
  const page: Snapshot = { url: '/', title: '', fields: [], controls: ['Go', 'Bob', 'Plans', 'constructor'], submits: [], unnamed: 0, text: '' };
  const also = { Go: ['Delete project'], Bob: ['/logout'], Plans: ['/plans', 'All plans'] };
  assert.deepEqual(page.controls.map((c) => endsBy({ also }, c)), ['Delete project', '/logout', undefined, undefined]);
  const task = { name: 'w', description: 'd', expect: ['e'] };
  assert.equal(prompt(task, { ...page, also }, []), prompt(task, page, []));
});

/** An application where a sign out ends the session for good, for every window. */
const office = (nav: string, path = '/') => {
  let ended = false;
  return { ended: () => ended, pages: (at: string, cookie: string) => {
    if (at === '/logout') { ended = true; return { body: '', to: '/' }; }
    if (at.startsWith('/did/')) return { body: '' };
    if (ended) return { body: '<!doctype html><title>Sign in</title><h1>Sign in</h1><p>Your session has ended.</p>' };
    const main = at === '/plans' ? '<h1>Plans</h1><p>Two plans to choose from.</p>' : `<h1>Office</h1><p>Everything is in order.</p>`;
    return { set: cookie ? '' : 'sid=1', body: `<!doctype html><html lang="en"><meta name="viewport" content="width=device-width, initial-scale=1"><title>Office</title><style>a, button { display: inline-block; min-width: 48px; min-height: 48px; margin: 8px; }</style><nav>${at === path || path === '*' ? nav : ''}<a href="/">Home</a> <a href="/plans">Plans</a></nav><main>${main}</main></html>` };
  } };
};

test('an exploration does not sign itself out, whatever the button is called besides', LIMIT, async (t) => {
  const goal: Goal = { name: 'look', goal: 'Read the quarterly invoice archive.', seed: 'names', maxSteps: 12 };
  for (const [nav, said] of [
    [`<button title="Logged in as Bob" onclick="location.href='/logout'">Logout</button>`, 'Did not press "Logout" on '],
    [`<button aria-label="Bob" title="Sign out" onclick="location.href='/logout'">B</button>`, ', which is also called "Sign out": it looks'],
    [`<a href="/logout?from=menu">Bob</a>`, ', which leads to /logout: it looks'],
    [`<form action="/logout"><button>Leave</button></form>`, ', which leads to /logout: it looks'],
    [`<button title="Bob" onclick="location.href='/logout'">Log off</button>`, 'Did not press "Log off" on '],
  ] as const) {
    const app = office(nav, '*'); const { asked, url } = await serve(t, app.pages);
    const [r] = await explore({ baseURL: url, artifacts: mkdtempSync(join(tmpdir(), 'af-names-')), goals: [goal], personas: [{ name: 'visitor', email: 'visitor@example.test', login: 'none' }] });
    assert.equal(app.ended(), false, `${nav}: ${r!.steps.join(' | ')}`);
    assert.ok(asked.includes('/plans'), `the control: the rest is explored: ${asked.join()}`);
    assert.ok(r!.missing.some((m) => m.includes(said)), `${said} is not in ${r!.missing.join('\n')}`);
  }
});

for (const [by, nav, called] of [
  ['a link', `<a href="/logout">Bob</a> `, 'Bob'],
  ['a form', `<form action="/logout"><button>Leave</button></form>`, 'Leave'],
  ['a form with a field', `<form action="/logout"><label>Why <input name="why"></label><button>Go</button></form>`, 'Go'],
  ['a button with an address of its own', `<form action="/plans"><button formaction="/logout">Leave</button></form>`, 'Leave'],
] as const) test(`the page checks do not end the session they use by ${by}, and still visit the pages about it`, LIMIT, async (t) => {
  const app = office(`${nav}<a href="/docs/logout-guide">Guide</a> <a href="/settings/sessions">Sessions</a> `); const { asked, url } = await serve(t, app.pages);
  const r = await inspectUI({ baseURL: url, artifacts: tmpdir(), personas: [], doc: { seed: 's', users: 2, maxWalks: 4, maxMs: 40_000 } });
  assert.equal(app.ended(), false, `it was used: ${asked.join()}`);
  for (const page of ['/plans', '/docs/logout-guide', '/settings/sessions']) assert.ok(asked.includes(page), `${page} is looked at: ${[...new Set(asked)].join()}`);
  assert.ok(r.map.refused.some((m) => m.startsWith(`"${called}" on /`) && m.endsWith('which leads to /logout')), `nothing says it was left alone: ${r.map.refused.join('\n')}`);
  assert.equal(r.findings.filter((f) => f.control === called).map((f) => `${f.kind}: ${f.detail}`).join('\n'), '', 'one that was left alone is not a defect');
});

test('a task does not press the button that signs out, unless it is about that', async () => {
  const page: Snapshot = { url: '/', title: '', fields: [], controls: ['Logout', 'Star'], submits: ['Logout'], unnamed: 0, text: '' };
  const next = (description: string, over: Partial<Snapshot> = {}, history: Action[] = []) => new DeterministicPlanner(freshIdentity('s')).next({ name: 'w', description, expect: ['e'] }, { ...page, ...over }, history);
  const pressed = async (...a: Parameters<typeof next>) => { const d = await next(...a); return d.kind === 'click' ? d.control.source : d.kind; };
  const typed: Action[] = [{ kind: 'fill', field: /^Search$/i, value: 'x', why: '' }];
  assert.equal(await pressed('Put a story aside.'), 'stuck');
  assert.equal(await pressed('Star a story.'), '^Star$');
  assert.equal(await pressed('Star a story.', {}, typed), '^Star$', 'also once something was typed');
  assert.equal(await pressed('Put a story aside.', { controls: ['Bob'], submits: ['Bob'], also: { Bob: ['/logout'] } }), 'stuck');
  assert.equal(await pressed('Put a story aside.', { submits: ['Logout', 'Find'] }), '^Find$');
  assert.equal(await pressed('Sign in, then check that logging out works.'), '^Logout$');
});

test('an inspection does not begin at an address that signs out, and says so', async () => {
  const asked: string[] = [];
  const ask = async (url: string) => { const path = new URL(url).pathname; asked.push(path); return { url, status: path === '/' ? 404 : 200, type: 'text/html', leads: false }; };
  const all = (...p: string[]) => p.map((x) => `http://x${x}`);
  const flows = await begin(ask, all('/'), all('/logout', '/orders'), false);
  assert.deepEqual([asked, flows.starts], [['/', '/orders'], all('/orders')]);
  assert.deepEqual(flows.missing, ['Did not look at a page a workflow starts from: /logout signs out by being opened.']);
  asked.length = 0;
  const listed = await begin(ask, all('/'), [], false, all('/users/sign_out', '/orders'));
  assert.deepEqual([asked, listed.starts], [['/', '/orders'], all('/orders')]);
  assert.deepEqual(listed.missing, ['Did not look at a page found in the code: /users/sign_out signs out by being opened.']);
});
