// A suspended account, or somebody who was removed, reached through the two
// credentials that are not a browser session.
//
// An operator's Suspend is enforced where a session is resolved, and a session
// is only one of the three things that can act as a person. A terminal signed
// in with `af login` holds a token for ninety days, and so does an assistant
// connected to the hosted MCP endpoint. Neither is resolved by resolveSession,
// and a suspension that their own resolvers do not read locks somebody out of
// the console while their laptop and their assistant carry on.
//
// The terminal's token is resolved in two places and both are covered: by
// identify for the routes that answer a person, and by authenticateEngine for
// the routes `af` reports to, which accept it beside an engine token.
//
// Every test here shows the credential working first. Without that a server
// that refused everything would pass, and the refusal after the suspension
// would prove nothing about the suspension.

import { after, before, describe, test } from 'node:test'
import assert from 'node:assert/strict'
import { createHash, randomBytes } from 'node:crypto'
import { DEVICE_POLL_INTERVAL_SECONDS, identify } from '../src/auth/device.ts'
import { authenticateEngine, hashEngineToken } from '../src/ingest.ts'
import {
  approveMcpAuthorization,
  identifyMcpToken,
  redeemMcpAuthorization,
  registerMcpClient,
} from '../src/auth/mcp.ts'
import { CSRF_HEADER } from '../src/auth/session.ts'
import {
  available,
  dropOrg,
  seedOrg,
  signInAs,
  startApi,
  type ApiHarness,
  type Org,
  type SignedIn,
} from './harness.ts'

const resource = 'http://app.test/mcp'

describe(
  'a suspended account and the credentials that are not a session',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let api: ApiHarness
    let org: Org
    // mcp_clients carries no org_id, so dropOrg cannot reach a registration.
    const registered: string[] = []

    before(async () => {
      api = await startApi()
      org = await seedOrg(api.admin, 'suspended-tokens')
    })
    after(async () => {
      if (registered.length) {
        await api.admin`DELETE FROM mcp_clients WHERE client_id = ANY(${registered})`
      }
      await dropOrg(api.admin, org.orgId)
      await api.close()
    })

    /** What the operator's Suspend writes, and nothing else. */
    async function suspend(userId: string): Promise<void> {
      await api.admin`
        UPDATE users SET suspended_at = ${api.clock.now().toISOString()},
               suspended_reason = 'under review', suspended_by = 'an operator'
        WHERE id = ${userId}`
    }

    /** What the operator's Restore writes. */
    async function restore(userId: string): Promise<void> {
      await api.admin`
        UPDATE users SET suspended_at = NULL, suspended_reason = NULL, suspended_by = NULL
        WHERE id = ${userId}`
    }

    /** A terminal signed in as this person, the way `af login` does it, with
     *  the scopes `af login --scope` would have asked for. */
    async function terminalFor(person: SignedIn, scopes: string[] = []): Promise<string> {
      const begun = await api.fetch('/auth/device/code', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ clientLabel: 'a laptop', scopes }),
      })
      assert.equal(begun.status, 200)
      const started = (await begun.json()) as { device_code: string; user_code: string }

      const approved = await api.fetch('/auth/device/approve', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          cookie: person.cookie,
          [CSRF_HEADER]: person.csrfToken,
        },
        body: JSON.stringify({ user_code: started.user_code }),
      })
      assert.equal(approved.status, 200, `approve answered ${approved.status}`)

      // The poll interval is enforced, so the clock moves rather than the test
      // waiting.
      api.clock.advance(DEVICE_POLL_INTERVAL_SECONDS * 1000 + 1000)
      const polled = await api.fetch('/auth/device/token', {
        method: 'POST',
        headers: { 'content-type': 'application/json' },
        body: JSON.stringify({ device_code: started.device_code }),
      })
      assert.equal(polled.status, 200)
      const token = String(((await polled.json()) as { access_token: string }).access_token)
      assert.match(token, /^afu_/)
      return token
    }

    function whoami(token: string): Promise<Response> {
      return api.fetch('/v1/whoami', { headers: { authorization: `Bearer ${token}` } })
    }

    /** What `af` does when it reports to the control plane. The batch is empty,
     *  so the answer is about the token and no event is stored. */
    function report(token: string): Promise<Response> {
      return api.fetch('/v1/events', {
        method: 'POST',
        headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
        body: JSON.stringify({ events: [] }),
      })
    }

    /** An assistant connected as this person, through consent and PKCE. */
    async function assistantFor(person: SignedIn): Promise<string> {
      const client = await registerMcpClient(api.pool, {
        client_name: 'An assistant',
        redirect_uris: ['https://client.test/callback'],
      })
      registered.push(client.client_id)
      // Fixed, because nothing depends on its value. The server only checks
      // that it hashes to the challenge.
      const verifier = 'v'.repeat(43)
      const request = {
        client_id: client.client_id,
        redirect_uri: 'https://client.test/callback',
        response_type: 'code',
        code_challenge: createHash('sha256').update(verifier).digest('base64url'),
        code_challenge_method: 'S256',
        resource,
        scope: 'mcp:read',
      }
      const approved = await approveMcpAuthorization(
        api.pool,
        api.clock,
        {
          userId: person.userId,
          orgId: org.orgId,
          label: 'A member',
          role: 'member',
          sessionId: '',
          plan: 'free',
        },
        request,
        resource,
      )
      const issued = await redeemMcpAuthorization(
        api.pool,
        api.clock,
        {
          grant_type: 'authorization_code',
          client_id: client.client_id,
          redirect_uri: request.redirect_uri,
          resource,
          code_verifier: verifier,
          code: new URL(approved.redirect).searchParams.get('code')!,
        },
        resource,
      )
      return issued.access_token
    }

    function listTools(token: string): Promise<Response> {
      return api.fetch('/mcp', {
        method: 'POST',
        headers: {
          authorization: `Bearer ${token}`,
          'content-type': 'application/json',
          accept: 'application/json, text/event-stream',
          'mcp-protocol-version': '2025-11-25',
        },
        body: JSON.stringify({ jsonrpc: '2.0', id: 1, method: 'tools/list', params: {} }),
      })
    }

    test('a signed in terminal stops answering for a suspended account', async () => {
      const person = await signInAs(api, org, 'admin', 'suspended-cli')
      const token = await terminalFor(person)
      assert.equal((await whoami(token)).status, 200, 'the terminal did not work to begin with')

      await suspend(person.userId)

      // The token row is untouched: not revoked, not expired, and the
      // membership is still there. The account is what was suspended.
      assert.equal(
        (await whoami(token)).status,
        401,
        'the account is suspended and its terminal still answered whoami',
      )
      assert.equal(
        await identify(api.pool, api.clock, token),
        null,
        'the account is suspended and its terminal token still resolved to an identity',
      )
    })

    test('restoring the account lets the same terminal work again', async () => {
      const person = await signInAs(api, org, 'member', 'restored-cli')
      const token = await terminalFor(person)

      await suspend(person.userId)
      assert.equal((await whoami(token)).status, 401)

      // Suspension pauses an account. It is not a revocation, so nobody has to
      // log every terminal in again once the account is restored.
      await restore(person.userId)
      const back = await whoami(token)
      assert.equal(back.status, 200, 'restore did not bring the terminal back')
      assert.equal(((await back.json()) as { organization: string }).organization, org.slug)
    })

    test('a terminal approved to manage tokens cannot mint one for a suspended account', async () => {
      const person = await signInAs(api, org, 'admin', 'suspended-minter')
      const token = await terminalFor(person, ['tokens.manage'])
      const mint = (): Promise<Response> =>
        api.fetch('/v1/tokens', {
          method: 'POST',
          headers: { authorization: `Bearer ${token}`, 'content-type': 'application/json' },
          body: JSON.stringify({ name: 'ci' }),
        })
      assert.equal((await mint()).status, 201, 'the terminal could not mint a token to begin with')

      await suspend(person.userId)

      // The consequence that outlasts the suspension. An engine token belongs
      // to the organization and is not stopped by suspending whoever made it,
      // so one minted now would keep working after every other credential this
      // person holds had been refused.
      assert.equal(
        (await mint()).status,
        401,
        'the account is suspended and its terminal minted an engine token',
      )
      const [minted] = await api.admin<{ n: number }[]>`
        SELECT count(*)::int AS n FROM engine_tokens
        WHERE org_id = ${org.orgId} AND kind = 'engine' AND created_by = ${person.userId}`
      assert.equal(minted!.n, 1, 'a token was minted for a suspended account')
    })

    test('a signed in terminal stops reporting for a suspended account', async () => {
      const person = await signInAs(api, org, 'member', 'suspended-engine')
      const token = await terminalFor(person)
      assert.equal((await report(token)).status, 202, 'the terminal could not report to begin with')

      await suspend(person.userId)

      // The same token, on the routes that take it as an engine would present
      // it. These never call identify, so refusing whoami leaves them open.
      assert.equal(
        (await report(token)).status,
        401,
        'the account is suspended and its terminal could still send events',
      )
      assert.equal(
        await authenticateEngine(api.pool, api.clock, token),
        null,
        'the account is suspended and its terminal token still resolved to an organization',
      )

      await restore(person.userId)
      assert.equal((await report(token)).status, 202, 'restore did not bring the terminal back')
    })

    test('a signed in terminal stops reporting for somebody who was removed', async () => {
      const person = await signInAs(api, org, 'member', 'removed-engine')
      const colleague = await terminalFor(await signInAs(api, org, 'member', 'stays-engine'))
      const token = await terminalFor(person)
      assert.equal((await report(token)).status, 202, 'the terminal could not report to begin with')

      // A member of another organization still, which must not count here.
      const other = await seedOrg(api.admin, 'removed-elsewhere')
      try {
        await api.admin`INSERT INTO members (org_id, user_id, role) VALUES (${other.orgId}, ${person.userId}, 'admin')`
        await api.admin`DELETE FROM members WHERE org_id = ${org.orgId} AND user_id = ${person.userId}`
        assert.equal((await report(token)).status, 401, 'a removed person could still send events')
        assert.equal(await authenticateEngine(api.pool, api.clock, token), null)
        assert.equal((await report(colleague)).status, 202, 'removing one person stopped a colleague')

        await api.admin`INSERT INTO members (org_id, user_id, role) VALUES (${org.orgId}, ${person.userId}, 'member')`
        assert.equal((await report(token)).status, 202, 'coming back did not bring the terminal back')
      } finally {
        await dropOrg(api.admin, other.orgId)
      }
    })

    test('an engine token keeps working when the person who created it was removed', async () => {
      const person = await signInAs(api, org, 'admin', 'removed-token-creator')
      const token = `aft_${randomBytes(32).toString('base64url')}`
      await api.admin`
        INSERT INTO engine_tokens (org_id, name, token_hash, prefix, created_by, kind)
        VALUES (${org.orgId}, 'ci', ${hashEngineToken(token)}, ${token.slice(0, 12)},
                ${person.userId}, 'engine')`
      await api.admin`DELETE FROM members WHERE org_id = ${org.orgId} AND user_id = ${person.userId}`
      assert.equal((await report(token)).status, 202, 'removing the person stopped the build machine')
    })

    test('an engine token keeps working when the person who created it is suspended', async () => {
      const person = await signInAs(api, org, 'admin', 'engine-token-creator')
      // Unique so that two runs against one database cannot collide on the hash.
      const token = `aft_${randomBytes(32).toString('base64url')}`
      await api.admin`
        INSERT INTO engine_tokens (org_id, name, token_hash, prefix, created_by, kind)
        VALUES (${org.orgId}, 'ci', ${hashEngineToken(token)}, ${token.slice(0, 12)},
                ${person.userId}, 'engine')`
      assert.equal((await report(token)).status, 202, 'the engine token did not work to begin with')

      await suspend(person.userId)

      // It acts as nobody and belongs to the organization. Refusing it would
      // stop the build machines that hold it the day the person who set them
      // up is suspended.
      assert.equal(
        (await report(token)).status,
        202,
        'suspending the person who created an engine token stopped the machine holding it',
      )
    })

    test('a connected assistant stops answering for a suspended account', async () => {
      const person = await signInAs(api, org, 'member', 'suspended-mcp')
      const token = await assistantFor(person)
      assert.equal((await listTools(token)).status, 200, 'the connection did not work to begin with')

      await suspend(person.userId)

      assert.equal(
        (await listTools(token)).status,
        401,
        'the account is suspended and its assistant could still reach the tools',
      )
      assert.equal(
        await identifyMcpToken(api.pool, api.clock, token, resource),
        null,
        'the account is suspended and its MCP token still resolved to an actor',
      )
    })

    test('restoring the account lets the same assistant work again', async () => {
      const person = await signInAs(api, org, 'member', 'restored-mcp')
      const token = await assistantFor(person)

      await suspend(person.userId)
      assert.equal((await listTools(token)).status, 401)

      await restore(person.userId)
      assert.equal((await listTools(token)).status, 200, 'restore did not bring the connection back')
    })

    test('suspending one person leaves a colleague in the same organization working', async () => {
      const suspended = await signInAs(api, org, 'member', 'one-suspended')
      const colleague = await signInAs(api, org, 'member', 'colleague')
      const terminal = await terminalFor(colleague)
      const assistant = await assistantFor(colleague)

      await suspend(suspended.userId)

      assert.equal((await whoami(terminal)).status, 200)
      assert.equal((await report(terminal)).status, 202)
      assert.equal((await listTools(assistant)).status, 200)
    })
  },
)
