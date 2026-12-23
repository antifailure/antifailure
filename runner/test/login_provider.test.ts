import { test, beforeEach, afterEach } from 'node:test';
import assert from 'node:assert/strict';
import { signIn, PROVIDER_BUTTON, type Page, type Persona } from '../src/login.ts';
import { useGate } from '../src/gate.ts';

const APP = 'http://127.0.0.1:4100';
const STAND_IN = 'https://accounts.google.com/o/oauth2/v2/auth';
const PAGE = 'Antifailure test sign in\nThis is not Google.\nowner@example.test\nSign in as owner\nCancel';
const owner: Persona = { name: 'owner', email: 'owner@example.test', login: 'google' };

/** Site is an application and a provider, as the pages they show. A control leads to
 *  an address, and an address shows a text. */
class Site implements Page {
  at = 'about:blank';
  visited: string[] = [];
  pressed: string[] = [];
  typed: string[] = [];
  readonly pages: Record<string, string>;
  readonly leads: Record<string, string>;
  constructor(pages: Record<string, string>, leads: Record<string, string>) { this.pages = pages; this.leads = leads; }

  async goto(url: string) { this.visited.push(url); this.at = this.leads[`open ${url}`] ?? url; }
  async fill(_: RegExp, value: string) { this.typed.push(value); }
  async check() { this.typed.push('a box'); }
  async has(field: RegExp) { return (this.pages[this.at] ?? '').split('\n').some((line) => line.startsWith('[') && field.test(line.slice(1, -1))); }
  async click(control: RegExp) {
    const name = (this.pages[this.at] ?? '').split('\n').find((line) => control.test(line));
    assert.ok(name, `nothing on ${this.at} is called ${control}`);
    this.pressed.push(name);
    this.at = this.leads[`${this.at} ${name}`] ?? this.leads[name] ?? this.at;
  }
  async waitForAny(patterns: readonly RegExp[]) { return patterns.find((p) => p.test(this.pages[this.at] ?? '')) ?? null; }
  async text() { return this.pages[this.at] ?? ''; }
  url() { return this.at; }
}

const doors = { [`${APP}/login`]: 'Shop\nCreate an account\nContinue with Google', [STAND_IN]: PAGE };
const go = (site: Site, persona = owner) => signIn(site, persona, { baseURL: APP, timeoutMs: 300 });

beforeEach(() => useGate({ proxy: 'http://127.0.0.1:9', own: ['127.0.0.1'] }));
afterEach(() => useGate(undefined));

test('the application is signed in to through its own button, and nothing is typed', async () => {
  const site = new Site({ ...doors, [`${APP}/home`]: 'Orders' }, { 'Continue with Google': STAND_IN, 'Sign in as owner': `${APP}/home` });
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [true, false], result.detail);
  assert.deepEqual(site.pressed, ['Continue with Google', 'Sign in as owner']);
  assert.deepEqual(site.typed, []);
});

test('a link that leads to a page with the button on it is followed to the end', async () => {
  const chooser = `${APP}/auth/signin`;
  const site = new Site({ [`${APP}/login`]: 'Shop\nSign in with Google', [chooser]: 'Sign in with Google', [STAND_IN]: PAGE, [`${APP}/home`]: 'Orders' },
    { [`${APP}/login Sign in with Google`]: chooser, 'Sign in with Google': STAND_IN, 'Sign in as owner': `${APP}/home` });
  const result = await go(site);
  assert.equal(result.ok, true, result.detail);
  assert.deepEqual(site.pressed, ['Sign in with Google', 'Sign in with Google', 'Sign in as owner']);
});

test('a link to GitHub at the foot of a page is not mistaken for the way in', async () => {
  const foot = 'Shop\nWelcome\nGitHub';
  const site = new Site({ [`${APP}/`]: foot, [`${APP}/enter`]: `Sign in with GitHub\nGitHub`, [STAND_IN]: PAGE, [`${APP}/home`]: `Orders\nGitHub` },
    { 'Sign in with GitHub': STAND_IN, 'Sign in as owner': `${APP}/home`, GitHub: 'https://github.com/acme/shop' });
  const result = await signIn(site, { ...owner, login: 'github', signInPath: '/' }, { baseURL: APP, timeoutMs: 300 });
  assert.equal(result.ok, false, 'there is only the link, and it leads away');
  assert.match(result.detail, /led to github\.com/);
  site.pressed = [];
  site.pages[`${APP}/login`] = site.pages[`${APP}/enter`]!;
  const found = await signIn(site, { ...owner, login: 'github', signInPath: '/' }, { baseURL: APP, timeoutMs: 300 });
  assert.equal(found.ok, true, found.detail);
  assert.deepEqual(site.pressed, ['Sign in with GitHub', 'Sign in as owner']);
});

test('without a gate nothing is opened', async () => {
  useGate(undefined);
  const site = new Site(doors, {});
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, true]);
  assert.match(result.detail, /could reach the real one/);
  assert.deepEqual(site.visited, []);
});

test('a page at the provider that is not the stand in ends the run before anything is typed or pressed', async () => {
  const real = 'https://accounts.google.com/v3/signin';
  const site = new Site({ ...doors, [real]: 'Sign in with Google\nSign in\nEmail or phone\nNext\nSign in as owner' }, { 'Continue with Google': real });
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, true]);
  assert.match(result.detail, /led to accounts\.google\.com, which is not Antifailure's test sign in/);
  assert.deepEqual(site.pressed, ['Continue with Google']);
  assert.deepEqual(site.typed, []);
});

test('an application that goes somewhere else by itself is not followed there', async () => {
  const site = new Site({ 'https://login.example.com/': 'Sign in with Google' }, { [`open ${APP}/login`]: 'https://login.example.com/' });
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, true]);
  assert.match(result.detail, /led to login\.example\.com/);
  assert.deepEqual(site.pressed, []);
});

test('the persona that is pressed is the one that was asked for', async () => {
  const site = new Site({ [`${APP}/login`]: 'Google', [STAND_IN]: PAGE.replace('Sign in as owner', 'Sign in as owner-two\nSign in as owner'), [`${APP}/home`]: 'Orders' },
    { Google: STAND_IN, 'Sign in as owner': `${APP}/home` });
  const result = await go(site);
  assert.equal(result.ok, true, result.detail);
  assert.deepEqual(site.pressed, ['Google', 'Sign in as owner'], 'and a button may say no more than the name of the provider');
});

test('an application that shows its button again has refused the person', async () => {
  const site = new Site(doors, { 'Continue with Google': STAND_IN, 'Sign in as owner': `${APP}/login?error=OAuthAccountNotLinked` });
  site.pages[`${APP}/login?error=OAuthAccountNotLinked`] = doors[`${APP}/login`]!;
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, false]);
  assert.match(result.detail, /showed its sign in page again.*OAuthAccountNotLinked/);
});

test('an application that stops at its own return address is reported in its own words', async () => {
  const landed = `${APP}/callback?code=one-time-code&state=one-time-state`;
  const site = new Site({ ...doors, [landed]: 'Internal Server Error' }, { 'Continue with Google': STAND_IN, 'Sign in as owner': landed });
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, false]);
  assert.match(result.detail, /It said: Internal Server Error/);
  assert.deepEqual(result.secrets, ['one-time-code', 'one-time-state']);
});

test('what the stand in could not do is said in its words, and is the environment\'s', async () => {
  const site = new Site({ ...doors, [STAND_IN]: 'Antifailure test sign in\nIt stopped here. The app sent no client_id.' }, { 'Continue with Google': STAND_IN });
  const result = await go(site);
  assert.deepEqual([result.ok, result.blocked], [false, true]);
  assert.match(result.detail, /The app sent no client_id/);
});

test('an application that goes to the provider by itself is followed', async () => {
  const site = new Site({ ...doors, [`${APP}/home`]: 'Orders' }, { [`open ${APP}/login`]: STAND_IN, 'Sign in as owner': `${APP}/home` });
  const result = await go(site);
  assert.equal(result.ok, true, result.detail);
  assert.deepEqual(site.pressed, ['Sign in as owner']);
});

test('a plain sign in that leads to the provider is pressed when there is no button for it', async () => {
  const site = new Site({ [`${APP}/`]: 'Shop\nSign in', [STAND_IN]: PAGE, [`${APP}/home`]: 'Orders' }, { 'Sign in': STAND_IN, 'Sign in as owner': `${APP}/home` });
  const result = await go(site);
  assert.equal(result.ok, true, result.detail);
});

test('a sign in button beside a password is that form\'s, and is left alone', async () => {
  const site = new Site({ [`${APP}/login`]: 'Shop\n[Password]\nSign in' }, {});
  assert.equal((await go(site)).blocked, true);
  assert.deepEqual(site.pressed, []);
});

test('no button at all is the manifest\'s to fix, and says where it looked', async () => {
  const result = await go(new Site({ [`${APP}/`]: 'Shop' }, {}));
  assert.deepEqual([result.ok, result.blocked], [false, true]);
  assert.match(result.detail, /Tried \/login, .*\/api\/auth\/signin/);
  assert.match(result.detail, /sign_in_path/);
});

test('a button that goes nowhere is the application\'s', async () => {
  const result = await go(new Site(doors, {}));
  assert.deepEqual([result.ok, result.blocked], [false, false]);
  assert.match(result.detail, /did not lead there/);
});

test('each provider\'s button is known by the names applications give it', () => {
  const names: Record<keyof typeof PROVIDER_BUTTON, string[]> = {
    google: ['Continue with Google', 'Sign in with Google', 'Log in using Google', 'Login with Google Workspace'],
    github: ['Sign in with GitHub', 'Continue with Github account'],
    oidc: ['Sign in with SSO', 'Continue with Okta', 'Log in with Acme Corp', 'Single sign-on', 'Use SSO', 'Company login', 'Sign in with Microsoft'],
  };
  for (const [provider, button] of Object.entries(PROVIDER_BUTTON)) {
    for (const [whose, list] of Object.entries(names)) {
      for (const name of list) assert.equal(button.test(`Shop\n ${name} \nmore`), whose === provider, `${provider}: ${name}`);
    }
    for (const other of ['Continue with email', 'Sign in with a passkey', 'Sign in with your password', 'Google Maps', 'We use Google to sign in', 'Star us on GitHub', 'GitHub', 'Google']) {
      assert.equal(button.test(other), false, `${provider}: ${other}`);
    }
  }
});
