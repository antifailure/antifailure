import { test } from 'node:test';
import assert from 'node:assert/strict';
import { saysInvalid } from '../src/ui/words.ts';
import { app, asked, FIELDS, FOUR, inspect, look, wrong, type Shape } from './ui_refused_app.ts';

/** bare is an answer without the port of its server, which is another one each time. */
const bare = (x: unknown): unknown => JSON.parse(JSON.stringify(x ?? null).replace(/http:\/\/127\.0\.0\.1:\d+/g, ''));

test('nothing is typed when the change is not on the server, and what was taken is no finding', { timeout: 600_000 }, async () => {
  const [off, on] = await Promise.all([look('takes', {}, { wrongAnswers: false }), look('takes')]);
  assert.equal(off.r.taken, undefined); assert.ok(wrong(on.posts).length > wrong(off.posts).length, 'more is sent only when it is asked for'); assert.equal(on.r.taken?.length, 1);
  for (const k of ['verdict', 'detail', 'findings', 'pages'] as const) assert.deepEqual(bare(on.r[k]), bare(off.r[k]), k);
  // The checks run side by side and end in any order.
  assert.deepEqual([...on.r.missing].sort(), [...off.r.missing].sort());
});
test('an answer that was not left as it was typed, or was taken only once, asks nothing', { timeout: 600_000 }, async () => {
  const [filled, once] = await Promise.all([look('refuses', { fields: FOUR, dropped: ['company'], refills: true }), look('refuses', { fields: FOUR, minus: 'takes once' })]);
  assert.equal(filled.r.taken, undefined, 'the page filled the field in'); assert.equal(once.r.taken, undefined, 'taken once');
});
test('a server that hangs on a wrong answer leaves no word in the report', { timeout: 600_000 }, async () => {
  const shape: Shape = { fields: FOUR, minus: 'hangs' };
  const [off, on] = await Promise.all([look('refuses', shape, { wrongAnswers: false }), look('refuses', shape)]);
  assert.ok(on.posts.some((b) => b.includes('seats=-1')), 'it was sent'); assert.equal(on.r.taken, undefined);
  // The other checks meet it too, side by side, and say so in any order.
  for (const r of [off.r, on.r]) assert.deepEqual(r.missing.filter((m) => m.includes('did not answer')), []);
  assert.deepEqual(bare(on.r.findings), bare(off.r.findings));
});
test('a page that freezes on a wrong answer leaves no word in the report', { timeout: 600_000 }, async () => {
  const { r, posts } = await look('refuses', { minus: 'freezes the page', fields: FIELDS + '<label>Seats <input name="seats" type="number"></label><label>Rooms <input name="rooms" type="number"></label>' });
  assert.ok(posts.length > 0); assert.equal(r.taken, undefined); assert.deepEqual(r.missing.filter((m) => m.includes('did not answer')), []);
});
test('a limit that is met while wrong answers are typed is not in the report', { timeout: 600_000 }, async () => {
  const { r, posts } = await look('refuses', { fields: FOUR, dropped: ['seats'], minus: 'limits the next page' });
  assert.ok(posts.includes('too fast'), 'it was met'); assert.deepEqual(r.taken?.map((t) => t.control), ['Seats']);
  assert.deepEqual(r.missing.filter((m) => m.includes('too fast')), []);
});
test('at most six are asked, the first of each form before the second of any', { timeout: 600_000 }, async () => {
  const a = await app('takes', { fields: FOUR, dropped: ['email', 'seats', 'company', 'city'] });
  try {
    const { taken } = await inspect(a.url, { startPaths: ['/a', '/b'] }); assert.equal(taken?.length, 6);
    assert.deepEqual(taken.slice(0, 2).map((t) => [t.url, t.control]), [['/a', 'Email'], ['/b', 'Email']]);
  } finally { a.close(); }
});
test('what the page says keeps its secrets', { timeout: 600_000 }, async () => {
  const { r } = await look('takes'); const secret = 'k7Qm2Xw9Lp4Rt8Zs';
  const [a] = await asked('refuses', { message: `Email is not valid, see https://help.example.test/a?token=${secret}` }, r.taken!);
  assert.equal(a?.answer, 'not seen'); assert.ok(!a.why.includes(secret), a.why);
});
test('words that refuse an answer are not words that say something broke', () => {
  for (const t of ['Enter a valid email address', 'Name is required', 'City is too short', "Name can\u2019t be blank", 'Name cannot be empty', 'Seats must be at least 0', 'Use at least 2 characters']) assert.ok(saysInvalid(t), t);
  for (const t of ['Saved', 'Something went wrong. Try again later.', 'Could not save', 'Thanks, we will write to you', 'Page not found', '']) assert.ok(!saysInvalid(t), t);
});
