import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { chromium, type Browser } from 'playwright';
import { question, shows, type Met } from '../src/ui/asked.ts';
import { habits } from '../src/ui/habits.ts';
import { limitCalls } from '../src/ui/limit.ts';
import { population } from '../src/ui/population.ts';
import { probe } from '../src/ui/probe.ts';
import type { OpenOptions, UIKind, UIObservation } from '../src/ui/types.ts';
import { Watch, wayTo } from '../src/ui/watch.ts';
import { windowOf } from './fixtures/window.ts';

// One line of the report can stand for several faults. Each test holds a page as it was
// before a change against the page after it, both read by a real browser.
let browser: Browser;
before(async () => { browser = await chromium.launch(); });
after(() => browser.close());

const AT = 'http://app.test/board';
async function open(body: string, files: Readonly<Record<string, string>> = {}, o?: Partial<OpenOptions>) {
  const { c, pw } = await windowOf(browser, { viewport: { width: o?.viewport?.width ?? 800, height: 900 } }); limitCalls(pw);
  await pw.route('http://app.test/**', (r) => { const file = files[new URL(r.request().url()).pathname]; return r.fulfill(file === undefined ? { contentType: 'text/html', body: `<!doctype html><html lang="en"><title>Board</title><link rel="icon" href="data:,"><body>${body}</body></html>` } : { contentType: 'text/javascript', body: file }); });
  return { pw, watch: await Watch.attach(c, pw), close: () => c.close() };
}
const from = { by: 'check', check: 'on laptop', state: { id: 'a', place: '/board', url: AT, title: 'Board', path: [], start: AT } } as const;
const metOf = (all: readonly UIObservation[]): Met[] => all.map((o) => ({ o, viewport: 'laptop', origin: from }));
async function seen(body: string, kind: UIKind): Promise<UIObservation[]> {
  const p = await open(body); try { await p.pw.goto(AT); return (await probe(p.pw, { touch: true })).observations.filter((o) => o.kind === kind); } finally { await p.close(); }
}
/** covers is whether what the old page has is all that the new page has. */
function covers(was: readonly UIObservation[], now: readonly UIObservation[]): boolean {
  assert.ok(was.length > 0, 'the old page has the fault'); assert.ok(now.length > 0, 'the new page has the fault');
  const ask = question(metOf(now), 'http://app.test', 's')!; return ask.sights.every((s) => shows(ask, s, metOf(was), 's'));
}
const held = async (kind: UIKind, cases: readonly (readonly [string, string, string, boolean])[]) => { for (const [what, was, now, old] of cases) assert.equal(covers(await seen(was, kind), await seen(now, kind)), old, what); };

const cards = (...values: readonly string[]) => `<div>${values.map((v, i) => `<section><h2>Card ${i}</h2><p>${v}</p></section>`).join('')}</div>`;
const table = (...rows: readonly (readonly string[])[]) => `<table>${rows.map((r) => `<tr>${r.map((v) => `<td>${v}</td>`).join('')}</tr>`).join('')}</table>`;
const N = 'NaN'; const B = '<b>NaN</b>';

test('a second value that never arrived is new, and the old one is old wherever it stands now', { timeout: 120_000 }, async () => {
  await held('placeholder_text', [
    ['a second card', cards(N, '12'), cards(N, N), false],
    ['a third card of four', cards(N, N, '12', '7'), cards(N, N, N, '7'), false],
    ['nothing changed', cards(N, '12'), cards(N, '12'), true],
    ['a card added above', cards(N, '12'), cards('7', N, '12'), true],
    ['drawn in another order', cards(N, '12', N), cards('12', N, N), true],
    ['one of two mended', cards(N, N, '1'), cards('1', N, '1'), true],
  ]);
});
test('rows of a list that all have one fault are one fault, and one more row or column with it is new', { timeout: 120_000 }, async () => {
  const rows = (n: number, ...cells: string[]) => table(...Array.from({ length: n }, () => cells)); const box = (...n: number[]) => n.map((x) => `<div id="row-${x}">${N}</div>`).join('');
  await held('placeholder_text', [
    ['one more row', rows(2, 'a', N), rows(3, 'a', N), true], ['a list of one row', rows(1, 'a', N), rows(3, 'a', N), true], ['fewer rows', rows(3, 'a', N), rows(2, 'a', N), true], ['a long list', rows(5, 'a', N), rows(9, 'a', N), true],
    ['one more box in a list without a table', cards(N, N), cards(N, N, N), true],
    ['a second row of three', table(['a', N], ['b', '1'], ['c', '2']), table(['a', N], ['b', N], ['c', '2']), false],
    ['a long list with one good row', table(['a', '1'], ...Array(4).fill(['b', N]) as string[][]), table(['a', '1'], ...Array(6).fill(['b', N]) as string[][]), true],
    ['two values in each row', rows(1, 'a', `${N}<!-- -->${N}`), rows(2, 'a', `${N}<!-- -->${N}`), true], ['one more box with a number for a name', box(1, 2), box(1, 2, 3), true],
    ['a third column of one row', rows(1, B, B), rows(1, B, B, B), false], ['a second column', rows(2, N, '1'), rows(2, N, N), false], ['a second column of a long list', rows(6, N, '1'), rows(6, N, N), false],
  ]);
});
test('raw errors and controls of one name are counted as well', { timeout: 120_000 }, async () => {
  const broke = 'TypeError: rows is undefined'; await held('raw_error', [['a second error text', cards(broke, 'fine'), cards(broke, broke), false], ['the same one', cards('fine', broke), cards(broke, 'fine'), true]]);
  const open = (covered: boolean) => `<section style="position:relative;height:60px"><button>Open</button>${covered ? '<div style="position:absolute;inset:0;background:#eee">Loading</div>' : ''}</section>`;
  const close = '<section><button>Close</button></section>'; const list = (...c: boolean[]) => c.map(open).join('');
  await held('control_covered', [['a second button', list(true, false), list(true, true), false], ['a button added above', list(true, false), list(false, true, false), true], ['one more in a list', list(true, true) + close, list(true, true, true) + close, true]]);
  const cut = (...widths: number[]) => widths.map((w) => `<div style="width:${w}px;overflow:hidden;white-space:nowrap"><span>Waiting for approval</span></div>`).join('');
  await held('text_clipped', [['a second cut text', cut(60, 400), cut(60, 60), false], ['the same one', cut(60, 400), cut(400, 60), true], ['one more in a list', `${cut(60, 60)}<div><span>Done</span></div>`, `${cut(60, 60, 60)}<div><span>Done</span></div>`, true], ['two that are cut by different amounts', cut(60, 120, 400), cut(60, 120, 400), true]]);
  const dialog = (fits: boolean) => `<div role="dialog" style="position:relative;width:300px;height:60px;overflow:hidden"><p>Text</p><button style="position:absolute;top:${fits ? 5 : 90}px;height:30px">Save</button></div>`;
  await held('control_unreachable', [['a second one out of reach', dialog(false) + dialog(true), dialog(false) + dialog(false), false], ['the same one', dialog(false) + dialog(true), dialog(true) + dialog(false), true]]);
});

test('the crowd counts one fault as one line, and asks for as many as one person was shown', { timeout: 120_000 }, async () => {
  let visitors = 0; const r = await population({ open: (o) => open(cards(N, visitors++ === 0 ? '2' : N, '3'), {}, o), starts: [AT], seed: 'two', users: 3, steps: 1, inspect: (pw, touch) => probe(pw, { touch }) });
  const rates = r.rates.filter((x) => x.observation.kind === 'placeholder_text'); assert.equal(rates.length, 1); assert.equal(rates[0]!.users.affected, 3); assert.equal(rates[0]!.observation.many?.times, 2);
});

/** crash is what a page reports whose application is app, over a library that throws. */
async function crash(app: string, lib = 'const price = (v) => v.toFixed(2);'): Promise<UIObservation[]> {
  const p = await open('<script src="/lib.js"></script><script src="/app.js"></script><script>window.ready = 1</script>', { '/lib.js': lib, '/app.js': app });
  try { await p.pw.goto(AT); await p.pw.waitForTimeout(400); return (await p.watch.take()).observations.filter((o) => o.kind === 'uncaught_error'); } finally { await p.close(); }
}
const PEOPLE = 'function people() { price(); }\n'; const TEAMS = 'function teams() { price(); }\n';
test('one helper that throws for a second caller is a new crash, and for the old caller it is the old one', { timeout: 120_000 }, async () => {
  const old = await crash(`${PEOPLE}setTimeout(people);`);
  for (const [what, app, same] of [
    ['a second caller', `${PEOPLE}${TEAMS}setTimeout(people); setTimeout(teams);`, false],
    ['moved lines', `// Two more lines.\n// And another.\n${PEOPLE}setTimeout(people);`, true],
    ['one caller that throws twice', `${PEOPLE}for (let i = 0; i < 2; i++) setTimeout(people);`, true],
  ] as const) assert.equal(covers(old, await crash(app)), same, what);
  const deep = (...n: number[]) => crash(`const walk = (n) => { if (n > 0) walk(n - 1); else price(); };\n${n.map((x) => `setTimeout(walk, 0, ${x});`).join('')}`);
  assert.ok(covers(await deep(1), await deep(1, 2, 3)), 'a function that calls itself deeper is one place');
});
test('the way to an error is five places of its stack, and nothing that its message says', () => {
  const at = (...lines: number[]) => lines.map((n) => `    at f${n} (http://a.test/app.js:${n}:1)`).join('\n');
  assert.equal(wayTo(`Error: no\n${at(1, 2, 3, 4, 5, 6)}`), wayTo(`Error: no\n${at(1, 2, 3, 4, 5, 7)}`), 'the sixth is the loop of the framework');
  assert.notEqual(wayTo(`Error: no\n${at(1, 2, 3, 4, 5)}`), wayTo(`Error: no\n${at(1, 2, 3, 4, 6)}`));
  assert.equal(wayTo(`Error: Expired at 12:30:45\n${at(1)}`), wayTo(`Error: Expired at 12:31:02\n${at(1)}`)); assert.equal(wayTo('Error: no'), undefined);
});

const HIDE = '<style>.x{opacity:0;width:60px;height:30px}</style>'; const hidden = (name: string) => `<button class="x">${name}</button>`;
test('a control hidden until a mouse is over it is named beside an old one, and is new', { timeout: 120_000 }, async () => {
  const row = (...names: string[]) => `<tr><td>a</td><td>${names.map(hidden).join('')}</td></tr>`; const list = (...rows: string[]) => `${HIDE}<table>${rows.join('')}</table>`;
  const both = await seen(`${list(row('Edit'))}<div>${hidden('Delete')}</div>`, 'hidden_until_hover'); assert.equal(both.length, 1, 'one line of the report');
  assert.equal(both[0]!.control, 'Edit'); assert.match(both[0]!.detail, /The same is true of "Delete"\.$/);
  const named = (...n: string[]) => list(...n.map((x) => row(`Edit ${x}`)));
  await held('hidden_until_hover', [
    ['a card further down', list(row('Edit')), `${list(row('Edit'))}<div>${hidden('Delete')}</div>`, false], ['a second button in each row', list(row('Edit'), row('Edit')), list(row('Edit', 'Delete'), row('Edit', 'Delete')), false],
    ['more rows', list(row('Edit'), row('Edit')), list(...Array(6).fill(row('Edit')) as string[]), true], ['a third button side by side', `${HIDE}<div>${hidden('Edit')}${hidden('Move')}</div>`, `${HIDE}<div>${hidden('Edit')}${hidden('Move')}${hidden('Delete')}</div>`, false], ['another one first', `${list(row('Edit'))}<div>${hidden('Delete')}</div>`, `<div>${hidden('Delete')}</div>${list(row('Edit'))}`, true],
    ['more rows with names of their own', named('Ann', 'Bo'), named('Ann', 'Bo', 'Cy', 'Di', 'Eve'), true], ['a second list of names in the same rows', named('Ann', 'Bo'), list(...['Ann', 'Bo'].map((x) => row(`Edit ${x}`, `Delete ${x}`))), false], ['one row left', named('Ann', 'Bo'), named('Bo'), true],
  ]);
});
const PRESS = "o.textContent='Chosen '+(++window.n||(window.n=1))"; const pick = (name: string, does = PRESS) => `<div style="cursor:pointer" onclick="${does}">${name}</div>`;
async function mouse(body: string, once = false) { const r = await habits({ open: async (o) => {
  const p = await open(`${body}<p id="o"></p>`, {}, o); const go = p.pw.goto.bind(p.pw); let n = 0; if (once) p.pw.goto = async (...a) => { if (n++ > 0) throw new Error('the page is gone'); return go(...a); }; return p; }, state: from.state, seed: 's' }); return { found: r.observations.filter((o) => o.kind === 'mouse_only'), missing: r.missing.filter((m) => /mouse/.test(m)) }; }
test('a thing only a mouse can press is named beside an old one, and is new', { timeout: 180_000 }, async () => {
  const [swapped, cut] = await Promise.all([mouse(`<main>${pick('Bo')}</main><section>${pick('Ann')}</section>`), mouse(`${pick('Ann')}${pick('Bo')}`, true)]);
  const [old, both, four, five] = await Promise.all([mouse(`<section>${pick('Ann')}</section>`), mouse(`<section>${pick('Ann', "document.querySelector('section').remove();document.querySelector('main').remove()")}</section><main>${pick('Bo')}</main>`), mouse(pick('Ann') + pick('Bo') + pick('Cy') + pick('Di')), mouse(pick('Ann') + pick('Bo') + pick('Cy') + pick('Di') + pick('Eve'))]);
  assert.equal(both.found.length, 1, 'one line of the report'); assert.equal(both.found[0]!.control, 'Ann'); assert.match(both.found[0]!.detail, /The same is true of "Bo"\.$/);
  assert.ok(!covers(old.found, both.found)); assert.ok(covers(both.found, old.found)); assert.ok(covers(both.found, both.found));
  assert.equal(swapped.found[0]!.control, 'Bo'); assert.ok(covers(swapped.found, old.found), 'whichever comes first');
  assert.equal(cut.found[0]?.control, 'Ann', 'what was found stands when the next one could not be tried'); assert.match(cut.missing.join(), /^Could not check what only a mouse can press/);
  assert.deepEqual(four.missing, []); assert.deepEqual(five.missing, ['Only the first 4 of 5 things on /board that look as if a mouse can press them were pressed.']);
});

test('whichever look shows the most is asked again, and two looks at one page are not added up', () => {
  const nan = (times: number, check: string): Met => ({ o: { kind: 'placeholder_text', severity: 'defect', url: AT, control: N, confidence: 'high', detail: 'x', fix: '', measured: {}, many: { times, lists: times, whole: false } }, viewport: 'laptop', origin: { ...from, check } });
  const [sight] = question([nan(1, 'a'), nan(1, 'b'), nan(1, 'c'), nan(1, 'd'), nan(2, 'e')], 'http://app.test', 's')!.sights;
  assert.equal(sight!.places, 2); assert.deepEqual(sight!.from.map((f) => (f as { check: string }).check), ['a', 'b', 'c', 'e']);
});
