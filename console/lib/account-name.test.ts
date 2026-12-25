import { readFileSync } from "node:fs";
import { test } from "node:test";
import assert from "node:assert/strict";
import { accountName } from "./account-name.ts";

test("an account is named by its GitHub login when it has one", () => {
  assert.equal(accountName({ githubLogin: "octocat", email: "o@example.com" }), "octocat");
});

test("an account from SSO or SCIM, with no login, is named by its email", () => {
  assert.equal(accountName({ githubLogin: null, email: "ada@example.com" }), "ada@example.com");
  assert.equal(accountName({ githubLogin: "", email: "ada@example.com" }), "ada@example.com");
});

test("the operator pages about people never put a bare login into what they show or record", () => {
  for (const path of [
    "../app/admin/customers/users/page.tsx",
    "../app/admin/customers/users/organization/page.tsx",
    "../app/admin/customers/support/page.tsx",
  ]) {
    const page = readFileSync(new URL(path, import.meta.url), "utf8");
    // `${x.githubLogin}` in a sentence printed "null"; {x.githubLogin} on its
    // own rendered nothing where the account's name belonged.
    assert.deepEqual(page.match(/\$\{\w+\??\.githubLogin\}/g) ?? [], [], path);
    assert.deepEqual(page.match(/\{\w+\??\.githubLogin\}/g) ?? [], [], path);
    assert.deepEqual(page.match(/\|\| \w+\.githubLogin\b/g) ?? [], [], path);
  }
});

test("a reason written to the audit log names the account by its id, since the log cannot be erased", () => {
  const page = readFileSync(new URL("../app/admin/customers/users/page.tsx", import.meta.url), "utf8");
  assert.match(page, /while reviewing account \$\{person\.id\}\./);
});
