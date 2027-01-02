import { withChoiceService } from '../src/choice-service.ts';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ActionTree, DecisionPath, approvedLinks, exploreControls, type NestedControls } from '../src/decisions.ts';
import { anchored, DeterministicPlanner, freshIdentity, type Action, type Planner, type Snapshot } from '../src/workflow.ts';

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

test('a new run compares reasons and stops before a changed action without saving answers', () => {
  const saved = new DecisionPath();
  const fill = { kind: 'fill', reason: 'known-field', field: /private/, value: 'secret', why: 'private' } as const;
  assert.ok(saved.begin(task, 1));
  saved.reply('GET', 'http://localhost:3000/profile?private', 200);
  assert.ok(saved.choose(fill));
  assert.doesNotMatch(JSON.stringify(saved.events), /private|secret|profile/);
  for (const change of [{ reason: 'required-field' }, { field: /new/ }, { formIndex: 2 }, { value: 'new' }]) {
    const fresh = new DecisionPath(saved.events);
    assert.ok(fresh.begin(task, 1));
    fresh.reply('GET', 'http://localhost:5000/profile', 200);
    assert.equal(fresh.choose({ ...fill, ...change }), 'value' in change);
    assert.equal(fresh.choose(fill), false);
    assert.equal(fresh.different, true);
  }
});

test('response order, repeats and the last status affect replay', () => {
  const save = new DecisionPath();
  save.reply('POST', 'http://local/a', 303);
  save.reply('GET', 'http://local/b', 200, 'http://local/a');
  assert.match(save.events[0]!, /^reply POST 303 /);
  assert.match(save.events[1]!, /^reply GET 200 /);
  const reversed = new DecisionPath(save.events);
  reversed.reply('GET', 'http://local/b', 200, 'http://local/a');
  reversed.reply('POST', 'http://local/a', 303);
  assert.ok(reversed.different);
  assert.equal(reversed.choose({ kind: 'done', why: 'finished' }), false);
  for (const code of [200, 503]) {
    const replay = new DecisionPath(save.events);
    replay.reply('POST', 'http://local/a', 303);
    replay.reply('GET', 'http://local/b', code, 'http://local/a');
    assert.equal(replay.different, code !== 200);
  }
  const extra = new DecisionPath(save.events);
  extra.reply('POST', 'http://local/a', 303);
  extra.reply('POST', 'http://local/a', 303);
  assert.equal(extra.choose({ kind: 'done', why: 'finished' }), false);
});

test('fresh record identifiers do not change the route', () => {
  function route(path: string): string[] {
    const run = new DecisionPath();
    run.reply('GET', 'http://local/' + path, 200);
    return run.events;
  }
  const original = route('profiles/00112233-4455-6677-8899-aabbccddeeff');
  assert.deepEqual(original, route('profiles/00112233-4455-6677-8899-aabbccddeefa'));
  assert.notDeepEqual(original, route('themes/00112233-4455-6677-8899-aabbccddeefa'));
});

test('reordering dropdown choices stops before selecting the new first value', () => {
  const save = new DecisionPath();
  assert.equal(save.option('private-first'), true);
  assert.doesNotMatch(save.events.join(' '), /private/);
  assert.equal(new DecisionPath(save.events).option('private-second'), false);
  assert.equal(new DecisionPath(save.events).option('private-first'), true);
});

test('a dropdown with new IDs compares the choice shown to the user', () => {
  const save = new DecisionPath();
  save.option('00112233-4455-6677-8899-aabbccddeeff', 'Dark');
  const fresh = '00112233-4455-6677-8899-aabbccddeefa';
  assert.ok(new DecisionPath(save.events).option(fresh, 'Dark'));
  assert.equal(new DecisionPath(save.events).option(fresh, 'Light'), false);
});

test('the first segment of a double-slash route is part of the comparison', () => {
  const save = new DecisionPath();
  save.reply('GET', 'http://local//profile/details', 200);
  const fresh = new DecisionPath(save.events);
  fresh.reply('GET', 'http://local//themes/details', 200);
  assert.notDeepEqual(fresh.events, save.events);
});

test('recording responses preserves the links between redirect hops', () => {
  function chain(paths: string[]) {
    const run = new DecisionPath();
    const urls = paths.map((path) => 'http://local/' + path);
    urls.forEach((url, i) => run.reply('GET', url, i === urls.length - 1 ? 200 : 302, urls[i - 1]));
    return run.events;
  }
  assert.notDeepEqual(chain(['start', 'a', 'b', 'end']), chain(['start', 'b', 'a', 'end']));
});

test('a repeated dropdown label cannot stand in for the chosen value', () => {
  const save = new DecisionPath();
  save.option('00112233-4455-6677-8899-aabbccddeeff', 'Dark', false);
  assert.equal(new DecisionPath(save.events).option('00112233-4455-6677-8899-aabbccddeefa', 'Dark', false), false);
});

test('parallel responses compare within a choice, including repeats and the last response', () => {
  const save = new DecisionPath();
  save.reply('GET', 'http://local/a', 200);
  save.reply('GET', 'http://local/b', 204);
  for (const code of [200, 503]) {
    const replay = new DecisionPath(save.events);
    replay.reply('GET', 'http://local/b', 204);
    replay.reply('GET', 'http://local/a', code);
    if (code === 200) assert.deepEqual(replay.events, save.events);
    else assert.ok(replay.events.length > 0);
    assert.equal(replay.different, code !== 200);
    assert.match(replay.observed[0]!, /^reply GET 204 /);
  }
  const extra = new DecisionPath(save.events);
  extra.reply('GET', 'http://local/a', 200);
  extra.reply('GET', 'http://local/a', 200);
  assert.equal(extra.choose({ kind: 'done', why: 'finished' }), false);
});

test('serial reads cannot change order and the first mismatch stops later choices', () => {
  const saved = new DecisionPath();
  saved.reply('GET', 'http://local/a', 200, undefined, 1);
  saved.reply('GET', 'http://local/b', 204, undefined, 2);
  const replay = new DecisionPath(saved.events);
  replay.reply('GET', 'http://local/b', 204, undefined, 1);
  replay.reply('GET', 'http://local/a', 200, undefined, 2);
  assert.equal(replay.choose({ kind: 'done', why: 'finished' }), false);
  assert.equal(replay.begin(task, 2), false);
  assert.equal(replay.events.length, 1);
  assert.match(replay.events[0]!, /^reply GET 204 /);
});

test('replay stops before filling a different form with the same field label', () => {
  const fill = { kind: 'fill', field: /^Email$/, value: 'private', why: 'answer', formIndex: 0 } as const;
  const saved = new DecisionPath();
  assert.ok(saved.choose(fill));
  assert.equal(new DecisionPath(saved.events).choose({ ...fill, formIndex: 1 }), false);
});

test('a legacy POST compares the route while new recordings also compare submitted presence', () => {
  const url = 'https://example.test/apply';
  const original = new DecisionPath();
  original.reply('POST', url, 200);
  assert.match(original.events[0]!, / presence unavailable$/);
  const changedEncoding = new DecisionPath(original.events);
  changedEncoding.reply('POST', url, 200, undefined, 0, [false]);
  assert.equal(changedEncoding.different, true);
  const legacy = original.events.map(event => event.replace(/ presence unavailable$/, ''));
  const replay = new DecisionPath(legacy);
  replay.reply('POST', url, 200, undefined, 0, [true]);
  assert.equal(replay.different, false);
  const moved = new DecisionPath(legacy);
  moved.reply('POST', url + '/other', 200, undefined, 0, [true]);
  assert.equal(moved.different, true);
  const saved = new DecisionPath();
  saved.reply('POST', url, 200, undefined, 0, [true]);
  assert.match(saved.events[0]!, / presence [a-f0-9]{64}$/);
  const cleared = new DecisionPath(saved.events);
  cleared.reply('POST', url, 200, undefined, 0, [false]);
  assert.equal(cleared.different, true);
});

test('a recovery link records a named click', async () => {
  const failed = { ...page, controls: ['Orders'], status: 503, recoveryLinks: ['Orders'] };
  const action = await new ActionTree().next({ ...task, description: 'Open Orders.' }, failed, [], rules);
  const path = new DecisionPath();
  path.choose(action, failed);
  assert.match(path.events[0]!, /^click named-control [0-9a-f]{64}$/);
});

test('implicit form ownership follows a stable form without a submit button', () => {
  const fill = { kind: 'fill', field: /^Email$/, value: 'private', why: 'answer', formIndex: 0 } as const;
  const saved = new DecisionPath();
  saved.choose(fill, { ...page, formOwners: ['profile', 'alerts'] });
  const reordered = { ...page, formOwners: ['alerts', 'profile'] };
  assert.ok(new DecisionPath(saved.events).choose({ ...fill, formIndex: 1 }, reordered));
  assert.equal(new DecisionPath(saved.events).choose(fill, reordered), false);
});

test('an opening receipt cannot replace filling and submitting the requested form', async () => {
  const tree = new ActionTree();
  const workflow = { ...task, description: 'Press Apply.' };
  const adviser: Planner = { async next() { return { kind: 'done', why: 'Already visible' }; } };
  const form = {
    ...page, text: 'saved', controls: [], submits: [],
    submitForms: { Apply: { index: 0, skipsValidation: false } },
    fields: [{ name: 'Email', type: 'email', required: true, filled: false, formIndex: 0 }],
  };
  const fill = await tree.next(workflow, form, [], rules, adviser);
  assert.equal(fill.kind, 'fill');
  const ready = { ...form, controls: ['Apply'], submits: ['Apply'], fields: [] };
  assert.equal((await tree.next(workflow, ready, [fill], rules, adviser)).kind, 'click');
});

test('an adviser can supply a number for the opening form without changing its owner', async () => {
  const form = {
    ...page, submitForms: { Apply: { index: 1, skipsValidation: false } },
    fields: [{ name: 'Quantity', type: 'number', required: true, filled: false, formIndex: 1 }],
  };
  const action = await new ActionTree().next({ ...task, description: 'Press Apply.' }, form, [], rules,
    { async next() { return { kind: 'fill', field: /^Quantity$/, value: '42', why: 'Number requested' }; } });
  assert.equal(action.kind, 'fill');
  assert.equal(action.formIndex, 1);
  assert.equal(action.value, '42');
});

test('discover only distinct visible navigation inside the permitted section', async () => {
  const tree = new ActionTree('http://127.0.0.1:8000');
  const goal = { ...task, startPath: '/guide', description: 'Read Maps.', discoverViews: true };
  const view = {
    ...page, url: 'http://127.0.0.1:8000/guide', submits: [],
    controls: ['Maps', 'Trails', 'Places', 'Elsewhere'],
    ambiguous: ['Places'],
    navigation: [
      { name: 'Maps', path: '/guide/maps' },
      { name: 'Trails', path: '/guide/trails' },
      { name: 'Places', path: '/guide/places' },
      { name: 'Hidden', path: '/guide/hidden' },
      { name: 'Elsewhere', path: '/other/elsewhere' },
    ],
  };
  await tree.next(goal, view, [], rules);
  assert.deepEqual([...tree.alternatives], ['trails']);
  await tree.next(goal, { ...view, status: 403 }, [], rules);
  assert.equal(tree.alternatives.size, 0);
  await tree.next({ ...goal, discoverViews: false }, view, [], rules);
  assert.equal(tree.alternatives.size, 0);
});

test('a later recovery link cannot replace the required opening action', async () => {
  const failed = { ...page, controls: ['Orders'], status: 500, recoveryLinks: ['Orders'] };
  const action = await new ActionTree().next({ ...task, description: 'Click Pay. Open Orders.' }, failed, [], rules);
  assert.equal(action.kind, 'stuck');
  assert.ok(action.missingControl);
});

test('an explicit purpose can follow the requested recovery link', async () => {
  const failed = { ...page, controls: ['Orders'], status: 500, recoveryLinks: ['Orders'] };
  const action = await new ActionTree().next({ ...task, description: 'Click Orders to view the receipt.' }, failed, [], rules);
  assert.equal(action.kind, 'click');
  assert.equal(action.linkOnly, true);
  assert.ok(action.control.test('Orders'));
});

test('a sequence keeps a complete opening label with a purpose phrase', async () => {
  const label = 'Orders to view the receipt';
  const screen = { ...page, controls: ['Orders', label] };
  const action = await rules.next({ ...task, description: 'Click Orders to view the receipt then Close.' }, screen, []);
  assert.equal(action.kind, 'click');
  assert.ok(action.control.test(label));
  assert.ok(!action.control.test('Orders'));
});

const serviceFree = (...args: Parameters<typeof exploreControls>) =>
  withChoiceService({ base_url: '', choiceService: 'none' }, () => exploreControls(...args));

test('a sibling pass cannot erase a failure and no choice runs past the shared budget', async () => {
  const path = new DecisionPath();
  const labels = ['Delivery', 'Pickup'];
  const result = await serviceFree('example', labels, Date.now() + 5000, path, async choice => {
    assert.equal(choice.ordinal, labels.indexOf(choice.label) + 1);
    const item = choice.resolve([{ label: 'Delete' }, ...labels.map(label => ({ label }))]);
    assert.equal(item?.label, choice.label);
    assert.equal(choice.resolve([{ label: 'Pickup' }]), undefined);
    const cause = choice.label === 'Delivery' ? 'expectation-not-met' : 'succeeded';
    return { cause, detail: 'private', output: 'private' };
  });
  assert.equal(result.outcome.cause, 'expectation-not-met');
  assert.deepEqual(result.controlVerdicts, ['fail', 'pass']);
  const incomplete = await serviceFree('example', labels, Date.now() + 5000, undefined,
    async choice => ({ cause: choice.ordinal === 1 ? 'page-unreadable' : 'environment-incomplete', detail: '', output: '' }));
  assert.deepEqual(incomplete.controlVerdicts, ['unverified', 'blocked']);
  assert.equal(incomplete.outcome.cause, 'environment-incomplete');
  assert.doesNotMatch(path.events.join(' '), /Delivery|Pickup|private/);
  for (const invalid of [labels, ['Pickup', 'Pickup'], Array.from('123456789')]) {
    const stopped = await serviceFree('example', invalid, invalid === labels ? 0 : Date.now() + 5000,
      undefined, async () => assert.fail('must not launch'));
    assert.equal(stopped.outcome.cause, invalid === labels ? 'budget-exhausted' : 'environment-incomplete');
  }
});

test('nested approvals share one limit and one deadline with the opening menu', async () => {
  const labels = ['Delivery', 'Pickup'];
  const never = async () => assert.fail('must not launch');
  for (const nested of [
    { Unknown: ['A', 'B'] },
    { Delivery: ['A', 'A'] },
    { Delivery: ['A'] },
    { Delivery: [...'abcdefgh'] },
    { Delivery: ['A', 'B'], Pickup: ['A', 'B'] },
    {},
  ] as NestedControls[]) {
    const rejected = await exploreControls('terminal', labels, Date.now() + 5000, undefined, never, nested);
    assert.equal(rejected.outcome.cause, 'environment-incomplete');
    assert.match(rejected.outcome.detail, /distinct approved paths/);
    assert.deepEqual(rejected.leaves, []);
  }
  const expired = await exploreControls('terminal', labels, 0, undefined, never,
    { Delivery: ['A', 'B'] });
  assert.equal(expired.outcome.cause, 'budget-exhausted');
  assert.deepEqual(expired.leaves.map(leaf => leaf.status), ['blocked', 'not-run', 'not-run']);
});

test('saved link advice cannot expand approval or resolve an ambiguous or forbidden action', async () => {
  const link = { name: 'Apply', path: '/apply' };
  const offered = { ...page, submits: [], navigation: [link] };
  const settings = (links: unknown[]) => JSON.stringify({ profile: links });
  assert.equal(approvedLinks(undefined, task), undefined);
  assert.equal(approvedLinks('{}', task), undefined);
  assert.deepEqual(approvedLinks(settings([link]), task), [link]);
  for (const value of ['invalid', settings([link, link]), settings([{ ...link, path: '//other' }]), settings([null])]) {
    assert.deepEqual(approvedLinks(value, task), []);
  }
  const never = async (): Promise<never> => assert.fail('must not ask the model');
  for (const snapshot of [
    { ...offered, ambiguous: ['Apply'] }, { ...offered, controls: ['Apply', 'apply'] },
    { ...offered, submits: ['Apply'] }, { ...offered, navigation: [] },
  ]) {
    assert.equal(await new DecisionPath().advisedLink(task, snapshot, [link], never), undefined);
  }
  assert.equal(await new DecisionPath().advisedLink({ ...task, description: 'Do not press Apply.' },
    offered, [link], never), undefined);
  assert.equal(await new DecisionPath().advisedLink(task, offered, [link], never, /^Other$/), undefined);
  const saved = new DecisionPath();
  assert.deepEqual(await saved.advisedLink(task, offered, [link], async () => 'Apply'), link);
  const replay = () => new DecisionPath(saved.events);
  assert.equal(await replay().advisedLink({ ...task, persona: 'someone else' }, offered, [link], never), undefined);
  assert.equal(await replay().advisedLink(task, offered, [], never), undefined);
  assert.equal(await new DecisionPath([]).advisedLink(task, offered, [link], never), undefined);
  assert.deepEqual(await replay().advisedLink(task, offered, [link], never), link);
});

test('a model is asked for a label no control has, and never for one that two share', async () => {
  let calls = 0;
  const adviser: Planner = { async next() { calls++; return { kind: 'click', control: /^Check out$/, why: 'the same step' }; } };
  const goal = { ...task, description: 'Click Checkout.' };
  const shop = { ...page, controls: ['Check out'], submits: [] };
  const action = await new ActionTree().next(goal, shop, [], rules, adviser);
  assert.ok(action.kind === 'click' && action.control.test('Check out'));
  assert.equal(calls, 1);
  const two = await new ActionTree().next(goal, { ...shop, controls: ['Checkout', 'Check out'], ambiguous: ['Checkout'] }, [], rules, adviser);
  assert.ok(two.kind === 'stuck' && two.missingControl);
  assert.equal(calls, 1);
  const claimed = await new ActionTree().next(goal, shop, [], rules, { async next() { return { kind: 'done', why: 'seen' }; } });
  assert.equal(claimed.kind, 'stuck');
});

test('what a model suggests for a label no control has must be that step or lead to it', async () => {
  const asks = (name: string, controls: string[], description = 'Click Checkout.') => new ActionTree().next(
    { ...task, description }, { ...page, controls, submits: [] }, [], rules,
    { async next() { return { kind: 'click', control: anchored(name), why: 'looks right' }; } });
  for (const [name, description] of [['Delete account', 'Click Checkout.'], ['Pay now', 'Click Checkout.'],
    ['Save', 'Click Save draft.'], ['Cancel checkout', 'Click Checkout.'], ['Not on the page', 'Click Checkout.']] as const) {
    const action = await asks(name, ['Delete account', 'Pay now', 'Save', 'Cancel checkout'], description);
    assert.ok(action.kind === 'stuck' && action.missingControl, name);
  }
  for (const [name, description] of [['Check out', 'Click Checkout.'], ['Your basket', 'Click Checkout.'],
    ['Delete the account', 'Click Delete account.']] as const) {
    const action = await asks(name, ['Check out', 'Your basket', 'Delete the account'], description);
    assert.ok(action.kind === 'click' && action.control.test(name), name);
  }
});

test('a model is held to the task when the rules had nothing to refuse', async () => {
  const click = (description: string, name: string, over: Partial<Snapshot> = {}, history: Action[] = []) => new ActionTree().next(
    { ...task, description }, { ...page, controls: ['Next', 'Delete account', 'Revoke token', 'Pay now'], submits: [], ...over }, history, rules,
    { async next() { return { kind: 'click', control: anchored(name), why: 'it is big' }; } });
  const named = (action: Action, name: string) => assert.ok(action.kind === 'stuck' && action.missingControl && action.why.includes(`"${name}"`), `${name} ${action.why}`);
  // The rules would press Next here, or find nothing at all.
  named(await click('Press the big button.', 'Delete account'), 'Delete account');
  named(await click('Press the big button.', 'Delete account', { controls: ['Delete account', 'Help'] }), 'Delete account');
  named(await click('Press Next, then press the red button.', 'Revoke token', { controls: ['Help', 'Revoke token'], submitForms: {} },
    [{ kind: 'click', control: anchored('Next'), why: 'first' }]), 'Revoke token');
  // No step is pending here, and a press that came before allows nothing.
  named(await click('Press Next.', 'Delete account', { controls: ['Help', 'Delete account'], submitForms: {} },
    [{ kind: 'click', control: anchored('Next'), why: 'first' }]), 'Delete account');
  named(await click('Look around.', 'Revoke token'), 'Revoke token');
  named(await click('Look at the total. Do not pay.', 'Pay now'), 'Pay now');
  assert.equal((await click('Look at the total.', 'Pay now')).kind, 'click');
});

test('a label that is only a word for a control allows no other button', async () => {
  for (const control of ['Pay now', 'Delete account']) {
    for (const [description, history] of [['Press Menu.', []], ['Press Next, then press Menu.', [{ kind: 'click', control: anchored('Next'), why: 'first' }]]] as const) {
      const action = await new ActionTree().next({ ...task, description }, { ...page, controls: [control], submits: [control], submitForms: {} }, [...history], rules,
        { async next() { return { kind: 'click', control: anchored(control), why: 'it is there' }; } });
      assert.equal(action.kind, 'stuck', `${description} ${control}`);
    }
  }
});

test('a model never presses what a described step does not ask for', async () => {
  const asks = (description: string, name = 'Delete account', submits: string[] = []) => new ActionTree().next(
    { ...task, description }, { ...page, controls: ['Next', 'Delete account', 'Place order', 'Cancel'].slice(submits.length), submits }, [], rules,
    { async next() { return { kind: 'click', control: anchored(name), why: 'it is big' }; } });
  assert.equal((await asks('Press the big button.')).kind, 'stuck');
  assert.equal((await asks('Press the big button to delete the account.')).kind, 'click');
  assert.equal((await asks('Press the big button.', 'Cancel')).kind, 'click');
  // The rules refuse the only button that sends the form, and the model finds the right one.
  assert.equal((await asks('Press the big button.', 'Place order', ['Delete account'])).kind, 'click');
  assert.equal((await asks('Press the big button.', 'Delete account', ['Delete account'])).kind, 'stuck');
});

test('a model cannot bring back the button that was already pressed on a page that stayed the same', async () => {
  const goal = { name: 'post', description: 'Press "Save draft" and "Publish".', expect: ['"Your post is online"'] };
  const post = { ...page, controls: ['Save draft', 'Publish'], submits: ['Save draft', 'Publish'] };
  let asked = 0;
  const adviser: Planner = { async next() { asked++; return { kind: 'click', control: /^Save draft$/, why: 'save first' }; } };
  // The step is the planner's, so only the model is in doubt here.
  const steps: Planner = { async next(_task, _page, history) {
    return { kind: 'click', control: history.length ? /^Publish$/ : /^Save draft$/, reason: 'only-control', why: 'the next step' };
  } };
  const tree = new ActionTree();
  const first = await tree.next(goal, post, [], steps, adviser);
  assert.ok(first.kind === 'click' && first.control.test('Save draft'));
  const before = asked;
  const second = await tree.next(goal, post, [first], steps, adviser);
  assert.ok(asked > before, 'the model was asked');
  assert.ok(second.kind === 'click' && second.control.test('Publish') && !second.control.test('Save draft'), JSON.stringify(second));
  assert.equal((await tree.next(goal, post, [first, second], steps, adviser)).kind, 'stuck');
});
