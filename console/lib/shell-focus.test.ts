import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";

const source = readFileSync(new URL("../components/Shell.tsx", import.meta.url), "utf8");

test("the mobile drawer is a modal dialog, which returns focus to the control that opened it", () => {
  // The browser check in test/layout.mjs proves the interaction. This guard
  // keeps the drawer on the native modal when it is edited later: showModal
  // is what holds focus and makes the page inert, and close() is what hands
  // focus back to the menu button.
  assert.deepEqual(
    [source.includes("<dialog"), source.includes("el.showModal()"), source.includes("el.close()")],
    [true, true, true],
  );
});

test("the mobile drawer has one Close the menu button, not a scrim that is a second one", () => {
  // The old overlay's full screen scrim was a button labelled Close the menu,
  // an invisible control first in the tab order. The dialog's backdrop is not
  // focusable, and a click on it is caught on the dialog itself.
  const drawer = source.slice(source.indexOf("function MenuDrawer("), source.indexOf("export function Shell("));
  assert.equal(drawer.split('aria-label="Close the menu"').length - 1, 1);
  assert.ok(drawer.includes("e.target === ref.current"));
});

test("both mobile drawers tell their parent about a close the browser made on its own", () => {
  // Chrome can deliver a close request as a cancel that cannot be prevented,
  // and then the dialog shuts without onCancel's preventDefault mattering. An
  // onClose that reaches the parent keeps the open state and the element
  // agreeing, so the menu button still opens it next time. The guard on
  // `open` keeps the effect's own close() from being echoed back.
  const admin = readFileSync(new URL("../components/AdminShell.tsx", import.meta.url), "utf8");
  for (const [name, file, from, to] of [
    ["MenuDrawer", source, "function MenuDrawer(", "export function Shell("],
    ["NavDrawer", admin, "function NavDrawer(", "\nexport "],
  ] as const) {
    const start = file.indexOf(from);
    const drawer = file.slice(start, file.indexOf(to, start + from.length));
    assert.ok(/onClose=\{\(\) => \{\s*if \(open\) onClose\(\);\s*\}\}/.test(drawer), `${name} has no guarded onClose`);
  }
});

test("both mobile drawers close when the viewport widens to desktop", () => {
  // Both drawers use lg:hidden; a modal dialog hidden by CSS still leaves the
  // page inert if it stays open across a resize past Tailwind's lg (64rem).
  const admin = readFileSync(new URL("../components/AdminShell.tsx", import.meta.url), "utf8");
  for (const [name, file, from, to] of [
    ["MenuDrawer", source, "function MenuDrawer(", "export function Shell("],
    ["NavDrawer", admin, "function NavDrawer(", "\nexport "],
  ] as const) {
    const start = file.indexOf(from);
    const drawer = file.slice(start, file.indexOf(to, start + from.length));
    assert.ok(drawer.includes('window.matchMedia("(min-width: 64rem)")'), `${name} does not watch lg breakpoint`);
    assert.ok(drawer.includes('addEventListener("change"'), `${name} does not listen for viewport widening`);
    assert.ok(drawer.includes('removeEventListener("change"'), `${name} does not clean up media listener`);
  }
});
