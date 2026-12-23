// A broken page must not pass, whatever words it shares with the sentence.
//
// The pairs in fixtures/judge-pairs.json were written by somebody who had never
// seen the judge: 100 pages with one sentence each, half of the sentences
// false. The judge that counted words passed 30 of the 50 false ones.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { execPath } from 'node:process';
import { DeterministicPlanner, freshIdentity, judge, judgeAll, undecided } from '../src/workflow.ts';
import { finalJudgement } from '../src/execute.ts';
import { runTerminal } from '../src/drivers/terminal.ts';

interface Pair { readonly id: string; readonly text: string; readonly sentence: string; readonly truth: boolean }
const pairs = JSON.parse(
  readFileSync(new URL('./fixtures/judge-pairs.json', import.meta.url), 'utf8')) as Pair[];

/** Each was a pass on a broken page. */
const BROKEN: readonly (readonly [sentence: string, page: string])[] = [
  ['The order is not cancelled', 'Order 12. Cancelled.'],
  ['The payment did not fail', 'Payment failed'],
  ['No invoices are overdue', 'Invoices: 3 overdue'],
  ['The total is 40 dollars', 'Total 400 dollars'],
  ['The order is shipped', 'Order 12. Not shipped yet'],
];

test('the five sentences that passed on a broken page do not', () => {
  for (const [sentence, page] of BROKEN) assert.equal(judge(sentence, page), 'unclear', sentence);
});

test('no false sentence in the blind set is met', () => {
  assert.equal(pairs.length, 100);
  assert.equal(pairs.filter((p) => !p.truth).length, 50);
  assert.deepEqual(pairs.filter((p) => !p.truth && judge(p.sentence, p.text) === 'met').map((p) => p.id), []);
  assert.deepEqual(pairs.filter((p) => p.truth && judge(p.sentence, p.text) === 'unmet').map((p) => p.id), []);
});

/** One case for each thing that turns a match round, so each rule has a page
 *  that only it refuses. */
const TURNED: Readonly<Record<string, readonly [string, string]>> = {
  'a denial beside the phrase': ['Order shipped', 'Order shipped never'],
  'a denial in the same sentence': ['The order is shipped', 'Order not shipped'],
  'a promise': ['The order is shipped', 'We email you when the order is shipped.'],
  'a question': ['The order is shipped', 'Order shipped?'],
  'a condition that follows': ['Order shipped', 'Order shipped if you paid, as a rule'],
  'a condition in front of a comma': ['The order is shipped', 'When the payment clears, the order is shipped'],
  'an answer in the next cell': ['Email verified', 'Email verified\tNo'],
  'an answer on the next line': ['The email is verified', 'Your email verified\nfalse'],
  'a denial on the line above': ['Shipped', 'Order 7\nNot\nshipped'],
  'a longer number': ['Total 40', 'Total 400'],
  'a decimal': ['Total 40', 'Total 40.50'],
  'a thousands separator': ['240 dollars', '1,240 dollars'],
  'the opposite word': ['Paid', 'Unpaid'],
  'the opposite word with a hyphen': ['Refundable', 'Non-refundable'],
  'a count of none': ['Orders shipped', '0 orders shipped'],
  'a count of some': ['Orders shipped', '2 of 5 orders shipped'],
  'a share': ['Backup complete', 'Backup complete 40%'],
  'a share after a paraphrase': ['The backup is complete', 'Backup complete 40%'],
  'two unrelated lines': ['Payment accepted', 'Payment\nAccepted cards: Visa'],
  'the words in another order': ['The owner removed the admin', 'The admin removed the owner'],
  'one word different': ['The customer order is shipped', 'Customer order cancelled'],
  'another number': ['Order 12 is shipped', 'Order 13 shipped'],
  'the number left out': ['Order 12 is shipped', 'Order shipped'],
  'the sign of an amount': ['The balance is 40', 'Balance -40'],
  'the negation left out': ['The order is not cancelled', 'Order cancelled'],
  'a denial in front of the phrase': ['Shipped', 'Not shipped today'],
  'a condition after the phrase': ['Order shipped', 'Order shipped, pending review'],
};
for (const [what, [sentence, page]] of Object.entries(TURNED)) {
  test(`${what} is not a pass`, () => assert.equal(judge(sentence, page), 'unclear'));
}

test('a page that says the sentence still passes', () => {
  const healthy: readonly (readonly [string, string])[] = [
    ['No invoices are overdue', 'Invoices\nNo invoices are overdue.\nExport'],
    ['The total is 40 dollars', 'The total is 40 dollars.'],
    ['The order is shipped', 'Order 12 shipped'],
    ['Order 12 is shipped', 'Order 12 shipped'],
    ['The total is $40.50', 'Total: $40.50'],
    ['The order is not cancelled', 'Order not cancelled'],
    ['The order is shipped', 'Hello Ada\nYour order has been shipped.\nTrack it'],
    ['The page shows the account settings', 'Account settings\nName'],
    ['Where will you use Antifailure?', 'Where will you use Antifailure?\nTick every one that applies'],
    // Column headings, which a page may put in cells or on lines of their own.
    ['Customer Email Orders Spent', 'Customer\tEmail\tOrders\tSpent\nKatherine\tk@example.test\t0\t0'],
    ['Kind Started', 'Kind\nStarted'],
    // Our own audit page. The condition is about the log.
    ['Every action this organization has taken',
      'Audit\nEvery action this organization has taken, in a log that shows if an entry was changed.'],
    // A row of a JSON answer, where false belongs to another field.
    ['Ada Lovelace', '[{"id":1,"name":"Ada Lovelace","active":false}]'],
    ['Invoice', 'Invoices\nPaid'],
    // Said once cleanly is said, whatever a help text adds elsewhere.
    ['Order shipped', 'We write when your order shipped.\nOrder shipped'],
  ];
  for (const [sentence, page] of healthy) assert.equal(judge(sentence, page), 'met', `${sentence} on ${page}`);
});

test('a sentence nobody could read never turns a run red', () => {
  // The page has a failure banner of its own. Before this the sentence passed,
  // and turning a pass into a fail over words nobody understood would be the
  // opposite mistake.
  assert.equal(judge('The order is not cancelled', 'Order 12. Cancelled. Payment failed'), 'unclear');
});

test('the report names the sentence and says to quote the text', () => {
  const sentence = 'The order is not cancelled';
  const page = {
    url: 'http://app/orders/12', title: 'Order', text: 'Order 12. Cancelled.',
    fields: [], controls: [], submits: [], status: 200,
  } as unknown as Parameters<typeof finalJudgement>[1];
  const got = finalJudgement({ name: 'w', description: 'd', expect: [sentence] }, page, 'Stuck.', []);
  assert.equal(got.cause, 'page-unreadable');
  assert.ok(got.detail.startsWith(`"${sentence}"`), got.detail);
  assert.match(got.detail, /in double quotes/);
  assert.deepEqual(undecided([sentence, '"Cancelled"', 'Something else entirely'], page.text), [sentence]);
});

test('a page that denies the sentence does not end the workflow', async () => {
  const planner = new DeterministicPlanner(freshIdentity('t'));
  const page = {
    url: 'http://app/', title: '', text: 'Order 12. Not shipped yet',
    fields: [], controls: ['Continue'], submits: [],
  } as unknown as Parameters<typeof planner.next>[1];
  const workflow = { name: 'w', description: 'd', expect: ['The order is shipped'] };
  assert.equal((await planner.next(workflow, page, [])).kind, 'click');
  assert.equal((await planner.next(workflow, { ...page, text: 'Order 12 shipped' }, [])).kind, 'done');
});

test('a program that prints the opposite does not pass', async () => {
  const results = await runTerminal({
    workflows: BROKEN.map(([sentence, page], i) => ({
      name: `broken-${i}`, command: execPath,
      args: ['-e', `console.log(${JSON.stringify(page)})`], expect: [sentence],
    })),
  });
  assert.deepEqual(results.map((r) => r.outcome.verdict), BROKEN.map(() => 'unverified'));
});

test('a program that prints megabytes is judged quickly', () => {
  const flood = 'if the import failed\n'.repeat(200_000);
  const started = Date.now();
  assert.equal(judgeAll(['Import failed'], flood), 'unclear');
  assert.equal(judgeAll(['Import failed'], flood + 'Import failed\n'), 'met');
  // Quadratic work on this input takes minutes.
  assert.ok(Date.now() - started < 10_000);
});
