import { test } from 'node:test';
import assert from 'node:assert/strict';
import { saysInvalid } from '../src/ui/words.ts';
import { app, asked, FIELDS, inspect, look, type Shape } from './ui_refused_app.ts';

const FOUR = '<label>Email <input name="email" type="email" required></label><label>Seats <input name="seats" type="number" min="0"></label><label>Company * <input name="company" required></label><label>City <input name="city"></label><label>Notes <textarea name="notes"></textarea></label>';
test('each field is tried by itself, past what the browser refuses', { timeout: 300_000 }, async () => {
  const shape: Shape = { fields: FOUR, native: true };
  await Promise.all(([['company', 'Company', /^"Company" was left empty and the form was sent with "Save", and the page took it/], ['seats', 'Seats', /^"-1" was typed into "Seats"/], ['email', 'Email', /^"!" was typed into "Email"/], ['city', 'City', /^"!" was typed into "City"/]] as const).map(async ([name, label, detail]) => {
    const { r } = await look('refuses', { ...shape, dropped: [name] });
    assert.deepEqual(r.taken?.map((t) => t.control), [label]); assert.match(r.taken[0]!.detail, detail);
    assert.deepEqual((await asked('refuses', shape, r.taken)).map((a) => a.answer), ['not seen'], name);
  }));
});
test('a field that was given another name is found by its label, and one of two is not guessed', { timeout: 200_000 }, async () => {
  const { r } = await look('takes', { fields: FIELDS }); const { r: city } = await look('refuses', { dropped: ['city'] });
  assert.deepEqual((await asked('refuses', { fields: FIELDS.replace('name="city"', 'name="town"') }, city.taken!)).map((a) => [a.key, a.answer]), [['City', 'not seen']]);
  const two = '<label>Email <input name="a"></label><label>Email <input name="b"></label><label>City <input name="city"></label>';
  assert.deepEqual((await asked('refuses', { fields: two }, r.taken!)).map((a) => a.answer), ['no answer']);
});
const ICON = '<svg width="20" height="20" aria-hidden="true"><path d="M2 2h16v16H2z"/></svg>';
test('a form is found by what the browser calls its button, with a title or an icon too', { timeout: 300_000 }, async () => {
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
/** wrong are the wrong answers that were sent. The check of what a refused form loses sends some too. */
const wrong = (posts: readonly string[]) => posts.filter((b) => /=(?:%21|-1)(?:&|$)/.test(b)).sort();
test('passwords, codes, payments and what deletes are left out', { timeout: 300_000 }, async () => {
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
test('nothing is typed when the change is not on the server, and what was taken is no finding', { timeout: 200_000 }, async () => {
  const [off, on] = await Promise.all([look('takes', {}, { wrongAnswers: false }), look('takes')]);
  assert.equal(off.r.taken, undefined); assert.ok(wrong(on.posts).length > wrong(off.posts).length, 'more is sent only when it is asked for'); assert.equal(on.r.taken?.length, 1);
  for (const k of ['verdict', 'detail', 'findings', 'pages'] as const) assert.deepEqual(on.r[k], off.r[k], k);
  // The checks run side by side and end in any order.
  assert.deepEqual([...on.r.missing].sort(), [...off.r.missing].sort());
});
test('an answer that was not left as it was typed, or was taken only once, asks nothing', { timeout: 300_000 }, async () => {
  assert.equal((await look('refuses', { fields: FOUR, dropped: ['company'], refills: true })).r.taken, undefined, 'the page filled the field in');
  assert.equal((await look('refuses', { fields: FOUR, minus: 'takes once' })).r.taken, undefined);
});
test('what was seen once is never new: refused once before, or taken once now', { timeout: 300_000 }, async () => {
  for (const script of [false, true]) {
    const { r } = await look('takes', { script }); assert.equal(r.taken?.length, 1);
    assert.deepEqual((await asked('refuses once', { script }, r.taken)).map((a) => a.answer), ['no answer']);
    assert.deepEqual((await asked('refuses', { script }, r.taken)).map((a) => a.answer), ['not seen'], 'refused each time it is');
  }
  assert.equal((await look('refuses', { fields: FOUR, minus: 'takes once' })).r.taken, undefined);
});
test('a server that hangs on a wrong answer leaves no word in the report', { timeout: 300_000 }, async () => {
  const shape: Shape = { fields: FOUR, minus: 'hangs' };
  const [off, on] = await Promise.all([look('refuses', shape, { wrongAnswers: false }), look('refuses', shape)]);
  assert.ok(on.posts.some((b) => b.includes('seats=-1')), 'it was sent'); assert.equal(on.r.taken, undefined);
  // The other checks meet it too, side by side, and say so in any order.
  for (const r of [off.r, on.r]) assert.deepEqual(r.missing.filter((m) => m.includes('did not answer')), []);
  assert.deepEqual(on.r.findings, off.r.findings);
});
test('a page that freezes on a wrong answer leaves no word in the report', { timeout: 300_000 }, async () => {
  const { r, posts } = await look('refuses', { minus: 'freezes the page', fields: FIELDS + '<label>Seats <input name="seats" type="number"></label><label>Rooms <input name="rooms" type="number"></label>' });
  assert.ok(posts.length > 0); assert.equal(r.taken, undefined); assert.deepEqual(r.missing.filter((m) => m.includes('did not answer')), []);
});
test('a limit that is met while wrong answers are typed is not in the report', { timeout: 300_000 }, async () => {
  const { r, posts } = await look('refuses', { fields: FOUR, dropped: ['seats'], minus: 'limits the next page' });
  assert.ok(posts.includes('too fast'), 'it was met'); assert.deepEqual(r.taken?.map((t) => t.control), ['Seats']);
  assert.deepEqual(r.missing.filter((m) => m.includes('too fast')), []);
});
test('at most six are asked, the first of each form before the second of any', { timeout: 300_000 }, async () => {
  const a = await app('takes', { fields: FOUR, dropped: ['email', 'seats', 'company', 'city'] });
  try {
    const { taken } = await inspect(a.url, { startPaths: ['/a', '/b'] }); assert.equal(taken?.length, 6);
    assert.deepEqual(taken.slice(0, 2).map((t) => [t.url, t.control]), [['/a', 'Email'], ['/b', 'Email']]);
  } finally { a.close(); }
});
test('what the page says keeps its secrets', { timeout: 200_000 }, async () => {
  const { r } = await look('takes'); const secret = 'k7Qm2Xw9Lp4Rt8Zs';
  const [a] = await asked('refuses', { message: `Email is not valid, see https://help.example.test/a?token=${secret}` }, r.taken!);
  assert.equal(a?.answer, 'not seen'); assert.ok(!a.why.includes(secret), a.why);
});
test('words that refuse an answer are not words that say something broke', () => {
  for (const t of ['Enter a valid email address', 'Name is required', 'City is too short', "Name can\u2019t be blank", 'Name cannot be empty', 'Seats must be at least 0', 'Use at least 2 characters']) assert.ok(saysInvalid(t), t);
  for (const t of ['Saved', 'Something went wrong. Try again later.', 'Could not save', 'Thanks, we will write to you', 'Page not found', '']) assert.ok(!saysInvalid(t), t);
});
