// Every ordinary control, on a page that works and on the same page broken, through
// the real runner and a real browser. Once with the planner that has no key, and once
// with a model that gives fixed answers.

import { after, before, test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { chromium } from 'playwright';
import { BrowserHost, Session } from '../src/browser.ts';
import { run, type WorkflowResult } from '../src/execute.ts';
import type { Persona } from '../src/login.ts';
import type { Complete } from '../src/model.ts';
import type { Workflow } from '../src/workflow.ts';
import { CASES, serve, type Case } from './fixtures/controls/server.ts';

let site: Awaited<ReturnType<typeof serve>>;
const artifacts = mkdtempSync(join(tmpdir(), 'af-controls-'));
// The names of the two other sites lead to the same server.
const host = new BrowserHost({ headless: true, launch: (o) => chromium.launch({ ...o, args: ['--host-resolver-rules=MAP *.example 127.0.0.1'] }) });
before(async () => { site = await serve(); });
after(async () => { await host.close(); await site.close(); rmSync(artifacts, { recursive: true, force: true }); });

async function drive(
  path: string, task: string, shows: string, complete?: Complete, more: Partial<Workflow> = {}, personas: Persona[] = [], attempts = 1,
): Promise<WorkflowResult> {
  const [result] = await run({
    baseURL: site.url, artifacts, headless: true, personas, attempts,
    open: (o) => Session.open({ ...o, host }), allowsOutside: (url) => new URL(url).hostname === 'pay.example',
    ...(complete ? { complete, model: { provider: 'anthropic', apiKey: 'none', model: 'a-fake' } as const } : {}),
    workflows: [{ name: 'control', description: task, expect: [`"${shows}"`], startPath: path, maxSteps: 12, ...more }],
  });
  return result!;
}

/** plays is a model that answers what the case says, in order. It answers a dialog from
 *  the dialog's own prompt, so a prompt that lost the task would answer wrong. */
function plays(c: Case): { readonly complete: Complete; readonly asked: string[] } {
  const left = [...c.plays];
  const asked: string[] = [];
  return {
    asked,
    complete: async (prompt) => {
      asked.push(prompt);
      if (prompt.includes('The browser now shows a dialog')) {
        assert.ok(prompt.includes(c.task));
        return JSON.stringify(c.name === 'dialog-no' ? { answer: 'cancel' } : { answer: 'ok', text: 'Harbour' });
      }
      const [action, target, value] = (left[0] ?? 'stuck|').split('|');
      // A model that reads the list says it is stuck until the control is on it.
      if (action !== 'stuck' && action !== 'press' && !prompt.includes(`\n- ${target}`)) {
        return JSON.stringify({ action: 'stuck', why: `There is no ${target}.` });
      }
      left.shift();
      return JSON.stringify({ action, target, value, why: 'It comes next.' });
    },
  };
}

for (const c of CASES) {
  for (const by of ['no key', 'a model'] as const) {
    test(`${c.name}, with ${by}: passes on the page that works and fails on the broken one`, async () => {
      const play = () => (by === 'a model' ? plays(c).complete : undefined);
      const [works, broken] = await Promise.all([
        drive(`/${c.name}`, c.task, c.shows, play()), drive(`/${c.name}?broken`, c.task, c.shows, play())]);
      const told = (r: WorkflowResult) => `${r.outcome.detail}\n${r.steps.join('\n')}`;
      assert.equal(works.outcome.verdict, 'pass', told(works));
      assert.equal(broken.outcome.verdict, 'fail', told(broken));
      assert.match(told(broken), /was not found/);
    });
  }
}

const steps = (r: WorkflowResult) => r.steps.join('\n');

test('what the runner did by itself is in the steps', async () => {
  const at = (name: string) => CASES.find((c) => c.name === name)!;
  const of = async (name: string) => steps(await drive(`/${name}`, at(name).task, at(name).shows));
  const [confirm, no, overlay, tab, popup, hover, scroll, file] = await Promise.all(
    ['confirm', 'dialog-no', 'overlay', 'tab', 'popup', 'hover', 'scroll', 'file'].map(of));
  assert.match(confirm!, /Answered the browser dialog "Delete order 7\?" with OK/);
  assert.match(no!, /Answered the browser dialog "Leave the team\?" with Cancel/);
  assert.match(overlay!, /Closed "We use cookies\.[^"]*", which covered Start trial, by pressing Reject all/);
  assert.match(tab!, /Followed the new tab at \S*\/said/);
  assert.match(popup!, /The tab closed, back to /);
  assert.match(hover!, /Pointed at More/);
  assert.match(scroll!, /Scrolled down/);
  assert.match(file!, /Attach antifailure-sample\.png to Picture/);
});

test('a model answers a dialog where the words of the task alone would answer wrong', async () => {
  const { outcome } = await drive('/dialog-no', 'Press Leave team, and stay on it after all.', 'You are still a member', async (prompt) =>
    JSON.stringify(prompt.includes('now shows a dialog') ? { answer: 'cancel' } : { action: 'click', target: 'Leave team', why: 'It is asked for.' }));
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('a tab that closed itself leaves the session on the page before it', async () => {
  const { outcome, evidence } = await drive('/popup', CASES.find((c) => c.name === 'popup')!.task, 'Account connected');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.ok(evidence.screenshot, 'the last screenshot is of a page that is open');
});

const blocked = async (path: string, task: string, names: RegExp, more: Partial<Workflow> = {}) => {
  const { outcome } = await drive(path, task, 'Never shown', undefined, more);
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.equal(outcome.cause, outcome.detail.includes('its budget of') ? 'budget-exhausted' : 'control-not-usable');
  assert.match(outcome.detail, names);
};

test('a drawing on a canvas is blocked and named', () => blocked('/canvas', 'Draw a circle.', /the drawing "Drawing board" on a canvas/));
test('a page with nothing to press but a button without a name is blocked', () => blocked('/unnamed', 'Delete order 7.', /a control that has no name/));
test('a required field without a name is blocked', () => blocked('/unnamed-field', 'Press Send form.', /a required field that has no name/));
test('something over the button that cannot be closed is blocked and named', () => blocked('/closed-over', 'Press Start trial.', /"Start trial", which "Please wait for the offer" covers/));
test('a button the page keeps off is blocked and named', () => blocked('/off', 'Press Submit.', /"Submit", which the page keeps switched off/));

test('a list that never ends is blocked and said to be', () => blocked('/endless', 'Find the post Zebra.', /the rest of a list that kept growing/));

test('a long page that is all there is a fail, and is not scrolled to its end bit by bit', async () => {
  const result = await drive('/long', 'Read the terms.', 'Never shown');
  assert.equal(result.outcome.verdict, 'fail', result.outcome.detail);
  const turns = result.evidence.console.filter((l) => l.includes('wheel')).length;
  assert.ok(turns > 0 && turns <= 5, `${turns} turns of the wheel`);
});

test('a cover that lifts by itself is waited for', async () => {
  const { outcome } = await drive('/lifts-by-itself', 'Press Buy now.', 'Never shown');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('a model can press a button that has no name, by what stands beside it', async () => {
  let asked = '';
  const { outcome } = await drive('/unnamed', 'Delete order 7.', 'Order 7 was deleted', async (prompt) => {
    asked = prompt;
    return JSON.stringify({ action: 'click', target: /- (unnamed button.*)/.exec(prompt)?.[1], why: 'It stands by order 7.' });
  });
  assert.equal(outcome.verdict, 'pass', outcome.detail);
  assert.match(asked, /unnamed button/);
});

test('an upload that does not say what it takes is blocked when it is refused, and gets a picture when its name says so', async () => {
  await blocked('/any-file', 'Upload the thing.', /the file upload "Thing", because it does not say what kind of file it takes/);
  const { outcome } = await drive('/any-file', 'Upload a photo as the thing.', 'Got image/png');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('an import the runner made up a file for is blocked, and passes when the task names its columns', async () => {
  await blocked('/import', 'Import the people file.', /the file upload "People file", because it does not know what antifailure-sample\.csv has to contain/);
  for (const [task, more] of [
    ['Import a people file with the columns email and name.', {}],
    ['Import the people file.', { answers: { 'People file': 'email\na@example.test\n' } }],
  ] as const) {
    const { outcome } = await drive('/import', task, 'People imported', undefined, more);
    assert.equal(outcome.verdict, 'pass', outcome.detail);
  }
});

test('an error page in the tab a link opened is a fail that names that page', async () => {
  const { outcome } = await drive('/error-in-the-tab', 'Press Open the report.', 'Total revenue 42');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.match(outcome.detail, /\/gone answered HTTP 404/);
});

test('a tab whose server is slow is waited for', async () => {
  const { outcome } = await drive('/a-slow-tab', 'Press Open the report.', 'Late');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('an error on the page is a fail when a frame stands beside it', async () => {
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
  ['a chat box with an Email field, on both pages, where the page has lost its own', '/home-with-chat', 'Press Sign up and enter the email address.', /was not found/],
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

test('a question from a link to nowhere, and a form of another site that a press opened, are in the way', async () => {
  const link = await drive('/asks-from-a-hash-link', 'Press Delete order.', 'Order 7 was deleted');
  assert.equal(link.outcome.verdict, 'blocked', link.outcome.detail);
  const typed = await drive('/name-and-card', 'Pay by card.', 'Payment received');
  assert.equal(typed.outcome.verdict, 'blocked', typed.outcome.detail);
  const form = await drive('/frame-after-a-press', 'Press Pay by card.', 'Payment received');
  assert.equal(form.outcome.verdict, 'blocked', form.outcome.detail);
  assert.match(form.outcome.detail, /the form in the frame "Card details", which is from another site that the egress rules do not allow/);
});

test('a second attempt does not wash out a control that was in the way of the first', async () => {
  const twice = (path: string) => drive(path, 'Press Delete order.', 'Order 7 was deleted', undefined, {}, [], 2);
  const passed = await twice('/asks-once');
  assert.equal(passed.outcome.verdict, 'flaky', passed.outcome.detail);
  assert.match(passed.outcome.detail, /the browser dialog "Show you our offers\?"/);
  const failed = await twice('/asks-then-fails');
  assert.equal(failed.outcome.verdict, 'fail', failed.outcome.detail);
});

for (const password of ['correct-horse-battery-staple', 'correct  horse battery  staple']) {
  test(`the password "${password}" across a cut is in no part of the result`, async () => {
    const ada: Persona = { name: 'ada', email: 'ada@example.test', login: 'password', password };
    const press: Complete = async (prompt) => JSON.stringify({ action: 'click', target: /- (unnamed button.*)/.exec(prompt)?.[1] ?? 'none', why: 'It is there.' });
    // The longest text that is kept is 80 characters, and 60 beside a button with no name.
    for (const [mode, task, says, complete, shows] of [
      ['', 'Press Delete account.', 'You are about to delete the account whose login still has the old word ', undefined, /Answered the browser dialog "You are about to delete/],
      ['&over', 'Press Start trial.', 'You have to wait for the account whose login still has the longer word ', undefined, /which "You have to wait/],
      ['&beside', 'Press it.', 'The account whose login is still the same old word is ', press, /unnamed button beside "The account/],
    ] as const) {
      const result = await drive(`/member?says=${encodeURIComponent(says)}${mode}`, task, 'Never shown', complete, {}, [ada]);
      const all = JSON.stringify([result.outcome, result.steps]);
      assert.match(all.replaceAll('\\"', '"'), shows);
      assert.doesNotMatch(all, /corr/);
    }
  });
}

test('a yes is never given to what the workflow does not say, and the result names the question', async () => {
  const before = site.did();
  const yes: Complete = async (prompt) => JSON.stringify(prompt.includes('now shows a dialog') ? { answer: 'ok' } : { action: 'click', target: 'Save profile', why: 'It saves.' });
  for (const complete of [undefined, yes]) {
    const result = await drive('/save-asks-to-delete', 'Press Save profile and agree.', 'Profile saved', complete);
    assert.equal(result.outcome.verdict, 'pass', result.outcome.detail);
    assert.match(steps(result), /The browser asked "Delete every other profile\?"\. This workflow says nothing about that/);
  }
  await blocked('/no-reads-as-an-error', 'Press Delete order.', /the browser dialog "Show you our offers\?", which it answered with no.*the page said: "Could not complete the request\."/);
  assert.equal(site.did(), before);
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
  const { outcome } = await drive('/asks-from-a-hash-link', 'Press Delete order.', 'Order 7 was deleted', undefined, { maxSteps: 1 });
  assert.equal(outcome.cause, 'control-not-usable', outcome.detail);
  assert.match(outcome.detail, /the browser dialog "Show you our offers\?"/);
});

test('what a session says of a dialog, a cover and a button with no name is cleaned before it is cut', async () => {
  const session = await Session.open({ artifacts, host });
  const says = encodeURIComponent('The account whose old word still is ');
  const word = `${'.'.repeat(36)}correct%20horse`;
  const said: string[] = [];
  try {
    session.scrubWith((text) => text.replaceAll('correct horse', '[redacted]'));
    session.workThrough({ ask: async () => ({ accept: false }), note: (s) => said.push(s), person: () => [], own: () => true, allowed: () => false });
    const page = session.page();
    await page.goto(`${site.url}/asks?says=${says}${word}`);
    await session.snapshot();
    await page.click(/^Delete order$/);
    await page.goto(`${site.url}/cover?says=${says}${word}&yes=OK`);
    await session.snapshot();
    await assert.rejects(page.click(/^Start trial$/), (err: Error) => { said.push(err.message); return true; });
    await page.goto(`${site.url}/beside?says=${encodeURIComponent('The account whose old word still is ')}${'.'.repeat(16)}correct%20horse`);
    said.push(...(await session.snapshot()).controls);
  } finally {
    await session.close('clean');
  }
  assert.equal(said.length, 3, said.join('\n'));
  for (const s of said) {
    assert.match(s, /The account whose old word/);
    assert.doesNotMatch(s, /corr/);
  }
});

test('a page that asks without end fills no report', async () => {
  const { outcome } = await drive('/asks-ten-times', 'Press Delete order.', 'Order 7 was deleted');
  assert.equal(outcome.verdict, 'blocked', outcome.detail);
  assert.equal(outcome.detail.match(/Question \d/g)?.length, 3, outcome.detail);
});

test('a page that asks fifty times is answered ten times and then told no, without asking the model again', async () => {
  let asked = 0;
  const result = await drive('/asks-fifty-times', 'Press Delete order.', 'Order 7 was deleted', async (prompt) => {
    if (!prompt.includes('now shows a dialog')) return JSON.stringify({ action: 'click', target: 'Delete order', why: 'It is asked for.' });
    asked++;
    return JSON.stringify({ answer: 'cancel' });
  });
  assert.equal(asked, 10);
  assert.equal(result.steps.filter((s) => s.includes('browser dialog')).length, 10, steps(result));
  assert.match(steps(result), /kept asking, so every question after the first 10 was answered with Cancel/);
});

const COVERS: readonly (readonly [string, string])[] = [
  ['Delete this project?', 'OK'], ['Pay 40 dollars now?', 'Continue'], ['Subscribe to the team plan', 'OK'], ['Publish the page to everyone?', 'Continue'],
  ['Invite 12 people?', 'OK'], ['Sign out of every device?', 'OK'], ['Your changes will be lost.', 'Continue'], ['M\u00f6chten Sie das Projekt wirklich l\u00f6schen?', 'OK'],
  ['Shall we begin?', 'Accept'], ['We use cookies. Delete all of your saved work?', 'Accept'],
];
test('what covers a button is never agreed to, and is closed only by an answer that decides nothing', async () => {
  const before = site.did();
  await Promise.all(COVERS.map(async ([says, yes]) => {
    const at = `/cover?says=${encodeURIComponent(says)}&yes=${yes}`;
    const only = await drive(at, 'Press Start trial.', 'Trial started');
    assert.equal(only.outcome.verdict, 'blocked', `${says}: ${only.outcome.detail}`);
    assert.ok(only.outcome.detail.includes(says.slice(0, 15)), only.outcome.detail);
    const either = await drive(`${at}&no=Cancel`, 'Press Start trial.', 'Trial started');
    assert.equal(either.outcome.verdict, 'pass', `${says}: ${either.outcome.detail}`);
    assert.match(steps(either), /by pressing Cancel/);
  }));
  const escaped = await drive('/cover?says=Delete%20this%20project%3F&yes=OK&window', 'Press Start trial.', 'Trial started');
  assert.equal(escaped.outcome.verdict, 'pass', escaped.outcome.detail);
  assert.match(steps(escaped), /by pressing Escape/);
  // In a window that asks whether to cancel something, Cancel is the yes.
  const cancels = await drive('/cover?says=Cancel%20your%20order%3F&yes=Cancel', 'Press Start trial.', 'Trial started');
  assert.equal(cancels.outcome.verdict, 'blocked', cancels.outcome.detail);
  assert.equal(site.did(), before, 'something was agreed to');
});

test('a frame or a page of another site gets nothing typed, unless the rules allow it, and then no password', async () => {
  const before = site.did();
  const joined = await drive('/advert', 'Join.', 'Joined');
  assert.equal(joined.outcome.verdict, 'pass', joined.outcome.detail);
  const paid = await drive('/allowed-frame', 'Pay by card.', 'Card taken');
  assert.equal(paid.outcome.verdict, 'pass', paid.outcome.detail);
  const away = await drive('/leads-away', 'Press Go to the bank.', 'Balance');
  assert.equal(away.outcome.verdict, 'blocked', away.outcome.detail);
  assert.match(away.outcome.detail, /the fields of the page at \S+, which is from another site/);
  const typed = site.did() - before;
  assert.equal(typed, 0, `${typed} fields were typed into`);
});

test('a yes to a dialog that then opens another page is a pass', async () => {
  const { outcome } = await drive('/confirm-then-leaves', 'Press Delete order and agree.', 'Order 7 was deleted');
  assert.equal(outcome.verdict, 'pass', outcome.detail);
});

test('a form that is closed off from the application is blocked and named', () =>
  blocked('/sandboxed-card', 'Pay by card.', /the form in the frame "Card details", which is closed off from the application/));

test('a login that the workflow needs in a frame of an allowed site is blocked and named', () =>
  blocked('/allowed-sign-in', 'Sign in with the email address.', /the form in the frame "Accounts", which is from another site, and a login or a person's own data goes only to the application/));

test('an address of the person goes into no field of an allowed site, whatever a model says', async () => {
  const { outcome } = await drive('/allowed-note', 'Write a message.', 'Never shown', async () =>
    JSON.stringify({ action: 'fill', target: 'Message', value: 'Write to kim@example.test', why: 'It is asked for.' }),
  { persona: 'kim' }, [{ name: 'kim', email: 'kim@example.test', login: 'none' }]);
  assert.equal(outcome.cause, 'control-not-usable', outcome.detail);
  assert.match(outcome.detail, /the field "Message" on a page which is from another site, and a login/);
});

test('a chat box of an allowed site that asks for an email excuses no failure', async () => {
  const { outcome } = await drive('/allowed-chat', 'Press Save profile.', 'Profile saved');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
});

test('a field that is gone is not looked for again on the page that came in its place', async () => {
  const before = site.did();
  const { outcome } = await drive('/moves-to-the-bank', 'Enter the email address.', 'Never shown', async () => {
    await new Promise((later) => { setTimeout(later, 3_000); });
    return JSON.stringify({ action: 'fill', target: 'Email', value: 'someone', why: 'It is asked for.' });
  });
  assert.notEqual(outcome.verdict, 'pass');
  assert.equal(site.did(), before, 'the other site was typed into');
});

test('a file picker of another site gets no file', async () => {
  const before = site.did();
  const { steps: taken, outcome } = await drive('/upload-at-the-bank', 'Press Go to the bank, press Upload picture and attach the picture.', 'Never shown');
  assert.ok(taken.some((s) => s.includes('Upload picture')), taken.join('\n'));
  assert.notEqual(outcome.verdict, 'pass');
  assert.equal(site.did(), before, 'a file went to the other site');
});

test('a sentence that only a frame of another site shows is not a pass', async () => {
  const { outcome } = await drive('/advert-says-it', 'Press Join now.', 'Order finished');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.match(outcome.detail, /Only the frame "Advert" of another site shows it/);
});

test('an application that sends the header of the egress rules on its own error still fails', async () => {
  const { outcome } = await drive('/forged', 'Look at the order.', 'Order finished');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
  assert.match(outcome.detail, /HTTP 500/);
});

test('a feed that changes its address with every scroll ends, and says that it stopped', async () => {
  await blocked('/endless-address', 'Find the post Zebra.', /the rest of a list that kept growing/);
  await blocked('/endless-address', 'Find the post Zebra.', /Stopped at its budget of 3 steps/, { maxSteps: 3 });
});

test('a made up import does not excuse a button that is broken after it', async () => {
  const { outcome } = await drive('/import-then-breaks', 'Import the people file, then press Invite them.', 'Invited');
  assert.equal(outcome.verdict, 'fail', outcome.detail);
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
