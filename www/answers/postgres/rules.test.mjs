/** The rules have to be able to say no. Each case here takes a good page, breaks one thing, and expects that complaint. */
import assert from "node:assert/strict";
import { test } from "node:test";
import { fileURLToPath } from "node:url";
import { parse } from "./errors/parse.mjs";
import { VERSIONS } from "./build.mjs";
import { problemsOf, twins } from "./rules.mjs";

const filler = Array.from({ length: 12 }, (_, at) => `Sentence number ${at} explains one more thing that somebody has to know.`).join(" ");
const GOOD = `---
title: division by zero
description: The divisor was zero, so there is no answer. How to find the row that did it, and how to return nothing instead.
message: division by zero
kind: query
related: other-page
---
**Something was divided by zero, and Postgres stops there.** Find the row whose divisor is zero, or use NULLIF to get an empty value instead of an error.

\`\`\`sql fails
SELECT 1 / 0;
\`\`\`

${filler}

\`\`\`sql works
SELECT 1 / NULLIF(0, 0);
\`\`\`
`;
const results = [{ out: "ERROR:  division by zero", code: "22012", from: "int4div, int.c" }, { out: " ?column? \n---\n \n(1 row)" }];
const check = (text, change = () => {}) => {
  const page = parse("division-by-zero", text);
  const seen = { hash: page.hash, names: { 22012: "division_by_zero" }, servers: Object.fromEntries(VERSIONS.map((version) => [version, `${version}.1`])), results: { all: structuredClone(results) } };
  change(seen, page);
  return problemsOf(page, seen, VERSIONS).join("\n");
};

test("a good page passes", () => assert.equal(check(GOOD), ""));

for (const [name, text, change, complaint] of [
  ["no answer first", GOOD.replace("**Something was divided by zero, and Postgres stops there.**", "Here is a page about numbers."), undefined, /answer in bold/],
  ["too little to read", GOOD.replace(filler, "Short."), undefined, /words of explanation/],
  ["SQL that nobody ran", GOOD.replace(filler, `${filler}\n\n\`\`\`sql\nSELECT 2;\n\`\`\``), undefined, /nobody ran it/],
  ["output written by hand", GOOD.replace(filler, `${filler}\n\n\`\`\`text\nERROR:  made up\n\`\`\``), undefined, /nobody ran it/],
  ["no fix", GOOD.replace(/```sql works[\s\S]*$/, ""), (seen) => seen.results.all.pop(), /no fix/],
  ["no error", GOOD.replace("sql fails", "sql setup"), (seen) => { seen.results.all[0] = { out: "" }; }, /never brings/],
  ["SQL changed after the run", GOOD, (seen) => { seen.hash = "old"; }, /SQL it has now/],
  ["a version is missing", GOOD, (seen) => { delete seen.servers[16]; }, /Postgres 16/],
  ["the fix failed", GOOD, (seen) => { seen.results.all[1] = { out: "ERROR:  no" }; }, /did the opposite/],
  ["a wrong SQLSTATE in the text", GOOD.replace(filler, `${filler} It has SQLSTATE \`23505\`.`), undefined, /never got/],
  ["quotes around the title", GOOD.replace("title: division by zero", 'title: "division by zero"'), undefined, /quotes around/],
  ["an SQLSTATE without a name", GOOD, (seen) => { seen.names[22012] = "#"; }, /has the name/],
  ["a long dash", GOOD.replace("Sentence number 3", `Sentence ${String.fromCharCode(0x2014)} number 3`), undefined, /long dash/],
  ["a description that is too short", GOOD.replace(/description: .*/, "description: Zero."), undefined, /description has/],
  ["a page for no kind", GOOD.replace("kind: query", "kind: other"), undefined, /kind is one of/],
  ["a link to another site", GOOD.replace("Sentence number 5", "[Buy](https://example.com) number 5"), undefined, /another site/],
]) test(`refuses: ${name}`, () => assert.match(check(text, change), complaint));

test("finds a page with one word swapped, and leaves two different ones alone", () => {
  const text = "To drop the table you need to be its owner, because Postgres does not let one user remove the work of another without being asked to do so by an administrator";
  assert.equal(twins([{ slug: "a", text }, { slug: "b", text: text.replace("table", "view") }]).length, 1);
  assert.equal(twins([{ slug: "a", text }, { slug: "b", text: "A sequence gives out numbers in order, and it never takes one back when a transaction is rolled back afterwards by somebody" }]).length, 0);
});
