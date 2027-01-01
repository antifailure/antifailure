// What the control plane holds about an organization's billing, and the two
// operations that are not a webhook.
//
// ATTACHING a customer is where an organization gets a Stripe identity, and it
// is the moment that resolves every delivery that arrived before it existed.
// That is not an optimisation: a row created after the event that was waiting
// for it has to resolve itself, because the event is not coming again.
//
// RECONCILING is the answer to the delivery that never arrives. Nothing in a
// webhook handler can fix a webhook that was not made, so this asks Stripe what
// it believes and writes that down. It is the difference between a missed
// delivery costing a delay and a missed delivery costing a customer the plan
// they are paying for.

import { sql } from 'drizzle-orm'
import type { Db, Pool } from '@antifailure/db'
import type { Clock } from '../clock.ts'
import type { Analytics } from '../analytics/record.ts'
import type { StripeCheckoutState, StripeClient, StripeSubscription } from './stripe.ts'
import { ENTITLING_STATUSES, LIVE_STATUSES, planForPrice, type StripeConfig } from './plans.ts'
import { lockBillingCustomer, recomputePlan, resolvePending, writeInvoice, writeSubscription } from './webhook.ts'

export interface BillingCustomer {
  orgId: string
  stripeCustomerId: string
  email: string | null
}

/** Everything a billing screen needs, in one read. */
export interface BillingState {
  plan: string
  customer: BillingCustomer | null
  subscription: {
    id: string
    plan: string
    status: string
    priceId: string | null
    /** What Stripe reported. A record of what was billed, never a grant: no
     *  entitlement reads it. See stripe.ts:StripeSubscription.quantity. */
    quantity: number
    currentPeriodStart: string | null
    currentPeriodEnd: string | null
    cancelAtPeriodEnd: boolean
    canceledAt: string | null
  } | null
  /** How many subscriptions are live at once. More than one is a duplicate
   *  purchase, which no constraint here refuses, so it is reported instead of
   *  being invisible. See migrations/0020_billing.sql. */
  liveSubscriptions: number
  paymentMethod: {
    brand: string | null
    last4: string | null
    expMonth: number | null
    expYear: number | null
  } | null
}

/**
 * Records the Stripe customer for an organization, and applies what was waiting
 * for it.
 *
 * Idempotent on the organization: a second call with a different Stripe
 * customer keeps the first, because two customers for one organization is a
 * double charge and the earlier one is the one Stripe has already been told
 * about. The caller is told which it ended up with rather than assuming.
 */
export async function attachCustomer(
  db: Db,
  clock: Clock,
  config: StripeConfig,
  orgId: string,
  customer: { id: string; email: string | null },
  analytics: Analytics,
): Promise<{ customerId: string; created: boolean; resolved: number }> {
  await lockBillingCustomer(db, customer.id)
  const now = clock.now().toISOString()
  const inserted = await db.execute<{ stripe_customer_id: string }>(sql`
    INSERT INTO billing_customers (org_id, stripe_customer_id, email, created_at, updated_at)
    VALUES (${orgId}::uuid, ${customer.id}, ${customer.email}, ${now}, ${now})
    ON CONFLICT (org_id) DO NOTHING
    RETURNING stripe_customer_id`)

  if (inserted.length === 0) {
    const existing = await db.execute<{ stripe_customer_id: string }>(sql`
      SELECT stripe_customer_id FROM billing_customers WHERE org_id = ${orgId}::uuid`)
    return { customerId: existing[0]!.stripe_customer_id, created: false, resolved: 0 }
  }

  // In the same transaction as the insert. Half of this happening would leave a
  // customer attached with its events still unresolved, which looks exactly
  // like the bug this exists to prevent.
  const { resolved } = await resolvePending(db, clock, config, orgId, customer.id, analytics)
  return { customerId: customer.id, created: true, resolved }
}

/** Everything a billing screen needs, in one read. */
export async function readBillingState(db: Db, orgId: string): Promise<BillingState> {
  const org = await db.execute<{ plan: string }>(sql`
    SELECT plan FROM organizations WHERE id = ${orgId}::uuid`)

  const customer = await db.execute<{ stripe_customer_id: string; email: string | null }>(sql`
    SELECT stripe_customer_id, email FROM billing_customers WHERE org_id = ${orgId}::uuid`)

  const liveStatuses = sql.join(LIVE_STATUSES.map((status) => sql`${status}`), sql`, `)
  const subscription = await db.execute<SubscriptionRow>(sql`
    SELECT stripe_subscription_id, plan, status, price_id, quantity,
           current_period_start, current_period_end, cancel_at_period_end, canceled_at
    FROM subscriptions WHERE org_id = ${orgId}::uuid
    ORDER BY (status IN (${liveStatuses})) DESC, created_at DESC, stripe_subscription_id DESC LIMIT 1`)

  // Each status as its own bind parameter. Interpolating a JavaScript array
  // into `= ANY(...)` produces a row expression rather than an array, which
  // Postgres refuses, and the refusal reaches the caller as a 500 on the
  // billing screen.
  const live = await db.execute<{ n: string }>(sql`
    SELECT count(*) AS n FROM subscriptions
    WHERE org_id = ${orgId}::uuid AND status IN (${liveStatuses})`)

  // The newest card that has not been detached. A person recognises their card
  // by its last four digits and nothing else here is any use to them.
  const method = await db.execute<{
    brand: string | null
    last4: string | null
    exp_month: number | null
    exp_year: number | null
  }>(sql`
    SELECT brand, last4, exp_month, exp_year FROM payment_methods
    WHERE org_id = ${orgId}::uuid AND detached_at IS NULL
    ORDER BY created_at DESC LIMIT 1`)

  const row = subscription[0]
  return {
    plan: org[0]?.plan ?? 'free',
    customer: customer[0]
      ? { orgId, stripeCustomerId: customer[0].stripe_customer_id, email: customer[0].email }
      : null,
    subscription: row
      ? {
          id: row.stripe_subscription_id,
          plan: row.plan,
          status: row.status,
          priceId: row.price_id,
          quantity: row.quantity,
          currentPeriodStart: asIso(row.current_period_start),
          currentPeriodEnd: asIso(row.current_period_end),
          cancelAtPeriodEnd: row.cancel_at_period_end,
          canceledAt: asIso(row.canceled_at),
        }
      : null,
    liveSubscriptions: Number(live[0]?.n ?? 0),
    paymentMethod: method[0]
      ? {
          brand: method[0].brand,
          last4: method[0].last4,
          expMonth: method[0].exp_month,
          expYear: method[0].exp_year,
        }
      : null,
  }
}

/** Fill a missing row only. A webhook that got here first, including a
 * cancellation, takes precedence over the checkout snapshot. */
export async function recoverCheckout(
  db: Db,
  clock: Clock,
  config: StripeConfig,
  orgId: string,
  session: StripeCheckoutState,
  subscription: StripeSubscription,
  readStarted: Date,
  analytics: Analytics,
): Promise<boolean> {
  if (
    session.status !== 'complete' || !session.attemptId ||
    session.subscriptionId !== subscription.id || session.customerId !== subscription.customerId ||
    !ENTITLING_STATUSES.includes(subscription.status) || !planForPrice(config, subscription.priceId)
  ) return false

  // Take the same lock as writeSubscription before checking for a racing
  // delivery. Recheck ownership and terms after both network reads.
  await db.execute(sql`SELECT id FROM organizations WHERE id = ${orgId}::uuid FOR UPDATE`)
  const match = await db.execute(sql`
    SELECT 1 FROM billing_checkout_attempts a
    JOIN billing_customers c USING (org_id, stripe_customer_id)
    WHERE a.org_id = ${orgId}::uuid AND a.attempt_id::text = ${session.attemptId}
      AND a.stripe_session_id = ${session.id} AND a.stripe_customer_id = ${session.customerId}
      AND a.price_id = ${subscription.priceId}
      AND NOT EXISTS (
        SELECT 1 FROM subscriptions
        WHERE org_id = a.org_id AND stripe_subscription_id = ${subscription.id}
      )
    FOR UPDATE OF a`)
  if (!match.length) return false
  // This is the first observation, not an update to an existing row. A
  // cancellation during the lookup can arrive after this transaction.
  const observed = new Date(Math.floor(readStarted.getTime() / 1000) * 1000)
  const written = await writeSubscription(db, clock, config, orgId, subscription, observed, analytics)
  return written.outcome === 'applied'
}

/** What reconciliation found, per subscription it asked about. */
export interface Reconciliation {
  checked: number
  changed: number
  notes: string[]
}

/**
 * Asks Stripe what it believes and writes that down.
 *
 * The fix for the delivery that never arrives, and the only one there is. It
 * runs against every subscription this organization has a row for, not only the
 * live ones, because the state that goes wrong is precisely a row this control
 * plane believes is live and Stripe cancelled a week ago.
 *
 * A subscription Stripe has never heard of changes nothing and is reported.
 * Marking it cancelled would be the obvious thing and it is wrong: an
 * identifier from a different Stripe account reads exactly the same way, and
 * downgrading somebody because a key was rotated is a worse failure than an
 * out-of-date row that a person can see.
 *
 * The Stripe calls happen BEFORE the transaction opens. A transaction held
 * across a network call to a third party is a transaction whose length is
 * decided by that third party.
 *
 * WHY THIS TAKES STRIPE'S PERIOD END AND ORGANIZATION DELETION DOES NOT. The
 * two rules look like two authors disagreeing and they are one decision, so
 * they are written down on both sides rather than in neither. Reconciliation
 * is REPAIR: it runs because local state is presumed wrong, so the remote
 * answer wins outright, and that is the whole point of the route. Revoking an
 * entitlement is the opposite question, and the deletion state machine takes
 * the LATER of Stripe's answer and the local row on purpose. A response that
 * omits the period, or carries a stale one, would otherwise shorten the wait
 * and cut off an organization that is still paid up. Being late to revoke
 * costs a day of access somebody already bought. Being early takes away access
 * somebody is still entitled to, and there is no symmetric mistake to make.
 */
export async function reconcile(
  pool: Pool,
  clock: Clock,
  config: StripeConfig,
  client: StripeClient,
  orgId: string,
  analytics: Analytics,
): Promise<Reconciliation> {
  const read = await pool.withTenant({ orgId }, async (db) => ({
    customer: await db.execute<{ stripe_customer_id: string }>(sql`
      SELECT stripe_customer_id FROM billing_customers WHERE org_id = ${orgId}::uuid`),
  }))
  const attempt = await pool.withTenant({ orgId }, (db) =>
    db.execute<{ attempt_id: string; stripe_session_id: string | null }>(sql`
      SELECT attempt_id, stripe_session_id FROM billing_checkout_attempts
      WHERE org_id = ${orgId}::uuid`),
  )
  const customerId = read.customer[0]?.stripe_customer_id
  if (!customerId) {
    return { checked: 0, changed: 0, notes: ['this organization has no Stripe customer'] }
  }
  // Ask Stripe for the collection rather than asking only about local ids. A
  // missing customer.subscription.created webhook leaves no local id to query,
  // which made the old reconciliation unable to recover the exact outage it
  // claimed to handle.
  const [subscriptions, invoices] = await Promise.all([
    client
      .listSubscriptions(customerId, 50)
      .then((list) => ({ list, error: null as string | null }))
      .catch((err: unknown) => ({
        list: [],
        error: err instanceof Error ? err.message : String(err),
      })),
    client
      .listInvoices(customerId, 50)
      .then((list) => ({ list, error: null as string | null }))
      .catch((err: unknown) => ({
        list: [],
        error: err instanceof Error ? err.message : String(err),
      })),
  ])

  // The checkout attempt, asked about OUTSIDE the transaction. A recorded page
  // Stripe answers 404 for makes checkout refuse (billing/checkout.ts), and
  // this is the button that refusal names. The customer read above already
  // proved this account holds the customer, so a 404 for the page is a page
  // this account cannot take a payment on.
  const recorded = attempt[0]
  const session = recorded?.stripe_session_id
    ? await client.getCheckoutSession(recorded.stripe_session_id).catch(() => undefined)
    : undefined
  // The customer listing can lag behind a completed checkout. Only ask
  // about the subscription named by this organization's recorded page.
  const readStarted = clock.now()
  const missing = !subscriptions.error && session?.status === 'complete' &&
    session.customerId === customerId && session.attemptId === recorded?.attempt_id &&
    session.subscriptionId && !subscriptions.list.some((sub) => sub.id === session.subscriptionId)
    ? await client.getSubscription(session.subscriptionId).catch(() => null)
    : null

  return pool.withTenant({ orgId }, async (db) => {
    const notes: string[] = []
    let changed = 0
    if (session === null && recorded && !subscriptions.error) {
      // Compare and set on the attempt this read saw, so a checkout that moved
      // on in the meantime is not undone. A fresh attempt with no session is
      // what the next press claims, sweeps and opens.
      const retired = await db.execute(sql`
        UPDATE billing_checkout_attempts
        SET attempt_id = gen_random_uuid(), stripe_session_id = NULL, updated_at = ${clock.now().toISOString()}
        WHERE org_id = ${orgId}::uuid AND attempt_id = ${recorded.attempt_id}::uuid
          AND stripe_session_id = ${recorded.stripe_session_id}
        RETURNING attempt_id`)
      if (retired.length > 0) {
        changed += 1
        notes.push('a checkout Stripe has no record of was cleared, so the next Subscribe opens a new one')
      }
    }
    if (subscriptions.error) {
      notes.push(`subscriptions could not be read from Stripe (${subscriptions.error})`)
    }
    for (const subscription of subscriptions.list) {
      // This legacy watermark is a local observation time, not a provider
      // version. Moving it to request start fixes one ordering and breaks the
      // reverse. Snapshot/event ambiguity needs a persisted canonical refresh
      // protocol; this plan-selection repair does not claim to solve it.
      const written = await writeSubscription(
        db, clock, config, orgId, subscription, clock.now(), analytics,
      )
      if (written.outcome === 'applied') changed += 1
      notes.push(`${subscription.id}: ${subscription.status}, ${written.detail}`)
    }

    if (session && missing && await recoverCheckout(
      db, clock, config, orgId, session, missing, readStarted, analytics,
    )) {
      changed += 1
      notes.push('recovered the subscription from the completed checkout')
    }

    // Invoices too, and for the same reason. A missed invoice.paid delivery is
    // a gap in somebody's billing history, and the only way to notice one is to
    // ask Stripe what it issued.
    if (invoices.error) {
      notes.push(`invoices could not be read from Stripe (${invoices.error})`)
    } else {
      for (const invoice of invoices.list) {
        const written = await writeInvoice(db, clock, orgId, invoice, clock.now())
        if (written.outcome === 'applied') changed += 1
      }
      notes.push(`${invoices.list.length} invoices read from Stripe`)
    }

    if (!subscriptions.error) {
      notes.push(await recomputePlan(db, clock, orgId, analytics))
    }
    return { checked: subscriptions.list.length + (missing ? 1 : 0), changed, notes }
  })
}

interface SubscriptionRow extends Record<string, unknown> {
  stripe_subscription_id: string
  plan: string
  status: string
  price_id: string | null
  quantity: number
  current_period_start: Date | string | null
  current_period_end: Date | string | null
  cancel_at_period_end: boolean
  canceled_at: Date | string | null
}

function asIso(v: Date | string | null): string | null {
  if (v === null) return null
  return (v instanceof Date ? v : new Date(v)).toISOString()
}
