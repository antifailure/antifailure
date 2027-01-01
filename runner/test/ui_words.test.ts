// How pages say no, and what sounds like it and is not. Taken for a no, a hint hides a
// fault. Not heard, "Wrong password" is a page that says nothing at all.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { asksToConfirm, refusesOne, saysRefused, saysSuccess, soundsRefused } from '../src/ui/words.ts';

const heard = (t: string) => saysRefused(t) || soundsRefused(t);

test('a page that turns down what was typed is heard', () => {
  for (const t of [
    'Incorrect email or password.', 'Wrong email or password', 'Wrong code.', 'That code is not right.', 'That is not the code in the letter.', 'This isn\u2019t the code we sent you', 'Not a valid code', 'Enter a valid email address.',
    'We do not know this code.', 'We don\u2019t recognise that address', 'Unknown user', 'No such account', 'Code not found', 'No account uses this address.', 'No invitation has this code.',
    'This code has expired.', 'The link you used has already been used', 'Your card was declined.', 'That name is taken', 'This address is already in use.', 'The name acme already exists', 'They are on the list: ana is already a member',
    'The two passwords are not the same.', 'Passwords do not match', 'This password is too short.', 'Permission denied',
  ]) assert.ok(heard(t), t);
});

test('a hint, a heading and a list are not a no', () => {
  for (const t of [
    'Already have an account? Log in', 'Already a member? Log in', 'Your name and picture are taken from your profile.', 'Backups are taken every night.', 'This name is taken from the contract.', 'What is wrong with this order?', 'Report a wrong price',
    'Invitations', 'Expires in 7 days', 'No orders for this month', 'No members yet', 'Password strength: weak', 'At least 12 characters', '3 of 100 characters', 'Your address will be acme.example.com', 'Looks good!', 'Choose a plan', 'We will send a code to your address.',
    'Your number has been registered.', 'Thank you. Your email has been registered.', 'Scan finished. We didn\u2019t find any problems.',
    'You can use a code only once.', 'Everybody with this address gets the message.', 'Codes are sent in the evening.', 'Saved.',
  ]) assert.ok(!heard(t), t);
  assert.ok(saysSuccess('Saved.'));
});

test('words that can also be part of a yes count only beside the very thing that was asked for', () => {
  for (const [said, names] of [['That is not the code in the letter.', 'Invitation code'], ['We do not know this code', '6-digit code'], ['That name is taken', 'Workspace name'], ['This password is too short.', 'Password']] as const) assert.ok(refusesOne(said, names), said);
  for (const [said, names] of [['Your old link has expired.', '6-digit code'], ['Your number has been registered.', '6-digit code'], ['That name is taken', 'Email'], ['Looks good! This name is free.', 'Workspace name'], ['Your plan was declined. Enter the code', '']] as const) assert.ok(!refusesOne(said, names), said);
  assert.ok(asksToConfirm('Type acme to confirm') && !asksToConfirm('Type of project'));
});
