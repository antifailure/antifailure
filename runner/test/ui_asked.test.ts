import { test } from 'node:test';
import assert from 'node:assert/strict';
import { askAll, lookTwice, moved, present, question, same, says, shows, type Ask, type AskRun, type Met, type Origin, type Twice } from '../src/ui/asked.ts';
import { standing, undone } from '../src/ui/inspect.ts';
import { NotOpened } from '../src/ui/limit.ts';
import { walkAgain } from '../src/ui/walks.ts';
import { placeOf } from '../src/ui/watch.ts';
import type { FlowState } from '../src/ui/map.ts';
import type { UIKind, UIObservation } from '../src/ui/types.ts';
import { app, ask, check, met, name, o, state } from './ui_asked_app.ts';

const asked = (...all: Met[]): Ask => question(all, 'http://127.0.0.1:1', 's')!;
const there = (a: Ask, ...all: Met[]) => a.sights.every((s) => shows(a, s, all, 's'));

test('two builds of one application say the same of the same defect', () => {
  for (const [a, b] of [
    ['Failed to fetch (at eN (http://127.0.0.1:3000/_next/static/chunks/4bd1b696-c023c6e3521b1417.js:1:233))', 'Failed to fetch (at tk (http://127.0.0.1:3111/_next/static/chunks/9ac1b696-aa23c6e3521b1499.js:1:7))'],
    ["Cannot read properties of undefined (reading 'x') (at load (http://a.test/assets/index-BxYqWzKp.js:2:3))", "Cannot read properties of undefined (reading 'x') (at load (http://a.test/assets/index-QrStUvWx.js:9:1))"],
    ['"300 in use, 9700 available" was on the screen for 217ms', '"301 in use, 9699 available" was on the screen for 90ms'],
    ['div (#_r_l_ > div:nth-of-type(1)) is on top', 'div (#_r_1a_ > div:nth-of-type(1)) is on top'],
  ] as const) assert.equal(same(a), same(b));
  assert.notEqual(same('Failed to fetch'), same('Failed to parse'));
});

test('only the same page, kind, control, screen, condition and words are the same finding', () => {
  const old = met(o('uncaught_error', 'boom', 'The page threw: boom'), { condition: 'api_error' }); const ask = asked(old);
  assert.ok(there(ask, old));
  const { condition: _, ...without } = old;
  for (const [what, other] of Object.entries<Met>({
    page: { ...old, o: { ...old.o, url: 'http://127.0.0.1:1/other' } }, kind: { ...old, o: { ...old.o, kind: 'server_error' } }, control: { ...old, o: { ...old.o, control: 'bang' } },
    screen: { ...old, viewport: 'phone' }, condition: { ...old, condition: 'offline' }, 'no condition': without, words: { ...old, o: { ...old.o, detail: 'The page threw: boom, and more' } }, milder: { ...old, o: { ...old.o, severity: 'advice' } },
  })) assert.ok(!there(ask, other), what);
  // Seen on two screens here and on one there: one of the two is new.
  assert.ok(!there(asked(old, { ...old, viewport: 'phone' }), old));
  assert.ok(there(asked(old, { ...old, viewport: 'phone' }), old, { ...old, viewport: 'phone' }));
});

// The report makes one finding of a page that empties, whatever was pressed. As a question
// each press stands for itself: "Boards" that empties the page is new beside "Links".
test('an empty page is asked about by what emptied it', () => {
  const blank = (control: string) => met(o('blank_page', control, `Pressing "${control}" left the page almost empty`), { condition: 'api_error' });
  const opening = met(o('blank_page', undefined, 'Opening the page left it almost empty'), { condition: 'api_error' });
  assert.ok(there(asked(blank('Links')), blank('Links'))); assert.ok(!there(asked(blank('Boards')), blank('Links')));
  assert.ok(there(asked(blank('Links'), opening), opening, blank('Links'))); assert.ok(!there(asked(blank('Links'), opening), blank('Links'))); assert.ok(!there(asked(blank('Links')), opening));
  assert.ok(!there(asked(blank('Links')), { ...blank('Links'), condition: 'database_down' }));
  assert.ok(!there(asked(met(o('dead_control', 'Links', 'x'))), met(o('dead_control', 'Boards', 'x'))));
});

test('a server that fails in another way is another defect', () => {
  const at = (status: number) => met(o('server_error', 'GET /totals', `GET /totals answered HTTP ${status}`, { measured: { status } }));
  assert.ok(there(asked(at(500)), at(500))); assert.ok(!there(asked(at(500)), at(501)));
});

// Two faint links under a page of the target branch and four under the same page here are one
// list with other data in it, or a new fault in its rows. Nobody can tell which.
test('a list with the fault, of which the target branch has only a row, is not called new', async () => {
  const faint = (...parts: string[]) => met(o('low_contrast', 'First', '"First" has a contrast of 1.4 to 1', { parts }));
  const now = asked(faint('rows main > div')); const both = asked(faint('rows main > div', 'Footer\nfooter > p')); const twice2 = async (wants: readonly { readonly parts: readonly string[] }[]): Promise<Twice[]> => wants.map((w) => ({ looks: [w.parts, w.parts], names: {} }));
  const rowsOnly = async (): Promise<Twice[]> => [now.sights[0]!.parts].map((parts) => ({ looks: [parts, parts], names: {} }));
  const answer = async (ask: Ask, again: AskRun['again'], ...was: string[]) => (await askAll({ asks: [{ key: 'k', ask }], seed: 's', atOnce: 2, until: Date.now() + 25_000, standing: async () => 'there', again, look: async () => ({ met: [faint(...was)], whole: true }) }))[0]!.answer;
  const said = async (...was: string[]) => answer(now, twice2, ...was);
  assert.equal(await said('Previous\nmain > div'), 'no answer'); assert.equal(await said('rows main > div'), 'seen');
  assert.equal(await said('Previous\nnav > div'), 'not seen', 'another list');
  assert.equal(await answer(both, rowsOnly, 'Previous\nmain > div'), 'no answer', 'what did not show again decides nothing');
  assert.equal(await answer(both, twice2, 'Previous\nmain > div'), 'not seen', 'and what did is new');
});

test('one more thing behind the same finding is new', () => {
  const faint = (...parts: string[]) => met(o('low_contrast', 'First', '"First" has a contrast of 1.4 to 1', { parts }));
  assert.ok(there(asked(faint('First\np', 'Row\ntr:nth-of-type(12) > td')), faint('First\np', 'Row\ntr:nth-of-type(99) > td', 'Last\np')));
  assert.ok(!there(asked(faint('First\np', 'Last 90 days\np')), faint('First\np', 'Last 30 days\np')), 'a number in a name is the name');
  assert.ok(!there(asked(faint('First p', 'Added p')), faint('First p')));
});

test('which request of an opened page failed first is chance, and what a press sends is not', () => {
  const opening = (request: string) => met(o('silent_failure', undefined, `${request} failed because the server answered 500.`, { measured: { request } }));
  assert.equal(says(opening('GET /a').o), says(opening('GET /b').o));
  const press = (request: string) => met(o('silent_failure', 'Save', `Pressing "Save" failed (${request})`, { measured: { request } }));
  assert.ok(!there(asked(press('POST /a')), press('POST /b')));
});

test('a button, a link or a field with another number in its name is another one', () => {
  const dead = (name: string) => met(o('dead_control', name, `Pressing "${name}" did nothing.`));
  assert.ok(there(asked(dead('90d')), dead('90d'))); assert.ok(!there(asked(dead('30d')), dead('90d')));
  const silent = (name: string) => met(o('dead_control', name, 'It did nothing.')); assert.ok(!there(asked(silent('30d')), silent('90d')), 'also when the sentence does not name it');
  const over = (name: string) => met(o('text_overlap', 'Total', `"Total" is printed on top of "${name}", across 40 by 12px.`, { measured: { widthPx: 40, heightPx: 12 } }));
  assert.ok(there(asked(over('90d')), over('90d'))); assert.ok(!there(asked(over('30d')), over('90d')), 'also when only the sentence names it');
  const error = (row: number) => met(o('uncaught_error', `Row ${row} is gone`, `The page threw an error: Row ${row} is gone`));
  assert.ok(there(asked(error(12)), error(99)), 'the text of an error has the numbers of the day');
  const request = (path: string) => met(o('server_error', `GET ${path}`, `GET ${path} answered HTTP 500`, { measured: { status: 500 } }));
  assert.ok(there(asked(request('/entry/24000')), request('/entry/7'))); assert.ok(!there(asked(request('/totals/30d')), request('/totals/90d')));
});

test('of the name of a file only the hash of what is in it goes', () => {
  const image = (source: string) => met(o('broken_image', 'Plan', 'It did not load', { measured: { source } })); const script = (at: string) => met(o('script_failed', at, `The page asked for its own script ${at}, which answered 404.`));
  for (const make of [image, script]) {
    assert.ok(there(asked(make('/assets/plan-BxYqWzKp.js')), make('/assets/plan-QrStUvWx.js'))); assert.ok(there(asked(make('/a/plan.3f2a9c1b.png')), make('/a/plan.77b0e4d2.png')));
    assert.ok(!there(asked(make('/a/plan-30.png')), make('/a/plan-90.png'))); assert.ok(!there(asked(make('/a/invoice30.png')), make('/a/invoice90.png')));
  }
});

test('the same defect a good deal worse is new', () => {
  const wide = (over: number) => met(o('page_overflow', 'Board', `The page is ${390 + over}px wide in a 390px window, so it scrolls sideways.`, { measured: { pageWidth: 390 + over, windowWidth: 390 } }));
  for (const [now, was, old] of [[6, 6, true], [14, 6, true], [15, 6, false], [1400, 6, false], [500, 400, true], [501, 400, false], [3, 400, true]] as const) assert.equal(there(asked(wide(now)), wide(was)), old, `${now} after ${was}`);
  assert.ok(!there(asked(wide(6), wide(1400)), wide(6)), 'the worst of what was met'); assert.ok(!there(asked(wide(1400), wide(6)), wide(6)));
  const some = (kind: UIKind, measured: UIObservation['measured'], more: Partial<UIObservation> = {}) => met(o(kind, 'Board', 'It is so', { measured, ...more }));
  assert.ok(!there(asked(some('text_clipped', { hiddenPx: 300 })), some('text_clipped', { hiddenPx: 4 })));
  assert.ok(!there(asked(some('text_overlap', { widthPx: 40, heightPx: 90 })), some('text_overlap', { widthPx: 40, heightPx: 9 })));
  assert.ok(!there(asked(some('layout_shift', { shift: 0.9 })), some('layout_shift', { shift: 0.3 }))); assert.ok(there(asked(some('layout_shift', { shift: 0.35 })), some('layout_shift', { shift: 0.3 })));
  assert.ok(!there(asked(some('double_submit', { times: 3 })), some('double_submit', { times: 2 })));
  const faint = (ratio: number) => some('low_contrast', { ratio }, { parts: ['Board\np'] }); assert.ok(!there(asked(faint(1.1)), faint(1.9))); assert.ok(there(asked(faint(1.4)), faint(1.45)));
});

test('one more place that loads for ever is new', () => {
  const stuck = (...parts: string[]) => met(o('stuck_loading', undefined, 'GET /a failed, and the page still says it is loading.', { measured: { request: 'GET /a' }, parts }));
  assert.ok(there(asked(stuck('Loading people')), stuck('Loading people', 'Loading rows'))); assert.ok(!there(asked(stuck('Loading people', 'Loading rows')), stuck('Loading people')));
  assert.ok(!there(asked(stuck('something that loads\nmain-l section-l')), stuck('something that loads\nmain-l section-o')));
});

test('a person of the crowd is asked only about what no check met', () => {
  const who = (user: number): Origin => ({ by: 'user', user, starts: [], steps: 8 });
  const x = o('broken_image', 'img', 'It did not load'); const from = (a: Ask) => a.sights.flatMap((s) => s.from.map((f) => f.by));
  assert.deepEqual(from(asked(met(x), { o: x, screen: 'phone', origin: who(1) })), ['check']);
  assert.deepEqual(asked({ o: x, screen: 'phone', origin: who(1) }).sights.map((s) => s.viewport), ['phone']);
  assert.equal(question([{ o: x }], 'http://a.test', 's'), undefined);
});

test('addresses go to the server that is asked, and no other address does', () => {
  const a = asked(met(o('dead_control', 'http://127.0.0.1:12/x', 'x')));
  const b = moved(a, 'http://127.0.0.1:99/');
  assert.equal((b.sights[0]!.from[0] as { state: FlowState }).state.url, 'http://127.0.0.1:99/board');
  assert.equal(b.control, 'http://127.0.0.1:12/x');
});

// What each look at the target branch shows, what the two more at this change show,
// and what is then said of the finding.
type Shown = 'it' | 'nothing' | 'part' | 'throws';
test('reordering query names during a visit does not hide an existing error', () => {
  const origin: Origin = { by: 'user', user: 1, starts: [state.url], steps: 3 };
  const error = (query: string) => met(o('uncaught_error', 'boom', 'boom', { url: state.url + '?' + query, spot: 'app.js:2:3' }), { origin });
  const ask = asked(error('sort=date&page=2'));
  assert.ok(there(ask, error('page=2&sort=date')));
  assert.ok(!there(ask, error('page=3&sort=date')));
  assert.ok(!there(ask, error('page=2')));
});

test('a simulated visit cannot rule out a shared error on an order it missed', async () => {
  const user: Origin = { by: 'user', user: 1, starts: [state.url], steps: 3 };
  const error = (id: number) => met(o('uncaught_error', 'boom', 'boom', { url: state.url + '/' + id, spot: 'app.js:2:3' }));
  const missed = error(12); const reached = error(34);
  const asks = [
    { key: 'missed', ask: asked(missed, { ...missed, origin: user }) },
    { key: 'reached', ask: asked({ ...reached, origin: user }) },
  ];
  const run = { asks, seed: 's', atOnce: 1, until: Date.now() + 25_000,
    standing: async () => 'there' as const,
    look: async (origin: Origin) => origin.by === 'user' ? { met: [], whole: true, visited: new Set(['/board/34']) } : { met: [missed], whole: true },
  };
  const answers = await askAll({ ...run, again: twice(true, true) });
  assert.deepEqual(answers.map((a) => a.answer), ['no answer', 'not seen']);
  const looks = await lookTwice(run);
  assert.deepEqual(looks[1]!.looks, [null, null]);
  assert.deepEqual(looks[2]!.looks, [[], []]);
});

const twice = (...looks: (boolean | null)[]) => async (wants: readonly { readonly parts: readonly string[] }[]): Promise<Twice[]> => wants.map(() => ({ looks: looks.map((l) => (l === null ? null : l ? [''] : [])), names: {} }));
const run = (tries: readonly Shown[], back: AskRun['again'] = twice(true, true), standing: 'there' | 'absent' | 'unknown' = 'there', ms = 25_000, kind: UIKind = 'dead_control', looks = false) => {
  const old = met(o(kind, 'boom', 'boom')); let n = 0; let asks = 0;
  return askAll({ asks: [{ key: 'k', ask: asked(old), looks }], seed: 's', atOnce: 2, until: Date.now() + ms, standing: async () => standing, again: (w, left) => { asks++; return back(w, left); },
    look: async () => { const t = tries[n++] ?? 'throws'; if (t === 'throws') throw new Error('no'); return { met: t === 'it' ? [old] : [], whole: t !== 'part' }; } }).then(([a]) => ({ ...a!, said: `${a!.answer} after ${n} and ${asks}` }));
};
test('not there takes two whole looks on a page that is there, and two more at this change', async () => {
  const said = async (...x: Parameters<typeof run>) => (await run(...x)).said;
  assert.equal(await said(['it']), 'seen after 1 and 0');
  assert.equal(await said(['nothing', 'it']), 'seen after 2 and 1');
  assert.equal(await said(['nothing', 'nothing']), 'not seen after 2 and 1');
  assert.equal(await said(['part', 'nothing', 'nothing']), 'not seen after 3 and 1');
  assert.equal(await said(['part', 'nothing', 'throws']), 'no answer after 3 and 1');
  assert.equal(await said(['nothing', 'nothing', 'nothing'], twice(true, true), 'unknown'), 'no answer after 3 and 0');
  assert.equal(await said(['throws'], twice(false, false), 'absent'), 'not seen after 1 and 0', 'a page that is not there needs no second look');
  assert.equal(await said(['nothing', 'nothing'], twice(true, true), 'there', -1), 'no answer after 0 and 0');
});

test('a check that finds a thing only now and then never calls it new by one miss', async () => {
  const [yes, no] = ['it', 'nothing'] as const;
  for (let t = 0; t < 16; t++) for (let c = 0; c < 4; c++) {
    const target = [8, 4, 2, 1].map((b) => (t & b ? yes : no)); const change = [2, 1].map((b) => (c & b) > 0);
    const shown = change.filter(Boolean).length; const early = target.slice(0, 2).includes(yes); const late = target.slice(2).includes(yes);
    const want = early || (shown === 1 && late) ? 'seen' : shown === 0 ? 'no answer' : 'not seen';
    const got = await run(target, twice(...change)); const which = `${target.join()} / ${change.join()}`;
    assert.equal(got.answer, want, which);
    assert.equal(got.aside, undefined, which);
    if (want !== 'seen') assert.match(got.why, shown === 2 ? /twice on the target branch and was not there. It showed both times/ : shown === 1 ? /four times on the target branch and was not there. It showed one of the two times/ : /^it did not show again when this change was looked at twice more$/, which);
  }
});

// A page that moves now and then does so on both sides. A change of one comment was "not
// ready" for that, because the change showed it one time more.
test('what only looks wrong is new only when this change shows it both times, and the numbers are said', async () => {
  const [yes, no] = ['it', 'nothing'] as const;
  for (let t = 0; t < 16; t++) for (let c = 0; c < 4; c++) {
    const target = [8, 4, 2, 1].map((b) => (t & b ? yes : no)); const change = [2, 1].map((b) => (c & b) > 0);
    const shown = change.filter(Boolean).length; const which = `${target.join()} / ${change.join()}`;
    const want = target.slice(0, 2).includes(yes) || (shown === 1 && target.slice(2).includes(yes)) ? 'seen' : shown === 2 ? 'not seen' : 'no answer';
    const got = await run(target, twice(...change), 'there', 25_000, 'layout_shift', true);
    assert.equal(got.answer, want, which); assert.equal(got.aside, undefined, which);
    if (want === 'no answer') assert.equal(got.why, `it showed in ${shown} of 2 more looks at this change and in 0 of ${shown ? 4 : 2} looks at the target branch`, which);
  }
  assert.equal((await run([], twice(false, false), 'absent', 25_000, 'layout_shift', true)).answer, 'not seen', 'a page that is not there needs no second look');
  assert.match((await run([no, no], twice(null, true), 'there', 25_000, 'layout_shift', true)).why, /same way/);
});

// Load alone can make these once. One time on the target branch was enough to call the
// change's own, which shows every time, an old one.
test('what load can cause is only old when the target branch shows it twice', async () => {
  const [yes, no] = ['it', 'nothing'] as const;
  for (const kind of ['server_error', 'script_failed', 'uncaught_error', 'broken_image'] as const) {
    const said = async (tries: readonly Shown[], ...back: boolean[]) => { const a = await run(tries, twice(...back), 'there', 25_000, kind); return [a.said, a.why] as const; };
    assert.equal((await said([yes, yes], true, true))[0], 'seen after 2 and 0', 'and the change is not asked for nothing');
    const [once, why] = await said([yes, no, no, no], true, true); assert.equal(once, 'not seen after 4 and 1'); assert.match(why, /^the target branch showed it once and not again. It showed both times/);
    assert.equal((await said([yes, no, yes], true, true))[0], 'seen after 3 and 1'); assert.equal((await said([no, yes, no, yes], true, true))[0], 'seen after 4 and 1');
    assert.equal((await said([no, no], true, true))[0], 'not seen after 2 and 1'); assert.match((await said([yes, no, no, no], false, false))[1], /did not show again/);
  }
  // Two checks meet it in the first look, and both were made in company.
  const error = met(o('uncaught_error', 'boom', 'boom')); let n = 0;
  const [a] = await askAll({ asks: [{ key: 'k', ask: asked(error, { ...error, origin: check('on phone') }) }], seed: 's', atOnce: 2, until: Date.now() + 25_000, standing: async () => 'there', again: twice(true, true), look: async () => ({ met: n++ < 2 ? [error] : [], whole: true }) });
  assert.equal(a!.answer, 'not seen', 'twice at once is one busy moment');
  assert.equal((await run([yes], twice(true, true), 'there', 25_000, 'page_overflow')).answer, 'seen', 'a page that is too wide is so every time');
});

test('this change not looked at again in the same way leaves no answer, and nothing is set aside for it', async () => {
  for (const [back, why] of [[twice(null, null), 'same way'], [twice(true, null), 'same way'], [twice(null, false), 'same way'], [async () => [], 'same way'], [async () => { throw new Error('gone'); }, 'same way'], [() => new Promise<never>(() => undefined), 'time for it ran out']] as const) {
    const got = await run(['nothing', 'nothing'], back, 'there', why === 'same way' ? 25_000 : 11_000);
    assert.equal(got.answer, 'no answer'); assert.match(got.why, new RegExp(why)); assert.equal(got.aside, undefined);
  }
});

test('a finding with some of its parts there is asked again for the others, and named by them', async () => {
  const gone = (...parts: string[]) => met(o('gone_on_phone', parts[0], `${parts.length} things cannot be reached: ${parts.slice(0, 5).join(', ')}.`, { parts }));
  const all = ['"Dashboard"', '"Boards"', '"Links"', '/teams', '"Pixels"']; const ask = asked(gone(...all)); const [sight] = ask.sights;
  assert.ok(there(ask, gone('"Boards"', ...all, '"One more"')), 'the first of them is chance');
  assert.ok(!there(ask, gone('"Dashboard"', '"Boards"')));
  const names = new Map<string, string>(); const had = present(ask, sight!, [gone('"Dashboard"', '"Boards"')], 's', names)!;
  assert.deepEqual([...names.values()].sort(), ['"Boards"', '"Dashboard"']);
  const left = sight!.parts.filter((p) => !had.has(p)); const wanted: string[][] = [];
  const say = async (back: (parts: readonly string[]) => readonly string[], later: readonly string[] = ['"Dashboard"', '"Boards"']) => {
    let n = 0; present(ask, sight!, [gone(...all)], 's', names);
    const [a] = await askAll({ asks: [{ key: 'k', ask }], seed: 's', atOnce: 2, until: Date.now() + 25_000, standing: async () => 'there', look: async () => ({ met: [gone(...(n++ < 2 ? ['"Dashboard"', '"Boards"'] : later))], whole: true }),
      again: async (w) => { wanted.push([...w[0]!.parts]); return [{ looks: [back(w[0]!.parts), back(w[0]!.parts)], names: Object.fromEntries(names) }]; } });
    return a!;
  };
  const fresh = await say((p) => p); assert.equal(fresh.answer, 'not seen');
  assert.match(fresh.why, /^the target branch shows some of it, and not (?:(?:"Links"|\/teams|"Pixels")(?:, )?){3}\. It showed both times/);
  assert.deepEqual(wanted[0], left);
  const none = await say(() => []); assert.equal(none.answer, 'no answer'); assert.equal(none.aside, undefined); assert.match(none.why, /^the target branch shows some of it, and the rest did not show again/);
  assert.equal((await say((p) => p.slice(0, 1))).answer, 'not seen', 'one new part is enough');
});

test('two looks at this change are told part by part, and a look that could not be made is none', async () => {
  const x = met(o('uncaught_error', 'boom', 'boom')); const other = met(o('uncaught_error', 'bang', 'bang'));
  const look = (tries: readonly Shown[], standing: 'there' | 'absent' | 'unknown' = 'there') => { let n = 0; return lookTwice({ asks: [{ key: 'k', ask: asked(x) }], seed: 's', atOnce: 2, until: Date.now() + 5_000, standing: async () => standing, look: async () => { const t = tries[n++] ?? 'throws'; if (t === 'throws') throw new Error('no'); return { met: t === 'it' ? [x] : [other], whole: t !== 'part' }; } }).then((a) => a[0]!.looks); };
  assert.deepEqual(await look(['it', 'it']), [[''], ['']]);
  assert.deepEqual(await look(['it', 'nothing']), [[''], []]);
  assert.deepEqual(await look(['nothing', 'part', 'it']), [[], ['']]);
  assert.deepEqual(await look(['nothing', 'part', 'throws']), [[], null]);
  assert.deepEqual(await look(['nothing', 'nothing'], 'unknown'), [null, null]);
  assert.deepEqual(await look(['nothing'], 'absent'), [null, null]);
});

test('one confirmed new defect ends the questions, and what is left was not compared for that reason', async () => {
  const [a, b] = [met(o('uncaught_error', 'one', 'one')), met(o('uncaught_error', 'two', 'two'), { origin: check('on phone') })]; const looked: string[] = [];
  const all = (standing: 'there' | 'absent', back: AskRun['again']) => { looked.length = 0; return askAll({ asks: [{ key: 'a', ask: asked(a) }, { key: 'b', ask: asked(b) }], seed: 's', atOnce: 1, until: Date.now() + 25_000, again: back, standing: async () => standing, look: async (f) => { const c = (f as { check: string }).check; looked.push(c); return { met: [], whole: c === 'on laptop' }; } }); };
  const gone = await all('absent', twice(true, true));
  assert.deepEqual(looked, ['on laptop']);
  assert.deepEqual(gone.map((x) => [x.answer, x.aside]), [['not seen', undefined], ['no answer', 'another is new']]);
  assert.match(gone[1]!.why, /already known to be new/);
  // One that did not show again ends nothing, and the other is asked to its end.
  const one = await all('there', twice(false, false));
  assert.deepEqual(looked, ['on laptop', 'on phone', 'on laptop', 'on phone', 'on phone']);
  assert.deepEqual(one.map((x) => [x.answer, x.aside]), [['no answer', undefined], ['no answer', undefined]]);
  assert.match(one[1]!.why, /same way/);
});

// A page can throw one error from two places, and each of two checks can show only one.
test('one error from two places is two, whichever check shows which', async () => {
  const thrown = (place: string, name: string) => met(o('uncaught_error', 'boom', 'The page threw: boom', { place }), { origin: check(name) });
  const [a, b] = [thrown('/app.js:1:5', 'on laptop'), thrown('/app.js:1:90', 'on phone')]; const ask = asked(a, b); assert.equal(ask.sights.length, 1);
  assert.ok(!there(ask, a)); assert.ok(!there(ask, a, a)); assert.ok(there(ask, a, b)); assert.ok(there(asked(a), b)); assert.ok(there(asked(a, a), b));
  const five = ['a', 'b', 'c', 'd', 'e'].map((x) => thrown(`/app.js:1:${x.charCodeAt(0)}`, `on ${x}`)); assert.equal(asked(...five).sights[0]!.from.length, 5, 'each place can be shown again');
  const shown = (...some: Met[]) => async (f: Origin) => ({ met: some.filter((m) => (m.origin as { check: string }).check === (f as { check: string }).check), whole: true });
  const all = { asks: [{ key: 'k', ask }], seed: 's', atOnce: 2, until: Date.now() + 25_000, standing: async () => 'there' as const };
  const again: AskRun['again'] = async (w) => lookTwice({ ...all, asks: w.map(({ parts }) => ({ key: 'k', ask: { ...ask, sights: [{ ...ask.sights[0]!, parts }] } })), look: shown(a, b) });
  const said = async (...some: Met[]) => (await askAll({ ...all, again, look: shown(...some) }))[0]!;
  assert.equal((await said(a, b)).answer, 'seen');
  const fresh = await said(a); assert.equal(fresh.answer, 'not seen'); assert.equal(fresh.why, 'the target branch has the same error from 1 place in the code, and this change has it from 2');
});

test('a question that takes longer than there is time ends with no answer', async () => {
  const began = Date.now();
  const got = await askAll({ asks: [{ key: 'a', ask: asked(met(o('dead_control', 'x', 'x'))) }], seed: 's', atOnce: 1, until: Date.now() + 300, again: twice(true, true), standing: async () => 'there', look: () => new Promise(() => undefined) });
  assert.equal(got[0]!.answer, 'no answer'); assert.ok(Date.now() - began < 2_000);
});

test('what a check says of a thing it left undone is heard', () => {
  const press = { kind: 'double_submit', control: 'Save' }; const work = 'on /: the page says that it is at work, and what a press sends did not come within 10 seconds.';
  for (const said of ['Could not check "Save" on /: x', '/a could not be reached again, so it was not used.', '"Save" on / was enabled only after a while, so the form was not sent.', '"Save" on / went away while the form was open, so the form was not sent.', 'The form with "Save" on / was sent, and what became of it was not seen, so it was not tried in other ways.', 'It is not known whether the form with "Save" on / was sent, because the time ran out while its button was being pressed, so it was not tried in other ways.',
    `Could not compare two quick presses of "Save" ${work}`, `Could not try "Save" before another choice ${work}`, '/ could not be compared between a laptop and a phone: only 12 of the 30 buttons that may open something on the phone were pressed.',
    'The database was not stopped, so nothing was watched during an outage: x', '"Sign out" on / did not lead anywhere, so what is left open after it was not checked.', 'Did not press "Save" on / while the server answered with errors: only 6 controls are tried per page.']) assert.ok(undone([said], [press]), said);
  assert.ok(!undone(['Did not press "Delete" on /: it looks like it destroys state.', 'Layout shift was not measured on /: the page was gone.'], [press]), 'what is said of another control or another kind');
  const four = 'Only the first 4 of 5 things on / that look as if a mouse can press them were pressed.'; assert.ok(undone([four], [{ kind: 'mouse_only', control: 'Ann' }])); assert.ok(!undone([four], [press]));
  assert.ok(undone(['Layout shift was not measured on /: the page was gone.'], [press, { kind: 'layout_shift', control: '' }]));
});
test('a walk that no tab opened for has not found nothing', async () => {
  const from: FlowState = { id: 'x', place: '/', url: 'http://x/', title: '', start: 'http://x/', path: [] };
  const open = async () => { throw new NotOpened('opening a tab', 15_000); };
  assert.equal(await walkAgain({ open, seed: 's', known: new Set() }, from, [{ action: { kind: 'press', name: 'More', nth: 0 }, to: '/more' }]), undefined);
});
test('the place of an error is read off the end of the line, however long that is', () => {
  for (const [line, place] of [
    ['at http://127.0.0.1:3000/assets/index-BxYqWzKp.js:1:87', '/assets/#.js:1:87'], ['at t (http://127.0.0.1:3000/a.js?v=12:2:3)', '/_.js:2:3'],
    ['at eval (eval at f (http://a.test/a.js:1:2), <anonymous>:4:5)', '<anonymous>:4:5'], ['at Array.map (<anonymous>)', undefined], [':1:2', undefined], ['', undefined],
  ] as const) assert.equal(placeOf(line), place, line);
  for (const long of ['a:1:1'.repeat(200_000), `at ${'a:1:1'.repeat(200_000)} `, `at (${':1'.repeat(500_000)}`, `at ${'1'.repeat(1_000_000)}`, `at ${'-a'.repeat(500_000)}.js:1:2`]) {
    const began = performance.now(); placeOf(long); assert.ok(performance.now() - began < 200, `${long.slice(0, 20)} took ${performance.now() - began} ms`);
  }
});
// In a file that a bundler made small, two components that fail in the same way read the
// same: no function has a name, and every place moves with every build.
