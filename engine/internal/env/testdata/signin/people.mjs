// What both applications have in common: who they know, and what a signed in person
// sees. The role is the application's own, so it shows that the right person came in.
import { createServer } from 'node:http';

export const roles = { 'owner@example.test': 'administrator', 'member@example.test': 'member', 'staff@example.test': 'colleague' };

export const page = (body) => `<!doctype html><html lang="en"><title>Shop</title><body><h1>Shop</h1>${body}</body></html>`;

export const home = (email) => page(roles[email]
  ? `<p>Signed in as ${email}</p><p>Your role is ${roles[email]}</p><button>Sign out</button>`
  : `<a href="/start">Sign in with ${process.env.PROVIDER ?? 'Google'}</a>`);

// The next answer of the token address, in place of the one that comes. attack.mjs
// sets it, to ask what the library does with an answer that is genuine and was given
// to another app.
let swapped;
export async function providerFetch(...args) {
  const res = await fetch(...args);
  if (!swapped || !String(args[0]?.url ?? args[0]).includes('/token')) return res;
  const body = swapped;
  swapped = undefined;
  return new Response(body, { headers: { 'content-type': 'application/json' } });
}

export function serve(handle) {
  createServer(async (req, res) => {
    const chunks = [];
    for await (const c of req) chunks.push(c);
    const url = new URL(req.url, `http://${req.headers.host}`);
    let out;
    try {
      if (url.pathname === '/health') out = new Response('ok');
      else if (url.pathname === '/swap') { swapped = Buffer.concat(chunks).toString(); out = new Response('ok'); }
      else {
        out = await handle(new Request(url, {
          method: req.method, headers: req.headers,
          ...(req.method === 'POST' ? { body: Buffer.concat(chunks) } : {}),
        }), url);
      }
    } catch (err) {
      const cause = err.cause?.message ?? err.cause?.error ?? '';
      out = new Response(page(`<p>Sign in was refused: ${err.code ?? err.name} ${err.message} ${cause}</p>`), { status: 401, headers: { 'content-type': 'text/html' } });
    }
    const headers = {};
    out.headers.forEach((v, k) => { if (k !== 'set-cookie') headers[k] = v; });
    const cookies = out.headers.getSetCookie();
    if (cookies.length) headers['set-cookie'] = cookies;
    res.writeHead(out.status, headers).end(Buffer.from(await out.arrayBuffer()));
  }).listen(Number(process.env.PORT ?? 3000), '0.0.0.0');
}

export const html = (text, headers = {}) => new Response(text, { headers: { 'content-type': 'text/html', ...headers } });
