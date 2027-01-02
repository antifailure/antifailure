// "Press Checkout, then press the confirm button." is two presses. A task that did only the
// first has not been done, whatever the page says.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createServer } from 'node:http';
import { once } from 'node:events';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';
import { anchored, type Planner } from '../src/workflow.ts';

const form = (action: string, label: string, fields = '') => `<form method="post" action="${action}">${fields}<button>${label}</button></form>`;

/** Every page after the first one already shows what the task expects, unless it has a
 *  heading of its own. */
async function drive(description: string, first: string, after: Record<string, string> = {}, planner?: Planner) {
  const sent: string[] = [];
  const app = createServer((q, r) => {
    r.writeHead(200, { 'content-type': 'text/html' });
    if (q.url !== '/' && q.url !== '/favicon.ico') sent.push(q.url!);
    r.end(q.url === '/' ? first : (after[q.url!]?.startsWith('<h1>') ? '' : '<h1>Receipt 1</h1>') + (after[q.url!] ?? ''));
  });
  app.listen(0, '127.0.0.1');
  await once(app, 'listening');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-named-step-'));
  try {
    const [result] = await run({
      baseURL: `http://127.0.0.1:${(app.address() as AddressInfo).port}`, artifacts, personas: [], headless: true, attempts: 1, ...(planner ? { planner } : {}),
      workflows: [{ name: 'order', description, expect: ['"Receipt 1"'], startPath: '/' }],
    });
    return { verdict: result!.outcome.verdict, detail: result!.outcome.detail, sent: sent.join(' ') };
  } finally {
    app.closeAllConnections();
    app.close();
    rmSync(artifacts, { recursive: true, force: true });
  }
}

const checkout = form('/checkout', 'Checkout');

test('a task does not pass while a step it says to press was never there', async () => {
  for (const description of [
    'Press Checkout then press the confirm button.',
    'Press Checkout, then press the confirm button.',
    'Press Checkout and then click the confirm button.',
    'Press Checkout. Then tap the confirm button.',
    'Press the checkout button, then press the confirm button.',
    'Press Checkout, then press the confirm button. The receipt is shown.',
    'Press Checkout, then wait for the receipt, then press the confirm button.',
    'Press Checkout, then press "confirm".',
    'Press Checkout, then "confirm".',
  ]) {
    const { verdict, detail, sent } = await drive(description, checkout);
    assert.equal(verdict, 'blocked', `${description} ${detail}`);
    assert.equal(sent, '/checkout', description);
  }
});

test('pressing something else on the way does not close the step', async () => {
  const { verdict, detail, sent } = await drive('Press Checkout, then press the confirm button.', checkout,
    { '/checkout': '<h1>Delivery</h1>' + form('/next', 'Continue') });
  assert.equal(verdict, 'blocked', detail);
  assert.equal(sent, '/checkout /next');
});

test('a form on the way does not close the step either', async () => {
  const field = '<label>Email <input name="email" type="email" required></label>';
  for (const page of [form('/sent', 'Create', field), field]) {
    const { verdict, detail } = await drive('Press Sign up, then fill in the form and submit, then press Confirm.', form('/form', 'Sign up'), { '/form': page });
    assert.equal(verdict, 'blocked', detail);
  }
});

test('the step is pressed when it is there', async () => {
  for (const [description, label] of [
    ['Press Checkout, then press the confirm button.', 'Confirm'],
    ['Press Checkout, then press the confirm button.', 'Confirm order'],
    ['Press Checkout, then press "confirm".', 'Confirm'],
    ['Press the checkout button. Then press Confirm. The receipt is shown.', 'Confirm'],
    ['Press Checkout, then press the big button.', 'Big button'],
    ['Press Checkout, then press the red button at the bottom.', 'Show the total'],
    ['Press Checkout, then press Done to close the page.', 'Done'],
    ['Press Delete, then press the red button.', 'Delete project'],
    ['Press Checkout, then press Continue until the receipt is shown.', 'Continue'],
  ] as const) {
    const { verdict, detail, sent } = await drive(description, form('/checkout', description.includes('Delete') ? 'Delete' : 'Checkout'), { '/checkout': form('/confirm', label) });
    assert.equal(verdict, 'pass', `${description} ${detail}`);
    assert.equal(sent, '/checkout /confirm', description);
  }
});

test('a step that only describes what follows is not waited for', async () => {
  for (const description of [
    'Press Checkout then wait for the receipt.', 'Press Checkout, then confirm.',
    'Press Checkout, then fill in the form and submit.', 'Press Checkout. Then read the receipt.',
  ]) {
    const { verdict, detail } = await drive(description, checkout);
    assert.equal(verdict, 'pass', `${description} ${detail}`);
  }
  const { verdict, detail, sent } = await drive('Press Sign up, then fill in the form and submit, then press Confirm.', form('/form', 'Sign up'),
    { '/form': form('/sent', 'Create', '<label>Email <input name="email" type="email" required></label>'), '/sent': form('/confirm', 'Confirm') });
  assert.equal(verdict, 'pass', detail);
  assert.equal(sent, '/form /sent /confirm');
});

test('a label in quotes is a label in any case', async () => {
  const other = await drive('Press "checkout".', form('/orders', 'Place order'));
  assert.equal(other.verdict, 'blocked', other.detail);
  assert.equal(other.sent, '');
  for (const label of ['Checkout', 'Check out']) {
    const same = await drive('Press "checkout".', form('/checkout', label));
    assert.equal(same.verdict, 'pass', same.detail);
  }
});

test('a control described in a sentence is pressed as before', async () => {
  for (const [description, label] of [
    ['Press the big button.', 'Place order'], ['Press the big button.', 'Pay now'], ['press the button to finish.', 'Send'],
    ['Press the checkout button.', 'Place order'], ['Press the green button at the bottom to buy.', 'Pay now'],
    ['Press the red button to remove the project.', 'Delete project'], ['Press the big button to stop and cancel the plan.', 'Cancel subscription'],
    ['Press the delete button.', 'Delete'],
  ] as const) {
    const { verdict, detail } = await drive(description, form('/done', label));
    assert.equal(verdict, 'pass', `${description} ${label} ${detail}`);
  }
});

test('a control that deletes or takes back something is not pressed unless the task says so', async () => {
  for (const [description, label] of [
    ['Press the big button.', 'Delete account'], ['Press the checkout button.', 'Remove everything'], ['Press the big button.', 'Cancel order'],
    ['Press the big button.', 'Refund 12 euro'], ['Press the big button.', 'Cancel'],
  ] as const) {
    const { verdict, detail, sent } = await drive(description, form('/done', label));
    assert.equal(verdict, 'blocked', `${description} ${label} ${detail}`);
    assert.ok(detail.includes(`"${label}" was not pressed`) && detail.includes('Name it in the task'), detail);
    assert.equal(sent, '', description);
  }
  const second = await drive('Press Checkout.', checkout, { '/checkout': '<h1>Cart</h1>' + form('/delete', 'Delete account') });
  assert.equal(second.verdict, 'blocked', second.detail);
  assert.equal(second.sent, '/checkout');
  const later = await drive('Press Checkout, then press the red button.', checkout, { '/checkout': form('/delete', 'Delete account') });
  assert.equal(later.verdict, 'blocked', later.detail);
  assert.equal(later.sent, '/checkout');
});

test('what the task says not to do is not pressed, whatever the button', async () => {
  for (const [description, label] of [
    ['Press the button that shows the total. Do not pay.', 'Pay now'], ['Press the big button. Do not delete anything.', 'Delete account'],
    ['Press the button in the form without sending it.', 'Send message'], ['Press the big button. Never place the order.', 'Place order'],
    ['Look at the total. Do not pay.', 'Pay now'], ['Open the order. Do not pay.', 'Place order'],
    ['Do not go to the cart and press Pay now.', 'Pay now'], ['Press the big button without sending it.', 'Create account'],
    ['Press the big button. Do not press Continue.', 'Continue'],
    ['Press the big button, but don\u2019t buy anything.', 'Buy now'],
  ] as const) {
    const { verdict, detail, sent } = await drive(description, form('/done', label));
    assert.equal(verdict, 'blocked', `${description} ${label} ${detail}`);
    assert.ok(detail.includes(`"${label}" was not pressed`), detail);
    assert.equal(sent, '', description);
  }
  for (const [description, label] of [
    ['Press the big button. Do not pay twice.', 'Pay now'], ['Press Delete. Do not delete the project in the next step.', 'Delete'],
    ['Press the button that places the order. Nothing is sent to the shop.', 'Place order'], ['Press the big button. The page does not ask to pay again.', 'Pay now'],
    ['Press the big button. Do not open the order.', 'Place order'],
  ] as const) {
    const { verdict, detail } = await drive(description, form('/done', label));
    assert.equal(verdict, 'pass', `${description} ${label} ${detail}`);
  }
});

test('a planner of the caller is held to the task in the browser too', async () => {
  for (const [description, label] of [['Look at the total. Do not pay.', 'Pay now'], ['Press the big button.', 'Delete account']] as const) {
    const planner: Planner = { async next() { return { kind: 'click', control: anchored(label), why: 'a model said so' }; } };
    const { verdict, detail, sent } = await drive(description, form('/done', label), {}, planner);
    assert.equal(verdict, 'blocked', detail);
    assert.ok(detail.includes(`"${label}" was not pressed`), detail);
    assert.equal(sent, '', description);
  }
});

test('a Cancel that only closes a dialog is pressed', async () => {
  const dialog = `<dialog open><p>Share?</p><button type="button" onclick="document.body.innerHTML='Receipt 1'">Cancel</button></dialog>`;
  for (const description of ['Press the cancel button.', 'Press the button that closes the dialog, Cancel.', 'Press the grey button, labelled Cancel.']) {
    const { verdict, detail } = await drive(description, dialog);
    assert.equal(verdict, 'pass', `${description} ${detail}`);
  }
});

test('a step whose label has a period in it is not forgotten', async () => {
  const release = form('/release', 'Version 2.0');
  for (const last of ['press "Version 2.0".', 'press "Version 2.0". The receipt is shown.']) {
    const done = await drive(`Press "Checkout". Then ${last}`, checkout, { '/checkout': release });
    assert.equal(done.verdict, 'pass', done.detail);
    assert.equal(done.sent, '/checkout /release', last);
    const missing = await drive(`Press "Checkout". Then ${last}`, checkout);
    assert.equal(missing.verdict, 'blocked', missing.detail);
  }
});

test('a form that leaves the page as it was does not hold back the next button, and is sent once', async () => {
  const page = `<iframe name="quiet" hidden></iframe>
    <form method="post" action="/draft" target="quiet"><button>Save draft</button></form>${form('/publish', 'Publish')}`;
  const done = await drive('Press "Save draft" then press "Publish".', page);
  assert.equal(done.verdict, 'pass', done.detail);
  assert.equal(done.sent, '/draft /publish');
  const twice = await drive('Press "Save draft" then press "Save draft".', page);
  assert.equal(twice.verdict, 'blocked', twice.detail);
  assert.equal(twice.sent, '/draft');
});

test('a step is not forgotten for a period in its label, however the sentence goes on', async () => {
  const release = form('/release', 'Version 2.0');
  for (const last of ['press Version 2.0.', 'press "Version 2.0", and the receipt is shown.', 'press "Version 2.0", which shows the receipt.']) {
    const done = await drive(`Press "Checkout", then ${last}`, checkout, { '/checkout': release });
    assert.equal(done.verdict, 'pass', done.detail);
    assert.equal(done.sent, '/checkout /release', last);
    const missing = await drive(`Press "Checkout", then ${last}`, checkout);
    assert.equal(missing.verdict, 'blocked', `${last} ${missing.detail}`);
  }
  const first = await drive('Press the "Version 2.0" button, then press "Publish".', release, { '/release': form('/publish', 'Publish') });
  assert.equal(first.sent, '/release /publish', first.detail);
});

test('two buttons on one page are both pressed without a "then" between them', async () => {
  const page = `<iframe name="quiet" hidden></iframe>
    <form method="post" action="/draft" target="quiet"><button>Save draft</button></form>${form('/publish', 'Publish')}`;
  for (const description of ['Press "Save draft". Press "Publish".', 'Press "Save draft" and "Publish".', 'Press Save draft and press Publish.']) {
    const done = await drive(description, page);
    assert.equal(done.verdict, 'pass', `${description} ${done.detail}`);
    assert.equal(done.sent, '/draft /publish', description);
  }
  // A button that the task does not name, or forbids, is still left alone.
  for (const description of ['Press "Save draft".', 'Press "Save draft". Do not press "Publish".']) {
    assert.equal((await drive(description, page)).sent, '/draft', description);
  }
});

test('a menu link is not taken for a deletion because its tooltip describes what the page is for', async () => {
  const about = 'Private applications, oldest first. Review or remove applicant details.';
  const queue = `<h1>Queue</h1>${form('/reviewed', 'Mark reviewed')}`;
  const task = 'Open the applications queue, then press Mark reviewed.';
  const link = (title: string, over = '', to = '/queue') => `<nav><a href="${to}" title="${title}"${over}><svg aria-hidden="true"></svg><span>Applications</span></a></nav>`;
  const opened = await drive(task, link(about), { '/queue': queue });
  assert.equal(opened.sent, '/queue /reviewed', opened.detail);
  assert.equal(opened.verdict, 'pass', opened.detail);
  assert.equal((await drive(task, link('Review or remove applicant details'), { '/queue': queue })).sent, '/queue /reviewed');
  for (const [why, page] of Object.entries({
    'the title begins with it': link('Remove applicant. This is final.'),
    'it does both': link('Archive and remove applicant'),
    'the words on it say it': `<a href="/queue" aria-label="Applications" title="${about}">Remove applications</a>`,
    'a script runs': link(about, ' onclick="void 0"'),
    'another method is sent': link(about, ' data-method="delete"'),
    'it stays on the page': link(about, '', '#'),
    'the address deletes': link(about, '', '/queue/7/delete'),
    'it is a button': `<button type="button" title="${about}">Applications</button>`,
    'it sends a form': `<form method="post" action="/queue"><button title="${about}">Applications</button></form>`,
  })) {
    const left = await drive(task, page, { '/queue': queue, '/queue/7/delete': queue });
    assert.equal(left.sent, '', why);
    assert.equal(left.verdict, 'blocked', why);
  }
  // A link and a button with the same words are not told apart, so the button's title counts.
  const both = await drive(task, `${link(about)}<button type="button" title="${about}">Applications</button>`, { '/queue': queue });
  assert.equal(both.sent, '', both.detail);
});
