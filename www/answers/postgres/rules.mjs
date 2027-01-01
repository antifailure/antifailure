/** What a page has to be before it goes on the website. check.test.mjs uses these, and rules.test.mjs tries to break them. */
import { runsOn } from "./errors/parse.mjs";
import { outOf } from "./build.mjs";

/** The words of a page, without its code. */
export const proseOf = (body) => body.replace(/^ *```[\s\S]*?^ *```$/gm, " ").replace(/\{\{[^}]*\}\}/g, " ").replace(/\]\([^)]*\)/g, "]");
const words = (text) => text.toLowerCase().match(/[a-z0-9_']+/g) ?? [];

/** By number, because the check of our own punctuation reads this file as well. */
const LONG_DASHES = [String.fromCharCode(0x2014), String.fromCharCode(0x2013), ` ${"-".repeat(2)} `];
const KINDS = ["migration", "data", "query", "access", "setting"];

export function problemsOf(page, seen, versions) {
  const wrong = [];
  const say = (text) => wrong.push(`errors/${page.slug}: ${text}`);
  if (!/^[a-z0-9]+(-[a-z0-9]+)*$/.test(page.slug) || page.slug.length > 80) say("the address is not short plain words");
  if (/^[0-9a-z]{5}$/.test(page.slug) && /\d/.test(page.slug)) say("this address is kept for an SQLSTATE");
  if (!page.title || page.title.length > 140) say("no title, or a very long one");
  if (/^(["']).*\1$/.test(page.title ?? "")) say("quotes around the title would be printed");
  if (!page.description || page.description.length < 70 || page.description.length > 165) say(`the description has ${page.description?.length ?? 0} characters, not 70 to 165`);
  if (!KINDS.includes(page.kind)) say(`kind is one of ${KINDS.join(", ")}`);
  if (!page.messages.length) say("names no message");
  if (!page.related.length || page.related.length > 5 || page.related.includes(page.slug)) say("needs one to five related pages, and not itself");

  const first = page.body.trim().split("\n\n")[0];
  if (!/^\*\*[^*]{30,}\*\*/.test(first)) say("the first paragraph does not start with the answer in bold");
  if (words(first).length < 18 || words(first).length > 80) say(`the first paragraph has ${words(first).length} words, not 18 to 80`);
  const prose = proseOf(page.body);
  if (words(prose).length < 90) say(`only ${words(prose).length} words of explanation`);
  if (LONG_DASHES.some((dash) => prose.includes(dash))) say("a long dash");
  if (/^#(#{2,})? /m.test(prose)) say("a heading that is not the second level");
  if (/https?:/.test(page.body.replace(/https:\/\/www\.postgresql\.org\/docs\/current\/[a-z0-9.-]+\.html/g, ""))) say("a link to another site than the Postgres manual");

  const fences = [...page.body.matchAll(/^```(.*)$/gm)].map((match) => match[1]).filter((_, at) => at % 2 === 0);
  for (const fence of fences) if (!/^sql (setup|fails|works)( (b|later|hidden|from=\d\d|to=\d\d))*$/.test(fence)) say(`a block starts with "${fence}", so nobody ran it`);
  for (const block of page.blocks) if (block.hidden && block.kind !== "setup") say("only a setup can be hidden");
  const kinds = page.blocks.map((block) => block.kind);
  if (!kinds.includes("fails")) say("never brings the error about");
  if (kinds.lastIndexOf("works") < kinds.indexOf("fails")) say("no fix that ran after the error");

  if (seen?.hash !== page.hash) { say("did not run with the SQL it has now"); return wrong; }
  for (const version of versions) {
    if (!seen.servers[version]) { say(`did not run on Postgres ${version}`); continue; }
    for (const [at, block] of page.blocks.entries()) {
      const got = outOf(seen, version, at);
      const failed = /^(ERROR|FATAL):  /m.test(got?.out ?? "");
      if (runsOn(block, version) !== Boolean(got)) say(`block ${at + 1} on Postgres ${version} has a wrong result`);
      else if (got && failed !== (block.kind === "fails")) say(`block ${at + 1} on Postgres ${version} is marked "${block.kind}" and did the opposite`);
    }
  }
  // An SQLSTATE in the text has to be one that the page brought about, or be named as another one.
  const codes = new Set(Object.keys(seen.names));
  for (const code of codes) if (!/^[a-z_]+$/.test(seen.names[code] ?? "")) say(`SQLSTATE ${code} has the name "${seen.names[code]}"`);
  if (page.messages.length && !codes.size) say("has no SQLSTATE");
  for (const [, code] of prose.matchAll(/SQLSTATE `([0-9A-Z]{5})`/g)) {
    if (!codes.has(code) && !new RegExp(`(another|other|different|not)[^.]*\`${code}\``, "i").test(prose)) say(`speaks of SQLSTATE ${code}, which it never got`);
  }
  return wrong;
}

/** How much of the shorter page may be word for word in another one. Measured on groups of five words. */
export const SAME = 0.2;

export function twins(pages) {
  const groups = pages.map(({ text }) => {
    const all = words(text);
    return new Set(all.slice(4).map((_, at) => all.slice(at, at + 5).join(" ")));
  });
  const where = new Map();
  groups.forEach((set, at) => set.forEach((group) => where.set(group, [...(where.get(group) ?? []), at])));
  const shared = new Map();
  for (const all of where.values()) for (let a = 0; a < all.length; a++) for (let b = a + 1; b < all.length; b++) {
    const key = all[a] * 1e6 + all[b];
    shared.set(key, (shared.get(key) ?? 0) + 1);
  }
  const found = [];
  for (const [key, count] of shared) {
    const [a, b] = [Math.floor(key / 1e6), key % 1e6];
    const part = count / Math.min(groups[a].size, groups[b].size);
    if (part > SAME) found.push(`${pages[a].slug} and ${pages[b].slug} share ${Math.round(part * 100)} percent`);
  }
  return found;
}
