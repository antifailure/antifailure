import type { Clock } from '../clock.ts'
import type { Billing } from './index.ts'
import type { PaidPlan } from './plans.ts'
import type { StripeClient, StripePrice } from './stripe.ts'

const TTL_MS = 10 * 60 * 1000
const TIMEOUT_MS = 3_000

type PlanPrice = {
  amount: number
  currency: string
  interval: NonNullable<StripePrice['interval']>
  intervalCount: number
}

type Entry = { expires: number; result: Promise<PlanPrice | null> }

// Clients can belong to different Stripe accounts.
const caches = new WeakMap<StripeClient, Map<string, Entry>>()

async function readPrice(client: StripeClient, id: string): Promise<PlanPrice | null> {
  const controller = new AbortController()
  let timer: ReturnType<typeof setTimeout> | undefined
  // Bound the wait even if the transport ignores cancellation.
  const deadline = new Promise<null>((resolve) => {
    timer = setTimeout(() => {
      resolve(null)
      controller.abort()
    }, TIMEOUT_MS)
  })
  try {
    const price = await Promise.race([client.getPrice(id, controller.signal), deadline])
    if (!price?.active || !price.interval) return null
    const { unitAmount, currency, interval, intervalCount } = price
    return { amount: unitAmount, currency, interval, intervalCount }
  } catch {
    return null
  } finally {
    clearTimeout(timer)
  }
}

function cachedPrice(client: StripeClient, id: string, clock: Clock): Promise<PlanPrice | null> {
  const cache = caches.get(client) ?? new Map<string, Entry>()
  caches.set(client, cache)
  const hit = cache.get(id)
  if (hit && hit.expires > clock.monotonicMs()) return hit.result

  // Share the pending read. Only a usable answer starts the ten minutes.
  const entry: Entry = {
    expires: Infinity,
    result: readPrice(client, id).then((price) => {
      if (price) entry.expires = clock.monotonicMs() + TTL_MS
      else cache.delete(id)
      return price
    }),
  }
  cache.set(id, entry)
  return entry.result
}

export async function planPrices(billing: Billing | null, plans: readonly PaidPlan[], clock: Clock) {
  const prices: Partial<Record<PaidPlan, PlanPrice>> = {}
  if (!billing) return prices
  await Promise.all(plans.map(async (plan) => {
    const id = billing.config.prices[plan]
    if (!id) return
    const price = await cachedPrice(billing.client, id, clock)
    if (price) prices[plan] = price
  }))
  return prices
}
