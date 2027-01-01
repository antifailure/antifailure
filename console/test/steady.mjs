#!/usr/bin/env node
// Every page of the console holds still while it loads, measured in a real
// browser whatever order its answers arrive in.
//
// THE FAILURE THIS EXISTS FOR. A page is several sections and each one fetches
// for itself. A placeholder cannot know how many rows are coming, so an answer
// landed at another height and pushed every section under it. Our own
// inspection measured 0.49 on one environment and 0.26 on the members page,
// where 0.1 is the most a reader does not notice. Nothing in `npm test` lays a
// page out, and on a fast local control plane every answer lands together, so
// nobody building it saw it either.
//
// WHAT IT DOES. Serves the static export with a control plane whose every
// answer can be late on its own. Each page is opened with all answers together,
// from the top down, from the bottom up, as late as a busy control plane gives
// them, with each one last, with each one first, and with each one last and
// failing, for an organization with rows everywhere and for one with none. It
// adds up layout-shift entries the way runner/src/ui/watch.ts does and fails
// over the same 0.1. Then it walks from page to page as a person does, because
// that total is kept across a link.
//
// Holding a section back until it can stay put is only right if it comes back,
// so it also checks that nothing is left hidden, that a request which never
// answers does not hide the rest for long, and that what somebody has seen is
// not taken away again, also when they press something before the page is done.
//
// It REFUSES rather than skipping: no build, no browser, a width that did not
// apply, a page that asked for nothing, or an instrument that cannot see a
// shift made on purpose each fail the run.
//
//   node test/steady.mjs                    everything
//   node test/steady.mjs /members           pages by path
//   AF_STEADY_WHY=1                         names what moved in each worst case
//   AF_STEADY_SHOTS=<dir>                   loading, half loaded and loaded

import { createServer } from "node:http";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import os from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { PATIENCE_MS } from "../lib/patience.ts";
import { organizations, session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");
const shots = process.env.AF_STEADY_SHOTS;
const why = process.env.AF_STEADY_WHY === "1";

/** The most movement a reader does not notice, as in runner/src/ui/watch.ts. */
const LIMIT = 0.1;
/** What a slow machine may add to the time a placeholder holds the page. */
const SLACK_MS = 1_500;
/** An answer of a busy control plane, and how much later the next one is. */
const BUSY_MS = 3_500;
const BUSY_STEP_MS = 900;
/** Chrome forgives a shift within this long of a click, so an answer that is
 *  to be counted after one has to be slower. */
const AFTER_INPUT_MS = 650;

const SIZES = [
  [390, 844],
  [1280, 800],
  [1512, 900],
];
const ENVIRONMENT = "/environments?env=pr-1482-web";
const RUN = "/runs?run=run-0";
/** Where the check on a pull request sends somebody. No page links to it. */
const PULL_REQUEST = "/runs?pr=1482";
/** The same runs, listed by check. */
const CHECKS = "/runs?view=checks";
const WORKLOAD = "/load?workload=workload-0";
/** The pages a row in a list leads to, and the list it is in. */
const FROM_A_ROW = { [ENVIRONMENT]: "/environments", [RUN]: "/runs", [CHECKS]: "/runs", [WORKLOAD]: "/load" };
/** The checks are another view of the runs, and a button leads there. */
const BY_CHECK = `document.querySelectorAll('[aria-label="What to list"] button')[1]`;
const PAGES = [
  "/changes", "/cli", "/environments", ENVIRONMENT, "/runs", RUN, PULL_REQUEST, CHECKS, "/load", WORKLOAD, "/alerts", "/masking",
  "/network", "/audit", "/members", "/plan", "/keys", "/settings",
];

let failures = 0;
function fail(message) {
  console.error(`steady: ${message}`);
  failures += 1;
  process.exitCode = 1;
}

// ---------------------------------------------------------------------------
// The origin: the export, and a control plane that answers when it is told to.
// ---------------------------------------------------------------------------

/** One per visit, because simultaneous visits need independent answers and clocks.
 *  `plan`: `data`, the organization; `me`, what is different about the session; `rest`, how long an answer takes; `late`,
 *  how long one procedure takes instead; `session`, how long the session takes;
 *  `fail`, the one that answers 500. */
async function serve(plan) {
  const plane = { plan, asked: new Set(), open: 0, last: Date.now() };
  const server = createServer((req, res) => {
    const { pathname } = new URL(req.url ?? "/", "http://fixture");
    if (pathname === "/control") {
      res.setHeader("content-type", "text/html");
      res.end(`<div id="a">a</div><div style="height:400px;background:#ccc">b</div>
        <script>let tall = false; setInterval(() => { tall = !tall; document.getElementById("a").style.height = tall ? "300px" : "20px"; }, 200)</script>`);
      return;
    }
    const trpc = pathname.startsWith("/trpc/");
    const name = trpc ? pathname.slice("/trpc/".length) : pathname;
    const data = name === "/auth/session" ? { ...session, ...plane.plan.me } : plane.plan.data?.[name];
    if (!trpc && data === undefined) {
      sendFile(out, pathname, res);
      return;
    }
    plane.asked.add(name);
    plane.open += 1;
    plane.last = Date.now();
    const plan = plane.plan;
    setTimeout(() => {
      plane.open -= 1;
      plane.last = Date.now();
      res.setHeader("content-type", "application/json");
      // A procedure the fixture does not know is an error here, not an empty
      // answer: an empty one renders as a quiet page and measures as still.
      if (plan.fail === name || data === undefined) {
        res.statusCode = 500;
        res.end(JSON.stringify({ error: { message: "The control plane could not read this. The reason is in its logs.", data: { code: "INTERNAL_SERVER_ERROR" } } }));
        return;
      }
      res.end(JSON.stringify(trpc ? { result: { data } } : data));
    }, plan.late?.[name] ?? (name === "/auth/session" ? (plan.session ?? 0) : (plan.rest ?? 0)));
  });
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve));
  return { plane, base: `http://127.0.0.1:${server.address().port}`, close: () => (server.close(), server.closeAllConnections()) };
}

// ---------------------------------------------------------------------------
// The measurement, run inside the page.
// ---------------------------------------------------------------------------

const WATCH = `(() => {
  const name = (node) => {
    const el = node?.nodeType === 3 ? node.parentElement : node;
    if (!el) return "something no longer there";
    const heading = (el.matches("section") ? el : el.closest("section"))?.querySelector("h2")?.textContent;
    const text = (node.textContent ?? "").replace(/\\s+/g, " ").trim().slice(0, 40);
    return el.tagName.toLowerCase() + (heading ? " in " + heading : "") + ' "' + text + '"';
  };
  const box = (r) => Math.round(r.y) + "+" + Math.round(r.height);
  window.__shifts = [];
  new PerformanceObserver((list) => {
    for (const e of list.getEntries()) {
      if (e.hadRecentInput) continue;
      window.__shifts.push({ value: e.value, moved: e.sources.map((s) => name(s.node) + " " + box(s.previousRect) + " to " + box(s.currentRect)) });
    }
  }).observe({ type: "layout-shift", buffered: true });
})()`;

const READ = `(() => {
  const body = document.querySelector("main h1")?.closest("main") ?? document.querySelector("main");
  const seen = (el) => getComputedStyle(el).visibility === "visible";
  return {
    innerWidth,
    title: document.querySelector("h1")?.textContent ?? null,
    placeholders: document.querySelectorAll("[data-placeholder]").length,
    sections: [...(body?.querySelectorAll("section") ?? [])].map((s) => ({ name: s.querySelector("h2")?.textContent ?? "", shown: seen(s) })),
    hidden: [...(body?.querySelectorAll("*") ?? [])].filter((el) => !seen(el) && !el.closest("dialog, .invisible")).length,
    shifts: window.__shifts,
  };
})()`;

const DRAWN = `document.querySelector("h1") !== null && document.querySelector("[data-placeholder]") === null`;

/** Every visit is a new profile, so nothing is cached, as for a first visit. */
async function reader(binary) {
  let browser;
  let client;
  try {
    browser = await launch(binary);
    client = await connect(browser.endpoint);
  } catch (error) {
    await browser?.close();
    throw error;
  }

  async function open(page, size, plan) {
    const origin = await serve(plan);
    let browserContextId;
    const close = async () => {
      origin.close();
      if (browserContextId) await client.send("Target.disposeBrowserContext", { browserContextId });
    };
    try {
      ({ browserContextId } = await client.send("Target.createBrowserContext"));
      return { ...await navigate(page, size, origin, browserContextId), close };
    } catch (error) {
      await close();
      throw error;
    }
  }

  async function navigate(page, [width, height], { plane, base }, browserContextId) {
    const { targetId } = await client.send("Target.createTarget", { url: "about:blank", browserContextId });
    const { sessionId } = await client.send("Target.attachToTarget", { targetId, flatten: true });
    const send = (method, params) => client.send(method, params, sessionId);
    await send("Page.enable");
    await send("Emulation.setDeviceMetricsOverride", { width, height, deviceScaleFactor: 1, mobile: false });
    await send("Page.addScriptToEvaluateOnNewDocument", { source: WATCH });
    await send("Page.navigate", { url: base + page });
    const evaluate = async (expression) => {
      const { result, exceptionDetails } = await send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true });
      if (exceptionDetails) throw new Error(`${page}: ${exceptionDetails.exception?.description ?? exceptionDetails.text}`);
      return result.value;
    };
    return {
      evaluate,
      asked: () => [...plane.asked].filter((name) => name !== "/auth/session"),
      /** How many answers are still to come, or null while the page may be about
       *  to ask for another one. */
      waiting: () => (plane.asked.size > 0 && Date.now() - plane.last > 200 ? plane.open : null),
      answer: (next) => Object.assign(plane, { plan: next }),
      read: async () => {
        const seen = await evaluate(READ);
        if (seen.innerWidth !== width) throw new Error(`${page}: the emulated width ${width} did not apply, the page reports ${seen.innerWidth}`);
        return { ...seen, total: seen.shifts.reduce((sum, s) => sum + s.value, 0) };
      },
      /** Until everything `expected` has been asked for and answered. One answer
       *  can lead to the next question, and a busy machine takes its time
       *  between the two, so a visit that does not know what to expect waits
       *  long enough to be sure that nothing more is coming. So does one where
       *  an answer fails, because the question it leads to is never asked. */
      settled: async (expected = null) => {
        // Alerts asks three questions, each after the answer to the one before,
        // and a busy control plane takes seconds for every one of them.
        const until = Date.now() + 40_000;
        const quiet = expected === null ? 1_000 : 100;
        const missing = () => plane.asked.size === 0 || (expected ?? []).some((name) => !plane.asked.has(name));
        while (missing() || plane.open > 0 || Date.now() - plane.last < quiet) {
          if (Date.now() > until) throw new Error(`${page} never settled: ${plane.open} open, asked ${[...plane.asked].join(", ") || "nothing"}`);
          await sleep(25);
        }
        // Answered is not yet drawn. The page says when it is, and two frames
        // later whatever that moved has been counted.
        while (!(await evaluate(DRAWN))) {
          if (Date.now() > until) throw new Error(`${page} has every answer and is still waiting for one`);
          await sleep(25);
        }
        await evaluate("new Promise((done) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(done, 50))))");
      },
      click: async (expression) => {
        const at = await evaluate(`(() => { const el = ${expression}; el?.scrollIntoView({ block: "nearest" }); const r = el?.getBoundingClientRect(); return r ? { x: r.x + Math.min(20, r.width / 2), y: r.y + r.height / 2 } : null; })()`);
        if (at === null) throw new Error(`${page}: nothing to press for ${expression}`);
        for (const type of ["mousePressed", "mouseReleased"]) await send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1 });
      },
      shot: async (name) => {
        if (!shots) return;
        const { data } = await send("Page.captureScreenshot", { format: "png" });
        mkdirSync(shots, { recursive: true });
        writeFileSync(path.join(shots, `${name}.png`), Buffer.from(data, "base64"));
      },
    };
  }
  return {
    open,
    close: async () => {
      client.close();
      await browser.close();
    },
  };
}

// ---------------------------------------------------------------------------
// The checks
// ---------------------------------------------------------------------------

/** Every way the answers to one page can land that can move it differently. */
function orders(asked) {
  const each = (step) => Object.fromEntries(asked.map((name, i) => [name, step(i)]));
  return [
    ["together", { rest: 50 }],
    ["from the top down", { late: each((i) => 50 + i * 90) }],
    ["from the bottom up", { late: each((i) => 50 + (asked.length - i) * 90) }],
    // Longer than a reader of a fast control plane ever waits, and it did answer.
    ["busy, from the top down", { session: 1_500, late: each((i) => BUSY_MS + Math.min(i, 4) * BUSY_STEP_MS) }],
    ["busy, from the bottom up", { session: 1_500, late: each((i) => BUSY_MS + Math.max(4 - i, 0) * BUSY_STEP_MS) }],
    ...asked.flatMap((name) => [
      [`${name} last`, { rest: 50, late: { [name]: 300 } }],
      [`${name} first`, { rest: 300, late: { [name]: 50 } }],
      [`${name} last and failing`, { rest: 50, late: { [name]: 300 }, fail: name }],
    ]),
  ];
}

async function visit(browser, page, size, plan, expected = null) {
  const tab = await browser.open(page, size, plan);
  try {
    await tab.settled(expected);
    const seen = await tab.read();
    if (seen.title === null) throw new Error(`${page} never rendered`);
    return { ...seen, asked: tab.asked() };
  } finally {
    await tab.close();
  }
}

/** One page, one width, one organization, in every order. */
async function measure(browser, page, size, org) {
  const data = organizations[org];
  const where = `${size[0]} ${page} (${org})`;
  const { asked } = await visit(browser, page, size, { data });
  if (asked.length === 0) throw new Error(`${where} asked for nothing, so nothing was measured`);
  const unknown = asked.filter((name) => !(name in data));
  if (unknown.length > 0) throw new Error(`${where} asks for ${unknown.join(", ")}, which steady-fixture.mjs does not answer`);
  let worst = null;
  let over = 0;
  const all = orders(asked);
  // Overlap the two slow session responses with the serial short visits.
  // Drain every visit before reusing the reader, even when one rejects.
  let previous = Promise.resolve();
  const results = await Promise.allSettled(all.map(([, plan]) => {
    const run = () => visit(browser, page, size, { data, ...plan }, plan.fail ? null : asked);
    if (plan.session) return run();
    previous = previous.then(run);
    return previous;
  }));
  for (const [i, result] of results.entries()) {
    if (result.status === "rejected") throw result.reason;
    const [order] = all[i];
    const seen = result.value;
    if (seen.hidden > 0) fail(`${where}, ${order}: ${seen.hidden} elements were still hidden after everything had answered, with ${seen.placeholders} placeholders on the page`);
    if (seen.total > LIMIT) over += 1;
    if (worst === null || seen.total > worst.total) worst = { ...seen, order };
  }
  const moved = worst.shifts.toSorted((a, b) => b.value - a.value).slice(0, 3).map((s) => `\n    ${s.value.toFixed(3)} ${s.moved.slice(0, 3).join("; ")}`).join("");
  const line = `${where}: moved ${worst.total.toFixed(3)} at most, with ${worst.order}`;
  if (over > 0) fail(`${line}. Over ${LIMIT} in ${over} of ${all.length} orders.${moved}`);
  else console.log(`steady: ${line}, ${all.length} orders${why ? moved : ""}`);
}

const link = (href) => `[...document.querySelectorAll('nav a[href="${href}"]')].find((a) => a.offsetParent)`;

/** From one page to another by its link, or by its row in a list, adding up
 *  both. A row turns the page into another one without leaving it. */
async function walk(browser, size, to) {
  const data = organizations.busy;
  const from = FROM_A_ROW[to] ?? "/environments";
  const tab = await browser.open(from, size, { data, rest: 50 });
  try {
    await tab.settled();
    tab.answer({ data, rest: AFTER_INPUT_MS });
    await tab.click(to === CHECKS ? BY_CHECK : to in FROM_A_ROW ? `document.querySelector('a[href="${to}"]')` : link(to));
    await sleep(300);
    await tab.settled();
    const seen = await tab.read();
    const at = await tab.evaluate("location.pathname + location.search");
    if (at !== to) throw new Error(`the way to ${to} led to ${at}`);
    const line = `${size[0]} ${from} and then ${to}: moved ${seen.total.toFixed(3)} in all`;
    if (seen.total > LIMIT) fail(`${line}\n    ${seen.shifts.map((s) => `${s.value.toFixed(3)} ${s.moved.join("; ")}`).join("\n    ")}`);
    else console.log(`steady: ${line}`);
  } finally {
    await tab.close();
  }
}

/** A request that never answers hides what is under it for a while and no
 *  longer, and what is hidden is out of the way of a keyboard meanwhile. */
async function hung(browser, size) {
  const tab = await browser.open("/members", size, { data: organizations.busy, late: { "members.list": 60_000 } });
  const invitations = (seen) => seen.sections.find((s) => s.name === "Invitations");
  try {
    await sleep(1_000);
    const early = await tab.read();
    await tab.shot(`${size[0]}-members-1-first-section-waiting`);
    if (invitations(early) === undefined) throw new Error("/members has no Invitations section to look at");
    if (invitations(early).shown) fail(`${size[0]} /members: Invitations is shown while the section above it is still waiting`);
    if (!early.sections.some((s) => s.name === "People" && s.shown)) fail(`${size[0]} /members: the section that is waiting is not shown either`);
    const focused = await tab.evaluate(`(() => {
      const field = document.querySelector('input[type="email"]');
      field.focus();
      return document.activeElement === field;
    })()`);
    if (focused) fail(`${size[0]} /members: a keyboard can reach a field in a section that is not shown`);
    // Every one of them, because the browser shows a dialog inside something
    // hidden by itself and does not show one the rule names directly.
    const dialogs = await tab.evaluate(`[...document.querySelectorAll("main dialog")].map((dialog) => {
      dialog.showModal();
      const { visibility } = getComputedStyle(dialog);
      dialog.close();
      return visibility;
    })`);
    if (dialogs.length === 0) throw new Error("/members has no dialog to open");
    if (dialogs.some((visibility) => visibility !== "visible")) fail(`${size[0]} /members: a dialog opened while the page behind it loads is not shown: ${dialogs.join(", ")}`);
    await sleep(PATIENCE_MS - 1_000 + SLACK_MS);
    const late = await tab.read();
    await tab.shot(`${size[0]}-members-2-gave-up-waiting`);
    if (late.placeholders === 0) throw new Error("/members had its answer, so this never looked at a request that hangs");
    if (late.hidden > 0) fail(`${size[0]} /members: a request that never answers still hides ${late.hidden} elements after ${PATIENCE_MS + SLACK_MS} ms`);
    else console.log(`steady: ${size[0]} a request that never answers hides the rest for ${PATIENCE_MS} ms and no longer`);
  } finally {
    await tab.close();
  }
}

/** What somebody can press that makes something wait which is above things they
 *  have already seen: a filter, a repository, a row that opens a card on top of
 *  its list. With each, a section that is still waiting for its first answer
 *  when it is pressed. */
const PRESSES = [
  ["/environments", "environments.get", "runtimes.list", `document.querySelector('a[href="${ENVIRONMENT}"]')`],
  ["/load", "workloads.list", "workloads.runs", `document.querySelectorAll('[aria-label="Filter by kind"] button')[1]`],
];

/** What was on screen stays there, whether the page has everything or is still
 *  waiting for one section when somebody presses. */
async function seenStays(browser, size, [page, slow, waiting, target], loading, tries = 3) {
  const data = organizations.busy;
  const where = `${size[0]} ${page}, pressed ${loading ? `before ${waiting} has answered` : "with everything there"}`;
  const tab = await browser.open(page, size, { data, rest: 50, late: loading ? { [waiting]: 60_000 } : {} });
  const drawn = `[...document.querySelectorAll("main section, main section *")].filter((el) => !el.closest("dialog, .invisible") && getComputedStyle(el).visibility === "visible")`;
  try {
    // Until the only thing still to come is the one that is late on purpose. An
    // answer that lands between finding the row and pressing it moves the row.
    const left = loading ? 1 : 0;
    for (const until = Date.now() + 10_000; tab.waiting() !== left || !(await tab.evaluate(`!!(${target}) && document.querySelectorAll("[data-placeholder]").length === ${left}`)); await sleep(25)) {
      if (Date.now() > until) throw new Error(`${where}: the page was never ready to press`);
    }
    tab.answer({ data, late: { [slow]: 60_000, [waiting]: 60_000 } });
    await tab.evaluate(`window.__drawn = ${drawn}; window.__drawn.length`);
    await tab.click(target);
    const placeholders = left + 1;
    for (const until = Date.now() + 2_000; (await tab.read()).placeholders < placeholders; await sleep(25)) {
      if (Date.now() <= until) continue;
      // Once can be a slow machine, on which the press arrived late or a wait was
      // over before it was seen. A page on which nothing waits does it every time.
      if (tries > 1) return await seenStays(browser, size, [page, slow, waiting, target], loading, tries - 1);
      throw new Error(`${where}: nothing waited, so nothing was looked at`);
    }
    await sleep(200);
    // Read with the answer, because a wait that has been given up hides nothing
    // whatever the rule says, and a machine this slow has to look again.
    const { kept, gone, holding } = await tab.evaluate(`({
      kept: window.__drawn.filter((el) => el.isConnected).length,
      gone: window.__drawn.filter((el) => el.isConnected && getComputedStyle(el).visibility !== "visible").length,
      holding: document.querySelectorAll('[data-placeholder="holds"]').length,
    })`);
    if (holding < placeholders) {
      if (tries > 1) return await seenStays(browser, size, [page, slow, waiting, target], loading, tries - 1);
      throw new Error(`${where}: the wait was given up before it could be looked at`);
    }
    if (kept < 10) throw new Error(`${where}: only ${kept} elements are still on the page, so nothing was looked at`);
    if (gone > 0) fail(`${where}: ${gone} elements that were on screen were taken away`);
    else console.log(`steady: ${where}: nothing that was on screen was taken away`);
  } finally {
    await tab.close();
  }
}

/** One environment opens above the list it was picked from, so its placeholder
 *  has the height of its answer. One push after a click is under the limit by
 *  itself, which is why the height is asked for and not the movement. */
async function keepsItsHeight(browser, size) {
  const data = organizations.busy;
  const tab = await browser.open("/environments", size, { data, rest: 50 });
  const height = `document.querySelector("main section").getBoundingClientRect().height`;
  try {
    await tab.settled();
    tab.answer({ data, rest: 1_500 });
    await tab.click(`document.querySelector('a[href="${ENVIRONMENT}"]')`);
    await sleep(700);
    if ((await tab.read()).placeholders === 0) throw new Error(`${ENVIRONMENT} did not wait after a click, so nothing was looked at`);
    const before = await tab.evaluate(height);
    await tab.settled();
    const after = await tab.evaluate(height);
    if (Math.abs(after - before) > 8) fail(`${size[0]} ${ENVIRONMENT}: the card was ${Math.round(before)}px while it waited and is ${Math.round(after)}px now`);
    else console.log(`steady: ${size[0]} one environment waits at ${Math.round(before)}px and is ${Math.round(after)}px`);
  } finally {
    await tab.close();
  }
}

/** A card that is swapped for another one is not a layout shift to the browser,
 *  and it jumps all the same to somebody looking at it. So where the first card
 *  begins is compared, before and after the list of changes has answered. */
async function changesStays(browser, size) {
  const free = { "/enterprise/changes": { entitled: false, latest: null, total: 0 } };
  const top = `Math.round(document.querySelector(".af-sections section, .af-sections > div:not(:has(section))").getBoundingClientRect().top)`;
  for (const [who, plan] of [
    ["with rows", { data: organizations.busy }],
    ["on the free plan", { data: { ...organizations.fresh, ...free }, me: { plan: "free" } }],
  ]) {
    const tab = await browser.open("/changes", size, { ...plan, rest: 1_500 });
    try {
      for (const until = Date.now() + 10_000; !(await tab.evaluate(`document.querySelector("[data-placeholder]") !== null`)); await sleep(25)) {
        if (Date.now() > until) throw new Error(`/changes ${who} never waited, so nothing was compared`);
      }
      const before = await tab.evaluate(top);
      await tab.settled();
      const after = await tab.evaluate(top);
      if (Math.abs(after - before) > 40) fail(`${size[0]} /changes ${who}: the first card was at ${before}px while it waited and is at ${after}px now`);
      else console.log(`steady: ${size[0]} /changes ${who} begins at ${before}px and stays at ${after}px`);
    } finally {
      await tab.close();
    }
  }
}

/** The instrument has to be able to say no. */
async function control(browser) {
  const tab = await browser.open("/control", SIZES[1], {});
  try {
    let total = 0;
    for (const until = Date.now() + 10_000; total <= LIMIT && Date.now() < until; await sleep(100)) {
      total = (await tab.evaluate("window.__shifts ?? []")).reduce((sum, s) => sum + s.value, 0);
    }
    if (total <= LIMIT) throw new Error(`a page that moves on purpose measured ${total.toFixed(3)}, so this browser cannot show a shift and nothing here would mean anything`);
  } finally {
    await tab.close();
  }
}

/** The three states somebody has to have looked at. */
async function photograph(browser, page, size) {
  const name = `${size[0]}${page.replace(/[^a-z]+/g, "-")}`;
  const data = organizations.busy;
  const { asked } = await visit(browser, page, size, { data });
  const tab = await browser.open(page, size, { data, late: Object.fromEntries(asked.map((a, i) => [a, 900 + i * 500])) });
  try {
    await sleep(700);
    await tab.shot(`${name}-a-loading`);
    await sleep(450 + 500 * Math.floor((asked.length - 1) / 2));
    await tab.shot(`${name}-b-half`);
    await tab.settled();
    await tab.shot(`${name}-c-loaded`);
  } finally {
    await tab.close();
  }
}

async function main() {
  if (!existsSync(path.join(out, "members.html"))) {
    fail("console/out/members.html does not exist. Build the console first: npm run build");
    return;
  }
  const binary = findBrowser();
  if (binary === null) {
    fail("no Chrome found. Set AF_CHROME to one, put google-chrome on PATH, or install one with Playwright");
    return;
  }
  const only = process.argv.slice(2);
  const strange = only.filter((page) => !PAGES.includes(page));
  if (strange.length > 0) {
    fail(`no such page here: ${strange.join(", ")}. There are ${PAGES.join(", ")}`);
    return;
  }
  const pages = only.length > 0 ? only : PAGES;
  const wide = SIZES.filter(([width]) => width >= 1024);
  const work = [
    control,
    ...SIZES.flatMap((size) => pages.flatMap((page) => Object.keys(organizations).map((org) => (b) => measure(b, page, size, org)))),
    ...wide.flatMap((size) => pages.filter((page) => page !== "/environments" && page !== PULL_REQUEST).map((page) => (b) => walk(b, size, page))),
    // On a phone the links are behind the menu. A row in the list is not.
    ...pages.filter((page) => page in FROM_A_ROW).map((page) => (b) => walk(b, SIZES[0], page)),
    ...SIZES.flatMap((size) => [(b) => hung(b, size), ...PRESSES.flatMap((press) => [false, true].map((loading) => (b) => seenStays(b, size, press, loading))), (b) => keepsItsHeight(b, size), (b) => changesStays(b, size)]),
    ...(shots ? SIZES.flatMap((size) => pages.map((page) => (b) => photograph(b, page, size))) : []),
  ];
  const total = work.length;
  const started = Date.now();
  let done = 0;
  // More than there are cores, because a visit is mostly waiting for an answer
  // that is late on purpose.
  const readers = Math.min(8, os.availableParallelism() + 2);
  await Promise.all(Array.from({ length: readers }, async () => {
    const browser = await reader(binary);
    try {
      for (let job = work.shift(); job !== undefined; job = work.shift()) {
        await job(browser).catch((error) => fail(error instanceof Error ? error.message : String(error)));
        done += 1;
      }
    } finally {
      await browser.close();
    }
  }));
  if (done !== total) fail(`only ${done} of ${total} checks ran`);
  if (failures > 0) console.error(`steady: FAILED, ${failures} of ${total} checks`);
  else console.log(`steady: all ${total} checks held, nothing moved by more than ${LIMIT}, in ${Math.round((Date.now() - started) / 1000)} seconds`);
}

// The run ends when the verdict is printed, whatever is still open, for the
// reasons at the end of layout.mjs.
main()
  .catch((error) => {
    fail(error instanceof Error ? error.message : String(error));
  })
  .finally(() => {
    const code = process.exitCode ?? 0;
    process.stdout.write("", () => process.stderr.write("", () => process.exit(code)));
  });
