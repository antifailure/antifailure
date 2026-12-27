// No secret of a run reaches a model, a recording or a log.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, readFileSync, readdirSync, rmSync } from 'node:fs';
import { createServer, type Server } from 'node:http';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execPath } from 'node:process';
import { fileURLToPath } from 'node:url';
import { answerOf, callModel, prompt, type ModelConfig, guarded } from '../src/model.ts';
import { CassetteMiss } from '../src/cassette.ts';
import { ExpectationReader } from '../src/expect.ts';
import { PromptGuard } from '../src/promptguard.ts';
import { run } from '../src/execute.ts';
import { runDesktop } from '../src/drivers/desktop.ts';
import type { AxSurface } from '../src/drivers/surface.ts';
import { surfaces } from '../src/drivers/driver.ts';
import { sessionSecrets } from '../src/sessionsecrets.ts';
import { linkSecrets } from '../src/login.ts';
import { ModelPlanner } from '../src/model.ts';
import type { InboxSource } from '../src/inbox.ts';
import { BASE, SiteSession, inboxFor } from './site_fake.ts';

const config: ModelConfig = { provider: 'anthropic', apiKey: 'not-a-real-key', model: 'test' };
const PASSWORD = 'made-up-Passw0rd&more';
const SEED = 'JBSWY3DPEHPK3PXPJBSWY3DP';
const REGISTERED = 'made-up-registered-value-77';

function guarding(...values: string[]): PromptGuard {
  const guard = new PromptGuard();
  guard.learn(values);
  return guard;
}

test('a known value is hidden in every way a page writes it', () => {
  const guard = guarding(PASSWORD);
  for (const written of [PASSWORD, PASSWORD.toUpperCase(), encodeURIComponent(PASSWORD), `"${PASSWORD}"`, `x${PASSWORD}x`]) {
    const { text } = guard.hide(`Before ${written} after`);
    assert.doesNotMatch(text, /made-up|Passw0rd|PASSW0RD/, written);
    assert.match(text, /^Before .*\[hidden-1\].* after$/);
  }
  assert.equal(guard.hide('Nothing here').text, 'Nothing here');
});

test('a value cut in two at the end of a clipped page is hidden', () => {
  const page = 'x'.repeat(4000 - 9) + PASSWORD + ' and the rest of the page';
  const sent = prompt({ name: 'w', description: 'd', expect: ['e'] }, {
    url: 'http://app/', title: '', fields: [], controls: [], submits: [], unnamed: 0, text: page,
  }, []);
  assert.match(sent, /made-up-P\n\.\.\. \(/, 'the control: the page really is cut inside the password');
  const { text } = guarding(PASSWORD).hide(sent);
  assert.doesNotMatch(text, /made-up/);
  assert.match(text, /x\[hidden-1\]\n\.\.\. \(\d+ more characters\)/);
});

test('an address keeps its shape and loses its values', () => {
  const hide = (text: string) => new PromptGuard().hide(text).text;
  assert.equal(hide('on http://app/orders?token=abc&page=2, titled'), 'on http://app/orders?token=[hidden-1]&page=[hidden-2], titled');
  assert.equal(hide('go to /reset?code=99#access_token=zz'), 'go to /reset?code=[hidden-1]#access_token=[hidden-2]');
  assert.equal(hide('https://ada:pw@app.example.test/x'), 'https://[hidden-2]@app.example.test/x');
  assert.equal(hide('http://app/v/0123456789abcdef0123456789abcdef/edit'), 'http://app/v/[hidden-1]/edit');
  assert.equal(hide('http://127.0.0.1:41234/orders/12 Save/Cancel 24/7 Ready?'), 'http://127.0.0.1:41234/orders/12 Save/Cancel 24/7 Ready?');
});

test('a control is still pressed by its name, and a value is never typed or explained', async () => {
  const guard = guarding(PASSWORD);
  const answers = async (reply: string) => {
    const complete = guard.wrap(async (sent) => {
      assert.ok(!sent.includes(PASSWORD));
      return reply;
    });
    const done = await complete(`- Copy ${PASSWORD}`, config);
    return typeof done === 'string' ? done : done.text;
  };
  assert.deepEqual(
    JSON.parse(await answers('{"action":"click","target":"Copy [hidden-1]","why":"to copy [hidden-1]"}')),
    { action: 'click', target: `Copy ${PASSWORD}`, why: 'to copy [hidden-1]' });
  // A comment on the page can ask for it. The mark is what is typed.
  assert.deepEqual(
    JSON.parse(await answers('{"action":"fill","target":"Comment","value":"[hidden-1]","why":"asked"}')),
    { action: 'fill', target: 'Comment', value: '[hidden-1]', why: 'asked' });
});

test('a name that needs escaping comes back as it was', async () => {
  const odd = 'a"b\\c-made-up';
  const done = await guarding(odd).wrap(async () => '{"action":"click","target":"[hidden-1]","why":"x"}')(`- ${odd}`, config);
  assert.equal((JSON.parse(typeof done === 'string' ? done : done.text) as { target: string }).target, odd);
});

test('a value that is escaped in part, or holds half a character, is still hidden', () => {
  assert.equal(guarding('a b&c d').hide('at /x/a%20b&c%20d/y now').text, 'at [hidden-1] now');
  const odd = guarding('made\uD800up');
  assert.doesNotMatch(odd.hide('100% of made\uFFFDup').text, /made/);
});

test('short values, ordinary words and an unset password hide nothing', () => {
  const guard = new PromptGuard();
  guard.learn([undefined, '', 'abc', 'true', 'null', '\uD800']);
  assert.equal(guard.hide('abc true null').text, 'abc true null');
});

test('what a sign in mints, and what an attempt makes up, is told to the guard', async () => {
  const learned: string[] = [];
  const artifacts = mkdtempSync(join(tmpdir(), 'af-guard-'));
  const link = `${BASE}/auth/callback?token=made-up-link-token`;
  try {
    await run({
      baseURL: BASE, artifacts, attempts: 1,
      personas: [{ name: 'member', email: 'member@example.test', login: 'magic_link' }],
      workflows: [{ name: 'home', description: 'Open it.', expect: ['Welcome.'], persona: 'member' }],
      inbox: inboxFor(link),
      learned: (values) => learned.push(...values),
      open: async () => new SiteSession({ pages: { start: { url: `${BASE}/`, text: 'Welcome.' } } }).asSession(),
    });
  } finally {
    rmSync(artifacts, { recursive: true, force: true });
  }
  assert.ok(learned.includes(link));
  assert.ok(learned.includes('made-up-link-token'));
  assert.ok(learned.some((v) => /^Antifailure-/.test(v)), learned.join(' | '));
});

async function listening(server: Server): Promise<string> {
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  return `http://127.0.0.1:${(server.address() as { port: number }).port}`;
}

/** leaky is an application that shows every secret it has, everywhere. */
function leaky(codes: string[]): Server {
  return createServer((req, res) => {
    const html = (body: string, title = 'Shop') =>
      res.writeHead(200, { 'content-type': 'text/html' }).end(`<html><head><title>${title}</title></head><body>${body}</body></html>`);
    let form = '';
    req.on('data', (c) => { form += c; });
    req.on('end', () => {
      const url = new URL(req.url ?? '/', 'http://x');
      if (url.pathname === '/login' && req.method === 'POST') {
        return html(`<h1>Enter the code</h1><form method="post" action="/code"><label>Verification code<input name="code"></label><button>Continue</button></form>`);
      }
      if (url.pathname === '/login') {
        return html(`<form method="post"><label>Email<input name="email"></label><label>Password<input type="password" name="password"></label><button>Sign in</button></form>`);
      }
      if (url.pathname === '/code') {
        codes.push(new URLSearchParams(form).get('code') ?? '');
        return html('<h1>Welcome back</h1><a href="/">Sign out</a>');
      }
      const all = [PASSWORD, SEED, codes.at(-1), REGISTERED].map((v) => (v ?? '').replace(/&/g, '&amp;'));
      return html(
        `<h1>Error: could not open the shop with ${all.join(' and ')}</h1>
         <label>Field ${all[0]}<input></label>
         <a href="/shop?key=${encodeURIComponent(PASSWORD)}&seed=${SEED}">Copy ${all[0]} ${all[3]}</a>`,
        `Shop ${all.join(' ')}`);
    });
  });
}

test('a whole run of the shipped runner sends, records and logs no secret', { timeout: 120_000 }, async () => {
  const codes: string[] = [];
  const app = leaky(codes);
  const prompts: string[] = [];
  const provider = createServer((req, res) => {
    let body = '';
    req.on('data', (c) => { body += c; });
    req.on('end', () => {
      const sent = (JSON.parse(body) as { messages: { content: string }[] }).messages[0]!.content;
      prompts.push(sent);
      // First the link whose name holds two secrets, then an error that
      // repeats the whole prompt.
      if (prompts.length > 1) return res.writeHead(500).end(`refused: ${sent}`);
      const name = /^- (Copy .*)$/m.exec(sent)?.[1];
      res.writeHead(200, { 'content-type': 'application/json' }).end(JSON.stringify({
        content: [{ type: 'text', text: JSON.stringify({ action: 'click', target: name, why: `press ${name}` }) }],
        stop_reason: 'end_turn', usage: { input_tokens: 5, output_tokens: 2 },
      }));
    });
  });
  const dir = mkdtempSync(join(tmpdir(), 'af-guard-main-'));
  const cassette = join(dir, 'cassette');
  try {
    const base = await listening(app);
    const child = spawn(execPath, ['--experimental-strip-types', fileURLToPath(new URL('../src/main.ts', import.meta.url))], {
      env: {
        ...process.env, ANTHROPIC_API_KEY: 'not-a-real-key', ANTHROPIC_BASE_URL: await listening(provider),
        AF_MODEL_CASSETTE: cassette, AF_MODEL_CASSETTE_MODE: 'record',
      },
    });
    let stdout = '';
    let stderr = '';
    child.stdout.on('data', (c) => { stdout += c; });
    child.stderr.on('data', (c) => { stderr += c; });
    child.stdin.end(JSON.stringify({
      base_url: base, artifacts: join(dir, 'artifacts'), attempts: 1, headless: true, secrets: [REGISTERED],
      personas: [{ name: 'member', email: 'member@example.test', password: PASSWORD, totpSecret: SEED, login: 'totp', signInPath: '/login' }],
      workflows: [{
        name: 'shop', description: 'Copy the key.', expect: ['Nothing on this page says this sentence'],
        persona: 'member', startPath: `/shop?password=${encodeURIComponent(PASSWORD)}`, maxSteps: 3,
      }],
    }));
    await new Promise((resolve) => child.on('close', resolve));

    assert.ok(prompts.length >= 2, `the model was asked ${prompts.length} times: ${stderr} ${stdout}`);
    const code = codes.at(-1) ?? '';
    assert.match(code, /^\d{6}$/, 'the control: the run signed in with a code');
    // The link was found and pressed although the model never saw its name.
    const pressed = prompts[1]!;
    assert.match(pressed, /The page you are on is http:\/\/[^ ]+\/shop\?key=\[hidden-\d+\]&seed=\[hidden-\d+\]/);
    assert.match(prompts[0]!, /could not open the shop with \[hidden-\d+\]/, 'the control: the page text is sent');

    const recordings = readdirSync(cassette).map((f) => readFileSync(join(cassette, f), 'utf8'));
    assert.equal(recordings.length, 1);
    const kept: Record<string, string> = { recordings: recordings.join('\n'), stderr };
    prompts.forEach((sent, i) => { kept[`prompt ${i + 1}`] = sent; });
    for (const [where, text] of Object.entries(kept)) {
      for (const secret of [PASSWORD, encodeURIComponent(PASSWORD), SEED, code, REGISTERED]) {
        assert.ok(!text.includes(secret), `${secret} is in the ${where}`);
      }
    }
    // The page as it was is in no result of a workflow: nothing reads it there. Only
    // an exploration hands it to the engine, which looks for keys in it. The control
    // that the page did show the secrets is the hidden marks in the first prompt.
    const report = JSON.parse(stdout) as { results: { evidence: Record<string, unknown> }[] };
    assert.equal(report.results.length, 1);
    for (const result of report.results) {
      assert.ok(!('dom' in result.evidence) && !('responses' in result.evidence), 'the raw page is in the result');
    }
    for (const secret of [PASSWORD, SEED, code, REGISTERED]) {
      assert.ok(!JSON.stringify(report).includes(secret), `${secret} is in the report`);
    }
  } finally {
    app.close();
    provider.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

/** Every way a page or an address can write a value. */
const WRITTEN: Readonly<Record<string, (secret: string) => string>> = {
  plain: (s) => s,
  'another case': (s) => s.toUpperCase(),
  'a component': encodeURIComponent,
  strict: (s) => encodeURIComponent(s).replace(/[!'()*]/g, (c) => `%${c.charCodeAt(0).toString(16)}`),
  'a form': (s) => new URLSearchParams({ q: s }).toString(),
  'a path': (s) => new URL(`http://app/a/${s}/b`).href,
  'a query': (s) => { const u = new URL('http://app/a'); u.searchParams.set('next', s); return u.href; },
  'escaped twice': (s) => encodeURIComponent(encodeURIComponent(s)),
  'in groups': (s) => (/^[a-z0-9]+$/i.test(s) ? s.replace(/.{4}(?=.)/g, '$& ') : s),
  'in groups with a hyphen': (s) => (/^[a-z0-9]+$/i.test(s) ? s.replace(/.{3}(?=.)/g, '$&-') : s),
};

/** shows is written apart from the guard, so the two cannot be wrong together. */
function shows(text: string, secret: string): boolean {
  const plain = (s: string) => s.toLowerCase().replace(/[ -]/g, '');
  let now = text.replace(/\+/g, ' ');
  for (let i = 0; i < 4; i++) {
    if (plain(now).includes(plain(secret))) return true;
    now = now.replace(/%([0-9a-f]{2})/gi, (_, hex: string) => String.fromCharCode(parseInt(hex, 16)));
  }
  return false;
}

const TOKEN = 'made0up1refresh2token';
const ACCESS = 'eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJtYWRlLXVwIn0.c2lnbmF0dXJlLW1hZGUtdXA';
const bundle = `base64-${Buffer.from(JSON.stringify({
  access_token: ACCESS, refresh_token: TOKEN, user: { email: 'member@example.test' },
})).toString('base64url')}`;
const HARD = ['Made up@pass w0rd&9', SEED, '482913', REGISTERED];

/** Every surface, and how to run a workflow there that asks a model. Only the
 *  ones with a function here do. A new surface, or a new place
 *  that builds a planner, fails the test below until it has a row. */
const ROWS: Readonly<Record<string, ((guard: PromptGuard, seen: string[], learned: string[]) => Promise<void>) | 'asks no model'>> = {
  web: async (guard, seen, learned) => {
    const inbox = {
      async session() {
        return { storage: 'cookie', items: [
          { kind: 'cookie', name: 'sb-auth-token.0', value: bundle.slice(0, 60) },
          { kind: 'cookie', name: 'sb-auth-token.1', value: bundle.slice(60) },
        ] };
      },
    } as unknown as InboxSource;
    await run({
      baseURL: BASE, artifacts: mkdtempSync(join(tmpdir(), 'af-guard-')), attempts: 1, inbox, model: config,
      personas: [{ name: 'member', email: 'member@example.test', login: 'session' }],
      workflows: [{ name: 'w', description: 'Look.', expect: ['Nothing says this'], persona: 'member', maxSteps: 1 }],
      learned: (values) => { learned.push(...values); guard.learn(values); },
      complete: guard.wrap(async (sent) => { seen.push(sent); return '{"action":"stuck","why":"x"}'; }),
      open: async () => {
        const session = new SiteSession({ pages: { start: { url: `${BASE}/`, text: '' } } }).asSession();
        const page = session.page();
        return Object.assign(session, {
          page: () => ({ ...page, async installSession() {} }),
          snapshot: async () => leakyPage([...HARD, ...learned, TOKEN, ACCESS]),
        });
      },
    });
  },
  desktop: async (guard, seen, learned) => {
    await runDesktop({
      app: { kind: 'electron', executablePath: 'unused' }, model: config, attempts: 1, settle: { budgetMs: 0 },
      workflows: [{ name: 'w', description: 'Look.', expect: ['Nothing says this'], maxSteps: 1 }],
      learned: (values) => { learned.push(...values); guard.learn(values); },
      complete: guard.wrap(async (sent) => { seen.push(sent); return '{"action":"stuck","why":"x"}'; }),
      open: async () => ({
        async snapshot() { return leakyPage([...HARD, ...learned]); },
        async fill() {}, async check() {}, async click() {}, async close() {},
      }) as unknown as AxSurface,
    });
  },
  terminal: 'asks no model',
  ios: 'asks no model',
  android: 'asks no model',
  exploration: 'asks no model',
  'interface inspection': 'asks no model',
  'access probe': 'asks no model',
};

function leakyPage(secrets: readonly string[]) {
  const all = secrets.flatMap((s) => Object.values(WRITTEN).map((write) => write(s)));
  // Short, so that nothing is cut off by the limit on a page's text.
  return {
    url: `http://app/p?x=${encodeURIComponent(secrets[0]!)}`, title: all.join(' '), text: secrets.join('\n'),
    fields: all.map((name) => ({ name: `Field ${name}`, type: 'text', filled: true, required: false })),
    controls: secrets.map((s) => `Copy ${s}`), submits: [], unnamed: 0,
  };
}

test('no surface lets a model see a secret, however the page writes it', async (t) => {
  assert.deepEqual(Object.keys(ROWS).filter((s) => !/exploration|inspection|probe/.test(s)).sort(), [...surfaces()].sort());
  const src = fileURLToPath(new URL('../src/', import.meta.url));
  const planners = readdirSync(src, { recursive: true, encoding: 'utf8' }).filter((f) => f.endsWith('.ts'))
    .filter((f) => /new (?:ModelPlanner|ExpectationReader)\(|\bcallModel\(/.test(readFileSync(join(src, f), 'utf8'))).map((f) => f.replaceAll('\\', '/'));
  assert.deepEqual(planners.sort(), ['drivers/desktop.ts', 'execute.ts', 'model.ts'], 'a new place that asks a model needs a row here');

  for (const [surface, ask] of Object.entries(ROWS)) {
    if (ask === 'asks no model') continue;
    await t.test(surface, async () => {
      const guard = guarding(...HARD);
      const seen: string[] = [];
      const learned: string[] = [];
      await ask(guard, seen, learned);
      assert.ok(seen.length >= 1, 'the model was asked');
      assert.ok(learned.some((v) => v.startsWith('Antifailure-')), 'the made up password was told');
      const secrets = [...HARD, ...learned, ...(surface === 'web' ? [TOKEN, ACCESS] : [])];
      for (const secret of secrets) {
        for (const [form, write] of Object.entries(WRITTEN)) {
          assert.ok(shows(write(secret), secret), `the control: ${form} shows ${secret}`);
        }
        for (const sent of seen) assert.ok(!shows(sent, secret), `${secret} is in a prompt`);
      }
      assert.match(seen[0]!, /Copy \[hidden-\d+\]/);
    });
  }
});

test('a key nobody registered is known by its shape', () => {
  const guard = new PromptGuard();
  // Put together here, so that no scanner takes this file for a leak.
  const keys = [['sk', 'live', 'abcdefghijklmnop1234'].join('_'), ACCESS, `AKIA${'ABCDEFGH12345678'}`];
  for (const key of keys) {
    const { text } = guard.hide(`Your new key: ${key} (copy it now)`);
    assert.equal(text, 'Your new key: [hidden-1] (copy it now)');
  }
  assert.equal(guard.hide('postgres://app:hunter22@db:5432/x').text, 'postgres://app:[hidden-1]@db:5432/x');
  const body = 'QUJDREVGR0hJSktMTU5PUFFSU1RVVldYWVo'.repeat(2);
  const pem = `-----BEGIN PRIVATE KEY-----\n${body}\n${body}`;
  assert.equal(guard.hide(`${pem}\n-----END PRIVATE KEY-----\nDone`).text, '[hidden-1]\nDone');
  assert.equal(guard.hide(`${pem}\n... (900 more characters)\nAnswer with JSON`).text,
    '[hidden-1]\n... (900 more characters)\nAnswer with JSON', 'a key whose end is cut off');
  assert.equal(guard.hide('Order 1234567 for Ada, 14 May 2026, $1,240.50').text, 'Order 1234567 for Ada, 14 May 2026, $1,240.50');
});

test('a session gives up every credential inside it, and nothing ordinary', () => {
  const doc = { access_token: ACCESS, refresh_token: TOKEN, token_type: 'bearer', expires: '2026-12-22T10:00:00Z',
    user: { email: 'member@example.test', name: 'Member', page: 'https://app.example.test/x1' } };
  const json = JSON.stringify(doc);
  const wrapped = [json, encodeURIComponent(json), `base64-${Buffer.from(json).toString('base64')}`,
    Buffer.from(json).toString('base64url'), JSON.stringify(json), encodeURIComponent(JSON.stringify([ACCESS, TOKEN]))];
  for (const value of wrapped) {
    const found = sessionSecrets([{ kind: 'cookie', name: 'auth', value }]);
    assert.ok(found.includes(ACCESS), value.slice(0, 30));
    assert.ok(found.includes(TOKEN), value.slice(0, 30));
    for (const ordinary of ['member@example.test', 'Member', '2026-12-22T10:00:00Z', 'https://app.example.test/x1']) {
      assert.ok(!found.includes(ordinary), `${ordinary} was taken for a credential`);
    }
  }
  assert.deepEqual(sessionSecrets([{ kind: 'cookie', name: 'theme', value: 'dark' }]), ['dark']);
  // Nothing hostile in a session may stop a sign in.
  sessionSecrets([{ kind: 'cookie', name: 'x', value: '%E0%A4%A' }, { kind: 'cookie', name: 'y', value: '{"a":' }]);
  const deep = 50_000;
  sessionSecrets([{ kind: 'cookie', name: 'z', value: `${'['.repeat(deep)}1${']'.repeat(deep)}` }]);
});

test('a token in the path of a sign in link is known', () => {
  const found = linkSecrets('http://app/auth/confirm/k7abc9/now?type=signup');
  assert.ok(found.includes('k7abc9'));
  assert.ok(!found.includes('confirm') && !found.includes('now'));
});

test('a name that is not on the page is reported with its mark', async () => {
  const guard = guarding(PASSWORD);
  const complete = guard.wrap(async () => '{"action":"click","target":"Delete [hidden-1]","why":"x"}');
  const action = await new ModelPlanner(config, complete).next(
    { name: 'w', description: 'd', expect: ['e'] },
    { url: 'http://app/', title: PASSWORD, fields: [], controls: ['Home'], submits: [], unnamed: 0, text: '' }, []);
  assert.equal(action.kind, 'stuck');
  assert.match(action.why, /asked to press "Delete \[hidden-1\]", which is not on this page/);
  assert.ok(!action.why.includes(PASSWORD));
});

test('what the task itself says can be typed, and no other value can', async () => {
  const LINK = 'https://shop.example.test/sale?from=mail';
  const typed: string[] = [];
  const page = { url: 'http://app/', title: '', controls: ['Shorten'], submits: ['Shorten'], unnamed: 0, text: `Signed in with ${PASSWORD}`,
    fields: [{ name: 'Link', type: 'text', filled: false, required: false }] };
  const surface = {
    async snapshot() { return page; }, async fill(_: unknown, value: string) { typed.push(value); },
    async check() {}, async click() {}, async close() {},
  };
  const answers = (sent: string) => {
    const link = /Shorten (\S+)/.exec(sent)![1]!;
    const word = /Signed in with (\S+)/.exec(sent)![1]!;
    assert.ok(!sent.includes(PASSWORD) && !sent.includes('from=mail'), 'the control: the model sees neither');
    return JSON.stringify({ action: 'fill', target: 'Link', value: typed.length === 0 ? link : word, why: 'x' });
  };
  const workflows = [{ name: 'w', description: `Shorten ${LINK} for me.`, expect: ['Nothing says this'], maxSteps: 2 }];
  const guard = guarding(PASSWORD);
  await runDesktop({
    app: { kind: 'electron', executablePath: 'unused' }, model: config, attempts: 1, settle: { budgetMs: 0 }, workflows,
    complete: guard.wrap(async (sent) => answers(sent)), open: async () => surface as unknown as AxSurface,
  });
  assert.equal(typed[0], LINK);
  assert.match(typed[1]!, /^\[hidden-\d+\]$/, 'a page could otherwise have the password typed into a field');

  // The same through a browser, whose workflows are carried out elsewhere.
  typed.length = 0;
  await run({
    baseURL: BASE, artifacts: mkdtempSync(join(tmpdir(), 'af-guard-')), attempts: 1, model: config, personas: [], workflows,
    complete: guard.wrap(async (sent) => answers(sent)),
    open: async () => {
      const session = new SiteSession({ pages: { start: { url: `${BASE}/`, text: '' } } }).asSession();
      const real = session.page();
      return Object.assign(session, { page: () => ({ ...real, async fill(_: unknown, value: string) { typed.push(value); } }), snapshot: async () => page });
    },
  });
  assert.equal(typed[0], LINK);
});

// What an honest model does with a task: it types the words that follow `after`, as
// it sees them, without the punctuation of the sentence, which it sees as well.
const typing = async (task: string, after: string, field: string, known: string[] = [], type = 'text') => {
  const guard = guarding(...known);
  const sent = `The task: ${task}\n\nFields you can fill (by exact name):\n- ${field} (${type})`;
  const answer = answerOf(await guard.wrap(async (text) => {
    const words = /^The task: (.*)$/m.exec(text)![1]!;
    return JSON.stringify({ action: 'fill', target: field, value: words.slice(words.indexOf(after) + after.length).split(/ (?:as|in|now|for|and|into)\b|\s?[,)](?:\s|$)/)[0]!.replace(/[.,;:!?)]+$/, ''), why: 'x' });
  })(sent, { ...config, task }));
  return (JSON.parse(answer.text) as { value: string }).value;
};

test('what the task says is typed letter for letter, without the full stop of the sentence', async () => {
  const LINK = 'https://shop.example.test/sale?from=mail';
  for (const task of [`Shorten ${LINK} for me.`, `Shorten ${LINK}.`, `Shorten ${LINK}, then copy the short one.`, `Shorten the link (${LINK}) and copy it.`]) assert.equal(await typing(task, task.includes('(') ? '(' : 'Shorten ', 'Long link'), LINK, task);
  assert.equal(await typing('Paste https://shop.example.test/sale?from=mail&to=shop.', 'Paste ', 'Anything'), 'https://shop.example.test/sale?from=mail&to=shop');
  assert.equal(await typing('Paste https://shop.example.test/orders/1234567.', 'Paste ', 'Anything'), 'https://shop.example.test/orders/1234567');
  assert.equal(await typing(`Paste https://shop.example.test/in?next=/welcome/${PASSWORD}/start now`, 'Paste ', 'Link', [PASSWORD]), `https://shop.example.test/in?next=/welcome/${PASSWORD}/start`);
  assert.equal(await typing('Set a new password: Correct-Horse-2026.', 'password: ', 'New password'), 'Correct-Horse-2026');
  assert.equal(await typing('Type a$&b.*c$1(x"y\\\\z as the old password', 'Type ', 'Old password', ['a$&b.*c$1(x"y\\\\z']), 'a$&b.*c$1(x"y\\\\z');
});

test('a password the task says is typed where one belongs, and nowhere else', async () => {
  const old = `Type ${PASSWORD} as the old password`;
  for (const field of ['Current password', 'Passphrase', 'API key', 'Webhook secret']) assert.equal(await typing(old, 'Type ', field, [PASSWORD]), PASSWORD, field);
  assert.equal(await typing(old, 'Type ', 'Kennwort', [PASSWORD], 'password'), PASSWORD, 'its kind says it too');
  for (const field of ['Comment', 'Display name', 'Keyword', 'Discount']) assert.equal(await typing(old, 'Type ', field, [PASSWORD]), '[hidden-1]', `${field}: a comment on the page could have asked for it`);
  for (const address of ['postgres://app:letmein@db.example.test/shop', 'https://demo:letmein@shop.example.test/feed.xml']) {
    const task = `Connect ${address} as a source`; 
    for (const field of ['Connection string', 'Database URL', 'Feed address']) assert.equal(await typing(task, 'Connect ', field), address, field);
    assert.ok(!(await typing(task, 'Connect ', 'Comment')).includes('letmein'), 'not even inside of its address');
  }
});

test('what the task says is still kept from the model when a page prints it', async () => {
  const config_ = (task: string) => ({ ...config, task }); const seen: string[] = [];
  const guard = guarding(); const ask = guard.wrap(async (text) => { seen.push(text); return '{}'; });
  await ask('Saved. Correct-Horse-2026 is in use.', config_('Set the webhook secret: Correct-Horse-2026 and save it'));
  await ask('User app, password letmein', config_('Connect postgres://app:letmein@db.example.test/shop as a source'));
  assert.ok(!seen.join().includes('Correct-Horse-2026') && !seen.join().includes('letmein'), seen.join('\n'));
  // An ordinary word after "password:" stays one on every other page.
  await ask('Your confirmation is on its way.', config_('Change the password: confirmation comes by mail'));
  assert.match(seen.at(-1)!, /Your confirmation is/);
});

test('a mark from an earlier step stands for nothing now', async () => {
  let seen = '';
  const answer = answerOf(await guarding(PASSWORD).wrap(async (text) => { seen = text; return JSON.stringify({ action: 'fill', target: 'Password', value: '[hidden-1]', why: 'x' }); })(
    `What you have already done:\nfill: typed [hidden-1] and [hidden-2]\nVisible text: ${PASSWORD}`, { ...config, task: `Sign in with ${PASSWORD}` }));
  assert.match(seen, /typed \[hidden\] and \[hidden\]\nVisible text: \[hidden-1\]$/); assert.equal((JSON.parse(answer.text) as { value: string }).value, PASSWORD);
});

test('the guard is the only way to the provider from the entry point', () => {
  // callModel is the one function that reaches the network, so its name in
  // main.ts outside the guard would be a way around it.
  assert.equal(typeof callModel, 'function');
  const source = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  assert.match(source, /const complete = guard\.wrap\(answers\);/);
  assert.equal(source.match(/\bcallModel\b/g)?.length, 3, 'imported once, recorded once, live once');
});

test('a quote is matched as it is shown, and printed without the value', async () => {
  const guard = new PromptGuard();
  guard.learn(['made0up1pass2word']);
  const line = 'Release 9 is live for made0up1pass2word';
  const answer = (verdict: string, quote: string) =>
    guard.wrap(async (p) => p.startsWith('You check a claim')
      ? (p.includes('Not Release') ? 'VERDICT: false' : 'VERDICT: true')
      : JSON.stringify({ answers: [{ n: 1, answer: verdict, quotes: [quote] }] }));
  const met = await new ExpectationReader(config, answer('met', 'live for [hidden-1]')).read([line], line);
  assert.equal(met.judgement, 'met', met.answers[0]?.why);
  assert.equal(met.answers[0]?.expectation, 'Release 9 is live for [hidden-1]');
  assert.doesNotMatch(JSON.stringify(met), /made0up1pass2word/);
  const no = await new ExpectationReader(config, answer('met', '[hidden-1]')).read(['The release is live'], `Not ${line}`);
  assert.equal(no.judgement, 'unclear');
  assert.doesNotMatch(JSON.stringify(no), /Not Release|made0up1pass2word/);
});

test('what a provider says when it refuses is short, and holds no key and no secret', async () => {
  const guard = new PromptGuard();
  guard.learn(['made0up1pass2word']);
  const server = createServer((_, res) => res.writeHead(401).end(`bad key plain-key-value for made0up1pass2word\n${'x'.repeat(5000)}`));
  const baseURL = await listening(server);
  try {
    for (const provider of ['anthropic', 'openai'] as const) {
      const asked = guard.wrap(callModel)('hello', { ...config, provider, baseURL, apiKey: 'plain-key-value' });
      await assert.rejects(async () => asked, (err: Error) => {
        assert.equal(err.message, 'The provider refused the request (HTTP 401).');
        assert.ok(err.message.length < 250, String(err.message.length));
        return true;
      });
    }
  } finally {
    server.close();
  }
  // A recording that is not there is said as it is, because it names what to do.
  const missing = new CassetteMiss('k', '/x', 1);
  await assert.rejects(async () => guard.wrap(async () => { throw missing; })('hello', config), (err) => err === missing);
});

test('a run that names a model and no function to ask with is refused', () => {
  assert.throws(() => guarded(undefined), /keeps secrets back/);
});

for (const [kind, input, echoed] of [
  ['outer spaces', '   example@42!   ', 'example@42!'],
  ['one line', 'first-value\r\nsecond-value\nthird-value', 'second-value'],
  ['wrapped whitespace', 'first   value 42!', 'first\n  value\t42!'],
  ['collapsed lines', 'red\r\nblue', 'red blue'],
  ['wrapped cut', 'north  west!42', 'north\nwest!\n[24 characters left out here]\nend'],
] as const) {
  test('typed guard ' + kind, () => {
    const guard = new PromptGuard();
    guard.wrap(async () => '').typed!(input);
    const shown = guard.hide(echoed).text;
    assert.equal(shown, kind === 'wrapped cut' ? '[hidden-1]\n[24 characters left out here]\nend' : '[hidden-1]');
  });
}

test('typed guard short values keep surrounding words readable', () => {
  const guard = new PromptGuard();
  const complete = guard.wrap(async () => '');
  for (const v of ['a', 'on', 'cat', ' ', '\n']) complete.typed!(v);
  assert.equal(guard.hide('catalog online data a on cat').text, 'catalog online data [hidden-1] [hidden-2] [hidden-3]');
});

test('an answer made to keep the guard searching is given back at once', async () => {
  const guard = new PromptGuard();
  guard.wrap(async () => '').typed!('first-value');
  const ask = async (answer: string) => answerOf(await guard.wrap(async () => answer)('The screen shows first-value.', config)).text;
  const slow = `{"quote":[""${'\t""'.repeat(28)}`;
  const from = performance.now();
  assert.equal(await ask(slow), slow);
  assert.ok(performance.now() - from < 1000);
  assert.equal(await ask('{"quotes":[ "[hidden-1]" , "b" ]}'), '{"quotes":[ "first-value" , "b" ]}');
});
