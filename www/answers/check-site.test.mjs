/** Plants a mistake in the written pages, one at a time, and asks check-site.mjs to find it. Needs the built website in www/out. */
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { after, test } from "node:test";
import { fileURLToPath } from "node:url";
import { write } from "./build.mjs";
import { MOST, problemsIn } from "./check-site.mjs";
import { colorSql, markdown, withoutTags } from "./html.mjs";

const root = mkdtempSync(join(tmpdir(), "answers-"));
after(() => rmSync(root, { recursive: true, force: true }));
write(fileURLToPath(new URL("../out", import.meta.url)), root);

const PAGE = "answers/postgres/errors/deadlock-detected";

test("the pages as they are written have nothing wrong", () => assert.deepEqual(problemsIn(root).wrong, []));

const PLANTED = [
  ["a canonical address of another page", `${PAGE}.html`, (html) => html.replace('rel="canonical" href="', 'rel="canonical" href="https://antifailure.dev/other#'), /canonical address is not its own/],
  ["an og:url of another page", `${PAGE}.html`, (html) => html.replace('og:url" content="', 'og:url" content="x'), /og:url is not/],
  ["two headings of the first level", `${PAGE}.html`, (html) => html.replace("</article>", "<h1>again</h1></article>"), /2 times <h1>/],
  ["no main part", `${PAGE}.html`, (html) => html.replace("<main ", "<div "), /0 times <main>/],
  ["the title of another page", `${PAGE}.html`, (html) => html.replace(/<title>.*?<\/title>/, readFileSync(join(root, "answers/postgres/create-index.html"), "utf8").match(/<title>.*?<\/title>/)[0]), /has the title of/],
  ["the description of another page", `${PAGE}.html`, (html) => html.replace(/<meta name="description"[^>]*>/, readFileSync(join(root, "answers/postgres/create-index.html"), "utf8").match(/<meta name="description"[^>]*>/)[0]), /has the description of/],
  ["structured data for another address", `${PAGE}.html`, (html) => html.replace('"url":"', '"url":"x'), /structured data is about/],
  ["structured data that is cut off", `${PAGE}.html`, (html) => html.replace('"@graph":', '"@graph"'), /structured data cannot be read/],
  ["structured data with another title", `${PAGE}.html`, (html) => html.replace('"headline":"', '"headline":"x'), /another title/],
  ["a date that is not in the sitemap", `${PAGE}.html`, (html) => html.replace('"dateModified":"2', '"dateModified":"1'), /date in the structured data/],
  ["a script", `${PAGE}.html`, (html) => html.replace("</body>", "<script>1</script></body>"), /has a script/],
  ["a missing value", `${PAGE}.html`, (html) => html.replace("</article>", "<p>undefined</p></article>"), /value is missing/],
  ["a link to nowhere", `${PAGE}.html`, (html) => html.replace("</article>", '<a href="/answers/postgres/nowhere">x</a></article>'), /links to \/answers\/postgres\/nowhere/],
  ["too much weight", `${PAGE}.md`, (text) => text + "x".repeat(MOST), /weighs/],
  ["a sitemap without the page", "answers/sitemap.xml", (xml) => xml.replace(/<url><loc>[^<]*deadlock-detected<.*?<\/url>/, ""), /is not in the sitemap once/],
  ["a sitemap with a page that is not there", "answers/sitemap.xml", (xml) => xml.replace("deadlock-detected<", "gone<"), /which is no page/],
];
for (const [name, file, change, says] of PLANTED) {
  test(`finds ${name}`, () => {
    const before = readFileSync(join(root, file), "utf8");
    const changed = change(before);
    assert.notEqual(changed, before, "the mistake was not planted");
    writeFileSync(join(root, file), changed);
    try { assert.match(problemsIn(root).wrong.join("\n"), says); } finally { writeFileSync(join(root, file), before); }
  });
}
test("finds a page without its Markdown copy", () => {
  const before = readFileSync(join(root, `${PAGE}.md`));
  rmSync(join(root, `${PAGE}.md`));
  try { assert.match(problemsIn(root).wrong.join("\n"), /no Markdown copy/); } finally { writeFileSync(join(root, `${PAGE}.md`), before); }
});

test("SQL and output keep every character", () => {
  const plain = (html) => withoutTags(html).replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&amp;/g, "&");
  for (const sql of [`SELECT 'it''s' || "a" ${"-".repeat(2)}why\nFROM t /* b */ WHERE a <> 1 AND b->>'x' = '&';`, "DO $$ BEGIN RAISE 'x'; END $$;", "SELECT 'not closed", "SELECT 10 / 2 - 1;"]) assert.equal(plain(colorSql(sql)), sql);
  const out = 'ERROR:  a < b & "c"\nLINE 1: SELECT x\n               ^';
  assert.equal(plain(markdown("```text\n" + out + "\n```")).trim(), out);
});
