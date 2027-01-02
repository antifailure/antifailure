import { test } from 'node:test';
import { execFileSync } from 'node:child_process';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import { createServer as createNetServer } from 'node:net';
import { mkdtempSync } from 'node:fs';
import { readFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, join } from 'node:path';
import { chromium } from 'playwright';
import { Session, artifactPath } from '../src/browser.ts';
import { findField } from '../src/fields.ts';
import { run, type WorkflowResult } from '../src/execute.ts';
import { explore, type Goal } from '../src/explore.ts';
import { exitCodeFor } from '../src/verdict.ts';
import type { Planner, Workflow } from '../src/workflow.ts';
import type { Persona } from '../src/login.ts';

/** A tiny application with a real sign up form, served over HTTP.
 *
 * A real browser against a real server, because the whole value of this layer
 * is that it drives a page the way a person does, and a fake page proves
 * nothing about whether it can.
 */
function application(
  options: { readonly breakIt?: boolean; readonly serverError?: boolean } = {},
): {
  server: Server; url: Promise<string>;
} {
  const accounts = new Set<string>();
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    // The root page itself never renders, the way examples/next-app answered
    // every request once af init left its migrate key blank: the database
    // has no tables, and the page throws before it writes a single tag.
    if (options.serverError) {
      res.writeHead(500, { 'content-type': 'text/html' });
      res.end('<html><body>relation "customers" does not exist</body></html>');
      return;
    }
    if (req.method === 'POST' && url.pathname === '/signup') {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        const form = new URLSearchParams(body);
        const email = form.get('email') ?? '';
        if (options.breakIt) {
          res.writeHead(200, { 'content-type': 'text/html' });
          res.end('<html><body><h1>Something went wrong</h1></body></html>');
          return;
        }
        accounts.add(email);
        res.writeHead(200, { 'content-type': 'text/html' });
        res.end(`<html><body><h1>Welcome</h1>
          <p>Your account is created and you are signed in.</p>
          <p>Signed in as ${email}</p>
          <a href="/logout">Sign out</a></body></html>`);
      });
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><body><h1>Create your account</h1>
      <form method="POST" action="/signup">
        <label for="email">Email address</label>
        <input id="email" name="email" type="email" required>
        <label for="password">Password</label>
        <input id="password" name="password" type="password" required>
        <button type="submit">Create account</button>
      </form></body></html>`);
  });

  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url };
}

const signUp: Workflow = {
  name: 'sign-up',
  description: 'Sign up for a new account with a fresh email address.',
  expect: ['The account is created and the session is signed in.'],
};

const nobody: Persona[] = [{ name: 'visitor', email: 'visitor@example.test', login: 'none' }];

test('it drives a real sign up form but shared words alone do not prove success', { timeout: 120_000 }, async () => {
  const { server, url } = application();
  const baseURL = await url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  try {
    const results = await run({
      baseURL, artifacts, workflows: [signUp], personas: nobody, attempts: 1,
    });
    assert.equal(results.length, 1);
    const [result] = results;
    assert.equal(result!.outcome.verdict, 'unverified', result!.outcome.detail);
    assert.match(result!.outcome.detail, /add a model key, or put the exact words of the page in quotes/);
    // It found the fields by their labels and pressed the button by its name.
    assert.ok(result!.steps.some((s) => /Fill.*[Ee]mail/.test(s)), result!.steps.join(' | '));
    assert.ok(result!.steps.some((s) => /Press.*[Cc]reate account/.test(s)));
    // Evidence is captured on an unverified run too. A failure can be the
    // one that is hardest to reproduce and nobody knows in advance.
    assert.ok(result!.evidence.screenshot, 'a screenshot is captured');
    assert.ok(result!.evidence.trace, 'a trace is captured');
    // The paths a session hands back are the ones printed to the person who
    // ran it, so they must be the artifacts directory joined in this
    // platform's own separator. On Windows a forward slash glued onto the
    // native directory is a mismatch here; elsewhere the separator is
    // already a slash, and the Windows job is the arm that can say no.
    for (const evidencePath of [result!.evidence.screenshot!, result!.evidence.trace!]) {
      assert.equal(evidencePath, join(artifacts, basename(evidencePath)),
        `evidence path ${evidencePath} is not ${artifacts} joined in the platform separator`);
    }
  } finally {
    server.close();
  }
});

test('an application error is a failure, with steps to reproduce it', { timeout: 120_000 }, async () => {
  const { server, url } = application({ breakIt: true });
  const baseURL = await url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  try {
    const results = await run({
      baseURL, artifacts, workflows: [signUp], personas: nobody, attempts: 1,
    });
    const [result] = results;
    assert.equal(result!.outcome.verdict, 'fail', JSON.stringify(result!.outcome, null, 2));
    assert.ok(result!.outcome.reproduction.length > 0, 'a failure comes with steps to follow');
    assert.match(result!.outcome.reproduction.join('\n'), /Expected:/);
  } finally {
    server.close();
  }
});

// The control plane's own showcase example, reproduced: a page that answers
// every request with a 500 because af init never wrote the migrate key that
// would have created its tables. Three rewrites of the workflow's expectation
// all came back UNVERIFIED against this, quoting the wording as the problem,
// because nothing ever looked at the response the real browser had already
// received. A real navigation through a real Session is what proves the fix
// reaches the actual code path and not just the unit around it.
test('a page that answers every request with a server error FAILS naming the status, not unverified', { timeout: 120_000 }, async () => {
  const { server, url } = application({ serverError: true });
  const baseURL = await url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  try {
    const results = await run({
      baseURL, artifacts, workflows: [signUp], personas: nobody, attempts: 1,
    });
    const [result] = results;
    assert.equal(result!.outcome.verdict, 'fail', JSON.stringify(result!.outcome, null, 2));
    assert.equal(result!.outcome.cause, 'application-error');
    assert.match(result!.outcome.detail, /500/, 'the status has to be in the report, not just af logs');
  } finally {
    server.close();
  }
});

test('a page that cannot be reached is blocked, not failed', { timeout: 120_000 }, async () => {
  // Nothing is listening. That is the runner or the environment, not the
  // application, and reporting it as a failing test would point at the wrong
  // thing entirely.
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  const results = await run({
    baseURL: 'http://127.0.0.1:1', artifacts,
    workflows: [signUp], personas: nobody, attempts: 1,
  });
  assert.equal(results[0]!.outcome.verdict, 'blocked');
  assert.equal(results[0]!.outcome.cause, 'runner-failure');
});

/** A small application with friction planted in it, served over HTTP.
 *
 * Every one of the four things this test asserts is a real page defect that a
 * declared workflow could not report: the workflow would have been written
 * against the route that works, passed, and said nothing about the button on
 * the front page that does nothing.
 */
function shop(): { server: Server; url: Promise<string> } {
  const page = (title: string, body: string) =>
    `<html><head><title>${title}</title></head><body>${body}</body></html>`;

  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    res.writeHead(200, { 'content-type': 'text/html' });
    switch (url.pathname) {
      case '/plans':
        res.end(page('Plans', `<h1>Plans</h1><p>Free and paid.</p>
          <a href="/checkout">Upgrade to paid plan</a>
          <a href="/">Home</a>`));
        return;
      case '/checkout':
        res.end(page('Checkout', `<h1>Checkout</h1>
          <form method="GET" action="/done">
            <label for="email">Email address</label>
            <input id="email" name="email" type="email">
            <label for="card">Card number</label>
            <input id="card" name="card" type="text">
            <button type="submit">Pay now</button>
          </form>`));
        return;
      case '/done':
        res.end(page('Done', `<h1>Done</h1>
          <p>Your workspace is on the paid plan.</p>`));
        return;
      case '/help':
        // A page with nowhere to go from it.
        res.end(page('Help', `<h1>Help</h1><p>Read the manual.</p>`));
        return;
      default:
        res.end(page('Home', `<h1>Home</h1><p>Welcome.</p>
          <button type="button">Upgrade plan</button>
          <a href="/plans">Plans</a>
          <a href="/help">Help</a>
          <a href="/settings"><img src="data:image/gif;base64,R0lGODlhAQABAAAAACw="></a>`));
        return;
    }
  });

  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url };
}

const upgrade: Goal = {
  name: 'upgrade',
  goal: 'Upgrade the workspace to the paid plan.',
  seed: 'browser-replay',
  maxSteps: 20,
};

test('it explores a real application, finds friction, and replays from the seed',
  { timeout: 240_000 }, async () => {
  const { server, url } = shop();
  const baseURL = await url;
  try {
    const first = await explore({
      baseURL,
      artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
      goals: [upgrade], personas: nobody,
    });
    const [run1] = first;
    assert.ok(run1, 'one goal produces one exploration');

    // An exploration never counts against the change. Nobody declared what
    // this application should do on the pages it wandered onto.
    assert.equal(run1.outcome.verdict, 'pass', JSON.stringify(run1.outcome, null, 2));
    assert.equal(run1.outcome.cause, 'explored');
    assert.equal(exitCodeFor([run1.outcome]), 0);

    // It found its way to the paid plan through the route that works.
    assert.equal(run1.reached, true, run1.steps.join(' | '));

    // The button on the front page that does nothing, named and located.
    const inert = run1.findings.find((f) => f.kind === 'no_effect');
    assert.ok(inert, `no no_effect finding in ${run1.findings.map((f) => f.kind).join(', ')}`);
    assert.equal(inert.control, 'Upgrade plan');
    assert.equal(inert.url, '/');

    // The link whose only content is an image with no alt text.
    const nameless = run1.findings.find((f) => f.kind === 'unnamed_control');
    assert.ok(nameless, 'the unlabelled link was not reported');
    assert.match(nameless.detail, /no accessible name/);

    // Evidence, the same as a declared workflow gets.
    assert.ok(run1.evidence.trace, 'a trace is captured');
    assert.ok(run1.evidence.screenshot, 'a screenshot is captured');
    assert.match(run1.outcome.reproduction.join('\n'), /--seed browser-replay/);

    // And the whole path replays. This is the claim that matters: a finding
    // arrives with a seed that reproduces the session it came from, rather
    // than with a trace of a browser that no longer exists.
    const second = await explore({
      baseURL,
      artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
      goals: [upgrade], personas: nobody,
    });
    const [run2] = second;
    assert.deepEqual(run2!.journey, run1.journey);
    assert.deepEqual(run2!.findings, run1.findings);
    assert.deepEqual(run2!.visited, run1.visited);
  } finally {
    server.close();
  }
});

test('an exploration that cannot reach the application is blocked, not passed',
  { timeout: 120_000 }, async () => {
  // The same rule the declared runner follows. A run that explored nothing
  // must never read as a run that found nothing.
  const results = await explore({
    baseURL: 'http://127.0.0.1:1',
    artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
    goals: [upgrade], personas: nobody,
  });
  assert.equal(results[0]!.outcome.verdict, 'blocked');
  assert.equal(results[0]!.findings.length, 0);
  assert.equal(results[0]!.missing.length, 1);
  assert.match(results[0]!.missing[0]!, /Nothing was explored/);
});

/** An application shaped like this repository's own control plane console.
 *
 * Every detail below is one that was live when six Dogfood workflows came back
 * blocked, and each one on its own is enough to block all six:
 *
 *   - there is no /login. The console is a static export with a file per
 *     route, and every unknown path answers with its 404 page.
 *   - the email field's label carries its own hint text, so its accessible
 *     name is not "Email address" but "Email address We send a link that signs
 *     you in. No password."
 *   - the button says "Send a sign-in link".
 *
 * A fixture with a tidy `<label for>` and a button reading "Send link" passes
 * against a runner that cannot drive any real application, which is what the
 * fixture above this one was doing.
 */
function protectedConsole(): { server: Server; url: Promise<string>; sent: () => boolean } {
  let linked = false;
  // Whether the application has sent the sign-in mail yet.
  //
  // A captured inbox holds nothing until something sends something, and the
  // fake here used to hand the message over on every read, including the reads
  // that happen before the button is pressed. That is not an inbox, it is the
  // answer left on the table, and it is the one shape that hides the defect
  // this fixture's own comment is about: a magic link is single use, so a
  // second attempt that matches the first attempt's message follows a token
  // already spent.
  let sent = false;
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    const html = (code: number, body: string) => {
      res.writeHead(code, { 'content-type': 'text/html' });
      res.end(`<html><body>${body}</body></html>`);
    };
    if (req.method === 'POST' && url.pathname === '/auth/email') {
      sent = true;
      return html(200, '<h1>Check your mail</h1><p>A sign-in link is on its way.</p>');
    }
    if (url.pathname === '/auth/link') {
      linked = true;
      return html(200, '<h1>Environments</h1><p>Repository</p><a href="/logout">Sign out</a>');
    }
    if (url.pathname !== '/environments') {
      return html(404, '<h1>That page is not here</h1><p>The address does not match anything.</p>');
    }
    if (linked) {
      return html(200, '<h1>Environments</h1><p>Repository</p><a href="/logout">Sign out</a>');
    }
    return html(200, `<h1>Sign in</h1>
      <form method="POST" action="/auth/email">
        <label><span>Email address</span>
          <input name="email" type="email" required>
          <span>We send a link that signs you in. No password.</span>
        </label>
        <button type="submit">Send a sign-in link</button>
      </form>`);
  });
  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url, sent: () => sent };
}

test('it signs in where the form actually is, not where /login would be', { timeout: 120_000 }, async () => {
  const { server, url, sent } = protectedConsole();
  const baseURL = await url;
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  try {
    const results = await run({
      baseURL, artifacts, attempts: 1,
      workflows: [{
        name: 'sign-in-with-a-link',
        description: 'Ask for a sign-in link, follow it, and land signed in.',
        startPath: '/environments',
        expect: ['Repository'],
      }],
      personas: [{ name: 'owner', email: 'owner@example.test', login: 'magic_link' }],
      inbox: {
        async list() {
          if (!sent()) return [];
          return [{
            seq: 1, at: new Date().toISOString(), provider: 'resend', kind: 'email',
            to: ['owner@example.test'], subject: 'Your sign-in link',
            text: `Sign in: ${baseURL}/auth/link`,
            links: [`${baseURL}/auth/link`], link: `${baseURL}/auth/link`,
          }];
        },
      },
    });
    const [result] = results;
    assert.equal(result!.outcome.verdict, 'pass', JSON.stringify(result!.outcome, null, 2));
    assert.ok(
      result!.steps.some((s) => /Sign in as owner: Signed in/.test(s)),
      result!.steps.join(' | '),
    );
  } finally {
    server.close();
  }
});

test('no sign-in form anywhere is blocked, and says which paths it tried', { timeout: 120_000 }, async () => {
  // Every path answers with the 404 page, which is what /login did. The point
  // of the assertion is the message: `locator.fill: Timeout 10000ms exceeded`
  // names the regex the runner used and nothing a reader can act on.
  const server = createServer((_req, res) => {
    res.writeHead(404, { 'content-type': 'text/html' });
    res.end('<html><body><h1>That page is not here</h1></body></html>');
  });
  const baseURL = await new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
  try {
    const results = await run({
      baseURL, artifacts, attempts: 1,
      workflows: [{
        name: 'sign-in-with-a-link',
        description: 'Ask for a sign-in link.',
        startPath: '/environments',
        expect: ['Repository'],
      }],
      personas: [{ name: 'owner', email: 'owner@example.test', login: 'magic_link' }],
      inbox: { async list() { return []; } },
    });
    const [result] = results;
    assert.equal(result!.outcome.verdict, 'blocked', JSON.stringify(result!.outcome, null, 2));
    const said = result!.steps.join(' | ');
    assert.match(said, /No sign-in form was found for owner/);
    assert.match(said, /\/environments/);
    assert.match(said, /\/login/);
  } finally {
    server.close();
  }
});

test('the snapshot reads rendered text, never markup', async () => {
  // The documented promise is that the model sees the accessibility snapshot
  // and never the page's raw HTML, and it is a promise people decide to trust
  // this product on. The prompt is checked in model.test.ts; this checks the
  // one line upstream of it, because a snapshot that captured markup would
  // keep every assertion there passing and break the claim anyway.
  //
  // Structural rather than behavioural, deliberately. What is being guarded is
  // that a specific call is not reached for, and there is no page that could
  // demonstrate its absence.
  const source = await readFile(new URL('../src/browser.ts', import.meta.url), 'utf8');
  assert.match(source, /locator\('body'\)\.innerText\(\)/,
    'the snapshot no longer reads rendered text');
  for (const forbidden of ['innerHTML', 'outerHTML', '.content()', 'documentElement.outerHTML']) {
    assert.ok(!source.includes(forbidden),
      `browser.ts reads ${forbidden}, so the page's markup can reach the model`);
  }
});

test('the snapshot never offers a control nobody could press', { timeout: 120_000 }, async () => {
  // The console's mobile menu button, which a desktop layout hides with
  // display: none. It was offered to the planner at desktop width, pressing it
  // could never work, and the click timed out and ended two of this
  // repository's own explorations as blocked with nothing explored.
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><head><title>Members</title></head><body>
      <header style="display: none">
        <button type="button" aria-label="Open the menu">&#9776;</button>
      </header>
      <h1>Members</h1>
      <form id="profile"><input type="hidden" name="id"><label>Email<input name="early"></label></form>
      <form id="123456789" novalidate><label>Email<input name="chosen"></label><button>Apply</button></form>
      <form><div role="checkbox" aria-label="Agree" aria-checked="false"
          onclick="this.setAttribute('aria-checked','true'); document.title=this.innerText">First</div></form>
      <form><input type="checkbox" aria-hidden="true" aria-label="Agree">
        <div role="checkbox" aria-label="Agree" aria-checked="false"
          onclick="this.setAttribute('aria-checked','true'); document.title=this.innerText">Second</div></form>
      <button form="absent">Unbound</button>
      <form><button>Submit invitation</button></form>
      <a href="/invitations">Invitations</a>
    </body></html>`);
  });
  const baseURL = await new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-hidden-')) });
  try {
    await session.page().goto(`${baseURL}/`);
    const seen = await session.snapshot();
    assert.deepEqual(seen.submits, ['Apply', 'Submit invitation']);
    assert.equal(seen.formOwners?.[0], (await import('node:crypto')).createHash('sha256').update('id:profile').digest('hex'));
    assert.equal(seen.submitForms?.Apply?.skipsValidation, true);
    assert.equal(seen.submitForms?.Apply?.owner, (await import('node:crypto')).createHash('sha256').update('index:1').digest('hex'));
    await session.page().check(/^Agree$/, 3);
    assert.equal((await session.snapshot()).title, 'Second');
    await session.page().fill(/^Email$/, 'a@example.test', 1);
    const after = await session.snapshot();
    assert.deepEqual(after.fields.filter(field => field.name === 'Email').map(field => field.filled), [false, true]);
    // Both halves, so a snapshot that offered nothing at all cannot pass.
    assert.ok(seen.controls.includes('Invitations'), `the visible link is missing from ${seen.controls.join(', ')}`);
    assert.ok(!seen.controls.includes('Open the menu'),
      `a control hidden with display: none was offered: ${seen.controls.join(', ')}`);
  } finally {
    await session.close('hidden-control').catch(() => undefined);
    server.close();
  }
});

test('a press that starts a navigation which never finishes does not end the run', { timeout: 120_000 }, async () => {
  // Continue with GitHub, inside an environment that never lets github.com
  // answer. The click landed, Playwright then waited for the navigation it
  // started, the navigation never committed, and the ten second timeout threw
  // out of the press and ended a whole exploration as blocked with nothing
  // explored. Modelled by a host that accepts the connection and never replies.
  const silent = createNetServer((socket) => { socket.on('error', () => undefined); });
  const silentPort = await new Promise<number>((resolve) => {
    silent.listen(0, '127.0.0.1', () => {
      const addr = silent.address();
      resolve(typeof addr === 'object' && addr ? addr.port : 0);
    });
  });
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><head><title>Sign in</title></head><body>
      <h1>Sign in</h1>
      <a href="http://127.0.0.1:${silentPort}/login/oauth/authorize">Continue with GitHub</a>
      <a href="/email">Send a sign-in link</a>
    </body></html>`);
  });
  const baseURL = await new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-nowhere-')) });
  try {
    const page = session.page();
    await page.goto(`${baseURL}/`);
    await page.click(/^Continue with GitHub$/);
    // The press returned, and the page it left is still one the agent can
    // read and act on, which is what lets an exploration record it and move on.
    const seen = await session.snapshot();
    assert.ok(seen.controls.includes('Send a sign-in link'),
      `after the press the page offered: ${seen.controls.join(', ')}`);
  } finally {
    await session.close('nowhere').catch(() => undefined);
    server.close();
    silent.close();
  }
});

/** A form shaped like this repository's own careers form, served over HTTP.
 *
 * THE FAILURE THIS EXISTS FOR. Somebody filled in the careers form on
 * antifailure.dev and read "Could not reach the server." The obvious question
 * was why the agents had not found it, and the obvious answer was that they had
 * been pointed at an environment built from one commit, where the site and the
 * control plane necessarily agree. That answer was true and it was not the
 * whole of it. Pointed straight at the deployed site, the agent could not have
 * found it either, for four separate reasons, and every one of them is a
 * property of this form's SHAPE rather than of the target:
 *
 *  1. The required acknowledgment is a checkbox. A checkbox carries value="on"
 *     whether or not it is ticked, so the snapshot reported it as already
 *     filled and the planner skipped it.
 *  2. The role is a radio group, filled for the same wrong reason.
 *  3. "What have you built" is required and matches no known field shape, so it
 *     was left empty and the browser refused to submit the form at all.
 *  4. The button says "Send application", which is on no list of words that
 *     move a workflow forward, so nothing pressed it.
 *
 *  And after all four, the sentence the broken page shows was on no list of
 *  failure signals, so the run came back UNVERIFIED and exited zero.
 *
 * `reachable: false` is the deployed control plane refusing the request, which
 * is what a 404 from a version behind and a 403 from an unconfigured hostname
 * both look like from inside the page: the fetch rejects and the form shows its
 * own sentence.
 */
function careersForm(options: {
  readonly reachable: boolean;
  /** How long the control plane takes to answer. See the slow test below. */
  readonly answerAfterMs?: number;
}): {
  server: Server; url: Promise<string>; received: Record<string, unknown>[];
} {
  const received: Record<string, unknown>[] = [];
  const server = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (req.method === 'POST' && url.pathname === '/v1/applications') {
      if (!options.reachable) {
        // No CORS header and a refusal, which is what the browser turns into a
        // rejected fetch and the page turns into its banner. Modelled here as
        // a plain refusal because this server is same origin: what the test
        // needs is the page's failure branch, and the page takes it on any
        // response it cannot confirm.
        res.writeHead(404, { 'content-type': 'application/json' });
        res.end('{}');
        return;
      }
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => {
        received.push(JSON.parse(body || '{}') as Record<string, unknown>);
        setTimeout(() => {
          res.writeHead(201, { 'content-type': 'application/json' });
          res.end(JSON.stringify({ id: 'written-down', recorded: true }));
        }, options.answerAfterMs ?? 0);
      });
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><body>
      <a href="/signin">Sign in</a>
      <h1>Careers</h1>
      <form id="apply">
        <fieldset>
          <legend>Which role</legend>
          <label for="r1"><input id="r1" type="radio" name="role" value="founding_engineer" required> Founding engineer</label>
          <label for="r2"><input id="r2" type="radio" name="role" value="founding_growth" required> Founding growth</label>
        </fieldset>
        <label for="n">Your name</label><input id="n" name="name" required>
        <label for="e">Email</label><input id="e" name="email" type="email" required>
        <label for="w">What have you built or grown, and why this role</label>
        <textarea id="w" name="why" required></textarea>
        <div hidden aria-hidden="true">
          <label for="hp">Company</label><input id="hp" name="website" tabindex="-1">
        </div>
        <label for="c"><input id="c" name="compensation" type="checkbox" required> I understand there is no salary for either role currently.</label>
        <button type="submit">Send application</button>
      </form>
      <div id="out"></div>
      <script>
        document.getElementById('apply').addEventListener('submit', async (event) => {
          event.preventDefault();
          const data = new FormData(event.target);
          const values = {
            name: data.get('name'), email: data.get('email'), role: data.get('role'),
            why: data.get('why'), website: data.get('website') || '',
            compensationAcknowledged: data.get('compensation') === 'on',
          };
          let response;
          try {
            response = await fetch('/v1/applications', {
              method: 'POST', headers: { 'content-type': 'application/json' },
              body: JSON.stringify(values),
            });
            if (!response.ok) throw new Error('refused');
            const recorded = await response.json();
            if (recorded.recorded !== true) throw new Error('unconfirmed');
          } catch {
            document.getElementById('out').textContent =
              'Could not reach the server. Check your connection and press it again; nothing you typed is lost.';
            return;
          }
          document.getElementById('apply').remove();
          document.getElementById('out').textContent =
            'It is written down. Your application is in the private queue a person reads, oldest first.';
        });
      </script>
    </body></html>`);
  });
  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url, received };
}

const apply: Workflow = {
  name: 'apply-for-a-founding-role',
  description: 'Apply for a founding role and confirm the application is recorded.',
  startPath: '/careers',
  // Quoted, so the sentence is required on the page character for character.
  // This is what tools/sitesmoke sends, and the unquoted form is satisfied by
  // its own words being scattered about a page of prose.
  expect: ['"It is written down."'],
};

// Collected rather than asserted one at a time, and that is not a style either.
//
// `assert` throws on the first failure, so five assertions after a failing one
// are unreachable and still look alive. Driving a real browser costs eight
// seconds a run, so splitting them into six tests would cost a minute; keeping
// them in one test with a plain `assert` would mean every mutation of any of
// these lines reported the same first failure, and a mutation table built on
// that says nothing about which assertion catches which break.
function problem(into: string[], ok: boolean, said: string) {
  if (!ok) into.push(said);
}

test('it completes a form with a radio, a required acknowledgment and an unfamiliar field',
  { timeout: 120_000 }, async () => {
    const { server, url, received } = careersForm({ reachable: true });
    const baseURL = await url;
    const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
    try {
      const results = await run({
        baseURL, artifacts, workflows: [apply], personas: nobody, attempts: 1,
      });
      const result = results[0]!;
      const sent = (received[0] ?? {}) as Record<string, unknown>;
      const found: string[] = [];
      problem(found, result.outcome.verdict === 'pass',
        `the verdict is ${result.outcome.verdict}, not pass: ${result.outcome.detail}`);
      // The verdict alone would pass on a form that was never sent, because a
      // page that never changed shows no failure signal either. What proves
      // the agent completed it is the application the server received.
      problem(found, received.length === 1,
        `the server received ${received.length} applications, not one`);
      problem(found, sent.role === 'founding_engineer', 'no role was chosen from the radio group');
      problem(found, sent.compensationAcknowledged === true,
        'the required acknowledgment was not ticked');
      problem(found, String(sent.why ?? '').length > 0,
        'the required field nothing recognises was left empty');
      problem(found, sent.website === '', 'the agent filled the hidden honeypot field');
      problem(found, String(sent.email ?? '').includes('@'), 'no email address was typed');
      assert.deepEqual(found, [], `${found.join('\n')}\nsteps:\n${result.steps.join('\n')}`);
    } finally {
      server.close();
    }
  });

test('a form that cannot reach its server FAILS, and the report does not copy the page',
  { timeout: 120_000 }, async () => {
    // The whole point of this one is the verdict. Before the failure signals
    // learned this sentence it came back UNVERIFIED, which exits zero, so a
    // careers form that could not reach its control plane produced a green run
    // with a sad line in a log.
    const { server, url, received } = careersForm({ reachable: false });
    const baseURL = await url;
    const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
    try {
      const results = await run({
        baseURL, artifacts, workflows: [apply], personas: nobody, attempts: 1,
      });
      const result = results[0]!;
      const found: string[] = [];
      problem(found, result.outcome.verdict === 'fail',
        `the verdict is ${result.outcome.verdict}, not fail`);
      problem(found, result.outcome.cause === 'expectation-not-met',
        `the cause is ${result.outcome.cause}, not expectation-not-met`);
      problem(found, result.outcome.detail.includes('The page shows an error') && !/Could not reach the server/.test(result.outcome.detail),
        'report must name the error without quoting the page');
      problem(found, exitCodeFor([result.outcome]) === 8,
        `the run exits ${exitCodeFor([result.outcome])}, not 8`);
      problem(found, received.length === 0, 'a refused server still recorded something');
      assert.deepEqual(found, [],
        `${found.join('\n')}\ndetail: ${result.outcome.detail}\nsteps:\n${result.steps.join('\n')}`);
    } finally {
      server.close();
    }
  });

test('a control plane that takes its time does not make the agent walk away',
  { timeout: 120_000 }, async () => {
    // THE FAILURE, and it is the one that turned a working production origin
    // red about one run in ten. A press returns the instant the click lands,
    // and this form disables its own fieldset for exactly as long as the
    // request takes. So the snapshot read a page with no fields and a button
    // labelled "Recording it", decided nothing there moved the workflow
    // forward, and followed the "Sign in" link in the header instead. The
    // agent had filled in a form and then navigated away from it, and the
    // run reported a careers page that offered nothing.
    //
    // `networkidle` cannot see this: it asks whether the CURRENT DOCUMENT has
    // already reached that state, and a client rendered page reached it
    // seconds ago and stays there. Nor can waiting for the rendered text to
    // stop changing, because the text is perfectly stable for the whole time
    // the page is at its least readable. What settles it is the request
    // itself, which is what the session now counts.
    //
    // A second and a half, which is slower than the deployed control plane on
    // a good day and well inside what it does on a bad one.
    const { server, url, received } = careersForm({ reachable: true, answerAfterMs: 1_500 });
    const baseURL = await url;
    const artifacts = mkdtempSync(join(tmpdir(), 'af-runner-'));
    try {
      const results = await run({
        baseURL, artifacts, workflows: [apply], personas: nobody, attempts: 1,
      });
      const result = results[0]!;
      const found: string[] = [];
      problem(found, result.outcome.verdict === 'pass',
        `the verdict is ${result.outcome.verdict}, not pass: ${result.outcome.detail}`);
      problem(found, received.length === 1,
        `the server received ${received.length} applications, not one`);
      problem(found, !result.steps.some((s) => /Press Sign in/.test(s)),
        'the agent left the form it had filled in and followed the header link');
      assert.deepEqual(found, [], `${found.join('\n')}\nsteps:\n${result.steps.join('\n')}`);
    } finally {
      server.close();
    }
  });

/** An application that reports, as the name of its only control, what the
 *  browser that opened it looks like: touch or a mouse, the window's width,
 *  and whether the user agent is a phone's. The heading is the path, so the
 *  page an exploration started on is readable from the page it stood on.
 *
 *  It says so through a control rather than through text because a control's
 *  name is what an exploration's journey records, which makes the device a
 *  fact in the result rather than something a test has to scrape. */
function deviceReporter(): { server: Server; url: Promise<string> } {
  const server = createServer((req, res) => {
    const path = new URL(req.url ?? '/', 'http://localhost').pathname;
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<!doctype html><html><head>
      <meta name="viewport" content="width=device-width, initial-scale=1">
      <title>${path}</title></head><body><h1>${path}</h1>
      <button type="button" id="report">Report</button>
      <script>
        document.getElementById('report').textContent = [
          'Report',
          navigator.maxTouchPoints > 0 ? 'touch' : 'mouse',
          String(window.innerWidth),
          /Mobile/.test(navigator.userAgent) ? 'phone' : 'desktop',
        ].join(' ');
      </script></body></html>`);
  });
  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url };
}

const twoPersonas: Persona[] = [
  { name: 'owner', email: 'owner@example.test', login: 'none' },
  { name: 'viewer', email: 'viewer@example.test', login: 'none' },
];

const invoices: Goal = {
  name: 'invoices',
  goal: 'Download the latest invoice.',
  seed: 'invoices',
  maxSteps: 1,
};

test('an exploration pointed at a persona, a page and a phone is run exactly that way',
  { timeout: 120_000 }, async () => {
  const { server, url } = deviceReporter();
  const baseURL = await url;
  try {
    const [x] = await explore({
      baseURL,
      artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
      goals: [{
        ...invoices,
        persona: 'viewer',
        startPath: '/settings/billing',
        viewport: { name: 'phone', width: 390, height: 844, mobile: true },
        steered: '--persona viewer --start /settings/billing --viewport phone',
      }],
      personas: twoPersonas,
    });
    assert.equal(x!.outcome.cause, 'explored', JSON.stringify(x!.outcome, null, 2));

    // The persona: the second one declared, not the first the runner falls
    // back to.
    assert.equal(x!.persona, 'viewer');
    assert.ok(x!.steps.some((s) => /^Sign in as viewer/.test(s)), x!.steps.join(' | '));

    // The page: the browser stood on it first, not on the front page.
    assert.equal(x!.startPath, '/settings/billing');
    assert.equal(x!.visited[0], '/settings/billing');

    // The phone, as the page itself saw it: a touch screen, 390 wide, and a
    // phone's user agent. A window resized to 390 alone would say mouse and
    // desktop, which is the half of a phone a size cannot give.
    const click = x!.journey.find((m) => m.kind === 'click');
    assert.equal(click?.kind === 'click' ? click.control : '', 'Report touch 390 phone');
    assert.deepEqual(x!.viewport, { name: 'phone', width: 390, height: 844, mobile: true });

    // And the replay line points the same way.
    assert.match(x!.outcome.reproduction.join('\n'), /--seed invoices --persona viewer --start \/settings\/billing --viewport phone/);
  } finally {
    server.close();
  }
});

test('the same exploration unsteered runs as the first persona, from the front page, in the default window',
  { timeout: 120_000 }, async () => {
  // The control for the test above. Without it, a runner that ignored every
  // steering field and happened to open a phone would pass that test too.
  const { server, url } = deviceReporter();
  const baseURL = await url;
  try {
    const [x] = await explore({
      baseURL,
      artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
      goals: [invoices],
      personas: twoPersonas,
    });
    assert.equal(x!.outcome.cause, 'explored', JSON.stringify(x!.outcome, null, 2));
    assert.equal(x!.persona, 'owner');
    assert.equal(x!.startPath, '/');
    assert.equal(x!.visited[0], '/');
    const click = x!.journey.find((m) => m.kind === 'click');
    assert.equal(click?.kind === 'click' ? click.control : '', 'Report mouse 1280 desktop');
    assert.deepEqual(x!.viewport, { name: '', width: 1280, height: 800, mobile: false });
    assert.doesNotMatch(x!.outcome.reproduction.join('\n'), /--viewport|--persona|--start/);
  } finally {
    server.close();
  }
});

test('a viewport that is not a size is refused rather than explored on a desktop',
  { timeout: 120_000 }, async () => {
  const [x] = await explore({
    baseURL: 'http://127.0.0.1:1',
    artifacts: mkdtempSync(join(tmpdir(), 'af-explore-')),
    goals: [{ ...invoices, viewport: { name: 'phone', width: 0, height: 844, mobile: true } }],
    personas: nobody,
  });
  assert.equal(x!.outcome.verdict, 'blocked');
  assert.equal(x!.outcome.cause, 'runner-failure');
  assert.match(x!.missing[0]!, /not a size this runner can open/);
  assert.equal(x!.journey.length, 0, 'nothing was explored in a window nobody asked for');
});

test('on a phone the snapshot offers what the phone layout shows, and not what it hides',
  { timeout: 120_000 }, async () => {
  // The same defect as the test above, from the other side. A layout hides its
  // navigation below a breakpoint and shows a menu button instead, and an
  // exploration pointed at a phone must be offered the phone's controls. If it
  // were offered the desktop navigation it would press a link nobody on a phone
  // can see, and a steered viewport would be reporting the desktop's friction.
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<!doctype html><html><head>
      <meta name="viewport" content="width=device-width, initial-scale=1">
      <title>Plans</title>
      <style>
        .phone { display: none }
        @media (max-width: 600px) { .phone { display: inline } .desktop { display: none } }
      </style></head><body>
      <nav class="desktop"><a href="/pricing">Pricing</a></nav>
      <button class="phone" type="button" aria-label="Open the menu">&#9776;</button>
      <h1>Plans</h1>
      <a href="/invoices">Invoices</a>
    </body></html>`);
  });
  const baseURL = await new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  const offered = async (options: { viewport?: { width: number; height: number }; mobile?: boolean }) => {
    const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-breakpoint-')), ...options });
    try {
      await session.page().goto(`${baseURL}/`);
      return (await session.snapshot()).controls;
    } finally {
      await session.close('breakpoint').catch(() => undefined);
    }
  };
  try {
    const phone = await offered({ viewport: { width: 390, height: 844 }, mobile: true });
    assert.ok(phone.includes('Invoices'), `the always visible link is missing on a phone: ${phone.join(', ')}`);
    assert.ok(phone.includes('Open the menu'), `the phone's menu button was not offered: ${phone.join(', ')}`);
    assert.ok(!phone.includes('Pricing'), `navigation the phone layout hides was offered: ${phone.join(', ')}`);

    // The control: the same page in the default window is the desktop layout.
    const desktop = await offered({});
    assert.ok(desktop.includes('Pricing'), `the desktop navigation is missing: ${desktop.join(', ')}`);
    assert.ok(!desktop.includes('Open the menu'), `the phone's menu button was offered on a desktop: ${desktop.join(', ')}`);
  } finally {
    server.close();
  }
});

/** An application whose every page says the account exists, after a delay.
 *
 *  The delay is the whole subject. Held with a timer rather than a busy page,
 *  so the browser is genuinely waiting on the network the way it waits on a
 *  slow deploy, and closeAllConnections ends the wait when a test is done. */
function slowWelcome(delayMs: number): { server: Server; url: Promise<string> } {
  const server = createServer((_req, res) => {
    const reply = () => {
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(`<html><body><h1>Welcome</h1>
        <p>Your account is created and you are signed in.</p></body></html>`);
    };
    if (delayMs > 0) setTimeout(reply, delayMs); else reply();
  });
  const url = new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  return { server, url };
}

test('a workflow slower than its declared time budget is blocked, names the budget, and is not retried',
  { timeout: 120_000 }, async () => {
  // Before this, budget.duration reached nothing and a page that never
  // answered held a workflow for the browser's own thirty second timeout on
  // every attempt, then judged whatever was on the screen.
  //
  // The page answers after twenty seconds, so a run that waited for it takes
  // longer than that. It was eight, and starting and closing a browser on a slow
  // hosted Windows machine used up the difference: the budget had stopped the
  // workflow, for the right reason, and the stopwatch read 8368 ms.
  const { server, url } = slowWelcome(20_000);
  const baseURL = await url;
  try {
    const started = Date.now();
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-budget-')), attempts: 2,
      workflows: [{ ...signUp, name: 'slow-welcome', maxMs: 2_000 }],
      personas: nobody,
    });
    const elapsed = Date.now() - started;
    assert.equal(result!.outcome.verdict, 'blocked', JSON.stringify(result!.outcome, null, 2));
    assert.equal(result!.outcome.cause, 'budget-exhausted');
    assert.match(result!.outcome.detail, /time budget of 2s/);
    assert.equal(result!.outcome.attempts.length, 1, 'a second attempt started after the budget was spent');
    assert.ok(elapsed < 20_000, `the budget did not cap the workflow: it ran for ${elapsed} ms`);
  } finally {
    server.closeAllConnections();
    server.close();
  }
});

test('a workflow inside its declared time budget passes as it always did', { timeout: 120_000 }, async () => {
  // The control for the test above: the same page answered at once, under a
  // budget it fits, is a pass rather than a workflow the cap interrupted.
  const { server, url } = slowWelcome(0);
  const baseURL = await url;
  try {
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-budget-')), attempts: 1,
      workflows: [{ ...signUp, name: 'quick-welcome', expect: ['Your account is created and you are signed in.'], maxMs: 20_000 }],
      personas: nobody,
    });
    assert.equal(result!.outcome.verdict, 'pass', JSON.stringify(result!.outcome, null, 2));
  } finally {
    server.close();
  }
});

/** A planner that opens the same page forever, so the only thing that can end
 *  an attempt is the step budget, and every step is one countable line. */
function reopening(url: string): Planner {
  return { next: async () => ({ kind: 'goto', url, why: 'again' }) };
}

/** firstFailsThenStalls sends the first attempt back to the page that fails and
 *  the retry to the one that never answers.
 *
 * It counts ATTEMPTS, off the transcript it is handed: `history` is declared
 * inside attemptOnce, so it is empty on the first decision of every attempt and
 * only then. Counting its own calls instead would have been correct at a step
 * budget of one and silently wrong at two, where the first attempt would reach
 * the stalling page itself and burn the whole budget. Measured, rather than
 * reasoned about: at maxSteps 2 that is exactly what happens, one attempt,
 * budget-exhausted at 12.0s. A test whose correctness depends on a number
 * declared somewhere else is the shape this whole change exists to remove, so
 * it does not depend on one.
 */
function firstFailsThenStalls(baseURL: string): Planner {
  let attempt = 0;
  return {
    next: async (_workflow, _snapshot, history) => {
      if (history.length === 0) attempt++;
      const first = attempt === 1;
      return {
        kind: 'goto',
        url: first ? `${baseURL}/` : `${baseURL}/slow`,
        why: first ? 'again, at the page that fails' : 'again, at the page that never answers',
      };
    },
  };
}

/** runSteps drives a workflow with a declared step budget through the planner
 *  above and returns the result and how many steps it actually took. */
async function runSteps(
  page: string, maxSteps: number, attempts = 1,
): Promise<{ result: WorkflowResult; taken: number }> {
  const { server, url } = slowWelcome(0);
  const baseURL = await url;
  try {
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-steps-')), attempts,
      workflows: [{
        name: 'steps', description: 'Reopen the page until the budget ends.',
        expect: [page], maxSteps,
      }],
      personas: nobody,
      planner: reopening(`${baseURL}/`),
    });
    return { result: result!, taken: result!.steps.filter((s) => s.endsWith(': again')).length };
  } finally {
    server.close();
  }
}

test('a declared step budget of 5 stops at 5, not at the runner\'s own 40', { timeout: 120_000 }, async () => {
  const { result, taken } = await runSteps('The invoice was downloaded.', 5);
  assert.equal(taken, 5, result.steps.join(' | '));
  // Running out of steps with an expectation missing is not a pass and not a
  // plain failure: nothing contradicted the expectation, the budget ran out.
  assert.equal(result.outcome.verdict, 'blocked', JSON.stringify(result.outcome, null, 2));
  assert.equal(result.outcome.cause, 'budget-exhausted');
  assert.match(result.outcome.detail, /^Stopped at its budget of 5 steps: the page it reached does not show what was expected\./);
});

test('a declared step budget of 60 is not silently capped at the runner\'s 40', { timeout: 240_000 }, async () => {
  const { result, taken } = await runSteps('The invoice was downloaded.', 60);
  assert.equal(taken, 60, `the workflow took ${taken} steps`);
  assert.match(result.outcome.detail, /budget of 60 steps/);
});

test('a workflow that uses every step and shows everything it expected passes', { timeout: 120_000 }, async () => {
  // The page says the account exists on every visit, so when the steps run out
  // the workflow did reach what it was asked to reach, and it passed.
  const shared = await runSteps('The account is created and the session is signed in.', 2);
  assert.equal(shared.result.outcome.cause, 'budget-exhausted');
  const { result, taken } = await runSteps('Your account is created and you are signed in.', 2);
  assert.ok(taken <= 2, result.steps.join(' | '));
  assert.equal(result.outcome.verdict, 'pass', JSON.stringify(result.outcome, null, 2));
});

/** browsersBelow is every Chromium process descended from pid. */
function browsersBelow(pid: number): number[] {
  if (process.platform === 'win32') return windowsBrowsersBelow(pid);
  let children: number[] = [];
  try {
    children = execFileSync('pgrep', ['-P', String(pid)], { encoding: 'utf8' })
      .split('\n').map((l) => Number(l.trim())).filter((n) => n > 0);
  } catch {
    // pgrep exits 1 when there are none.
  }
  return children.flatMap((c) => {
    let command = '';
    try { command = execFileSync('ps', ['-o', 'command=', '-p', String(c)], { encoding: 'utf8' }); } catch { /* gone */ }
    return [...(/chrom/i.test(command) ? [c] : []), ...browsersBelow(c)];
  });
}

/** windowsBrowsersBelow is browsersBelow where there is no pgrep and no ps.
 *
 *  Before it, the same function ran on Windows, pgrep was not found, the catch
 *  read that as "no children", and every assertion that no browser was left
 *  running passed on the required Windows check without having looked. This
 *  reads the whole process table once and walks it from pid, and a table it
 *  could not read throws rather than answering that nothing is running. */
function windowsBrowsersBelow(pid: number): number[] {
  const table = execFileSync('powershell', [
    '-NoProfile', '-Command',
    'Get-CimInstance Win32_Process | ForEach-Object { "$($_.ProcessId) $($_.ParentProcessId) $($_.Name)" }',
  ], { encoding: 'utf8' });
  const rows = table.split(/\r?\n/).map((l) => l.trim().split(' '))
    .filter((r) => r.length >= 3)
    .map(([id, parent, ...name]) => ({ id: Number(id), parent: Number(parent), name: name.join(' ') }));
  if (rows.length === 0) throw new Error('the Windows process table came back empty');
  const below: number[] = [];
  // Windows reuses process ids, so a row's parent id can name an unrelated
  // process that later took the id and is now that row's own descendant. The
  // table then holds a cycle, and an unguarded walk recursed until the stack
  // ran out, failing four tests with a RangeError that had nothing to do with
  // a leaked browser. Each process is visited once.
  const seen = new Set<number>([pid]);
  const walk = (p: number) => {
    for (const r of rows) {
      if (r.parent !== p || seen.has(r.id)) continue;
      seen.add(r.id);
      if (/chrom/i.test(r.name)) below.push(r.id);
      walk(r.id);
    }
  };
  walk(pid);
  return below;
}

/** browsersLeftBelow is browsersBelow once the browsers below pid have had
 *  thirty seconds to go, measured on the clock.
 *
 *  Five were too few. On 2026-12-29 a busy Windows machine took longer to end
 *  closed browsers (run 52579251884): all five processes that one test called
 *  a leak were gone when the next test looked. A browser that nobody closes is
 *  still there after thirty.
 *
 *  It was fifty polls a tenth of a second apart, which is five seconds only
 *  where a poll costs nothing. On Windows each poll starts PowerShell to read
 *  the process table, measured at 0.4 s apiece on an idle Windows Server VM,
 *  so the same loop gave a browser twenty five seconds or more, longer still
 *  on a loaded runner, and a leak could spend a test's whole timeout here and
 *  be reported as "timed out" instead of by the assertion that names it. */
async function browsersLeftBelow(pid: number, withinMs = 30_000): Promise<number[]> {
  const until = Date.now() + withinMs;
  let left = browsersBelow(pid);
  while (left.length > 0 && Date.now() < until) {
    await new Promise((resolve) => setTimeout(resolve, 100));
    left = browsersBelow(pid);
  }
  return left;
}

test('a budget spent while the browser is still starting leaves no browser running', { timeout: 120_000 }, async () => {
  // The attempt is raced against the time budget, and the race can end while
  // Chromium is still launching. The launch finished after the race with
  // nothing left to close the browser it produced, so a workflow stopped at
  // its budget left a browser and its video recorder running for the rest of
  // the run. Checked in this process rather than through main.ts, because
  // main.ts exits, and Playwright closes its browsers when the process exits,
  // which hides the leak from anything that only watches the process end.
  const { server, url } = slowWelcome(8_000);
  const baseURL = await url;
  try {
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-late-launch-')), attempts: 1,
      workflows: [{ ...signUp, name: 'late-launch', maxMs: 50 }],
      personas: nobody,
    });
    assert.equal(result!.outcome.cause, 'budget-exhausted', JSON.stringify(result!.outcome, null, 2));
    const left = await browsersLeftBelow(process.pid);
    assert.deepEqual(left, [], 'a browser launched for a workflow its budget stopped is still running');
  } finally {
    server.closeAllConnections();
    server.close();
  }
});

test('an open stopped while the browser is starting returns no session and leaves no browser', { timeout: 120_000 }, async () => {
  // The launch is only the first process an open starts: the context, the
  // trace and the first page follow it, and the first page starts a renderer.
  // A workflow whose budget ran out during any of them waited for all of them
  // and then closed the result, so a two second budget came back after twelve
  // on a Windows machine starting its first browser. Stopped, the open has to
  // fail rather than finish, whatever the host's speed.
  const stop = new AbortController();
  const opening = Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-stop-open-')), stop: stop.signal });
  stop.abort();
  const outcome = await opening.then(
    async (session) => { await session.close('stopped-open'); return 'a session'; },
    () => 'refused',
  );
  assert.equal(outcome, 'refused', 'an open stopped while starting still produced a session');
  const left = await browsersLeftBelow(process.pid);
  assert.deepEqual(left, [], 'a browser stopped while starting is still running');
});

test('an open stopped after the launch, while the page is being made, returns no session', { timeout: 120_000 }, async () => {
  // The stop has to reach an open that is past the launch, because that is
  // where the rest of the time goes: the context, the trace and the first page
  // each start or wait on a process. Here the stop lands exactly as the context
  // is being created, by wrapping the browser the real launch returns, so the
  // test does not depend on how fast this host starts anything.
  const stop = new AbortController();
  const launch = chromium.launch.bind(chromium);
  chromium.launch = (async (options?: Parameters<typeof launch>[0]) => {
    const browser = await launch(options);
    const newContext = browser.newContext.bind(browser);
    browser.newContext = (async (o?: Parameters<typeof newContext>[0]) => {
      const making = newContext(o);
      stop.abort();
      return making;
    }) as typeof browser.newContext;
    return browser;
  }) as typeof chromium.launch;
  try {
    const outcome = await Session.open({
      artifacts: mkdtempSync(join(tmpdir(), 'af-stop-midway-')), stop: stop.signal,
    }).then(
      async (session) => { await session.close('stopped-midway'); return 'a session'; },
      () => 'refused',
    );
    assert.ok(stop.signal.aborted, 'the stop never fired, so this checked nothing');
    assert.equal(outcome, 'refused', 'an open stopped while its page was being made still produced a session');
  } finally {
    chromium.launch = launch as typeof chromium.launch;
  }
  const left = await browsersLeftBelow(process.pid);
  assert.deepEqual(left, [], 'a browser stopped while its page was being made is still running');
});

test('an open stopped while a page that will never arrive is being made still ends', { timeout: 60_000 }, async () => {
  // Closing the browser was how a stop used to end an open: the call in flight
  // was meant to fail when its browser went away. On Windows one did not. A
  // stop that landed while the first page was being made, as its video
  // recorder started, closed the browser and the recorder, and `newPage`
  // neither resolved nor rejected, so the open never ended and neither did the
  // workflow whose budget had run out. Seen at 4 in 13 stop times on a Windows
  // VM, and as a 120 s test timeout followed by a 30 minute job timeout on the
  // required check. The page here is one that will never arrive, which is what
  // that call looked like from outside, so the case is the same on every host.
  const stop = new AbortController();
  const launch = chromium.launch.bind(chromium);
  let launched: Awaited<ReturnType<typeof launch>> | undefined;
  chromium.launch = (async (options?: Parameters<typeof launch>[0]) => {
    const browser = await launch(options);
    launched = browser;
    const newContext = browser.newContext.bind(browser);
    browser.newContext = (async (o?: Parameters<typeof newContext>[0]) => {
      const context = await newContext(o);
      context.newPage = (() => {
        stop.abort();
        return new Promise(() => undefined);
      }) as typeof context.newPage;
      return context;
    }) as typeof browser.newContext;
    return browser;
  }) as typeof chromium.launch;
  try {
    const outcome = await Promise.race([
      Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-stop-hung-page-')), stop: stop.signal }).then(
        async (session) => { await session.close('stopped-hung-page'); return 'a session'; },
        () => 'refused',
      ),
      new Promise<string>((resolve) => { setTimeout(() => resolve('never ended'), 20_000).unref(); }),
    ]);
    assert.ok(stop.signal.aborted, 'the stop never fired, so this checked nothing');
    assert.equal(outcome, 'refused', 'an open stopped while its page was being made did not end');
  } finally {
    chromium.launch = launch as typeof chromium.launch;
    await launched?.close().catch(() => undefined);
  }
});

test('an open whose launch limit has passed returns no session and leaves no browser', { timeout: 120_000 }, async () => {
  // The other half: a stop can only close a browser that exists, so the launch
  // itself carries the budget as its limit. One millisecond is shorter than any
  // launch on any host, so this cannot pass by being fast.
  const outcome = await Session.open({
    artifacts: mkdtempSync(join(tmpdir(), 'af-launch-limit-')), launchWithinMs: 1,
  }).then(
    async (session) => { await session.close('launch-limit'); return 'a session'; },
    () => 'refused',
  );
  assert.equal(outcome, 'refused', 'a launch past its limit still produced a session');
  const left = await browsersLeftBelow(process.pid);
  assert.deepEqual(left, [], 'a browser whose launch ran out of time is still running');
});

test('a workflow passes its budget to the browser it opens, and stops it when the budget runs out', { timeout: 120_000 }, async () => {
  // The tests above prove the session can be stopped. This proves a workflow
  // stops it. The real launch is wrapped twice: it records the limit it was
  // handed, and the context it makes hangs for ten seconds unless the browser
  // is closed under it, standing in for the slow processes an open starts. A
  // workflow wired to its budget ends long before the hang would have; one that
  // is not waits it out. No part of this depends on how fast the host is.
  const { server, url } = slowWelcome(8_000);
  const baseURL = await url;
  const HANG_MS = 10_000;
  let limit: number | undefined;
  const launch = chromium.launch.bind(chromium);
  chromium.launch = (async (options?: Parameters<typeof launch>[0]) => {
    limit = options?.timeout;
    const browser = await launch(options);
    const newContext = browser.newContext.bind(browser);
    browser.newContext = ((o?: Parameters<typeof newContext>[0]) => new Promise((resolve, reject) => {
      const hang = setTimeout(() => { resolve(newContext(o)); }, HANG_MS);
      browser.on('disconnected', () => { clearTimeout(hang); reject(new Error('the browser was closed')); });
    })) as typeof browser.newContext;
    return browser;
  }) as typeof chromium.launch;
  try {
    const started = Date.now();
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-wired-')), attempts: 1,
      workflows: [{ ...signUp, name: 'wired', maxMs: 500 }],
      personas: nobody,
    });
    const elapsed = Date.now() - started;
    assert.equal(result!.outcome.cause, 'budget-exhausted', JSON.stringify(result!.outcome, null, 2));
    assert.ok(limit !== undefined && limit > 0 && limit <= 500 + 1_000,
      `the browser was launched with a limit of ${limit} ms for a 500 ms budget`);
    assert.ok(elapsed < HANG_MS / 2,
      `a workflow stopped at its 500 ms budget took ${elapsed} ms: it waited for the open to finish`);
  } finally {
    chromium.launch = launch as typeof chromium.launch;
    server.closeAllConnections();
    server.close();
  }
});

test('ordering 2, run for real: a step budget is retried, and spent on every attempt it is blocked', { timeout: 120_000 }, async () => {
  // A step budget is per attempt, so running out of steps does not end the
  // retry loop the way a spent time budget does. Both attempts run, and only
  // then is the workflow blocked with the budget named.
  const { result } = await runSteps('The invoice was downloaded.', 2, 2);
  assert.equal(result.outcome.attempts.length, 2, JSON.stringify(result.outcome, null, 2));
  assert.equal(result.outcome.verdict, 'blocked');
  assert.equal(result.outcome.cause, 'budget-exhausted');
  assert.match(result.outcome.detail, /budget of 2 steps/);
});

test('ordering 5, run for real: a real failure, then the time budget running out on the retry, is a failure', { timeout: 120_000 }, async () => {
  // The application fails on the first attempt and the retry runs out of time.
  // The failure the first attempt saw must not be hidden by the budget on the
  // second.
  //
  // THE FLAKE THIS REPLACES. Both halves of it were the test racing itself
  // rather than the code being wrong, and it red a pull request whose change
  // could not have caused it.
  //
  // The server used to answer its first THREE requests with 500 and stall
  // everything after, so which attempt met the stall depended on how many
  // navigations the runner happened to make. Nothing declared that number and
  // nothing checked it. It answers by PATH now: `/` always fails at once,
  // `/slow` never answers at all, and the planner asks for `/slow` only on its
  // second call, which is the retry. Nothing counts anything, so no change to
  // how the runner navigates can hand the stall to the wrong attempt.
  //
  // The second half is the clock, and it is why the budget is 12s rather than
  // the 6s it was. The time budget is SHARED across attempts: execute.ts
  // computes one deadline before the loop, and the browser launch sits inside
  // it, so every second the first attempt spends is a second the retry does not
  // have. The first attempt has to FINISH inside the budget or it reports
  // budget-exhausted, the causes below read ['budget-exhausted'] alone, and the
  // failure lands on whoever pushed rather than on the host that was busy.
  //
  // Measured rather than guessed, at load average 38 on a laptop: the first
  // attempt costs 1.69s, 1.93s and 2.63s across three runs. Against 6s that is
  // 2.3x headroom at worst, and 2.3x is not headroom, it is a coin that lands
  // the right way most of the time. It came up the other way twice in one
  // night, once under the full suite here and once for another branch at load
  // average 87. Against 12s the same work has 4.6x, and the first attempt would
  // have to run more than four times slower than its worst measured value
  // before the verdict moves.
  //
  // The step budget of one is deliberate but it is NOT where the margin comes
  // from. It costs the first attempt two navigations instead of three, and the
  // browser launch dominates that difference; it is set to one because the
  // planner below decides per attempt, and the smaller number is a small bonus
  // rather than the fix. The budget is the fix.
  const asked: string[] = [];
  const server = createServer((req, res) => {
    asked.push(req.url ?? '');
    if (req.url?.startsWith('/slow')) {
      // Never answered, and never on a timer. A response that eventually
      // arrives is a second clock to race, and the budget is the only clock
      // this test is about. The socket is destroyed by closeAllConnections.
      return;
    }
    res.writeHead(500, { 'content-type': 'text/html' });
    res.end('<html><body><h1>Internal error</h1></body></html>');
  });
  const baseURL = await new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
  try {
    const [result] = await run({
      baseURL, artifacts: mkdtempSync(join(tmpdir(), 'af-ordering-5-')), attempts: 2,
      workflows: [{
        name: 'fail-then-slow', description: 'Reopen the page until the budget ends.',
        expect: ['The invoice was downloaded.'], maxSteps: 1, maxMs: 12_000,
      }],
      personas: nobody,
      planner: firstFailsThenStalls(baseURL),
    });
    const causes = result!.outcome.attempts.map((a) => a.cause);
    assert.deepEqual(causes, ['application-error', 'budget-exhausted'], JSON.stringify(result!.outcome, null, 2));
    assert.equal(result!.outcome.verdict, 'fail');
    assert.equal(result!.outcome.cause, 'application-error');
    // Both arms fired, proven rather than assumed. The two verdicts above are
    // also what a run that never reached the stalling page at all would
    // produce if the budget happened to end somewhere convenient, and this is
    // the difference between the test having done its work and having got the
    // right answer for the wrong reason.
    assert.equal(asked[0], '/', `the first attempt did not open the failing page: ${asked.join(' ')}`);
    assert.deepEqual(
      asked.filter((u) => u === '/slow'), ['/slow'],
      `the stalling page was not reached exactly once: ${asked.join(' ')}`,
    );
    assert.deepEqual(
      [...new Set(asked.slice(0, -1))], ['/'],
      `something before the retry's last move reached a page other than the failing one: ${asked.join(' ')}`,
    );
  } finally {
    server.closeAllConnections();
    server.close();
  }
});

// A live Stripe secret key shape: the credential detector's prefix and enough
// entropy to read as a credential. Split so this test file carries no string a
// secret scanner would match on sight, the same care canaryleak_test takes.
const capturedSecret = 'sk' + '_live_' + '0123456789abcdefghijABCDEF';

/** listen starts a server on a free loopback port and resolves its base URL. */
function listen(server: Server): Promise<string> {
  return new Promise<string>((resolve) => {
    server.listen(0, '127.0.0.1', () => {
      const addr = server.address();
      resolve(`http://127.0.0.1:${typeof addr === 'object' && addr ? addr.port : 0}`);
    });
  });
}

/** poll waits until a predicate holds or a deadline passes, so a test reads the
 *  best-effort capture once it has settled rather than on a fixed sleep. */
async function poll(ok: () => boolean, budgetMs = 5_000): Promise<void> {
  const deadline = Date.now() + budgetMs;
  while (!ok() && Date.now() < deadline) {
    await new Promise((r) => setTimeout(r, 50));
  }
}

// The capture claim, end to end through a real browser: a page that fetches its
// own JSON API by POST, pulls a third party by fetch, and loads an image, has
// its same-origin text bodies and its reached requests recorded, and nothing
// else. This is the producer the engine's canary_leak and injection families
// were already wired to consume.
test('the session captures same-origin bodies, the DOM, and every reached request', { timeout: 120_000 }, async () => {
  // A third party the page pulls in, on its own origin, answering with CORS so
  // the fetch completes and the drop is proved to be the origin check and not a
  // network failure. Its body carries the same secret shape, so a test that
  // captured it would light up canary_leak on somebody else's response.
  const third = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'application/json', 'access-control-allow-origin': '*' });
    res.end(`{"thirdPartyKey":"${capturedSecret}"}`);
  });
  const thirdURL = await listen(third);

  const app = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (req.method === 'POST' && url.pathname === '/api/orders') {
      // The response body a leak family scans by shape.
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(`{"apiKey":"${capturedSecret}","status":"open"}`);
      return;
    }
    if (url.pathname === '/logo.png') {
      // A binary whose bytes would match the shape, to prove the content type is
      // what excludes it and not luck.
      res.writeHead(200, { 'content-type': 'image/png' });
      res.end(`PNG${capturedSecret}`);
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><body><h1>Orders</h1><p>Your orders are ready.</p>
      <script>
        fetch('/api/orders?status=open', { method: 'POST' });
        fetch('/api/orders?status=open', { method: 'POST' });
        fetch('/logo.png');
        fetch('${thirdURL}/leak');
      </script></body></html>`);
  });
  const baseURL = await listen(app);

  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-capture-')) });
  try {
    await session.page().goto(`${baseURL}/`);
    await session.snapshot();
    await poll(() => session.reached().some((r) => r.method === 'POST' && r.path.startsWith('/api/orders')));
    const reached = session.reached();

    // Every reached request, by method and location, deduped: the two identical
    // POSTs are one entry, and the third party never enters.
    const posts = reached.filter((r) => r.method === 'POST' && r.path === '/api/orders?status=open');
    assert.equal(posts.length, 1, `the POST is recorded once, not ${posts.length}: ${JSON.stringify(reached)}`);
    assert.ok(reached.some((r) => r.method === 'GET' && r.path === '/'), 'the navigation is recorded');
    assert.ok(!reached.some((r) => r.path.includes('/leak')), 'the third party request is not a reached route');

    const evidence = await session.close('capture');
    // The same-origin API body is captured for a leak family to scan; the third
    // party body and the binary are not.
    assert.ok(evidence.responses.some((b) => b.includes('"apiKey"')), 'the same-origin JSON body is captured');
    assert.ok(!evidence.responses.some((b) => b.includes('thirdPartyKey')), 'a third party body is never captured');
    assert.ok(!evidence.responses.some((b) => b.startsWith('PNG')), 'a binary response is never captured');
    // The rendered DOM is captured, so a leak family can scan what the page showed.
    assert.ok(evidence.dom.some((d) => d.includes('Your orders are ready.')), 'the rendered DOM is captured');
  } finally {
    await session.close('capture').catch(() => undefined);
    app.close();
    third.close();
  }
});

// The byte caps hold: a body whose declared length is over the per-body cap is
// skipped before it is read, and a chunked body with no declared length is read
// and truncated. Both matter, because an unbounded capture on a chatty or large
// application is the memory failure this cap exists to prevent.
test('the session bounds captured bodies by declared length and by truncation', { timeout: 120_000 }, async () => {
  const app = createServer((req, res) => {
    const url = new URL(req.url ?? '/', 'http://localhost');
    if (url.pathname === '/toobig') {
      // A declared length over the 64KB per-body cap: skipped before it is read.
      const body = `SKIP_MARKER${'y'.repeat(70 * 1024)}`;
      res.writeHead(200, { 'content-type': 'text/plain', 'content-length': String(Buffer.byteLength(body)) });
      res.end(body);
      return;
    }
    if (url.pathname === '/chunked') {
      // No declared length (two writes make it chunked): read and truncated to
      // the cap, so the head survives and the tail past 64KB is dropped.
      res.writeHead(200, { 'content-type': 'text/plain' });
      res.write(`HEAD_MARKER${'x'.repeat(70 * 1024)}`);
      res.write('TAIL_MARKER');
      res.end();
      return;
    }
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<html><body><h1>Big</h1>
      <script>fetch('/toobig'); fetch('/chunked');</script></body></html>`);
  });
  const baseURL = await listen(app);

  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-caps-')) });
  try {
    await session.page().goto(`${baseURL}/`);
    await poll(() => session.reached().some((r) => r.path === '/chunked'));
    const evidence = await session.close('caps');
    assert.ok(!evidence.responses.some((b) => b.includes('SKIP_MARKER')),
      'a body whose declared length is over the cap is skipped');
    const chunked = evidence.responses.find((b) => b.startsWith('HEAD_MARKER'));
    assert.ok(chunked, 'the chunked body is captured');
    assert.equal(chunked!.length, 64 * 1024, 'the captured body is truncated to the per-body cap');
    assert.ok(!chunked!.includes('TAIL_MARKER'), 'the part past the cap is dropped');
  } finally {
    await session.close('caps').catch(() => undefined);
    app.close();
  }
});

test('a field is looked for by exact and loose labels at once, and the exact one wins', { timeout: 60_000 }, async () => {
  const locate = async (...[page, wanted, ms]: [Parameters<typeof findField>[0], RegExp, number]) => {
    const found = await findField(page, wanted, 'type', ms);
    if (typeof found === 'string') assert.fail(found);
    return found;
  };
  const browser = await chromium.launch({ headless: true });
  try {
    const page = await browser.newPage();
    await page.setContent(`<label>Email address We send a link that signs you in. <input id="loose"></label>
      <script>setTimeout(() => {
        const label = document.createElement('label');
        label.htmlFor = 'exact'; label.textContent = 'Email address';
        const input = document.createElement('input'); input.id = 'exact';
        document.body.append(label, input);
      }, 120);</script>`);
    const exact = await locate(page, /^Email address$/i, 3_000);
    assert.equal(await exact.getAttribute('id'), 'exact',
      'the exact label appeared slightly after the loose one and must still win');

    await page.setContent('<label>Email address We send a link that signs you in. <input id="only"></label>');
    const started = Date.now();
    const loose = await locate(page, /^Email address$/i, 3_000);
    const elapsed = Date.now() - started;
    assert.equal(await loose.getAttribute('id'), 'only');
    assert.ok(elapsed < 1_500, `a loose-only field took ${elapsed} ms to locate`);

    await page.setContent(`<p>Loading</p><script>setTimeout(() => {
      document.body.innerHTML = '<label for="late">Email address</label><input id="late">';
    }, 300);</script>`);
    const late = await locate(page, /^Email address$/i, 3_000);
    assert.equal(await late.getAttribute('id'), 'late', 'a form rendered after a fetch is still found');
  } finally {
    await browser.close();
  }
});

test('snapshot status follows a navigation made by a click and stays on a client change',
  { timeout: 120_000 }, async () => {
    const app = createServer((req, res) => {
      const url = new URL(req.url ?? '/', 'http://localhost');
      if (url.pathname === '/boom') {
        res.writeHead(500, { 'content-type': 'text/html' });
        res.end(`<html><body><h1>Broken</h1>
          <button id="soft" onclick="history.pushState({}, '', '/soft'); document.body.append(' changed')">Soft</button>
          </body></html>`);
        return;
      }
      res.writeHead(200, { 'content-type': 'text/html' });
      res.end(`<html><body><h1>Home</h1>
        <a href="/boom">Break</a>
        <button id="client" onclick="history.pushState({}, '', '/soft'); document.body.append(' client')">Client change</button>
        </body></html>`);
    });
    const baseURL = await listen(app);
    const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-status-')) });
    try {
      const page = session.page();
      await page.goto(`${baseURL}/`);
      assert.equal((await session.snapshot()).status, 200);

      await page.click(/^Client change$/);
      const soft = await session.snapshot();
      assert.equal(new URL(soft.url).pathname, '/soft');
      assert.equal(soft.status, 200, 'a client side route change keeps the last status');

      await page.goto(`${baseURL}/`);
      await page.click(/^Break$/);
      const boom = await session.snapshot();
      assert.equal(new URL(boom.url).pathname, '/boom');
      assert.equal(boom.status, 500, 'a click that lands on a 500 document reports 500');

      await page.click(/^Soft$/);
      const afterSoft = await session.snapshot();
      assert.equal(new URL(afterSoft.url).pathname, '/soft');
      assert.equal(afterSoft.status, 500, 'a client side change keeps the last status it saw');
    } finally {
      await session.close('status').catch(() => undefined);
      app.close();
    }
  });

// The evidence paths a run hands back are printed to the person who ran it. On
// Windows they were the native artifacts directory with a forward slash glued
// on, C:\work\app\.antifailure\artifacts\env/flow-1.trace.zip, which Node opens
// but nobody should have to read. Held to Windows' rules here so a macOS or
// Linux run of this suite can still say no.
test('an evidence path is joined in the platform separator, not with a forward slash', async () => {
  const { win32, posix } = await import('node:path');
  assert.equal(
    artifactPath('C:\\work\\app\\.antifailure\\artifacts\\env', 'flow-1.trace.zip', win32),
    'C:\\work\\app\\.antifailure\\artifacts\\env\\flow-1.trace.zip',
  );
  assert.equal(
    artifactPath('/work/app/.antifailure/artifacts/env', 'flow-1.png', posix),
    '/work/app/.antifailure/artifacts/env/flow-1.png',
  );
});

test('a dismissed last-step question outweighs a planner claiming success', { timeout: 120_000 }, async () => {
  const server = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<button onclick="confirm('private message'); location.hash='delete'">Delete</button>
      <button onclick="prompt('private message')">Rename</button>
      <button onclick="confirm('leave'); location.href='/next'">Leave</button>
      <button onclick="alert('notice')">Notice</button>
      <button onclick="confirm('notice'); this.textContent='Operation completed successfully'">Proven</button>
      <button>Continue</button>`);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  try {
    const address = server.address();
    assert.ok(address && typeof address !== 'string');
    const results = await run({
      baseURL: `http://127.0.0.1:${address.port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-dialog-')), attempts: 1, personas: nobody,
      workflows: ['Delete', 'Rename', 'Leave', 'Notice', 'Earlier', 'Proven'].map((name) => ({
        // A task that deletes has to say so, also when another press comes after it.
        name, description: name === 'Earlier' ? 'Delete and continue' : name, expect: ['The operation completed successfully.'],
        maxSteps: name === 'Rename' ? 1 : 3,
      })),
      planner: {
        async next({ name }, _snapshot, history) {
          const control = (name === 'Earlier' ? ['Delete', 'Continue'] : [name])[history.length];
          return control ? { kind: 'click', control: new RegExp(control), why: 'try' }
            : { kind: 'done', why: 'the model says it worked' };
        },
        async read() { return { judgement: 'met', answers: [] }; },
      },
    });
    assert.equal(results.length, 6);
    for (const { workflow, outcome } of results) {
      if (workflow === 'Delete' || workflow === 'Rename') {
        assert.equal(outcome.verdict, 'blocked', outcome.detail);
        assert.equal(outcome.cause, 'dialog-blocked');
        assert.match(outcome.detail, workflow === 'Delete' ? /confirm/ : /prompt/);
        assert.doesNotMatch(outcome.detail, /private message/);
      } else {
        assert.equal(outcome.verdict, 'pass', workflow + ': ' + outcome.detail);
      }
    }
  } finally {
    server.close();
  }
});

test('a cross-origin beacon that reaches its server prevents another submission', { timeout: 120_000 }, async () => {
  let writes = 0;
  const sink = createServer((_req, res) => res.writeHead(204).end());
  const destination = await listen(sink);
  const site = createServer((_req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<script>navigator.sendBeacon('${destination}/submit', 'sample')</script>`);
  });
  const origin = await listen(site);
  const session = await Session.open({
    artifacts: mkdtempSync(join(tmpdir(), 'af-beacon-')),
    onWrite: () => { writes++; },
  });
  try {
    await session.page().goto(origin);
    await poll(() => writes > 0, 20_000);
    assert.equal(writes, 1);
  } finally {
    sink.close();
    site.close();
    await session.close('beacon');
  }
});

test('a second named action owns its fields even when a stale total and Continue are visible', async t => {
  const { DecisionPath } = await import('../src/decisions.ts');
  const { rmSync } = await import('node:fs');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-coupon-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const email = `<label>Email<input name="email" type="email" required oninput="
    this.form.querySelector('button').disabled = false;
    const request = new XMLHttpRequest();
    request.open('POST', '/input' + this.form.getAttribute('action'), false);
    request.send();
  "></label>`;
  const coupon = (route: string, editable: boolean) =>
    `<form method="post" action="/${route}">${editable ? email : ''}<button disabled>Apply coupon</button></form>`;
  const menu = coupon('locked', false) + coupon('coupon', true);
  let choices = menu;
  let total = 'Total: 18';
  const requests: string[] = [];
  const server = createServer((req, res) => {
    res.setHeader('content-type', 'text/html');
    if (req.method === 'POST') requests.push(req.url!);
    if (req.url === '/') return res.end(`<form method="post" action="/pickup">${email}<button disabled>Choose pickup</button></form>`);
    if (req.url === '/pickup') return res.end('<p>' + total + '</p><form method="post" action="/other"><button>Continue</button></form>' + choices);
    res.end(req.url === '/coupon' ? 'Total: 18' : '');
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  const baseURL = 'http://127.0.0.1:' + address.port;
  async function visit(expected?: readonly string[], maxSteps = 8) {
    requests.length = 0;
    const path = new DecisionPath(expected);
    const [result] = await run({
      baseURL, artifacts, personas: nobody, attempts: 1, path,
      workflows: [{ name: 'pickup', description: 'Press Choose pickup then Apply coupon.', maxSteps, expect: ['"Total: 18"'] }],
    });
    return { path, steps: result!.steps, verdict: result!.outcome.verdict };
  }
  const saved = await visit();
  assert.equal(saved.verdict, 'pass');
  assert.deepEqual(requests, ['/input/pickup', '/pickup', '/input/coupon', '/coupon']);
  assert.match(saved.steps.at(-1)!, /^Press Apply coupon: Follow the next control/);
  assert.equal((await visit(undefined, 2)).verdict, 'blocked');
  for (choices of ['', coupon('other', true) + coupon('coupon', true)]) {
    for (const expected of [undefined, saved.path.events]) {
      const result = await visit(expected);
      assert.equal(result.verdict, 'blocked');
      assert.equal(result.path.different, !!expected);
      assert.deepEqual(requests, ['/input/pickup', '/pickup']);
    }
  }
  choices = '';
  total = 'Something went wrong.';
  assert.equal((await visit()).verdict, 'fail');
  assert.deepEqual(requests, ['/input/pickup', '/pickup']);
  total = 'Total: 18';
  choices = menu;
  const restored = await visit(saved.path.events);
  assert.equal(restored.verdict, 'pass');
  assert.deepEqual(restored.path.events, saved.path.events);
  assert.deepEqual(requests, ['/input/pickup', '/pickup', '/input/coupon', '/coupon']);
});

test('an explicit pickup goal never submits checkout on a changed menu', async t => {
  const { DecisionPath } = await import('../src/decisions.ts');
  const { rmSync } = await import('node:fs');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-pickup-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  const pickup = '<button formaction="/pickup">Choose pickup</button>';
  let choice = pickup;
  let external = '';
  let receipt = 'Delivery: pickup';
  const posts: string[] = [];
  const server = createServer((req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    if (req.method === 'POST') {
      posts.push(req.url!);
      res.end(receipt);
      return;
    }
    res.end(`<form action="http://["><input type="file" name="upload" required><button>Other</button></form>
      ${external}<form method="post" action="/checkout"><button>Add another</button>
      <button>Apply coupon</button>${choice}<button>Place order</button><button>Cancel order</button></form>`);
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  const baseURL = 'http://127.0.0.1:' + address.port;
  async function visit(expected?: readonly string[], description = 'Press Choose pickup. Confirm the delivery method shown on the receipt.') {
    posts.length = 0;
    const path = new DecisionPath(expected);
    const [result] = await run({
      baseURL, artifacts, personas: nobody, attempts: 2, path,
      workflows: [{ name: 'pickup', description,
        expect: ['"Delivery: pickup"'] }],
    });
    return { path, verdict: result!.outcome.verdict };
  }
  const saved = await visit();
  assert.equal(saved.verdict, 'pass');
  assert.deepEqual(posts, ['/pickup']);
  choice = pickup + pickup.replace('<button', '<button style="visibility:hidden"');
  assert.equal((await visit(saved.path.events)).verdict, 'pass');
  assert.deepEqual(posts, ['/pickup']);
  choice = '';
  external = '<form method="post" id="external" action="/pickup"><button hidden>Choose pickup</button></form>' +
    '<button form="external">Choose pickup</button>';
  receipt = 'Still working';
  assert.equal((await visit()).verdict, 'fail');
  assert.deepEqual(posts, ['/pickup']);
  receipt = 'Delivery: pickup';
  external = '<form method="post" id="draft" action="/draft"><input type="file" name="file" required></form>' +
    '<button form="draft" formnovalidate>Save draft</button>';
  assert.equal((await visit(undefined, 'Press Save draft.')).verdict, 'pass');
  assert.deepEqual(posts, ['/draft']);
  external = '';
  choice = '<input name="profile" value="private-marker">' + pickup;
  const filled = await visit();
  assert.equal(filled.verdict, 'pass');
  assert.ok(!JSON.stringify(filled.path.events).includes('private-marker'));
  choice = choice.replace('private-marker', 'different-nonempty');
  assert.equal((await visit(filled.path.events)).path.different, false);
  choice = choice.replace('<button', '<button onclick="this.form.elements.profile.value=String()"');
  assert.ok((await visit(filled.path.events)).path.different);
  assert.deepEqual(posts, ['/pickup']);
  choice = '<label>Email<input type="email" required oninput="this.form.querySelector(&quot;[disabled]&quot;).disabled=false"></label>' +
    pickup.replace('<button', '<button disabled');
  assert.equal((await visit()).verdict, 'pass');
  assert.deepEqual(posts, ['/pickup']);
  external = '<form><button disabled>Choose pickup</button></form>';
  const oneEditable = await visit();
  assert.equal(oneEditable.verdict, 'pass');
  assert.deepEqual(posts, ['/pickup']);
  external = '<form><label>Email<input required></label><button disabled>Choose pickup</button></form>';
  const twoEditable = await visit(oneEditable.path.events);
  assert.ok(twoEditable.path.different);
  assert.deepEqual(posts, []);
  external = '';
  const second = pickup.replace('/pickup', '/pickup2');
  for (const disabled of [
    second.replace('<button', '<button disabled'),
    '<fieldset disabled>' + second + '</fieldset>',
    second.replace('<button', '<button aria-disabled="true"'),
  ]) {
    for (choice of [disabled + pickup, pickup + disabled]) {
      const fresh = await visit();
      assert.equal(fresh.verdict, 'pass');
      assert.deepEqual(posts, ['/pickup']);
      const replay = await visit(fresh.path.events);
      assert.equal(replay.verdict, 'pass');
      assert.equal(replay.path.different, false);
      assert.deepEqual(posts, ['/pickup']);
    }
  }
  for (choice of ['', pickup + second, second + pickup, pickup.replace('<button', '<button disabled')]) {
    for (const expected of [undefined, saved.path.events]) {
      const result = await visit(expected);
      assert.deepEqual(posts, []);
      assert.equal(result.verdict, 'blocked');
    }
  }
  choice = (pickup + second).replaceAll('Choose pickup', 'Continue');
  const generic = await visit(undefined, 'Continue');
  assert.equal(generic.verdict, 'blocked');
  assert.deepEqual(posts, []);
  choice = second;
  const redirected = await visit(saved.path.events);
  assert.equal(redirected.verdict, 'blocked');
  assert.ok(redirected.path.different);
  assert.deepEqual(posts, []);
  assert.doesNotMatch(JSON.stringify(redirected.path.events), /pickup2/);
  choice = pickup;
  receipt = 'Delivery: courier';
  const changed = await visit(saved.path.events);
  assert.equal(changed.verdict, 'fail');
  assert.ok(changed.path.different);
  receipt = 'Delivery: pickup';
  const restored = await visit(saved.path.events);
  assert.equal(restored.verdict, 'pass');
  assert.deepEqual(restored.path.events, saved.path.events);
});

test('sign in waits for validation when a heading has the same name', async () => {
  const app = createServer((_, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(`<h1>Sign in</h1><button disabled>Continue</button><button id="submit" disabled onclick="document.title='submitted'">Sign in</button>
      <script>setTimeout(() => document.querySelector('#submit').disabled = false, 800)</script>`);
  });
  const origin = await listen(app);
  const session = await Session.open({ artifacts: mkdtempSync(join(tmpdir(), 'af-signin-')) });
  try {
    await session.page().goto(origin);
    await session.page().click(/^(Sign in|Continue)$/);
    assert.equal((await session.snapshot()).title, 'submitted');
  } finally {
    await session.close('signin');
    app.close();
  }
});

test('only a named recovery may continue after a new browser error', async t => {
  const { DecisionPath } = await import('../src/decisions.ts');
  const { rmSync } = await import('node:fs');
  const artifacts = mkdtempSync(join(tmpdir(), 'af-browser-recovery-'));
  t.after(() => rmSync(artifacts, { recursive: true, force: true }));
  let finish = '';
  const posts: string[] = [];
  const server = createServer((req, res) => {
    res.setHeader('Content-Type', 'text/html');
    if (req.method === 'POST') posts.push(req.url!);
    if (req.url === '/') return res.end('<form method="post" action="/review"><button>Review</button></form>');
    if (req.url === '/review') return res.end('<p>Network error.</p><p>Receipt</p>' +
      '<form method="post" action="/finish"><label>Email<input required type="email"></label>' +
      '<button>Finalize</button><button>Retry</button></form>');
    res.end('<p>Receipt</p>' + finish);
  });
  await new Promise<void>(resolve => server.listen(0, '127.0.0.1', resolve));
  t.after(() => { server.closeAllConnections(); server.close(); });
  const address = server.address();
  assert.ok(address && typeof address === 'object');
  async function visit(label: string, expected?: readonly string[]) {
    posts.length = 0;
    const path = new DecisionPath(expected);
    const [result] = await run({
      baseURL, artifacts, personas: nobody, attempts: 1, path,
      workflows: [{ name: 'order', description: 'Click Review then ' + label + '.', expect: ['"Receipt"'] }],
    });
    assert.doesNotMatch(JSON.stringify(path.events), /Network error|Receipt/);
    return { path, result: result! };
  }
  const baseURL = 'http://127.0.0.1:' + address.port;
  assert.equal((await visit('Finalize')).result.outcome.verdict, 'fail');
  assert.deepEqual(posts, ['/review']);
  const saved = await visit('Retry');
  assert.equal(saved.result.outcome.verdict, 'pass');
  assert.ok(saved.result.steps.includes('A named recovery action followed a new application error.'));
  finish = '<p>Network error.</p>';
  const changed = await visit('Retry', saved.path.events);
  assert.equal(changed.result.outcome.verdict, 'fail');
  assert.ok(changed.path.different);
});

test('a page that warns about unsaved changes can still be left', { timeout: 120_000 }, async () => {
  const server = createServer((req, res) => {
    res.writeHead(200, { 'content-type': 'text/html' });
    res.end(req.url === '/next' ? '<h1>Order saved</h1>'
      : `<label>Name <input oninput="window.addEventListener('beforeunload', (e) => { e.preventDefault(); e.returnValue = 'x'; })"></label>
        <a href="/next">Continue</a>`);
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  let reached = '';
  try {
    const address = server.address();
    assert.ok(address && typeof address !== 'string');
    const [left] = await run({
      baseURL: `http://127.0.0.1:${address.port}`,
      artifacts: mkdtempSync(join(tmpdir(), 'af-unsaved-')), attempts: 1, personas: nobody,
      workflows: [{ name: 'order', description: 'Enter a name and continue', expect: ['"Order saved"'], maxSteps: 3 }],
      planner: {
        async next(_workflow, snapshot, history) {
          if (history.length === 0) return { kind: 'fill', field: /Name/, value: 'Ada', why: 'try' };
          if (history.length === 1) return { kind: 'click', control: /Continue/, why: 'try' };
          reached = snapshot.text;
          return { kind: 'done', why: 'finished' };
        },
      },
    });
    // A planner with no reader is believed when it says done, so the page is asked.
    assert.match(reached, /Order saved/);
    assert.equal(left!.outcome.verdict, 'pass', left!.outcome.detail);
  } finally {
    server.close();
  }
});
