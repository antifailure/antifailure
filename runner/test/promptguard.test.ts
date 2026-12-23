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
import { callModel, prompt, type ModelConfig } from '../src/model.ts';
import { PromptGuard } from '../src/promptguard.ts';
import { run } from '../src/execute.ts';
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
  assert.equal(hide('on http://app/orders?token=abc&page=2, titled'), 'on http://app/orders?token=[hidden-1]&page=[hidden-2] titled');
  assert.equal(hide('go to /reset?code=99#access_token=zz'), 'go to /reset?code=[hidden-1]#access_token=[hidden-2]');
  assert.equal(hide('https://ada:pw@app.example.test/x'), 'https://[hidden-1]@app.example.test/x');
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
    // Two fields of the report are the page as it was, because the engine looks
    // for planted personal data in them. It reads them in memory. Nothing else
    // may hold a secret of the run. The registered values are taken out by the
    // engine, which is the one that knows them.
    const report = JSON.parse(stdout) as { results: { evidence: Record<string, unknown> }[] };
    for (const result of report.results) {
      assert.ok(JSON.stringify(result.evidence.dom).includes(SEED), 'the control: the page did show it');
      delete result.evidence.dom;
      delete result.evidence.responses;
    }
    for (const secret of [PASSWORD, SEED, code]) {
      assert.ok(!JSON.stringify(report).includes(secret), `${secret} is in the report`);
    }
  } finally {
    app.close();
    provider.close();
    rmSync(dir, { recursive: true, force: true });
  }
});

test('the guard is the only way to the provider from the entry point', () => {
  // callModel is the one function that reaches the network, so its name in
  // main.ts outside the guard would be a way around it.
  assert.equal(typeof callModel, 'function');
  const source = readFileSync(new URL('../src/main.ts', import.meta.url), 'utf8');
  assert.match(source, /const complete = guard\.wrap\(answers\);/);
  assert.equal(source.match(/\bcallModel\b/g)?.length, 3, 'imported once, recorded once, live once');
});
