/**
 * Reads a page about an error. The page is Markdown, and each piece of SQL says what has to happen to it:
 *
 *   ```sql setup     has to work, and the page shows it without its output
 *   ```sql fails     has to stop with the message that the page is about
 *   ```sql works     has to work, and the page shows what came out
 *
 * They run in this order in one new database, so the fix runs on the tables that the mistake left behind. After
 * the word can come: "b" to run it in a second session, "later" to not wait for it (the next block of that session
 * does), "from=18" for a statement that older versions do not know, "to=17" for one that newer versions do not have,
 * and "hidden" for a setup that a reader does not need to see.
 * Any other block with "sql" is refused by the test, so there is no SQL on a page that did not run.
 */
import { createHash } from "node:crypto";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";

const FENCE = /^```sql([^\n]*)\n([\s\S]*?)\n```$/gm;
const list = (text) => (text ? text.split("|").map((part) => part.trim()).filter(Boolean) : []);

export function parse(slug, text) {
  const cut = text.match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/);
  if (!cut) throw new Error(`${slug} has no front matter`);
  const head = Object.fromEntries(cut[1].split("\n").map((line) => [line.slice(0, line.indexOf(":")), line.slice(line.indexOf(":") + 1).trim()]));
  const blocks = [...cut[2].matchAll(FENCE)].map(([whole, words, sql]) => {
    const [kind, ...rest] = words.trim().split(/\s+/);
    const number = (name) => Number(rest.find((word) => word.startsWith(`${name}=`))?.split("=")[1]) || undefined;
    return { whole, kind, sql, b: rest.includes("b"), later: rest.includes("later"), hidden: rest.includes("hidden"), from: number("from"), to: number("to") };
  });
  return {
    slug, title: head.title, description: head.description, kind: head.kind, messages: list(head.message), related: list(head.related?.replaceAll(",", "|")), blocks, body: cut[2],
    /** Changes with the SQL and with nothing else, so new words do not need a new run. */
    hash: createHash("sha256").update(JSON.stringify(blocks.map(({ whole }) => whole))).digest("hex").slice(0, 16),
  };
}

export const readErrors = (root) => readdirSync(join(root, "errors/pages")).filter((file) => file.endsWith(".md")).sort()
  .map((file) => parse(file.slice(0, -3), readFileSync(join(root, "errors/pages", file), "utf8")));

export const runsOn = (block, version) => (block.from ?? 0) <= version && (block.to ?? 99) >= version;

/** Does this line say what the message template says? %s and %d stand for anything. */
export function says(template, line) {
  const parts = template.split(/%(?:\d\$)?[a-z]+/);
  return new RegExp(`^${parts.map((part) => part.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")).join(".*")}$`, "s").test(line);
}
