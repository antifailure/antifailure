// How sure a rate is, given how few simulated users it came from.
//
// "3 of 40" is a sample. The Wilson interval is used rather than the textbook
// one because it stays inside 0 and 1 and says something useful at 0 of 10,
// where the textbook interval claims to be certain.

import type { UserRate } from './types.ts';

const Z = 1.959964;

export function wilson(affected: number, exposed: number): { readonly low: number; readonly high: number } {
  if (exposed <= 0) return { low: 0, high: 1 };
  const p = affected / exposed;
  const z2 = Z * Z;
  const mid = (p + z2 / (2 * exposed)) / (1 + z2 / exposed);
  const half = (Z / (1 + z2 / exposed)) * Math.sqrt((p * (1 - p)) / exposed + z2 / (4 * exposed * exposed));
  return { low: Math.max(0, mid - half), high: Math.min(1, mid + half) };
}

/** rate summarises which users met a finding, out of those who could have. */
export function rate(affected: readonly number[], exposed: number): UserRate {
  return { affected: affected.length, exposed, ...wilson(affected.length, exposed), first: Math.min(...affected) };
}
