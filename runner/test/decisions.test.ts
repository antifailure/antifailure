import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ActionTree } from '../src/decisions.ts';
import { DeterministicPlanner, freshIdentity, type Planner, type Snapshot } from '../src/workflow.ts';

const task = { name: 'profile', description: 'Save my profile.', expect: ['"saved"'] };
const page: Snapshot = {
  url: '/profile', title: '', fields: [], controls: ['Apply'], submits: ['Apply'], unnamed: 0, text: '',
};
const rules = new DeterministicPlanner(freshIdentity('profile'));

test('retry repeats a matching choice, but a different screen needs a new decision', async () => {
  const tree = new ActionTree();
  let calls = 0;
  const adviser: Planner = { async next() {
    calls++;
    return { kind: 'click', control: /^Apply$/, why: 'send' };
  } };
  const first = await tree.next(task, page, [], rules, adviser);
  assert.equal(first.kind, 'click');
  assert.equal((await tree.next(task, page, [first], rules, adviser)).kind, 'stuck');
  assert.equal((await tree.next(task, page, [], rules, adviser)).kind, 'click');
  assert.equal(calls, 1);
  await tree.next(task, { ...page, text: 'Check changes' }, [], rules, adviser);
  assert.equal(calls, 2);
  assert.equal((await tree.next(task, { ...page, text: 'saved' }, [], rules, adviser)).kind, 'done');
  assert.equal((await tree.next(task, { ...page, status: 503 }, [], rules, adviser)).kind, 'stuck');
  assert.equal(calls, 2);
});

test('a named action takes precedence over a model suggestion', async () => {
  const tree = new ActionTree();
  const result = await tree.next({ ...task, description: 'Press Apply.' }, page, [], rules,
    { async next() { throw new Error('unexpected model request'); } });
  assert.equal(result.kind, 'click');
});

test('a required dropdown is not an instruction to select the first option', async () => {
  const fields = [{ name: 'Country', type: 'select-one', required: true, filled: false }];
  const action = await new ActionTree().next({ ...task, description: 'Select France.' },
    { ...page, fields }, [], rules, { async next() {
      return { kind: 'fill', field: /^Country$/, value: 'France', why: 'requested' };
    } });
  assert.equal(action.kind, 'fill');
});

test('a loose text match still needs confirmation', async () => {
  const action = await new ActionTree().next({ ...task, expect: ['Profile saved'] },
    { ...page, text: 'Profile saved' }, [], rules, { async next() {
      return { kind: 'click', control: /^Apply$/, why: 'the text is only an example' };
    } });
  assert.equal(action.kind, 'click');
});

test('a forbidden button is not an instruction to press it', async () => {
  const action = await new ActionTree().next({ ...task, description: 'Do not press Apply.' },
    page, [], rules, { async next() {
      return { kind: 'stuck', why: 'no permitted choice' };
    } });
  assert.equal(action.kind, 'stuck');
});

test('the runner can check a required radio button even when the adviser cannot', async () => {
  const fields = [{ name: 'Morning', type: 'radio', required: true, filled: false }];
  const action = await new ActionTree().next(task, { ...page, fields }, [], rules,
    { async next() { throw new Error('the adviser has no check action'); } });
  assert.equal(action.kind, 'check');
});

test('only other navigation choices actually offered by the copy can branch', async () => {
  const tree = new ActionTree('http://127.0.0.1:8000');
  const calendar = { ...task, startPath: '/calendar', description: 'Read Month, Week, Day view or Agenda.' };
  const view = {
    ...page, url: 'http://127.0.0.1:8000/calendar', submits: [],
    controls: ['Month', 'Week', 'Day view', 'Agenda', 'Archive'],
    navigation: [
      { name: 'Month', path: '/calendar/month' },
      { name: 'Week', path: '/calendar/week' },
      { name: 'Day view', path: '/calendar/day-view' },
      { name: 'Agenda', path: '/elsewhere' },
      { name: 'Archive', path: '/calendar/archive' },
    ],
  };
  const first = await tree.next(calendar, view, [], rules);
  assert.equal(first.kind, 'click');
  assert.deepEqual([...tree.alternatives], ['week', 'day-view']);
  await tree.next(calendar, { ...view, navigation: view.navigation.slice(0, 2) }, [], rules);
  assert.deepEqual([...tree.alternatives], ['week']);
  await tree.next(calendar, { ...view, url: 'https://example.test/' }, [], rules);
  assert.equal(tree.alternatives.size, 0);
});
