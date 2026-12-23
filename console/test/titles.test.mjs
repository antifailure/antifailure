// Every page names its browser tab.
//
// Ten routes were given a title in a layout.tsx beside their page, and every
// route added after that, and the whole operator portal, shipped without one:
// Settings, Load, Analytics, Get started and every operator section all read
// "Antifailure" in the tab, in history and to a screen reader. Nothing failed
// when a route forgot, because a missing title is the default title.
//
// So this walks console/app, and for every page.tsx asks for a layout.tsx in
// the same directory, or the page itself, to export a static title. Read as
// source rather than built: it needs no build and no browser, and it can say
// which file is missing in the failure.
//
// Static means a string literal, or sectionTitle("<this route>") in the
// operator portal, which is the rail's own label. A template literal or a
// variable is refused, because the only things a title could be made from at
// runtime here are the tenant's names and ids on the screen, and those do not
// belong in a tab, in history or in the exported HTML.
//
// A text scraping test passes over nothing when its pattern stops matching, so
// the first test asserts the count.

import { test, describe } from "node:test";
import assert from "node:assert/strict";
import { existsSync, readdirSync, readFileSync, statSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";

const root = path.join(path.dirname(fileURLToPath(import.meta.url)), "..");
const appDir = path.join(root, "app");
const NAV_SOURCE = readFileSync(path.join(root, "lib", "admin-nav.ts"), "utf8");
const NAV = new Map(
  [...NAV_SOURCE.matchAll(/label: "([^"]+)",\s*\n\s*href: "([^"]+)",/g)].map((m) => [m[2], m[1]]),
);

/**
 * Pages that take the root's default on purpose, each with its reason. A new
 * entry here needs a reason as good as these.
 */
const UNTITLED = new Map([
  // The origin's root. It shows a logo for the frame it takes to send a
  // signed-in person on, and "Antifailure" is the right name for that frame.
  ["(app)/page.tsx", "redirects at once"],
]);

/** Every page.tsx under app/, as paths relative to it. */
function pages(dir = appDir) {
  const out = [];
  for (const name of readdirSync(dir)) {
    const full = path.join(dir, name);
    if (statSync(full).isDirectory()) out.push(...pages(full));
    else if (name === "page.tsx") out.push(path.relative(appDir, full).split(path.sep).join("/"));
  }
  return out.sort();
}

/** The URL a route directory is served at: route groups are not in it. */
function routeOf(relDir) {
  const parts = relDir.split("/").filter((p) => p && p !== "." && !/^\(.*\)$/.test(p));
  return "/" + parts.join("/");
}

/** The portal's suffix, as lib/admin-nav.ts declares it. */
const ADMIN_TEMPLATE = NAV_SOURCE.match(/export const ADMIN_TITLE_TEMPLATE = "([^"]+)";/)?.[1];

/**
 * What a file's `metadata` export says its title is, or null when it exports
 * none. Throws on a title that is not static, so the failure names the file.
 *
 * `template` is what the file hands on to the segments under it, and it is
 * null for a bare string, because that is what Next does: a segment titled
 * with a string passes no template down, so a page below it gets no suffix.
 * (next/dist/lib/metadata/resolvers/resolve-title.js.) Modelling it is how
 * this file caught the operator detail pages exporting as "Run" and "Twin".
 */
function titleIn(file, route) {
  return titleOf(readFileSync(file, "utf8"), file, route);
}

function titleOf(src, file, route) {
  if (/export\s+(async\s+)?function\s+generateMetadata/.test(src)) {
    throw new Error(`${file} builds its metadata at runtime; a title must be static`);
  }
  const m = src.match(/export const metadata(?::\s*Metadata)?\s*=\s*\{([\s\S]*?)\n?\};/);
  if (!m) return null;
  const body = m[1];
  // Anchored on what follows, so `"Export of " + org` is not read as a literal.
  // No `m` flag: with it `$` is the end of a line, and a concatenation broken
  // over two lines would pass as the string before the break.
  const literal = body.match(/title:\s*"([^"$]+)"\s*(?:,|\}|$)/);
  if (literal) return { title: literal[1], template: null };
  const nav = body.match(/title:\s*sectionTitle\("([^"]+)"\)\s*(?:,|\}|$)/);
  if (nav) {
    assert.equal(nav[1], route, `${file} names the tab after ${nav[1]}, but it is the layout of ${route}`);
    const label = NAV.get(nav[1]);
    assert.ok(label, `${file} names ${nav[1]}, which lib/admin-nav.ts does not declare`);
    return { title: label, template: ADMIN_TEMPLATE };
  }
  const object = body.match(
    /title:\s*\{\s*default:\s*"([^"$]+)",\s*template:\s*(?:"([^"$]+)"|(ADMIN_TITLE_TEMPLATE)),?\s*\}/,
  );
  if (object) return { title: object[1], template: object[2] ?? ADMIN_TEMPLATE };
  if (/title\s*:/.test(body)) throw new Error(`${file} sets a title that is not a plain string`);
  return null;
}

/**
 * Each page's full tab text, resolved the way Next resolves it: every layout
 * from the root down, then the page, and each title formatted by the template
 * the last titled segment above it handed on.
 */
function resolve(page) {
  const relDir = path.posix.dirname(page);
  const route = routeOf(relDir);
  const ownLayout = path.join(appDir, relDir, "layout.tsx");
  const own =
    titleIn(path.join(appDir, page), route) ?? (existsSync(ownLayout) ? titleIn(ownLayout, route) : null);
  if (!own) return { page, missing: !UNTITLED.has(page) };

  const dirs = [];
  for (let d = relDir; ; d = path.posix.dirname(d)) {
    dirs.unshift(d);
    if (d === ".") break;
  }
  let stashed = null;
  let tab = null;
  const segments = [
    ...dirs.map((d) => [path.join(appDir, d, "layout.tsx"), routeOf(d)]),
    [path.join(appDir, page), route],
  ];
  for (const [file, r] of segments) {
    if (!existsSync(file)) continue;
    const t = titleIn(file, r);
    if (!t) continue;
    tab = stashed ? stashed.replace("%s", t.title) : t.title;
    stashed = t.template;
  }
  return { page, tab };
}

const PAGES = pages();
const RESOLVED = PAGES.map(resolve);

describe("browser tab titles", () => {
  test("the app directory was read, so nothing below passes over an empty list", () => {
    assert.ok(PAGES.length >= 49, `expected at least 49 pages, found ${PAGES.length}`);
    assert.ok(PAGES.includes("(app)/settings/page.tsx"));
    assert.ok(PAGES.some((p) => p.startsWith("admin/")));
    assert.ok(NAV.size >= 26, `expected the navigation's 26 entries, read ${NAV.size}`);
    assert.equal(ADMIN_TEMPLATE, "%s · Operator portal");
  });

  test("every page has a title of its own", () => {
    const missing = RESOLVED.filter((r) => r.missing).map((r) => `app/${r.page}`);
    assert.deepEqual(
      missing,
      [],
      "each of these renders the bare default in its tab; give it a layout.tsx beside the page " +
        "exporting `metadata = { title }`, as app/(app)/runs/layout.tsx does",
    );
  });

  test("a layout that carries a title is a server component", () => {
    // A client component cannot export metadata, and the build says so only
    // after a full compile. Saying it here is cheaper.
    for (const page of PAGES) {
      const layout = path.join(appDir, path.posix.dirname(page), "layout.tsx");
      if (!existsSync(layout)) continue;
      const src = readFileSync(layout, "utf8");
      if (!/export const metadata/.test(src)) continue;
      assert.ok(!/^\s*["']use client["']/.test(src), `${layout} exports metadata but is a client component`);
    }
  });

  test("no two pages share a tab", () => {
    const seen = new Map();
    for (const r of RESOLVED) {
      if (!r.tab) continue;
      assert.ok(!seen.has(r.tab), `app/${r.page} and app/${seen.get(r.tab)} are both "${r.tab}"`);
      seen.set(r.tab, r.page);
    }
  });

  test("an operator page says it is one, so it is not mistaken for the customer screen of the same name", () => {
    const admin = RESOLVED.filter((r) => r.page.startsWith("admin/") && r.page !== "admin/page.tsx");
    assert.ok(admin.length >= 25);
    for (const r of admin) assert.match(r.tab, / · Operator portal$/, `app/${r.page}`);
    // The overview has no layout of its own: it takes the portal's default,
    // and the root's template formats that.
    assert.equal(RESOLVED.find((r) => r.page === "admin/page.tsx").tab, "Operator portal · Antifailure");
  });

  test("a title made at runtime is refused, because only a tenant's data could go in it", () => {
    // The parser's own refusal, checked on what it must refuse rather than
    // trusted because every real file happens to pass.
    const fixtures = [
      'export const metadata: Metadata = { title: `Export of ${org}` };',
      "export const metadata: Metadata = { title: orgName };",
      'export const metadata: Metadata = { title: "Export of " + org };',
      'export const metadata: Metadata = {\n  title: "Export of "\n    + org,\n};',
      "export async function generateMetadata() { return { title: 'x' }; }",
    ];
    for (const src of fixtures) {
      assert.throws(() => titleOf(src, "fixture.tsx", "/export"), /static|plain string/, src);
    }
  });
});

