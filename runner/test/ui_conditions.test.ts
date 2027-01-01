import { after, before, describe, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { startDefectApp, DEFECTS, type DefectApp } from './fixtures/uidefects/server.ts';
import { limitCalls } from '../src/ui/limit.ts';
import { Watch } from '../src/ui/watch.ts';
import { find } from '../src/ui/control.ts';
import { judgeUnderFailure, readState, runCondition, type NetworkCondition, type PageState } from '../src/ui/conditions.ts';
import { newLines, saysEmpty, saysFailure, saysItBroke, saysLoading, saysSuccess } from '../src/ui/words.ts';
import { probe } from '../src/ui/probe.ts';
import { emptyWindow, tabOf, windowOf } from './fixtures/window.ts';

let browser: Browser;
let broken: DefectApp;
let healthy: DefectApp;
before(async () => { [browser, broken, healthy] = await Promise.all([chromium.launch(), startDefectApp(), startDefectApp([])]); });
after(async () => { await Promise.all([browser.close(), broken.close(), healthy.close()]); });

const open = async () => {
  const context = await emptyWindow(browser, { viewport: { width: 1280, height: 800 } });
  const pw = await tabOf(context); limitCalls(pw);
  const watch = await Watch.attach(context, pw);
  return { pw, watch, close: () => context.close() };
};
const under = async (app: DefectApp, page: string, condition: NetworkCondition) => runCondition({ open, url: `${app.url}/${page}`, condition, seed: 's', readText: (pw) => probe(pw, { touch: false }) });
const kinds = (r: { observations: readonly { kind: string }[] }) => [...new Set(r.observations.map((o) => o.kind))].sort();

describe('a request that fails', { concurrency: 5 }, () => {
  for (const [page, condition, want] of [
    ['stuck', 'api_error', ['stuck_loading']], ['false-success', 'api_error', ['false_success']], ['false-success', 'offline', ['false_success']],
    ['lost-input', 'api_error', ['lost_input']], ['lost-input', 'offline', ['lost_input']], ['stuck', 'api_hang', ['no_timeout']],
    ['raw-error', 'api_error', ['raw_error']],
  ] as const) {
    test(`/${page} under ${condition}`, async () => { assert.deepEqual(kinds(await under(broken, page, condition)), want); });
  }
  for (const page of DEFECTS) for (const condition of ['api_error', 'api_hang', 'offline'] as const) {
    test(`healthy /${page} under ${condition} reports nothing`, async () => { 
      const r = await under(healthy, page, condition);
      assert.deepEqual(r.observations, []);
      // A pass is only worth having where something was made to fail.
      const calls = /^(?:stuck|raw-error)$/.test(page) ? 'Opening' : /^(?:false-success|lost-input|double-submit)$/.test(page) ? 'Pressing' : undefined;
      if (calls && !(calls === 'Opening' && condition === 'offline')) assert.ok(!r.missing.some((m) => m.startsWith(calls) && m.includes('made no request')), r.missing.join('\n'));
    });
  }
});

describe('what a page does while nobody reads its console', { concurrency: 5 }, () => {
  const look = async (app: DefectApp, page: string, act?: (p: Awaited<ReturnType<typeof open>>) => Promise<void>) => {
    const p = await open();
    try { await p.pw.goto(`${app.url}/${page}`, { waitUntil: 'load' }); await act?.(p); await p.pw.waitForTimeout(300); return await p.watch.take(); } finally { await p.close(); }
  };
  const press = (name: string) => async (p: Awaited<ReturnType<typeof open>>) => { p.watch.did(`pressing "${name}"`); await (await find(p.pw, { name })).click(); };
  test('an error thrown after it said Saved', async () => {
    const r = await look(broken, 'crash', press('Save settings'));
    assert.deepEqual(kinds(r), ['uncaught_error']);
    assert.match(r.observations[0]!.detail, /while pressing "Save settings"/);
  });
  test('a script that never arrived', async () => assert.deepEqual(kinds(await look(broken, 'unhydrated')), ['script_failed']));
  test('a 500 nobody caused', async () => {
    const app = await startDefectApp([]);
    try { app.break(true); assert.deepEqual(kinds(await look(app, 'stuck')), ['server_error']); } finally { await app.close(); }
  });
  test('healthy pages', async () => {
    const [a, b, c] = await Promise.all([look(healthy, 'crash', press('Save settings')), look(healthy, 'unhydrated'), look(healthy, 'stuck')]);
    assert.deepEqual([...a.observations, ...b.observations, ...c.observations], []);
  });
  const inline = async (html: string) => { const p = await open(); try { await p.pw.route('http://app.test/', (r) => r.fulfill({ contentType: 'text/html', body: `<!doctype html><body>${html}` })); await p.pw.goto('http://app.test/'); await p.pw.waitForTimeout(700); return await p.watch.take(); } finally { await p.close(); } };
  test('a hydration failure is named as one', async () => assert.deepEqual(kinds(await inline('<script>setTimeout(()=>{throw new Error("Minified React error #418; visit react.dev")})</script>')), ['hydration_mismatch']));
  test('a page that jumps', async () => assert.deepEqual(kinds(await inline('<div id="a"></div><div style="height:500px;background:#ccc">Read me</div><script>setTimeout(()=>{a.style.height="400px"},200)</script>')), ['layout_shift']));
});

test('the judge, on plain readings', () => {
  const at = (text: string, more: Partial<PageState> = {}): PageState => ({ url: 'http://x/', text, busy: false, fields: {}, ...more });
  const get = [{ method: 'GET', path: '/api' }]; const post = [{ method: 'POST', path: '/api' }];
  const healthyPage = at('Orders\nOrder 1 is on its way to you\nOrder 2 arrived yesterday');
  const judge = (after: PageState, o: { name?: string; before?: PageState; failed?: typeof get; hung?: boolean } = {}) =>
    judgeUnderFailure(healthyPage, { ...(o.name ? { name: o.name } : {}), before: o.before ?? healthyPage, after, failed: o.failed ?? get, hung: o.hung ?? false }, 'x').map((f) => f.kind);
  assert.deepEqual(judge(at('')), ['blank_page']);
  assert.deepEqual(judge(at('Orders\nYou have no orders yet. Start by adding one to the list.')), ['false_empty']);
  assert.deepEqual(judge(at('Orders\nThis is the rest of the page, unchanged and calm')), ['silent_failure']);
  assert.deepEqual(judge(at('Orders\nWe could not load your orders. Try again.')), []);
  assert.deepEqual(judge(healthyPage), [], 'a background call that changes nothing people see is not a finding');
  assert.deepEqual(judge(healthyPage, { name: 'Save', failed: post }), ['silent_failure']);
  assert.deepEqual(judge(at(`${healthyPage.text}\nCould not save. Try again.`), { name: 'Save', failed: post }), []);
  assert.deepEqual(judge(healthyPage, { failed: [] }), [], 'nothing failed, so nothing is judged');
  assert.deepEqual(judge(at(healthyPage.text, { busy: true })), ['stuck_loading']);
});

test('each place that still loads is a part of the finding', async () => {
  const { c, pw } = await windowOf(browser);
  try {
    const parts = async (html: string) => {
      await pw.setContent(`<!doctype html><body>${html}`); const after = await readState(pw);
      const [f] = judgeUnderFailure({ ...after, text: 'Orders and people, all of them', busy: false }, { before: after, after: { ...after, text: after.text.includes('Loading') ? after.text : 'Orders' }, failed: [{ method: 'GET', path: '/api' }], hung: false }, 'x');
      assert.equal(f?.kind, 'stuck_loading'); return f.parts ?? [];
    };
    const spins = '<div class="spinner" style="width:20px;height:20px"></div>';
    const one = await parts(`<main><section>${spins}</section><section>Rows</section></main>`); const other = await parts(`<main><section>People</section><section>${spins}</section></main>`); const both = await parts(`<main><section>${spins}</section><section>${spins}</section></main>`);
    assert.equal(one.length, 1); assert.notDeepEqual(one, other); assert.deepEqual(both, [...one, ...other]);
    assert.deepEqual(await parts('<p>Loading people</p><p>Loading rows</p>'), ['Loading people', 'Loading rows']);
    assert.deepEqual(await parts('<p>Loading people</p><p>Please wait</p>'), ['Please wait', 'Loading people']);
  } finally { await c.close(); }
});

test('words, on both sides', () => {
  const yes = (f: (t: string) => boolean, ...t: string[]) => t.forEach((s) => assert.ok(f(s), s));
  const no = (f: (t: string) => boolean, ...t: string[]) => t.forEach((s) => assert.ok(!f(s), s));
  yes(saysFailure, 'We couldn\u2019t load that', 'Something went wrong', 'Try again', 'Error 500', 'You are offline', 'Not saved');
  no(saysFailure, 'No errors', '0 errors found', 'Failed payments', 'Profile saved.', 'Orders');
  yes(saysItBroke, 'We couldn\u2019t load that', 'Failed to load orders', 'Loading failed', 'Something went wrong', 'An error occurred', 'Orders cannot be loaded', 'Error 500');
  no(saysItBroke, 'We couldn\u2019t find any orders', 'You can\u2019t see invoices', 'No errors', 'Failed payments', 'Not available', 'Try again', 'Orders');
  yes(saysSuccess, 'Profile saved.', 'Thank you!', 'Order placed', 'Successfully updated');
  no(saysSuccess, 'Unsaved changes', 'Not saved', 'Could not be saved. Try again', 'Not yet sent', 'Save');
  yes(saysLoading, 'Loading...', 'Orders\nLoading orders...\nHome', 'Please wait', 'Saving\u2026');
  no(saysLoading, 'Loading dock hours', 'Loading and unloading is on the left', 'Downloading is easy');
  yes(saysEmpty, 'No orders yet', '0 results', 'Nothing here', 'You have no projects', 'Your cart is empty');
  no(saysEmpty, '3 results', 'No problem', 'There is no charge');
  assert.equal(newLines('a\nb', 'a\nb\nc'), 'c');
});

// Every kind of field, because one that throws used to leave all of them empty.
test('a form is filled in, whatever its fields are', async () => {
  const p = await open(); const { fillForm } = await import('../src/ui/conditions.ts');
  try {
    await p.pw.setContent(`<form>${['text', 'email', 'tel', 'url', 'number', 'password', 'search', 'date', 'time', 'datetime-local', 'month', 'week'].map((t) => `<label>${t} <input type="${t}" name="${t}"></label>`).join('')}<label>Note <textarea name="note"></textarea></label><label>Plan <select name="plan"><option value="">Choose</option><option>Team</option></select></label><label>Postcode <input name="postcode" aria-describedby="h"></label><p id="h">For example LS6 2AB</p><label>People <input name="people" inputmode="numeric"></label></form>`);
    await fillForm(p.pw, 's');
    const got = await p.pw.evaluate(() => Object.fromEntries(new FormData(document.forms[0]!)) as Record<string, string>);
    assert.deepEqual(Object.entries(got).filter(([, v]) => v === '').map(([k]) => k), []);
    assert.equal(got['postcode'], 'LS6 2AB');
    assert.match(got['people']!, /^\d+$/);
  } finally { await p.close(); }
});

test('almost nothing on the page, and whose doing that is', () => {
  const page = (text: string, more: Partial<PageState> = {}): PageState => ({ url: 'http://app.test/', text, busy: false, fields: {}, ...more });
  const healthy = page('Invoices '.repeat(60)); const failed = [{ method: 'GET', path: '/api/me' }];
  const said = (after: PageState, hung: boolean) => judgeUnderFailure(healthy, { name: 'Next', before: healthy, after, failed, hung }, 'it failed').map((o) => o.kind);
  assert.deepEqual(said(page(''), false), ['blank_page']);
  assert.deepEqual(said(page('', { url: 'chrome-error://chromewebdata/' }), false), [], 'the browser says there is no connection');
  assert.deepEqual(said(page('Invoices'), false), ['blank_page'], 'a title and nothing under it');
  assert.deepEqual(said(page('Server Error (500)'), false), [], 'short, and it says what happened');
  assert.deepEqual(said(page('Loading'), true), ['no_timeout'], 'still waiting, with a word and a mark');
  assert.deepEqual(said(page(''), true), ['blank_page'], 'still waiting, with nothing at all');
  assert.deepEqual(said(page('Loading'), false), ['stuck_loading'], 'the answer came, and it still says so');
  assert.deepEqual(said(page('Username\nPassword\nLogin', { fields: { Username: '', Password: '' } }), false), [], 'it asks to sign in, which is a page');
  const search = { fields: { Search: '' } };
  assert.deepEqual(judgeUnderFailure({ ...healthy, ...search }, { before: healthy, after: page('Invoices', search), failed, hung: false }, 'it failed').map((o) => o.kind), ['blank_page'], 'a field that is always there says nothing');
});

// A slow machine shows the word Loading for longer. The page has a message, and
// the check has to wait for it. The one that never says more is stuck.
test('a page that says it is loading is looked at until it says something else', { timeout: 120_000 }, async () => {
  const kinds = async (late: number | undefined) => {
    const r = await runCondition({ url: 'http://app.test/', condition: 'api_error', seed: 's', open: async () => {
      const { c, pw } = await windowOf(browser); limitCalls(pw);
      await pw.route('http://app.test/**', (x) => (x.request().url().includes('/api') ? x.fulfill({ contentType: 'application/json', body: '{}' }) : x.fulfill({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,"><main id="m" role="status">Loading</main><script>fetch('/api/me').then((r)=>{if(r.ok)m.textContent='Choose how you want to begin. '.repeat(12);else ${late === undefined ? '0' : `setTimeout(()=>{m.textContent='We could not load how you may begin. Wait a moment and try again.'},${late})`}})</script>` })));
      return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
    } });
    return r.observations.map((o) => o.kind);
  };
  const [slow, never] = await Promise.all([kinds(6_000), kinds(undefined)]);
  assert.deepEqual([slow, never], [[], ['stuck_loading']]);
});

// Seen on a real application: with every request failing it sends its visitor to
// the page to sign in, and in between there is nothing on the page.
test('a page on its way to another is not a blank one', { timeout: 120_000 }, async () => {
  const kinds = async (then: string) => {
    const r = await runCondition({ url: 'http://app.test/', condition: 'api_error', seed: 's', open: async () => {
      const { c, pw } = await windowOf(browser); limitCalls(pw);
      const html = (body: string) => ({ contentType: 'text/html', body: `<!doctype html><title>x</title><link rel="icon" href="data:,">${body}` });
      await pw.route('http://app.test/**', (x) => {
        const { pathname } = new URL(x.request().url());
        if (pathname.startsWith('/api')) return x.fulfill({ contentType: 'application/json', body: '{}' });
        if (pathname === '/login') return x.fulfill(html(`<main id="m"></main><script>setTimeout(()=>{m.innerHTML='<label>Username <input></label><label>Password <input type="password"></label><button>Login</button>'},4000)</script>`));
        return x.fulfill(html(`<main id="m">${'<p>Orders that are on their way to you.</p>'.repeat(9)}<button onclick="ask()">Links</button></main><script>const ask=()=>fetch('/api/links').then((r)=>{if(!r.ok){m.textContent='';${then}}})</script>`));
      });
      return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
    } });
    assert.ok(!r.missing.some((m) => m.startsWith('Pressing') || m.startsWith('Could not press')), r.missing.join('\n'));
    return r.observations.map((o) => o.kind);
  };
  const [moves, says, stays] = await Promise.all([kinds("location.href='/login'"), kinds("setTimeout(()=>{m.textContent='We could not open your links. Try again.'},4000)"), kinds('')]);
  assert.deepEqual([moves, says, stays], [[], [], ['blank_page']]);
});

test('a password that is gone after a sign in failed is ordinary, and an address that is gone is not', () => {
  const page = (text: string, fields: Record<string, string>): PageState => ({ url: 'http://app.test/', text, busy: false, fields, again: ['Password'] });
  const before = page('Log in', { Email: 'ada@example.test', Password: 'x' });
  const said = (fields: Record<string, string>) => judgeUnderFailure(before, { name: 'Log in', before, after: page('Log in\nCould not log in. Try again.', fields), failed: [{ method: 'POST', path: '/login' }], hung: false }, 'it failed').map((o) => o.kind);
  assert.deepEqual([said({ Email: 'ada@example.test', Password: '' }), said({ Email: '', Password: '' })], [[], ['lost_input']]);
});
