// What a task allows to be pressed, by its own words.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { forbidden, unasked } from '../src/consent.ts';

const page = { submits: [] };
const task = (description: string) => ({ description, expect: [] });

test('each thing that a button takes back needs its own word or one that means it', () => {
  for (const [description, control] of [
    ['Press the button that closes the dialog.', 'Terminate account'], ['Press the button that closes the dialog.', 'Close account'],
    ['Press the button at the end of the page.', 'End subscription'], ['Press the button to leave the page.', 'Leave workspace'],
    ['Press the button to cancel the order.', 'Revoke token'], ['Press the button to cancel the order.', 'Disable account'],
    ['Press the button to refund the order.', 'Transfer money'], ['Press the button to delete the draft.', 'Cancel order'],
    ['Press the button to delete the plan.', 'Delete plan and revoke token'],
  ] as const) assert.equal(unasked(task(description), page, control), true, `${description} ${control}`);
  for (const [description, control] of [
    ['Press the button that closes my account.', 'Terminate account'], ['Press the button to cancel the plan.', 'End subscription'],
    ['Press the button to turn off the account.', 'Disable account'], ['Press the button to get rid of the draft.', 'Delete draft'],
    ['Press the button to delete the plan and revoke the token.', 'Delete plan and revoke token'],
    ['Press the button that closes the dialog.', 'Cancel'], ['Press the big button.', 'Place order'], ['Press the big button.', 'Close the account menu'],
  ] as const) assert.equal(unasked(task(description), page, control), false, `${description} ${control}`);
});

test('whatever deletes or takes back something needs a word, also without an account', () => {
  for (const control of ['Deactivate user', 'Disable two-factor authentication', 'Terminate instance', 'Revoke token', 'Withdraw money', 'Erase disk']) {
    assert.equal(unasked(task('Press the big button.'), page, control), true, control);
    assert.equal(unasked(task(`Press ${control}.`), page, control), false, control);
  }
  // To speak of a refund is not to ask for one.
  assert.equal(unasked(task('Open the refund page.'), page, 'Refund 12 euro'), true);
  assert.equal(unasked(task('Press the refund button.'), page, 'Refund 12 euro'), false);
  assert.equal(unasked(task('Check that it does not fail and press Delete.'), page, 'Delete'), false);
  // A remark neither asks nor forbids.
  for (const description of ['Check that you can\u2019t delete the account.', 'The account cannot be deleted.']) {
    assert.equal(unasked(task(description), page, 'Delete account'), true, description);
    assert.equal(forbidden(task(description), page, 'Delete account'), false, description);
  }
});

test('an order not to do something goes on until a contrast, a new step or a new sentence', () => {
  for (const [description, control] of [
    ['Do not go to the cart and press Pay now.', 'Pay now'], ['Do not open billing and click Refund order.', 'Refund order'],
    ['Do not open billing, click "Pay now".', 'Pay now'], ['Open the order. Do not pay.', 'Place order'], ['Click the first order. Do not pay.', 'Place order'], ['Check the payment. Do not order.', 'Pay now'],
    ['Do not open the order, just delete it.', 'Delete'], ['Avoid paying and deleting the account.', 'Delete account'], ['Avoid paying and deleting the account.', 'Pay now'],
    ['Do not just press Pay now.', 'Pay now'], ['Do not then press Pay now.', 'Pay now'], ['Do not only press Pay now.', 'Pay now'], ['Cannot pay and press Pay now.', 'Pay now'],
    ['Do not pay, but check the total again.', 'Pay now'], ['Not allowed to pay.', 'Pay now'], ['Not paying for anything.', 'Pay now'],
    ['Skip paying and press Pay now.', 'Pay now'], ['Rather than pay and press Pay now, look.', 'Pay now'],
    ['Do not delete the file and do not pay twice.', 'Delete'], ['Open the basket without paying and press Pay now.', 'Pay now'],
  ] as const) assert.equal(forbidden(task(description), page, control), true, `${description} ${control}`);
  for (const [description, control] of [
    ['Do not pay by card, then press Pay by invoice.', 'Pay by invoice'], ['Do not go to the cart, but press Pay now.', 'Pay now'],
    ['Do not go to the cart. Press Pay now.', 'Pay now'], ['Do not go to the cart; instead press Pay now.', 'Pay now'],
    ['Place the order. Do not pay.', 'Place order'], ['Do not pay twice.', 'Pay now'], ['Check that no error shows and press Pay now.', 'Pay now'],
    ['Check that you can\u2019t pay and press Pay now.', 'Pay now'], ['Check that you cannot pay twice and press Pay now.', 'Pay now'],
    ['Check that it opens without an error and press Pay now.', 'Pay now'], ['Skip the tour and press Pay now.', 'Pay now'],
    ['Avoid the tour and click Pay now.', 'Pay now'], ['Use the card instead of a coupon and press Pay now.', 'Pay now'],
  ] as const) assert.equal(forbidden(task(description), page, control), false, `${description} ${control}`);
});

test('a control that the task says not to press by its label is not pressed, whatever it does', () => {
  for (const [description, control] of [
    ['Do not press Archive.', 'Archive'], ['Do not press the Archive button.', 'Archive'], ['Do not click archive.', 'Archive'], ['Do not touch "archive".', 'Archive'],
    ['Do not press /deploy.', '/deploy'], ['Do not press the export or archive buttons.', 'Archive'], ['Do not press the export or archive buttons.', 'Export'],
    ['Do not use export or archive now.', 'Archive'], ['Do not use the archive.', 'Archive'], ['Do not press archive.', 'Archive'], ['Do not use archive.', 'Archive'], ['Do not choose archive now.', 'Archive'], ['Do not use export, print or archive.', 'Archive'],
    ['Do not use export, print or archive.', 'Print'], ['Do not touch the archive button.', 'Archive'], ['Do not follow the archive link.', 'Archive'], ['Do not choose the plan called Archive.', 'Archive'],
    ['Do not use Export or Archive.', 'Archive'], ['Do not open billing.', 'Open billing'], ['Press Archive. Do not press Archive.', 'Archive'], ['Press Archive. Do not press archive.', 'Archive'],
  ] as const) assert.equal(forbidden(task(description), page, control), true, `${description} ${control}`);
  const also = { submits: [], also: { 'Move item to storage': ['Archive'] } };
  assert.equal(forbidden(task('Do not press Archive.'), also, 'Move item to storage'), true);
  for (const [description, control] of [
    ['Do not press Archive.', 'Archived items'], ['Do not archive it. Press Archive.', 'Archive'], ['Do not open the next page. Press Next.', 'Next'],
    ['Do not press Archive twice.', 'Archive'], ['Press Archive.', 'Archive'],
  ] as const) assert.equal(forbidden(task(description), page, control), false, `${description} ${control}`);
});

test('another name of a button counts as much as the one that is shown', () => {
  const also = { submits: [], also: { Go: ['Delete project'] } };
  assert.equal(unasked(task('Press the big button.'), also, 'Go'), true);
  assert.equal(forbidden(task('Look around. Do not delete anything.'), also, 'Go'), true);
});

test('an order not to do something is told from a remark and from a step that comes later', () => {
  for (const [description, control] of [
    ['Fill in the form without sending it.', 'Send'], ['Fill in the form without sending it.', 'Submit'], ['Do not pay or publish anything.', 'Publish'],
    ['Look at it, but never cancel the order.', 'Cancel order'], ['Make sure not to delete it.', 'Delete'], ['Do not press Pay.', 'Pay'],
    ['Stop before paying.', 'Pay now'], ['Fill the basket but do not check out.', 'Checkout'], ['Fill the basket but do not check out.', 'Pay now'],
    ['dont pay', 'Pay now'], ['Do not place the order.', 'Pay now'], ['Open the page to pay. Do not pay.', 'Pay now'],
  ] as const) assert.equal(forbidden(task(description), page, control), true, `${description} ${control}`);
  for (const [description, control] of [
    ['Delete it. Nothing else is deleted.', 'Delete'], ['The order must not be deleted.', 'Delete draft'], ['Do not pay before the total is right.', 'Pay'],
    ['Go to the checkout. Do not pay.', 'Checkout'], ['You should not have to pay.', 'Pay now'], ['Do not open the order, just press Delete.', 'Delete'],
    ['Do not open the order.', 'Place order'], ['Press Delete, then press Cancel. Do not delete the project.', 'Delete'],
    ['Save the profile and submit it. Do not send the newsletter.', 'Submit'], ['Do not delete it, but press Pay.', 'Pay'], ['Do not pay.', 'Order history'],
  ] as const) assert.equal(forbidden(task(description), page, control), false, `${description} ${control}`);
});

test('any button that sends the form counts when the form is not to be submitted', () => {
  const sends = { submits: ['Create account'] };
  assert.equal(forbidden(task('Fill in the form, but do not submit it.'), sends, 'Create account'), true);
  assert.equal(forbidden(task('Fill in the form, but do not submit it.'), sends, 'Show password'), false);
  assert.equal(forbidden(task('Fill in the form without sending it.'), sends, 'Create account'), true);
  assert.equal(forbidden(task('Do not submit the form, just check the fields before leaving.'), sends, 'Create account'), true);
  // What is sent can have any name, so the button has to be named to be pressed.
  assert.equal(forbidden(task('Do not send the message.'), sends, 'Create account'), true);
  assert.equal(forbidden(task('Fill in the form. Do not send the newsletter.'), sends, 'Create account'), true);
  assert.equal(forbidden(task('Press Create account. Do not send the newsletter.'), sends, 'Create account'), false);
  assert.equal(forbidden(task('Fill in the form.'), sends, 'Create account'), false);
});
