import assert from "node:assert/strict";
import { test } from "node:test";
import { saidWrong } from "./action-error.ts";

test("only errors supply their own action message", () => {
  assert.equal(saidWrong(new TypeError("Try again")), "Try again");
  assert.equal(saidWrong(new Error("")), "");
  for (const thrown of [null, undefined, "raw text", { message: "raw text" }]) {
    assert.equal(saidWrong(thrown), "That did not work.");
  }
});
