import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { ZERO_DECIMAL, minorUnitHint } from "./minor-units.ts";

test("a currency with cents counts a hundred minor units to the unit", () => {
  assert.equal(minorUnitHint("usd"), "USD 1.00 is 100");
  assert.equal(minorUnitHint("EUR"), "EUR 1.00 is 100");
});

test("a currency with no minor unit counts one to one", () => {
  // The hint used to say "JPY 1.00 is 100", so an operator crediting a yen
  // customer ¥1,000 typed 100000 and the server granted ¥100,000.
  assert.equal(minorUnitHint("jpy"), "JPY 1 is 1");
  assert.equal(minorUnitHint("KRW"), "KRW 1 is 1");
});

test("a shilling is entered in hundredths, as Stripe takes it", () => {
  // Stripe lists UGX as zero-decimal but takes its amounts with two decimals
  // that are always 00, so 5,000 shillings is entered as 500000.
  assert.equal(minorUnitHint("ugx"), "UGX 1 is 100");
});

test("the list is the server's, word for word", () => {
  const server = readFileSync(
    new URL("../../web/apps/api/src/admin/money.ts", import.meta.url),
    "utf8",
  );
  const declared = /zeroDecimal\s*=\s*new Set\(\[([^\]]*)\]/.exec(server);
  assert.ok(declared, "the server declares its zero-decimal currencies");
  const codes = [...declared[1].matchAll(/'([a-zA-Z]{3})'/g)].map((m) => m[1].toUpperCase()).sort();
  assert.deepEqual([...ZERO_DECIMAL].sort(), codes);
});

test("the billing page's amount hints come from the currency, never a fixed 1.00 is 100", () => {
  const page = readFileSync(new URL("../app/admin/customers/billing/page.tsx", import.meta.url), "utf8");
  assert.equal(page.includes("1.00 is 100"), false);
  assert.equal(page.match(/minorUnitHint\(/g)?.length, 2);
});
