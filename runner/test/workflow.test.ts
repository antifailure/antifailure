import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  DeterministicPlanner, newPlatformError, answerFor, failureSentence, firstShown, freshIdentity, judge, judgeAll,
  keywords, notFound, observed, undecidedAdvice, unmatchable,
  type Action, type Snapshot, type Workflow,
} from '../src/workflow.ts';
import { finaliseWorkflowResult } from '../src/execute.ts';

/** A page, in the terms a decision is made in. */
function page(over: Partial<Snapshot> = {}): Snapshot {
  return {
    url: 'https://antifailure.dev/careers',
    title: 'Careers',
    fields: [],
    controls: [],
    submits: [],
    unnamed: 0,
    text: '',
    ...over,
  };
}

/** The careers form as the snapshot sees it, before anything is answered. */
function careersFields(over: { readonly filled?: readonly string[] } = {}) {
  const filled = new Set(over.filled ?? []);
  return [
    { name: 'Founding engineer', type: 'radio', filled: filled.has('role'), required: true },
    { name: 'Founding growth', type: 'radio', filled: filled.has('role'), required: true },
    { name: 'Your name', type: 'text', filled: filled.has('Your name'), required: true },
    { name: 'Email', type: 'email', filled: filled.has('Email'), required: true },
    { name: 'Link to your work (optional)', type: 'url', filled: filled.has('link'), required: false },
    {
      name: 'What have you built or grown, and why this role',
      type: 'textarea', filled: filled.has('why'), required: true,
    },
    {
      name: 'I understand there is no salary for either role currently.',
      type: 'checkbox', filled: filled.has('ack'), required: true,
    },
  ];
}

const apply: Workflow = {
  name: 'apply-for-a-founding-role',
  description: 'Apply for a founding role.',
  expect: ['"It is written down."'],
};

function planner() {
  return new DeterministicPlanner(freshIdentity('apply-for-a-founding-role'));
}

async function next(workflow: Workflow, snapshot: Snapshot, history: Action[] = []) {
  return planner().next(workflow, snapshot, history);
}

// A required acknowledgment is ticked, not typed into and not skipped.
//
// A checkbox carries value="on" whether or not anybody ticked it, so the
// snapshot used to report every one of them as already filled. The planner
// skips filled fields, so this repository's own careers form could not be
// completed by its own agent: the box that says "I understand there is no
// salary" was never ticked and the browser refused to submit the form.
test('a required acknowledgment is chosen', async () => {
  const action = await next(apply, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'why'] }),
    submits: ['Send application'],
  }));
  assert.equal(action.kind, 'check');
  assert.match('I understand there is no salary for either role currently.',
    (action as { field: RegExp }).field);
});

// A required choice is made, and only one option of it.
test('a required radio group is chosen', async () => {
  const action = await next(apply, page({
    fields: careersFields({ filled: ['Your name', 'Email', 'why', 'ack'] }),
    submits: ['Send application'],
  }));
  assert.equal(action.kind, 'check');
  assert.match('Founding engineer', (action as { field: RegExp }).field);
});

// A checkbox is never typed into.
//
// "Email me about releases" matches the email rule in the value table, and
// `fill` on a checkbox throws, so a page with one would have ended the run as
// a runner failure.
test('a checkbox whose name matches a value rule is still chosen and not typed into', async () => {
  const action = await next(apply, page({
    fields: [{ name: 'Email me about releases', type: 'checkbox', filled: false, required: true }],
    submits: ['Send'],
  }));
  assert.equal(action.kind, 'check');
});

// An optional checkbox is left alone.
//
// An agent that ticks every box on a page has subscribed somebody to a
// newsletter to see what happens.
test('an optional checkbox is not ticked', async () => {
  const action = await next(apply, page({
    fields: [{ name: 'Send me the newsletter', type: 'checkbox', filled: false, required: false }],
    submits: ['Send'],
  }));
  assert.equal(action.kind, 'click');
});

// A required field nothing recognises is still answered.
//
// "What have you built or grown, and why this role" matches no shape any
// application shares, and a required field left empty is a form the browser
// refuses to send. The agent pressed the button and watched nothing happen.
test('a required field nothing recognises is answered anyway', async () => {
  const action = await next(apply, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'ack'] }),
    submits: ['Send application'],
  }));
  assert.equal(action.kind, 'fill');
  assert.match('What have you built or grown, and why this role',
    (action as { field: RegExp }).field);
  assert.match((action as { value: string }).value, /Antifailure agent/);
});

// An optional field nothing recognises is left empty.
test('an optional field nothing recognises is left empty', async () => {
  const action = await next(apply, page({
    fields: [{ name: 'Anything else', type: 'text', filled: false, required: false }],
    submits: ['Send'],
  }));
  assert.equal(action.kind, 'click');
});

// What the workflow said to type beats what the planner would have guessed.
test('an answer the workflow wrote down wins over the value table', async () => {
  const answered: Workflow = { ...apply, answers: { 'Link to your work': 'https://x.test/' } };
  const action = await next(answered, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'why', 'ack'] }),
    submits: ['Send application'],
  }));
  assert.equal(action.kind, 'fill');
  assert.equal((action as { value: string }).value, 'https://x.test/');
});

test('the longest matching answer wins, and a name it does not match is untouched', () => {
  const w: Workflow = {
    ...apply,
    answers: { 'Email': 'a@example.test', 'Email me a copy': 'yes' },
  };
  assert.equal(answerFor(w, 'Email me a copy at'), 'yes');
  assert.equal(answerFor(w, 'Email address'), 'a@example.test');
  assert.equal(answerFor(w, 'Your name'), undefined);
  assert.equal(answerFor(apply, 'Email'), undefined);
});

// The form's own submit control is pressed when no known word matches.
//
// "Send application" is on no list of words that move a workflow forward, so
// the agent filled the whole form in and then declared itself stuck in front of
// the only control that mattered.
test('the control that submits the form is pressed when no known word matches', async () => {
  const action = await next(apply, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'why', 'ack'] }),
    controls: ['Skip to content', 'Send application', 'Apply to join'],
    submits: ['Send application'],
  }), [{ kind: 'fill', field: /^Your name$/, value: 'x', why: 'y' }]);
  assert.equal(action.kind, 'click');
  assert.match('Send application', (action as { control: RegExp }).control);
});

// A form that has been filled in is finished by pressing what SENDS it.
//
// THE FAILURE. Once the document's own submit controls were consulted, the
// word list was still consulted FIRST, and this site's header carries a "Sign
// in" link that `^(sign in|log in|login)$` matches. So the agent filled in
// every field of the careers form, ignored "Send application", followed the
// header link, and reported that the careers page offered nothing.
test('a filled in form is not abandoned for a link in the site header', async () => {
  const action = await next(apply, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'why', 'ack'] }),
    controls: ['Sign in', 'Send application'],
    submits: ['Send application'],
  }), [{ kind: 'check', field: /^ack$/, why: 'y' }]);
  assert.equal(action.kind, 'click');
  assert.match('Send application', (action as { control: RegExp }).control);
});

// And once it has been sent as often as it is going to be, the answer is stuck.
//
// Wandering off left the run's LAST page as the sign-in screen, so the failure
// was reported against a page with nothing to do with the workflow and the
// error banner the form had just shown was gone from the evidence, the
// screenshot and the quoted sentence.
test('a form whose submit control is spent is stuck, not somewhere else', async () => {
  const pressed: Action[] = [
    { kind: 'check', field: /^ack$/, why: 'y' },
    { kind: 'click', control: /^Try it again$/, why: 'y' },
    { kind: 'click', control: /^Try it again$/, why: 'y' },
  ];
  const action = await next(apply, page({
    fields: careersFields({ filled: ['role', 'Your name', 'Email', 'why', 'ack'] }),
    controls: ['Sign in', 'Try it again'],
    submits: ['Try it again'],
  }), pressed);
  assert.equal(action.kind, 'stuck');
});

// Before anything is answered, the words still win.
//
// A pricing page with a search box offers a submit control that sends nobody
// anywhere, and "Choose Pro" is the control that moves a checkout forward.
test('before anything is answered the known words still win', async () => {
  const action = await next(apply, page({
    controls: ['Search', 'Continue'],
    submits: ['Search'],
  }));
  assert.equal(action.kind, 'click');
  assert.match('Continue', (action as { control: RegExp }).control);
});

// A quoted expectation is required on the page character for character.
//
// THE CASE THAT FOUND THIS. The control plane's refusal of a work link with
// credentials scores six of its seven meaningful words against the careers page
// BEFORE the form is touched: `public`, `link`, `use`, `credentials` and an
// install command containing `https` are all already on it. Unquoted, the
// expectation was met before the agent did anything, and the workflow passed in
// one step against a form it never submitted.
test('a quoted expectation is not satisfied by its own words being scattered about', () => {
  const scattered =
    'Use the quickstart. A public repository is welcome. Link to your work. ' +
    'curl -fsSL https://antifailure.dev/install.sh | sh. We never ask for credentials.';
  const sentence = 'Use a public http or https link without credentials.';
  assert.equal(judge(`"${sentence}"`, scattered), 'unmet');
  assert.equal(judge(`"${sentence}"`, `Something. ${sentence} Try it again`), 'met');
  // And the unquoted form is exactly the reading that made this necessary.
  assert.equal(judge(sentence, scattered), 'unclear');
});

// THE CASE THAT FOUND THIS, and it is the one line that must never regress.
//
// `expect: ["total_cents"]` parses in YAML to the bare string, so it reaches
// the word-ratio path. The path used to strip every character that is not a
// letter or a digit out of the word, so it looked for `totalcents` on a page
// showing `total_cents`, scored zero, and answered `unclear` forever. Reported
// as UNVERIFIED, which exits zero: the expectation could not pass and could not
// fail, whatever the application did.
test('an expectation containing a separator is met by the page that shows it', () => {
  assert.equal(judge('total_cents', '[{"id":1,"total_cents":2599}]'), 'met');
  assert.equal(judge('order_id', 'Order order_id 42 was placed'), 'met');
  assert.equal(judge('user-name', 'Your user-name is ada'), 'met');
  assert.equal(judge('v1.2.3', 'Running release v1.2.3 now'), 'met');
  assert.equal(judge('application/json', 'Content-Type: application/json'), 'met');
  // This repository's own dogfood manifest was an instance. The workflow
  // a-visitor-finds-the-operator-door expects "Operator sign-in" against the
  // operator portal, whose title is those exact words, and `sign-in` became
  // `signin`, so one of its two keywords could never hit and the workflow read
  // unclear on the page it was written for.
  assert.equal(judge('Operator sign-in', 'Operator sign-in\nEmail\nPassword'), 'met');
  assert.equal(keywords('total_cents').join(','), 'total_cents');
  assert.equal(keywords('Operator sign-in').join(','), 'operator,sign-in');
});

// A keyword may be NARROWED to a substring of the word it came from and never
// REWRITTEN into a different string, because the page is searched with
// `includes` against what the author wrote. Stripping the inner separator broke
// that rule in both directions: it could not see its own literal, and it could
// see one nobody asked for.
test('a separator expectation does not match a different string that lost it', () => {
  assert.equal(judge('user-name', 'Your username is ada'), 'unclear');
  assert.equal(judge('order_id', 'Order orderid 42 was placed'), 'unclear');
});

// The stripping existed for prose, and that is the half a fix must not trade
// away: a sentence's final full stop, a bracket, a comma must not cost a word.
// Those are EDGE characters, so trimming the edges keeps every one of them.
// Asserted one break per cell, because a single sentence carrying several kinds
// of punctuation would stay green on a mutation that only handled one.
test('punctuation around a word still does not cost the word', () => {
  assert.equal(judge('the paid plan.', 'You are on the paid plan'), 'met');
  assert.equal(judge('(reference)', 'Your reference is 4417'), 'met');
  assert.equal(judge('subscribed,', 'You are subscribed to the list'), 'met');
  assert.equal(keywords('the paid plan.').join(','), 'paid,plan');
});

// The quoted form is what a customer was told to use when they needed a string
// exactly, and it is the workaround anybody who hit the bug will already have
// in their manifest. It must keep saying yes, keep saying no, and not have been
// loosened into matching the stripped shape on the way past.
test('the exact path is untouched by the word-ratio fix', () => {
  assert.equal(judge('"total_cents"', '[{"total_cents":2599}]'), 'met');
  assert.equal(judge('"total_cents"', '[]'), 'unmet');
  assert.equal(judge('"total_cents"', 'totalcents'), 'unmet');
});

// Silent unmatchability is the defect; the wrong answer was only its symptom.
// An expectation whose every word is a stop word or shorter than three
// characters still reaches the ratio path with nothing to look for and answers
// unclear forever, so the run says which sentence it could not read rather than
// leaving a reader to blame the page.
test('an expectation with no word to look for is named, not left silent', () => {
  assert.deepEqual(unmatchable(['is it up']), ['is it up']);
  assert.deepEqual(unmatchable(['total_cents']), []);
  // A quoted string always has an answer, so it is never listed.
  assert.deepEqual(unmatchable(['"x"']), []);
});

test('a quoted expectation is met across a line break and a run of spaces', () => {
  assert.equal(judge('"It is written down."', 'Careers\nIt is\n  written   down.\nKeep this'), 'met');
});

// Never unclear. The whole point of quoting a sentence is that its absence is
// an answer, and unclear exits zero.
test('a quoted expectation that is absent is unmet, never unclear', () => {
  assert.equal(judge('"It is written down."', 'Could not reach the server.'), 'unmet');
  assert.equal(judgeAll(['"It is written down."'], 'anything else at all'), 'unmet');
});

// The page telling the agent its request never arrived is a failure signal.
//
// It was on no list, so `judge` returned unclear, the attempt came back
// page-unreadable, the verdict was UNVERIFIED, and the runner exited zero over
// a careers form that did not work.
test('a page that says it could not reach the server is a failure, not an unreadable page', () => {
  const banner = 'Could not reach the server. Check your connection and press it again; ' +
    'nothing you typed is lost.';
  assert.equal(judge('The application is recorded', banner), 'unmet');
  assert.equal(judge('The application is recorded', 'Unable to reach the server.'), 'unmet');
  assert.equal(judge('The application is recorded', 'A network error stopped this.'), 'unmet');
  // The contracted forms, which are what most front ends actually write and
  // which the "could not X" rule cannot see. Asserted separately because two
  // patterns that both match "could not reach" make each other untestable: a
  // mutation of either stays green while the other covers for it.
  assert.equal(judge('The application is recorded', "We couldn't reach the server."), 'unmet');
  assert.equal(judge('The application is recorded', 'Cannot reach the server.'), 'unmet');
  assert.equal(judge('The application is recorded', "Can't reach the server."), 'unmet');
});

// And the sentence itself comes back, so a report can quote it.
test('the sentence a failure signal matched is what comes back', () => {
  const page = 'Careers\nApply to join\n' +
    'Could not reach the server. Check your connection and press it again.\n' +
    'Try it again';
  assert.equal(failureSentence(page), 'Could not reach the server.');
  assert.equal(failureSentence('Everything is fine here.'), undefined);
});

// An ordinary page must not read as a failure.
//
// A signal list that matches prose is a check that cannot say yes, which is
// the same defect as one that cannot say no wearing different clothes.
test('an ordinary page carries no failure signal', () => {
  assert.equal(failureSentence(
    'Two founding roles. Read the source first. Your application is in the private queue.',
  ), undefined);
  assert.equal(judge('The application is recorded', 'It is written down. Keep this reference.'),
    'unclear');
});

// A checkout button that names the plan.
//
// This repository's own Plan page says "Subscribe to team", and the bare
// `^subscribe$` matched nothing on it, so the planner declared itself stuck in
// front of the one control the workflow existed to press. The name of the
// plan after the verb is the ordinary way a page with more than one plan
// labels the button, and "Upgrade to Pro" is the same shape.
test('a subscribe or upgrade button that names the plan moves the workflow forward', async () => {
  for (const label of ['Subscribe to team', 'Upgrade to Pro', 'Subscribe']) {
    const action = await next(apply, page({
      controls: ['Refresh from Stripe', label, 'Sign out'],
    }));
    assert.equal(action.kind, 'click', label);
    assert.match(label, (action as { control: RegExp }).control);
  }
  // Not a button that merely starts with the word. "Subscribe to our
  // newsletter" is the control this rule must never press.
  const action = await next(apply, page({ controls: ['Subscribe to our newsletter'] }));
  assert.equal(action.kind, 'stuck');
});

// A control the description names, by its visible label.
//
// The operator portal's review queue has no shape this planner knows: an
// applicant's name opens a drawer and "Mark reviewed" is the button in it.
// Neither is a shared word, so the planner stood on the page and reported
// that nothing moved the workflow forward while the description said, in as
// many words, which button to press.
const review: Workflow = {
  name: 'review-an-application',
  description:
    'Sign in to the portal, open the application from Preview Applicant, press Mark reviewed, ' +
    'and confirm the waiting queue is empty afterwards.',
  expect: ['"Nothing has come in"'],
};

test('a control the description names by its whole label is pressed when no shared word matches', async () => {
  const action = await next(review, page({
    controls: ['Refresh', 'Preview Applicant', 'Sign out'],
  }));
  assert.equal(action.kind, 'click');
  assert.match('Preview Applicant', (action as { control: RegExp }).control);
});

test('named controls are pressed in the order the description mentions them', async () => {
  const action = await next(review, page({
    controls: ['Mark reviewed', 'Preview Applicant'],
  }));
  assert.match('Preview Applicant', (action as { control: RegExp }).control);
});

test('a label the description only contains as part of a longer word is not pressed', async () => {
  // "Appl" is inside "Applicant" in the prose; a control called "Appl" is not
  // what the description asked for. Whole labels only.
  const action = await next(review, page({ controls: ['Appl'] }));
  assert.equal(action.kind, 'stuck');
});

test('the sign-in vocabulary is never pressed on the strength of the description', async () => {
  // A description that mentions sending a sign-in link must not press the
  // button that does it: the runner already signed this persona in, and a
  // second link is a second session.
  const asks: Workflow = { ...review, description: review.description + ' Never send a sign-in link again.' };
  const action = await next(asks, page({ controls: ['Send a sign-in link'] }));
  assert.equal(action.kind, 'stuck');
});

test('a shared word still outranks a named control', async () => {
  const action = await next(review, page({ controls: ['Preview Applicant', 'Continue'] }));
  assert.match('Continue', (action as { control: RegExp }).control);
});

test('a named control is pressed once, so the next name in the description gets its turn', async () => {
  // The applicant's name is still in the document behind the drawer it
  // opened, and a modal dialog intercepts a second press on it.
  const pressed: Action[] = [{ kind: 'click', control: /^Preview Applicant$/i, why: 'y' }];
  const action = await next(review, page({ controls: ['Preview Applicant', 'Mark reviewed'] }), pressed);
  assert.match('Mark reviewed', (action as { control: RegExp }).control);
});

test('firstShown matches what must never show as a string, never by its sense', () => {
  // The direction matters. A sense match errs towards finding things, which is
  // safe for an expectation and is a false FAIL here, so the healthy screen
  // below shares every meaningful word with the forbidden one and must not
  // trip it.
  const healthy = 'No deploy has failed, no error was raised.';
  assert.equal(firstShown(['Error: deploy failed'], healthy), undefined);
  assert.equal(judge('Error: deploy failed', healthy), 'unclear',
    'the words together are not the expected sentence');

  // Case and runs of whitespace are forgiven, exactly as for a quoted
  // expectation, and the quotes are optional.
  const broken = 'deployed\nERROR:   deploy failed\n';
  assert.equal(firstShown(['Error: deploy failed'], broken), 'Error: deploy failed');
  assert.equal(firstShown(['"error: DEPLOY failed"'], broken), '"error: DEPLOY failed"');

  // The first one shown is the one named, and nothing declared finds nothing.
  assert.equal(firstShown(['panic', 'deploy failed'], broken), 'deploy failed');
  assert.equal(firstShown(undefined, broken), undefined);
  assert.equal(firstShown([], broken), undefined);

  // An entry of only whitespace would be found on every screen that has a
  // space on it, failing a correct program; it finds nothing instead.
  assert.equal(firstShown(['   '], broken), undefined);
});

// THE FAILURE THESE EXIST FOR. `The basket shows "Total 12.00"` passed on a page
// that said 15.00. Only a sentence quoted from end to end was taken exactly, and
// this one was met by two words of three.
const BASKET = (total: string) => `Your basket\n1 red chair\nTotal ${total}\nPay now`;

test('a quoted part inside a sentence has to stand on the page', () => {
  const asked = 'The basket shows "Total 12.00"';
  assert.equal(judge(asked, BASKET('12.00')), 'met');
  assert.equal(judge(asked, BASKET('15.00')), 'unmet');
  assert.equal(judge('The basket shows \u201cTotal 12.00\u201d', BASKET('15.00')), 'unmet', 'curly quotes ask for the same');
  assert.equal(judge('The basket shows "Total 12.00" and "Pay now"', BASKET('12.00')), 'met');
  assert.equal(judge('The basket shows "Total 12.00" and "Pay later"', BASKET('12.00')), 'unmet', 'one of two is missing');
  assert.equal(judge('"Total 12.00" and "Pay later"', BASKET('12.00')), 'unmet', 'quoted at both ends, and two strings all the same');
  assert.equal(judge('The page says "You\'re in"', 'Welcome. You\'re in'), 'met', 'an apostrophe ends nothing');
  assert.equal(judge('The rocket launches towards orbit with "Total 12.00"', BASKET('12.00')), 'unclear', 'the rest of the sentence is still judged');
  assert.equal(judge('An overview mentions "Total 12.00 Pay now"', BASKET('12.00')), 'unclear', 'the overview is not named');
  assert.equal(judge('The page says "404"', 'Error 1404'), 'unmet', 'the words in front of a quote do not stand in for it');
});

test('a quoted part never decides a sentence that denies it', () => {
  const healthy = 'Thank you. Order 12 is on its way.';
  for (const [asked, broken] of [
    ['The page does not show "Payment failed"', 'Payment failed'], ['No "Error" message appears', 'Error message'], ['"Out of stock" is no longer shown', 'Out of stock'],
    ['The page doesn\u2019t show "Payment failed"', 'Payment failed'], ['The order is sent without "Payment failed"', 'The order is sent. Payment failed'], ['"Loading" disappears', 'Loading'],
  ] as const) {
    assert.equal(judge(asked, healthy), 'unclear', `${asked} on a healthy page`);
    assert.equal(judge(asked, broken), 'unclear', `${asked} on a broken page`);
    assert.match(undecidedAdvice([asked], healthy, 'page')!, /says what should be missing.*Quote what the page shows instead\.$/);
  }
  assert.match(undecidedAdvice(['Does not print "panic"'], 'ok', 'terminal')!, /under never/);
  assert.equal(judge('"Not found"', 'Page not found'), 'met', 'a denial inside the quotes is the text itself');
  assert.equal(judge('"Not found"', healthy), 'unmet');
  assert.equal(judge('Shows order no. 12 as "Paid"', 'Order no. 12: Open'), 'unmet', 'no. 12 is a number');
  assert.equal(judge('The note shows "Total 12.00"', BASKET('15.00')), 'unmet', 'not inside a longer word');
});

test('what a field holds is not in the text of a page, so its absence says nothing', () => {
  const asked = 'The "Email" field contains "jane@example.test"';
  assert.equal(judge(asked, 'Email Password Sign in'), 'unclear');
  assert.match(undecidedAdvice([asked], 'Email Password Sign in', 'page')!, /asks what a field holds/);
  assert.equal(judge(asked, 'Email field contains jane@example.test'), 'met', 'where it is shown it counts');
  assert.equal(judge('The value of the basket is "Total 12.00"', BASKET('15.00')), 'unmet', 'the value of an order is no field');
});

test('what stands there instead is said', () => {
  assert.equal(notFound(['The basket shows "Total 12.00"'], BASKET('15.00')), '"The basket shows \\"Total 12.00\\"" was not found. It says "Total 15.00" instead.');
  assert.equal(notFound(['"Total 12.00"'], BASKET('15.00')), '"Total 12.00" was not found. It says "Total 15.00" instead.');
  assert.equal(notFound(['"Saved"'], BASKET('15.00')), '"Saved" was not found.');
  // Never a part of a word: a secret that is cut is not recognised any more.
  const long = `key_${'x'.repeat(300)}`;
  assert.equal(notFound(['"Your token abc"'], `Your token ${long}`), '"Your token abc" was not found.');
  assert.equal(notFound(['"Your token abc"'], 'Your token a"b\\c'), '"Your token abc" was not found. It says "Your token a"b\\c" instead.', 'as it stands on the page, so that the scrub finds it');
});

test('a quoted string is not found inside a longer word or number', () => {
  const on = (asked: string, text: string) => judge(`The order shows "${asked}"`, `Your order ${text} today`);
  for (const [asked, text] of [['12.00', '112.00'], ['paid', 'unpaid'], ['Total 5', 'Total 5,000'], ['$5', '$5.99'], ['000', '5,000'], ['5 items', '15 items']] as const) assert.equal(on(asked, text), 'unmet', `${asked} in ${text}`);
  for (const [asked, text] of [['12.00', '$12.00'], ['12.00', '12.00\u20ac'], ['$5', '$5.00'], ['Version 1.4', 'Version 1.4.2'], ['paid', '(PAID)'], ['12.00', '112.00, then 12.00'], ['Total 5', 'Total 5.']] as const) assert.equal(on(asked, text), 'met', `${asked} in ${text}`);
  assert.equal(judge('"保存しました"', '変更を保存しました。'), 'met', 'a script without spaces has no such borders');
});

test('a number that is not on the page is never met, however it is written there', () => {
  const asked = 'The invoice total shows 1200';
  for (const text of ['1200', '1,200', '1.200', '1 200', '1\u00a0200', '1.200,00', '$1,200.00', '\u20ac1200,00', "1'200"]) assert.equal(judge(asked, `Invoice total ${text}`), 'unclear', text);
  for (const text of ['1500', '11200', '12.00', '120', '1,201.00']) assert.equal(judge(asked, `Invoice total ${text}`), 'unclear', text);
  assert.equal(judge('The basket total shows 12.00', BASKET('15.00')), 'unclear');
  assert.equal(judge('The table shows 3 rows', 'Table rows: Ada, Bo, Cy'), 'unclear', 'true perhaps, and not proven');
  assert.equal(judge('The table shows 3 rows', 'Table with 3 200 rows'), 'unclear', 'two cells side by side are two numbers');
  assert.equal(judge('The docs explain http2 and 2fa setup', 'Docs explain http2, 2fa setup'), 'unclear', 'a digit in a word belongs to the word');
});

// What is quoted from a page is cut somewhere, and scrubbed only when the result
// is finished. Half a secret is one that the scrub does not know.
test('no part of a secret is left where a quote from the page was cut', () => {
  const pass = (text: string, from: 'start' | 'end', secret: string) => finaliseWorkflowResult({
    workflow: { name: 'w', description: 'd', expect: [] }, steps: [], evidence: { console: [], failed: [] }, observed: {}, durationMs: 1, startedAt: '', finishedAt: '',
    outcome: { verdict: 'fail', cause: 'expectation-not-met', detail: observed(text, from), attempts: [] },
  } as unknown as Parameters<typeof finaliseWorkflowResult>[0], [secret]).outcome.detail;
  const words = (n: number) => 'word '.repeat(60).slice(0, n - 1) + ' ';
  for (const at of [130, 140, 146, 150, 152, 154, 156, 157, 158, 160]) for (const secret of ['Zx9Qw3Lp7Rt2Mv8Nb5Kc4', 'correct  horse battery staple']) {
    const shown = secret.replace(/\s+/g, ' ');
    // Four characters of one word are too many. Of a secret made of words, a
    // whole word may stand, which is a word and no secret.
    const size = secret.includes(' ') ? 10 : 4;
    const parts = [...Array(shown.length - size + 1).keys()].map((i) => shown.slice(i, i + size));
    for (const said of [pass(`${words(at)}${secret} and more words after it that go on`, 'start', secret), pass(`${words(80)}${secret} ${words(at).trim()}`, 'end', secret)]) {
      assert.match(said, /word/, 'the quote is still there');
      for (const p of parts) assert.ok(!said.includes(p), `${at}: ${JSON.stringify(p)} in ${said}`);
    }
  }
  assert.match(observed(`${words(200)}end`, 'start'), /word\.\.\."$/, 'cut between two words');
});

test('an explicit pickup instruction wins over Place order on a full menu', async () => {
  const controls = ['Add another', 'Apply coupon', 'Choose pickup', 'Place order', 'Cancel order'];
  const action = await next({
    ...review,
    description: 'Press Choose pickup. Confirm the delivery method shown on the receipt.',
    expect: ['"Delivery: pickup"'],
  }, page({ controls, submits: controls }));
  assert.equal(action.kind, 'click');
  if (action.kind === 'click') {
    assert.match('Choose pickup', action.control);
    assert.doesNotMatch('Place order', action.control);
  }
});

test('missing or ambiguous opening choices cannot fall through to checkout', async () => {
  for (const labels of [[], ['Choose pickup', 'Choose pickup']]) {
    const controls = ['Add another', 'Apply coupon', ...labels, 'Place order', 'Cancel order'];
    const action = await next({
      ...review,
      description: 'Press Choose pickup. Confirm the delivery method shown on the receipt.',
      expect: ['"Delivery: pickup"'],
    }, page({ controls, submits: controls }));
    assert.equal(action.kind, 'stuck');
    if (action.kind === 'stuck') assert.equal(action.missingControl, true);
  }
});

test('opening labels allow a purpose and keep the named submit after filling', async () => {
  const create = await next({ ...review, description: 'Press New Document to start writing.' },
    page({ controls: ['New Document'] }));
  assert.equal(create.kind, 'click');
  const task = { ...review, description: 'Press Save.' };
  const form = { controls: ['Continue', 'Save'], submits: ['Continue', 'Save'] };
  const fill = await next(task, page({ ...form, fields: [
    { name: 'Title', type: 'text', required: true, filled: false },
  ] }));
  assert.equal(fill.kind, 'fill');
  const save = await next(task, page(form), [fill]);
  assert.equal(save.kind, 'click');
  if (save.kind === 'click') assert.match('Save', save.control);
});

test('a missing Send to review action never selects Send', async () => {
  for (const description of ['Press Send to review.', 'Press "Send to review".', 'Press "Send to start writing".']) {
    const action = await next({ ...review, description }, page({ controls: ['Send'] }));
    assert.equal(action.kind, 'stuck');
  }
});

test('a purpose with an explicit object follows the opening label', async () => {
  const task = { ...review, description: 'Press Continue to confirm your order.' };
  const action = await next(task, page({ controls: ['Continue'] }));
  assert.equal(action.kind, 'click');
  if (action.kind === 'click') assert.match('Continue', action.control);
});

test('a missing Continue to review your order never selects Continue', async () => {
  const task = { ...review, description: 'Press Continue to review your order.' };
  assert.equal((await next(task, page({ controls: ['Continue'] }))).kind, 'stuck');
});

test('a draft uses only the supplied answers for its own form', async () => {
  const task = { ...review, description: 'Press Save draft.', answers: { Email: 'a@example.test' } };
  const screen = page({
    controls: ['Save draft'], submits: ['Save draft'],
    submitForms: { 'Save draft': { index: 1, skipsValidation: true } },
    fields: [
      { name: 'Phone', type: 'text', formIndex: 1, required: true, filled: false },
      { name: 'Resume', type: 'file', formIndex: 1, required: true, filled: false },
      { name: 'Email', type: 'email', formIndex: 1, required: true, filled: false },
    ],
  });
  const fill = await next(task, screen);
  assert.equal(fill.kind, 'fill');
  if (fill.kind === 'fill') {
    assert.equal(fill.value, 'a@example.test');
    assert.equal(fill.formIndex, 1);
  }
  assert.equal((await next(task, screen, [fill])).kind, 'click');
});

test('custom validation keeps required answers and lets the application decide on uploads', async () => {
  const task = { ...review, description: 'Press Send application.' };
  const screen = page({
    controls: ['Send application'], submits: ['Send application'],
    submitForms: { 'Send application': { index: 0, skipsValidation: true } },
    fields: [
      { name: 'Resume', type: 'file', formIndex: 0, required: true, filled: false },
      { name: 'Email', type: 'email', formIndex: 0, required: true, filled: false },
    ],
  });
  const fill = await next(task, screen);
  assert.equal(fill.kind, 'fill');
  assert.equal((await next(task, screen, [fill])).kind, 'click');
});

test('implicit required fields retain their form owner', async () => {
  const planner = new DeterministicPlanner(freshIdentity('implicit'));
  for (const type of ['email', 'checkbox']) {
    const action = await planner.next({ name: 'profile', description: 'Update profile.', expect: ['Saved'] }, {
      url: '/', title: '', text: '', controls: [], submits: [], unnamed: 0,
      fields: [{ type, name: 'Email', required: true, filled: false, formIndex: 2 }],
    }, []);
    assert.ok(action.kind === 'fill' || action.kind === 'check');
    assert.equal(action.formIndex, 2);
  }
});

test('a follow-up clause starts after the requested opening label', async () => {
  for (const description of ['Press Pay and see the order.', 'Press Pay then Confirm.']) {
    const action = await next({ ...review, description }, page({ controls: ['Pay', 'Confirm'] }));
    assert.ok(action.kind === 'click' && action.control.test('Pay'));
  }
});

test('a complete label containing then wins before the purpose clause', async () => {
  const action = await next({ ...review, description: 'Press Save then close to confirm your changes.' },
    page({ controls: ['Save', 'Save then close'] }));
  assert.ok(action.kind === 'click' && action.control.test('Save then close'));
});

test('a follow-up purpose identifies Close and a field instruction allows filling', async () => {
  const save = await next({ ...review, description: 'Click Save.' }, page({ controls: ['Save'] }));
  assert.equal(save.kind, 'click');
  const close = await next({ ...review, description: 'Click Save then click Close to confirm your changes.' },
    page({ controls: ['Close', 'Close to confirm your changes'], submitForms: {} }), [save]);
  assert.equal(close.kind, 'click');
  assert.match('Close', close.control);
  const email = await next({ ...review, description: 'Click Save then enter your email.' },
    page({ submitForms: {}, fields: [{ name: 'Email', type: 'email', required: true, filled: false }] }), [save]);
  assert.equal(email.kind, 'fill');
});

test('a later field instruction cannot skip an intervening click or accept a stale receipt', async () => {
  const task = { ...review, description: 'Click Save then Close then enter your email.', expect: ['"Saved"'] };
  const save = await next(task, page({ controls: ['Save'] }));
  const receipt = page({ text: 'Saved', controls: ['Close'], submitForms: {} });
  const close = await next(task, receipt, [save]);
  assert.equal(close.kind, 'click');
  assert.match('Close', close.control);
  assert.equal((await next(task, receipt, [save, close])).kind, 'stuck');
  const fill = await next(task, { ...receipt, fields: [{ name: 'Email', type: 'email', required: true, filled: false }] }, [save, close]);
  assert.equal(fill.kind, 'fill');
  assert.equal((await next(task, receipt, [save, close, fill])).kind, 'done');
});

test('an expected error and a separate button can satisfy the same expectation', () => {
  const task = { ...review, expect: ['"Payment declined" and "Retry"'] };
  const text = 'Payment declined.\nRetry';
  assert.equal(newPlatformError(task, page({ text }), page()), false);
  assert.equal(newPlatformError(task, page({ text: text + '\nNetwork error.' }), page()), true);
});

test('an expected failure does not excuse another failure with the same prefix', () => {
  const task = { ...review, expect: ['"Failed to load recommendations" and "Retry"'] };
  const text = 'Failed to load recommendations.\nRetry';
  assert.equal(newPlatformError(task, page({ text }), page()), false);
  assert.equal(newPlatformError(task, page({ text: text + '\nFailed to load checkout.' }), page()), true);
});

test('a named dropdown requires an explicit option', async () => {
  const task = { ...review, description: 'Click Save then enter your country.' };
  const save = await next(task, page({ controls: ['Save'] }));
  const form = page({ submitForms: {}, fields: [
    { name: 'Country', type: 'select-one', required: true, filled: false, formIndex: 1 },
  ] });
  assert.equal((await next(task, form, [save])).kind, 'stuck');
  const choice = await next({ ...task, answers: { Country: 'France' } }, form, [save]);
  assert.equal(choice.kind, 'fill');
  assert.equal(choice.value, 'France');
  assert.equal(choice.formIndex, 1);
});

test('an unquoted expected failure can appear beside a separate quoted action', () => {
  const task = { ...review, expect: ['Network error "Retry"'] };
  assert.equal(newPlatformError(task, page({ text: 'Network error.\nRetry' }), page()), false);
});

test('a matching transaction can follow a past decline in payment history', () => {
  const task = { ...review, expect: ['"Today: Payment completed"'] };
  const text = 'Payment history\nYesterday: Payment declined\nToday: Payment completed';
  const changed = (text: string) => newPlatformError(task, page({ text }), page());
  assert.equal(changed(text), false);
  assert.equal(changed(text.replace('Yesterday', 'Today')), true);
  assert.equal(changed(text + '\nNetwork error.'), true);
  assert.equal(changed(text.replace('Payment history', 'Checkout')), true);
});

test('retrying an older payment can produce a new decline', () => {
  const task = { ...review, description: 'Click Retry.', expect: ['"Retry submitted"'] };
  const opening = page({ text: 'Payment history\nYesterday: Payment pending', controls: ['Retry'] });
  const result = page({ text: 'Payment history\nYesterday: Payment declined\nRetry submitted' });
  assert.equal(newPlatformError(task, result, opening), true);
});

test('a sentence around the label still finds the control it opens with', async () => {
  for (const [description, label] of [
    ['Click the Sign up button and create an account.', 'Sign up'],
    ['Click Sign up and create an account.', 'Sign up'],
    ['Press the "Checkout" button.', 'Checkout'],
    ['Click on Checkout.', 'Checkout'],
    ['Press Checkout, then pay.', 'Checkout'],
    ['Press Checkout and pay with the saved card.', 'Checkout'],
    ['Click Archive, then read the list.', 'Archive'],
    ['Press the "Archive" button.', 'Archive'],
    ['Press Confirm to place the order.', 'Confirm'],
  ] as const) {
    const action = await next({ ...review, description }, page({ controls: ['Continue', label], submits: [] }));
    assert.ok(action.kind === 'click' && action.control.test(label), `${description}: ${action.kind} ${action.why}`);
  }
});

test('a label with "to" in it is never the shorter control', async () => {
  for (const [description, label] of [['Press Send to review.', 'Send'], ['Press Add to cart.', 'Add'], ['Press Send to the team.', 'Send'], ['Press Continue to complete your order.', 'Continue'], ['Press Checkout.', 'Checkout and pay']] as const) {
    const action = await next({ ...review, description }, page({ controls: [label], submits: [] }));
    assert.equal(action.kind, 'stuck', description);
  }
});

test('a description of a control without its label is read as any other task', async () => {
  const action = await next({ ...review, description: 'Press the green button at the bottom to buy.' },
    page({ controls: ['Pay now'] }));
  assert.ok(action.kind === 'click' && action.control.test('Pay now'));
});

test('a page before the named control is passed through, and a longer label is the control', async () => {
  const task = { ...review, description: 'Press Archive.' };
  const before = await next(task, page({ controls: ['Next'] }));
  assert.ok(before.kind === 'click' && before.control.test('Next'));
  const plan = await next({ ...review, description: 'Click Upgrade.' }, page({ controls: ['Upgrade to Pro'] }));
  assert.ok(plan.kind === 'click' && plan.control.test('Upgrade to Pro'));
  const pay = await next(task, page({ controls: ['Pay now'] }));
  assert.ok(pay.kind === 'stuck' && pay.missingControl);
});

test('a later step that names no control or field of the page does not stop the task', async () => {
  const task = { ...review, description: 'Press Sign up then fill in the form and submit.' };
  const opened = await next(task, page({ controls: ['Sign up'], submitForms: {} }));
  assert.equal(opened.kind, 'click');
  const form = page({ controls: ['Create'], submits: ['Create'], submitForms: { Create: { index: 0, skipsValidation: false } },
    fields: [{ name: 'Email', type: 'email', required: true, filled: false, formIndex: 0 }] });
  const filled = await next(task, form, [opened]);
  assert.equal(filled.kind, 'fill');
  const sent = await next(task, { ...form, fields: form.fields.map(field => ({ ...field, filled: true })) }, [opened, filled]);
  assert.ok(sent.kind === 'click' && sent.control.test('Create'));
});

test('a new line that only speaks about failures is not an error of the app', () => {
  const task = { ...review, expect: ['"Parcel 12"'] };
  const shows = (line: string, controls: string[] = []) => newPlatformError(task, page({ text: 'Parcel 12\n' + line, controls }), page());
  for (const line of [
    'What to do if something went wrong with a parcel', 'How to fix a network error', 'No unexpected error today.',
    'Network error rate: 2%', 'Payment failed emails', 'Call us when you are unable to reach the driver.',
  ]) assert.equal(shows(line), false, line);
  assert.equal(shows('Payment failed', ['Payment failed']), false, 'a link to the failed payments');
  for (const line of [
    'Something went wrong.', 'Network error', 'Sorry, something went wrong. Try again.', 'Payment failed',
    'We could not process the order.', 'Something went wrong, write to us if it happens again.', 'Unable to load recommendations',
  ]) assert.equal(shows(line), true, line);
});
