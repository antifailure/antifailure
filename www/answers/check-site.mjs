/**
 * Reads the pages under /answers in the assembled website, and refuses the build when one of them is not right:
 * node www/answers/check-site.mjs <folder>. tools/site/assemble.sh runs it right after they were written.
 */
import { existsSync, readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { pathToFileURL } from "node:url";

const ORIGIN = "https://antifailure.dev";
/** What a page may weigh with its Markdown copy. A list grows with the number of pages, so it may be larger. */
export const MOST = 36_000;
export const MOST_IN_A_LIST = 250_000;
const isList = (path) => /^\/answers(\/postgres(\/errors(\/[0-9a-z]{5})?)?)?$/.test(path);

const plain = (text) => text.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&amp;/g, "&");
const all = (html, pattern) => [...html.matchAll(pattern)].map((match) => match[1]);

export function problemsIn(root) {
  const wrong = [];
  const files = [existsSync(join(root, "answers.html")) ? "answers.html" : undefined, ...readdirSync(join(root, "answers"), { recursive: true }).filter((file) => file.endsWith(".html")).map((file) => `answers/${file}`)].filter(Boolean);
  const sitemap = all(readFileSync(join(root, "answers/sitemap.xml"), "utf8"), /<loc>([^<]*)<\/loc>/g);
  const dates = all(readFileSync(join(root, "answers/sitemap.xml"), "utf8"), /<lastmod>([^<]*)<\/lastmod>/g);
  const pages = new Map(files.map((file) => [`/${file.slice(0, -5)}`, readFileSync(join(root, file), "utf8")]));
  const seen = { title: new Map(), description: new Map() };

  for (const [path, html] of pages) {
    const say = (text) => wrong.push(`${path}: ${text}`);
    const url = ORIGIN + path;
    const only = (what, pattern) => {
      const found = all(html, pattern);
      if (found.length !== 1) say(`${found.length} times ${what}, not once`);
      return found[0];
    };
    for (const tag of ["main", "h1", "header", "footer", "article"]) only(`<${tag}>`, new RegExp(`(<${tag}[ >])`, "g"));
    if (only("a canonical address", /<link rel="canonical" href="([^"]*)"/g) !== url) say("the canonical address is not its own");
    if (only("og:url", /<meta property="og:url" content="([^"]*)"/g) !== url) say("og:url is not its own address");
    for (const [key, pattern] of [["title", /<title>([^<]*)<\/title>/g], ["description", /<meta name="description" content="([^"]*)"/g]]) {
      const value = only(key, pattern);
      if (!value) continue;
      if (seen[key].has(value)) say(`has the ${key} of ${seen[key].get(value)}`);
      seen[key].set(value, path);
    }
    const data = only("structured data", /<script type="application\/ld\+json">([\s\S]*?)<\/script>/g);
    try {
      const article = JSON.parse(data)["@graph"].find((node) => node["@type"] === "TechArticle");
      if (article?.url !== url) say("the structured data is about another address");
      if (!dates.includes(article?.dateModified)) say("the date in the structured data is not in the sitemap");
      if (article && article.headline !== plain(all(html, /<h1>([^<]*)<\/h1>/g)[0] ?? "")) say("the structured data has another title than the page");
    } catch { say("the structured data cannot be read"); }
    if (all(html, /<(script)(?! type="application\/ld\+json")/g).length) say("has a script");
    if (/[>"/ ]undefined[<"/]|\[object Object\]|\{\{/.test(html.replace(/<pre[\s\S]*?<\/pre>|<code>[\s\S]*?<\/code>/g, ""))) say("a value is missing in the text");
    for (const link of new Set(all(html, /href="(\/answers[^"#?]*)/g))) if (!pages.has(link) && !existsSync(join(root, link))) say(`links to ${link}, which is not there`);
    const copy = join(root, `${path}.md`);
    if (!existsSync(copy)) { say("has no Markdown copy"); continue; }
    const size = Buffer.byteLength(html) + readFileSync(copy).length;
    const most = isList(path) ? MOST_IN_A_LIST : MOST;
    if (size > most) say(`weighs ${size} bytes, and ${most} is the most`);
  }
  for (const url of sitemap) if (!pages.has(url.slice(ORIGIN.length))) wrong.push(`the sitemap has ${url}, which is no page`);
  for (const path of pages.keys()) if (sitemap.filter((url) => url === ORIGIN + path).length !== 1) wrong.push(`${path} is not in the sitemap once`);
  if (pages.size < 300) wrong.push(`only ${pages.size} pages, so something was not written or not read`);
  return { wrong, count: pages.size };
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const { wrong, count } = problemsIn(process.argv[2]);
  if (wrong.length) {
    console.log(`${wrong.length} problems in the pages under /answers:\n${wrong.slice(0, 40).map((line) => `  ${line}`).join("\n")}`);
    process.exit(1);
  }
  console.log(`answers: ${count} pages have their own address, a place in the sitemap, a Markdown copy and no script`);
}
