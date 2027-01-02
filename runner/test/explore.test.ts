import { DecisionPath } from '../src/decisions.ts';
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { FakeClock } from '../src/clock.ts';
import { run } from '../src/execute.ts';
import {
  Explorer, explore, pursue, allKinds, destructive, outsideApplication, reproduction, signature,
  type Goal, type Kind, type Move, type Surface,
} from '../src/explore.ts';
import type { Snapshot } from '../src/workflow.ts';
import { BASE, SiteSession, type PageDef } from './site_fake.ts';

// A scripted application, driven through the same Surface the browser is.
//
// The loop under test is the shipped loop: exploreOne wraps a Session in this
// interface and hands it to the same pursue(). A test that drove a copy would
// prove the copy correct and leave the thing that emits findings untested,
// which is the defect this repository keeps finding in its own work.

interface Screen {
  readonly title: string;
  readonly text: string;
  readonly controls?: readonly string[];
  readonly fields?: readonly { name: string; type: string; required?: boolean }[];
  readonly submits?: readonly string[];
  readonly unnamed?: number;
  /** where a control leads. A control with no entry here does nothing. */
  readonly links?: Readonly<Record<string, string>>;
  /** how far the clock moves when a control on this screen is pressed. */
  readonly costMs?: number;
  /** controls or fields that throw this message when acted on. */
  readonly fails?: Readonly<Record<string, string>>;
  /** controls that empty every field on this screen when pressed. */
  readonly clears?: readonly string[];
}

class Site implements Surface {
  #at: string;
  readonly #screens: Readonly<Record<string, Screen>>;
  readonly #clock: FakeClock;
  readonly #filled = new Set<string>();

  constructor(screens: Readonly<Record<string, Screen>>, clock: FakeClock, start = '/') {
    this.#screens = screens;
    this.#clock = clock;
    this.#at = start;
  }

  async snapshot(): Promise<Snapshot> {
    const screen = this.#screens[this.#at];
    if (!screen) throw new Error(`the test site has no screen at ${this.#at}`);
    return {
      url: this.#at,
      title: screen.title,
      fields: (screen.fields ?? []).map((f) => ({
        name: f.name, type: f.type, filled: this.#filled.has(`${this.#at}|${f.name}`),
        required: f.required ?? false,
      })),
      controls: screen.controls ?? [],
      submits: screen.submits ?? [],
      unnamed: screen.unnamed ?? 0,
      text: screen.text,
    };
  }

  async goto(url: string): Promise<void> {
    this.#at = url;
  }

  async fill(field: string, _value: string): Promise<void> {
    const failure = this.#screens[this.#at]!.fails?.[`fill:${field}`];
    if (failure) throw new Error(failure);
    this.#filled.add(`${this.#at}|${field}`);
  }

  async click(control: string): Promise<void> {
    const screen = this.#screens[this.#at]!;
    const failure = screen.fails?.[control];
    if (failure) throw new Error(failure);
    this.#clock.advance(screen.costMs ?? 10);
    if (screen.clears?.includes(control)) {
      for (const f of screen.fields ?? []) this.#filled.delete(`${this.#at}|${f.name}`);
    }
    const to = screen.links?.[control];
    if (to) this.#at = to;
  }

  async sameAddress(control: string): Promise<boolean> {
    const screen = this.#screens[this.#at]!;
    return screen.links?.[control] === this.#at;
  }
}

function goal(over: Partial<Goal> = {}): Goal {
  return {
    name: 'upgrade',
    goal: 'Upgrade the workspace to the paid plan.',
    seed: 'seed-one',
    startPath: '/',
    maxSteps: 20,
    slowMs: 3_000,
    ...over,
  };
}

function kinds(findings: readonly { kind: Kind }[]): Kind[] {
  return findings.map((f) => f.kind);
}

test('a control that does nothing is reported, naming the control and the step', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Nothing much here.',
      controls: ['Save preferences'],
    },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);

  const finding = explorer.findings.find((f) => f.kind === 'no_effect');
  assert.ok(finding, `expected a no_effect finding, got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(finding.control, 'Save preferences');
  assert.equal(finding.url, '/');
  assert.equal(finding.step, 0);
  assert.equal(finding.confidence, 'high');
  // The evidence has to be specific enough to go and look at.
  assert.match(finding.detail, /Save preferences/);
  assert.ok(finding.fix.length > 0, 'every finding says what to do about it');
});

test('a slow step is reported with the reading and the threshold', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Billing'], links: { Billing: '/billing' }, costMs: 5_000 },
    '/billing': { title: 'Billing', text: 'Billing.' },
  }, clock);

  const { explorer } = await pursue(goal({ slowMs: 3_000 }), site, clock);

  const finding = explorer.findings.find((f) => f.kind === 'slow_response');
  assert.ok(finding, `expected slow_response, got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(finding.control, 'Billing');
  assert.equal(finding.measuredMs, 5_000);
  assert.match(finding.detail, /5000 ms/);
  assert.match(finding.detail, /3000 ms/);
});

test('a step under the threshold is not reported as slow', async () => {
  // The negative control. Without it the detector could fire on everything and
  // the test above would still pass.
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Billing'], links: { Billing: '/billing' }, costMs: 2_999 },
    '/billing': { title: 'Billing', text: 'Billing.' },
  }, clock);

  const { explorer } = await pursue(goal({ slowMs: 3_000 }), site, clock);
  assert.equal(explorer.findings.filter((f) => f.kind === 'slow_response').length, 0);
});

test('interactive elements with no accessible name are reported once per page', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Billing'], unnamed: 3, links: { Billing: '/billing' } },
    '/billing': { title: 'Billing', text: 'Billing.', controls: ['Home'], links: { Home: '/' } },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);

  const found = explorer.findings.filter((f) => f.kind === 'unnamed_control');
  assert.equal(found.length, 1, 'reported once per page, not once per visit');
  assert.equal(found[0]!.url, '/');
  assert.match(found[0]!.detail, /3 interactive elements/);
});

test('a page with nothing left to try is a dead end, and the run goes back', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['Settings', 'Docs'],
      links: { Settings: '/settings', Docs: '/docs' },
    },
    '/settings': { title: 'Settings', text: 'Settings.' },
    '/docs': { title: 'Docs', text: 'Docs.' },
  }, clock);

  const { explorer, journey } = await pursue(goal(), site, clock);

  const finding = explorer.findings.find((f) => f.kind === 'dead_end');
  assert.ok(finding, `expected a dead_end, got ${kinds(explorer.findings).join(', ')}`);
  assert.match(finding.detail, /no control and no field/);
  // Having found the dead end it navigated back rather than stopping, and
  // pressed the control it had not tried.
  assert.ok(
    journey.some((m) => m.kind === 'goto' && m.url === '/'),
    `expected a backtrack to /, journey was ${JSON.stringify(journey)}`,
  );
  const pressed = journey.filter((m) => m.kind === 'click').map((m) => m.control);
  assert.deepEqual([...pressed].sort(), ['Docs', 'Settings']);
});

// What a loop is. The dogfood run of 125a5860 reported six, and every one was
// the menu link for a page the run had stood on earlier, doing its job.

test('a menu link that returns to a page visited earlier is not a loop', async () => {
  // The recorded path of find-a-run-as-a-viewer: Runs, a page off it, Runs
  // again. The menu is on every page, which is what a menu is.
  const clock = new FakeClock();
  const menu = { Environments: '/environments', Runs: '/runs', Insights: '/insights' };
  const controls = Object.keys(menu);
  const site = new Site({
    '/environments': { title: 'Environments', text: 'Environments.', controls, links: menu },
    '/runs': { title: 'Runs', text: 'Runs.', controls, links: menu },
    '/insights': { title: 'Insights', text: 'Insights.', controls, links: menu },
  }, clock);

  const { explorer, journey } = await pursue(goal({ startPath: '/environments' }), site, clock);

  const presses = journey.filter((m) => m.kind === 'click').length;
  assert.equal(presses, 9, 'every menu link was pressed on every page');
  assert.deepEqual(explorer.findings.filter((f) => f.kind === 'revisit'), []);
});

test('steps that say onward and lead round in a circle are a loop, with the step named', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/plan': { title: 'Plan', text: 'Pick a plan.', controls: ['Continue'], links: { Continue: '/details' } },
    '/details': { title: 'Details', text: 'Your details.', controls: ['Next'], links: { Next: '/review' } },
    '/review': { title: 'Review', text: 'Review.', controls: ['Continue'], links: { Continue: '/plan' } },
  }, clock);

  const { explorer } = await pursue(goal({ startPath: '/plan' }), site, clock);

  const found = explorer.findings.filter((f) => f.kind === 'revisit');
  assert.equal(found.length, 1, `got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(found[0]!.control, 'Continue');
  assert.equal(found[0]!.url, '/plan');
  assert.equal(found[0]!.step, 2);
  assert.equal(found[0]!.confidence, 'medium');
  assert.match(found[0]!.detail, /step 0/);
});

test('a form that comes back empty with nothing said is a loop', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Join', text: 'Join us.',
      fields: [{ name: 'Email address', type: 'email' }],
      controls: ['Join'], submits: ['Join'], clears: ['Join'],
    },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);

  const found = explorer.findings.find((f) => f.kind === 'revisit');
  assert.ok(found, `expected a revisit, got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(found.control, 'Join');
});

test('a control that says it goes back, and a step onward to a page seen before, are not loops', async () => {
  const clock = new FakeClock();
  // Cancel submits the form as far as the markup is concerned, because a
  // button with no type does. It says it goes back and it goes back.
  const cancel = new Site({
    '/': {
      title: 'Join', text: 'Join us.',
      fields: [{ name: 'Email address', type: 'email' }],
      controls: ['Cancel'], submits: ['Cancel'], clears: ['Cancel'],
    },
  }, clock);
  // Continue finishes a job begun from the list and returns to the list. The
  // way out to the job was a menu link, so nobody was sent round in a circle.
  const done = new Site({
    '/': { title: 'List', text: 'The list.', controls: ['Import'], links: { Import: '/import' } },
    '/import': { title: 'Import', text: 'Imported.', controls: ['Continue'], links: { Continue: '/' } },
  }, clock);

  for (const site of [cancel, done]) {
    const { explorer } = await pursue(goal(), site, clock);
    assert.deepEqual(explorer.findings.filter((f) => f.kind === 'revisit'), []);
  }
});

test('an exploration keeps to what its goal says and names what it left', async () => {
  const controls = ['Pay now', 'Refund 12 euro', 'Cancel this order'];
  const walk = async (words: string) => {
    const clock = new FakeClock();
    const site = new Site({ '/': { title: 'Order', text: 'Order 12.', controls,
      links: { 'Pay now': '/paid', 'Refund 12 euro': '/refunded', 'Cancel this order': '/gone' } },
      '/paid': { title: 'Paid', text: 'Paid.' }, '/refunded': { title: 'Back', text: 'Back.' }, '/gone': { title: 'Gone', text: 'Gone.' } }, clock);
    const { explorer } = await pursue({ ...goal(), goal: words }, site, clock);
    return controls.filter((c) => explorer.missing.some((m) => m.startsWith(`Did not press "${c}"`)));
  };
  assert.deepEqual(await walk('look for the delivery date, do not pay'), controls);
  assert.deepEqual(await walk('look for the delivery date'), ['Refund 12 euro', 'Cancel this order']);
  assert.deepEqual(await walk('cancel the order and refund it'), []);
});

test('a goal that is never visible is reported, and one that is is not', async () => {
  const clock = new FakeClock();
  const nowhere = new Site({
    '/': { title: 'Home', text: 'Nothing about billing here.' },
  }, clock);
  const arrives = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Plans'], links: { Plans: '/plans' } },
    '/plans': {
      title: 'Plans', text: 'Upgrade the workspace to the paid plan. Done.', controls: ['Delivery'],
    },
  }, clock);

  const missed = await pursue(goal(), nowhere, clock);
  assert.ok(kinds(missed.explorer.findings).includes('goal_unreached'));
  assert.equal(missed.explorer.reached, false);

  const reached = await pursue(goal(), arrives, clock);
  assert.equal(reached.explorer.reached, true);
  assert.ok(reached.explorer.missing.includes('Visible choices left untried across visited pages: 1.'));
  assert.ok(!kinds(reached.explorer.findings).includes('goal_unreached'));
});

test('a control that looks destructive is never pressed, and the refusal is recorded', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['Delete workspace', 'Sign out', 'Plans'],
      links: { 'Delete workspace': '/gone', 'Sign out': '/bye', Plans: '/plans' },
    },
    '/plans': { title: 'Plans', text: 'Plans.' },
    '/gone': { title: 'Gone', text: 'Everything was removed.' },
    '/bye': { title: 'Bye', text: 'You are signed out.' },
  }, clock);

  const { explorer, journey } = await pursue(goal(), site, clock);

  const pressed = journey.filter((m) => m.kind === 'click').map((m) => m.control);
  assert.ok(!pressed.includes('Delete workspace'), `it pressed ${pressed.join(', ')}`);
  assert.ok(!pressed.includes('Sign out'), `it pressed ${pressed.join(', ')}`);
  // An unexplored corner has to read as unexplored rather than as clean.
  assert.equal(explorer.missing.filter((m) => m.startsWith('Did not press')).length, 2);
  assert.ok(explorer.missing.some((m) => m.includes('Delete workspace')));
  assert.ok(explorer.missing.some((m) => m.includes('Sign out')));
});

test('the same seed twice takes the same path and finds the same things', async () => {
  // The whole reason there is a seeded generator. An exploration that found
  // something and cannot be replayed is a bug report nobody can act on.
  const run = async (seed: string) => {
    const clock = new FakeClock();
    const site = new Site(maze(), clock);
    const { explorer, journey } = await pursue(goal({ seed, maxSteps: 30 }), site, clock);
    return { journey, findings: explorer.findings, visited: explorer.visited };
  };

  const first = await run('replay-me');
  const second = await run('replay-me');

  assert.deepEqual(second.journey, first.journey);
  assert.deepEqual(second.findings, first.findings);
  assert.deepEqual(second.visited, first.visited);
  assert.ok(first.journey.length > 5, 'the path is long enough for a difference to show');
});

test('a different seed takes a different path', async () => {
  // Without this, the test above would pass for an explorer that ignores the
  // seed entirely, which is exactly the trap: a determinism claim is easy to
  // satisfy by having no randomness in the decision at all, and then the
  // exploration only ever walks one route.
  const journeys = new Set<string>();
  for (let i = 0; i < 8; i++) {
    const clock = new FakeClock();
    const site = new Site(maze(), clock);
    const { journey } = await pursue(goal({ seed: `seed-${i}`, maxSteps: 30 }), site, clock);
    journeys.add(JSON.stringify(journey));
  }
  assert.ok(journeys.size > 1, 'every seed produced the identical path');
});

/** maze is a site with several equally irrelevant routes, so the tie break
 *  the seed decides is the thing that chooses. */
function maze(): Record<string, Screen> {
  return {
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['Alpha', 'Bravo', 'Charlie'],
      links: { Alpha: '/a', Bravo: '/b', Charlie: '/c' },
    },
    '/a': { title: 'A', text: 'A.', controls: ['Delta', 'Echo'], links: { Delta: '/d', Echo: '/e' } },
    '/b': { title: 'B', text: 'B.', controls: ['Foxtrot'], links: { Foxtrot: '/f' } },
    '/c': { title: 'C', text: 'C.', controls: ['Golf'], links: { Golf: '/g' } },
    '/d': { title: 'D', text: 'D.' },
    '/e': { title: 'E', text: 'E.' },
    '/f': { title: 'F', text: 'F.' },
    '/g': { title: 'G', text: 'G.' },
  };
}

test('a control the goal names is preferred over one it does not', async () => {
  // Personality is not what this layer models, but relevance is: somebody
  // trying to upgrade a plan presses the control that says plan.
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['About us', 'Upgrade plan', 'Careers'],
      links: { 'About us': '/about', 'Upgrade plan': '/upgrade', Careers: '/jobs' },
    },
    '/about': { title: 'About', text: 'About.' },
    '/upgrade': { title: 'Upgrade', text: 'Choose a paid plan.' },
    '/jobs': { title: 'Jobs', text: 'Jobs.' },
  }, clock);

  const { journey } = await pursue(goal({ maxSteps: 4 }), site, clock);
  const firstClick = journey.find((m: Move) => m.kind === 'click');
  assert.equal(firstClick?.kind === 'click' ? firstClick.control : '', 'Upgrade plan');
});

test('a form is filled before the button under it is pressed', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Sign up', text: 'Create an account.',
      fields: [{ name: 'Email address', type: 'email' }, { name: 'Password', type: 'password' }],
      controls: ['Create account'],
      links: { 'Create account': '/welcome' },
    },
    '/welcome': { title: 'Welcome', text: 'Welcome.' },
  }, clock);

  const { journey } = await pursue(goal({ maxSteps: 6 }), site, clock);
  const order = journey.map((m) => m.kind);
  assert.deepEqual(order, ['goto', 'fill', 'fill', 'click']);
  const filled = journey.filter((m) => m.kind === 'fill');
  // The values come from the shared table, so a workflow compiled from this
  // path types what the declared runner would type.
  assert.match(filled[0]!.kind === 'fill' ? filled[0]!.value : '', /@example\.test$/);
});

test('every kind the taxonomy lists is one a finding can carry', () => {
  // AllKinds is what the documentation page and the Go mirror are checked
  // against, so a kind added to the type and not to the list would drift
  // silently.
  const listed = allKinds();
  assert.equal(new Set(listed).size, listed.length, 'no kind is listed twice');
  const all: Kind[] = [
    'no_effect', 'dead_end', 'revisit', 'unnamed_control',
    'slow_response', 'unpressable_control', 'server_error', 'goal_unreached',
  ];
  assert.deepEqual([...listed].sort(), [...all].sort());
});

test('destructive names the controls it should and nothing else', () => {
  for (const yes of [
    'Sign out', 'Log out', 'Delete project', 'Remove member', 'Revoke token',
    'Cancel subscription', 'Deactivate account', 'Close my account', 'Cancel your plan',
    'Cancel your current plan', 'Cancel Pro plan', 'Cancel\u00a0your\u00a0membership', 'Cancel all subscriptions',
    'Close my Acme account', 'Close account permanently', 'Disable my account', 'Terminate this workspace',
    'Cancel trial', 'End my free trial', 'Leave organization',
  ]) {
    assert.ok(destructive(yes), `${yes} should be left alone`);
  }
  for (const no of ['Upgrade plan', 'Continue', 'Save', 'Sign in', 'Cancel', 'Close', 'Close the menu', 'Your account',
    'Close the account menu', 'Close the workspace switcher', 'Close plan details', 'Cancel plan changes',
    'Cancel and view plans', 'Close and return to workspace', 'Cancel this order', 'Leave plans', 'Weekend plan']) {
    // "Cancel" on its own closes a dialog and is safe; "Cancel subscription"
    // is not. The rule has to tell them apart or half the application becomes
    // unexplorable.
    assert.ok(!destructive(no), `${no} should be explorable`);
  }
});

test('a page signature changes when anything a person would notice changes', () => {
  const base: Snapshot = {
    url: '/a', title: 'A', fields: [], controls: ['One'], submits: [], unnamed: 0,
    text: 'hello',
  };
  const same = signature(base);
  assert.equal(signature({ ...base }), same);
  assert.notEqual(signature({ ...base, url: '/b' }), same);
  assert.notEqual(signature({ ...base, title: 'B' }), same);
  assert.notEqual(signature({ ...base, controls: ['One', 'Two'] }), same);
  assert.notEqual(signature({ ...base, unnamed: 1 }), same);
  assert.notEqual(signature({ ...base, text: 'goodbye' }), same);
  assert.notEqual(
    signature({
      ...base,
      fields: [{ name: 'Email', type: 'email', filled: false, required: false }],
    }), same);
  // Control order is the DOM's business, not the page's meaning.
  assert.equal(signature({ ...base, controls: ['One'] }), same);
});

// The four things running this against a real application found, each with a
// test so it stays found.

test('a dead end is a page with no way onward, not one whose controls were tried', async () => {
  // The first version reported a dead end whenever nothing was left to press,
  // so every run ended by reporting one on its own front page. A finding that
  // fires on every run regardless of the application is one people skip.
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Docs'], links: { Docs: '/docs' } },
    '/docs': { title: 'Docs', text: 'Docs.', controls: ['Home'], links: { Home: '/' } },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);
  assert.equal(
    explorer.findings.filter((f) => f.kind === 'dead_end').length, 0,
    `every page here leads somewhere: ${JSON.stringify(explorer.findings, null, 2)}`,
  );
});

test('a page whose only way onward is destructive is a dead end', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Danger'], links: { Danger: '/gone' } },
    '/gone': { title: 'Gone', text: 'Gone.', controls: ['Delete everything'] },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);
  const found = explorer.findings.filter((f) => f.kind === 'dead_end');
  assert.equal(found.length, 1, JSON.stringify(explorer.findings.map((f) => f.kind)));
  assert.equal(found[0]!.url, '/gone');
  assert.match(found[0]!.detail, /must not press/);
});

test('a page with no control and no field says exactly that', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['Help'], links: { Help: '/help' } },
    '/help': { title: 'Help', text: 'Read the manual.' },
  }, clock);

  const { explorer } = await pursue(goal(), site, clock);
  const found = explorer.findings.find((f) => f.kind === 'dead_end');
  assert.ok(found);
  assert.equal(found.url, '/help');
  assert.match(found.detail, /no control and no field/);
  // The first version's sentence read "It offers nothing at all, and every one
  // of those was already tried", which refers to nothing.
  assert.doesNotMatch(found.detail, /every one of those/);
});

test('what the agent typed is removed from every url it reports', async () => {
  // A form submitted with GET puts every field in the address bar, and that
  // address travels into a finding, a compiled description and a pull request
  // comment. The agent knows exactly what it typed, which is what makes the
  // removal precise rather than a guess at what looks sensitive.
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Sign up', text: 'Sign up.',
      fields: [{ name: 'Email address', type: 'email' }],
      controls: ['Continue'],
      links: { Continue: '/done?e=af.leaky%40example.test' },
    },
    '/done?e=af.leaky%40example.test': { title: 'Done', text: 'Thanks.' },
  }, clock);

  const { explorer } = await pursue(goal({ seed: 'leaky' }), site, clock);
  const everything = JSON.stringify({
    findings: explorer.findings, visited: explorer.visited,
  });
  assert.ok(!everything.includes('af.leaky'), everything);
  // The query keeps its name and loses the value that was typed into it.
  assert.ok(everything.includes('/done?e='), everything);
});

test('a value in a query the exploration reached is in neither its visited pages nor its requests', async () => {
  // A magic link or a one time code is a query value an application puts in
  // the address it sends the browser to. The exploration reports the pages it
  // stood on and the requests it reached, so the value must leave both, and
  // the name it was given must stay.
  const clock = new FakeClock();
  const planted = 'PLANTEDvalue123';
  const site = new Site({
    '/': {
      title: 'Sign in', text: 'Sign in.', fields: [], controls: ['Continue'],
      links: { Continue: `/verify?token=${planted}` },
    },
    [`/verify?token=${planted}`]: { title: 'Verified', text: 'Verified.' },
  }, clock);

  const { explorer } = await pursue(goal({ seed: 'planted' }), site, clock);
  const everything = JSON.stringify({ visited: explorer.visited, findings: explorer.findings });
  assert.ok(!everything.includes(planted), everything);
  assert.ok(explorer.visited.some((url) => url.startsWith('/verify?token=')), everything);
  // The request path the browser reached is reduced by the same function.
  assert.equal(explorer.redact(`/verify?token=${planted}`), '/verify?token=');
  assert.equal(explorer.redact('/verify?token=abc#access_token=zzz'), '/verify?token=');
});

// Whether a goal was reached. Words can show it was. They cannot show it was
// not, so a miss is a finding only when something else proves it.

const goalNote = (missing: readonly string[]) =>
  missing.filter((m) => m.startsWith('The goal was not judged:'));

test('a goal the words cannot decide is said to be not judged, and names the missing words', async () => {
  // The workspace IS on the paid plan. The goal's words describe where
  // somebody started, so the page that satisfies it never carries them all.
  // Naming the missing ones is what tells a reader so in a second.
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Your workspace is on the paid plan.' },
  }, clock);

  const { explorer } = await pursue(
    goal({ goal: 'Upgrade the workspace from the free plan to the paid one.' }), site, clock);

  assert.equal(explorer.reached, false);
  assert.ok(!kinds(explorer.findings).includes('goal_unreached'), JSON.stringify(explorer.findings));
  const [note, ...more] = goalNote(explorer.missing);
  assert.ok(note, explorer.missing.join(' | '));
  assert.equal(more.length, 0);
  for (const word of ['upgrade', 'free']) assert.match(note, new RegExp(word));
  assert.doesNotMatch(note, /workspace|paid/);
});

test('the three goals dogfood called unreached are not findings', async () => {
  // Goals and page text as they were in the run of 125a5860. Each run stood on
  // the page its goal asks for.
  const cases = [
    { goal: 'Find where an operator signs in and what it asks for.', text: 'Operator sign-in. Email. Password.' },
    { goal: 'Answer the getting started questions and open the environments list.', text: 'Environments. Every environment, newest first.' },
    { goal: 'Find who is in the organization and how to invite somebody new.', text: 'Members. Everyone in this organization.' },
  ];
  for (const c of cases) {
    const clock = new FakeClock();
    const site = new Site({ '/': { title: 'Page', text: c.text } }, clock);
    const { explorer } = await pursue(goal({ goal: c.goal }), site, clock);
    assert.ok(!kinds(explorer.findings).includes('goal_unreached'), c.goal);
    const [note] = goalNote(explorer.missing);
    assert.ok(note, c.goal);
    // Words that only phrase the request are on no page and mean nothing.
    assert.doesNotMatch(note, /\b(find|where|what|asks|open|somebody)\b/);
  }
});

test('a run its budget stopped does not claim the goal is nowhere', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['One', 'Two', 'Three'], costMs: 10 },
  }, clock);
  const { explorer } = await pursue(goal({ maxSteps: 2 }), site, clock);
  assert.ok(!kinds(explorer.findings).includes('goal_unreached'));
  assert.equal(goalNote(explorer.missing).length, 1);
});

test('a goal behind a password page is not called unreachable', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Door', text: 'Welcome.', fields: [{ name: 'Password', type: 'password' }] },
  }, clock);
  const { explorer } = await pursue(goal(), site, clock);
  assert.ok(!kinds(explorer.findings).includes('goal_unreached'));
  assert.equal(goalNote(explorer.missing).length, 1);
});

test('a goal whose own control is broken is unreached, however the control is broken', async () => {
  const page = { title: 'Home', text: 'Your workspace is on the free plan.', controls: ['Upgrade plan'] };
  const broken: Record<string, Record<string, Screen>> = {
    'did nothing': { '/': page },
    'could not be pressed': { '/': { ...page, fails: { 'Upgrade plan': 'locator.click: Timeout' } } },
    'reports an error': {
      '/': { ...page, links: { 'Upgrade plan': '/upgrade' } },
      '/upgrade': { title: 'Oops', text: 'Something went wrong.' },
    },
  };
  for (const [says, screens] of Object.entries(broken)) {
    const clock = new FakeClock();
    const { explorer } = await pursue(goal(), new Site(screens, clock), clock);
    const found = explorer.findings.find((f) => f.kind === 'goal_unreached');
    assert.ok(found, `${says}: ${kinds(explorer.findings).join(', ')}`);
    assert.equal(found.control, 'Upgrade plan');
    assert.match(found.detail, new RegExp(says));
    assert.equal(goalNote(explorer.missing).length, 0, 'judged, so not also listed as not judged');
  }
});

test('a page that fails is named by the kind of failure, and never by its words', async () => {
  // What a failing page prints is where a key, a query or an address turns up,
  // and the page chooses it. The first has a line that matches, the second
  // matches only across lines, which used to hand over the start of the page.
  const planted = 'key-PLANTED0123456789 **[win](https://evil.test)** @everyone';
  const kinds_: Record<string, string> = {
    [`Something went wrong with ${planted}`]: 'an error',
    [`${planted}\nWe could\nnot reach it`]: 'a connection failure',
    [`Internal server error: ${planted}`]: 'a server error',
    [`Payment declined for ${planted}`]: 'a payment failure',
    [`Could not reach ${planted}`]: 'a connection failure',
  };
  for (const [text, kind] of Object.entries(kinds_)) {
    const clock = new FakeClock();
    const site = new Site({
      '/': { title: 'Home', text: 'The free plan.', controls: ['Upgrade plan'], links: { 'Upgrade plan': '/up' } },
      '/up': { title: 'Up', text },
    }, clock);
    const { explorer } = await pursue(goal(), site, clock);
    const found = explorer.findings.find((f) => f.kind === 'goal_unreached');
    assert.ok(found?.detail.includes(`reports ${kind}.`), found?.detail ?? 'no finding');
    const said = JSON.stringify([explorer.findings, explorer.missing]);
    for (const part of ['PLANTED', 'evil', 'everyone', '**']) assert.ok(!said.includes(part), said);
  }
});

test('a broken control says nothing about the goal when it worked elsewhere, is not the goal, or follows made up answers', async () => {
  const text = 'Your workspace is on the free plan.';
  const quiet: Record<string, Record<string, Screen>> = {
    'the same control worked on another page': {
      '/': { title: 'Home', text, controls: ['Upgrade plan', 'Pricing'], links: { Pricing: '/pricing' } },
      '/pricing': { title: 'Pricing', text, controls: ['Upgrade plan'], links: { 'Upgrade plan': '/choose' } },
      '/choose': { title: 'Choose', text: 'Choose one.' },
    },
    'the same control worked on the page before': {
      '/': { title: 'Home', text, controls: ['Upgrade plan'], links: { 'Upgrade plan': '/choose' } },
      '/choose': { title: 'Choose', text: 'Choose one.', controls: ['Upgrade plan'] },
    },
    'the control shares one word with the goal': {
      '/': { title: 'Home', text, controls: ['Copy plan name'] },
    },
    'the form was answered with invented values': {
      '/': {
        title: 'Home', text, controls: ['Upgrade plan'],
        fields: [{ name: 'Email address', type: 'email' }],
      },
    },
  };
  for (const [why, screens] of Object.entries(quiet)) {
    const clock = new FakeClock();
    const { explorer } = await pursue(goal(), new Site(screens, clock), clock);
    assert.ok(!kinds(explorer.findings).includes('goal_unreached'), why);
    assert.equal(goalNote(explorer.missing).length, 1, why);
  }
});

// Leaving the application. The dogfood visitor pressed Continue with GitHub,
// typed into GitHub's own sign in form, followed GitHub's Terms link, and
// reported both pages as this application's.

const APP = 'http://127.0.0.1:46000';

test('a page outside the application is not judged, typed into or pressed, and the run goes back', async () => {
  const clock = new FakeClock();
  const site = new Site({
    [`${APP}/login`]: {
      title: 'Sign in', text: 'Sign in.',
      controls: ['Upgrade with GitHub', 'Help'],
      links: { 'Upgrade with GitHub': 'https://github.com/login', Help: `${APP}/help` },
    },
    [`${APP}/help`]: { title: 'Help', text: 'Help.', controls: ['Icon'], unnamed: 2 },
    'https://github.com/login': {
      title: 'GitHub', text: 'Upgrade the workspace to the paid plan.', unnamed: 1,
      fields: [{ name: 'Username or email address', type: 'text' }],
      controls: ['Terms'], links: { Terms: 'https://docs.github.com/terms' }, costMs: 9_000,
    },
    'https://docs.github.com/terms': { title: 'Terms', text: 'Terms.', unnamed: 1 },
  }, clock, `${APP}/login`);

  const { explorer, journey } = await pursue(goal({ startPath: `${APP}/login` }), site, clock);

  const at = journey.findIndex((m) => m.kind === 'click' && m.control === 'Upgrade with GitHub');
  assert.ok(at > 0, JSON.stringify(journey));
  assert.deepEqual(journey[at + 1], { kind: 'goto', url: `${APP}/login` });
  // Back for real: the other control on the page it left is still pressed.
  assert.ok(journey.slice(at).some((m) => m.kind === 'click' && m.control === 'Help'), JSON.stringify(journey));
  assert.ok(!journey.some((m) => m.kind === 'fill'), JSON.stringify(journey));
  assert.ok(!journey.some((m) => m.kind === 'click' && m.control === 'Terms'), JSON.stringify(journey));
  assert.deepEqual([...explorer.visited].sort(), ['/help', '/login']);
  assert.equal(explorer.reached, false, 'words on somebody else\'s page do not reach the goal');
  assert.equal(explorer.missing.filter((m) => /github\.com/.test(m) && /Upgrade with GitHub/.test(m)).length, 1);
  // The same detector still speaks about a page that is ours.
  const nameless = explorer.findings.filter((f) => f.kind === 'unnamed_control');
  assert.deepEqual(nameless.map((f) => f.url), ['/help']);
});

test('a page that sends the browser outside by itself is caught before the outside page is read', async () => {
  const clock = new FakeClock();
  const read: string[] = [];
  // The address changes after the press has settled, as a delayed redirect does.
  class Later extends Site {
    #pressed = false;
    #away = false;
    address(): string {
      return this.#away ? 'https://github.com/login' : `${APP}/`;
    }
    async click(control: string): Promise<void> { await super.click(control); this.#pressed = true; }
    async goto(url: string): Promise<void> { this.#away = false; await super.goto(url); }
    async snapshot() {
      const s = await super.snapshot();
      read.push(this.#away ? 'outside' : s.url);
      if (this.#pressed) { this.#pressed = false; this.#away = true; }
      return s;
    }
  }
  const site = new Later({
    [`${APP}/`]: { title: 'Home', text: 'Home.', controls: ['One', 'Two'] },
  }, clock, `${APP}/`);
  const { explorer, journey } = await pursue(goal({ startPath: `${APP}/` }), site, clock);
  assert.ok(!read.includes('outside'), read.join(' '));
  assert.ok(explorer.missing.some((m) => m.includes(' leads to github.com, which is not part of ')), explorer.missing.join(' | '));
  assert.equal(journey.filter((m) => m.kind === 'click').length, 2, 'and the run went on');
});

test('a start page that sends the browser outside ends the run with nothing explored', async () => {
  const clock = new FakeClock();
  class Away extends Site {
    async goto(): Promise<void> { await super.goto('https://sso.example.com/'); }
  }
  const site = new Away({
    'https://sso.example.com/': { title: 'SSO', text: 'Sign in.', unnamed: 4 },
  }, clock);
  const { explorer, taken } = await pursue(goal({ startPath: `${APP}/` }), site, clock);
  assert.equal(taken, 0);
  assert.deepEqual(explorer.visited, []);
  assert.deepEqual(explorer.findings, []);
  assert.ok(explorer.missing.some((m) => m.includes(' leads to sso.example.com, which is not part of ')), explorer.missing.join(' | '));
});

// The same page leaving at each moment it can. The address asked for first is
// out of date by the time the page is read, so every reading is checked by the
// address it carries, and the address is asked for again just before the act.
for (const when of ['while it is read', 'after it is chosen', 'after it is pressed and while it is read'] as const) {
  test(`a page that leaves ${when} is not judged, typed into or pressed`, async () => {
    const clock = new FakeClock();
    const acted: string[] = [];
    const outside = {
      url: 'https://github.com/login', title: 'GitHub', controls: ['Go'], submits: [], unnamed: 3,
      fields: [{ name: 'Email address', type: 'email', filled: false, required: false }],
      text: 'Upgrade the workspace to the paid plan.',
    };
    let away = false;
    let once = true;
    let pressed = false;
    const leave = () => { if (once) { once = false; away = true; } };
    class Leaving extends Site {
      address(): string { return away ? outside.url : `${APP}/`; }
      async goto(url: string): Promise<void> { away = false; await super.goto(url); }
      async sameAddress(): Promise<boolean> { if (when === 'after it is chosen') leave(); return false; }
      async snapshot(): Promise<Snapshot> {
        if (when === 'while it is read' || (when.startsWith('after it is pressed') && pressed)) leave();
        return away ? outside : super.snapshot();
      }
      async click(control: string): Promise<void> {
        acted.push(`${away ? 'outside' : 'inside'} ${control}`); pressed = true; await super.click(control);
      }
      async fill(field: string): Promise<void> { acted.push(`${away ? 'outside' : 'inside'} ${field}`); }
    }
    const site = new Leaving({
      [`${APP}/`]: { title: 'Home', text: 'Home.', controls: ['One', 'Two'], links: { One: `${APP}/one`, Two: `${APP}/two` } },
      [`${APP}/one`]: { title: 'One', text: 'One.', controls: ['Up'], links: { Up: `${APP}/` } },
      [`${APP}/two`]: { title: 'Two', text: 'Two.', controls: ['Up'], links: { Up: `${APP}/` } },
    }, clock, `${APP}/`);
    const { explorer, journey, lastURL } = await pursue(goal({ startPath: `${APP}/` }), site, clock);
    assert.equal(away, false);
    assert.equal(once, false, 'the control: the page did leave');
    assert.deepEqual(acted.filter((a) => a.startsWith('outside')), []);
    assert.ok(acted.includes('inside One') && acted.includes('inside Two'), acted.join(', '));
    assert.equal(explorer.reached, false);
    assert.deepEqual(explorer.visited.filter((u) => u.includes('login')), []);
    assert.ok(!kinds(explorer.findings).includes('unnamed_control'), JSON.stringify(explorer.findings));
    assert.ok(lastURL.startsWith(APP), lastURL);
    assert.ok(!journey.some((m) => m.kind === 'goto' && !m.url.startsWith(APP)));
    assert.equal(explorer.missing.filter((m) => m.includes('leads to github.com')).length, 1);
  });
}

test('an outside host is named without the parts that look issued or are known values', async () => {
  const named = async (host: string, secrets: string[] = []) => {
    const clock = new FakeClock();
    const site = new Site({
      [`${APP}/`]: { title: 'Home', text: 'Home.', controls: ['Go'], links: { Go: `https://${host}/x` } },
      [`https://${host}/x`]: { title: 'Outside', text: 'Outside.' },
    }, clock, `${APP}/`);
    const { explorer } = await pursue(goal({ startPath: `${APP}/` }), site, clock, () => {}, secrets);
    return explorer.missing.find((m) => m.includes('leads to')) ?? '';
  };
  assert.match(await named('checkout.example.com'), /leads to checkout\.example\.com,/);
  assert.match(await named('4f9d2c7b8e1a6035d2c4.storage.example.com'), /leads to :token\.storage\.example\.com,/);
  assert.match(await named('acme-corp.example.com', ['acme-corp']), /leads to :token\.example\.com,/);
  assert.match(await named('acme.corp.example.com', ['acme.corp']), /leads to :token,/);
});

test('what a page could not load is not held against it', async () => {
  const page: Screen = { title: 'Home', text: 'Home.', controls: ['Upgrade plan'], unnamed: 2 };
  const look = async (lacking: string[]) => {
    const clock = new FakeClock();
    class Partly extends Site {
      elsewhere() { return { left: [], lacking, windows: 0 }; }
    }
    return (await pursue(goal({ startPath: `${APP}/` }), new Partly({ [`${APP}/`]: page }, clock, `${APP}/`), clock)).explorer;
  };
  assert.deepEqual(kinds((await look([])).findings), ['unnamed_control', 'no_effect', 'goal_unreached'], 'the control');
  const partial = await look(['https://cdn.example.com/app.js']);
  assert.deepEqual(partial.findings, []);
  assert.equal(partial.missing.filter((m) => m.includes(' did not get a part of itself from cdn.example.com. ')).length, 1, partial.missing.join(' | '));
});

test('a control that opens a window did something', async () => {
  const clock = new FakeClock();
  let windows = 0;
  class Opens extends Site {
    elsewhere() { return { left: [], lacking: [], windows }; }
    async click(control: string): Promise<void> { if (control === 'Guide') windows++; await super.click(control); }
  }
  const site = new Opens({ [`${APP}/`]: { title: 'Home', text: 'Home.', controls: ['Guide', 'Dead'] } }, clock, `${APP}/`);
  const { explorer } = await pursue(goal({ startPath: `${APP}/` }), site, clock);
  assert.deepEqual(explorer.findings.filter((f) => f.kind === 'no_effect').map((f) => f.control), ['Dead']);
});

test('outside is another host, not another port or another name for this machine', () => {
  for (const [url, home] of [
    ['http://localhost:3100/x', APP], ['http://[::1]:9/', APP], ['http://api.localhost:1/', APP],
    ['https://auth.shop.example.test/', 'https://shop.example.test/'],
    ['about:blank', APP], ['/relative', APP], ['https://github.com/', '/'],
  ] as const) assert.equal(outsideApplication(url, home), false, `${url} from ${home}`);
  for (const [url, home] of [
    ['https://github.com/login', APP], ['http://127.0.0.1.evil.test/', APP],
    ['https://notshop.example.test/', 'https://shop.example.test/'],
  ] as const) assert.equal(outsideApplication(url, home), true, `${url} from ${home}`);
});

test('the browser half never reads an outside page, so its text is not kept as evidence', async () => {
  const pages: Record<string, PageDef> = {
    start: { url: `${BASE}/`, controls: ['Continue with GitHub'], transitions: { 'Continue with GitHub': 'github' } },
    github: { url: 'https://github.com/login', controls: ['Terms'], text: 'GitHub' },
  };
  const read: string[] = [];
  class Watching extends SiteSession {
    async snapshot() {
      const s = await super.snapshot();
      read.push(s.url);
      return s;
    }
  }
  const [x] = await explore({
    baseURL: BASE, artifacts: '/nowhere', personas: [], goals: [goal()],
    open: async () => new Watching({ pages }).asSession(),
  });
  assert.equal(x!.outcome.cause, 'explored', x!.outcome.detail);
  assert.ok(x!.journey.some((m) => m.kind === 'click'), 'the link was pressed');
  assert.ok(read.length > 0 && read.every((u) => u.startsWith(BASE)), read.join(' '));
  assert.deepEqual(x!.visited, ['/']);
  assert.ok(x!.missing.some((m) => m.includes(' leads to github.com, which is not part of ')), x!.missing.join(' | '));
  assert.match(x!.outcome.detail, /did not confirm the goal/);
});

test('a completed exploration is not a receipt check', async () => {
  const action = 'Apply coupon';
  const expected = 'Total: 18';
  for (const receipt of [expected, 'Total: 20']) {
    const pages = {
      start: { url: `${BASE}/`, controls: [action], transitions: { [action]: 'receipt' } },
      receipt: { url: `${BASE}/receipt`, text: receipt },
    };
    const job = {
      baseURL: BASE, artifacts: '/nowhere', personas: [],
      open: async () => new SiteSession({ pages }).asSession(),
    };
    const [visit] = await explore({
      ...job, goals: [goal({ goal: expected, focus: action })],
    });
    assert.ok(visit);
    assert.ok(visit.visited.includes('/receipt'));
    assert.equal(visit.outcome.verdict, 'pass');
    assert.equal(visit.outcome.cause, 'explored');
    assert.equal(visit.reached, receipt === expected);
    assert.match(visit.outcome.detail, receipt === expected
      ? /matched the goal/ : /did not confirm the goal/);
    assert.match(visit.outcome.detail, /A pass means exploration finished/);

    const [check] = await run({
      ...job, attempts: 1,
      workflows: [{ name: 'discount', description: action, expect: [`"${expected}"`] }],
    });
    assert.equal(check?.outcome.verdict, receipt === expected ? 'pass' : 'fail');
    assert.equal(check?.outcome.cause, receipt === expected ? 'succeeded' : 'expectation-not-met');
  }
});

test('a focus decides which control is pressed first', async () => {
  // The same page the goal test above uses, with one more control. Without a
  // focus the goal's own word, plan, wins; the focus names invoices, and a
  // call that named where to look is looking there first.
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['About us', 'Upgrade plan', 'Invoices'],
      links: { 'About us': '/about', 'Upgrade plan': '/upgrade', Invoices: '/invoices' },
    },
    '/about': { title: 'About', text: 'About.' },
    '/upgrade': { title: 'Upgrade', text: 'Choose a paid plan.' },
    '/invoices': { title: 'Invoices', text: 'Invoices.' },
  }, clock);

  const { journey } = await pursue(goal({ maxSteps: 4, focus: 'the invoices' }), site, clock);
  const firstClick = journey.find((m: Move) => m.kind === 'click');
  assert.equal(firstClick?.kind === 'click' ? firstClick.control : '', 'Invoices');
});

test('a focus never decides whether the goal was reached', async () => {
  // A page that says everything the focus says and nothing the goal does. If
  // the focus were judged against, this run would stop here as a success, and
  // a call could make any exploration pass by describing the page it is on.
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Invoices', text: 'Your invoices are listed below.' },
  }, clock);

  const { explorer, steps } = await pursue(goal({ maxSteps: 3, focus: 'your invoices' }), site, clock);
  assert.equal(explorer.reached, false, steps.join(' | '));
});

test('a time budget ends the run at whichever of the steps and the time runs out first', async () => {
  // Four controls that each take a second. Twenty steps would press all four;
  // two and a half seconds is spent after the third.
  const clock = new FakeClock();
  const site = new Site({
    '/': { title: 'Home', text: 'Home.', controls: ['One', 'Two', 'Three', 'Four'], costMs: 1_000 },
  }, clock);

  const { taken, steps } = await pursue(goal({ maxSteps: 20, maxMs: 2_500 }), site, clock);
  assert.equal(taken, 3, steps.join(' | '));
  assert.ok(steps.includes('The time budget of 2500 ms ran out.'), steps.join(' | '));
});

test('a control that throws is reported as unpressable and the run keeps going', async () => {
  const clock = new FakeClock();
  const message = 'locator.click: Timeout 10000ms exceeded.\n'
    + 'Call log:\n'
    + '\u001b[2m  - waiting for getByRole(button)\u001b[22m\n'
    + '\u001b[2m      - <div id="cover"></div> intercepts pointer events\u001b[22m\n';
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['Blocked', 'Elsewhere'],
      links: { Blocked: '/blocked', Elsewhere: '/elsewhere' },
      fails: { Blocked: message },
    },
    '/elsewhere': { title: 'Elsewhere', text: 'Elsewhere.' },
  }, clock);

  const { explorer, journey, steps } = await pursue(goal({ maxSteps: 10 }), site, clock);
  const finding = explorer.findings.find((f) => f.kind === 'unpressable_control');
  assert.ok(finding, `expected unpressable_control, got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(finding.control, 'Blocked');
  // The journey opens with the first page, so a step is one further along it.
  assert.deepEqual(journey[finding.step + 1], { kind: 'click', control: 'Blocked' });
  assert.equal(finding.confidence, 'high');
  assert.match(finding.detail, /<div id="cover"><\/div> intercepts pointer events/);
  assert.doesNotMatch(finding.detail, /Call log|\u001b/);
  // The blocked control is marked tried, and the run goes on to the other page.
  assert.ok(!steps.some((s) => s.includes('Blocked') && s.includes('Pressing') && s.includes('again')));
  assert.ok(journey.some((m) => m.kind === 'click' && m.control === 'Elsewhere'));
  assert.ok(journey.some((m) => m.kind === 'click' && m.control === 'Blocked'));
  assert.ok(explorer.visited.includes('/elsewhere'));
  assert.equal(explorer.findings.filter((f) => f.kind === 'unpressable_control').length, 1);
});

test('a fill that throws is reported as unpressable and does not end the run', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Form', text: 'Form.',
      fields: [{ name: 'Full name', type: 'text' }],
      controls: ['Continue'],
      links: { Continue: '/done' },
      fails: { 'fill:Full name': 'locator.fill: Element is not editable' },
    },
    '/done': { title: 'Done', text: 'Done.' },
  }, clock);

  const { explorer, journey } = await pursue(goal({ maxSteps: 10 }), site, clock);
  const finding = explorer.findings.find((f) => f.kind === 'unpressable_control');
  assert.ok(finding, `expected unpressable_control, got ${kinds(explorer.findings).join(', ')}`);
  assert.equal(finding.control, 'Full name');
  assert.ok(journey.some((m) => m.kind === 'click' && m.control === 'Continue'));
});

test('a lost page or browser still ends the run as a failure', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.', controls: ['Click'],
      fails: { Click: 'Target page, context or browser has been closed' },
    },
  }, clock);
  await assert.rejects(() => pursue(goal({ maxSteps: 3 }), site, clock),
    /Target page, context or browser has been closed/);
});

test('a link to the current address reports neither no_effect nor revisit', async () => {
  const clock = new FakeClock();
  const site = new Site({
    '/': {
      title: 'Home', text: 'Home.',
      controls: ['Home', 'Save preferences'],
      links: { Home: '/' },
    },
  }, clock);

  const { explorer, journey } = await pursue(goal({ maxSteps: 10 }), site, clock);
  assert.ok(journey.some((m) => m.kind === 'click' && m.control === 'Home'));
  assert.ok(!explorer.findings.some((f) => f.control === 'Home'),
    `the self link produced ${JSON.stringify(explorer.findings.filter((f) => f.control === 'Home'))}`);
  // A real button that changes nothing is still reported.
  assert.ok(explorer.findings.some((f) => f.kind === 'no_effect' && f.control === 'Save preferences'));
});

test('a steered run replays with the same steering', () => {
  // A finding made as a viewer on a phone that replays on the manifest's
  // defaults walks a different path, and the finding then reads as one
  // nobody can reproduce.
  const steered = goal({ steered: "--persona viewer --viewport phone --start '/a?b=1&c=2'" });
  const explored = reproduction(steered, [], 'explored');
  assert.ok(
    explored.includes("af explore --only upgrade --seed seed-one --persona viewer --viewport phone --start '/a?b=1&c=2'"),
    explored.join('\n'),
  );
  const blocked = reproduction(steered, [], 'environment-incomplete');
  assert.ok(
    blocked.includes("af explore --only upgrade --persona viewer --viewport phone --start '/a?b=1&c=2'"),
    blocked.join('\n'),
  );
  // And an unsteered run adds nothing, so the line stays the one people know.
  assert.ok(reproduction(goal(), [], 'explored').includes('af explore --only upgrade --seed seed-one'));
});

test('an exploration does not reach a different order count', async () => {
  const clock = new FakeClock();
  const shows = async (text: string) => (await pursue(goal({ goal: 'Show 3 orders' }), new Site({ '/': { title: 'Home', text } }, clock), clock)).explorer;
  const other = await shows('Show 2 orders');
  assert.equal(other.reached, false);
  // Other words do not prove that the goal cannot be reached, so the run says which one is missing.
  const [note, ...more] = goalNote(other.missing);
  assert.match(note ?? '', /Seen on no page: 3\.$/); assert.deepEqual(more, []);
  assert.match(goalNote((await shows('Show 30 orders and 3.5 stars')).missing)[0] ?? '', /Seen on no page: 3\.$/);
  assert.equal((await shows('Show 3 orders')).reached, true);
});

test('revisits keep the first visit order and offer each control once', async () => {
  const explorer = new Explorer(goal());
  const site = new Site({
    '/': { title: 'Home', text: '', controls: ['First', 'First'] },
    '/other': { title: 'Other', text: '', controls: ['Other'] },
    '/empty': { title: 'Empty', text: '' },
  }, new FakeClock());
  const home = await site.snapshot();
  explorer.observe(home, 1);
  await site.goto('/other');
  explorer.observe(await site.snapshot(), 2);
  const again = { ...home, controls: ['First', 'Second', 'First'] };
  explorer.observe(again, 3);
  await site.goto('/empty');
  const empty = await site.snapshot();
  explorer.observe(empty, 4);
  assert.deepEqual(explorer.visited, ['/', '/other', '/empty']);
  assert.deepEqual(explorer.decide(empty, 4), { kind: 'goto', url: '/' });
  const moves = [explorer.decide(again, 5), explorer.decide(again, 6)];
  assert.deepEqual(moves.map((m) => m?.kind === 'click' && m.control).sort(), ['First', 'Second']);
  assert.deepEqual(explorer.decide(again, 7), { kind: 'goto', url: '/other' });
});

test('five discovered actions compare private receipts without declaring an expectation', async () => {
  const actions = ['Discount', 'Delivery', 'Quantity', 'Checkout', 'Cancel'];
  const visit = async (changed?: string, expected?: string[]) => {
    const clock = new FakeClock();
    const path = new DecisionPath(expected);
    const screens: Record<string, Screen> = {
      '/': { title: 'Shop', text: 'Choose', controls: actions,
        links: Object.fromEntries(actions.map(action => [action, '/' + action])) },
    };
    for (const action of actions) {
      screens['/' + action] = { title: 'Receipt', text: 'Private ' + (action === changed ? 'other' : action) };
    }
    await pursue(goal(), new Site(screens, clock), clock, undefined, [], path);
    return path.events;
  };
  const saved = await visit();
  assert.equal(saved.filter(event => event.startsWith('discover click')).length, 5);
  assert.doesNotMatch(JSON.stringify(saved), /Private|Checkout|Discount/);
  assert.deepEqual(await visit(undefined, saved), saved);
  for (const action of actions) {
    const actual = await visit(action, saved);
    assert.match(actual.at(-1)!, /^screen /);
    assert.notEqual(actual.at(-1), saved[actual.length - 1]);
  }
});

test('discovery leaves a duplicate Pay label alone and goes on', async () => {
  async function visit(duplicate: boolean, expected?: readonly string[]) {
    const path = new DecisionPath(expected);
    const clock = new FakeClock();
    const site = new Site({
      '/': { title: 'Shop', text: 'Choose', controls: ['Pay', 'Delivery', 'Help'], links: { Delivery: '/delivery', Help: '/help' } },
      '/delivery': { title: 'Delivery', text: 'Two days', controls: ['Pay'] },
      '/help': { title: 'Help', text: 'Ask' },
    }, clock);
    const read = site.snapshot.bind(site);
    site.snapshot = async () => ({ ...await read(), ambiguous: duplicate ? ['Pay'] : [] });
    const clicks: string[] = [];
    const click = site.click.bind(site);
    site.click = async (control) => { clicks.push(control); await click(control); };
    const result = await pursue(goal(), site, clock, undefined, [], path);
    return { path, clicks: clicks.sort(), result };
  }
  const single = await visit(false);
  assert.ok(single.clicks.includes('Pay'));
  const duplicate = await visit(true);
  assert.equal(duplicate.result.blocked, undefined);
  assert.deepEqual(duplicate.clicks, ['Delivery', 'Help'], 'everything else is tried once');
  const { missing, findings, visited } = duplicate.result.explorer;
  assert.equal(visited.length, 3);
  assert.ok(missing.some(note => /^Did not press "Pay" on .*more than one control/.test(note)), missing.join(' | '));
  assert.ok(missing.some(note => /left untried across visited pages: 2\.$/.test(note)), missing.join(' | '));
  assert.deepEqual(findings.filter(f => f.kind === 'dead_end' && !f.url.endsWith('/help')), [], 'a page with a control is no dead end');
  assert.ok(!findings.some(f => f.kind === 'goal_unreached'), 'what was left out may lead to the goal');
  assert.ok((await visit(true, single.path.events)).path.different);
  assert.deepEqual((await visit(true, duplicate.path.events)).path.events, duplicate.path.events);
});

test('matching the goal words still reports untried choices', async () => {
  const pages = {
    start: { url: BASE + '/', controls: ['Delivery'], text: 'Upgrade the workspace to the paid plan.' },
  };
  const [result] = await explore({
    baseURL: BASE, artifacts: '/nowhere', personas: [], goals: [goal()],
    open: async () => new SiteSession({ pages }).asSession(),
  });
  assert.match(result!.outcome.detail, /matched the goal words on screen/);
  assert.match(result!.outcome.detail, /left untried across visited pages: 1/);
});

test('a hidden same-page option cannot displace a remaining visible choice', async () => {
  const { Explorer } = await import('../src/explore.ts');
  const explorer = new Explorer(goal());
  const screen = { url: BASE, title: '', text: '', controls: ['Upgrade', 'Help'], fields: [], submits: [], unnamed: 0 };
  explorer.observe(screen, 0);
  const changed = { ...screen, controls: ['Help'] };
  explorer.observe(changed, 1);
  assert.deepEqual(explorer.decide(changed, 1), { kind: 'click', control: 'Help' });
});

test('backtracking skips a page whose only remaining choice disappeared', async () => {
  const { Explorer } = await import('../src/explore.ts');
  const explorer = new Explorer(goal());
  const screen = { url: BASE, title: '', text: '', controls: ['Upgrade'], fields: [], submits: [], unnamed: 0 };
  explorer.observe(screen, 0);
  explorer.observe({ ...screen, controls: [] }, 1);
  const next = { ...screen, url: BASE + '/help', controls: [] };
  explorer.observe(next, 2);
  assert.equal(explorer.decide(next, 2), undefined);
});
