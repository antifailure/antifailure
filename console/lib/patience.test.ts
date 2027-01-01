import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { PATIENCE_MS } from "./patience.ts";

const read = (path: string) => readFileSync(new URL(path, import.meta.url), "utf8");

// test/steady.mjs measures the movement in a browser, with answers this late.
// These keep the number and its two readers together when somebody edits one.

test("a placeholder holds the page for an answer that a busy control plane takes seconds to give", () => {
  // Our own inspection measured jumps of up to 0.29 with answers between three
  // and eight seconds. Longer than ten, and a request that never comes back
  // hides the rest of the page from somebody for no reason.
  assert.ok(PATIENCE_MS >= 8_000, `${PATIENCE_MS} ms is shorter than answers that do arrive`);
  assert.ok(PATIENCE_MS <= 10_000, `${PATIENCE_MS} ms hides the page behind a request that hangs`);
});

test("the frame and the placeholders give up at the same moment", () => {
  const ui = read("../components/ui.tsx");
  const placeholder = ui.slice(ui.indexOf("export function Placeholder("), ui.indexOf("export function Standalone("));
  assert.match(placeholder, /setTimeout\(\(\) => setHolds\(false\), PATIENCE_MS\)/);
  assert.match(read("../components/Shell.tsx"), /setTimeout\(\(\) => setSlow\(true\), PATIENCE_MS\)/);
});

test("Changes keeps the place of its filters and its export while the list loads", () => {
  // Both came with the answer and pushed the table down by their height.
  const page = read("../app/(app)/changes/page.tsx");
  assert.match(page, /!page && !state\.error && !query && listed \? <Waiting \/>/);
  // The free plan has neither, so there a held place only goes away again.
  assert.match(page, /const listed = me\?\.plan !== "free"/);
  assert.match(page, /disabled=\{!page\?\.rows\.length\}/);
});
