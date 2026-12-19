import assert from "node:assert/strict";
import { test } from "node:test";
import { latestWins } from "./latest.ts";

// The orderings the list hooks meet. usePages, useWindow and useLive call this
// to decide whether an answer may be applied, so these cover the hooks only
// through the decision, not through React.

test("a replacing request makes every earlier one stale", () => {
  const gate = latestWins();
  const first = gate.begin();
  assert.equal(first(), true);
  const second = gate.begin();
  assert.equal(first(), false, "the older answer could still land on the newer list");
  assert.equal(second(), true);
});

test("an older answer that arrives last is still refused", () => {
  // The order the network chose rather than the order the requests were made.
  const gate = latestWins();
  const oldFilter = gate.begin();
  const newFilter = gate.begin();
  assert.equal(newFilter(), true);
  assert.equal(oldFilter(), false);
});

test("a next page is current until the list it extends is replaced", () => {
  const gate = latestWins();
  const firstPage = gate.begin();
  const nextPage = gate.watch();
  assert.equal(nextPage(), true);
  assert.equal(firstPage(), true, "asking for more must not discard the page it extends");
  gate.begin();
  assert.equal(nextPage(), false, "a next page of the old list would be appended to the new one");
});

test("a next page asked for during a reload is applied only if nothing replaced it", () => {
  const gate = latestWins();
  gate.begin();
  const reload = gate.begin();
  const nextPage = gate.watch();
  assert.equal(reload(), true);
  assert.equal(nextPage(), true);
});

test("two gates do not share a generation", () => {
  const a = latestWins();
  const b = latestWins();
  const mine = a.begin();
  b.begin();
  assert.equal(mine(), true);
});
