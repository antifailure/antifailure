import assert from "node:assert/strict";
import { test } from "node:test";
import { decodeOrganizations, organizationDestination, organizationLabel } from "./organizations.ts";

test("a damaged membership leaves the other choices intact", () => {
  const a = { id: "a", name: "First", slug: "first", role: "owner", current: true };
  const b = { ...a, id: "b", name: "Second", slug: "second", current: false };
  assert.deepEqual(decodeOrganizations([
    a, null, 4, {}, { ...b, name: " " }, { ...b, current: "false" }, { ...b, role: [] }, b, a,
  ]), [a, b]);
  assert.deepEqual(decodeOrganizations(null), []);
  assert.deepEqual(decodeOrganizations({ a }), []);
});

test("the slug shows only where two names are the same", () => {
  const a = { id: "a", name: "Shop", slug: "shop", role: "owner", current: true };
  const b = { ...a, id: "b", slug: "shop-2" };
  assert.equal(organizationLabel(a, [a, { ...b, name: "Bank" }]), "Shop");
  assert.deepEqual([a, b].map((o) => organizationLabel(o, [a, b])), ["Shop (shop)", "Shop (shop-2)"]);
});

test("choosing keeps a check link verbatim and switching starts at the first page", () => {
  const link = { pathname: "/runs", search: "?run=123&file=a%2Fb&at=12" };
  assert.equal(organizationDestination(link, true), "/runs?run=123&file=a%2Fb&at=12");
  assert.equal(organizationDestination(link, false), "/");
  for (const pathname of ["//other.test", "/\\other.test", "/\t/other.test", "https://other.test"]) {
    assert.equal(organizationDestination({ pathname, search: "" }, true), "/");
  }
});
