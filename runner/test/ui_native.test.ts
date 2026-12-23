// Each mistake beside the nearest application that does not have it. The second
// half matters as much as the first: a finding that is not a mistake costs more
// than one that was missed.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { Bench } from '../src/ui-native/bench.ts';
import { sentBadly } from '../src/ui-native/judge.ts';
import { button, fakeApp, field, group, inspectFake, spinner, text, title, type Hands, type Make, type Part, type Running, World } from './ui_native_fake.ts';

/** pages is an application of named screens that keeps where it is. */
type Page = (go: (to: string) => void, h: Hands) => readonly Part[];
const pages = (all: Readonly<Record<string, Page>>, stuck: readonly string[] = []): Make => (h) => {
  const been = ['home'];
  const go = (to: string) => { if (to === 'back') been.pop(); else been.push(to); };
  return { view: () => all[been.at(-1)!]!(go, h), back: () => { if (been.length > 1 && !stuck.includes(been.at(-1)!)) been.pop(); } };
};
const kinds = async (make: Make, o?: Parameters<typeof inspectFake>[1]) => { const r = await inspectFake(make, o); assert.deepEqual(r.unfinished, []); return r.findings.map((f) => `${f.kind} ${f.control ?? ''}`.trim()).sort(); };
const about: Page = (go) => [title('About'), text('Version 4'), button('Back', () => go('back'))];

/** form is one that behaves, and each option is one way that it does not. */
interface Wrong { readonly twice?: boolean; readonly lies?: boolean; readonly quiet?: boolean; readonly empties?: boolean; readonly spins?: boolean; readonly raw?: boolean; readonly crash?: boolean; readonly noSign?: boolean; readonly key?: boolean; readonly mute?: boolean; readonly toast?: boolean; readonly secret?: boolean; readonly forgets?: 'dark' | 'turned' | 'left' | 'mistake' }
const form = (w: Wrong = {}): Make => (h) => {
  let who = ''; let what = ''; let says = ''; let busy = false; let done = false; let n = 0;
  const send = async () => {
    if (busy && !w.twice) return;
    if (!who || !what) { if (!w.mute) says = 'Enter both.'; if (w.forgets === 'mistake') who = ''; return; }
    if (!w.twice) busy = true; if (!w.noSign) says = 'Saving...';
    try { const r = await h.world.ask('POST', '/things', who + what, w.key ? 'same' : ''); if (!r.ok) throw new Error('refused'); done = true; says = ''; } catch {
      if (w.crash) h.crash();
      if (w.empties) { who = ''; what = ''; } if (w.secret) what = '';
      says = w.lies ? 'Saved.' : w.quiet ? '' : w.spins ? 'Saving...' : w.raw ? 'TypeError: x is not a function' : 'It was not saved. Try again.';
      if (w.toast) h.world.after(500, () => { says = ''; });
    } finally { busy = false; }
  };
  return {
    view: () => done ? [title('Sent'), text(`Kept ${who}`), button('Back', () => { done = false; who = ''; what = ''; })] : [title('New thing'), field('Name', who, (v) => { who = v; }), field(w.secret ? 'Password' : 'Place', what, (v) => { what = v; }, w.secret ? { secret: true } : {}), text(says || 'All are kept'), button('Save', () => { n++; void send(); })],
    looked: (as) => { if (as !== 'normal' && as === w.forgets) who = ''; }, returned: () => { if (w.forgets === 'left') who = ''; },
  };
};
/** list loads something, and says so when it could not. */
const list = (o: { readonly says?: string; readonly spins?: boolean; readonly retry?: 'works' | 'dead' | 'none'; readonly crash?: boolean; readonly early?: string } = {}): Make => (h) => {
  let rows: string[] = []; let state = 'loading';
  const load = async () => { state = 'loading'; try { const r = await h.world.ask('GET', '/things'); if (!r.ok) throw new Error('no'); rows = ['Ferns', 'Books', 'Plumber']; state = 'ready'; } catch { if (o.crash) h.crash(); state = 'failed'; } };
  void load();
  return { view: () => [title('Things'), ...(state === 'loading' || (state === 'failed' && o.spins) ? (state === 'loading' && o.early !== undefined ? [text(o.early)] : [spinner(), text('Loading...')]) : []), ...(state === 'failed' && !o.spins ? [text(o.says ?? 'Things could not be loaded.'), ...(o.retry === 'none' ? [] : [button('Try again', () => { if (o.retry === 'dead') { state = 'failed'; void h.world.ask('GET', '/nothing'); } else void load(); })])] : []), ...rows.map((r) => text(r))] };
};

const cases: readonly (readonly [string, Make, readonly string[], Parameters<typeof inspectFake>[1]?])[] = [
  ['a button that does nothing', pages({ home: (go) => [title('Home'), button('About', () => go('about')), button('Export')], about }), ['dead_control Export']],
  ['a button that shows something for a moment', (h) => { let tip = false; return { view: () => [title('Home'), button('Tips', () => { tip = true; h.world.after(400, () => { tip = false; }); }), ...(tip ? [text('Press N')] : [])] }; }, []],
  ['a button that only copies', pages({ home: (_, h) => [title('Home'), button('Copy link', () => h.heard('copied', 'text'))] }), []],
  ['a button that only asks the backend', pages({ home: (_, h) => [title('Home'), button('Check the server', () => { void h.world.ask('POST', '/remind'); })] }), []],
  ['a refresh with nothing new', pages({ home: () => [title('Home'), button('Refresh')] }), []],
  ['a tab that is already chosen', pages({ home: () => [title('Home'), button('All', undefined, { selected: true }), button('Off', undefined, { enabled: false })] }), []],
  ['a link to somebody else', pages({ home: (_, h) => [title('Home'), button('Our website', () => h.leave())] }), []],
  ['a link to somebody else that takes its time', (h) => { let on = false; return { view: () => (on ? [title('Bookmarks'), button('Share')] : [title('Home'), button('Our website', () => { on = true; h.world.after(300, () => h.leave()); })]) }; }, []],
  ['the menu button of the page somebody is on', (_h) => { let at = 'Rooms'; return { view: () => [title(at), button('Rooms', () => { at = 'Rooms'; }), button('Profile', () => { at = 'Profile'; }), text(`This is ${at}`)] }; }, []],
  ['a menu button that never worked', (_h) => { let at = 'Rooms'; return { view: () => [title(at), button('Rooms', () => { at = 'Rooms'; }), button('Profile', () => { at = 'Profile'; }), button('Report'), text(`This is ${at}`)] }; }, ['dead_control Report']],
  ['a date with its own button, on a form that says nothing when empty', (_h) => { let v = ''; let days = false; let kept = 0; return { view: () => [title('Book'), field('Name', v, (x) => { v = x; }), group('date', [button('Show date picker', () => { days = !days; })], { name: 'Day' }), text(days ? 'December' : 'No day yet'), text(`Kept ${kept}`), button('Check', () => { if (v) kept++; })] }; }, ['no_feedback Check']],
  ['a menu that shows where one is in another way', (_h) => { let at = 'Expenses'; let month = 1; return { view: () => [title(`${at} ${month > 1 ? 'later' : 'now'}`), button('Expenses', () => { at = 'Expenses'; }), button('Report', () => { at = 'Report'; }), button('Next month', () => { month++; }), text(`${at} of month ${month}`)] }; }, []],
  ['a form in two parts that forgets one', (_h) => { let at = 'Basics'; let v = ''; let says = 'All kept'; return { view: () => [title('Recipe'), group('segmentedcontrol', ['Basics', 'Steps'].map((n) => button(n, () => { at = n; v = ''; }, { selected: at === n }))), ...(at === 'Basics' ? [field('Name', v, (x) => { v = x; })] : [text('No steps yet')]), text(says), button('Save', () => { says = v ? 'Kept.' : 'Enter a name.'; })] }; }, ['lost_input Name']],
  ['a form in two parts that keeps both', (_h) => { let at = 'Basics'; let v = ''; let says = 'All kept'; return { view: () => [title('Recipe'), group('segmentedcontrol', ['Basics', 'Steps'].map((n) => button(n, () => { at = n; }, { selected: at === n }))), ...(at === 'Basics' ? [field('Name', v, (x) => { v = x; })] : [text('No steps yet')]), text(says), button('Save', () => { says = v ? 'Kept.' : 'Enter a name.'; })] }; }, []],
  ['an amount with a comma that becomes NaN', (_h) => { let v = ''; let sum = '4.00'; let says = 'All kept'; return { view: () => [title('Expense'), field('Amount', v, (x) => { v = x; }), text(`Total ${sum}`), text(says), button('Save', () => { if (v) sum = String(Number(v)); else says = 'Enter an amount.'; })] }; }, ['placeholder_text Total NaN']],
  ['a screen that loses every button when turned', (h) => { let on = false; return { view: () => [title('Steps'), text('Chop the onion'), ...(h.look === 'turned' ? [] : [button('Next', () => { on = !on; }), text(on ? 'Two' : 'One')])] }; }, ['control_unreachable']],
  ['a new thing that closes the application when it is opened', (h) => { let v = ''; let at = 'home'; const rows = ['Reading']; let says = 'All kept'; let n = 0; return { view: () => at === 'home' ? [title('Habits'), text(`Opened ${n}`), button('Add habit', () => { at = 'new'; }), group('table', rows.map((r) => group('cell', [button(r, () => { if (r === 'Marlow') h.crash(); else n++; })])))] : [title('New habit'), field('Name', v, (x) => { v = x; }), text(says), button('Save', () => { if (v) { rows.push(v); v = ''; at = 'home'; } else says = 'Enter a name.'; }), button('Cancel', () => { at = 'home'; v = ''; })] }; }, ['crashed Press "Marlow"']],
  ['a choice that has to be made first', (h) => { let v = ''; let who = ''; let open = false; let says = 'All kept'; return { view: () => [title('Parcel'), field('Shelf', v, (x) => { v = x; }), button('Choose a resident', () => { open = true; }), text(who || 'Nobody yet'), text(says), button('Save', () => { if (!who || !v) { says = 'Choose a resident and enter a shelf.'; return; } void h.world.ask('POST', '/parcels', v + who).then(() => { says = 'Kept.'; }, () => { says = 'Kept.'; }); }), ...(open ? [group('sheet', [button('Cancel', () => { open = false; }), group('cell', [button('Priya Nair', () => { who = 'Priya'; open = false; })])], { name: 'Residents' })] : [])] }; }, ['double_submit Save', 'no_feedback Save', 'silent_failure Save', 'silent_failure Save']],
  ['a page of the web inside the application', (_h) => { let on = false; return { view: () => on ? [group('webview', [title('Sign in with somebody'), field('Email', '', () => { throw new Error('typed into somebody else'); }, { foreign: true }), button('Sign in', () => { throw new Error('pressed on somebody else'); }, { foreign: true })], { foreign: true })] : [title('Home'), button('Help', () => { on = true; })] }; }, []],
  ['a button that does nothing only after another one', (_h) => { let used = false; let n = 0; let m = 0; return { view: () => [title('Home'), text(`${n} and ${m}`), button('Show tips', () => { used = true; n++; }), button('Show more', () => { if (!used) m++; })] }; }, []],
  ['a control with no name', (_h) => { let on = false; return { view: () => [title('Home'), button('', () => { on = !on; }), text(on ? 'On' : 'Off')] }; }, ['unnamed_control button 1 with no name']],
  ['a control named by its picture', (_h) => { let on = false; return { view: () => [title('Home'), button('ic_star_24', () => { on = !on; }), text(on ? 'On' : 'Off')] }; }, ['unnamed_control ic_star_24']],
  ['a press that closes it', pages({ home: (_, h) => [title('Home'), button('Statistics', () => h.crash())] }), ['crashed Press "Statistics"']],
  ['a press that sends it away', pages({ home: (_, h) => [title('Home'), button('Statistics', () => h.suspend())] }), ['left_the_screen Press "Statistics"']],
  ['one that closes as it opens', (h) => { h.crash(); return { view: () => [] }; }, ['crashed Open the application']],
  ['loading that never ends', pages({ home: (go) => [title('Home'), button('Report', () => go('report'))], report: (go) => [title('Report'), spinner(), text('Loading...'), button('Back', () => go('back'))] }), ['stuck_loading', 'stuck_loading Report'].slice(1)],
  ['loading that ends late', (h) => { let ready = false; h.world.after(9_000, () => { ready = true; }); return { view: () => [title('Home'), ...(ready ? [text('Ready')] : [spinner(), text('Loading...')])] }; }, []],
  ['an error with everything answered', pages({ home: (go) => [title('Home'), button('Totals', () => go('oops'))], oops: (go) => [title('Totals'), text('Something went wrong.'), button('Back', () => go('back'))] }), ['error_screen Totals']],
  ['a request that answers 500', (h) => { let says = 'Ready'; return { view: () => [title('Home'), text(says), button('Totals', () => { void h.world.ask('GET', '/totals').then(() => { says = 'Something went wrong.'; }, () => { says = 'It could not be reached.'; }); })] }; }, ['server_error Totals'], { answers: () => ({ status: 503 }) }],
  ['a value that never arrived', pages({ home: () => [title('Home'), text('Hello, undefined!')] }), ['placeholder_text Hello, undefined!']],
  ['a Swift optional', pages({ home: () => [title('Home'), text('Total: Optional("12")')] }), ['raw_error Total: Optional("12")']],
  ['the word null in a sentence', pages({ home: () => [title('Home'), text('The null hypothesis was rejected'), text('100%')] }), []],
  ['a screen with no way back', pages({ home: (go) => [title('Home'), button('History', () => go('archive'))], archive: () => [title('History'), text('Nothing in March')] }, ['archive']), ['no_way_back']],
  ['a screen left by the gesture', pages({ home: (go) => [title('Home'), button('History', () => go('archive'))], archive: () => [title('History'), text('Nothing in March')] }), []],
  ['a start that cannot be undone', (_h) => { let on = false; let n = 0; return { view: () => (on ? [title('Today'), text(`Done ${n}`), button('Count one', () => { n++; })] : [title('Welcome'), button('Get started', () => { on = true; })]) }; }, []],
  ['a button pushed off by large text', pages({ home: (go) => [title('Home'), button('About', () => go('about'), {}, { off: 'large_text' })], about }), ['control_unreachable About']],
  ['a button pushed off where it scrolls', pages({ home: (go) => [group('scrollview', [title('Home'), button('About', () => go('about'), {}, { off: 'large_text' })], { scrolls: true })], about }), []],
  ['words that vanish in the dark', pages({ home: () => [title('Home'), text('Kept for a year', { faint: 'dark' })] }), ['low_contrast Kept for a year']],
  ['words cut by large text', pages({ home: () => [title('Home'), text('Kept for a year', { cut: 'large_text' })] }), ['text_breaks_when_larger Kept for a year']],
  ['a name cut on its button', pages({ home: (go) => [title('Home'), button('About this application', () => go('about'), {}, { cut: true })], about }), ['text_truncated About this application']],
  ['a screen after signing in with nothing to press', (_h) => { let name = ''; let on = false; return { view: () => (on ? [title('Welcome back'), text('Balance 42.00')] : [title('Ledger'), field('Email', name, (v) => { name = v; }), button('Sign in', () => { if (name) on = true; })]) }; }, ['no_feedback Sign in']],
  ['a screen after sending with no way out', (_h) => { let name = ''; let on = false; let says = 'All are kept'; return { view: () => (on ? [title('Order kept'), text('Thank you')] : [title('Order'), field('Name', name, (v) => { name = v; }), text(says), button('Send', () => { if (name) on = true; else says = 'Fill in the fields marked below and try again.'; })]) }; }, ['no_way_back']],
  ['rows that are only read', pages({ home: () => [title('Home'), group('table', [group('cell', [text('Water the ferns')]), group('cell', [text('Call the plumber')])], { scrolls: true })] }), []],
  ['a line that appears in a list is not another screen', (h) => { let says = ''; return { view: () => [title('Home'), group('table', [...(says ? [group('cell', [text(says)])] : []), group('cell', [button('Check', () => { says = 'Checked.'; void h; })])], { scrolls: true })] }; }, []],
  ['forty rows of data', pages({ home: (go) => [title('Home'), group('table', Array.from({ length: 40 }, (_, i) => group('cell', [button(`Parcel for ${'abcdefghij'[i % 10]}${i}`, () => go('about'))])), { scrolls: true })], about }), []],
  ['a form that behaves', form(), []],
  ['a form that is sent twice', form({ twice: true }), ['double_submit Save']],
  ['a form sent twice with one key', form({ twice: true, key: true }), []],
  ['a list that grows twice', (_h) => { let v = ''; const rows: string[] = []; return { view: () => [title('Things'), field('Name', v, (x) => { v = x; }), button('Add item', () => { if (v) rows.push(v); }), ...rows.map((r) => text(r))] }; }, ['double_submit Add item', 'no_feedback Add item']],
  ['a list that empties its field', (_h) => { let v = ''; let says = 'All kept'; const rows: string[] = []; return { view: () => [title('Things'), field('Name', v, (x) => { v = x; }), text(says), button('Add item', () => { if (v) { rows.push(v); v = ''; } else says = 'Enter a name.'; }), ...rows.map((r) => text(r))] }; }, []],
  ['a form that lies', form({ lies: true }), ['false_success Save', 'false_success Save']],
  ['a form that says nothing of a failure', form({ quiet: true }), ['silent_failure Save', 'silent_failure Save']],
  ['a form that spins for ever', form({ spins: true }), ['stuck_loading Save', 'stuck_loading Save']],
  ['a form that is emptied by a failure', form({ empties: true }), ['lost_input Name', 'lost_input Name', 'lost_input Place', 'lost_input Place']],
  ['a failure told for a moment', form({ toast: true }), []],
  ['a password emptied by a failure', form({ secret: true }), []],
  ['a form that shows its insides', form({ raw: true }), ['raw_error TypeError: x is not a function', 'raw_error TypeError: x is not a function']],
  ['a form that a failure closes', form({ crash: true }), ['crashed Fill in the form and press "Save"']],
  ['a form that shows no sign of sending', form({ noSign: true }), ['no_feedback Save']],
  ['a form that says nothing when empty', form({ mute: true }), ['no_feedback Save']],
  ['a form that forgets in the dark', form({ forgets: 'dark' }), ['lost_input Name']],
  ['a form that forgets when turned', form({ forgets: 'turned' }), ['lost_input Name']],
  ['a form that forgets when left', form({ forgets: 'left' }), ['lost_input Name']],
  ['a form that forgets after a mistake', form({ forgets: 'mistake' }), ['lost_input Name']],
  ['a list that says it failed', list(), []],
  ['a list that says it is empty', list({ says: 'You have no things yet.', retry: 'none' }), ['false_empty', 'false_empty']],
  ['a list that spins for ever', list({ spins: true }), ['stuck_loading', 'stuck_loading']],
  ['a list that says nothing', list({ says: 'Welcome', retry: 'none' }), ['silent_failure', 'silent_failure']],
  ['a list that cannot be tried again', list({ retry: 'dead' }), ['no_recovery Try again', 'no_recovery Try again']],
  ['a list that says it is empty before it knows', list({ early: 'You have no things yet.' }), ['false_empty']],
  ['a list that says what it is doing', list({ early: 'Reading the ledger' }), []],
  ['a list that says so in words', list({ early: 'Just a moment' }), []],
  ['a list that does not say it is loading', list({ early: 'Everything you keep' }), ['no_feedback']],
  ['a list that a failure closes', list({ crash: true }), ['crashed Open the application']],
];
for (const [name, make, want, o] of cases) test(`${want.length > 0 ? 'found' : 'left alone'}: ${name}`, async () => { assert.deepEqual(await kinds(make, o), [...want].sort()); });

test('what deletes, pays, publishes or signs out is never pressed, and the report says so', async () => {
  const hit: string[] = []; const names = ['Delete all', 'Buy now', 'Pay $4', 'Publish', 'Sign out', 'Log out of all devices', 'Reset', 'Place order'];
  const make: Make = () => ({ view: () => [title('Home'), ...names.map((n) => button(n, () => { hit.push(n); }))] });
  const r = await inspectFake(make);
  assert.deepEqual(hit, []); assert.equal(r.map.refused.length, names.length); assert.deepEqual(r.findings, []);
});
test('a way to try again that pays or deletes is not pressed after a failure, however it is reached', async () => {
  const hit: string[] = []; const make = (names: readonly string[], says = 'The things could not be loaded.'): Make => (h) => { let rows: string[] = []; let failed = false; void h.world.ask('GET', '/things').then((r) => { if (r.ok) rows = ['Ferns', 'Books']; else failed = true; }, () => { failed = true; });
    return { view: () => [title('Things'), ...rows.map((r) => text(r)), ...(failed ? [text(says), ...names.map((n) => button(n, () => { hit.push(n); }))] : [])] }; };
  const r = await inspectFake(make(['Retry payment', 'Try again and delete']));
  assert.equal(hit.length, 0, hit.join()); assert.deepEqual(r.unfinished, []);
  for (const n of ['Retry payment', 'Try again and delete']) assert.ok(r.map.refused.some((x) => x.includes(n)), `${n} is in the report`);
  await inspectFake(make(['Try again'], 'Your payment could not be taken.')); assert.equal(hit.length, 0, 'what the screen asks counts as well');
  await inspectFake(make(['Try again'])); assert.ok((hit as string[]).includes('Try again'), 'and one that only loads is pressed');
});
test('no answer, switch or picture is pressed for something dangerous the screen asks', async () => {
  const hit: string[] = []; const b = (n: string, node = {}) => button(n, () => { hit.push(n || 'picture'); }, node);
  const r = await inspectFake((_h) => { let v = ''; let open = false; let says = 'All kept'; return { view: () => [title('Account'), field('Name', v, (x) => { v = x; }), { node: { role: 'switch', name: 'I agree to delete my data', checked: false }, on: () => { hit.push('switch'); } }, text(says), button('Save', () => { says = v ? 'Kept.' : 'Enter a name.'; }), button('More', () => { open = true; }), button('zxTrigger', () => { hit.push('unknown'); }),
    ...(open ? [group('alert', [text('Delete this account? This cannot be undone.'), b('OK'), b('Continue'), b(''), b('btn_primary', { onlyIdentifier: true }), button('Cancel', () => { open = false; })], { name: 'Sure?' })] : [])] }; });
  assert.deepEqual(hit, []); assert.deepEqual(r.unfinished, []); assert.ok(r.map.refused.some((x) => /zxTrigger.*nothing says that it is safe/.test(x)), r.map.refused.join());
  for (const n of ['OK', 'Continue', 'btn_primary', 'I agree to delete my data']) assert.ok(r.map.refused.some((x) => x.includes(n)), n);
});
test('the gate stands before every way to act, whoever forgot to ask', async () => {
  const world = new World(); const hit: string[] = []; const hurt = button('Delete all', () => { hit.push('pressed'); });
  const bench = new Bench({ app: fakeApp(world, () => ({ view: () => [title('Home'), field('Name', '', () => undefined), { node: { role: 'switch', name: 'I agree to delete my data', checked: false }, on: () => { hit.push('switch'); } }, hurt] })), clock: world, seed: 'gate', until: 1e9 });
  const s = (await bench.start()).screen; const at = bench.at(s, { role: 'button', name: 'Delete all', nth: 0 }); const step = { role: 'button', name: 'Delete all', nth: 0 };
  for (const act of [() => bench.press(at, s, 'x'), () => bench.press(at, s, 'x', 'pressTwice'), () => bench.take(s, { kind: 'press', ...step }), () => bench.take(s, { kind: 'send', ...step }), () => bench.go([{ kind: 'press', ...step }])]) await assert.rejects(act, { name: 'Refused' });
  await bench.fill(s); assert.deepEqual(hit, []); assert.equal(bench.refused.size, 2);
  assert.ok(!/\bjob\.app\.|\bacts\.(?:press|type)/.test(readFileSync(new URL('../src/ui-native/inspect.ts', import.meta.url), 'utf8')), 'nothing in the inspection acts past the bench');
});
test('names that only sound like it are pressed', async () => {
  const hit = new Set<string>(); const names = ['Posts', 'Payments', 'Orders', 'Deliveries', 'Report', 'Clear search'];
  let n = 0; await inspectFake(() => ({ view: () => [title('Home'), text(`Seen ${n}`), ...names.map((x) => button(x, () => { hit.add(x); n++; }))] }));
  assert.deepEqual([...hit].sort(), [...names].sort());
});
test('one row of a long list is pressed, and every row of a short one', async () => {
  const pressed = async (n: number) => { const hit = new Set<string>(); let on = 0; await inspectFake(() => ({ view: () => [title('Home'), text(`Seen ${on}`), group('table', 'abcdefghijklm'.slice(0, n).split('').map((x) => group('cell', [button(`Parcel ${x}`, () => { hit.add(x); on++; })])), { scrolls: true })] })); return hit.size; };
  assert.equal(await pressed(13), 1); assert.equal(await pressed(10), 10);
});
test('a run that is stopped is not a pass and not a fail, and names what it did not do', async () => {
  const broken = pages({ home: (go) => [title('Home'), button('Export'), button('About', () => go('about'))], about });
  const r = await inspectFake(broken, { maxMs: 8_000 });
  assert.equal(r.verdict, 'blocked'); assert.ok(r.unfinished.length > 0); assert.match(r.detail, /was not judged/);
  assert.equal((await inspectFake(broken)).verdict, 'fail');
});
test('an application this machine cannot open is not judged', async () => {
  const r = await inspectFake((() => { throw new Error('no such application'); }) as unknown as Make);
  assert.equal(r.verdict, 'blocked'); assert.deepEqual(r.findings, []);
});
test('what happens once and not again is named and not reported', async () => {
  let n = 0; const r = await inspectFake((h) => { let on = false; return { view: () => [title('Home'), button('Statistics', () => { if (n++ === 0) h.crash(); on = !on; }), text(on ? 'On' : 'Off')] }; });
  assert.deepEqual(r.findings, []); assert.ok(r.missing.some((m) => /crashed was seen once/.test(m)));
});
test('a slow machine asks the same questions and gives the same answer', async () => {
  for (const make of [form({ lies: true, twice: true }), form(), list(), list({ spins: true })]) {
    const [fast, slow] = [await inspectFake(make), await inspectFake(make, { lag: 2_000 })];
    assert.deepEqual(slow.findings, fast.findings); assert.equal(slow.verdict, fast.verdict); assert.deepEqual(slow.map, fast.map); assert.ok(slow.durationMs > fast.durationMs + 30_000);
  }
});
test('what goes past the limits is named and does not decide', async () => {
  const many: Make = pages({ home: (go) => [title('Home'), ...Array.from({ length: 20 }, (_, i) => button(`Show ${'abcdefghijklmnopqrst'[i]}`, () => go('about')))], about });
  const r = await inspectFake(many);
  assert.equal(r.verdict, 'pass'); assert.match(r.leftOut, /Show o/);
});
test('a failure that is told is told, whatever still turns beside it', () => {
  const o = { name: 'Save', loading: true, after: { root: { role: 'application', name: '' }, title: '', window: { x: 0, y: 0, width: 1, height: 1 } }, how: 'the connection is lost' };
  assert.equal(sentBadly({ ...o, lines: 'It was not saved.' }), undefined); assert.equal(sentBadly({ ...o, lines: 'Saving...' })?.kind, 'stuck_loading');
});
test('a screen that cannot be found again was not judged', async () => {
  let gone = 0; const r = await inspectFake((h) => { let at = 'home'; void h; return { view: () => at === 'home' ? [title('Home'), ...(gone < 2 ? [button('History', () => { at = 'archive'; gone++; })] : []), text('Kept')] : [title('History'), button('Back', () => { at = 'home'; })], back: () => { at = 'home'; } }; });
  assert.equal(r.verdict, 'blocked'); assert.ok(r.unfinished.some((u) => /History/.test(u)));
});
test('the screens of somebody else are not counted as this one', async () => {
  const r = await inspectFake((h) => { let on = false; return { view: () => (on ? [title('Bookmarks'), button('Share')] : [title('Home'), button('Our website', () => { on = true; h.world.after(300, () => h.leave()); })]) }; });
  assert.deepEqual(r.pages, ['Home']); assert.ok(r.missing.some((m) => /opens another application/.test(m)));
});
test('no secret leaves in a report', async () => {
  const r = await inspectFake(pages({ home: () => [title('Home'), text('Total: Optional("hunter2-hunter2")'), button('Show hunter2-hunter2')] }), { secrets: ['hunter2-hunter2'] });
  assert.ok(r.findings.length >= 2); assert.ok(!JSON.stringify(r).includes('hunter2'));
});
test('a secret that a cut falls through is not left in pieces', async () => {
  const secret = 'Zq7#vault key/ü-91x-long-enough-to-cut';
  const cut = await inspectFake(() => ({ view: () => [title('Home'), text(`Total: Optional("${secret.slice(0, 24)}…")`)] }), { credentials: { password: secret } });
  assert.equal(cut.findings.length, 1); assert.ok(!JSON.stringify(cut).includes(secret.slice(0, 14)), 'one the application had already cut');
  for (const at of [50, 70, 130]) {
    const line = `${'Total of everything kept here and there, '.repeat(6).slice(0, at)}${secret} undefined`; const more = `Total: Optional("${line}")`;
    const r = await inspectFake((_h) => { let on = false; return { view: () => on ? [title(line), text(more), text(`${secret}: undefined`), button('Back', () => { on = false; })] : [title(`${'x '.repeat(at / 2)}${secret}`), button(`Show ${line}`, () => { on = true; }), button(`Open ${secret}`)] }; }, { credentials: { password: secret } });
    const out = JSON.stringify(r) + decodeURIComponent(r.findings.map((f) => f.url).join(' ')); assert.ok(r.findings.length > 2);
    for (let n = 6; n <= secret.length; n++) assert.ok(!out.includes(secret.slice(0, n)) && !out.includes(encodeURIComponent(secret.slice(0, n))), `${at}: ${secret.slice(0, n)}`);
  }
});
test('an application that never asks the backend is said to be so', async () => {
  assert.ok((await inspectFake(pages({ home: about }))).missing.some((m) => /never asked the environment/.test(m)));
});
export type { Running };
