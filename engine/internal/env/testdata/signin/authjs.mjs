// The same application on Auth.js. It checks the proof key by itself, and the state
// when it is told to.
import { Auth, customFetch } from '@auth/core';
import Google from '@auth/core/providers/google';
import { home, html, providerFetch, serve } from './people.mjs';

const config = {
  basePath: '/auth', trustHost: true, secret: 'a secret of this test and nothing else',
  providers: [Google({ clientId: 'the-shop', clientSecret: 'any secret', checks: ['pkce', 'state'], [customFetch]: providerFetch })],
  logger: { error: (e) => { console.error('AUTHJS', e.name, e.cause?.err?.message ?? e.message); }, warn() {}, debug() {} },
};

serve(async (req, url) => {
  if (url.pathname === '/start') return new Response(null, { status: 302, headers: { location: '/auth/signin' } });
  if (url.pathname.startsWith('/auth/')) return Auth(req, config);
  const session = await (await Auth(new Request(`${url.origin}/auth/session`, { headers: req.headers }), config)).json();
  return html(home(session?.user?.email));
});
