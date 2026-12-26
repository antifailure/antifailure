// Calling a deletion off while it is in the middle of revoking credentials.
//
// Revocation is the one step with a slow part in front of it: the GitHub App is
// uninstalled over the network before anything is written here. An owner who
// presses "call it off" at that moment commits their cancellation while the
// step is still waiting on GitHub, and the step then has to notice.
//
// The ordering is produced rather than hoped for. The GitHub client the step
// is given cancels the deletion from inside the uninstall call, which is
// exactly where a real cancellation would land.

import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import {
  available,
  callProcedure,
  dropOrg,
  seedOrg,
  signInAs,
  startApi,
  stripeAgainstMockPack,
  type ApiHarness,
  type Org,
  type SignedIn,
} from './harness.ts'
import type { Billing } from '../src/billing/index.ts'
import {
  advanceDeletion,
  cancelDeletion,
  type DeletionDeps,
  type DeletionView,
} from '../src/enterprise/deletion.ts'

const DAY = 24 * 60 * 60 * 1000

describe(
  'a deletion called off while it is revoking credentials',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let billing: Billing
    let deps: DeletionDeps

    before(async () => {
      const stripe = await stripeAgainstMockPack()
      billing = stripe.billing
      h = await startApi({ stripe: billing })
      deps = { pool: h.pool, clock: h.clock, github: h.github, stripe: billing, log: () => {} }
    })
    after(async () => {
      await h.close()
    })

    let org: Org
    let owner: SignedIn
    let installationId: number

    beforeEach(async () => {
      org = await seedOrg(h.admin, 'cancel-race')
      owner = await signInAs(h, org, 'owner')

      // Something of each kind the step takes away, so "nothing was revoked"
      // is a statement about real rows.
      installationId = Math.floor(Math.random() * 1e9)
      await h.admin`
        INSERT INTO github_installations (org_id, installation_id, account_login, account_type)
        VALUES (${org.orgId}, ${installationId}, ${org.slug}, 'Organization')`
      h.github.addInstallation(installationId)
      await h.admin`
        INSERT INTO engine_tokens (org_id, name, token_hash, prefix)
        VALUES (${org.orgId}, 'ci', ${Buffer.from(`tok-${org.slug}`)}, 'afe_ci')`
      await h.admin`
        INSERT INTO provider_keys (org_id, provider, ciphertext, nonce, fingerprint, last4)
        VALUES (${org.orgId}, 'anthropic', ${Buffer.from('cipher')}, ${Buffer.from('nonce')},
                'fp', '1234')`
    })
    afterEach(async () => {
      await dropOrg(h.admin, org.orgId)
    })

    /** A paid period to wait out, so the request stops before revocation. */
    async function subscribe(periodEndMs: number): Promise<void> {
      const customerId = `cus_race_${org.slug}`
      await h.admin`
        INSERT INTO billing_customers (org_id, stripe_customer_id) VALUES (${org.orgId}, ${customerId})`
      const created = await billing.config.fetch!(
        new URL('/v1/subscriptions', 'https://api.stripe.com'),
        {
          method: 'POST',
          headers: { 'content-type': 'application/x-www-form-urlencoded' },
          body: new URLSearchParams({
            customer: customerId,
            'items[0][price]': 'price_enterprise_afmock',
            'items[0][quantity]': '3',
          }).toString(),
        },
      )
      const atStripe = (await created.json()) as { id: string }
      await h.admin`DELETE FROM subscriptions WHERE stripe_subscription_id = ${atStripe.id}`
      await h.admin`
        INSERT INTO subscriptions (
          org_id, stripe_subscription_id, stripe_customer_id, plan, status, quantity,
          current_period_start, current_period_end, last_event_at)
        VALUES (${org.orgId}, ${atStripe.id}, ${customerId}, 'enterprise', 'active', 3,
                ${h.clock.now()}, ${new Date(periodEndMs)}, ${h.clock.now()})`
      await h.admin`UPDATE organizations SET plan = 'enterprise' WHERE id = ${org.orgId}`
    }

    /** Requests the deletion and moves to the moment revocation is due. */
    async function readyToRevoke(): Promise<void> {
      await subscribe(h.clock.now().getTime() + 10 * DAY)
      const { body } = await callProcedure(h, owner, 'deletion.request', 'mutation', {
        confirm: org.slug,
      })
      const deletion = (body as { result?: { data?: { deletion: DeletionView } } }).result?.data?.deletion
      assert.equal(deletion?.step, 'await_entitlement_end', JSON.stringify(body).slice(0, 300))
      h.clock.advance(new Date(deletion.waitingUntil!).getTime() - h.clock.now().getTime() + 1000)
    }

    async function credentials(): Promise<{ tokens: number; keys: number; sessions: number }> {
      const [row] = await h.admin<{ tokens: number; keys: number; sessions: number }[]>`
        SELECT
          (SELECT count(*)::int FROM engine_tokens
            WHERE org_id = ${org.orgId} AND revoked_at IS NOT NULL) AS tokens,
          (SELECT count(*)::int FROM provider_keys
            WHERE org_id = ${org.orgId} AND revoked_at IS NOT NULL) AS keys,
          (SELECT count(*)::int FROM sessions
            WHERE org_id = ${org.orgId} AND revoked_at IS NOT NULL) AS sessions`
      return row!
    }

    async function record(): Promise<Record<string, unknown>> {
      const [row] = await h.admin<Record<string, unknown>[]>`
        SELECT * FROM organization_deletions WHERE org_id = ${org.orgId}`
      return row!
    }

    it('revokes nothing once the owner has called it off', async () => {
      await readyToRevoke()

      // The owner's cancellation, committed while GitHub is being asked.
      let cancelled = false
      const github = new Proxy(h.github, {
        get(target, property) {
          if (property === 'revokeInstallation') {
            return async (id: number) => {
              const outcome = await target.revokeInstallation(id)
              if (!cancelled) {
                cancelled = true
                await cancelDeletion(deps, { orgId: org.orgId, userId: owner.userId, label: 'the owner' })
              }
              return outcome
            }
          }
          const value: unknown = Reflect.get(target, property, target)
          return typeof value === 'function' ? value.bind(target) : value
        },
      })

      const { moved } = await advanceDeletion({ ...deps, github }, org.orgId)

      assert.equal(cancelled, true, 'the step never reached GitHub, so this ordering was not produced')
      assert.equal(moved, false, 'a step reported progress on a deletion that had been called off')
      const after = await record()
      assert.ok(after.cancelled_at, 'the cancellation did not stand')
      assert.equal(after.credentials_revoked_at, null)

      // The organization is live again, and so are its tokens, its provider
      // keys and everybody's sessions.
      assert.deepEqual(
        await credentials(),
        { tokens: 0, keys: 0, sessions: 0 },
        'a deletion called off revokes no credential',
      )
    })

    it('still revokes everything, and counts it, when nobody calls it off', async () => {
      await readyToRevoke()

      const { moved, view } = await advanceDeletion(deps, org.orgId)

      assert.equal(moved, true)
      assert.equal(view?.step, 'export', 'one call did more or less than the one step')
      const revoked = await credentials()
      assert.equal(revoked.tokens, 1)
      assert.equal(revoked.keys, 1)
      assert.ok(revoked.sessions >= 1)

      // The counts are written by the caller that did the work.
      assert.deepEqual(view?.revokedCredentials && {
        engineTokens: view.revokedCredentials.engineTokens,
        providerKeys: view.revokedCredentials.providerKeys,
        sessions: view.revokedCredentials.sessions,
        installations: view.revokedCredentials.installations,
      }, { engineTokens: 1, providerKeys: 1, sessions: revoked.sessions, installations: 1 })

      const [entry] = await h.admin<{ detail: { engineTokens: number; installations: number } }[]>`
        SELECT detail FROM audit_entries
        WHERE org_id = ${org.orgId} AND action = 'organization.deletion_revoked_credentials'`
      assert.equal(entry?.detail.engineTokens, 1)
      assert.equal(entry?.detail.installations, 1)
    })
  },
)
