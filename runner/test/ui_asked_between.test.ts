import { test } from 'node:test';
import assert from 'node:assert/strict';
import { between, only, sends } from './ui_asked_app.ts';

// The report names a button whose two presses could not be compared. On the target branch
// that is no answer: the defect may be old, and nobody calls it so or calls it new.
test('a button the target branch could not compare is neither old nor new, and the one beside it is old', { timeout: 400_000 }, async () => {
  const all = await between(`<button onclick="o.textContent='Saving...'">Star it</button>${sends('Flag it')}`, sends('Star it') + sends('Flag it'), ['double_submit']);
  assert.deepEqual(only(all), { 'double_submit Star it': 'no answer', 'double_submit Flag it': 'seen' }, JSON.stringify(all));
  const star = all['double_submit Star it']!; assert.match(star.why, /could not be looked at in the same way$/); assert.equal(star.aside, undefined, 'it still fails the change');
});
test('a phone the target branch could not compare is no answer about its links, and one it could is', { timeout: 400_000 }, async () => {
  const links = '<style>.m{display:none}@media(max-width:600px){nav{display:none}.m{display:block}}</style><nav><a href="/links">Links</a> <a href="/pixels">Pixels</a></nav>';
  const [open, same] = await Promise.all([between(`${links}<button class="m" style="width:48px;height:48px"></button>`, links, ['gone_on_phone']), between(links, links, ['gone_on_phone'])]);
  assert.deepEqual(Object.values(only(same)), Object.values(only(same)).map(() => 'seen'), JSON.stringify(same));
  assert.deepEqual(Object.values(only(open)), Object.values(only(open)).map(() => 'no answer'), JSON.stringify(open));
});
test('another defect of the same button is new', { timeout: 400_000 }, async () => {
  assert.deepEqual(only(await between(sends('Star it'), '<button>Star it</button>', ['dead_control', 'double_submit'])), { 'dead_control Star it': 'not seen' });
});
test('a target branch that was cut off by its time says nothing of an old defect or a new one', { timeout: 400_000 }, async () => {
  for (const was of [sends('Star it'), '']) {
    const all = await between(was, sends('Star it'), ['double_submit'], 1_500);
    assert.deepEqual(only(all), { 'double_submit Star it': 'no answer' }, JSON.stringify(all)); assert.equal(all['double_submit Star it']!.why, 'the time for it ran out'); assert.equal(all['double_submit Star it']!.aside, undefined);
  }
});

// One line of the report stands for several faults here. A second one beside the old one is
// new, and the old ones stay old when everything around them moved.
test('a second fault behind the same line is new, and the old ones that moved are old', { timeout: 400_000 }, async () => {
  const card = (value: string) => `<section><h2>Card</h2><p>${value}</p></section>`; const pick = (name: string) => `<div style="cursor:pointer" onclick="o.textContent='${name} is chosen'">${name}</div>`;
  const hidden = (name: string) => `<button class="x" onclick="o.textContent='${name} is open'">${name}</button>`;
  const page = (above: string, more: boolean) => `<style>.x{opacity:0;width:60px;height:30px}</style><div>${above}${card('NaN')}${card(more ? 'NaN' : '12')}</div><article>${hidden('Edit')}</article>${more ? `<aside>${hidden('Rename')}</aside>` : ''}
    <article>${pick('Ann')}</article>${more ? `<aside>${pick('Bo')}</aside>` : ''}<script>const price = (v) => v.toFixed(2); const people = () => { price(); }; const teams = () => { price(); }; setTimeout(people);${more ? ' setTimeout(teams);' : ''}</script>`;
  const kinds = ['placeholder_text', 'hidden_until_hover', 'mouse_only', 'uncaught_error'] as const; const old = page('', false);
  const moved = await between(old, page(card('7'), false), kinds); assert.equal(Object.keys(moved).length, 4, JSON.stringify(moved));
  assert.deepEqual(Object.values(only(moved)), Array(4).fill('seen'), JSON.stringify(moved));
  const fresh = await between(old, page(card('7'), true), kinds, 90_000, true); assert.equal(Object.keys(fresh).length, 4, JSON.stringify(fresh));
  assert.deepEqual(Object.values(only(fresh)), Array(4).fill('not seen'), JSON.stringify(fresh));
  assert.equal(fresh['placeholder_text NaN']!.why, 'the target branch shows it once on this page, and this change shows it 2 times, so 1 of them is new');
  assert.match(fresh['hidden_until_hover Edit']!.why, /and not "Rename"/); assert.match(fresh['mouse_only Ann']!.why, /and not "Bo"/);
  assert.match(Object.entries(fresh).find(([k]) => k.startsWith('uncaught_error'))![1].why, /from 1 place in the code, and this change has it from 2$/);
});
