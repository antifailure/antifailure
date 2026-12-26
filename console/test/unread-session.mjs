#!/usr/bin/env node
// A page outside the console's frame asks for the session itself. When that
// answer fails, nobody knows whether the reader is signed in, and the page has
// to say so and offer to ask again.
//
// THE FAILURE THIS EXISTS FOR. /device and /invite treated a failed answer as
// "signed out". Somebody who was signed in was told to sign in with GitHub, and
// nothing on the page said that something had failed. Our own dogfood found it.
//
// It opens each page three times in a real browser: with the session failing,
// after pressing Try again when it answers, and signed out, where the way to
// sign in has to be there. It fails when it could not look.
//
//   node test/unread-session.mjs
//   AF_UNREAD_SHOTS=<dir>               what each page shows when it fails

import { createServer } from "node:http";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");

const PAGES = [
  { path: "/device?code=ABCD1234", signIn: "Continue with GitHub", known: "Approve a terminal", keeps: "ABCD1234" },
  { path: "/invite?token=fixture", signIn: "Sign in with GitHub to accept", known: "Accept and join" },
  { path: "/connect-mcp?request=fixture", signIn: "Continue with GitHub", known: null },
];

const shots = process.env.AF_UNREAD_SHOTS;
const wrong = [];
let answer = "fails";

const server = createServer((req, res) => {
  const url = new URL(req.url ?? "/", "http://fixture");
  const json = (status, body) => {
    res.writeHead(status, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  };
  if (url.pathname === "/auth/session") {
    if (answer === "fails") return json(500, { error: "fixture" });
    return json(200, answer === "signed in" ? session : { signedIn: false });
  }
  if (url.pathname === "/auth/invitation") {
    return json(200, {
      organization: "Fixture", invitedBy: "Somebody", email: "a@example.com", role: "member",
      state: "open", expiresAt: new Date(Date.now() + 86_400_000).toISOString(),
    });
  }
  if (url.pathname.startsWith("/auth/") || url.pathname.startsWith("/trpc/")) return json(404, { error: "fixture" });
  return sendFile(out, url.pathname, res);
});

const READ = `(() => ({
  busy: !!document.querySelector('[role="status"] .sr-only') || !document.body.innerText.trim(),
  text: document.body.innerText + " " + [...document.querySelectorAll("input")].map((i) => i.value).join(" "),
  again: [...document.querySelectorAll("button")].some((b) => b.textContent.trim() === "Try again"),
}))()`;

async function main() {
  if (!existsSync(path.join(out, "device.html"))) throw new Error("console/out/device.html does not exist. Build the console first: npm run build");
  const binary = findBrowser();
  if (binary === null) throw new Error("no Chrome found. Set AF_CHROME to one, or put google-chrome on PATH");
  await new Promise((ok) => server.listen(0, "127.0.0.1", ok));
  const base = `http://127.0.0.1:${server.address().port}`;
  const browser = await launch(binary);
  try {
    const client = await connect(browser.endpoint);
    const read = async (sessionId, done) => {
      let last = null;
      for (let i = 0; i < 100; i += 1) {
        await sleep(100);
        const { result } = await client.send("Runtime.evaluate", { expression: READ, returnByValue: true }, sessionId);
        last = result.value ?? last;
        if (last && !last.busy && done(last)) return last;
      }
      return last ?? { text: "", again: false };
    };
    for (const page of PAGES) {
      const open = async () => {
        const { targetId } = await client.send("Target.createTarget", { url: "about:blank" });
        const { sessionId } = await client.send("Target.attachToTarget", { targetId, flatten: true });
        await client.send("Page.navigate", { url: base + page.path }, sessionId);
        return sessionId;
      };
      answer = "fails";
      const tab = await open();
      const failed = await read(tab, (v) => v.again || v.text.includes(page.signIn));
      if (failed.text.includes(page.signIn)) wrong.push(`${page.path}: a session that could not be read is shown as signed out`);
      for (const width of shots ? [390, 1280] : []) {
        await client.send("Emulation.setDeviceMetricsOverride", { width, height: 800, deviceScaleFactor: 1, mobile: false }, tab);
        await sleep(200);
        const { data } = await client.send("Page.captureScreenshot", { format: "png" }, tab);
        mkdirSync(shots, { recursive: true });
        writeFileSync(path.join(shots, `${page.path.slice(1).split("?")[0]}-${width}.png`), Buffer.from(data, "base64"));
      }
      if (!failed.again) wrong.push(`${page.path}: a session that could not be read cannot be asked for again`);

      if (page.known) {
        answer = "signed in";
        await client.send("Runtime.evaluate", { expression: `[...document.querySelectorAll("button")].find((b) => b.textContent.trim() === "Try again")?.click()` }, tab);
        const known = await read(tab, (v) => v.text.includes(page.known));
        if (!known.text.includes(page.known)) wrong.push(`${page.path}: Try again does not lead to "${page.known}"`);
        if (page.keeps && !known.text.includes(page.keeps)) wrong.push(`${page.path}: the code that was typed is gone after Try again`);
      }

      answer = "signed out";
      const nobody = await read(await open(), (v) => v.text.includes(page.signIn));
      if (!nobody.text.includes(page.signIn)) wrong.push(`${page.path}: somebody who is signed out is not offered "${page.signIn}"`);
    }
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
for (const line of wrong) console.error(`unread-session: ${line}`);
if (wrong.length > 0) process.exit(1);
console.log(`unread-session: ${PAGES.length} pages, each failing, answered and signed out`);
process.exit(0);
