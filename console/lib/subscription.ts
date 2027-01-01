import { minorUnitsPerUnit } from "./minor-units.ts";

interface PlanPrice {
  amount: number;
  currency: string;
  interval: "day" | "week" | "month" | "year";
  intervalCount: number;
}

export type PlanPrices = Partial<Record<string, PlanPrice>>;

export function planPriceNote(price: PlanPrice | null | undefined): string {
  const unknown = "Stripe shows the price before you pay.";
  if (!price) return unknown;
  const { amount, currency, interval, intervalCount } = price;
  if (
    !Number.isSafeInteger(amount) || amount < 0 ||
    typeof currency !== "string" || !/^[a-z]{3}$/i.test(currency) ||
    !["day", "week", "month", "year"].includes(interval) ||
    !Number.isSafeInteger(intervalCount) || intervalCount < 1
  ) return unknown;

  const units = amount / minorUnitsPerUnit(currency);
  const money = new Intl.NumberFormat("en-US", {
    style: "currency",
    currency,
    minimumFractionDigits: Number.isInteger(units) ? 0 : 2,
    maximumFractionDigits: 2,
  }).format(units);
  const period = intervalCount === 1 ? `a ${interval}` : `every ${intervalCount} ${interval}s`;
  return `${money} ${period} for the whole organization.`;
}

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

/** Whether a refusal is about the plan. Each one ends by offering to change it. */
export function planLimit(message: string | null | undefined): boolean {
  return /\bchange the plan\b/.test(message ?? "");
}
