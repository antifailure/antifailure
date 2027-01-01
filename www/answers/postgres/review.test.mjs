/**
 * Read the guide and compare its SQL and result with the saved runs. Check the other questions in reviews.json:
 * if another guide answers the same question, improve that guide instead of counting both. The prose check in
 * check.test.mjs catches copied paragraphs, not different ways of asking the same thing.
 *
 * Record the question, the result a reader can check and the hash of that version in reviews.json.
 * To see the hash: GUIDE=errors/window-functions-are-not-allowed-in-where node --test review.test.mjs
 */
import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import { buildPages } from "./build.mjs";
import { readErrors } from "./errors/parse.mjs";

const root = fileURLToPath(new URL("./", import.meta.url));
const reviews = JSON.parse(readFileSync(new URL("reviews.json", import.meta.url)));
const key = (text) => text.toLowerCase().replace(/[^a-z0-9]+/g, " ").trim();

function fingerprint({ title, description, main }) {
  return createHash("sha256").update(JSON.stringify([title, description, main])).digest("hex").slice(0, 16);
}

function inventory(guides, records) {
  const bySlug = new Map(guides.map((page) => [page.slug, page]));
  const changed = [];
  const answers = new Set();
  for (const { slug, question, check, hash } of records) {
    assert.ok(bySlug.has(slug), `Missing guide: ${slug}`);
    assert.ok(key(question) && key(check), `Missing question or result: ${slug}`);
    const guide = bySlug.get(slug);
    if (fingerprint(guide) !== hash) changed.push(slug);
    else {
      const answer = guide.main.trim().replace(/\s+/g, " ");
      assert.ok(!answers.has(answer), `Repeated answer: ${slug}`);
      answers.add(answer);
    }
  }
  for (const field of ["slug", "question", "check"]) {
    const keys = records.map((record) => key(record[field]));
    assert.equal(new Set(keys).size, keys.length, `Repeated review ${field}`);
  }
  return { reviewed: records.length - changed.length, changed, unreviewed: guides.length - records.length };
}

test("count reviewed Postgres guides, not lists or the measurement method", (t) => {
  const pages = buildPages(root);
  const errors = new Set(readErrors(root).map(({ slug }) => `errors/${slug}`));
  const guides = pages.filter((page) => page.compare?.length || errors.has(page.slug));
  if (process.env.GUIDE) {
    const guide = guides.find(({ slug }) => slug === process.env.GUIDE);
    assert.ok(guide, `Unknown guide: ${process.env.GUIDE}`);
    t.diagnostic(`${guide.slug}: ${fingerprint(guide)}`);
  }
  const { reviewed, changed, unreviewed } = inventory(guides, reviews);
  t.diagnostic(`${pages.length} local pages: ${reviewed} reviewed guides, ${changed.length} different from review, ${unreviewed} without review, ${pages.length - guides.length} other pages.`);
  if (changed.length) t.diagnostic(`Not counted: ${changed.join(", ")}`);
  t.diagnostic("Draft, published and search engine counts are unknown. Local files do not establish any of them.");
});

test("a different answer needs another review", () => {
  const page = { slug: "one", main: "Before" };
  const record = { slug: "one", question: "Which row?", check: "Row 2", hash: fingerprint(page) };
  assert.equal(inventory([page], [record]).reviewed, 1);
  assert.deepEqual(inventory([{ ...page, main: "After" }], [record]), { reviewed: 0, changed: ["one"], unreviewed: 0 });
  assert.throws(() => inventory([], [record]), /Missing guide/);
  assert.throws(() => inventory([page, { ...page, slug: "copy" }], [
    record, { ...record, slug: "copy", question: "Which value?", check: "Value 3" },
  ]), /Repeated answer/);
  assert.throws(() => inventory([page, { ...page, slug: "two", main: "Another answer" }], [
    record, { ...record, slug: "two", question: "which row", check: "Row 3" },
  ]), /Repeated review question/);
});

test("the guide explains the result shown in the saved example", () => {
  const pages = buildPages(root);
  const examples = [
    ["query-returned-more-than-one-row", /still needs one row/, /picked ID 1 from 2 matches[\s\S]*query returned no rows[\s\S]*result is null: t/],
    ["invalid-union-order-by-clause", /output column name or position/, /ORDER BY 1;[^;]*ada\s+Alan\s+barbara\s+Grace/],
    ["step-size-cannot-equal-zero", /11 points/, /11\s*\|\s*7\.0+/],
    ["invalid-input-syntax-for-type-boolean", /abbreviations/, /t\s*\|\s*t\s*\|\s*t\s*\|\s*t\s*\|\s*t\s*\|\s*f/],
    ["row-is-too-big", /1,200 readings/, /INSERT 0 1200/],
  ];
  for (const [slug, explanation, result] of examples) {
    const page = pages.find((item) => item.slug === `errors/${slug}`);
    for (const body of [page.main, page.text]) {
      assert.match(body, explanation, slug);
      assert.match(body, result, slug);
    }
  }
});
