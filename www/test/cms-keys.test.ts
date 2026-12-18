import test from "node:test";
import assert from "node:assert/strict";
import { hash, homeFieldKey, pageFieldKey, pathOf, findSectionRoot } from "../lib/cms/keys.ts";

test("hash produces stable output for the same input", () => {
  const input = "div0/p0/t0";
  const h1 = hash(input);
  const h2 = hash(input);
  assert.equal(h1, h2);
  assert.ok(h1.length > 0);
});

test("hash produces different output for different inputs", () => {
  assert.notEqual(hash("a"), hash("b"));
});

test("homeFieldKey generates correct key format", () => {
  const key = homeFieldKey("hero", "div0/p0/t0", "text");
  assert.ok(key.startsWith("home.hero.text.h"));
  const imageKey = homeFieldKey("hero", "img0", "image");
  assert.ok(imageKey.startsWith("home.hero.image.h"));
});

test("pageFieldKey generates correct key format", () => {
  const key = pageFieldKey("product", "div0/p0/t0", "text");
  assert.ok(key.startsWith("page.product.text.h"));
  const imageKey = pageFieldKey("product", "img0", "image");
  assert.ok(imageKey.startsWith("page.product.image.h"));
});

test("homeFieldKey produces stable keys for same section and path", () => {
  const key1 = homeFieldKey("hero", "div0/p0/t0", "text");
  const key2 = homeFieldKey("hero", "div0/p0/t0", "text");
  assert.equal(key1, key2);
});

test("homeFieldKey produces different keys for different sections", () => {
  const key1 = homeFieldKey("hero", "div0/p0/t0", "text");
  const key2 = homeFieldKey("cta", "div0/p0/t0", "text");
  assert.notEqual(key1, key2);
});

test("homeFieldKey produces different keys for different paths in same section", () => {
  const key1 = homeFieldKey("hero", "div0/p0/t0", "text");
  const key2 = homeFieldKey("hero", "div0/p1/t0", "text");
  assert.notEqual(key1, key2);
});

test("pageFieldKey produces stable keys for same page and path", () => {
  const key1 = pageFieldKey("product", "div0/p0/t0", "text");
  const key2 = pageFieldKey("product", "div0/p0/t0", "text");
  assert.equal(key1, key2);
});

test("pageFieldKey produces different keys for different pages", () => {
  const key1 = pageFieldKey("product", "div0/p0/t0", "text");
  const key2 = pageFieldKey("pricing", "div0/p0/t0", "text");
  assert.notEqual(key1, key2);
});

// Test (a): a text node in section "hero" gets home.hero.text.h...
test("pathOf computes correct path for text node in hero section", () => {
  const p = {
    tagName: "P",
    children: [],
    childNodes: [] as any[],
    parentElement: null as any,
  };
  const div = {
    tagName: "DIV",
    children: [p],
    parentElement: null as any,
  };
  const root = {
    tagName: "SECTION",
    children: [div],
    parentElement: null as any,
  };

  p.parentElement = div;
  div.parentElement = root;
  root.parentElement = null;

  const textNode = { nodeType: 3, textContent: "Hello", parentNode: p, parentElement: p };
  p.childNodes = [textNode];

  const path = pathOf(textNode, root);
  assert.equal(path, "div0/p0/t0");
  const key = homeFieldKey("hero", path, "text");
  assert.ok(key.startsWith("home.hero.text.h"));
});

// Test (b): the same node keeps the same key when another section is inserted before its section
test("pathOf is stable when a preceding sibling section is added", () => {
  const p = {
    tagName: "P",
    children: [],
    childNodes: [] as any[],
    parentElement: null as any,
  };
  const div = {
    tagName: "DIV",
    children: [p],
    parentElement: null as any,
  };
  const heroSection = {
    tagName: "SECTION",
    getAttribute: (name: string) => name === "data-cms-section" ? "hero" : null,
    children: [div],
    parentElement: null as any,
  };
  const root = {
    tagName: "MAIN",
    children: [heroSection],
    parentElement: null as any,
  };

  p.parentElement = div;
  div.parentElement = heroSection;
  heroSection.parentElement = root;
  root.parentElement = null;

  const textNode = { nodeType: 3, textContent: "Hello", parentNode: p, parentElement: p };
  p.childNodes = [textNode];

  const path1 = pathOf(textNode, heroSection);
  assert.equal(path1, "div0/p0/t0");

  // Add a new section before hero
  const newSection = {
    tagName: "SECTION",
    getAttribute: (name: string) => name === "data-cms-section" ? "new-section" : null,
    children: [],
    parentElement: root,
  };
  (root.children as any[]).unshift(newSection);
  newSection.parentElement = root;
  heroSection.parentElement = root;

  const path2 = pathOf(textNode, heroSection);
  assert.equal(path2, "div0/p0/t0");
  assert.equal(path1, path2);
});

// Test (c): two different nodes in one section get different keys
test("pathOf produces different keys for different nodes in same section", () => {
  const p = {
    tagName: "P",
    children: [],
    childNodes: [] as any[],
    parentElement: null as any,
  };
  const div = {
    tagName: "DIV",
    children: [p],
    parentElement: null as any,
  };
  const root = {
    tagName: "SECTION",
    children: [div],
    parentElement: null as any,
  };

  p.parentElement = div;
  div.parentElement = root;
  root.parentElement = null;

  const textNode1 = { nodeType: 3, textContent: "First", parentNode: p, parentElement: p };
  const textNode2 = { nodeType: 3, textContent: "Second", parentNode: p, parentElement: p };
  p.childNodes = [textNode1, textNode2];

  const path1 = pathOf(textNode1, root);
  const path2 = pathOf(textNode2, root);

  assert.notEqual(path1, path2);
  const key1 = homeFieldKey("hero", path1, "text");
  const key2 = homeFieldKey("hero", path2, "text");
  assert.notEqual(key1, key2);
});

// Test (d): the inner page key for a given path equals the value the OLD code produced
test("pageFieldKey matches the original hash formula for a fixed path", () => {
  const path = "div0/p0/t0";
  const page = "product";
  
  let first = 2166136261;
  let second = 1831565813;
  for (let index = 0; index < path.length; index += 1) {
    first = Math.imul(first ^ path.charCodeAt(index), 16777619);
    second = Math.imul(second ^ path.charCodeAt(index), 2246822519);
  }
  const expected = `page.${page}.text.h${(first >>> 0).toString(36)}${(second >>> 0).toString(36)}`;
  const actual = pageFieldKey(page, path, "text");
  assert.equal(actual, expected);
});

// Test (e): a node whose nearest section is custom-abc or page-about is not treated as home content
test("findSectionRoot skips custom- and page- sections", () => {
  const p1 = {
    tagName: "P",
    children: [],
    childNodes: [] as any[],
    parentElement: null as any,
  };
  const div1 = {
    tagName: "DIV",
    children: [p1],
    parentElement: null as any,
  };
  const customSection = {
    tagName: "SECTION",
    getAttribute: (name: string) => name === "data-cms-section" ? "custom-abc" : null,
    children: [div1],
    parentElement: null as any,
  };

  const p2 = {
    tagName: "P",
    children: [],
    childNodes: [] as any[],
    parentElement: null as any,
  };
  const div2 = {
    tagName: "DIV",
    children: [p2],
    parentElement: null as any,
  };
  const heroSection = {
    tagName: "SECTION",
    getAttribute: (name: string) => name === "data-cms-section" ? "hero" : null,
    children: [div2],
    parentElement: null as any,
  };

  const root = {
    tagName: "MAIN",
    children: [customSection, heroSection],
    parentElement: null as any,
  };

  p1.parentElement = div1;
  div1.parentElement = customSection;
  customSection.parentElement = root;

  p2.parentElement = div2;
  div2.parentElement = heroSection;
  heroSection.parentElement = root;

  root.parentElement = null;

  const textInCustom = { nodeType: 3, textContent: "Hello", parentNode: p1, parentElement: p1 };
  p1.childNodes = [textInCustom];

  const textInHero = { nodeType: 3, textContent: "World", parentNode: p2, parentElement: p2 };
  p2.childNodes = [textInHero];

  const sectionForCustom = findSectionRoot(textInCustom, root);
  assert.equal(sectionForCustom, null);

  const sectionForHero = findSectionRoot(textInHero, root);
  assert.notEqual(sectionForHero, null);
  assert.equal(sectionForHero?.getAttribute("data-cms-section"), "hero");
});
test("findSectionRoot does not treat an inner page wrapper as a home section", () => {
  const root = { tagName: "MAIN", parentElement: null as any, getAttribute: () => null };
  const wrapper = { tagName: "DIV", parentElement: root, getAttribute: (name: string) => (name === "data-cms-section" ? "page-about" : null) };
  const paragraph = { tagName: "P", parentElement: wrapper, getAttribute: () => null };
  assert.equal(findSectionRoot(paragraph, root), null);
});
