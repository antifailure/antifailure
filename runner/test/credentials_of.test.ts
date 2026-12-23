// The second factor seed is one of the values a report must never carry.
//
// credentialsOf lists what a persona holds that is taken out of everything a
// run writes down. The failure that earned this file: with the seed dropped from
// that list the runner's tests stayed green, because none of them put a seed
// where a report could pick it up. The code a seed makes is good for half a
// minute. The seed makes every code after it, so a report that carries it hands
// over the second factor for good.
//
// The sign in itself does not read this list, so a sign in with a second factor
// goes on working while its seed is written down. Only what is reported shows it.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { run } from '../src/execute.ts';
import { explore } from '../src/explore.ts';
import { accessProbe } from '../src/access.ts';
import { credentialsOf, type Persona } from '../src/login.ts';
import { decodeSecret } from '../src/totp.ts';
import { BASE, SiteSession, everyString } from './site_fake.ts';

// Letters only, so that no rule about the shape of a token removes it. It is
// removed because the run knows it, or it is not removed.
const SEED = 'SECONDFACTORSEED';
const PASSWORD = 'hunter-two-pass';

const withSecondFactor: Persona = {
  name: 'admin', email: 'admin@example.test', password: PASSWORD, login: 'totp', totpSecret: SEED,
};
const withoutSecondFactor: Persona = {
  name: 'member', email: 'member@example.test', password: PASSWORD, login: 'password',
};

test('the seed in these tests is one a second factor accepts', () => {
  assert.equal(decodeSecret(SEED).length, 10);
});

test('an account with a second factor lists its seed among its credentials', () => {
  assert.deepEqual(credentialsOf(withSecondFactor), ['admin@example.test', PASSWORD, SEED]);
});

test('an account without a second factor lists what it has and nothing empty', () => {
  assert.deepEqual(credentialsOf(withoutSecondFactor), ['member@example.test', PASSWORD]);
  // An engine that sends the field with nothing in it. An empty value in the
  // list is a value found in every string.
  assert.deepEqual(credentialsOf({ ...withoutSecondFactor, totpSecret: '' }), ['member@example.test', PASSWORD]);
});

test('an account texted its code lists its number, and the seed beside it when it has both', () => {
  const texted: Persona = { name: 'ops', email: 'ops@example.test', phone: '+15550100', login: 'sms_code' };
  assert.deepEqual(credentialsOf(texted), ['ops@example.test', '+15550100']);
  assert.deepEqual(credentialsOf({ ...texted, totpSecret: SEED }), ['ops@example.test', '+15550100', SEED]);
});

/** A site that leaves the browser on the page where a second factor is set up,
 *  whose address holds the seed, and shows nothing that says the sign in worked.
 *  What the sign in then reports names that address. */
function enrolmentPage(): SiteSession {
  return new SiteSession({ pages: { start: { url: `${BASE}/enrol/${SEED}` } }, settles: false });
}

/** What each kind of run writes down, signed in as the persona. */
const RUNS: Record<string, (persona: Persona, artifacts: string) => Promise<unknown>> = {
  'a workflow': (persona, artifacts) => run({
    baseURL: BASE, artifacts, personas: [persona], attempts: 1, headless: true,
    workflows: [{ name: 'checkout', description: 'Check out.', expect: ['"Welcome."'], persona: persona.name }],
    open: async () => enrolmentPage().asSession(),
  }),
  'an exploration': (persona, artifacts) => explore({
    baseURL: BASE, artifacts, personas: [persona], headless: true,
    goals: [{ name: 'checkout', goal: 'Find the details.', seed: 'seed-1', persona: persona.name, startPath: '/', maxSteps: 2 }],
    open: async () => enrolmentPage().asSession(),
  }),
  'an access probe': (persona, artifacts) => accessProbe({
    baseURL: BASE, artifacts, personas: [persona],
    objects: [{
      route: '/api/orders/{id}', id: '1001', objectClass: "another customer's order",
      canary: 'ALICE-ORDER-CANARY', owner: { user: 'alice' },
    }],
    open: async () => enrolmentPage().asSession(),
  }),
};

for (const [what, report] of Object.entries(RUNS)) {
  test(`${what} signed in with a second factor does not report the seed`, async () => {
    const artifacts = mkdtempSync(join(tmpdir(), 'af-credentials-'));
    try {
      const strings = everyString(JSON.parse(JSON.stringify(await report(withSecondFactor, artifacts))));
      assert.ok(strings.some((s) => s.includes('/enrol/')), 'the address was not reported, so nothing was tested');
      for (const text of strings) assert.ok(!text.includes(SEED), `the report carries the seed in: ${text}`);
    } finally {
      rmSync(artifacts, { recursive: true, force: true });
    }
  });

  test(`${what} signed in without a second factor still reports the same address whole`, async () => {
    // The same word is no secret of this account. This is also what shows that
    // the word reaches the report when nothing takes it out.
    const artifacts = mkdtempSync(join(tmpdir(), 'af-credentials-'));
    try {
      const strings = everyString(JSON.parse(JSON.stringify(await report(withoutSecondFactor, artifacts))));
      assert.ok(strings.some((s) => s.includes(`/enrol/${SEED}`)), JSON.stringify(strings));
      for (const text of strings) assert.ok(!text.includes(PASSWORD), `the report carries the password in: ${text}`);
    } finally {
      rmSync(artifacts, { recursive: true, force: true });
    }
  });
}
