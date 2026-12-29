import { test } from 'node:test';
import assert from 'node:assert/strict';
import { answers, ask, blocking, name } from './ui_asked_app.ts';
import { BUILDS } from './ui_minified.ts';

test('a second component that throws the error of an old one is new', { timeout: 400_000 }, async () => {
  const crash = async (bundle: keyof typeof BUILDS) => { const found = (await blocking({ clean: true, bundle })).filter((f) => f.kind === 'uncaught_error'); assert.equal(found.length, 1, JSON.stringify(found.map(name))); assert.match(found[0]!.detail, /reading 'map'\)/); assert.ok(!('place' in found[0]!)); return found; };
  const said = async (was: keyof typeof BUILDS, now: keyof typeof BUILDS) => Object.values(await answers({ clean: true, bundle: was }, { clean: true, bundle: now }, await crash(now)))[0]!;
  const fresh = await said('old', 'both'); assert.equal(fresh.answer, 'not seen', fresh.why); assert.match(fresh.why, /^the target branch has the same error from 1 place in the code, and this change has it from 2$/);
  assert.equal((await said('old', 'moved')).answer, 'seen', 'the lines of the file moved');
  assert.equal((await said('old', 'twice')).answer, 'seen', 'one place that throws twice is one');
  assert.equal((await said('both', 'old')).answer, 'seen', 'one of two went away');
});
test('a page the target branch does not have is new', { timeout: 400_000 }, async () => {
  const found = (await blocking({ page: true })).filter((f) => f.url === '/reports'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({}, { page: true }, found)), ['not seen']);
});
test('a page opened by its address that the target branch does not have is new', { timeout: 400_000 }, async () => {
  const found = (await blocking({ page: true }, ['/reports'])).filter((f) => f.url === '/reports'); assert.equal(found.length, 1);
  assert.deepEqual(Object.values(await ask({}, { page: true }, found)), ['not seen']);
});
test('a target branch that does not work has no answer', { timeout: 400_000 }, async () => {
  const found = (await blocking({})).slice(0, 1);
  assert.deepEqual(Object.values(await ask({ down: true }, {}, found)), ['no answer']);
});
test('what does not show again on this change is not called new and is not dropped', { timeout: 400_000 }, async () => {
  const found = await blocking({}); const said = await answers({ clean: true, button: true }, { clean: true, button: true }, found);
  for (const [k, a] of Object.entries(said)) { assert.equal(a.answer, 'no answer', k); assert.equal(a.aside, 'did not show again', `${k}: ${a.why}`); }
});
test('a change that does not answer a second time sets nothing aside', { timeout: 400_000 }, async () => {
  const found = (await blocking({})).slice(0, 1); const [a] = Object.values(await answers({ clean: true }, { down: true }, found));
  assert.equal(a!.answer, 'no answer'); assert.equal(a!.aside, undefined);
});
test('a new defect that shows every second time is new or is said to be open', { timeout: 400_000 }, async () => {
  const found = (await blocking({ odd: true })).filter((f) => name(f) === 'uncaught_error the odd one broke'); assert.equal(found.length, 1);
  const [a] = Object.values(await answers({}, { odd: true }, found));
  assert.ok(a!.answer === 'not seen' || a!.aside === 'did not show again', JSON.stringify(a));
});
test('a new faint text beside an old one is named', { timeout: 400_000 }, async () => {
  const found = (await blocking({ planted: 'low_contrast' })).filter((f) => f.kind === 'low_contrast'); assert.equal(found.length, 1);
  const [a] = Object.values(await answers({}, { planted: 'low_contrast' }, found));
  assert.equal(a!.answer, 'not seen'); assert.match(a!.why, /^the target branch shows some of it, and not "/);
});
