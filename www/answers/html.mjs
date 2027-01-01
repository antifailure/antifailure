/**
 * Turns one page of /answers into plain HTML. There is no script on it and no framework behind it, because there are
 * going to be thousands: a page of the website itself is about 245 kB in five files, and one of these is about 20 kB
 * in two.
 *
 * The links, the logo and the fonts are read from the website that was just built. So they cannot drift from it, and a
 * change that this file does not understand stops the build.
 */
import { createHash } from "node:crypto";
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { Marked } from "marked";

export const ORIGIN = "https://antifailure.dev";
export const escape = (text) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;").replace(/"/g, "&quot;");

const KEYWORDS = new Set("ABORT ACTION ADD AFTER ALL ALTER ALWAYS ANALYZE AND ANY AS ASC AUTHORIZATION BEFORE BEGIN BETWEEN BY CALL CASCADE CASE CAST CHECK CLOSE CLUSTER COLUMN COMMENT COMMIT CONCURRENTLY CONFLICT CONSTRAINT COPY CREATE CROSS CURSOR DATABASE DEALLOCATE DECLARE DEFAULT DEFERRABLE DEFERRED DELETE DESC DISABLE DISCARD DISTINCT DO DOMAIN DROP EACH ELSE ELSIF ENABLE END ENUM EXCEPT EXCEPTION EXCLUDE EXECUTE EXISTS EXPLAIN EXTENSION FETCH FILTER FOR FOREIGN FROM FULL FUNCTION GENERATED GRANT GROUP HAVING IDENTITY IF ILIKE IMMEDIATE IN INDEX INITIALLY INNER INSERT INTERSECT INTO IS JOIN KEY LANGUAGE LATERAL LEFT LIKE LIMIT LISTEN LOCAL LOCK LOOP MATERIALIZED MERGE NOT NOTHING NOTIFY NULL OF OFFSET ON ONLY OR ORDER OVER OWNER PARTITION PERFORM POLICY PREPARE PRIMARY PRIVILEGES PROCEDURE PUBLICATION RAISE REASSIGN REFERENCES REFRESH REINDEX RELEASE RENAME REPLACE RESET RESTRICT RETURN RETURNING RETURNS REVOKE RIGHT ROLE ROLLBACK ROW ROWS SAVEPOINT SCHEMA SELECT SEQUENCE SESSION SET SHOW STATISTICS STORED SUBSCRIPTION TABLE TABLESAMPLE TEMP TEMPORARY THEN TO TRANSACTION TRIGGER TRUNCATE TYPE UNION UNIQUE UPDATE USING VACUUM VALID VALIDATE VALUES VIEW WHEN WHERE WHILE WINDOW WITH".split(" "));

/** Marks keywords, strings and comments. A dollar quoted body is code as well, so only its marks are left alone. */
export function colorSql(sql) {
  return sql.replace(/--[^\n]*|\/\*[\s\S]*?\*\/|'(?:[^']|'')*'|"[^"]*"|[A-Za-z_][A-Za-z0-9_]*|[^A-Za-z_'"/-]+|./g, (part) => {
    const safe = escape(part);
    if (/^(--|\/\*)/.test(part)) return `<i>${safe}</i>`;
    if (/^'./.test(part)) return `<q>${safe}</q>`;
    return KEYWORDS.has(part.toUpperCase()) && part === part.toUpperCase() ? `<b>${safe}</b>` : safe;
  }).replace(/<\/b>( +)<b>/g, "$1");
}

/** "ERROR:" in red. A table or a line with a mark under it falls apart when it wraps, so those scroll. The message never does: on a phone it is the part to read. */
function output(text) {
  const wide = /^ *-+(\+-+)*$|^ *\^$/m.test(text);
  return `<pre class="out${wide ? " wide" : ""}"${wide ? ' tabindex="0"' : ""}><code>${escape(text).replace(/^((?:psql:.*?)?(?:ERROR|FATAL|PANIC):)/gm, "<em>$1</em>").replace(/^(?:<em>|(?:DETAIL|HINT|CONTEXT|NOTICE|WARNING|QUERY):).*$/gm, (line) => (wide ? `<span>${line}</span>` : line))}</code></pre>\n`;
}
/** The text between the tags, with `gap` where a tag was. A "<" that no ">" follows is text and stays. */
export const withoutTags = (html, gap = "") => html.split("<").map((part, i) => {
  if (i === 0) return part;
  const end = part.indexOf(">");
  return end < 0 ? `<${part}` : gap + part.slice(end + 1);
}).join("");
const anchor = (text) => withoutTags(text.toLowerCase()).replace(/`/g, "").replace(/[^a-z0-9]+/g, "-").replace(/^-|-$/g, "");

const marked = new Marked({
  gfm: true,
  renderer: {
    code({ text, lang }) {
      if (lang === "text") return output(text);
      return `<pre tabindex="0"><code>${lang === "sql" ? colorSql(text) : escape(text)}</code></pre>\n`;
    },
    heading({ tokens, depth, text }) { return `<h${depth} id="${anchor(text)}">${this.parser.parseInline(tokens)}</h${depth}>\n`; },
    table(token) {
      const row = (cells, tag) => `<tr>${cells.map((cell) => `<${tag}>${this.parser.parseInline(cell.tokens)}</${tag}>`).join("")}</tr>`;
      return `<div class="table" tabindex="0" role="region" aria-label="Table"><table><thead>${row(token.header, "th")}</thead><tbody>${token.rows.map((cells) => row(cells, "td")).join("")}</tbody></table></div>\n`;
    },
  },
});
export const markdown = (text) => marked.parse(text);
const inline = (text) => marked.parseInline(text);

const strip = (html) => withoutTags(html, " ").replace(/\s+/g, " ").trim();
const one = (html, pattern, what) => {
  const found = html.match(pattern);
  if (!found) throw new Error(`the built website has no ${what} where html.mjs looks for it`);
  return found;
};

/** What the small header says. Each address has to be in the header of the website too. */
const MENU = [["Product", "/product"], ["Solutions", "/solutions"], ["Compare", "/compare"], ["Docs", "/docs"], ["Pricing", "/#cost"], ["Writing", "/blog"]];

/** The parts that come from the built website in `out`. */
export function readSite(out) {
  const html = readFileSync(join(out, "index.html"), "utf8");
  const header = one(html, /<header[\s\S]*?<\/header>/, "header")[0];
  const footer = one(html, /<footer[\s\S]*?<\/footer>/, "footer")[0];
  for (const [name, url] of [...MENU, ["Log in", "/signin"], ["Book a demo", "/request-demo"]]) if (!header.includes(`href="${url}"`)) throw new Error(`the header of the website has no link to ${url} (${name}) any more`);
  const logo = one(header, /<svg[^>]*viewBox="0 0 137 28"[\s\S]*?<\/svg>/, "logo")[0].replace(/ (class|aria-hidden)="[^"]*"/g, "");

  const columns = [...footer.matchAll(/<nav[^>]*aria-label="([^"]*)"[^>]*>([\s\S]*?)<\/nav>/g)].map(([, name, inner]) => ({
    name, links: [...inner.matchAll(/<a[^>]*href="([^"]*)"[^>]*>([\s\S]*?)<\/a>/g)].map(([, url, text]) => `<a href="${url}">${strip(text)}</a>`),
  }));
  const legal = columns.pop();
  if (columns.length < 3 || !legal?.links.length || columns.some((column) => column.links.length < 2)) throw new Error("the footer of the website has other columns than html.mjs expects");
  const small = strip(one(footer, /<p[ >][\s\S]*?<\/p>/, "line about the license")[0]).replace(/ \./g, ".");

  const chunks = join(out, "_next/static/chunks");
  const css = readdirSync(chunks).filter((file) => file.endsWith(".css")).map((file) => readFileSync(join(chunks, file), "utf8")).join("\n");
  const faces = [...new Set([...css.matchAll(/@font-face ?\{[^}]*\}/g)].map(([face]) => face))]
    .filter((face) => /font-family:(Inter|Inter Fallback|GeistSans|GeistSans Fallback|GeistMono);/.test(face) && (!/font-family:Inter;/.test(face) || (/U\+\?\?/.test(face) && /font-weight:(400|500|600);/.test(face))))
    .map((face) => face.replaceAll("../media/", "/_next/static/media/"));
  if (faces.length !== 7) throw new Error(`expected 7 font files from the website, and found ${faces.length}`);
  return {
    logo, faces: faces.join("\n"),
    preload: one(faces.find((face) => /GeistSans;/.test(face)), /url\(([^)]*)\)/, "font for the text")[1],
    icon: one(html, /<link rel="icon" href="([^"?]*)/, "icon")[1],
    image: one(html, /<meta property="og:image" content="([^"]*)"/, "picture for links")[1],
    header: `<header class="top"><a class="logo" href="/"><img src="/answers/logo.svg" width="137" height="28" alt="Antifailure"></a><nav aria-label="Main">${links(MENU)}</nav><div class="do"><a class="pill" href="/signin">Log in</a><a class="pill full" href="/request-demo">Book a demo</a></div><details><summary aria-label="Menu"></summary><nav aria-label="Menu">${links([...MENU, ["Log in", "/signin"], ["Book a demo", "/request-demo"]])}</nav></details></header>`,
    footer: `<footer class="end"><div><a class="logo" href="/"><img src="/answers/logo.svg" width="137" height="28" alt="Antifailure" loading="lazy"></a>${columns.map(({ name, links }) => `<nav aria-label="${name}"><h2>${name}</h2>${links.join("")}</nav>`).join("")}</div><div class="legal"><p>${small}</p><nav aria-label="Legal">${legal.links.join("")}</nav></div></footer>`,
  };
}
const links = (list) => list.map(([name, url]) => `<a href="${url}">${name}</a>`).join("");

export function styles(site, css) {
  const text = `${site.faces}\n${css.replace(/\/\*[\s\S]*?\*\//g, "").replace(/\s*\n\s*/g, "")}\n`;
  return { text, url: `/answers/style.css?v=${createHash("sha256").update(text).digest("hex").slice(0, 8)}` };
}

const day = (iso) => new Date(`${iso}T00:00:00Z`).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });

/** A whole page. `trail` is the way to it: names and addresses, and the page itself comes last. */
export function pageHtml(page, site, style) {
  const url = ORIGIN + page.path;
  const title = `${page.tab ?? page.title} · Antifailure`;
  const trail = page.trail.map(([name, path], at) => ({ "@type": "ListItem", position: at + 1, name, item: ORIGIN + path }));
  const graph = { "@context": "https://schema.org", "@graph": [
    { "@type": "TechArticle", "@id": `${url}#techarticle`, url, headline: page.title, description: page.description, dateModified: page.updated, inLanguage: "en", isPartOf: { "@id": `${ORIGIN}/#website` }, author: { "@id": `${ORIGIN}/#organization` }, publisher: { "@type": "Organization", "@id": `${ORIGIN}/#organization`, name: "Antifailure", url: ORIGIN } },
    { "@type": "BreadcrumbList", itemListElement: trail },
  ] };
  const meta = (key, name, value) => `<meta ${key}="${name}" content="${escape(value)}">`;
  const facts = page.facts ?? [["Last run", [day(page.updated)]]];
  const aside = [
    `<dl>${facts.map(([name, values]) => `<dt>${name}</dt>${values.map((value) => `<dd>${inline(value)}</dd>`).join("")}`).join("")}</dl>`,
    page.note ? `<p>${page.note}</p>` : "",
    page.jump?.length ? `<nav aria-label="On this page"><h2>On this page</h2>${page.jump.map((name) => `<a href="#${anchor(name)}">${escape(name)}</a>`).join("")}</nav>` : "",
    page.related?.length ? `<nav aria-label="Related"><h2>Related</h2>${page.related.map((other) => `<a href="${other.url}">${escape(other.title)}</a>`).join("")}</nav>` : "",
  ].join("");
  return `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><title>${escape(title)}</title>
${meta("name", "description", page.description)}
<link rel="canonical" href="${url}"><link rel="alternate" type="text/markdown" href="${url}.md">
<link rel="preload" href="${site.preload}" as="font" type="font/woff2" crossorigin><link rel="stylesheet" href="${style}"><link rel="icon" href="${site.icon}" type="image/svg+xml">
${meta("name", "theme-color", "#ffffff")}${meta("property", "og:type", "article")}${meta("property", "og:site_name", "Antifailure")}${meta("property", "og:title", title)}${meta("property", "og:description", page.description)}${meta("property", "og:url", url)}${meta("property", "og:image", site.image)}${meta("name", "twitter:card", "summary_large_image")}
<script type="application/ld+json">${JSON.stringify(graph).replace(/</g, "\\u003c")}</script></head>
<body><a class="skip" href="#main">Skip to content</a>${site.header}
<main id="main"><article>${page.trail.length > 1 ? `<nav class="trail" aria-label="Breadcrumb">${page.trail.slice(0, -1).map(([name, path]) => `<a href="${path}">${name}</a>`).join("")}</nav>` : ""}
<h1>${escape(page.title)}</h1>
${markdown(page.main)}${page.end ? `<p class="us">${inline(page.end)}</p>` : ""}</article>
<aside aria-label="About this page">${aside}</aside></main>
${site.footer}</body></html>
`;
}

export const pageText = (page) => `# ${page.title}\n\n${page.text.trim()}\n\nSource: ${ORIGIN}${page.path}\n`;
