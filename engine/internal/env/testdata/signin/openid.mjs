// An application that signs people in with openid-client. It finds Google, or the
// issuer it is given, by its discovery document and checks the state, the nonce, the proof key and the token.
import * as client from 'openid-client';
import { randomUUID } from 'node:crypto';
import { home, html, providerFetch, serve } from './people.mjs';

const sessions = new Map();
let config;
const provider = async () => (config ??= await client.discovery(
  new URL(process.env.ISSUER ?? 'https://accounts.google.com'), 'the-shop', 'any secret', undefined,
  { [client.customFetch]: providerFetch, execute: [client.enableNonRepudiationChecks] }));

const sessionOf = (req) => /sid=([\w-]+)/.exec(req.headers.get('cookie') ?? '')?.[1];

serve(async (req, url) => {
  if (url.pathname === '/start') {
    const verifier = client.randomPKCECodeVerifier();
    const wait = { verifier, state: client.randomState(), nonce: client.randomNonce() };
    const sid = randomUUID();
    sessions.set(sid, { wait });
    const to = client.buildAuthorizationUrl(await provider(), {
      redirect_uri: `${url.origin}/callback`, scope: 'openid email profile', state: wait.state, nonce: wait.nonce,
      code_challenge: await client.calculatePKCECodeChallenge(verifier), code_challenge_method: 'S256',
    });
    return new Response(null, { status: 302, headers: { location: to.href, 'set-cookie': `sid=${sid}; HttpOnly; Path=/; SameSite=Lax` } });
  }
  const session = sessions.get(sessionOf(req));
  if (url.pathname === '/callback') {
    if (!session?.wait) throw new Error('nobody started a sign in here');
    const { verifier, state, nonce } = session.wait;
    const tokens = await client.authorizationCodeGrant(await provider(), url, {
      pkceCodeVerifier: verifier, expectedState: state, expectedNonce: nonce, idTokenExpected: true,
    });
    session.email = tokens.claims().email;
    delete session.wait;
    return new Response(null, { status: 302, headers: { location: '/' } });
  }
  return html(home(session?.email));
});
