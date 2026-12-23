import assert from "node:assert/strict";
import { test } from "node:test";
import { withoutRemoved } from "./members-view.ts";

const alice = { github_login: "alice", user_id: "u-1" };
const bob = { github_login: "bob", user_id: "u-2" };

test("a removed member is hidden from the list they were removed from", () => {
  const shown = [alice, bob];
  assert.deepEqual(withoutRemoved(shown, new Map([["u-1", shown]])), [bob]);
});

test("a member Sync added back is shown in the list Sync fetched", () => {
  const before = [alice, bob];
  const removed = new Map([["u-1", before]]);
  const afterSync = [alice, bob];
  assert.deepEqual(withoutRemoved(afterSync, removed), [alice, bob], "the row stayed hidden until a hard refresh");
});

test("the reload after a removal shows the list as the server has it", () => {
  const before = [alice, bob];
  assert.deepEqual(withoutRemoved([bob], new Map([["u-1", before]])), [bob]);
});

test("nothing removed hides nothing", () => {
  const shown = [alice, bob];
  assert.deepEqual(withoutRemoved(shown, new Map()), [alice, bob]);
});

test("removing a GitHub member leaves the members without a login in the list", () => {
  const ada = { github_login: null, user_id: "u-3" };
  const grace = { github_login: null, user_id: "u-4" };
  const shown = [alice, ada, grace];
  assert.deepEqual(withoutRemoved(shown, new Map([["u-1", shown]])), [ada, grace]);
});
