/**
 * Turns pages/*.md, the SQL in cases.mjs and the measurements in measured/*.json into the Markdown of /answers/postgres on the website.
 *
 * A page is written by hand. The SQL, the numbers and the messages in it are not: it names a case and this file puts
 * in what was run and what was measured. So a number on a page always has a measurement behind it, and a page that
 * names a case without one stops the build.
 *
 * In a sentence, {{took x}} is how long case x ran, {{read x}} and {{write x}} the longest time that one read or one
 * write waited, {{log x}} how much log it wrote and {{step x 3}} how long its third step ran. {{lock x}} is the
 * lock it took and {{code x}} the SQLSTATE of a refusal. x@15 asks for another
 * version and x@1m for the small table.
 * On a line of its own: {{chart x y}}, {{measured x y}}, {{sql x}}, {{steps x}} and {{refused x}}.
 */
import { readFileSync, readdirSync } from "node:fs";
import { join } from "node:path";
import { CASES } from "./cases.mjs";
import { readErrors, runsOn } from "./errors/parse.mjs";

/** The version and the size that a page talks about when it does not say otherwise. */
export const VERSION = 18;
export const VERSIONS = [15, 16, 17, 18, 19];
export const SMALL = 1_000_000;
export const LARGE = 10_000_000;

const list = (text) => (text ? text.split(",").map((part) => part.trim()).filter(Boolean) : []);

export function readPages(root) {
  return readdirSync(join(root, "pages")).filter((file) => file.endsWith(".md")).sort().map((file) => {
    const [, head, body] = readFileSync(join(root, "pages", file), "utf8").match(/^---\n([\s\S]*?)\n---\n([\s\S]*)$/);
    const data = Object.fromEntries(head.split("\n").map((line) => [line.slice(0, line.indexOf(":")), line.slice(line.indexOf(":") + 1).trim()]));
    return { slug: file.slice(0, -3), title: data.title, description: data.description, change: data.change, related: list(data.related), compare: list(data.compare), body };
  });
}

export function readMeasured(root) {
  return Object.fromEntries(readdirSync(join(root, "measured")).map((file) => [file.slice(0, -5), JSON.parse(readFileSync(join(root, "measured", file), "utf8"))]));
}

/** The run of a case, or a clear stop. */
export function runOf(measured, name, fallback = {}) {
  const [id, at] = name.split("@");
  const version = at && at !== "1m" ? Number(at) : fallback.version ?? VERSION;
  const rows = at === "1m" ? SMALL : fallback.rows ?? LARGE;
  const test = CASES[id];
  if (!test) throw new Error(`no case is called ${id}`);
  const file = measured[id];
  const sql = [test.setup ?? "", ...test.steps];
  if (!file || JSON.stringify(file.sql) !== JSON.stringify(sql)) throw new Error(`${id} was not measured, or was changed since. Run measure.mjs --only ${id}`);
  const run = file.runs.find((one) => !one.disk && one.version === version && (test.fails || one.rows === rows));
  if (!run) throw new Error(`${id} has no measurement on Postgres ${version} with ${rows} rows`);
  return run;
}

export function duration(ms) {
  return ms < 5 ? `under${NARROW}5${NARROW}ms` : long(ms).replaceAll(" ", NARROW);
}
/** A figure and its unit stay on one line. */
const NARROW = "\u00a0";
function long(ms) {
  if (ms < 1000) return `${Math.round(ms)} ms`;
  if (ms < 59_950) return `${(ms / 1000).toFixed(1)} s`;
  const seconds = Math.round(ms / 1000);
  return `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
}
export function bytes(value) {
  if (value < 1e6) return `${Math.max(1, Math.round(value / 1e3))} kB`;
  return value < 1e9 ? `${Math.round(value / 1e6)} MB` : `${(value / 1e9).toFixed(1)} GB`;
}
const sum = (run, key) => run.steps.reduce((total, step) => total + step[key], 0);
const most = (run, key) => Math.max(...run.steps.map((step) => step[key]));
const lockName = (mode) => mode.replace(/Lock$/, "").replace(/(?<=[a-z])(?=[A-Z])/g, " ").toUpperCase();
const locksOf = (step) => {
  const named = Object.entries(step.locks).map(([table, mode]) => `\`${lockName(mode)}\` on ${table}`);
  return named.length ? named.join(", ") : "none on the table";
};
const day = (iso) => new Date(`${iso}T00:00:00Z`).toLocaleDateString("en-GB", { day: "numeric", month: "long", year: "numeric", timeZone: "UTC" });
const escape = (text) => text.replace(/&/g, "&amp;").replace(/</g, "&lt;").replace(/>/g, "&gt;");

const BLOCKS = {
  chart(measured, ids) {
    const runs = ids.map((id) => ({ label: CASES[id].label, run: runOf(measured, id) }));
    const longest = Math.max(...runs.flatMap(({ run }) => [most(run, "readMs"), most(run, "writeMs")]));
    const bar = (what, ms) => `<div class="wait"><span>${what}</span><i${ms < 5 ? ' class="free"' : ""} style="--part:${(ms / longest).toFixed(4)}"></i><b>${duration(ms)}</b></div>`;
    return `<figure class="waits"><figcaption>The longest time one query had to wait while the change ran, on 10 million rows</figcaption>${runs
      .map(({ label, run }) => `<div class="case"><p>${escape(label)}</p>${bar("Read", most(run, "readMs"))}${bar("Write", most(run, "writeMs"))}</div>`).join("")}</figure>`;
  },
  measured(measured, ids) {
    const runs = ids.map((id) => ({ id, label: CASES[id].label.replaceAll("|", "\\|"), run: runOf(measured, id) }));
    const { full, tableBytes, measured: when } = runs[0].run;
    const cell = (id, version, rows) => {
      if ((CASES[id].since ?? 0) > version) return "not there yet";
      return duration(sum(runOf(measured, id, { version, rows }), "ms"));
    };
    return [
      "| Change | Time | Reads waited | Writes waited | Table rewritten | Log written |",
      "| --- | --- | --- | --- | --- | --- |",
      ...runs.map(({ label, run }) => `| ${label} | ${duration(sum(run, "ms"))} | ${duration(most(run, "readMs"))} | ${duration(most(run, "writeMs"))} | ${run.steps.some((step) => step.rewrites) ? "yes" : "no"} | ${bytes(sum(run, "logBytes"))} |`),
      "",
      `Postgres ${full}, a table of 10 million rows and ${bytes(tableBytes)}, measured on ${day(when)}. "Waited" is the longest wait of a single query. The data was in memory.${onDisk(measured, ids)} [How we measure](/answers/postgres/how-we-measure).`,
      "",
      `The time on each version with 10 million rows, and on Postgres ${VERSION} with 1 million:`,
      "",
      `| Change | ${VERSIONS.map((version) => `Postgres ${version}`).join(" | ")} | 1 million rows |`,
      `| --- | ${["", ...VERSIONS].map(() => "---").join(" | ")} |`,
      ...runs.map(({ id, label }) => `| ${label} | ${VERSIONS.map((version) => cell(id, version, LARGE)).join(" | ")} | ${cell(id, VERSION, SMALL)} |`),
    ].join("\n");
  },
  sql: (measured, [id]) => `\`\`\`sql\n${CASES[id].steps.join("\n")}\n\`\`\``,
  steps(measured, [id]) {
    const run = runOf(measured, id);
    const why = CASES[id].why;
    if (why?.length !== run.steps.length) throw new Error(`${id} needs a reason for each of its ${run.steps.length} steps`);
    return run.steps.map((step, at) => [
      `${at + 1}. ${why[at]}`, "",
      ...["```sql", ...CASES[id].steps[at].split("\n"), "```"].map((line) => (line ? `   ${line}` : "")), "",
      `   Ran for ${duration(step.ms)}. Lock: ${locksOf(step)}.`,
    ].join("\n")).join("\n\n");
  },
  refused(measured, [id]) {
    const run = runOf(measured, id);
    const test = CASES[id];
    const said = run.output.split("\n").filter((line) => !/^(BEGIN|ROLLBACK)$/.test(line)).join("\n");
    return `\`\`\`text\n${test.steps.join("\n")}\n\n${said}${run.after ? `\n\n${test.after}\n\n${run.after}` : ""}\n\`\`\``;
  },
};
const WORDS = {
  took: (measured, id) => duration(sum(runOf(measured, id), "ms")),
  read: (measured, id) => duration(most(runOf(measured, id), "readMs")),
  write: (measured, id) => duration(most(runOf(measured, id), "writeMs")),
  log: (measured, id) => bytes(sum(runOf(measured, id), "logBytes")),
  step: (measured, id, at) => duration(runOf(measured, id).steps[at - 1].ms),
  lock: (measured, id) => `Lock: ${locksOf(runOf(measured, id).steps[0])}.`,
  code: (measured, id) => runOf(measured, id).code,
};

/** The cases that a page names, so the test can ask whether every case is on a page and whether two pages share one. */
export const casesOf = (page) => [...new Set([...page.body.matchAll(/\{\{\w+ ([^}]+)\}\}/g)].flatMap((match) => match[1].split(" ")).map((name) => name.split("@")[0]).filter((name) => CASES[name]))];

export function fill(page, measured, { chart = true } = {}) {
  return page.body.replace(/^\{\{(\w+) ([^}]+)\}\}$/gm, (whole, block, names) => {
    if (block === "chart" && !chart) return "";
    if (!BLOCKS[block]) return whole;
    return BLOCKS[block](measured, names.split(" "));
  }).replace(/\{\{(\w+) ([^}]+)\}\}/g, (whole, word, names) => {
    if (!WORDS[word]) throw new Error(`${page.slug}: nothing is called ${whole}`);
    return WORDS[word](measured, ...names.split(" "));
  }).replace(/\n{3,}/g, "\n\n");
}

/** What the same change took on a disk, for the changes of this page that write the whole table again. */
function onDisk(measured, ids) {
  const factors = ids.flatMap((id) => {
    const [memory, disk] = [false, true].map((on) => measured[id].runs.find((run) => Boolean(run.disk) === on && run.version === VERSION && run.rows === DISK_ROWS));
    return disk?.steps?.some((step) => step.rewrites) ? [sum(disk, "ms") / sum(memory, "ms")] : [];
  });
  return factors.length ? ` On a disk, with 1 million rows, writing the table again took ${Math.max(...factors).toFixed(1)} times as long.` : "";
}
const DISK_ROWS = 1_000_000;

/** One line about the product, true for every page of its kind. None of them says that an error needs real data: many do not. */
const ENDS = {
  migration: "Antifailure runs each migration on [a masked copy of your database](/docs/concepts/insights) before you merge, so it can stop there and not in production.",
  data: "Antifailure tests each change on [a masked copy of your real data](/docs/concepts/masking) before you merge, with the odd rows that a test database does not have.",
  query: "Antifailure uses your app on [a masked copy of production](/docs/concepts/workloads) for each change, so a query that fails can show up before you merge.",
  access: "Tests that sign in as the owner of the tables do not see a missing right. Run them as the role that the app uses, on [a masked copy](/docs/concepts/masking) if you can.",
  setting: "Antifailure makes [a masked copy of your database](/docs/getting-started/quickstart) for each change, which is a safe place to try a setting.",
};
const listed = (versions) => (versions.length < 2 ? versions.join("") : `${versions.slice(0, -1).join(", ")} and ${versions.at(-1)}`);
/** psql ends a table with spaces that nobody needs. */
const tidy = (out) => out.split("\n").map((line) => line.trimEnd()).join("\n").replace(/^\n+|\n+$/g, "");

export function readSeen(root) {
  return Object.fromEntries(readdirSync(join(root, "errors/seen")).map((file) => [file.slice(0, -5), JSON.parse(readFileSync(join(root, "errors/seen", file), "utf8"))]));
}

/** What a version printed for one block. */
export const outOf = (seen, version, at) => (seen.results.all ?? seen.results[version])[at];

/** An error page: the SQL as it was written, and under each piece what the servers answered. */
export function errorPage(page, seen, bySlug) {
  if (seen?.hash !== page.hash) throw new Error(`errors/${page.slug} did not run with the SQL it has now. Run errors/run.mjs --only ${page.slug}`);
  const versions = Object.keys(seen.servers).map(Number);
  let at = -1;
  let last = "";
  const body = page.body.replace(/^```sql([^\n]*)\n([\s\S]*?)\n```$/gm, (whole, words, sql, offset, full) => {
    const block = page.blocks[++at];
    if (block.hidden) return "";
    const ran = versions.filter((version) => runsOn(block, version));
    const shown = ran.includes(VERSION) ? VERSION : ran.at(-1);
    const code = "```sql\n" + sql + "\n```";
    if (block.kind === "setup") return code;
    const texts = new Map();
    // A path such as /postgresql/17/ is the only difference between some versions. Those are shown once.
    const alike = (version) => tidy(outOf(seen, version, at).out).replaceAll(`/${version}/`, "/N/");
    for (const version of ran) texts.set(alike(version), [...(texts.get(alike(version)) ?? []), version]);
    const main = tidy(outOf(seen, shown, at).out);
    const others = [...texts].filter(([key]) => key !== alike(shown)).map(([, on]) => [tidy(outOf(seen, on.at(-1), at).out), on]).map(([out, on]) => `On Postgres ${listed(on)} it says:\n\n\`\`\`text\n${out || "(nothing)"}\n\`\`\``);
    // Said once for blocks in a row, and not at all where the text above already names a version.
    const limit = ran.length === versions.length ? "" : ran.at(-1) === versions.at(-1) ? `${ran[0]} and later` : ran[0] === versions[0] ? `${ran.at(-1)} and older` : listed(ran);
    const above = full.slice(0, offset).trim().split("\n\n").at(-1);
    const note = limit && limit !== last && !/\b1[5-9]\b/.test(above.startsWith("```") ? "" : above) ? [`This is for Postgres ${limit}:`] : [];
    last = limit;
    return [...note, code, ...(main ? ["```text\n" + main + "\n```"] : []), ...others].join("\n\n");
  });
  const raised = page.blocks.map((block, index) => ({ block, index })).filter(({ block }) => block.kind === "fails");
  const codes = [...new Set(raised.flatMap(({ index }) => versions.map((version) => outOf(seen, version, index)?.code)).filter(Boolean))];
  const places = [...new Set(raised.map(({ index }) => outOf(seen, VERSION, index)?.from).filter(Boolean))];
  const full = Object.values(seen.servers);
  const facts = [
    ["SQLSTATE", codes.map((code) => `\`${code}\`${seen.names[code] ? `, \`${seen.names[code]}\`` : ""}`)],
    ["Raised in", places.map((place) => `\`${place.replace(/, /, "\`, \`")}\``)],
    ["Tried on", [`Postgres ${full.slice(0, -1).join(", ")} and ${full.at(-1)}, on ${day(seen.ran)}`]],
    ...(page.messages.length > 1 ? [["Also as", page.messages.slice(1).map((message) => `\`${message}\``)]] : []),
  ];
  const note = page.blocks.every((block) => versions.every((version) => runsOn(block, version)))
    ? "All SQL on this page ran on these versions, and the output is what they printed."
    : "The SQL on this page ran on these versions, except where it says which ones it is for. The output is what they printed.";
  const related = page.related.map((slug) => {
    const other = bySlug.get(slug);
    if (!other) throw new Error(`errors/${page.slug} points at ${slug}, which is not a page`);
    return { title: other.title, url: `${HOME}/errors/${slug}` };
  });
  return withText({ slug: `errors/${page.slug}`, title: page.title, codes, description: page.description, updated: seen.ran, main: body.trim().replace(/\n{3,}/g, "\n\n"), facts, note, end: ENDS[page.kind], related, tab: `ERROR: ${page.title} (Postgres ${codes[0]})` });
}

/** Where these pages are on the website. */
export const HOME = "/answers/postgres";

/** The page as one piece of Markdown, for people and programs that read the source. */
function withText(page) {
  const facts = page.facts?.length ? `\n\n## Facts\n\n${page.facts.map(([name, values]) => `- ${name}: ${values.join("; ")}`).join("\n")}${page.note ? `\n\n${page.note}` : ""}` : "";
  const related = page.related?.length ? `\n\n## Related\n\n${page.related.map(({ title, url }) => `- [${title}](${url})`).join("\n")}` : "";
  return { ...page, text: `${page.plain ?? page.main}${facts}${page.end ? `\n\n${page.end}` : ""}${related}\n` };
}

/** The list of all errors, by SQLSTATE, and a page for each SQLSTATE that has enough of them. */
function errorLists(pages, seen) {
  const byCode = new Map();
  for (const page of pages) for (const code of page.codes) byCode.set(code, [...(byCode.get(code) ?? []), page]);
  const names = Object.assign({}, ...Object.values(seen).map((one) => one.names));
  const updated = pages.map((page) => page.updated).sort().at(-1);
  const codes = [...byCode].sort(([a], [b]) => (a < b ? -1 : 1));
  const own = codes.filter(([, all]) => all.length >= MANY).map(([code, all]) => {
    const text = `**\`${code}\` is \`${names[code]}\`. Postgres uses it for ${all.length} different messages on these pages.** Find the text that you got. Each page has the statement that causes it and the one that repairs it.\n\n${all.map((page) => `### [${page.title}](/answers/postgres/${page.slug})\n\n${page.description}`).join("\n\n")}\n`;
    return { slug: `errors/${code.toLowerCase()}`, title: `Postgres error ${code}: ${names[code]?.replaceAll("_", " ")}`, description: `All messages that Postgres sends with SQLSTATE ${code}, ${names[code]}: ${all.length} of them, each with its cause and a fix that was run on Postgres 15 to 19.`, updated, main: text, text };
  });
  // A page with two codes stands in the list once, with both.
  const shortOf = (page) => codes.filter(([code, all]) => all.length < MANY && page.codes.includes(code)).map(([code]) => code);
  const line = (code, all) => (all.length >= MANY
    ? `- [All ${all.length} messages with ${code}](/answers/postgres/errors/${code.toLowerCase()}): ${names[code]?.replaceAll("_", " ")}`
    : all.filter((page) => shortOf(page)[0] === code).map((page) => `- [${page.title}](/answers/postgres/${page.slug}) (${shortOf(page).join(", ")})`).join("\n"));
  const classes = Map.groupBy(codes, ([code]) => code.slice(0, 2));
  const list = [...classes].map(([start, own]) => `## ${nameOf(start)}\n\n${own.map(([code, all]) => line(code, all)).join("\n")}`).join("\n\n");
  const text = `**Look for the message below, or search this page for the SQLSTATE that you got.** Each page brings the error about, shows what Postgres prints, and repairs it. All SQL ran on Postgres 15 to 19. The messages are in the order of their SQLSTATE, the five letters and digits that stay the same in every language.\n\n${list}\n`;
  return [{ slug: "errors", title: "Postgres error messages, with cause and fix", description: `${pages.length} error messages of Postgres. Each one was brought about on purpose and repaired, on Postgres 15 to 19, with the real output.`, updated, main: text, text, jump: [...classes.keys()].map(nameOf) }, ...own];
}
const nameOf = (start) => CLASSES[start] ?? `Codes that start with ${start}`;
/** What the first two characters of an SQLSTATE stand for, in our words. */
const CLASSES = {
  "08": "Connection", "0A": "Not supported", "20": "CASE without a match", "21": "Too many rows", "22": "Values that do not fit", "23": "Rules on the data", "25": "State of the transaction",
  "26": "Prepared statements", "27": "Triggers", "28": "Sign in", "2B": "Things that others depend on", "2D": "COMMIT and ROLLBACK in code", "2F": "Functions in SQL", "34": "Cursors", "38": "Functions of others", "39": "Functions of others, called wrongly", "3B": "Savepoints",
  "3D": "Databases", "3F": "Schemas", "40": "Transactions that were rolled back", "42": "Syntax, names and rights", "44": "Views with a check", "53": "Not enough of something", "54": "Limits",
  "55": "Not possible right now", "57": "Stopped from outside", "58": "The system", "P0": "PL/pgSQL", "XX": "Internal errors",
};
/** From this many on, the messages of one SQLSTATE have a page of their own instead of a place in the big list. */
const MANY = 5;

export function buildErrors(root) {
  const pages = readErrors(root);
  const bySlug = new Map(pages.map((page) => [page.slug, page]));
  const seen = readSeen(root);
  const built = pages.map((page) => errorPage(page, seen[page.slug], bySlug));
  return built.length ? [...errorLists(built, seen), ...built] : [];
}

/** All pages, with the list of them and the page about the method. `main` is the page itself, `text` the plain copy of all of it. */
export function buildPages(root) {
  return [...buildChanges(root), ...buildErrors(root)];
}

function buildChanges(root) {
  const pages = readPages(root);
  const measured = readMeasured(root);
  const bySlug = new Map(pages.map((page) => [page.slug, page]));
  const latest = (ids) => ids.flatMap((id) => measured[id]?.runs ?? []).map((run) => run.measured).sort().at(-1);
  return pages.map((page) => {
    const related = page.related.map((slug) => {
      const other = bySlug.get(slug);
      if (!other) throw new Error(`${page.slug} points at ${slug}, which is not a page`);
      return { title: other.change, url: `${HOME}/${slug}` };
    });
    const whole = page.slug === "index" ? { ...page, body: page.body.replace("{{list}}", overview(pages, measured)) } : page;
    const updated = latest(page.slug === "index" || page.slug === "how-we-measure" ? Object.keys(measured) : casesOf(page));
    const topics = page.slug === "index" ? pages.filter((other) => other.compare.length).map((other) => ({ title: other.change, url: `${HOME}/${other.slug}` })) : undefined;
    return withText({ ...page, topics, updated, main: fill(whole, measured).trim(), plain: fill(whole, measured, { chart: false }).trim(), related });
  });
}

/** One line for each change: what it does to the reads and writes, and what to do about it. */
function overview(pages, measured) {
  const lines = pages.filter((page) => page.compare.length).flatMap((page) => page.compare.map((id) => {
    const run = runOf(measured, id);
    return { page, id, wait: most(run, "readMs"), row: `| [${page.change}](/answers/postgres/${page.slug}): ${CASES[id].label} | ${duration(most(run, "readMs"))} | ${duration(most(run, "writeMs"))} |` };
  }));
  return ["| Change | Reads waited | Writes waited |", "| --- | --- | --- |", ...lines.map((line) => line.row)].join("\n");
}
