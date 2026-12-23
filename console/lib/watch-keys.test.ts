import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { wallTakesKey, type WallKey } from "./watch-keys.ts";

const plain = (key: string, more: Partial<WallKey> = {}): WallKey => ({
  key,
  altKey: false,
  ctrlKey: false,
  metaKey: false,
  defaultPrevented: false,
  fromField: false,
  fromDialog: false,
  ...more,
});

test("the wall's own keys still work", () => {
  for (const key of ["ArrowLeft", "ArrowRight", "ArrowUp", "ArrowDown", "Escape", "1", "9"]) {
    assert.equal(wallTakesKey(plain(key)), true, key);
  }
});

test("a browser shortcut is left to the browser", () => {
  // Alt+Left is Back on Windows and Linux, Cmd+Up and Cmd+Down jump to the top
  // and bottom on macOS, Ctrl+1 and Cmd+1 switch tabs. The wall used to cancel
  // the arrows and act on the digits.
  assert.equal(wallTakesKey(plain("ArrowLeft", { altKey: true })), false);
  assert.equal(wallTakesKey(plain("ArrowDown", { metaKey: true })), false);
  assert.equal(wallTakesKey(plain("ArrowUp", { ctrlKey: true })), false);
  assert.equal(wallTakesKey(plain("1", { metaKey: true })), false);
  assert.equal(wallTakesKey(plain("2", { ctrlKey: true })), false);
});

test("a key meant for something else on the page is not the wall's", () => {
  // Escape in the menu dialog closes the menu; it should not also leave focus.
  assert.equal(wallTakesKey(plain("Escape", { fromDialog: true })), false);
  assert.equal(wallTakesKey(plain("3", { fromField: true })), false);
  assert.equal(wallTakesKey(plain("ArrowDown", { defaultPrevented: true })), false);
});

test("the wall asks this before acting on a key", () => {
  const source = readFileSync(new URL("../components/watch/WatchWall.tsx", import.meta.url), "utf8");
  assert.ok(source.includes("wallTakesKey("));
});
