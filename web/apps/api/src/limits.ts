// The limit on every public endpoint, in one list.
//
// The list is the point. Rate limiting that is applied where somebody
// remembered to apply it is rate limiting that is missing from whichever
// endpoint was added last, and the endpoint added last is the one nobody has
// load tested. So the limits live here, the middleware reads them here, and a
// test walks the server's own route table and fails on anything not named.
//
// Three keys, because they answer different questions. A per-token limit stops
// one engine from filling the queue. A per-organization limit stops one
// customer from consuming the instance. A per-address limit stops somebody with
// no account at all, which is the only key available on the sign-in path,
// precisely because that is where an attacker without an account operates.

import { TrieRouter } from 'hono/router/trie-router'

import { extensionRoutes } from './extensions.ts'
import { POSTHOG_MOUNT, postHogBodyLimits, postHogLimits } from './analytics/posthog.ts'

export type LimitKey = 'ip' | 'token' | 'org'

export interface EndpointLimit {
  /** Requests per second, sustained. */
  rate: number
  /** How many may arrive at once before the sustained rate applies. */
  burst: number
  key: LimitKey
  /** Why this number and not another. Read by whoever raises it later. */
  reason: string
}

/**
 * Every endpoint the server exposes, and what bounds it.
 *
 * Keyed by "METHOD /path" for the plain HTTP routes and by the procedure path
 * for tRPC. Wildcards are not allowed: a pattern would let a new endpoint
 * inherit a limit chosen for something else, which is how an expensive route
 * ends up behind a limit sized for a cheap one.
 */
export const ENDPOINT_LIMITS: Record<string, EndpointLimit> = {
  // The PostHog proxy, generated from the one allowlist in analytics/posthog.ts
  // so that the paths, their limits and their published API classification
  // cannot drift apart. Every one is keyed on the address: a reader of the
  // marketing site has no token and no organization.
  ...postHogLimits(),

  'GET /.well-known/oauth-protected-resource': { rate: 10, burst: 30, key: 'ip', reason: 'Small public discovery document for MCP clients.' },
  'GET /.well-known/oauth-authorization-server': { rate: 10, burst: 30, key: 'ip', reason: 'Small public authorization discovery document.' },
  'POST /auth/mcp/register': { rate: 0.1, burst: 5, key: 'ip', reason: 'Client registration writes a persistent row and is needed only when connecting.' },
  'GET /auth/mcp/authorize': { rate: 1, burst: 10, key: 'ip', reason: 'A person starts a connection and reviews consent.' },
  'GET /auth/mcp/pending': { rate: 1, burst: 10, key: 'ip', reason: 'A signed-in person reads the pending connection once.' },
  'POST /auth/mcp/approve': { rate: 1, burst: 5, key: 'ip', reason: 'Explicit consent mints a single-use authorization code.' },
  'POST /auth/mcp/token': { rate: 1, burst: 10, key: 'ip', reason: 'One token exchange follows one approved connection.' },
  'POST /mcp': { rate: 5, burst: 20, key: 'token', reason: 'Each MCP request can read tenant data or dispatch work through existing permission gates.' },
  'GET /mcp': { rate: 5, burst: 20, key: 'ip', reason: 'Stateless MCP rejects a standalone event stream cheaply.' },
  'DELETE /mcp': { rate: 5, burst: 20, key: 'ip', reason: 'Stateless MCP holds no transport session to delete.' },
  'GET /health': {
    rate: 50, burst: 200, key: 'ip',
    reason: 'A liveness probe from a load balancer, plus whatever else asks. Cheap, and refusing it looks like an outage.',
  },
  'GET /metrics': {
    rate: 2, burst: 10, key: 'ip',
    reason: 'A Prometheus scrape every fifteen seconds is one request per fifteen seconds per replica. Two per second leaves room for several scrapers and a person with curl, and refusing this looks like the control plane is down.',
  },
  'GET /readyz': {
    rate: 50, burst: 200, key: 'ip',
    reason: 'The deploy gate polls it every two seconds for a few minutes, and a load balancer may too. It runs one trivial query, so the cost is a round trip to Postgres.',
  },
  // The device authorization grant. See src/auth/device.ts: the short code is
  // eight characters from a 28 character alphabet, and the arithmetic that makes
  // guessing it hopeless assumes these limits exist. They are not a nicety here,
  // they are the third of the three things holding that code up.
  // The operator portal's front door, and the tightest limit in this table.
  //
  // A password endpoint is guessable in a way none of the token endpoints are,
  // and what is behind this one is not one tenant's data, it is EVERY tenant's.
  // So this is deliberately below what a person would notice and far below what
  // an attacker needs: one attempt per two seconds sustained, five at once for
  // somebody who genuinely fat-fingered it twice and then pasted from a manager.
  //
  // Keyed by ip, which is the only key available: the whole point of this
  // endpoint is that the caller has no session yet, and keying on the submitted
  // email would let an attacker spread attempts across addresses to raise the
  // ceiling, while also letting them lock out a known operator by exhausting
  // that operator's bucket.
  //
  // This bounds ONLINE guessing only. What bounds offline guessing is scrypt at
  // N = 2^15 over a per-row salt, and what bounds the damage of a success is the
  // audit entry every failure writes, which is the line that shows somebody
  // being targeted before they succeed.
  'POST /v1/admin/signin': {
    rate: 0.5, burst: 5, key: 'ip',
    reason: 'Signing in to the operator portal is a human action a few times a day, and what is behind it is every tenant on the instance. One attempt per two seconds is far above honest use and far below useful guessing.',
  },
  'GET /v1/admin/session': {
    rate: 10, burst: 60, key: 'ip',
    reason: 'The operator portal asks on load and after a focus change, the same shape as GET /auth/session, and for the same reason: it carries the CSRF token every operator mutation needs, so refusing it does not merely blank a page, it makes the portal unable to act.',
  },
  'POST /v1/admin/signout': {
    rate: 2, burst: 10, key: 'ip',
    reason: 'Ending your own operator session. Cheap, idempotent, and refusing it would leave somebody signed in who is trying to sign out, so this is loose enough never to fire in practice.',
  },
  'POST /v1/admin/website/media': {
    rate: 1, burst: 12, key: 'ip',
    reason: 'An owner may select several small files together. This admits a normal batch; the authenticated media reader separately caps file size and in-flight buffering.',
  },
  'GET /v1/website/published': {
    rate: 10, burst: 60, key: 'ip',
    reason: 'A small published document is fetched on website load and revalidated with an ETag. A burst accommodates visitors sharing an address.',
  },
  'OPTIONS /v1/website/published': {
    rate: 10, burst: 60, key: 'ip',
    reason: 'The website may preflight a conditional document read; this is a cheap exact-origin check without a database query.',
  },
  'GET /v1/website/media/:id': {
    rate: 20, burst: 100, key: 'ip',
    reason: 'A page loads several immutable images and a video may make repeated byte-range requests. This admits normal playback while bounding database reads.',
  },
  'OPTIONS /v1/website/media/:id': {
    rate: 10, burst: 60, key: 'ip',
    reason: 'An exact-origin preflight permits published fonts and video range requests without granting cross-origin credentials.',
  },
  'POST /v1/admin/impersonation/start': {
    rate: 0.2, burst: 5, key: 'ip',
    reason: 'Stepping into a customer account is a deliberate act that takes minutes and is preceded by somebody typing a reason. One every five seconds is far above honest use, and the burst covers an operator who mistyped the account twice before getting it right.',
  },
  'POST /v1/admin/impersonation/end': {
    rate: 2, burst: 20, key: 'ip',
    reason: 'Getting back out. Deliberately looser than starting and looser than signing out, because a refusal here strands somebody inside a customer account, which is the one state this endpoint exists to leave.',
  },
  'POST /auth/device/code': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Starting a terminal login is a human action. Ten at once covers somebody retrying in three shells; a sustained one per second does not.',
  },
  'POST /auth/device/token': {
    rate: 2, burst: 30, key: 'ip',
    reason: 'The terminal polls every five seconds and the server tells a fast client to slow down. This bounds a client that ignores that, and is above the honest rate so a normal login is never refused.',
  },
  'GET /auth/device/pending': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Reading the pending request for a typed code. Deliberately as tight as approve: this endpoint would otherwise be the oracle that tells an attacker which guessed codes are real.',
  },
  'POST /auth/device/approve': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'A person clicking Approve once. This is the limit that makes guessing an eight character code hopeless rather than merely unlikely.',
  },
  'POST /auth/device/deny': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'The same action with the opposite answer, and the same reason for the same number.',
  },
  // Invitations and the export of a deleted organization.
  //
  // All three carry a token in the URL or the body and nothing else, so the
  // limit is part of what makes the token hard to find rather than a nicety.
  // The token is 32 random bytes, which no rate makes guessable, but these are
  // also the three endpoints an unauthenticated caller can reach that touch the
  // database, so they are bounded like a sign-in rather than like a read.
  'GET /auth/invitation': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Opening an invitation link is a human action, once, from an email. Ten at once covers a person refreshing a page that looked slow.',
  },
  'POST /auth/organization': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Each choice replaces a session and writes an audit entry. Ten covers quick changes between teams.',
  },
  'POST /auth/invitation/accept': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Pressing accept, once, and possibly twice because the first press looked like it did nothing. Same shape as approving a terminal login and the same number.',
  },
  // Somebody asking to buy. Bounded like a sign-in rather than like a read,
  // because it is the same shape: an unauthenticated caller with no credential
  // to key on, making a write, on a route a loop would otherwise fill a table
  // through. One a second sustained is far above a person typing a form, and
  // ten at once covers somebody who pressed the button twice and a preflight
  // beside it.
  'POST /v1/applications': {
    rate: 1 / 60, burst: 5, key: 'ip',
    reason: 'An applicant submits once and may retry. Five attempts cover correction without accepting a sustained submission script.',
  },
  'OPTIONS /v1/applications': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Application form preflight requests contain no applicant data and may precede corrections.',
  },
  'POST /v1/leads': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Filling in a contact form is a human action, once. The row is written by an anonymous caller, so the address is the only key there is, and the burst covers a double press and a retry.',
  },
  'OPTIONS /v1/leads': {
    rate: 2, burst: 20, key: 'ip',
    reason: 'The preflight the browser sends before the POST above. Deliberately looser than the POST it precedes: a preflight refused by a rate limit reads in the browser as a CORS failure rather than as a rate limit, which is the least debuggable answer this server can give.',
  },
  'GET /exports/deletion': {
    rate: 1, burst: 5, key: 'ip',
    reason: 'Downloading a copy of a deleted organization. The response is the whole export, so this is the most expensive unauthenticated response the server has; five at once covers a browser retrying a large download and nothing about a person needs more.',
  },

  'GET /v1/whoami': {
    rate: 5, burst: 50, key: 'token',
    reason: 'af whoami, and the first call of most CLI sessions. Keyed by token because the caller always has one.',
  },
  'POST /v1/logout': {
    rate: 2, burst: 20, key: 'token',
    reason: 'af logout. Must never be refused in practice: a sign-out that fails leaves a live credential on a machine somebody is trying to clean.',
  },

  // `af provider`. Keyed by token because every caller has one, and tighter
  // than the reads around it because each of these is a deliberate human
  // action on somebody else's money: nobody rotates a key in a loop.
  'GET /v1/providers': {
    rate: 5, burst: 50, key: 'token',
    reason: 'af provider list, and the read a script runs before deciding whether to set anything. Two small queries, so the cost is a round trip.',
  },
  'PUT /v1/providers/:provider': {
    rate: 1, burst: 10, key: 'token',
    reason: 'Storing or rotating a key. A person does this once and occasionally twice; ten at once covers a retry and a fumbled paste, and a sustained one per second is not a person.',
  },
  'DELETE /v1/providers/:provider': {
    rate: 1, burst: 10, key: 'token',
    reason: 'Removing a key, often during an incident. Same shape as storing one, and deliberately not tighter: this is the call somebody makes in a hurry when a key has leaked.',
  },
  'PUT /v1/providers/:provider/budget': {
    rate: 1, burst: 10, key: 'token',
    reason: 'Setting a monthly cap. The same human cadence as storing a key, and it writes an audit entry each time.',
  },

  // `af token`. The mint is the tightest write on this server: it is the one
  // call that hands back a usable credential, so a loop against it is either a
  // mistake or somebody filling the table.
  'POST /v1/tokens': {
    rate: 1, burst: 5, key: 'token',
    reason: 'Minting an engine token. A person does this once when they set CI up and again when they rotate it; five at once covers a fumbled retry and nothing about a person needs more.',
  },
  'GET /v1/tokens': {
    rate: 5, burst: 50, key: 'token',
    reason: 'af token list. One query, and the read somebody runs before deciding which token to revoke, so it is as generous as the other reads.',
  },
  'DELETE /v1/tokens/:token': {
    rate: 1, burst: 10, key: 'token',
    reason: 'Revoking a token, usually because it leaked. Same shape as removing a provider key and deliberately not tighter, for the same reason: this is the call somebody makes in a hurry.',
  },

  // ---------------------------------------------------------------------------
  // Exchanging a GitHub Actions workflow identity for an engine token, and the
  // claims that decide which organization one may be exchanged for.
  // ---------------------------------------------------------------------------
  'POST /v1/auth/github-oidc': {
    rate: 10, burst: 100, key: 'ip',
    reason:
      'The one endpoint here a caller reaches with no credential of ours at all, so the address ' +
      'is the only key available and it is a weak one: every GitHub-hosted runner egresses from ' +
      'a shared pool of Azure addresses, so a real customer and somebody probing arrive from the ' +
      'same neighbourhood. Sized to stop a flood rather than to be the real bound. The real ' +
      'bound is per repository and lives in src/github/exchange.ts, applied after the signature ' +
      'check, because a limiter keyed on an unverified claim is one an attacker fills on ' +
      "somebody else's behalf.",
  },
  'POST /v1/oidc/bindings': {
    rate: 1, burst: 5, key: 'token',
    reason: 'Claiming a repository, which is what lets its workflows mint credentials. The same number as minting an engine token because it grants the same thing standing, and a person does it once per repository.',
  },
  'GET /v1/oidc/bindings': {
    rate: 5, burst: 50, key: 'token',
    reason: 'Listing the claims an organization holds. One query, and the read somebody runs before deciding which claim to revoke, so it is as generous as the other reads.',
  },
  'DELETE /v1/oidc/bindings/:binding': {
    rate: 1, burst: 10, key: 'token',
    reason: 'Withdrawing a claim by its id, which also kills the credentials it issued. Same shape as revoking a token and deliberately not tighter: this is the call somebody makes in a hurry.',
  },
  'DELETE /v1/oidc/bindings/:owner/:name': {
    rate: 1, burst: 10, key: 'token',
    reason: 'The same withdrawal, named by the repository rather than by a uuid. Two segments because a repository is owner/name and a slash is a path separator, so one parameter could never match it, and the number is the same because it is the same call.',
  },

  // ---------------------------------------------------------------------------
  // The console.
  //
  // The console is a static export now, so its URL space is a set of files
  // rather than a set of endpoints, and it is declared as two classes instead
  // of one entry per page. The pages are limited generously because a person
  // clicking through a console produces a handful of requests a second and
  // refusing one of them shows a rate limit error to somebody who is reading.
  // ---------------------------------------------------------------------------
  'GET /console/app/*': {
    rate: 20, burst: 120, key: 'ip',
    reason:
      'One page of the console, which is a file on disk. The work is a stat and a read, ' +
      'and a cold load fetches exactly one of them.',
  },
  'GET /console/asset/*': {
    rate: 40, burst: 400, key: 'ip',
    reason:
      'A hashed, immutable asset under /_next/static, cached for a year by anything that ' +
      'has fetched it once. A cold load fetches a dozen and then never again.',
  },
  'GET /console/api/providers': {
    rate: 10, burst: 60, key: 'ip',
    reason: "Two queries for the keys and this month's budgets. Never reads a ciphertext.",
  },
  'PUT /console/api/providers/:provider': {
    rate: 1, burst: 10, key: 'ip',
    reason:
      'Storing or rotating a key. A person does this a few times a year, and a script ' +
      'doing it faster is not a person.',
  },
  'DELETE /console/api/providers/:provider': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Removing a key. The same human cadence as storing one, and it is audited.',
  },
  'PUT /console/api/providers/:provider/budget': {
    rate: 1, burst: 10, key: 'ip',
    reason: 'Setting a monthly cap. Writes an audit entry each time.',
  },

  'GET /openapi.json': {
    rate: 2, burst: 10, key: 'ip',
    reason: 'A static document that is fetched once by a person and cached by everything else.',
  },

  // Sign-in. The tightest limits on the server, because this is where somebody
  // with no account operates and where a stolen cookie or a guessed state value
  // would be tried.
  'GET /auth/github': {
    rate: 1, burst: 20, key: 'ip',
    reason: 'Starting a sign-in is a human action. Twenty at once covers an office behind one address; a sustained one per second does not.',
  },
  'GET /auth/github/callback': {
    rate: 1, burst: 20, key: 'ip',
    reason: 'The same flow returning. A higher rate here would let somebody grind state values.',
  },
  'POST /auth/email': {
    rate: 1, burst: 10, key: 'ip',
    reason:
      'Asking for a sign-in link is a human action and it causes mail to be sent to somebody ' +
      'else. Ten at once covers a person mistyping their address; a sustained one per second ' +
      'does not, and the thing being bounded is using this endpoint to post somebody mail.',
  },
  'GET /auth/email/callback': {
    rate: 1, burst: 20, key: 'ip',
    reason: 'The link coming back. A higher rate here would let somebody grind token values.',
  },
  'POST /auth/signout': {
    rate: 2, burst: 20, key: 'ip',
    reason: 'Signing out must never be refused in practice; this only bounds a script.',
  },
  'GET /auth/session': {
    rate: 10, burst: 60, key: 'ip',
    reason: 'The page asks on load and after a focus change. Generous, because refusing it signs somebody out visually.',
  },

  // Engines. High volume from few callers, and the only endpoints where a
  // refusal is expected in normal operation.
  // Model calls against a budget. Keyed by token, because the thing worth
  // bounding is one organization's spend rate rather than one machine's.
  //
  // Deliberately not tight. A workflow with twenty steps makes twenty calls in
  // a burst, and refusing one turns a run into a flake. The real bound on this
  // endpoint is the budget, which is checked before the key is decrypted; the
  // limit here only stops a loop from turning into a bill faster than anybody
  // can notice.
  'POST /byok/anthropic/v1/messages': {
    rate: 5, burst: 60, key: 'token',
    reason: 'One model call per planner step, in bursts of a workflow. The budget is what caps spend; this caps the rate at which a runaway loop can reach it.',
  },
  'POST /byok/openai/v1/chat/completions': {
    rate: 5, burst: 60, key: 'token',
    reason: 'The same shape of caller against the other provider, and the same reasoning.',
  },

  // GitHub's own deliveries, keyed by address because a delivery carries no
  // token. Generous: an organization adding twenty repositories at once sends a
  // burst, and GitHub does not send a refused delivery again by itself. It comes
  // back only when github/redeliver.ts asks for it, minutes later.
  'POST /webhooks/github': {
    rate: 20, burst: 200, key: 'ip',
    reason: 'GitHub sends bursts when an installation changes, and a delivery refused by a rate limit is an installation this control plane learns about minutes late. The signature check runs before any work, so an unsigned flood is cheap to refuse.',
  },
  'POST /webhooks/stripe': {
    rate: 20, burst: 200, key: 'ip',
    reason: 'Stripe sends a burst when a billing period rolls over and every subscription renews at once, and a delivery lost to a rate limit is a payment this control plane never learns about. The signature check runs before any work, so an unsigned flood is cheap to refuse.',
  },
  // What a job in the customer's CI reports about one commit. Keyed by address
  // because the first call has no token yet: it is the exchange that gets one.
  //
  // Generous, and deliberately so. A busy repository can have twenty pull
  // requests running at once, each one job, each making exactly two calls. The
  // thing worth bounding here is a loop, and the real bound is the credential:
  // it is issued for one generation, spent on one report, and expires within
  // the hour, so a refused report is a check that says nothing about a commit
  // somebody is waiting on.
  'POST /v1/pr/callback-token': {
    rate: 2, burst: 60, key: 'ip',
    reason: 'One exchange per job, and a workflow identity token is verified against a cached key set before anything is written. The burst covers twenty pull requests starting at once behind one NAT.',
  },
  'POST /v1/pr/report': {
    rate: 2, burst: 60, key: 'ip',
    reason: 'One report per job. Refusing this loses the result of a run somebody has already paid for, so it is as generous as the exchange that precedes it.',
  },
  // The engine's own exchange, keyed by address for the same reason as the
  // callback one: the call that gets a token cannot be keyed on a token.
  //
  // Held to one per job. Unlike the callback exchange this one writes a row
  // every time it succeeds, so a loop here grows a table rather than merely
  // costing a signature check, and the burst is what twenty pull requests
  // starting at once behind one NAT actually need.
  'POST /v1/engine/token': {
    rate: 2, burst: 60, key: 'ip',
    reason: 'One exchange per job, before the engine has any credential to be keyed on. A workflow identity is verified against a cached key set before a row is written, so an unsigned flood is refused cheaply.',
  },
  'POST /v1/events': {
    rate: 200, burst: 2000, key: 'token',
    reason: 'An engine that was offline sends its backlog at once. The burst absorbs a re-connect; the rate is what one busy CI account sustains.',
  },
  // The site beacon. The only unauthenticated write on this server, so this
  // limit is the only thing bounding it, and the number is chosen against what
  // a reader actually produces rather than against what the endpoint can take.
  //
  // A person reading the site generates one event per page view and at most a
  // few engagements, so a busy reader is well under one a second. Keyed by
  // address because a visitor has no token and no organization, and that is
  // exactly the population this key exists for.
  //
  // Deliberately generous on burst and tight on rate: an office or a university
  // behind one address is a real thing, and a burst of sixty covers a class
  // opening the site at once, while two a second sustained is not a person.
  'POST /v1/site/events': {
    rate: 2, burst: 60, key: 'ip',
    reason: 'A reader produces one event per page view. The burst covers many people behind one address; the sustained rate does not cover a script, which is the only defence this unauthenticated endpoint has.',
  },
  'OPTIONS /v1/site/events': {
    rate: 2, burst: 60, key: 'ip',
    reason: 'The preflight for the beacon, cached by the browser for a day. Same shape as the request it precedes, so a refused preflight and a refused post mean the same thing.',
  },
  'GET /v1/environments/:envId': {
    rate: 10, burst: 60, key: 'token',
    reason: 'Polled by af env pull and by a CI step, not by a loop.',
  },
  'POST /v1/checks/compare': {
    rate: 2, burst: 30, key: 'token',
    reason: 'Asked once at the end of an af ci, before the report is written.',
  },
  // Run artifacts. See artifacts/routes.ts.
  'POST /v1/environments/:envId/runs/:runId/artifacts': {
    rate: 2, burst: 60, key: 'token',
    reason:
      'af test uploads a video, a trace and a screenshot per workflow once the run ends, so a run of ' +
      'twenty workflows is sixty uploads in a burst and then nothing. The sustained rate is low because ' +
      'every upload is up to sixty four megabytes held in memory; the per process byte budget refuses ' +
      'what does not fit regardless, and this keeps one token from being the reason it is full.',
  },
  'GET /v1/artifacts/:id': {
    rate: 20, burst: 120, key: 'ip',
    reason:
      'A run page shows each workflow\'s screenshot and video, and a video element makes repeated range ' +
      'requests as it plays and seeks. Keyed on the address because the caller is a browser with a ' +
      'session, which has no token to key on.',
  },

  // Studio, for an engine. All four are polls, so the numbers are about how
  // often a poll is reasonable rather than about how expensive the query is.
  'POST /v1/workloads/claim': {
    rate: 2, burst: 20, key: 'token',
    reason: 'An engine asks what is waiting for the environment it is on, once when it starts and again between commands. Two a second is far above that; the burst covers several environments starting together at the top of a CI queue.',
  },
  'POST /v1/workloads/runs/:runId/heartbeat': {
    rate: 2, burst: 30, key: 'token',
    reason: 'Extends a lease that lasts fifteen minutes, so a healthy engine sends one every minute or two. The burst covers several runs on one token heartbeating together, and refusing one would strand a run that is going perfectly well.',
  },
  'POST /v1/commands/claim': {
    rate: 2, burst: 20, key: 'token',
    reason: 'The same poll shape as claiming a run, on the same cadence. A teardown that waits an extra poll is late by seconds; a refused poll on a tight limit is a teardown that waits for the next job.',
  },
  'POST /v1/commands/:id/ack': {
    rate: 2, burst: 30, key: 'token',
    reason: 'One per command carried out, in bursts when an engine claimed several. Deliberately not tighter than the claim: an acknowledgement that is refused turns a completed teardown into one that looks unconfirmed.',
  },

  // The application API. One limit for the whole surface rather than per
  // procedure: these are reads and small writes made by a browser with a
  // session, and the thing worth bounding is a runaway page rather than any
  // individual route.
  'POST /trpc/*': {
    rate: 20, burst: 200, key: 'org',
    reason: 'A person clicking. The burst covers a page that fires several queries on load.',
  },
  'GET /trpc/*': {
    rate: 20, burst: 200, key: 'org',
    reason: 'Reads made by a browser with a session. Same shape as the writes: the thing worth bounding is a page in a loop, not any one route.',
  },
}

/** The identifier used for one request's bucket, given its key kind. */
export interface LimitSubject {
  ip: string
  token?: string | null
  org?: string | null
}

export function bucketFor(limit: EndpointLimit, subject: LimitSubject): string {
  switch (limit.key) {
    case 'token':
      // Falls back to the address when there is no token, so an unauthenticated
      // caller hammering an engine endpoint is still bounded rather than
      // sharing one global bucket with everybody else in the same position.
      return `token:${subject.token ?? `anon:${subject.ip}`}`
    case 'org':
      return `org:${subject.org ?? `anon:${subject.ip}`}`
    case 'ip':
      return `ip:${subject.ip}`
  }
}

// ---------------------------------------------------------------------------
// How much body a request may carry
// ---------------------------------------------------------------------------

export interface BodyLimit {
  /** Bytes, counted on the wire before anything reads the body. */
  maxBytes: number
  /** Why this number rather than the default. Read by whoever raises it. */
  reason: string
}

/**
 * The body limit every endpoint gets unless it is named below.
 *
 * One megabyte, because the largest thing any unnamed endpoint legitimately
 * receives is a tRPC mutation whose biggest field is a manifest block capped at
 * twenty thousand characters, or an events batch of five hundred events whose
 * every string field is bounded in ingest.ts, or a pull request report whose
 * markdown is cut at sixty thousand characters on the way in. All of those sit
 * well under a tenth of this.
 *
 * WHY THERE IS A DEFAULT AT ALL. The node server this process runs on sets no
 * limit of its own, and until this existed the only bounded bodies were the
 * PostHog proxy's and the MCP endpoint's, because those were the two places
 * somebody remembered. Both webhook handlers read the whole body into memory
 * with c.req.text() BEFORE checking the signature, so a stranger could hand
 * the process a multi gigabyte body with no valid signature at all and the
 * refusal came only after every byte of it had been buffered. A limit that is
 * applied where somebody remembered to apply it is a limit that is missing
 * from the endpoint added last, which is the same argument the rate catalog
 * above makes and the reason this is one default plus a list of exceptions
 * rather than a call site per route.
 */
export const DEFAULT_BODY_BYTES = 1024 * 1024

/**
 * The endpoints whose legitimate bodies are not the default's shape.
 *
 * Keyed exactly like ENDPOINT_LIMITS, and resolved the same way, so a route
 * named here gets its number and every other route gets the default. Every
 * entry carries the reason for its number, because a body limit that is wrong
 * in the small direction is an outage that looks like a client bug: the
 * caller sees 413 and nothing on this side logs it as a mistake.
 */
export const BODY_LIMITS: Record<string, BodyLimit> = {
  // The PostHog proxy, from the same allowlist as its rate limits, so the
  // number beside the route in analytics/posthog.ts is the number applied.
  ...postHogBodyLimits(),

  'POST /v1/environments/:envId/runs/:runId/artifacts': {
    maxBytes: 64 * 1024 * 1024,
    reason:
      'The largest artifact kind, a video or a trace, may be sixty four megabytes, and the route ' +
      'refuses each kind above its own ceiling from Content-Length before reading the body. This is the ' +
      'outer bound for a request that lies about its length, and is the same ceiling the website media ' +
      'library sets for a video. See KIND_POLICIES in artifacts/policy.ts.',
  },

  'POST /webhooks/github': {
    maxBytes: 5 * 1024 * 1024,
    reason:
      'GitHub caps a delivery at 25 MB and drops anything larger, so that is the ceiling and not the size. ' +
      'This App subscribes to installation, installation_repositories, repository, pull_request, workflow_run, ' +
      'check_run and check_suite. The two installation events list every repository the installation can ' +
      'reach, at about a hundred and twenty bytes each, so an organization with forty thousand repositories ' +
      'choosing "all repositories" sends a little under five megabytes and is the largest honest delivery ' +
      'this control plane can receive. A pull_request delivery carries the body twice at up to sixty-five ' +
      'thousand characters and two repository objects, which is under half a megabyte; workflow_run, check_run ' +
      'and check_suite are smaller. Five megabytes admits every one of those and refuses the other twenty.',
  },
  'POST /webhooks/stripe': {
    maxBytes: 512 * 1024,
    reason:
      'A Stripe event is one object plus its previous attributes. The largest this control plane handles is ' +
      'invoice.paid, and an invoice carries its first ten line items inline, each a few hundred bytes, plus ' +
      'the customer, subscription and payment identifiers: a few tens of kilobytes at most, and the recorded ' +
      'pack every billing test here runs against holds all of its events in under nine. Half a megabyte is an ' +
      'order of magnitude above the largest, and a body larger than it is not an event Stripe sent.',
  },
  // The bring-your-own-key proxy forwards a model request verbatim, and the
  // request IS the body: a long context prompt is the point of the product,
  // so the number here is the provider's own ceiling rather than a guess.
  'POST /byok/anthropic/v1/messages': {
    maxBytes: 32 * 1024 * 1024,
    reason:
      'Anthropic refuses a request larger than 32 MB, so a body this proxy accepts and the provider would ' +
      'not is a body it need not read. A two hundred thousand token prompt is under a megabyte of text; ' +
      'the rest of the allowance is images and documents, which the provider accepts inline.',
  },
  'POST /byok/openai/v1/chat/completions': {
    maxBytes: 32 * 1024 * 1024,
    reason:
      'The same number as the Anthropic route beside it, for the same reason: the provider bounds the ' +
      'request, and this proxy has no grounds to be tighter than what it forwards to.',
  },
}

/**
 * The byte limit for a concrete request, or null for a path that bounds its
 * own body.
 *
 * Matched by the same rules as limitFor, minus the extension routes and the
 * console class: an extension route and a console page both get the default,
 * because neither has said otherwise, and the default is the point.
 *
 * The hosted MCP mount registers a 32 KiB
 * limit of its own on /mcp and /auth/mcp/*, sized to a JSON-RPC message, and
 * it is registered there rather than here because it exists only when an App
 * base URL is configured. Bounding it here as well would buffer the same body
 * twice, once to a megabyte and once to thirty-two kilobytes, and the tighter
 * of the two is the one that decides. Website uploads also bound their own
 * stream, after an early owner/session/origin/CSRF guard. Reading them here
 * would buffer a video twice and would lose the per-format media ceiling.
 */
export function bodyLimitFor(method: string, path: string): number | null {
  if (path === '/mcp' || path.startsWith('/auth/mcp/')) return null
  if (method === 'POST' && path === '/v1/admin/website/media') return null
  const exact = BODY_LIMITS[`${method} ${path}`]
  if (exact) return exact.maxBytes
  const segments = path.split('/')
  for (const [endpoint, limit] of Object.entries(BODY_LIMITS)) {
    const space = endpoint.indexOf(' ')
    if (endpoint.slice(0, space) !== method) continue
    if (matches(endpoint.slice(space + 1), segments)) return limit.maxBytes
  }
  return DEFAULT_BODY_BYTES
}

/**
 * Looks up the limit for a concrete request path.
 *
 * The catalog holds route patterns and a request carries a concrete path, so
 * this matches by segment: `:name` matches exactly one segment and nothing
 * else. An earlier version compared the strings directly and so found no limit
 * for `/v1/environments/af-1`, which meant the endpoint answered 500 rather
 * than serving. That failure was loud, which is the only reason it was a
 * five-minute bug instead of an unbounded endpoint.
 *
 * `/trpc/*` is the one real wildcard and it is deliberate: those are reads and
 * small writes from a browser with a session, and the thing worth bounding is a
 * page in a loop rather than any individual procedure. Nothing else may use one,
 * because a pattern lets a new endpoint inherit a number chosen for something
 * cheaper.
 */
export function limitFor(requestMethod: string, path: string): EndpointLimit | undefined {
  // A HEAD is resolved as the GET it will actually be dispatched as.
  //
  // Hono answers a HEAD by dispatching the request again as a GET and dropping
  // the body, so the route a HEAD reaches is the GET route, and the number that
  // route was given is the number that applies. The catalog is keyed by method
  // and holds no HEAD entries, so without this every HEAD to an endpoint under
  // a prefix the API owns resolved to nothing and was refused: on the deployed
  // control plane `HEAD /v1/environments/af-1` answered 500 while the GET
  // beside it answered normally. That is not the gate catching an unbounded
  // endpoint, it is the gate failing to recognise a bounded one, and the
  // refusal is worth nothing when the answer is already declared one line
  // above.
  const method = requestMethod === 'HEAD' ? 'GET' : requestMethod
  const exact = ENDPOINT_LIMITS[`${method} ${path}`]
  if (exact) return exact
  if (path.startsWith('/trpc/')) return ENDPOINT_LIMITS[`${method} /trpc/*`]

  const segments = path.split('/')
  for (const [endpoint, limit] of Object.entries(ENDPOINT_LIMITS)) {
    const space = endpoint.indexOf(' ')
    if (endpoint.slice(0, space) !== method) continue
    if (matches(endpoint.slice(space + 1), segments)) return limit
  }

  // Routes another edition registered. They are consulted after the catalog
  // rather than merged into it, so an extension cannot change the limit on a
  // path this server already declares: registerExtension refuses a reserved
  // prefix outright, and this ordering means even a mistake there could not
  // loosen a core endpoint.
  //
  // Every extension route carries its own limit and the field is not optional,
  // so this loop cannot fail to find one for a route that is actually mounted.
  for (const route of extensionRoutes()) {
    if (route.method !== method) continue
    if (matches(route.path, segments)) return route.limit
  }

  // Last, after every declared route and every extension route, so that a
  // route which declares its own limit always wins. It went before the
  // extension loop first, and a GET route registered by another edition
  // silently inherited the console's numbers instead of the ones it declared.
  const asConsole = consoleClass(method, path)
  if (asConsole) return ENDPOINT_LIMITS[asConsole]

  return undefined
}

/**
 * Where the API ends and the console's files begin.
 *
 * The console is a static export served by this process, so anything the API
 * did not claim is a file: a page, an asset, or the 404 page. That cannot be
 * enumerated -- a mistyped URL is a real request that has to answer 404 rather
 * than 500 -- so it is one class, in the same spirit as `/trpc/*`.
 *
 * The loud refusal for an undeclared endpoint is what this must not weaken, so
 * it is kept exactly where it earns its keep:
 *
 *   - every method that can change something still falls through to the
 *     refusal, because a static file server answers GET and HEAD and nothing
 *     else;
 *   - and every GET under a prefix the API owns still falls through too, so a
 *     new endpoint under /v1, /auth, /trpc, /webhooks, /byok or /console/api
 *     added without a limit is refused as loudly as it ever was.
 *
 * What is left is the space a browser asks for pages in, and a page there is a
 * stat and a read.
 */
// `/ph/` is here for a reason that is not obvious and cost nothing to get
// wrong. consoleClass is the LAST resort in limitFor, and it answers every
// unmatched GET with the console's own limit, which means the console's static
// export is what gets served. So without this line a GET to a PostHog path this
// deliberately does not forward, say /ph/api/surveys/, would not be refused: it
// would be answered with the console application's HTML, 200, from a path
// somebody is using to talk to an analytics vendor. It has to be recognised as
// an API prefix so that an unlisted path under the mount reaches the 404 it
// deserves.
const API_PREFIXES = ['/v1/', '/auth/', '/trpc/', '/webhooks/', '/byok/', '/console/api/', `${POSTHOG_MOUNT}/`]

export function consoleClass(method: string, path: string): string | null {
  if (method !== 'GET' && method !== 'HEAD') return null
  if (API_PREFIXES.some((prefix) => path === prefix.slice(0, -1) || path.startsWith(prefix))) {
    return null
  }
  if (path.startsWith('/_next/')) return 'GET /console/asset/*'
  return 'GET /console/app/*'
}

/** One route pattern against one concrete path, by segment. `:name` matches
 *  exactly one segment and nothing else. */
function matches(pattern: string, segments: string[]): boolean {
  const parts = pattern.split('/')
  if (parts.length !== segments.length) return false
  return parts.every((part, i) => part.startsWith(':') || part === segments[i])
}

// ---------------------------------------------------------------------------
// Whether the server serves this path at all
// ---------------------------------------------------------------------------

/**
 * Hono's own route table, which is all of Hono this needs.
 *
 * Declared structurally rather than importing `Hono`, so that nothing here
 * depends on the framework beyond the router it already ships.
 */
export interface RouteTable {
  readonly routes: readonly { readonly method: string; readonly path: string }[]
}

interface Probe {
  /** How long the route table was when this was built. See servedRoute. */
  size: number
  router: TrieRouter<string>
}

const probes = new WeakMap<RouteTable, Probe>()

/**
 * The route this request would reach, as "METHOD /pattern", or null if the
 * server has none.
 *
 * This exists because the rate limit gate runs in middleware, and middleware
 * runs BEFORE routing. So the gate sees only a method and a path, and two
 * completely different things look identical from there:
 *
 *   - a route that exists and nobody declared a limit for, which is the hole
 *     the gate was built to catch and must stay a loud refusal; and
 *   - a path that matches no route at all, which is a typo in somebody's URL
 *     and is a 404.
 *
 * Answering both with 500 is what `GET /v1/health` did on the deployed control
 * plane: no such endpoint has ever existed, and probing for one told every
 * monitor and load balancer that the server was broken. It also made a real
 * outage indistinguishable from a mistyped URL.
 *
 * The answer comes from the router rather than from a second list of paths,
 * because a second list is a second thing to keep in step, and the copy that
 * drifts is the one that decides whether the gate fires. A route registered
 * with `app.use` is skipped: that is middleware, it matches `/*`, and a probe
 * built from it would answer "yes, that exists" for every path on the server,
 * which is precisely the 500 being fixed.
 *
 * A key is returned rather than a boolean because it is what the log line for
 * an undeclared route has to name, and it is exactly the key that route's
 * ENDPOINT_LIMITS entry is written under, so the fix is a copy and paste
 * rather than a hunt. It is also built from this server's own route table
 * rather than from the caller, which is what makes it safe to write to a log:
 * a concrete path carries whatever a stranger put in the URL.
 */
export function servedRoute(
  app: RouteTable,
  requestMethod: string,
  path: string,
): string | null {
  // Same substitution as limitFor, and for the same reason: Hono dispatches a
  // HEAD as a GET, so asking the table for a HEAD route would answer "nothing
  // here" for a path the server serves.
  const method = requestMethod === 'HEAD' ? 'GET' : requestMethod
  let probe = probes.get(app)
  // Rebuilt when the table grows, so a route mounted after the first request
  // is seen. Built lazily for the same reason: this middleware is installed
  // before the routes it has to know about are registered.
  if (!probe || probe.size !== app.routes.length) {
    const router = new TrieRouter<string>()
    for (const route of app.routes) {
      if (route.method === 'ALL') continue
      router.add(route.method, route.path, `${route.method} ${route.path}`)
    }
    probe = { size: app.routes.length, router }
    probes.set(app, probe)
  }
  const [handlers] = probe.router.match(method, path)
  return handlers.length > 0 ? (handlers[0]![0] as string) : null
}

// ---------------------------------------------------------------------------
// Quotas
// ---------------------------------------------------------------------------

/**
 * What an organization may hold at once.
 *
 * Separate from rate limits because they answer a different question: a rate
 * limit is about how fast, a quota is about how much, and a customer can sit
 * inside every rate limit while holding ten thousand environments.
 *
 * A quota that is reached refuses the next creation and never removes anything
 * that exists. Tearing down somebody's running environments because a plan
 * changed is not a behaviour any product should have.
 */
export interface Quota {
  environments: number
  goldens: number
  artifactGigabytes: number
}

export const PLAN_QUOTAS: Record<string, Quota> = {
  free: { environments: 3, goldens: 2, artifactGigabytes: 1 },
  team: { environments: 25, goldens: 10, artifactGigabytes: 50 },
  enterprise: { environments: 500, goldens: 100, artifactGigabytes: 1000 },
}

/** The plan applied when an organization has none recorded. */
export const DEFAULT_PLAN = 'free'

export interface QuotaVerdict {
  allowed: boolean
  /** What is currently held. */
  current: number
  limit: number
  /** One sentence naming what to do, empty when allowed. */
  reason: string
}

export function checkQuota(
  plan: string,
  resource: keyof Quota,
  current: number,
): QuotaVerdict {
  const quota = PLAN_QUOTAS[plan] ?? PLAN_QUOTAS[DEFAULT_PLAN]!
  const limit = quota[resource]
  if (current < limit) {
    return { allowed: true, current, limit, reason: '' }
  }
  return {
    allowed: false,
    current,
    limit,
    reason:
      `This organization is holding ${current} of ${limit} ${resource} on the ${plan} plan. ` +
      `Tear one down, or change the plan. Nothing that already exists was removed.`,
  }
}
