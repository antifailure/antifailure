// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

import assert from 'node:assert/strict'
import { createHmac, randomUUID } from 'node:crypto'
import { after, before, describe, it } from 'node:test'
import { clearExtensions, registerExtension } from '@antifailure/api'
import {
  available, callProcedure, dropOrg, seedOrg, signInAs, startApi, stripeAgainstMockPack,
  type ApiHarness, type Org, type SignedIn,
} from '../../../../web/apps/api/test/harness.ts'
import { licensed } from '../../features/src/features.ts'
import { gatedByLicence } from '../../server/src/gate.ts'
import { recordExtension } from '../src/routes.ts'

type Buyer = { org: Org; owner: SignedIn }
type Plan = 'team' | 'enterprise'

describe('hosted purchases', { skip: !(await available()) }, async () => {
  let h: ApiHarness
  const buyers: Buyer[] = []
  const orders = new Map<string, URLSearchParams>()
  const stripe = await stripeAgainstMockPack()

  before(async () => {
    // Use the customer and price actually sent to checkout in the signed event.
    const mock = stripe.config.fetch!
    stripe.config.fetch = async (input, init) => {
      const url = new URL(input instanceof Request ? input.url : String(input))
      if (url.pathname === '/v1/checkout/sessions' && init?.method === 'POST') {
        const order = new URLSearchParams(String(init.body))
        orders.set(order.get('client_reference_id')!, order)
      }
      return mock(input, init)
    }
    registerExtension(gatedByLicence(recordExtension({
      get pool() { return h.pool }, get clock() { return h.clock },
    }), {
      org: 'test', now: () => h.clock.now(),
      claims: {
        id: 'test', org: 'test', features: [], seats: 0, plan: 'enterprise', graceDays: 1,
        issuedAt: null, expiresAt: new Date('2099-01-01'), trial: false, keyId: 'test',
      },
    }))
    h = await startApi({ stripe: stripe.billing })
  })

  after(async () => {
    clearExtensions()
    for (const { org, owner } of buyers) {
      await dropOrg(h.admin, org.orgId)
      await h.admin`DELETE FROM users WHERE id = ${owner.userId}`
    }
    if (h) await h.close()
  })

  async function newBuyer() {
    const org = await seedOrg(h.admin, 'activation')
    const buyer = { org, owner: await signInAs(h, org, 'owner') }
    buyers.push(buyer)
    return buyer
  }

  async function checkout({ org, owner }: Buyer, plan: Plan) {
    const res = await callProcedure(h, owner, 'subscriptions.checkout', 'mutation', {
      plan, successUrl: 'https://app.test/done', cancelUrl: 'https://app.test/cancel',
    })
    assert.equal(res.status, 200, JSON.stringify(res.body))
    const order = orders.get(org.orgId)
    assert.ok(order)
    const customer = order.get('customer')
    const price = order.get('line_items[0][price]')
    assert.ok(customer)
    assert.equal(price, stripe.config.prices[plan])
    return {
      id: `sub_${randomUUID()}`, customer, created: Math.floor(h.clock.now().getTime() / 1000),
      items: { data: [{ price: { id: price }, quantity: 1 }] },
    }
  }

  async function notify(subscription: Awaited<ReturnType<typeof checkout>>, status: string, type = 'created') {
    const t = Math.floor(h.clock.now().getTime() / 1000)
    const body = JSON.stringify({
      id: `evt_${randomUUID()}`, type: `customer.subscription.${type}`, created: t, livemode: false,
      data: { object: { ...subscription, status } },
    })
    const signature = createHmac('sha256', stripe.config.webhookSecret).update(`${t}.${body}`).digest('hex')
    const res = await h.fetch('/webhooks/stripe', {
      method: 'POST', body, headers: { 'stripe-signature': `t=${t},v1=${signature}` },
    })
    assert.equal(res.status, 200)
    assert.equal((await res.json() as { handled: boolean }).handled, true)
  }

  async function checkAccess({ org, owner }: Buyer, plan: Plan | 'free') {
    // Refill the export rate limit without changing the signed-in session.
    h.clock.advance(2100)
    const res = await h.fetch('/enterprise/changes/export.csv', { headers: { cookie: owner.cookie } })
    assert.equal(res.status, plan === 'free' ? 402 : 200, org.slug)
    for (const key of ['sso', 'scim', 'rbac', 'audit_stream'] as const) {
      assert.equal(await licensed(h.pool, org.orgId, key, h.clock.now()), plan === 'enterprise', key)
    }
  }

  async function accessOf({ owner }: Buyer) {
    const res = await callProcedure(h, owner, 'billing.get', 'query', undefined)
    assert.equal(res.status, 200, JSON.stringify(res.body))
    const { plan, entitlements } = (res.body as {
      result: { data: { plan: string; entitlements: unknown[] } }
    }).result.data
    assert.ok(entitlements.length)
    return { plan, entitlements }
  }

  it('activates ten purchases within five minutes each without changing other teams', async (t) => {
    // Keep one free team throughout, alongside future buyers and already paid teams.
    await newBuyer()
    const customers = []
    for (let i = 0; i < 10; i++) customers.push(await newBuyer())
    for (const [i, buyer] of customers.entries()) {
      const plan = i % 2 === 0 ? 'team' : 'enterprise'
      const others = buyers.filter((b) => b !== buyer)
      const before = await Promise.all(others.map(accessOf))
      const subscription = await checkout(buyer, plan)
      await checkAccess(buyer, 'free')

      // Measure real elapsed time, not the harness clock used for rate limits.
      const start = performance.now()
      await notify(subscription, 'active')
      await checkAccess(buyer, plan)
      assert.equal((await accessOf(buyer)).plan, plan)
      const elapsed = performance.now() - start
      assert.ok(elapsed <= 300_000, `${plan} activation took ${elapsed} ms`)
      assert.deepEqual(await Promise.all(others.map(accessOf)), before)
      t.diagnostic(`Purchase ${i + 1}: ${plan} in ${Math.ceil(elapsed)} ms, ${others.length} other teams unchanged`)
    }
  })

  it('checkout alone leaves exports and Enterprise features off', async () => {
    const buyer = await newBuyer()
    await checkout(buyer, 'enterprise')
    await checkAccess(buyer, 'free')
  })

  for (const [status, initial, expected] of [
    ['incomplete', null, 'free'],
    ['incomplete_expired', 'incomplete', 'free'],
    ['trialing', null, 'enterprise'],
    ['active', 'incomplete', 'enterprise'],
    ['past_due', 'active', 'enterprise'],
    ['unpaid', 'past_due', 'free'],
    ['paused', 'trialing', 'free'],
    ['canceled', 'active', 'free'],
  ] as const) {
    it(`${status} gives ${expected} access`, async () => {
      const buyer = await newBuyer()
      const subscription = await checkout(buyer, 'enterprise')
      if (initial) {
        await notify(subscription, initial)
        await checkAccess(buyer, initial === 'incomplete' ? 'free' : 'enterprise')
      }
      await notify(subscription, status, status === 'canceled' ? 'deleted' : initial ? 'updated' : 'created')
      await checkAccess(buyer, expected)
    })
  }
})
