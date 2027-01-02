/**
 * Refuses a measured page that is not worth reading. Run by `just postgres-pages` and in CI, without a server: it
 * compares the pages with the results that are in the repository.
 *
 * What it cannot see: whether an explanation is right. The SQL under it ran, but the words are only read by people.
 */
import assert from "node:assert/strict";
import { readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { test } from "node:test";
import { CASES } from "./cases.mjs";
import { VERSIONS, buildPages, casesOf, readMeasured, readPages, readSeen } from "./build.mjs";
import { readErrors } from "./errors/parse.mjs";
import { problemsOf, proseOf, twins } from "./rules.mjs";

const root = fileURLToPath(new URL("./", import.meta.url));
const pages = readPages(root);
const errors = readErrors(root);
const measured = readMeasured(root);
const built = buildPages(root);
const none = (list) => assert.deepEqual(list, []);

test("each schema guide gives readers a check and explains the result in both formats", () => {
  for (const page of pages.filter((page) => page.compare.length)) {
    const guide = built.find((item) => item.slug === page.slug);
    assert.ok(guide.description.length <= 165, page.slug);
    for (const body of [guide.main, guide.text]) {
      const check = body.split(/^## /m).find((section) => /^.+\?\n/.test(section) && section.includes("```sql\nSELECT "));
      assert.ok(check, `${page.slug}: missing diagnostic query`);
      assert.match(check, /;\n```\n\n\S/, `${page.slug}: explain what the result means`);
      // At 320px the code block fits 31 characters between its margins and padding.
      const sql = check.split("```sql\n")[1].split("\n```")[0];
      for (const line of sql.split("\n")) assert.ok(line.length <= 31, `${page.slug}: long SQL line: ${line}`);
    }
  }
});

test("every change was measured on every version and does what its page says", () => {
  const wrong = [];
  const used = new Set(pages.flatMap(casesOf));
  for (const [id, one] of Object.entries(CASES)) {
    if (!used.has(id)) wrong.push(`${id} is on no page`);
    for (const version of VERSIONS.filter((version) => version >= (one.since ?? 0))) {
      const runs = measured[id]?.runs.filter((run) => run.version === version) ?? [];
      if (!runs.length) wrong.push(`${id} has no run on Postgres ${version}`);
      for (const run of runs) {
        if (one.fails) { if (!/ERROR/.test(run.output)) wrong.push(`${id} should fail on ${version}`); continue; }
        const longest = (key) => Math.max(...run.steps.map((step) => step[key]));
        const all = run.steps.reduce((sum, step) => sum + step.ms, 0);
        if (run.steps.some((step) => step.rewrites) !== one.rewrites) wrong.push(`${id} on ${version}: the page is wrong about a rewrite`);
        // A query that waits, waits for nearly all of the change. One that goes on may wait for a batch of rows.
        for (const [key, said] of [["readMs", one.reads], ["writeMs", one.writes]]) {
          if (said === "wait" ? longest(key) < all * 0.7 : longest(key) > 500) wrong.push(`${id} on ${version}: ${key} was ${longest(key)}, and the page says "${said}"`);
        }
      }
    }
  }
  none(wrong);
});

test("every error page ran on every version, fails as it says and has a fix that worked", () => {
  const seen = readSeen(root);
  none(errors.flatMap((page) => problemsOf(page, seen[page.slug], VERSIONS)));
  none(Object.keys(seen).filter((slug) => !errors.some((page) => page.slug === slug)).map((slug) => `errors/seen/${slug}.json belongs to no page`));
});

test("no two pages have the same title, description or message", () => {
  for (const key of ["title", "description"]) none(built.map((page) => page[key].toLowerCase()).filter((value, at, all) => all.indexOf(value) !== at));
  none(errors.flatMap((page) => page.messages).filter((value, at, all) => all.indexOf(value) !== at));
});

test("no two pages are nearly the same", () => none(twins([...pages, ...errors].map((page) => ({ slug: page.slug, text: proseOf(page.body) })))));

test("every link leads to a page", () => {
  const docs = new URL("../../../docs/src/content/docs/", import.meta.url);
  const known = new Set(["/answers", ...built.map((page) => `/answers/postgres${page.slug === "index" ? "" : `/${page.slug}`}`)]);
  for (const file of readdirSync(docs, { recursive: true }).filter((name) => /\.mdx?$/.test(name))) known.add(`/docs/${file.replace(/\.mdx?$/, "")}`.replace(/\/index$/, ""));
  none(built.flatMap((page) => [...page.text.matchAll(/\]\((\/[^)#]*)/g)].map((match) => match[1]).filter((url) => !known.has(url)).map((url) => `${page.slug} links to ${url}`)));
});

test("every page can be reached from the lists in three clicks", () => {
  const links = new Map(built.map((page) => [page.slug, [...page.text.matchAll(/\]\(\/answers\/postgres\/([^)#]*)/g)].map((match) => match[1])]));
  let reached = new Set(["index"]);
  for (let click = 0; click < 3; click++) reached = new Set([...reached, ...[...reached].flatMap((slug) => links.get(slug) ?? [])]);
  none(built.map((page) => page.slug).filter((slug) => !reached.has(slug)));
});
