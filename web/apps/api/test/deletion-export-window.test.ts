// How long the export of a deleted organization can be downloaded, measured
// from the right moment.
//
// The link is handed over when the deletion is requested, and the document it
// opens is written weeks later for anybody who is waiting out a period they
// paid for. Every other test that downloads a document through the link asks
// for a deletion with nothing to wait for, so the request and the document are
// the same instant and a window counted from either one looks the same.
//
// These put a paid period between the two, longer than the window, which is
// the ordinary case for anybody on a monthly plan.

import { after, afterEach, before, beforeEach, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import type { Pool } from '@antifailure/db'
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
  EXPORT_RETENTION_MS,
  advanceDeletion,
  resumeDeletions,
  runToCompletion,
  type DeletionDeps,
  type DeletionView,
} from '../src/enterprise/deletion.ts'

const DAY = 24 * 60 * 60 * 1000

describe(
  'the window a deleted organization has to download its export',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let billing: Billing
    let deps: DeletionDeps

    before(async () => {
      const stripe = await stripeAgainstMockPack()
      billing = stripe.billing
      h = await startApi({ stripe: billing })
      // Silent, for the reason deletion.test.ts gives: a failure here is
      // asserted on the record rather than read out of a log.
      deps = { pool: h.pool, clock: h.clock, github: h.github, stripe: billing, log: () => {} }
    })
    after(async () => {
      await h.close()
    })

    let org: Org
    let owner: SignedIn

    beforeEach(async () => {
      org = await seedOrg(h.admin, 'export-window')
      owner = await signInAs(h, org, 'owner')
    })
    // `resumeDeletions` acts on every due record in the database, so each test
    // takes its organization and its record with it.
    afterEach(async () => {
      await dropOrg(h.admin, org.orgId)
    })

    /** A live subscription at Stripe and a row here that knows about it. */
    async function subscribe(periodEndMs: number): Promise<void> {
      const customerId = `cus_win_${org.slug}`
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
      // The mock pack counts identifiers from zero in every run, so a row left
      // by an earlier run would collide on the subscription's unique key.
      await h.admin`DELETE FROM subscriptions WHERE stripe_subscription_id = ${atStripe.id}`
      await h.admin`
        INSERT INTO subscriptions (
          org_id, stripe_subscription_id, stripe_customer_id, plan, status, quantity,
          current_period_start, current_period_end, last_event_at)
        VALUES (${org.orgId}, ${atStripe.id}, ${customerId}, 'enterprise', 'active', 3,
                ${h.clock.now()}, ${new Date(periodEndMs)}, ${h.clock.now()})`
      await h.admin`UPDATE organizations SET plan = 'enterprise' WHERE id = ${org.orgId}`
    }

    /** Requests the deletion and returns the token out of the link. */
    async function request(): Promise<{ deletion: DeletionView; token: string }> {
      const { body } = await callProcedure(h, owner, 'deletion.request', 'mutation', {
        confirm: org.slug,
      })
      const result = (body as { result?: { data?: { deletion: DeletionView; exportUrl: string } } }).result?.data
      assert.ok(result, `the deletion was not accepted: ${JSON.stringify(body).slice(0, 300)}`)
      const token = new URL(result.exportUrl).searchParams.get('token')
      assert.ok(token, 'the export link carries no token')
      return { deletion: result.deletion, token }
    }

    function download(token: string): Promise<Response> {
      return h.fetch(`/exports/deletion?token=${encodeURIComponent(token)}`)
    }

    async function held(): Promise<{ size: number; destroyed: boolean; document: unknown }> {
      const [row] = await h.admin<{ size_bytes: string; destroyed_at: Date | null; document: unknown }[]>`
        SELECT e.size_bytes, e.destroyed_at, e.document FROM organization_deletion_exports e
        JOIN organization_deletions d ON d.id = e.deletion_id
        WHERE d.org_id = ${org.orgId}`
      assert.ok(row, 'there is no export row for this deletion')
      return { size: Number(row.size_bytes), destroyed: row.destroyed_at !== null, document: row.document }
    }

    async function purged(): Promise<boolean> {
      const [row] = await h.admin<{ purged_at: Date | null }[]>`
        SELECT purged_at FROM organization_deletions WHERE org_id = ${org.orgId}`
      return row?.purged_at != null
    }

    /** Moves past the end of the paid period and lets the resumer finish. */
    async function waitOut(deletion: DeletionView): Promise<void> {
      h.clock.advance(new Date(deletion.waitingUntil!).getTime() - h.clock.now().getTime() + 1000)
      await resumeDeletions(deps)
      assert.equal(await purged(), true, 'the deletion did not finish once the paid period ended')
    }

    it('an organization that waited out a paid period longer than the window can still download it', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { deletion, token } = await request()
      assert.equal(deletion.step, 'await_entitlement_end')

      // The sweep runs every few minutes for the whole of the wait, so it has
      // passed the date the link was first given long before the document
      // exists.
      h.clock.advance(EXPORT_RETENTION_MS + DAY)
      await resumeDeletions(deps)

      await waitOut(deletion)

      const response = await download(token)
      const body = await response.text()
      assert.equal(
        response.status,
        200,
        `the organization is gone and the export it was promised cannot be downloaded: ${body.slice(0, 200)}`,
      )
      assert.equal((JSON.parse(body) as { organization: { slug: string } }).organization.slug, org.slug)
    })

    it('while the deletion waits, the link says the export is not ready rather than gone', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { token } = await request()
      h.clock.advance(EXPORT_RETENTION_MS + DAY)
      await resumeDeletions(deps)

      // A day later, an ordinary moment in the wait for somebody to open the
      // link. Told that it was destroyed, or that it had expired, they would go
      // looking for another link, and there is no other.
      h.clock.advance(DAY)
      const response = await h.fetch(`/exports/deletion?token=${encodeURIComponent(token)}&describe=1`)
      const body = (await response.json()) as { state?: string; error?: string }
      assert.equal(response.status, 409, `the link answered: ${body.error}`)
      assert.equal(body.state, 'not_ready')
    })

    it('the window runs from when the document was written, and it does end', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { deletion, token } = await request()
      h.clock.advance(EXPORT_RETENTION_MS + DAY)
      await resumeDeletions(deps)
      await waitOut(deletion)

      // Most of the window later it is still there.
      h.clock.advance(EXPORT_RETENTION_MS - DAY)
      await resumeDeletions(deps)
      assert.equal((await download(token)).status, 200, 'the export went before its window ended')

      // And past the end it is destroyed, the document with it. A copy of a
      // deleted organization that nothing ever removes is the failure on the
      // other side of this one.
      h.clock.advance(2 * DAY)
      await resumeDeletions(deps)
      assert.equal((await download(token)).status, 404)
      const after = await held()
      assert.equal(after.destroyed, true)
      assert.equal(after.size, 0)
      assert.deepEqual(after.document, {})
    })

    it('an export whose purge has not happened yet still ends with its window', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { deletion, token } = await request()

      // Through the export and no further, which is where a purge that keeps
      // failing leaves a deletion.
      h.clock.advance(new Date(deletion.waitingUntil!).getTime() - h.clock.now().getTime() + 1000)
      assert.equal((await advanceDeletion(deps, org.orgId)).view?.step, 'export')
      assert.equal((await advanceDeletion(deps, org.orgId)).view?.step, 'purge')
      assert.equal((await download(token)).status, 200, 'the export could not be downloaded once it was written')

      // Past the window, with the record held back from the due list the way
      // a purge that failed a moment ago holds it back.
      h.clock.advance(EXPORT_RETENTION_MS + DAY)
      await h.admin`
        UPDATE organization_deletions
        SET last_error_at = ${h.clock.now()}, last_error_step = 'purge',
            last_error_message = 'the purge failed', attempts = 5
        WHERE org_id = ${org.orgId}`
      await resumeDeletions(deps)

      assert.equal(await purged(), false)
      const after = await held()
      assert.equal(after.destroyed, true, 'a written export outlived its window because its purge had not run')
      assert.equal(after.size, 0)
      assert.equal((await download(token)).status, 404)
    })

    it('an export written after the sweep listed it as expired is not destroyed by that sweep', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { deletion, token } = await request()

      // Past the end of the paid period, and so past the date the link was
      // first given, with the record held back from this sweep's own due list
      // the way a step that failed a moment ago holds it back. The sweep then
      // finds the export past its date and still empty.
      h.clock.advance(new Date(deletion.waitingUntil!).getTime() - h.clock.now().getTime() + 1000)
      await h.admin`
        UPDATE organization_deletions SET last_error_at = ${h.clock.now()}, attempts = 5
        WHERE org_id = ${org.orgId}`

      // After the sweep has read that list and before it reaches the row,
      // something else finishes the deletion: another pass of the sweep,
      // another control plane, or the owner pressing Continue now.
      let finishedBetween = false
      const pool: Pool = {
        ...h.pool,
        withoutTenant: async (fn, opts) => {
          const rows = await h.pool.withoutTenant(fn, opts)
          if (
            !finishedBetween &&
            Array.isArray(rows) &&
            rows.some((r: { deletion_id?: string }) => r.deletion_id === deletion.id)
          ) {
            finishedBetween = true
            await runToCompletion(deps, org.orgId)
          }
          return rows
        },
      }
      await resumeDeletions({ ...deps, pool })
      assert.equal(finishedBetween, true, 'the sweep never listed the empty export as expired')
      assert.equal(await purged(), true, 'the deletion did not finish between the list and the row')

      // The document was written with its own window after the list was read,
      // so the date the list was chosen by is not the date it has now.
      assert.equal(
        (await download(token)).status,
        200,
        'the sweep destroyed an export that was written after it read its list',
      )
      assert.ok((await held()).size > 0)
    })

    it('a copy the owner destroyed during the wait is not written again when the deletion finishes', async () => {
      await subscribe(h.clock.now().getTime() + 10 * DAY)
      const { deletion, token } = await request()

      const { body } = await callProcedure(h, owner, 'deletion.destroyExport', 'mutation', {})
      assert.equal(
        (body as { result?: { data?: { destroyed: boolean } } }).result?.data?.destroyed,
        true,
        'the owner could not destroy the held export',
      )

      await waitOut(deletion)

      // Asked to be destroyed, so nothing is held: not behind the link, and not
      // in the row either, where no sweep would ever look for it again.
      assert.equal((await download(token)).status, 404)
      const after = await held()
      assert.equal(after.destroyed, true)
      assert.equal(after.size, 0, 'the export was written into a row its owner had destroyed')
      assert.deepEqual(after.document, {}, 'a full copy of the organization is held in a destroyed row')
    })

    it('a deletion that was called off does not keep its link open', async () => {
      await subscribe(h.clock.now().getTime() + 20 * DAY)
      const { token } = await request()
      await callProcedure(h, owner, 'deletion.cancel', 'mutation', {})

      h.clock.advance(EXPORT_RETENTION_MS + DAY)
      await resumeDeletions(deps)

      assert.equal((await held()).destroyed, true, 'the link for a deletion that never happened was left open')
      assert.equal((await download(token)).status, 404)
    })
  },
)
