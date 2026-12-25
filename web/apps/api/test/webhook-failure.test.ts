// A webhook delivery that fails on this side, from GitHub and from Stripe.
//
// Both endpoints answer 500 to a failure on this side, because that is what
// tells the sender the delivery did not land: Stripe retries it, and GitHub
// lists it as failed for somebody to redeliver. What this file is about is
// everything else that answer used to do. Each endpoint caught its own failure
// and answered with the error's message, and the message of a failed query is
// the statement followed by its parameters. So the party that called was sent
// the statement and its parameters, to keep in a delivery log this control
// plane does not own, and this side kept nothing to read: no log line, and no
// row in the failure store, which is the one place an operator with no log
// aggregation reads what is failing.
//
// The failures here are real ones, produced the way failures-endtoend.test.ts
// produces them: a CHECK constraint that cannot pass, on a table the delivery
// writes. Nothing throws a fixture.

import { after, before, describe, it } from 'node:test'
import assert from 'node:assert/strict'
import { createHmac, randomUUID } from 'node:crypto'
import {
  available, dropOrg, seedOrg, startApi, stripeAgainstMockPack, type ApiHarness, type Org,
} from './harness.ts'

const hasDatabase = await available()

const GITHUB_SECRET = 'webhook-failure-github-secret'

interface Failure {
  error: { code: string; message: string; resolution: string }
  requestId: string
}

describe('a webhook delivery that fails on this side', { skip: hasDatabase ? false : 'no Postgres at AF_TEST_DATABASE_URL' }, () => {
  let h: ApiHarness
  let org: Org
  let stripeSecret: string
  const logins: string[] = []

  before(async () => {
    const stripe = await stripeAgainstMockPack()
    stripeSecret = stripe.config.webhookSecret
    h = await startApi({ githubWebhookSecret: GITHUB_SECRET, stripe: stripe.billing })
    org = await seedOrg(h.admin, 'hookfail')
  })

  after(async () => {
    const rows = await h.admin<{ id: string }[]>`
      SELECT id FROM organizations WHERE github_login = ANY(${logins})`
    for (const row of rows) await dropOrg(h.admin, row.id)
    await dropOrg(h.admin, org.orgId)
    await h.close()
  })

  async function recorded() {
    await h.failures.flush()
    return h.admin<{ source: string; route: string; provider_code: string | null; last_request_id: string | null }[]>`
      SELECT source, route, provider_code, last_request_id
      FROM control_plane_failures ORDER BY route`
  }

  /** The answer every other failure on this server gets, and nothing else. */
  function assertSaysNothing(text: string, secrets: string[]): Failure {
    const body = JSON.parse(text) as Failure
    assert.equal(body.error.code, 'AF-CP-003')
    assert.ok(body.requestId, 'the answer carries nothing to find the failure by')
    assert.ok(!text.includes('Failed query'), `the driver's message was sent to the caller: ${text}`)
    assert.ok(!/INSERT|UPDATE|SELECT/.test(text), `a statement was sent to the caller: ${text}`)
    for (const secret of secrets) {
      assert.ok(!text.includes(secret), `a parameter of the statement was sent to the caller: ${text}`)
    }
    return body
  }

  it('from GitHub: answers 500 without the statement, records it, and still takes the redelivery', async () => {
    await h.admin`DELETE FROM control_plane_failures`
    const login = `hookfail-${randomUUID().slice(0, 8)}`
    logins.push(login)
    const raw = JSON.stringify({
      action: 'created',
      installation: { id: 880_000_001, account: { login, type: 'Organization' } },
      sender: { id: 880_000_002, login: 'somebody' },
      repositories: [],
    })
    const deliveryId = `hookfail-${randomUUID()}`
    const deliver = () =>
      h.fetch('/webhooks/github', {
        method: 'POST',
        headers: {
          'content-type': 'application/json',
          'x-github-event': 'installation',
          'x-github-delivery': deliveryId,
          'x-hub-signature-256': 'sha256=' + createHmac('sha256', GITHUB_SECRET).update(raw, 'utf8').digest('hex'),
        },
        body: raw,
      })

    await h.admin`ALTER TABLE github_installations ADD CONSTRAINT hook_forced_failure CHECK (false) NOT VALID`
    let failed: Response
    try {
      failed = await deliver()
    } finally {
      await h.admin`ALTER TABLE github_installations DROP CONSTRAINT hook_forced_failure`
    }
    assert.equal(failed.status, 500, 'the delivery under test did not actually fail')
    const body = assertSaysNothing(await failed.text(), [login, '880000001'])

    const found = await recorded()
    assert.equal(found.length, 1, 'a delivery that failed left nothing in the failure store')
    assert.equal(found[0]!.source, 'http')
    assert.equal(found[0]!.route, 'POST /webhooks/github')
    // 23514 is check_violation: the driver's code, which is what is safe to keep.
    assert.equal(found[0]!.provider_code, '23514')
    assert.equal(found[0]!.last_request_id, body.requestId)

    // The reason the endpoint answers 500 at all. The claim on this delivery
    // was given back, so a redelivery of it is handled, rather than refused as
    // a delivery somebody is still handling or answered as a replay of one
    // that never landed.
    const retried = await deliver()
    assert.equal(retried.status, 200, 'the redelivery was refused')
    const outcome = (await retried.json()) as { handled: boolean; replay?: boolean }
    assert.equal(outcome.handled, true)
    assert.notEqual(outcome.replay, true, 'the redelivery was answered as a replay of a delivery that had failed')
    const [installed] = await h.admin<{ n: string }[]>`
      SELECT count(*) AS n FROM github_installations WHERE account_login = ${login}`
    assert.equal(Number(installed!.n), 1, 'the redelivery did not record the installation')
  })

  it('from Stripe: answers 500 without the billing object, records it, and still takes the retry', async () => {
    await h.admin`DELETE FROM control_plane_failures`
    const customerId = `cus_hookfail${randomUUID().slice(0, 8)}`
    await h.admin`
      INSERT INTO billing_customers (org_id, stripe_customer_id, email)
      VALUES (${org.orgId}, ${customerId}, 'billing@example.test')`
    const eventId = `evt_${randomUUID().replaceAll('-', '')}`
    const subscriptionId = `sub_hookfail${randomUUID().slice(0, 8)}`
    const raw = JSON.stringify({
      id: eventId,
      object: 'event',
      api_version: '2024-06-20',
      created: Math.floor(h.clock.now().getTime() / 1000),
      livemode: false,
      type: 'customer.subscription.created',
      data: {
        object: {
          id: subscriptionId,
          object: 'subscription',
          customer: customerId,
          status: 'active',
          current_period_start: 1767225600,
          current_period_end: 1769904000,
          cancel_at_period_end: false,
          canceled_at: null,
          items: {
            object: 'list',
            has_more: false,
            data: [{ id: 'si_hookfail', object: 'subscription_item', quantity: 2, price: { id: 'price_team_afmock', object: 'price' } }],
          },
        },
      },
    })
    const deliver = () => {
      // Stripe signs the second it sent, and the endpoint checks it against a
      // clock this suite holds still.
      const t = Math.floor(h.clock.now().getTime() / 1000)
      const mac = createHmac('sha256', stripeSecret).update(`${t}.${raw}`, 'utf8').digest('hex')
      return h.fetch('/webhooks/stripe', {
        method: 'POST',
        headers: { 'content-type': 'application/json', 'stripe-signature': `t=${t},v1=${mac}` },
        body: raw,
      })
    }

    await h.admin`ALTER TABLE billing_events ADD CONSTRAINT hook_forced_failure CHECK (false) NOT VALID`
    let failed: Response
    try {
      failed = await deliver()
    } finally {
      await h.admin`ALTER TABLE billing_events DROP CONSTRAINT hook_forced_failure`
    }
    assert.equal(failed.status, 500, 'the delivery under test did not actually fail')
    const body = assertSaysNothing(await failed.text(), [customerId, subscriptionId, eventId])

    const found = await recorded()
    assert.equal(found.length, 1, 'a delivery that failed left nothing in the failure store')
    assert.equal(found[0]!.route, 'POST /webhooks/stripe')
    assert.equal(found[0]!.provider_code, '23514')
    assert.equal(found[0]!.last_request_id, body.requestId)

    // And Stripe's retry is the event that gives the organization its plan, so
    // it has to land. Nothing was given back here: the failed attempt's claim
    // was rolled back with the rest of its transaction.
    const retried = await deliver()
    assert.equal(retried.status, 200, 'the retry was refused')
    const [row] = await h.admin<{ plan: string }[]>`
      SELECT plan FROM subscriptions WHERE stripe_subscription_id = ${subscriptionId}`
    assert.equal(row?.plan, 'team', 'the retry did not record the subscription')
  })
})
