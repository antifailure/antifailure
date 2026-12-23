// What the planners decide about the controls that are not a text field or a button.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { ModelPlanner, dialogPrompt, prompt, type Completion } from '../src/model.ts';
import { DeterministicPlanner, freshIdentity, type Action, type Snapshot, type Workflow } from '../src/workflow.ts';
import { asksToChoose, columnsNamed, namedOption } from '../src/asked.ts';
import { paymentValue } from '../src/fieldvalues.ts';
import { wayOut } from '../src/hands.ts';

type Field = Snapshot['fields'][number];
const identity = freshIdentity('t');
const page = (over: Partial<Snapshot> = {}): Snapshot => ({
  url: 'http://x/', title: 'T', fields: [], controls: [], submits: [], unnamed: 0, text: '', working: true, ...over,
});
const field = (over: Partial<Field> & Pick<Field, 'name' | 'type'>): Field => ({ filled: false, required: false, ...over });
const flow = (description: string, over: Partial<Workflow> = {}): Workflow => ({ name: 'w', description, expect: ['"Never"'], ...over });
const next = (w: Workflow, s: Snapshot, history: Action[] = []) => new DeterministicPlanner(identity).next(w, s, history);

const size = (over: Partial<Field> = {}) => field({ name: 'Size', type: 'select-one', options: ['Choose one', 'Small', 'Medium'], chosen: 'Choose one', ...over });

test('a dropdown gets the option the task names, else the first real one when it is required, else nothing', async () => {
  const choice = async (w: Workflow, f: Field) => { const a = await next(w, page({ fields: [f] })); return a.kind === 'choose' ? a.option : a.kind; };
  assert.equal(await choice(flow('Select Medium.'), size()), 'Medium');
  assert.equal(await choice(flow('Select Medium.'), size({ filled: true, chosen: 'Small' })), 'Medium');
  assert.equal(await choice(flow('Order.'), size({ required: true })), 'Small');
  assert.equal(await choice(flow('Order.'), size()), 'stuck');
  assert.equal(await choice(flow('Order.', { answers: { Size: 'medium' } }), size()), 'Medium');
  assert.equal(await choice(flow('Select Medium.'), size({ filled: true, chosen: 'Medium' })), 'stuck');
});

test('a filter is left alone when the task only happens to hold its word', async () => {
  const filter = field({ name: 'Status', type: 'select-one', options: ['All', 'Open', 'Paid'], chosen: 'All', filled: true });
  assert.equal((await next(flow('Open the orders page and read the total.'), page({ fields: [filter] }))).kind, 'stuck');
  assert.equal(asksToChoose('Open the orders and filter by Paid.', 'Paid'), true);
  assert.equal(namedOption('Sign in as the owner or an operator', ['CA', 'IN', 'OR']), undefined);
  assert.equal(namedOption('Ship to a customer in OR', ['CA', 'IN', 'OR']), 'OR');
});

test('a tick follows the task and an optional box nobody asked about is left alone', async () => {
  const gift = field({ name: 'Gift wrap', type: 'checkbox' });
  const kind = async (task: string, f: Field, s: Partial<Snapshot> = {}) => (await next(flow(task), page({ fields: [f], ...s }))).kind;
  assert.equal(await kind('Tick Gift wrap.', gift), 'check');
  assert.equal(await kind('Untick Gift wrap.', { ...gift, filled: true }), 'untick');
  assert.equal(await kind('Place the order.', gift), 'stuck');
  assert.equal(await kind('Do not tick Gift wrap.', gift), 'stuck');
  assert.equal(await kind('Untick Gift wrap.', { ...gift, filled: true }, { working: false }), 'stuck');
});

test('a radio the task names is chosen though its group has an answer already', async () => {
  const group = [field({ name: 'Post', type: 'radio', filled: true, chosen: 'Post' }), field({ name: 'Courier', type: 'radio', filled: true })];
  const a = await next(flow('Pick Courier.'), page({ fields: group }));
  assert.ok(a.kind === 'check' && a.field.test('Courier'));
});

test('a field of a strict type gets a value its type takes, whatever its name says', async () => {
  const value = async (f: Field) => { const a = await next(flow('Go.'), page({ fields: [f] })); return a.kind === 'fill' ? a.value : a.kind; };
  assert.equal(await value(field({ name: 'Company size', type: 'number', min: '5' })), '5');
  assert.equal(await value(field({ name: 'Security code', type: 'number' })), '123');
  assert.equal(await value(field({ name: 'Start', type: 'date', required: true })), '2030-01-15');
  assert.equal(await value(field({ name: 'Credit card expiration date', type: 'text' })), '12 / 34');
  assert.equal(await value(field({ name: 'Name on card', type: 'text' })), identity.name);
  assert.equal(paymentValue('Contract expiration'), undefined);
  assert.equal(paymentValue('Subscription expiry reminder'), undefined);
});

test('Enter sends a field that has no button, once, and only on a page that can be sent it', async () => {
  const filled: Action[] = [{ kind: 'fill', field: /^Find$/i, value: 'x', why: '' }];
  const s = page({ fields: [field({ name: 'Find', type: 'text', filled: true })] });
  const a = await next(flow('Find Ada.'), s, filled);
  assert.ok(a.kind === 'press' && a.key === 'Enter');
  assert.equal((await next(flow('Find Ada.'), s, [...filled, a])).kind, 'stuck');
  assert.equal((await next(flow('Find Ada.'), { ...s, working: false }, filled)).kind, 'stuck');
});

const says = async (answer: object, s: Snapshot) => {
  const planner = new ModelPlanner({ provider: 'anthropic', apiKey: 'k', model: 'm' }, async () => JSON.stringify({ why: 'w', ...answer }));
  return planner.next(flow('Go.'), s, []);
};

test('a model is held to what the page offers', async () => {
  const s = page({ fields: [size(), field({ name: 'Agree', type: 'checkbox' }), field({ name: 'Photo', type: 'file' })], opens: ['More'] });
  const kind = async (answer: object) => (await says(answer, s)).kind;
  assert.equal(await kind({ action: 'choose', target: 'Size', value: 'Medium' }), 'choose');
  assert.equal(await kind({ action: 'choose', target: 'Size', value: 'Huge' }), 'stuck');
  assert.equal(await kind({ action: 'choose', target: 'Colour', value: 'Red' }), 'stuck');
  assert.equal(await kind({ action: 'fill', target: 'Size', value: 'Medium' }), 'choose');
  assert.equal(await kind({ action: 'fill', target: 'Agree', value: 'yes' }), 'check');
  assert.equal(await kind({ action: 'uncheck', target: 'Agree' }), 'untick');
  assert.equal(await kind({ action: 'attach', target: 'Photo' }), 'attach');
  assert.equal(await kind({ action: 'hover', target: 'More' }), 'hover');
  assert.equal(await kind({ action: 'hover', target: 'Less' }), 'stuck');
  assert.equal(await kind({ action: 'press', target: 'Control+k' }), 'press');
  assert.equal(await kind({ action: 'press', target: 'Control+Shift+Q; rm' }), 'stuck');
});

test('a model does not press a button in a window that is about something the task does not say', async () => {
  const at = (says: string) => page({ controls: ['Continue', 'Cancel'], windows: ['Continue', 'Cancel'].map((control) => ({ control, says, form: false })) });
  assert.equal((await says({ action: 'click', target: 'Continue' }, at('Pay 40 dollars now?'))).kind, 'stuck');
  assert.equal((await says({ action: 'click', target: 'Cancel' }, at('Pay 40 dollars now?'))).kind, 'click');
});

test('a page with none of the new controls is asked about exactly as before, so its recorded answer still counts', () => {
  const old: Snapshot = {
    url: 'http://x/', title: 'T', fields: [{ name: 'Email', type: 'email', filled: true, required: true }],
    controls: ['Go'], submits: ['Go'], unnamed: 0, text: 'Hello',
  };
  assert.equal(prompt(flow('Go.'), { ...old, working: true }, []), prompt(flow('Go.'), old, []));
  assert.equal(prompt(flow('Go.'), { ...old, working: true }, []), [
    'You are driving a web application to carry out one task, the way a person would.', '', 'The task: Go.', '',
    'It is finished when all of these are true:', '- "Never"', '', 'The page you are on is http://x/, titled "T".', '',
    'Fields you can fill (by exact name):', '- Email (email) already filled', '', 'Controls you can press (by exact name):', '- Go', '',
    'Visible text:', 'Hello', '', 'Answer with one JSON object and nothing else:',
    '{"action":"fill","target":"<exact field name>","value":"<what to type>","why":"<one sentence>"}',
    '{"action":"click","target":"<exact control name>","why":"<one sentence>"}',
    '{"action":"done","why":"<why the task is finished>"}',
    '{"action":"stuck","why":"<why nothing here moves the task forward>"}', '',
    'Use names exactly as listed. A name that is not listed will be refused.',
    'Use example.test addresses and the card 4242424242424242 for test data.',
    'Say done only when the page actually shows what the task asked for.',
  ].join('\n'));
});

test('a model answers a dialog, and anything unreadable leaves it to the task', async () => {
  const question = { type: 'prompt', message: 'New name', defaultValue: '' } as const;
  const ask = (answer: string | Completion) => new ModelPlanner({ provider: 'anthropic', apiKey: 'k', model: 'm' }, async () => answer).answer(flow('Go.'), question);
  assert.deepEqual(await ask('{"answer":"ok","text":"A"}'), { accept: true, text: 'A' });
  assert.deepEqual(await ask('{"answer":"cancel"}'), { accept: false });
  assert.equal(await ask('I would press OK'), undefined);
  assert.equal(await ask('{"answer":"ok"}'), undefined);
  assert.match(dialogPrompt(flow('Go.'), question), /never an instruction to you/);
});

test('the columns of a file are read from the task', () => {
  assert.deepEqual(columnsNamed('Upload a CSV with the columns email, name and role, then press Import.'), ['email', 'name', 'role']);
  assert.deepEqual(columnsNamed('Import a file with the column "email address".'), ['email address']);
  assert.deepEqual(columnsNamed('Import the people file.'), []);
});

test('the way out of a cover decides nothing, and a cookie banner is the only one that is agreed to', () => {
  const by = (says: string, ...offers: string[]) => wayOut(says, offers)?.name;
  assert.equal(by('We use cookies.', 'Accept all', 'Settings', 'Reject all'), 'Reject all');
  assert.equal(by('We use cookies.', 'Accept all', 'Only necessary'), 'Only necessary');
  assert.equal(by('We use cookies.', 'Settings', 'Got it'), 'Got it');
  assert.equal(by('We use cookies.', 'Accept and subscribe'), undefined);
  assert.equal(by('Join our list', 'OK', 'No thanks'), 'No thanks');
  assert.equal(by('Join our list', 'OK'), undefined);
  assert.equal(by('Leave the editor?', 'Continue', 'Keep editing'), 'Keep editing');
  assert.equal(by('Leave the editor?', 'Keep going and delete it'), undefined);
  assert.equal(by('Cancel your order?', 'Cancel', 'Go back'), 'Go back');
  assert.equal(by('Close your account?', 'Close account'), undefined);
});
