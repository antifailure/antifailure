/**
 * Which subscription the Plan page treats as the organization's own.
 *
 * The control plane keeps a subscription's row after Stripe ends it, with the
 * status `canceled` or `incomplete_expired`, and reports the newest row when
 * none is live. A row is therefore not the same thing as a subscription. One
 * in an ended status cannot come back, and the server's checkout lets a new
 * purchase through for exactly those statuses, so the page offers the plans
 * again rather than a Manage button and a Cancel that the server refuses.
 */

/** Stripe statuses after which a subscription is over, as billing/plans.ts
 *  has them in TERMINAL_STATUSES. Deliberately not "everything that is not
 *  live": a status Stripe adds later is not taken to be over. */
export const ENDED_STATUSES: readonly string[] = ["canceled", "incomplete_expired"];

/** The subscription to show and manage, or null when there is none to manage
 *  and the plans can be bought. */
export function currentSubscription<T extends { status: string }>(subscription: T | null): T | null {
  if (subscription === null) return null;
  return ENDED_STATUSES.includes(subscription.status) ? null : subscription;
}
