import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { manageableLogin, memberKey, memberLabel } from "./member-identity.ts";

const github = { github_login: "octocat", name: "The Octocat", user_id: "u-1" };
const sso = { github_login: null, name: "Ada Lovelace", user_id: "u-2" };
const bare = { github_login: null, name: null, user_id: "u-3" };

test("a GitHub member is named, keyed and managed by their login", () => {
  assert.equal(memberLabel(github), "octocat");
  assert.equal(manageableLogin(github), "octocat");
});

test("a member from SSO or SCIM, with no login, is named by their own name", () => {
  assert.equal(memberLabel(sso), "Ada Lovelace");
  assert.equal(memberLabel(bare), "Directory account");
});

test("directory accounts have distinct row keys although they share a null login", () => {
  assert.notEqual(memberKey(sso), memberKey(bare));
  assert.equal(memberKey(github), "u-1");
});

test("no role change or removal is offered for a member the server cannot name", () => {
  // members.setRole and members.remove take a GitHub login and refuse null.
  assert.equal(manageableLogin(sso), null);
  assert.equal(manageableLogin({ ...sso, github_login: "" }), null);
});

test("the Members page reads every member's login through these, never directly", () => {
  const page = readFileSync(new URL("../app/(app)/members/page.tsx", import.meta.url), "utf8");
  // The first SSO member threw here and the whole table went with them.
  assert.equal(page.includes("github_login.slice"), false);
  assert.equal(page.includes("key={m.github_login}"), false);
  assert.ok(page.includes("github_login: string | null;"));
});
