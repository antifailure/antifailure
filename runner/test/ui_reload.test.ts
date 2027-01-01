import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { limitCalls } from '../src/ui/limit.ts';
import { mapFlows } from '../src/ui/map.ts';
import { alike, undone } from '../src/ui/reload.ts';
import { use } from '../src/ui/use.ts';
import { Watch } from '../src/ui/watch.ts';
import { windowOf } from './fixtures/window.ts';

let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

interface Page { readonly title: string; readonly body: string; readonly script?: string; readonly lateMs?: number }
/** visit takes the one step from the start page and opens its address again. step is
 *  what the application draws by itself, and again what the server sends. */
async function visit(step: Page, again: Page, to = '/environments', unsaid: string[] = []): Promise<{ kind: string; detail: string }[]> {
  const html = (p: Page) => `<!doctype html><html lang="en"><head><title>${p.title}</title><link rel="icon" href="data:,"></head><body>${p.body}<script>${p.script ?? ''}</script></body></html>`;
  // As a script on a page has to write a text: no "<" that could end the script.
  const js = (text: string) => JSON.stringify(text).replace(/[<>\u2028\u2029]/g, (c) => `\\u${c.charCodeAt(0).toString(16).padStart(4, '0')}`);
  const start = html({ title: 'Home', body: '<div id="m"><p>Everything is quiet.</p><p>Two people are here.</p></div><button id="g">Go on</button>', script: `g.onclick=()=>{history.pushState({},'',${js(to)});setTimeout(()=>{document.title=${js(step.title)}},${step.lateMs ?? 0});document.body.innerHTML=${js(step.body)}}` });
  const open = async () => {
    const { c, pw } = await windowOf(browser); limitCalls(pw);
    await pw.route('http://app.test/**', (r) => { const u = new URL(r.request().url()); return r.fulfill({ contentType: 'text/html; charset=utf-8', body: u.pathname + u.search === to ? html(again) : start }); });
    return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
  };
  const map = await mapFlows({ open, starts: ['http://app.test/'], seed: 's', maxMs: 120_000 });
  const state = map.states.find((s) => s.path.length === 1 && s.url === `http://app.test${to}`); assert.ok(state, `only found ${map.states.map((s) => s.place).join()}. ${map.missing.join(' ')}`);
  const said = await use({ open, state, seed: 's' }); unsaid.push(...said.missing);
  return said.observations.filter((x) => x.kind === 'lost_on_reload').map(({ kind, detail }) => ({ kind, detail }));
}
const LIST = '<p>Staging runs the newest build.</p><p>Preview waits for a push.</p>';

test('the same page under a longer title, in front or behind, or one that is written late, has lost nothing', async () => {
  const step = { title: 'Environments', body: LIST };
  const [behind, front, late, slow] = await Promise.all([
    visit(step, { title: 'Environments \u00b7 Antifailure', body: LIST }), visit(step, { title: 'Antifailure | Environments', body: LIST }),
    visit(step, { title: 'Loading', body: LIST, script: "setTimeout(()=>{document.title='Environments'},800)" }),
    visit(step, { title: 'Environments', body: '<div id="d"><p>Everything is quiet.</p></div>', script: `setTimeout(()=>{d.innerHTML=${JSON.stringify(LIST).replaceAll('<', '\\u003c')}},1500)` }),
  ]);
  assert.deepEqual([behind, front, late, slow], [[], [], [], []]);
});

test('an opened record, a tab and a filter that are gone after a reload are lost, whatever the title says', async () => {
  const list = { title: 'Orders', body: '<div id="m"><p>Everything is quiet.</p><p>Two people are here.</p></div><button id="g">Go on</button>' };
  const [record, tab, filter] = await Promise.all([
    visit({ title: 'Orders', body: '<p>Order for a chair</p><p>Sent on Monday</p>' }, list, '/orders?open=17'),
    visit({ title: 'Account', body: '<h1>Security</h1><p>Your sign in methods.</p>' }, { title: 'Account', body: '<h1>Account</h1><p>Everything is quiet.</p><p>Two people are here.</p>' }, '/account?tab=security'),
    visit({ title: 'Home', body: '<div id="m"><p>Two people are here.</p></div>' }, list, '/?only=people'),
  ]);
  for (const r of [record, tab, filter]) assert.equal(r.length, 1, JSON.stringify([record, tab, filter]));
  assert.match(record[0]!.detail, /shows "Order for a chair"\. Opening that address again shows "Everything is quiet\."/);
  assert.match(tab[0]!.detail, /shows "Security"\. Opening that address again shows "Account"/);
});

test('a page that is still loading after a reload is waited for, and one that never ends is not judged', async () => {
  const step = { title: 'Environments', body: LIST }; const unsaid: string[] = []; const waited: string[] = []; const spins = '<div class="spinner" style="width:20px;height:20px"></div>';
  const slow = (body: string) => ({ title: 'One moment', body, script: `setTimeout(()=>{document.title='Environments';document.body.innerHTML=${JSON.stringify(LIST).replaceAll('<', '\\u003c')}},9000)` });
  const [words, spinner, never, back] = await Promise.all([
    visit(step, slow('<p>Loading</p>'), '/environments', waited), visit(step, slow(spins), '/environments', waited), visit(step, { title: 'One moment', body: '<p>Loading</p>' }, '/environments', unsaid),
    visit({ title: 'Home', body: '<div id="m"><p>Two people are here.</p></div>' }, { title: 'Home', body: `<div id="m"><p>Everything is quiet.</p><p>Two people are here.</p></div><button id="g">Go on</button>${spins}` }, '/?only=people'),
  ]);
  assert.deepEqual([words, spinner, never], [[], [], []]);
  assert.doesNotMatch(waited.join('\n'), /still loading/, 'nine seconds were not waited for');
  assert.match(unsaid.join('\n'), /it was still loading 30 seconds after it was opened again/);
  assert.equal(back.length, 1, 'a spinner somewhere hides that the filter is lost');
});

test('new words each time are news, and new words under another name are another page', async () => {
  const [late, news, other] = await Promise.all([
    // Its title comes 800 ms after its words, on the step and on the reload.
    visit({ title: 'News', lateMs: 800, body: '<p>A bridge is open again.</p><p>Rain by the evening.</p>' }, { title: 'One moment', body: '<p>The library has new hours.</p><p>Wind from the west.</p>', script: "setTimeout(()=>{document.title='News \u00b7 Town'},800)" }),
    visit({ title: 'News', body: '<p>A bridge is open again.</p><p>Rain by the evening.</p>' }, { title: 'News', body: '<p>The library has new hours.</p><p>Wind from the west.</p>' }),
    visit({ title: 'Security', body: '<h1>Security</h1><p>Your sign in methods.</p>' }, { title: 'Overview', body: '<h1>Overview</h1><p>Your plan ends in May.</p>' }, '/account?tab=security'),
  ]);
  assert.deepEqual([news, late], [[], []], JSON.stringify([news, late])); assert.equal(other.length, 1, JSON.stringify(other)); assert.match(other[0]!.detail, /shows "Security"\. Opening that address again shows "Overview"/);
  for (const [a, b] of [['Environments', 'Environments \u00b7 Antifailure'], ['Antifailure | Environments', 'Environments'], ['Orders - Shop', 'orders']]) assert.ok(alike(a!, b!), `${a} ${b}`);
  for (const [a, b] of [['Environments', 'Environment variables'], ['Security', 'Overview'], ['', 'Overview']]) assert.ok(!alike(a!, b!), `${a} ${b}`);
});

test('a page that says one other line each time has lost nothing', () => {
  assert.equal(undone('Home\nQuiet', 'Orders\nA chair\nA desk\nTip: press K', 'Orders\nA chair\nA desk\nTip: press J'), undefined);
  assert.equal(undone('Home', 'Orders\nUpdated 2 seconds ago', 'Orders\nUpdated 5 seconds ago'), undefined);
  assert.deepEqual(undone('Home', 'Orders\nA chair', 'Home'), { gone: 'Orders', back: 'Home', sure: true });
});
