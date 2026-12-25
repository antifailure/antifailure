// Every ordinary control, on a page that works and on the same page broken, through
// the real runner and a real browser.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { run, type WorkflowResult } from '../src/execute.ts';
import type { Persona } from '../src/login.ts';
import { CASES, serve } from './fixtures/controls/server.ts';

let site: Awaited<ReturnType<typeof serve>>;
const artifacts = mkdtempSync(join(tmpdir(), 'af-controls-'));
before(async () => { site = await serve(); });
after(async () => { await site.close(); rmSync(artifacts, { recursive: true, force: true }); });

async function drive(path: string, task: string, shows: string, personas: Persona[] = [], attempts = 1, maxSteps = 12): Promise<WorkflowResult> {
  const [result] = await run({
    baseURL: site.url, artifacts, headless: true, personas, attempts,
    workflows: [{ name: 'control', description: task, expect: [`"${shows}"`], startPath: path, maxSteps }],
  });
  return result!;
}

/** What names each control the runner has no way to use yet. */
const UNUSABLE: Readonly<Record<string, RegExp>> = {
  confirm: /^The runner cannot use the browser dialog "Delete order 7\?"/,
  frame: /^The runner cannot use the form in the frame "Card details"/,
  tab: /^The runner cannot use the new tab at \S*\/said,/,
  dropdown: /^The runner cannot use the dropdown "Size"/,
  file: /^The runner cannot use the file upload "Picture"/,
};

for (const c of CASES) {
  for (const path of [`/${c.name}`, `/${c.name}?broken`]) {
    test(`${path}: a control the runner cannot use is blocked and named, never a fail`, async () => {
      const { outcome } = await drive(path, c.task, c.shows);
      assert.equal(outcome.verdict, 'blocked', outcome.detail);
      assert.equal(outcome.cause, 'control-not-usable');
      assert.match(outcome.detail, UNUSABLE[c.name]!);
    });
  }
}

test('a new tab that has not answered yet is in the way as well', async () => {
  const { outcome } = await drive('/a-slow-tab', 'Press Open the report and read the total.', 'Total revenue 42');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.match(outcome.detail, /the new tab at \S*\/slowly,/);
});

test('an error the page shows because the dialog was answered no is not a fail', async () => {
  const { outcome } = await drive('/no-reads-as-an-error', 'Press Delete order and agree.', 'Order 7 was deleted');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.match(outcome.detail, UNUSABLE['confirm']!);
  assert.match(outcome.detail, /the page said: "Could not complete the request\."/);
});

test('an error on the page is still a fail when a frame nobody used stands beside it', async () => {
  const { outcome } = await drive('/error-beside-a-frame', 'Pay.', 'Payment received');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.match(outcome.detail, /Something went wrong/);
});

const FAILS: readonly (readonly [string, string, string, RegExp])[] = [
  ['an unrelated question early on, and then an error', '/asks-then-breaks', 'Press Check stock, then press Finish order.', /Something went wrong/],
  ['a question, after which the workflow goes on and fails on another page', '/asks-then-goes-on', 'Press Check stock, then press Finish order.', /was not found/],
  ['a question from a press that then leaves the page', '/asks-and-leaves', 'Press Finish order.', /was not found/],
  ['a question the page asks as it opens', '/asks-as-it-opens', 'Look at the stock.', /was not found/],
  ['an error that was there before the press that asked', '/was-broken-already', 'Press Finish order.', /Something went wrong/],
  ['a chat box beside a button that does nothing', '/chat', 'Press Save profile.', /was not found/],
  ['a chat box that is on the page before and on the page after', '/save-with-chat', 'Press Save profile.', /was not found/],
  ['a chat box on a page where nothing was pressed', '/order-with-chat', 'Look at the order.', /was not found/],
  ['a chat box with an Email field, on both pages, where the page has lost its own', '/home-with-chat', 'Enter the email address and press Sign up.', /was not found/],
  ['a chat box with an Email field, at one address, where the page has lost its own', '/form-vanishes', 'Enter the email address and press Sign up.', /was not found/],
  ['a chat box that says Email address, where the page has lost its E-mail', '/form-vanishes-in-full', 'Enter the email address and press Sign up.', /was not found/],
  ['the Send of a chat box, at one address, where the page has lost its own', '/message-vanishes', 'Enter the message and press Send.', /was not found/],
  ['the Send of a chat box, on two addresses, where the page has lost its own', '/message-leaves', 'Enter the message and press Send.', /was not found/],
  ['the Send of a chat box where the page has no Send invoice', '/order-with-chat', 'Press Send invoice.', /was not found/],
  ['a tab that was opened before a button that does nothing', '/tab-then-breaks', 'Press Read the terms, then press Accept terms.', /was not found/],
];
for (const [what, path, task, says] of FAILS) {
  test(`${what} is a fail`, async () => {
    const { outcome, steps } = await drive(path, task, 'Order finished');
    assert.equal(outcome.verdict, 'fail', `${outcome.detail}\n${steps.join('\n')}`);
    assert.match(outcome.detail, says);
  });
}

for (const [what, path, task] of [
  ['the same card form on two addresses', '/checkout/address', 'Press Continue to payment and enter the card number.'],
  ['a card number beside a phone number and a gift card', '/card-beside-other-fields', 'Enter the card number.'],
  ['a card form in the fourth frame', '/card-in-the-fourth-frame', 'Pay with the card number.'],
] as const) {
  test(`${what} is blocked and named`, async () => {
    const { outcome, steps } = await drive(path, task, 'Payment received');
    assert.equal(outcome.verdict, 'blocked', `${outcome.detail}\n${steps.join('\n')}`);
    assert.match(outcome.detail, /^The runner cannot use the form in the frame "Card details"/);
    if (path === '/checkout/address') assert.ok(steps.some((s) => s.includes('Continue to payment')), steps.join('\n'));
    assert.doesNotMatch(outcome.detail, /Chat with us/);
  });
}

test('a word that is only expected does not make a workflow need the field of a chat box', async () => {
  const { outcome, steps } = await drive('/resend', 'Press Resend confirmation.', 'Check your email');
  assert.ok(steps.some((s) => s.includes('Resend confirmation')), steps.join('\n'));
  assert.equal(outcome.verdict, 'fail', outcome.detail);
});

test('a page that has lost its own field on the last step of the budget does not name a chat box', async () => {
  const { outcome, steps } = await drive('/form-vanishes', 'Enter the email address and press Sign up.', 'Order finished', [], 1, 2);
  assert.ok(steps.at(-1)?.includes('Sign up'), steps.join('\n'));
  assert.equal(outcome.cause, 'budget-exhausted', outcome.detail);
  assert.doesNotMatch(outcome.detail, /Chat with us/);
});

test('of many frames that a workflow needs three are named', async () => {
  const { outcome } = await drive('/five-card-frames', 'Pay with the card number.', 'Payment received');
  assert.equal(outcome.detail.match(/the form in the frame/g)?.length, 3, outcome.detail);
});

test('a question from a link to nowhere, and a card form that a press opened, are in the way', async () => {
  const link = await drive('/asks-from-a-hash-link', 'Press Delete order.', 'Order 7 was deleted');
  assert.equal(link.outcome.verdict, 'blocked', link.outcome.detail);
  const typed = await drive('/name-and-card', 'Pay by card.', 'Payment received');
  assert.equal(typed.outcome.verdict, 'blocked', typed.outcome.detail);
  const form = await drive('/frame-after-a-press', 'Press Pay by card.', 'Payment received');
  assert.equal(form.outcome.verdict, 'blocked', form.outcome.detail);
  assert.match(form.outcome.detail, /the form in the frame "Card details"/);
});

for (const password of ['correct-horse-battery-staple', 'correct  horse battery  staple']) {
  test(`the password "${password}" across the cut of a long question is not in the report`, async () => {
    const { outcome } = await drive(`/member?says=${encodeURIComponent('You are about to delete the account whose login still has the old word ')}`, 'Press Delete account.',
      'The account was deleted', [{ name: 'ada', email: 'ada@example.test', login: 'password', password }]);
    assert.equal(outcome.verdict, 'blocked', outcome.detail);
    assert.match(outcome.detail, /the browser dialog "You are about to delete/);
    // The mark itself is what the cut goes through now.
    assert.match(outcome.detail, /\[redac/);
    assert.doesNotMatch(outcome.detail, /corr/);
  });
}

test('a second attempt does not wash out a control that was in the way of the first', async () => {
  const twice = (path: string) => drive(path, 'Press Delete order.', 'Order 7 was deleted', [], 2);
  const passed = await twice('/asks-once');
  assert.equal(passed.outcome.verdict, 'flaky', passed.outcome.detail);
  assert.match(passed.outcome.detail, /the browser dialog "Delete order 7\?"/);
  const failed = await twice('/asks-then-fails');
  assert.equal(failed.outcome.verdict, 'fail', failed.outcome.detail);
  const both = await twice('/confirm');
  assert.equal(both.outcome.verdict, 'blocked', both.outcome.detail);
  assert.equal(both.outcome.cause, 'control-not-usable');
});

test('the text of a question is made one line, then cleaned, then cut', async () => {
  const session = await Session.open({ artifacts, headless: true });
  try {
    session.scrubWith((text) => text.replaceAll('correct horse', '[redacted]'));
    const page = session.page();
    await page.goto(`${site.url}/asks?says=${encodeURIComponent(`${'You are about to delete the account whose old word still is '.padEnd(70, '.')} correct \n horse. Go on?`)}`);
    await page.click(/^Delete order$/);
    const [barrier] = (await session.snapshot()).barriers ?? [];
    assert.match(barrier!.what, /You are about to delete/);
    assert.doesNotMatch(barrier!.what, /corr/);
  } finally {
    await session.close('cut');
  }
});

test('a control that was in the way on the last step the budget allows is named, not the budget', async () => {
  const { outcome } = await drive('/confirm', 'Press Delete order and agree.', 'Order 7 was deleted', [], 1, 1);
  assert.equal(outcome.cause, 'control-not-usable', outcome.detail);
  assert.match(outcome.detail, UNUSABLE['confirm']!);
});

test('of many tabs three are named', async () => {
  const { outcome } = await drive('/five-tabs', 'Press Open the reports.', 'Never shown');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.equal(outcome.detail.match(/the new tab at/g)?.length, 3, outcome.detail);
});

test('a page that asks without end fills no report', async () => {
  const { outcome } = await drive('/asks-ten-times', 'Press Delete order.', 'Order 7 was deleted');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.equal(outcome.detail.match(/Question \d/g)?.length, 3, outcome.detail);
});

test('a download is not a tab that is still to come', async () => {
  const { outcome, durationMs } = await drive('/a-download', 'Press Download report.', 'Never shown');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.ok(durationMs < 25_000, `${durationMs}`);
});

test('a page that is broken beside a video is still a fail', async () => {
  const { outcome } = await drive('/nothing-beside-a-video', 'Look at the orders.', 'Order 7 was deleted');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
});
