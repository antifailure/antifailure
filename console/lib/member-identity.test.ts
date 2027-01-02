import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { manageableLogin, memberDetail, memberKey, memberLabel } from "./member-identity.ts";
import { auditReason } from "./audit-reason.ts";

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

test("Members and support history identify the same person without adding names to Audit", () => {
  assert.equal(memberDetail(github), "The Octocat");
  assert.equal(memberDetail({ ...github, name: "octocat" }), null);
  for (const action of ["impersonation.started", "impersonation.ended"]) {
    const login = auditReason({ githubLogin: github.github_login }, "admin", action, github.user_id);
    assert.ok(login && login.includes(memberLabel(github)));
    assert.ok(!login.includes("The Octocat"));
    for (const member of [sso, bare, { ...sso, github_login: " " }]) {
      assert.equal(memberDetail(member), `Member ID: ${member.user_id}`);
      const reason = auditReason({ githubLogin: member.github_login }, "admin", action, member.user_id);
      assert.ok(reason && reason.includes(member.user_id));
      assert.ok(!reason.includes(memberLabel(member)));
    }
  }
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
