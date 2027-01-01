// Finding a field by the name a page gives it, in a real browser.
//
// There were two readings of what a field is called. The planner read a label,
// then the placeholder, then the name attribute, and decided what to type.
// Typing then looked the name up a second way, by label alone, against the
// label's raw text. So a field with only a placeholder was offered, chosen, and
// failed after thirteen seconds, and a label wrapped around its field, whose
// text ends in a space, was found only after three seconds of waiting for an
// exact match that could not come. Every sign in on such a form paid that
// twice, and a form with no labels at all was reported as no sign-in form.
//
// Each shape here is one people write. Both callers are asked for each: the
// planner, with the name the snapshot gave it, and a sign in, with its pattern.

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { createServer, type Server } from 'node:http';
import type { AddressInfo } from 'node:net';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Session } from '../src/browser.ts';
import { anchored } from '../src/workflow.ts';
import { FIELD, signIn, type Persona } from '../src/login.ts';

const browserMissing = await (async () => {
  try {
    const { chromium } = await import('playwright');
    const browser = await chromium.launch({ headless: true });
    await browser.close();
    return false;
  } catch {
    return 'no browser is installed here';
  }
})();

let server: Server;
let base = '';
/** What each path answers with. A path that is not here is a 404. */
let pages: Record<string, string> = {};
let artifacts = '';
let session: Session;

before(async () => {
  if (browserMissing) return;
  server = createServer((req, res) => {
    let body = '';
    req.on('data', (chunk) => { body += chunk; });
    req.on('end', () => {
      const path = new URL(req.url ?? '/', 'http://x').pathname;
      if (req.method === 'POST') {
        const ok = new URLSearchParams(body).get('password') === 'correct horse';
        res.writeHead(303, { location: ok ? '/home' : path });
        res.end();
        return;
      }
      const page = pages[path];
      res.writeHead(page === undefined ? 404 : 200, { 'content-type': 'text/html' });
      res.end(`<!doctype html><title>t</title><body>${page ?? 'Not found'}</body>`);
    });
  });
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', resolve));
  base = `http://127.0.0.1:${(server.address() as AddressInfo).port}`;
  artifacts = mkdtempSync(join(tmpdir(), 'af-fields-'));
  session = await Session.open({ artifacts, headless: true });
});

after(async () => {
  if (browserMissing) return;
  await session.close('fields');
  server.closeAllConnections();
  server.close();
  rmSync(artifacts, { recursive: true, force: true });
});

/** The most a field that is on the page may take to type into. Every one of
 *  these took three seconds or more, or failed, and none needs a tenth of it. */
const PROMPT_MS = 1_500;

/** typed types into the field and says which field the page now shows filled,
 *  by name, and how long it took. */
async function typed(field: RegExp): Promise<{ id: string; ms: number }> {
  const at = Date.now();
  await session.page().fill(field, 'typed here');
  const ms = Date.now() - at;
  const filled = (await session.snapshot()).fields.filter((f) => f.filled && f.type !== 'checkbox');
  return { id: filled.map((f) => f.name).join(' and '), ms };
}

const SHAPES: Record<string, { readonly html: string; readonly name: string }> = {
  'a label that points at it': {
    html: '<label for="e">Email</label><input id="e">', name: 'Email',
  },
  'a label wrapped around it': {
    html: '<label>Email <input></label>', name: 'Email',
  },
  'a label wrapped around it over several lines': {
    html: '<label>\n    Email\n    <input>\n  </label>', name: 'Email',
  },
  'a label with the star of a required field': {
    html: '<label for="e">Email <span>*</span></label><input id="e">', name: 'Email *',
  },
  'a label that ends in a colon': {
    html: '<label for="e">Email:</label><input id="e">', name: 'Email:',
  },
  'an aria-label': {
    html: '<input aria-label="Email">', name: 'Email',
  },
  'another element that aria-labelledby points at': {
    html: '<span id="l">Email</span><input aria-labelledby="l" placeholder="you@company.com">', name: 'Email',
  },
  'a placeholder and nothing else': {
    html: '<input placeholder="Email">', name: 'Email',
  },
  'a title and nothing else': {
    html: '<input title="Email">', name: 'Email',
  },
  'the name it is submitted under and nothing else': {
    html: '<input name="email">', name: 'email',
  },
  'a placeholder that is an example, on a field submitted as email': {
    html: '<input type="text" name="email" placeholder="you@company.com">', name: 'you@company.com',
  },
};

for (const [shape, { html, name }] of Object.entries(SHAPES)) {
  test(`a field named by ${shape} is read, and found by both callers at once`, { skip: browserMissing }, async () => {
    pages = { '/': html };
    for (const [caller, pattern] of [['the planner', undefined], ['a sign in', FIELD.email]] as const) {
      await session.page().goto(`${base}/`);
      const read = (await session.snapshot()).fields.map((f) => f.name);
      assert.deepEqual(read, [name], 'the name the planner is given');
      const { id, ms } = await typed(pattern ?? anchored(name));
      assert.equal(id, name, `${caller} typed into another field`);
      assert.ok(ms < PROMPT_MS, `${caller} took ${ms} ms to find a field that was on the page`);
    }
  });
}

test('the field with exactly the name wins over one that only contains it', { skip: browserMissing }, async () => {
  // In this order on the page, so the first match is the wrong one.
  pages = { '/': '<label>Email me about new features <input></label><label for="e">Email</label><input id="e">' };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.email)).id, 'Email');
});

test('a label wins over a placeholder that says the same', { skip: browserMissing }, async () => {
  pages = { '/': '<input placeholder="Email"><label for="e">Email address</label><input id="e">' };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.email)).id, 'Email address');
});

test('a field that arrives late is still preferred by its exact name', { skip: browserMissing }, async () => {
  // The loose match is on the page from the start and the exact one a moment
  // later, which is a form that renders after its page.
  pages = {
    '/': '<label>Email me about new features <input></label><div id="d"></div>'
      + '<script>setTimeout(() => { d.innerHTML = \'<label for="e">Email</label><input id="e">\' }, 150)</script>',
  };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.email)).id, 'Email');
});

test('a button that says password is not the password field', { skip: browserMissing }, async () => {
  pages = {
    '/': '<button type="button" aria-label="Show password">eye</button>'
      + '<label for="p">Password (at least 8 characters)</label><input id="p" type="password">',
  };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.password)).id, 'Password (at least 8 characters)');
});

test('a checkbox that mentions the name is not typed into', { skip: browserMissing }, async () => {
  pages = {
    '/': '<label><input type="checkbox"> Email me a copy</label><input placeholder="Your email address">',
  };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.email)).id, 'Your email address');
});

test('a hidden copy of the form is passed over', { skip: browserMissing }, async () => {
  pages = {
    '/': '<div style="display:none"><label for="a">Email</label><input id="a"></div>'
      + '<label for="b">Email</label><input id="b">',
  };
  await session.page().goto(`${base}/`);
  const { id, ms } = await typed(FIELD.email);
  assert.equal(id, 'Email');
  assert.ok(ms < PROMPT_MS, `took ${ms} ms`);
});

test('a field inside a web component is read and typed into', { skip: browserMissing }, async () => {
  pages = {
    '/': '<af-field></af-field><script>customElements.define("af-field", class extends HTMLElement {'
      + 'constructor() { super(); this.attachShadow({ mode: "open" }).innerHTML ='
      + ' \'<label for="e">Email</label><input id="e">\'; } })</script>',
  };
  await session.page().goto(`${base}/`);
  assert.deepEqual((await session.snapshot()).fields.map((f) => f.name), ['Email']);
  assert.equal((await typed(FIELD.email)).id, 'Email');
});

test('a field that is replaced while it is being typed into is typed into again', { skip: browserMissing }, async () => {
  // A framework that hydrates a served form swaps the element that was there.
  pages = {
    '/': '<div id="d"><label for="e">Email</label><input id="e" disabled></div>'
      + '<script>setTimeout(() => { d.innerHTML = \'<label for="e">Email</label><input id="e">\' }, 400)</script>',
  };
  await session.page().goto(`${base}/`);
  assert.equal((await typed(FIELD.email)).id, 'Email');
});

test('a field in a disabled fieldset is not offered until it opens', { skip: browserMissing }, async () => {
  pages = { '/': '<fieldset disabled><label for="e">Email</label><input id="e"></fieldset>' };
  await session.page().goto(`${base}/`);
  assert.deepEqual((await session.snapshot()).fields, []);
});

test('a field that is not there is an error that counts what is, and names none of it', { skip: browserMissing, timeout: 60_000 }, async () => {
  pages = { '/': '<label for="u">Member number</label><input id="u"><label for="p">Passphrase</label><input id="p">' };
  await session.page().goto(`${base}/`);
  await assert.rejects(session.page().fill(FIELD.email, 'owner@example.test'), (err: Error) => {
    // The reason a sign in reports is read out of this shape.
    assert.match(err.message, /Timeout \d+ms exceeded/);
    assert.match(err.message, /no field on the page is called .*that it has: 2\./);
    assert.doesNotMatch(err.message, /Member number|Passphrase/, 'a label can hold a telephone number');
    assert.doesNotMatch(err.message, /owner@example\.test/, 'the value is not part of the reason');
    return true;
  });
});

const owner: Persona = {
  name: 'owner', email: 'owner@example.test', password: 'correct horse', login: 'password',
};

const NEWSLETTER = '<h1>Acme</h1><a href="/login">Log in</a>'
  + '<footer><form method="post"><input name="email" placeholder="Email address"><button>Subscribe</button></form></footer>';
const HOME = '<h1>Projects</h1><a href="/out">Sign out</a>';

for (const [shape, form] of Object.entries({
  'placeholders only': '<input name="email" placeholder="Email"><input name="password" type="password" placeholder="Password">',
  'placeholders that are examples': '<input name="email" placeholder="you@company.com"><input name="password" type="password" placeholder="********">',
  'labels wrapped around the fields': '<label>Email <input name="email"></label><label>Password <input name="password" type="password"></label>',
})) {
  test(`a sign-in form with ${shape} is found past a newsletter box, and signed in to`, { skip: browserMissing }, async () => {
    pages = { '/': NEWSLETTER, '/login': `<form method="post">${form}<button>Sign in</button></form>`, '/home': HOME };
    const result = await signIn(session.page(), owner, { baseURL: base, signInPath: '/', timeoutMs: 5_000 });
    assert.equal(result.ok, true, result.detail);
    assert.equal(new URL(session.page().url()).pathname, '/home');
  });
}

test('an emailed link is asked for on the sign-in page, not in the newsletter box before it', { skip: browserMissing }, async () => {
  // No <form> anywhere, which is how a page drawn by a framework often is, and
  // nothing but the button tells the two boxes apart.
  pages = {
    '/': '<h1>Acme</h1><div><div><input placeholder="Email address"></div><button>Subscribe</button></div>',
    '/login': '<div><div><input placeholder="Email address"></div><button onclick="sent.textContent=1">Send a sign-in link</button></div><p id="sent"></p>',
    '/home': HOME,
  };
  const asked: string[] = [];
  const member: Persona = { name: 'member', email: 'member@example.test', login: 'magic_link' };
  const result = await signIn(session.page(), member, {
    baseURL: base,
    signInPath: '/',
    timeoutMs: 5_000,
    inbox: {
      async list() { return []; },
      async issue(to: string) {
        asked.push(new URL(session.page().url()).pathname);
        return { seq: 1, at: '', kind: 'email', to: [to], subject: '', text: '', link: `${base}/home` } as never;
      },
    },
  });
  assert.equal(result.ok, true, result.detail);
  assert.deepEqual(asked, ['/login'], 'the link was asked for from another page');
});
