import assert from "node:assert/strict";
import { test } from "node:test";
import { rowTakesClick, type RowClick } from "./row-click.ts";

const plain = (more: Partial<RowClick> = {}): RowClick => ({
  altKey: false, ctrlKey: false, metaKey: false, shiftKey: false, defaultPrevented: false, onControl: false, ...more,
});

test("a plain click beside the link opens the row", () => {
  assert.equal(rowTakesClick(plain()), true);
});

for (const key of ["altKey", "ctrlKey", "metaKey", "shiftKey", "defaultPrevented", "onControl"] as const) {
  test(`a click with ${key} is not the row's`, () => {
    assert.equal(rowTakesClick(plain({ [key]: true })), false);
  });
}
