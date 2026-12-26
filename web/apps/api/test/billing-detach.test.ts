// A card removed at Stripe, delivered the way Stripe delivers it.
//
// When a payment method is detached, the object in the event is the payment
// method as it stands AFTER the detach, so its `customer` is null. The customer
// it was taken from is carried beside the object, in
// `data.previous_attributes.customer`. The test that covered detaching wrote
// the event by hand with the customer still on the object, which is the one
// shape Stripe does not send for this event, so the handler was only ever
// proved against a delivery that cannot arrive.
//
// These deliver the real shape, through the same parser the webhook route uses.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { randomUUID } from 'node:crypto'
import {
  available,
  dropOrg,
  seedOrg,
  startApi,
  stripeAgainstMockPack,
  type ApiHarness,
  type Org,
} from './harness.ts'
import { attachCustomer, readBillingState } from '../src/billing/store.ts'
import { handleStripeDelivery, parseStripeEvent, type Billing } from '../src/billing/index.ts'

const CARD = { brand: 'visa', last4: '4242', exp_month: 12, exp_year: 2034 }

/** An event envelope as it arrives, with whatever sits beside the object. */
function envelope(
  type: string,
  object: Record<string, unknown>,
  created: Date,
  previous?: Record<string, unknown>,
): string {
  return JSON.stringify({
    id: `evt_${randomUUID().replaceAll('-', '')}`,
    object: 'event',
    api_version: '2024-06-20',
    created: Math.floor(created.getTime() / 1000),
    livemode: false,
    type,
    pending_webhooks: 0,
    request: { id: null, idempotency_key: null },
    data: previous ? { object, previous_attributes: previous } : { object },
  })
}

describe(
  'a payment method detached at Stripe',
  { skip: (await available()) ? false : 'no Postgres at AF_TEST_DATABASE_URL' },
  () => {
    let h: ApiHarness
    let billing: Billing
    const orgs: Org[] = []

    before(async () => {
      const stripe = await stripeAgainstMockPack()
      billing = stripe.billing
      h = await startApi({ stripe: billing })
    })
    after(async () => {
      for (const org of orgs) await dropOrg(h.admin, org.orgId)
      await h.close()
    })

    async function fresh(label: string): Promise<{ org: Org; customerId: string; card: string }> {
      const org = await seedOrg(h.admin, label)
      orgs.push(org)
      const suffix = randomUUID().slice(0, 8)
      return { org, customerId: `cus_${label.replaceAll('-', '')}${suffix}`, card: `pm_${suffix}` }
    }

    function deliver(raw: string) {
      const event = parseStripeEvent(raw)
      assert.ok(event, 'the fixture is not a Stripe event')
      return handleStripeDelivery(h.pool, h.clock, billing.config, event, h.analytics)
    }

    function attached(card: string, customerId: string, at: Date): string {
      return envelope(
        'payment_method.attached',
        { id: card, object: 'payment_method', type: 'card', customer: customerId, card: CARD },
        at,
      )
    }

    /** The detach as Stripe sends it: no customer on the object any more. */
    function detached(card: string, customerId: string | null, at: Date): string {
      return envelope(
        'payment_method.detached',
        { id: card, object: 'payment_method', type: 'card', customer: null, card: CARD },
        at,
        customerId === null ? undefined : { customer: customerId },
      )
    }

    async function detachedAt(card: string): Promise<Date | null | undefined> {
      const [row] = await h.admin<{ detached_at: Date | null }[]>`
        SELECT detached_at FROM payment_methods WHERE stripe_payment_method_id = ${card}`
      return row ? row.detached_at : undefined
    }

    it('is recorded, so the card stops being shown as the one on file', async () => {
      const { org, customerId, card } = await fresh('detach')
      await h.admin`
        INSERT INTO billing_customers (org_id, stripe_customer_id, email)
        VALUES (${org.orgId}, ${customerId}, 'billing@example.test')`

      await deliver(attached(card, customerId, h.clock.now()))
      assert.equal(await detachedAt(card), null, 'the card was not recorded when it was attached')
      const before = await h.pool.withTenant({ orgId: org.orgId }, (db) => readBillingState(db, org.orgId))
      assert.equal(before.paymentMethod?.last4, '4242')

      const outcome = await deliver(detached(card, customerId, new Date(h.clock.now().getTime() + 1000)))

      assert.equal(outcome.handled, true, `the detach was not acted on: ${outcome.detail}`)
      assert.ok(await detachedAt(card), 'the card was removed at Stripe and is still recorded as attached')
      const after = await h.pool.withTenant({ orgId: org.orgId }, (db) => readBillingState(db, org.orgId))
      assert.equal(after.paymentMethod, null, 'the billing page still shows a card that was removed')
    })

    it('is applied on replay when it arrived before the organization held the customer', async () => {
      const { org, customerId, card } = await fresh('detach-early')

      const first = await deliver(attached(card, customerId, h.clock.now()))
      assert.match(first.detail, /no organization holds this customer yet/)
      const second = await deliver(detached(card, customerId, new Date(h.clock.now().getTime() + 1000)))
      assert.equal(second.handled, true, `the detach was not recorded for later: ${second.detail}`)

      // The stored event is the object alone, which names no customer, so the
      // replay has to take the customer from the scope it is replayed under.
      const result = await h.pool.withTenant({ orgId: org.orgId }, (db) =>
        attachCustomer(db, h.clock, billing.config, org.orgId, { id: customerId, email: null }, h.analytics),
      )
      assert.equal(result.resolved, 2, 'the waiting events were not both replayed')
      assert.ok(await detachedAt(card), 'the replayed detach did not record the card as removed')
    })

    it('is recorded when it carries the same second as the attach, in either order', async () => {
      // Stripe stamps events in whole seconds, so a card added and removed in
      // one second gives both events one time.
      const at = new Date(Math.floor(h.clock.now().getTime() / 1000) * 1000)
      for (const order of ['attach first', 'detach first'] as const) {
        const { org, customerId, card } = await fresh('detach-tie')
        await h.admin`
          INSERT INTO billing_customers (org_id, stripe_customer_id, email)
          VALUES (${org.orgId}, ${customerId}, 'billing@example.test')`
        const both = [attached(card, customerId, at), detached(card, customerId, at)]
        if (order === 'detach first') both.reverse()
        for (const raw of both) await deliver(raw)

        assert.ok(await detachedAt(card), `${order}: the card removed in the second it was added is still attached`)
        const state = await h.pool.withTenant({ orgId: org.orgId }, (db) => readBillingState(db, org.orgId))
        assert.equal(state.paymentMethod, null, `${order}: the billing page still shows the removed card`)
      }
    })

    it('with no customer anywhere is still acknowledged and left alone', async () => {
      const { card } = await fresh('detach-nobody')
      const outcome = await deliver(detached(card, null, h.clock.now()))
      assert.equal(outcome.handled, false)
      assert.equal(await detachedAt(card), undefined)
    })

    it('is the only event that is scoped by what an object used to say', async () => {
      // A previous customer on any other event is history, not ownership. An
      // attach that names no customer must not be filed under the one the
      // payment method used to belong to.
      const { org, customerId, card } = await fresh('detach-only')
      await h.admin`
        INSERT INTO billing_customers (org_id, stripe_customer_id, email)
        VALUES (${org.orgId}, ${customerId}, 'billing@example.test')`
      const outcome = await deliver(
        envelope(
          'payment_method.attached',
          { id: card, object: 'payment_method', type: 'card', customer: null, card: CARD },
          h.clock.now(),
          { customer: customerId },
        ),
      )
      assert.equal(outcome.handled, false)
      assert.equal(await detachedAt(card), undefined)
    })
  },
)
