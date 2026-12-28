/**
 * How many minor units a currency counts to its unit, for the operator money
 * screens. Plain data with no imports, so it can be tested without a browser.
 *
 * The same zero-decimal list the server formats with (admin/money.ts): a
 * screen that disagreed with the confirmation it just showed would be worse
 * than either being wrong alone. Stripe counts these currencies in whole
 * units, so 500 is five hundred yen and not five.
 */
export const ZERO_DECIMAL: ReadonlySet<string> = new Set([
  "BIF", "CLP", "DJF", "GNF", "JPY", "KMF", "KRW", "MGA", "PYG",
  "RWF", "UGX", "VND", "VUV", "XAF", "XOF", "XPF",
]);

/** Currencies Stripe lists as zero-decimal but still takes as if they had two
 *  decimals, always ending in 00: 5 shillings is sent as 500. Their amount
 *  field counts a hundred to the unit, like a currency with cents. */
const SENT_AS_TWO_DECIMAL: ReadonlySet<string> = new Set(["UGX"]);

export function minorUnitsPerUnit(currency: string): number {
  const code = currency.toUpperCase();
  return ZERO_DECIMAL.has(code) && !SENT_AS_TWO_DECIMAL.has(code) ? 1 : 100;
}

/** "USD 1.00 is 100", "JPY 1 is 1" for a currency with no minor unit, or
 *  "UGX 1 is 100" for one Stripe still takes in hundredths: the sentence an
 *  amount field in minor units is read by. */
export function minorUnitHint(currency: string): string {
  const code = currency.toUpperCase();
  if (SENT_AS_TWO_DECIMAL.has(code)) return `${code} 1 is 100`;
  return minorUnitsPerUnit(code) === 1 ? `${code} 1 is 1` : `${code} 1.00 is 100`;
}
