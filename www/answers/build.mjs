/**
 * Writes /answers into the assembled website: node www/answers/build.mjs <folder of the built website> <folder to write to>
 *
 * tools/site/assemble.sh runs it. Each page is an .html file and the same words as .md, and there is one style sheet, one
 * logo and one sitemap for all of them. The pages come from postgres/. Another family gets a folder beside it and a line
 * in FAMILIES.
 */
import { mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
import { HOME, buildPages } from "./postgres/build.mjs";
import { ORIGIN, pageHtml, pageText, readSite, styles } from "./html.mjs";

const here = fileURLToPath(new URL("./", import.meta.url));

/** All pages with their address and the way to it. */
export function allPages() {
  const pages = buildPages(join(here, "postgres")).map((page) => {
    const path = page.slug === "index" ? HOME : `${HOME}/${page.slug}`;
    const trail = [["Answers", "/answers"], ["Postgres", HOME]];
    if (page.slug.startsWith("errors")) trail.push(["Error messages", `${HOME}/errors`]);
    return { ...page, path, trail: trail.some(([, url]) => url === path) ? trail : [...trail, [page.title, path]] };
  });
  return [front(pages), ...pages];
}

/** /answers itself. */
function front(pages) {
  const find = (slug) => pages.find((page) => page.slug === slug);
  const changes = find("index").topics;
  const messages = pages.filter((page) => page.facts).length;
  const main = `**Short answers to questions about databases, with a result that we got ourselves.** The commands on these pages ran on real servers, and the output is what the servers printed. Where versions differ, the page says so.

## Postgres error messages

[All ${messages} messages](${HOME}/errors), in the order of their SQLSTATE. Each page brings the error about, shows what Postgres 15 to 19 print, and repairs it.

## Postgres schema changes

[Which changes lock a table](${HOME}), and for how long with 10 million rows. Each page has the way that keeps the table in use.

${changes.map(({ title, url }) => `- [${title}](${url})`).join("\n")}`;
  return { slug: "", path: "/answers", title: "Answers about databases", tab: "Answers about Postgres errors and schema changes", description: `${messages} Postgres error messages and ${changes.length} schema changes, each one run on real servers, with the output and a fix that worked.`, updated: pages.map((page) => page.updated).sort().at(-1), main, text: main, related: [{ title: "How we measure, and what our numbers cannot tell you", url: `${HOME}/how-we-measure` }], trail: [["Answers", "/answers"]] };
}

export function write(out, to, pages = allPages()) {
  const site = readSite(out);
  const style = styles(site, readFileSync(join(here, "style.css"), "utf8"));
  const put = (path, text) => { mkdirSync(dirname(join(to, path)), { recursive: true }); writeFileSync(join(to, path), text); };
  for (const page of pages) {
    put(`${page.path}.html`, pageHtml(page, site, style.url));
    put(`${page.path}.md`, pageText(page));
  }
  put("answers/style.css", style.text);
  put("answers/logo.svg", site.logo);
  put("answers/sitemap.xml", `<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n${pages.map((page) => `<url><loc>${ORIGIN}${page.path}</loc><lastmod>${page.updated}</lastmod></url>`).join("\n")}\n</urlset>\n`);
  return pages.length;
}

if (import.meta.url === pathToFileURL(process.argv[1] ?? "").href) {
  const [out, to] = process.argv.slice(2);
  if (!out || !to) throw new Error("say where the built website is, and where to write");
  console.log(`answers: ${write(out, to)} pages`);
}
