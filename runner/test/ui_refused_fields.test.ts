import { test } from 'node:test';
import assert from 'node:assert/strict';
import { asked, FIELDS, FOUR, look, wrong, type Shape } from './ui_refused_app.ts';

test('each field is tried by itself, past what the browser refuses', { timeout: 600_000 }, async () => {
  const shape: Shape = { fields: FOUR, native: true };
  await Promise.all(([['company', 'Company', /^"Company" was left empty and the form was sent with "Save", and the page took it/], ['seats', 'Seats', /^"-1" was typed into "Seats"/], ['email', 'Email', /^"!" was typed into "Email"/], ['city', 'City', /^"!" was typed into "City"/]] as const).map(async ([name, label, detail]) => {
    const { r } = await look('refuses', { ...shape, dropped: [name] });
    assert.deepEqual(r.taken?.map((t) => t.control), [label]); assert.match(r.taken[0]!.detail, detail);
    assert.deepEqual((await asked('refuses', shape, r.taken)).map((a) => a.answer), ['not seen'], name);
  }));
});
test('a field that was given another name is found by its label, and one of two is not guessed', { timeout: 600_000 }, async () => {
  const { r } = await look('takes', { fields: FIELDS }); const { r: city } = await look('refuses', { dropped: ['city'] });
  assert.deepEqual((await asked('refuses', { fields: FIELDS.replace('name="city"', 'name="town"') }, city.taken!)).map((a) => [a.key, a.answer]), [['City', 'not seen']]);
  const two = '<label>Email <input name="a"></label><label>Email <input name="b"></label><label>City <input name="city"></label>';
  assert.deepEqual((await asked('refuses', { fields: two }, r.taken!)).map((a) => a.answer), ['no answer']);
});
const ICON = '<svg width="20" height="20" aria-hidden="true"><path d="M2 2h16v16H2z"/></svg>';
test('a form is found by what the browser calls its button, with a title or an icon too', { timeout: 600_000 }, async () => {
  await Promise.all(([
    ['a title beside the text', '<button title="Keep this person">Save</button>', 'Save'],
    ['an icon beside the text', `<button>${ICON} Save</button>`, 'Save'],
    ['an icon that has a name, beside the text', `<button>${ICON.replace(' aria-hidden="true"', '').replace('<path', '<title>Disk</title><path')} Save</button>`, 'Disk Save'],
    ['only an icon, and a title', `<button title="Save person">${ICON}</button>`, 'Save person'],
    ['only a picture', '<button><img src="data:," width="20" height="20" alt="Save person"></button>', 'Save person'],
    ['an input with a title', '<input type="submit" value="Save" title="Keep this person">', 'Save'],
  ] as const).map(async ([what, send, name]) => {
    const { r } = await look('takes', { send });
    assert.deepEqual(r.taken?.map((t) => [t.control, t.ask.submit]), [['Email', name]], what);
    assert.deepEqual((await asked('refuses', { send }, r.taken)).map((a) => a.answer), ['not seen'], what);
  }));
  // A title that only one version has does not change what the button is called.
  const { r } = await look('takes', { send: '<button title="Keep this person">Save</button>' });
  assert.deepEqual((await asked('refuses', {}, r.taken!)).map((a) => a.answer), ['not seen']);
  for (const inside of [ICON, 'Save']) {
    const { r: harm, posts } = await look('takes', { send: `<button title="Delete everybody">${inside}</button>` });
    assert.deepEqual([harm.taken, posts], [undefined, []], 'one that destroys is left alone, whatever tells it');
  }
});
test('passwords, codes, payments and what deletes are left out', { timeout: 600_000 }, async () => {
  await Promise.all(([
    ['password', { fields: '<label>Password <input name="p"></label>' }],
    ['hidden letters', { fields: '<label>Key to the door <input name="k" type="password"></label>' }],
    ['card', { fields: '<label>Card number <input name="n"></label><label>CVC <input name="cvc"></label><label>Paid by <input name="x" autocomplete="cc-name"></label>' }],
    ['code', { fields: '<label>Verification code <input name="code" autocomplete="one-time-code" maxlength="6"></label>' }],
    ['delete', { button: 'Delete account' }],
  ] as const).map(async ([what, shape]) => { const [on, off] = await Promise.all([look('takes', shape), look('takes', shape, { wrongAnswers: false })]);
    assert.equal(on.r.taken, undefined, what); assert.deepEqual(wrong(on.posts), wrong(off.posts), `${what}: another wrong answer was sent`);
  }));
});
