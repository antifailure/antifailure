import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";

// The run page renders one RunView and moves between runs by changing ?run=,
// through "A retry of", "Already retried, as" and the browser's back button.
// Without a key React keeps the same instance, and with it the last run's
// "Stopping" and its "Started again as" note: a run nobody asked to stop
// showed a disabled Stopping button until the page was reloaded.
test("the load page gives each run its own RunView", () => {
  const page = readFileSync(new URL("../app/(app)/load/page.tsx", import.meta.url), "utf8");
  const views = [...page.matchAll(/<RunView\b[^>]*>/g)].map((m) => m[0]);
  assert.ok(views.length > 0, "the load page renders a RunView");
  for (const view of views) assert.match(view, /\bkey=\{runId\}/);
});
