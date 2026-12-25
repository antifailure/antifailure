import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { isBackdropClick } from "./backdrop.ts";

// A 460px panel against the right edge of a 1280 by 800 screen.
const panel = { left: 820, top: 0, right: 1280, bottom: 800 };

test("a click on the backdrop, left of the panel, closes it", () => {
  assert.equal(isBackdropClick(true, panel, 400, 300), true);
});

test("a click on blank space inside the panel does not close it", () => {
  // Below a short form the panel's own empty space is the dialog element, so
  // the target alone cannot tell it from the backdrop. This used to close the
  // drawer and throw away whatever had been typed.
  assert.equal(isBackdropClick(true, panel, 1000, 700), false);
  assert.equal(isBackdropClick(true, panel, 820, 0), false);
  assert.equal(isBackdropClick(true, panel, 1280, 800), false);
});

test("a click on something inside the panel never closes it", () => {
  assert.equal(isBackdropClick(false, panel, 400, 300), false);
  assert.equal(isBackdropClick(false, panel, 1000, 700), false);
});

test("the admin Drawer asks this rather than the target alone", () => {
  const source = readFileSync(new URL("../components/admin/primitives.tsx", import.meta.url), "utf8");
  const drawer = source.slice(source.indexOf("export function Drawer("));
  assert.ok(drawer.includes("isBackdropClick("));
  assert.equal(/if \(e\.target === ref\.current\) onClose\(\);/.test(drawer.slice(0, 2000)), false);
});
