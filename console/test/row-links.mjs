#!/usr/bin/env node
// A held key in a table row opens a new tab and leaves the page alone.
//
// The whole row opens the run on a click, and the link in its first cell does too. So
// Ctrl or Command and a click on the link, which asks for a new tab, also moved the page
// behind it, and two runs could not be looked at side by side.
//
// The clicks are real ones, sent to the browser. It fails when it could not look.
//
//   node test/row-links.mjs

import { createServer } from "node:http";
import { existsSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");
const RUN = "0b9f6a52-1111-4222-8333-444455550000";
const run = { id: RUN, state: "failed", kind: "insights", repository: "harbor/ledger", env_id: "af-1", branch: "pay", pull_request: 7,
  verdicts: 1, passing: 0, failing: 1, proved: 0, started_at: new Date().toISOString(), finished_at: new Date().toISOString() };
const answers = { "runs.recent": { runs: [run], nextCursor: null }, "runs.get": run, "runs.verdicts": [], "runs.artifacts": [] };
// Held keys, as the DevTools protocol counts them. On a Mac, Control and a click opens a menu.
const NEW_TAB = process.platform === "darwin" ? 4 : 2;

const server = createServer((req, res) => {
  const url = new URL(req.url ?? "/", "http://fixture");
  const json = (body) => { res.writeHead(200, { "content-type": "application/json" }); res.end(JSON.stringify(body)); };
  if (url.pathname === "/auth/session") return json(session);
  if (url.pathname.startsWith("/trpc/")) {
    const data = url.pathname.slice(6).split(",").map((n) => ({ result: { data: answers[n] ?? null } }));
    return json(url.searchParams.has("batch") ? data : data[0]);
  }
  return sendFile(out, url.pathname, res);
});

const wrong = [];
const expect = (ok, what) => { if (!ok) wrong.push(what); };

async function main() {
  if (!existsSync(path.join(out, "runs.html"))) throw new Error("console/out/runs.html does not exist. Build the console first: npm run build");
  const binary = findBrowser();
  if (binary === null) throw new Error("no Chrome found. Set AF_CHROME to one, or put google-chrome on PATH");
  await new Promise((ok) => server.listen(0, "127.0.0.1", ok));
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await launch(binary);
  try {
    const client = await connect(browser.endpoint);
    /** Opens the list, clicks the middle of what the selector finds, and says what came of it. */
    const click = async (selector, modifiers) => {
      const { targetId } = await client.send("Target.createTarget", { url: "about:blank" });
      const { sessionId: tab } = await client.send("Target.attachToTarget", { targetId, flatten: true });
      const ask = async (expression) => (await client.send("Runtime.evaluate", { expression, returnByValue: true }, tab)).result.value;
      const pages = async () => (await client.send("Target.getTargets")).targetInfos.filter((t) => t.type === "page");
      await client.send("Emulation.setDeviceMetricsOverride", { width: 1280, height: 900, deviceScaleFactor: 1, mobile: false }, tab);
      await client.send("Page.navigate", { url: `${base}/runs` }, tab);
      // The cards above the list come in late and push it down, so it has to stand still first.
      // The selector goes in as a value and never as a part of the code.
      const where = async () => {
        const { objectId } = (await client.send("Runtime.evaluate", { expression: "document" }, tab)).result;
        return (await client.send("Runtime.callFunctionOn", { objectId, returnByValue: true, arguments: [{ value: selector }], functionDeclaration: `function (selector) {
          const e = this.querySelector(selector); if (!e) return null; e.scrollIntoView({ block: "center" });
          const r = e.getBoundingClientRect(); const at = { x: r.x + r.width / 2, y: r.y + r.height / 2 }; return e.contains(this.elementFromPoint(at.x, at.y)) ? at : null; }` }, tab)).result.value;
      };
      let at; let still = 0;
      for (let i = 0; i < 150 && still < 5; i += 1) {
        await sleep(100);
        const now = await where();
        still = now && at && now.x === at.x && now.y === at.y ? still + 1 : 0;
        at = now;
      }
      if (still < 5) throw new Error(`${selector} never came up and stood still on /runs`);
      const before = new Set((await pages()).map((t) => t.targetId));
      const length = await ask("history.length");
      for (const type of ["mousePressed", "mouseReleased"]) {
        await client.send("Input.dispatchMouseEvent", { type, ...at, button: "left", clickCount: 1, modifiers }, tab);
      }
      await sleep(1_500);
      const made = (await pages()).filter((t) => !before.has(t.targetId));
      const result = { address: await ask("location.pathname + location.search"), steps: (await ask("history.length")) - length, tabs: made.map((t) => t.url.replace(base, "")) };
      for (const t of [...made, { targetId }]) await client.send("Target.closeTarget", { targetId: t.targetId });
      return result;
    };
    const link = `main tbody a[href="/runs?run=${RUN}"]`;
    // By its link, because rows that are still loading are rows too.
    const cell = `main tbody tr:has(a[href="/runs?run=${RUN}"]) td:nth-child(2)`;
    const opened = `/runs?run=${RUN}`;
    const same = (name, got, want) => expect(JSON.stringify(got) === JSON.stringify(want), `${name}: ${JSON.stringify(got)}, not ${JSON.stringify(want)}`);
    same("a click on the link", await click(link, 0), { address: opened, steps: 1, tabs: [] });
    same("a click beside the link", await click(cell, 0), { address: opened, steps: 1, tabs: [] });
    same("a click on the link for a new tab", await click(link, NEW_TAB), { address: "/runs", steps: 0, tabs: [opened] });
    same("a click beside the link with the same key held", await click(cell, NEW_TAB), { address: "/runs", steps: 0, tabs: [] });
  } finally {
    await browser.close();
    server.close();
  }
  if (wrong.length > 0) throw new Error(`\n  ${wrong.join("\n  ")}`);
  console.log("row links: one click goes one step, and a new tab leaves the page where it was");
}

main().then(() => process.exit(0), (error) => { console.error(`row links: ${error.message}`); process.exit(1); });
