import { test } from 'node:test';
import assert from 'node:assert/strict';
import { freshIdentity } from '../src/workflow.ts';
import {
  answerDialog, asksToTick, asksToUntick, mayPressIn, namedKey, namedOption, type Question,
} from '../src/asked.ts';

const identity = freshIdentity('asked');
const answers = { 'Project name': 'alpha', 'Project name short': 'beta' };

function q(type: Question['type'], message = 'Are you sure?', defaultValue = ''): Question {
  return { type, message, defaultValue };
}

// An alert and the leave page prompt have one button.
test('an alert and a leave page prompt are accepted', () => {
  assert.deepEqual(answerDialog('Press the save button', q('alert'), undefined, identity),
    { accept: true });
  assert.deepEqual(answerDialog('Cancel the dialog and go back', q('beforeunload'), undefined,
    identity), { accept: true });
});

// A yes has to come from the task: it says to agree, or it names what the dialog is about,
// or it names the button whose press brought a bare question.
test('a confirm dialog is accepted when the task asks for what it says, and otherwise named as unexpected', () => {
  const ask = (task: string, message: string, pressed = '') => answerDialog(task, { ...q('confirm', message), pressed }, undefined, identity);
  const yes: readonly (readonly [string, string, string?])[] = [
    ['Delete the draft', 'Delete this draft?'], ['Delete the draft', 'This draft will be deleted. Continue?'], ['Press Save profile and agree', 'Are you sure?'],
    ['Press Remove', 'Are you sure?', 'Remove'], ['Confirm the dialog and continue', 'Turn on the lights?'], ['Cancel the subscription and confirm.', 'Cancel the subscription?'],
    ['Cancel order 7.', 'Cancel order 7? This cannot be undone.'], ['Delete the draft', 'Press OK to delete or Cancel to keep it'],
  ];
  for (const [task, message, pressed] of yes) assert.deepEqual(ask(task, message, pressed), { accept: true }, `${task} / ${message}`);
  const no: readonly (readonly [string, string, string?])[] = [
    ['Save the profile', 'Delete the profile?'], ['Save the profile and agree', 'Publish the profile to everyone?'], ['Save the profile', 'Turn on the lights?'],
    ['Look at the page', 'Are you sure?', 'Submit'], ['Save the profile', 'Your changes to the profile will be lost.'], ['Open the profile', 'Projekt wirklich l\u00f6schen?'],
  ];
  for (const [task, message, pressed] of no) assert.deepEqual(ask(task, message, pressed), { accept: false, unexpected: true }, `${task} / ${message}`);
});

test('a button in a window is pressed only when the task has what the window says', () => {
  const pay = { says: 'Pay 40 dollars now?', form: false };
  assert.equal(mayPressIn('Start the trial', pay, 'Continue', 'Start trial'), false);
  assert.equal(mayPressIn('Pay for the plan', pay, 'Continue', ''), true);
  assert.equal(mayPressIn('Start the trial', pay, 'Cancel', ''), true);
  assert.equal(mayPressIn('Add a person', { says: 'New person', form: true }, 'Save', ''), true);
  assert.equal(mayPressIn('Add a person', { says: 'New person', form: true }, 'Delete all', ''), false);
  assert.equal(mayPressIn('Remove the person', { says: 'Are you sure?', form: false }, 'Yes', 'Submit'), false);
  assert.equal(mayPressIn('Press Remove', { says: 'Are you sure?', form: false }, 'Yes', 'Remove'), true);
});

// Refusing is a refusal word next to a word that names a dialog.
test('a confirm dialog is refused when the task says so', () => {
  const refusals = [
    'When the confirmation dialog appears, cancel it.',
    'Dismiss the dialog.',
    'Decline the prompt.',
    'Refuse the warning.',
    'Reject the question.',
    'If a dialog shows up, say no.',
    'Answer no to the question.',
    'Do not confirm the dialog.',
    "Don't agree to the confirmation.",
    'Cancel it when asked.',
    'Click cancel when it asks are you sure.',
    'Answer no.',
    'Say no.',
  ];
  for (const task of refusals) {
    assert.equal(answerDialog(task, q('confirm'), undefined, identity).accept, false, task);
  }
});

test('a prompt is refused by the same rule', () => {
  const reply = answerDialog('Cancel the prompt when it appears', q('prompt', 'Enter a value'),
    answers, identity);
  assert.deepEqual(reply, { accept: false });
});

test('a prompt is answered with the longest answer for its message', () => {
  const reply = answerDialog('Fill in the form', q('prompt', 'Project name short please'),
    answers, identity);
  assert.deepEqual(reply, { accept: true, text: 'beta' });
  const other = answerDialog('Fill in the form', q('prompt', 'Project name please'),
    answers, identity);
  assert.equal(other.text, 'alpha');
});

test('a prompt falls back to the one quoted value in the task', () => {
  const reply = answerDialog('Type "quarterly report" into the prompt', q('prompt', 'File name'),
    answers, identity);
  assert.deepEqual(reply, { accept: true, text: 'quarterly report' });
});

// Two quoted values are a sentence about two things, so it is not clear which
// one the prompt wants and the fallbacks take over.
test('a prompt ignores the task when it holds more than one quoted value', () => {
  const reply = answerDialog('Type "a" and then "b" as the email', q('prompt', 'Email'), answers, identity);
  assert.deepEqual(reply, { accept: true, text: identity.email });
});

test('a prompt falls back to the identity, then the default, then the name', () => {
  const known = answerDialog('Press OK', q('prompt', 'Your email address'), undefined, identity);
  assert.deepEqual(known, { accept: true, text: identity.email });

  const fallback = answerDialog('Press OK', q('prompt', 'Unrecognised label', 'kept value'),
    undefined, identity);
  assert.deepEqual(fallback, { accept: true, text: 'kept value' });

  const named = answerDialog('Press OK', q('prompt', 'Unrecognised label', ''),
    undefined, identity);
  assert.deepEqual(named, { accept: true, text: identity.name });
});

// The longest label wins, so a wide option is not chosen for its narrow half.
test('the longest option label named in the task wins', () => {
  assert.equal(namedOption('Choose Extra large', ['Small', 'Large', 'Extra large']), 'Extra large');
  assert.equal(namedOption('Choose Large', ['Small', 'Large', 'Extra large']), 'Large');
  assert.equal(namedOption('Pick the monthly plan or the yearly plan', ['Monthly', 'Yearly']),
    'Monthly');
  assert.equal(namedOption('Select Small', ['Small', 'Large']), 'Small');
  assert.equal(namedOption('Pick Red', ['Blue', 'Green']), undefined);
});

test('a negated option does not count', () => {
  assert.equal(namedOption('Choose Large, not Small', ['Small', 'Large']), 'Large');
  assert.equal(namedOption('Not Small. Choose Large.', ['Small', 'Large']), 'Large');
  assert.equal(namedOption('Choose Large instead of Small', ['Small', 'Large']), 'Large');
  assert.equal(namedOption('Pick Large rather than Small', ['Small', 'Large']), 'Large');
  assert.equal(namedOption('Change from Small to Large', ['Small', 'Large']), 'Large');
  // When every mention is negated there is no option to choose.
  assert.equal(namedOption('Do not choose Small', ['Small']), undefined);
  assert.equal(namedOption('Pick Small instead of Large', ['Small', 'Large']), 'Small');
});

// A one character label is a word the sentence happens to hold unless a
// quote or a word like size marks it as an option.
test('a label under two characters counts only when marked', () => {
  assert.equal(namedOption('Choose size M', ['S', 'M', 'L']), 'M');
  assert.equal(namedOption('Select M as the size', ['S', 'M', 'L']), 'M');
  assert.equal(namedOption('Pick option L', ['S', 'M', 'L']), 'L');
  assert.equal(namedOption('Choose "M"', ['S', 'M', 'L']), 'M');
  assert.equal(namedOption('Choose the plan, see the M section', ['S', 'M', 'L']), undefined);
  assert.equal(namedOption('I am not sure', ['S', 'M', 'L']), undefined);
});

test('a box is ticked when the task names it and wants it on', () => {
  assert.equal(asksToTick('Tick Gift wrap and continue', 'Gift wrap'), true);
  assert.equal(asksToTick('Check the Gift wrap box', 'Gift wrap'), true);
  assert.equal(asksToTick('Gift wrap please', 'Gift wrap'), true);
  assert.equal(asksToTick('Tick the newsletter', 'Gift wrap'), false);
});

test('a box is not ticked when the task negates it', () => {
  assert.equal(asksToTick('Leave Gift wrap unticked', 'Gift wrap'), false);
  assert.equal(asksToTick('Do not tick Gift wrap', 'Gift wrap'), false);
  assert.equal(asksToTick('Continue without Gift wrap', 'Gift wrap'), false);
  assert.equal(asksToTick('Untick Gift wrap', 'Gift wrap'), false);
});

test('only the listed phrases untick a box', () => {
  for (const task of [
    'Untick Gift wrap',
    'Uncheck Gift wrap',
    'Deselect Gift wrap',
    'Clear Gift wrap',
    'Turn off Gift wrap',
    'Leave Gift wrap unticked',
  ]) {
    assert.equal(asksToUntick(task, 'Gift wrap'), true, task);
  }
  for (const task of [
    'Tick Gift wrap',
    'Check Gift wrap',
    'Clear the form and tick Gift wrap',
    'Continue without Gift wrap',
    'Leave the form empty',
  ]) {
    assert.equal(asksToUntick(task, 'Gift wrap'), false, task);
  }
});

test('a key named after press hit or use is returned in the browser spelling', () => {
  assert.equal(namedKey('Press Enter to search'), 'Enter');
  assert.equal(namedKey('Hit return'), 'Enter');
  assert.equal(namedKey('Press Escape'), 'Escape');
  assert.equal(namedKey('Press esc'), 'Escape');
  assert.equal(namedKey('Press Enter and then wait'), 'Enter');
  assert.equal(namedKey('Press Enter.'), 'Enter');
  assert.equal(namedKey('Press Backspace'), 'Backspace');
  assert.equal(namedKey('Press ArrowDown'), 'ArrowDown');
  assert.equal(namedKey('Press down arrow'), 'ArrowDown');
  assert.equal(namedKey('Press arrow up'), 'ArrowUp');
  assert.equal(namedKey('Press left arrow'), 'ArrowLeft');
  assert.equal(namedKey('Press right arrow'), 'ArrowRight');
  assert.equal(namedKey('Press PageUp'), 'PageUp');
  assert.equal(namedKey('Press Page Down'), 'PageDown');
  assert.equal(namedKey('Use Ctrl+K to search'), 'Control+k');
  assert.equal(namedKey('Press Cmd+K'), 'Meta+k');
});

test('the short key names are keys only when the task says key after them', () => {
  assert.equal(namedKey('Press Delete key'), 'Delete');
  assert.equal(namedKey('Press the Delete key'), 'Delete');
  assert.equal(namedKey('Press Home key'), 'Home');
  assert.equal(namedKey('Press End key'), 'End');
  assert.equal(namedKey('Press Tab key'), 'Tab');
  assert.equal(namedKey('Press Space key'), 'Space');
  assert.equal(namedKey('Press Delete order'), undefined);
  assert.equal(namedKey('Press Home'), undefined);
  assert.equal(namedKey('Press End'), undefined);
  assert.equal(namedKey('Press Tab'), undefined);
  assert.equal(namedKey('Press Space'), undefined);
});

// The word after a key decides whether the sentence is about a key at all.
test('a key name followed by an ordinary word is not a key', () => {
  assert.equal(namedKey('Press Enter details'), undefined);
  assert.equal(namedKey('Press Escape the room'), undefined);
  // And the verb has to be press, hit or use, right before the key.
  assert.equal(namedKey('Enter the code'), undefined);
  assert.equal(namedKey('Click Enter'), undefined);
  assert.equal(namedKey('Pick the Enter option'), undefined);
  assert.equal(namedKey('There is nothing to do here'), undefined);
});
