/** The plans there are, a copy of PLAN_QUOTAS in web/apps/api/src/limits.ts, which
 *  the console cannot import. The server refuses any other name. */
export const PLANS = [
  { name: "free", label: "Free" },
  { name: "team", label: "Team" },
  { name: "enterprise", label: "Enterprise" },
] as const;

/** What the form starts with: the plan they are on, also when it was saved with
 *  another spelling, and nothing when there is no such plan. */
export function planToStartWith(plan: string): string {
  return PLANS.find((one) => one.name === plan.trim().toLowerCase())?.name ?? "";
}

/** False for a name that is no plan. The server gives such an organization the free limits. */
export function isPlan(plan: string): boolean {
  return PLANS.some((one) => one.name === plan);
}
