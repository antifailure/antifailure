import assert from "node:assert/strict";
import { test } from "node:test";
import { withoutRemoved } from "./members-view.ts";

const alice = { github_login: "alice" };
const bob = { github_login: "bob" };

test("a removed member is hidden from the list they were removed from", () => {
  const shown = [alice, bob];
  assert.deepEqual(withoutRemoved(shown, new Map([["alice", shown]])), [bob]);
});

test("a member Sync added back is shown in the list Sync fetched", () => {
  const before = [alice, bob];
  const removed = new Map([["alice", before]]);
  const afterSync = [alice, bob];
  assert.deepEqual(withoutRemoved(afterSync, removed), [alice, bob], "the row stayed hidden until a hard refresh");
});

test("the reload after a removal shows the list as the server has it", () => {
  const before = [alice, bob];
  assert.deepEqual(withoutRemoved([bob], new Map([["alice", before]])), [bob]);
});

test("nothing removed hides nothing", () => {
  const shown = [alice, bob];
  assert.deepEqual(withoutRemoved(shown, new Map()), [alice, bob]);
});
