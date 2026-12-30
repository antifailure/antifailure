#!/usr/bin/env node
// Somebody who cannot sign in has to read what to do next, and an administrator
// has to find out why.
//
// The sign-in page gives one answer for every address, so nobody can use it to
// ask whether somebody works here. It therefore cannot say that no mail is
// coming, and it names the person to ask instead. This sends two addresses in a
// real browser and compares what the page says. That the control plane answers
// both the same way is proven in web/apps/api/test/emailsignin.test.ts.
//
// Then it opens the audit page with an entry that got a new account, where the
// reason has to be readable.
//
//   node test/next-step.mjs
//   AF_NEXT_STEP_SHOTS=<dir>            pictures of both pages

import { createServer } from "node:http";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");
const shots = process.env.AF_NEXT_STEP_SHOTS;

const NEXT = "If nothing arrives, ask an administrator of your organization.";
const WHY = "New account: the entry never had an externalId";
const wrong = [];
const asked = [];
let signedIn = false;

const entry = (seq, detail) => ({
  seq: String(seq), actor_label: "scim", action: "scim.user.activated", target_type: "user",
  target_id: "6b1f0c9e-0000-4000-8000-000000000001", origin: "scim", detail,
  occurred_at: new Date(Date.now() - 60_000).toISOString(),
});
const answers = {
  "audit.list": [entry(2, { active: true, account: "new", earlierAccountLeft: "the entry never had an externalId" }), entry(1, { active: true })],
  "audit.verify": { ok: true, entries: 2, head: "0123456789abcdef", problems: [] },
};

const server = createServer((req, res) => {
  const url = new URL(req.url ?? "/", "http://fixture");
  const json = (status, body) => {
    res.writeHead(status, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  };
  if (url.pathname === "/auth/session") {
    return json(200, signedIn ? session : { signedIn: false, methods: ["github", "email"] });
  }
  if (url.pathname === "/auth/email") {
    let body = "";
    req.on("data", (chunk) => { body += chunk; });
    req.on("end", () => { asked.push(JSON.parse(body).email); json(200, { sent: true }); });
    return undefined;
  }
  if (url.pathname.startsWith("/trpc/")) {
    const name = url.pathname.slice("/trpc/".length);
    return name in answers ? json(200, { result: { data: answers[name] } }) : json(404, { error: "fixture" });
  }
  if (url.pathname.startsWith("/auth/")) return json(404, { error: "fixture" });
  return sendFile(out, url.pathname, res);
});

async function main() {
  if (!existsSync(path.join(out, "audit.html"))) throw new Error("console/out/audit.html does not exist. Build the console first: npm run build");
  const binary = findBrowser();
  if (binary === null) throw new Error("no Chrome found. Set AF_CHROME to one, or put google-chrome on PATH");
  await new Promise((ok) => server.listen(0, "127.0.0.1", ok));
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await launch(binary);
  try {
    const client = await connect(browser.endpoint);
    const open = async (route) => {
      const { targetId } = await client.send("Target.createTarget", { url: "about:blank" });
      const { sessionId } = await client.send("Target.attachToTarget", { targetId, flatten: true });
      await client.send("Page.navigate", { url: base + route }, sessionId);
      const evaluate = async (expression) =>
        (await client.send("Runtime.evaluate", { expression, returnByValue: true }, sessionId)).result.value;
      const until = async (expression, what) => {
        for (let i = 0; i < 100; i += 1) {
          const value = await evaluate(expression);
          if (value) return value;
          await sleep(100);
        }
        throw new Error(`${route}: ${what}. It says: ${String(await evaluate("document.body.innerText")).slice(0, 300)}`);
      };
      const look = async (name) => {
        for (const width of [390, 1280, 1440, 1512, 1600]) {
          await client.send("Emulation.setDeviceMetricsOverride", { width, height: 900, deviceScaleFactor: 1, mobile: false }, sessionId);
          await sleep(200);
          const seen = await evaluate("({ is: innerWidth, needs: document.documentElement.scrollWidth })");
          if (seen.is !== width) throw new Error(`${route}: asked for a width of ${width} and got ${seen.is}`);
          if (seen.needs > width) wrong.push(`${route}: at ${width} wide the page is ${seen.needs} wide`);
          if (!shots) continue;
          const { data } = await client.send("Page.captureScreenshot", { format: "png" }, sessionId);
          mkdirSync(shots, { recursive: true });
          writeFileSync(path.join(shots, `${name}-${width}.png`), Buffer.from(data, "base64"));
        }
      };
      return { sessionId, evaluate, until, look };
    };

    const said = [];
    for (const address of ["known@example.com", "nobody@example.com"]) {
      const tab = await open("/runs");
      await tab.until(`!!document.querySelector('input[type="email"]')`, "the address field never came");
      await tab.evaluate(`document.querySelector('input[type="email"]').focus()`);
      await client.send("Input.insertText", { text: address }, tab.sessionId);
      await tab.until(`(() => { const b = [...document.querySelectorAll("button")].find((x) => x.textContent.trim() === "Send a sign-in link");
        if (!b || b.disabled) return false; b.click(); return true; })()`, "the link cannot be asked for");
      const text = await tab.until(`[...document.querySelectorAll('[role="status"]')].map((p) => p.innerText).find((t) => t.includes("Check your mail"))`, "nothing was said after sending");
      if (!text.includes(address)) wrong.push(`the answer does not name ${address}: ${text}`);
      said.push(text.replaceAll(address, "ADDRESS"));
      if (said.length === 1) await tab.look("sign-in");
    }
    if (asked.join() !== "known@example.com,nobody@example.com") wrong.push(`asked for ${asked.join() || "nothing"}`);
    if (said[0] !== said[1]) wrong.push(`two addresses get two answers: "${said[0]}" and "${said[1]}"`);
    if (!said[0].endsWith(NEXT)) wrong.push(`the answer does not end with the next step: "${said[0]}"`);

    signedIn = true;
    const audit = await open("/audit");
    const rows = await audit.until(`(() => { const r = [...document.querySelectorAll("tbody tr")].map((x) => x.innerText); return r.length === 2 && r; })()`, "the entries never came");
    if (!rows[0].includes(WHY)) wrong.push(`/audit: the entry does not say why there is a new account: ${rows[0]}`);
    if (rows[1].includes("New account")) wrong.push(`/audit: an entry without a reason gives one: ${rows[1]}`);
    await audit.look("audit");
  } finally {
    await browser.close();
  }
}

try {
  await main();
} catch (error) {
  wrong.push(error instanceof Error ? error.message : String(error));
}
server.closeAllConnections();
server.close();
for (const line of wrong) console.error(`next-step: ${line}`);
if (wrong.length > 0) process.exit(1);
console.log("next-step: two addresses with one answer, and the reason on the audit page");
process.exit(0);
