#!/usr/bin/env node
// What the Alerts page does to the person who types into it.
//
// THE FAILURES THIS EXISTS FOR. A path in the field for the workflow file was
// answered with a page of JSON. Adding a second address took away the signing
// secret of the first, which the server tells once. A form that was open while
// somebody else saved kept the old time under the new "Next run", and Save put the
// old time back without a word. A job that went silent was told to mend a permission
// it had. And a timer whose person had left said that somebody has to save it again,
// beside a Save button that nobody could press.
//
// It drives the built page in a real browser against a small server that keeps a
// timer and refuses what alerts.setTimer refuses. It fails when it could not look.
//
//   node test/alerts.mjs
//   AF_ALERTS_SHOTS=<dir>               the page at each step, at 390 and 1440

import { createServer } from "node:http";
import { existsSync, mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");
const shots = process.env.AF_ALERTS_SHOTS;
const wrong = [];
const check = (ok, what) => void (ok || wrong.push(what));

const repositories = ["harbor/ledger", "harbor/website"];
const hour = (n) => new Date(Date.now() + n * 3_600_000).toISOString();
let timer, channels, saves;
/** How long alerts.get and alerts.setTimer take, to look at the page meanwhile. */
let slow = 0;
let slowSave = 0;
/** The next save arrives, and its answer does not. */
let loseAnswer = false;
/** Whether the person who saved last may still start runs. */
let mayStart = true;
const reset = () => {
  timer = { time: "02:30", timeZone: "Europe/Berlin", workflows: ["pay"], workflowFile: "antifailure.yml" };
  channels = [];
  saves = [];
  mayStart = true;
};
const run = (id, more) => ({ id, dueAt: hour(-24 * id), state: "no_report", verdict: null, detail: null, ...more });

const answers = {
  "repositories.list": () => repositories.map((full_name, i) => ({ id: `r${i}`, full_name, default_branch: "main" })),
  "members.list": () => ({ members: [], nextCursor: null }),
  "alerts.get": ({ repository }) => ({
    repository, defaultBranch: "main", canStoreAddress: true, canSendMail: true,
    timer: timer && { ...timer, nextAt: hour(9) },
    runs: [
      ...(mayStart ? [] : [run(0, { state: "not_started", detail: "The person who set this timer may no longer start agent runs in this repository. Somebody who may has to save it again." })]),
      run(1, { started: true }), run(2, { started: false }),
    ],
    channels: channels.filter((c) => c.repository === repository), knownWorkflows: ["pay"],
  }),
  "alerts.testChannel": () => ({ queued: true }),
  "alerts.addChannel": ({ repository, kind, address }) => {
    const url = new URL(address);
    const made = { id: `c${channels.length}`, host: url.hostname, last4: address.slice(-4) };
    channels.push({ ...made, repository, kind, branch: null, person: null, lastMessage: null });
    return { ...made, signingSecret: kind === "webhook" ? `secret-of-${made.id}` : null };
  },
  "alerts.setTimer": ({ seen, repository: _, ...asked }) => {
    if (!/^[A-Za-z0-9._-]+\.ya?ml$/.test(asked.workflowFile)) {
      // The words of the real server, which alerts.test.ts in the API pins.
      throw ["BAD_REQUEST", JSON.stringify([{
        origin: "string", code: "invalid_format", format: "regex", pattern: "/^[A-Za-z0-9._-]+\\.ya?ml$/",
        path: ["workflowFile"], message: "a workflow file name, such as antifailure.yml",
      }], null, 2)];
    }
    const key = (t) => t && JSON.stringify([t.time, t.timeZone, t.workflows, t.workflowFile]);
    if (seen !== undefined && key(seen) !== key(timer)) throw ["CONFLICT", "Somebody changed this timer after you opened it."];
    timer = asked;
    saves.push(asked);
    mayStart = true;
    return { nextAt: hour(9), timeZone: asked.timeZone };
  },
};

const server = createServer(async (req, res) => {
  const url = new URL(req.url ?? "/", "http://fixture");
  const json = (status, body) => {
    res.writeHead(status, { "content-type": "application/json" });
    res.end(JSON.stringify(body));
  };
  if (url.pathname === "/auth/session") return json(200, session);
  if (!url.pathname.startsWith("/trpc/")) return sendFile(out, url.pathname, res);
  let body = "";
  for await (const chunk of req) body += chunk;
  const asked = url.pathname.slice("/trpc/".length);
  if (asked === "alerts.get") await sleep(slow);
  if (asked === "alerts.setTimer") await sleep(slowSave);
  const answer = answers[asked];
  if (!answer) return json(404, { error: { message: "fixture", data: { code: "NOT_FOUND" } } });
  try {
    if (asked === "alerts.setTimer" && loseAnswer) {
      loseAnswer = false;
      answer(JSON.parse(body));
      return json(502, { error: { message: "Bad gateway", data: { code: "UNKNOWN" } } });
    }
    return json(200, { result: { data: answer(JSON.parse(body || (url.searchParams.get("input") ?? "{}"))) } });
  } catch (refusal) {
    if (!Array.isArray(refusal)) throw refusal;
    return json(refusal[0] === "CONFLICT" ? 409 : 400, { error: { message: refusal[1], data: { code: refusal[0] } } });
  }
});

// Runs in the page. A field is found by its label, the way a person finds it.
const IN_PAGE = `(() => {
  const field = (label) => [...document.querySelectorAll("main label")]
    .find((l) => l.firstElementChild?.textContent.trim() === label)?.querySelector("input,select");
  const button = (name) => [...document.querySelectorAll("main button")].find((b) => b.textContent.trim() === name);
  window.af = {
    field, button,
    type(label, value) {
      const el = field(label);
      Object.getOwnPropertyDescriptor(Object.getPrototypeOf(el), "value").set.call(el, value);
      el.dispatchEvent(new Event(el.tagName === "SELECT" ? "change" : "input", { bubbles: true }));
    },
    beside(label) {
      const id = field(label)?.getAttribute("aria-describedby");
      return id ? document.getElementById(id)?.innerText ?? "" : "";
    },
    text: () => document.querySelector("main")?.innerText ?? "",
  };
  return true;
})()`;

async function main() {
  if (!existsSync(path.join(out, "alerts.html"))) throw new Error("console/out/alerts.html does not exist. Build the console first: npm run build");
  const binary = findBrowser();
  if (binary === null) throw new Error("no Chrome found. Set AF_CHROME to one, or put google-chrome on PATH");
  await new Promise((ok) => server.listen(0, "127.0.0.1", ok));
  const browser = await launch(binary);
  try {
    const client = await connect(browser.endpoint);
    const open = async () => {
      reset();
      const { targetId } = await client.send("Target.createTarget", { url: "about:blank" });
      const { sessionId } = await client.send("Target.attachToTarget", { targetId, flatten: true });
      const ask = async (expression) => {
        const { result, exceptionDetails } = await client.send(
          "Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, sessionId);
        if (exceptionDetails) throw new Error(`${expression}: ${exceptionDetails.exception?.description ?? exceptionDetails.text}`);
        return result.value;
      };
      const until = async (expression, what) => {
        for (let i = 0; i < 80; i += 1) {
          if (await ask(expression)) return true;
          await sleep(100);
        }
        wrong.push(what);
        return false;
      };
      const press = async (name) => {
        if (await until(`!!af.button(${JSON.stringify(name)}) && !af.button(${JSON.stringify(name)}).disabled`, `"${name}" cannot be pressed`)) {
          await ask(`af.button(${JSON.stringify(name)}).click()`);
        }
        await sleep(150);
      };
      const type = async (label, value) => {
        await ask(`af.type(${JSON.stringify(label)}, ${JSON.stringify(value)})`);
        await sleep(50);
      };
      const picture = async (name) => {
        for (const width of shots ? [390, 1440] : []) {
          await client.send("Emulation.setDeviceMetricsOverride", { width, height: 2200, deviceScaleFactor: 1, mobile: false }, sessionId);
          await sleep(200);
          const over = await ask("document.documentElement.scrollWidth - innerWidth");
          check(over <= 0, `${name}: the page is ${over} pixels wider than ${width}`);
          const { data } = await client.send("Page.captureScreenshot", { format: "png" }, sessionId);
          mkdirSync(shots, { recursive: true });
          writeFileSync(path.join(shots, `${name}-${width}.png`), Buffer.from(data, "base64"));
        }
      };
      await client.send("Page.navigate", { url: `http://127.0.0.1:${server.address().port}/alerts` }, sessionId);
      for (let i = 0; i < 100 && !(await ask(`document.readyState === "complete" && ${IN_PAGE} && !!af.field("Workflow file")`)); i += 1) {
        await sleep(100);
      }
      if (!(await ask(`!!window.af?.field("Workflow file")`))) throw new Error("the Alerts page never showed its form");
      return { ask, until, press, type, picture };
    };

    // A refused value.
    let page = await open();
    await page.type("Workflow file", ".github/workflows/antifailure.yml");
    await page.press("Save");
    await page.until(`/such as antifailure.yml, without its folder/.test(af.beside("Workflow file"))`,
      "a refused workflow file is not explained beside its field");
    check(!/invalid_format|"path"/.test(await page.ask("af.text()")), "a refused workflow file is shown as JSON");
    await page.picture("refused");
    await page.type("Workflow file", "checks.yml");
    check(!/without its folder/.test(await page.ask(`af.beside("Workflow file")`)), "the refusal stays after the field was changed");

    // A job that went silent, and one that never began.
    const notes = await page.ask(`[...document.querySelectorAll("main tbody")][0].innerText`);
    check(notes.split("id-token").length === 2, "only the run that never began is told about the id-token permission");
    check(/went silent/.test(notes), "a run that went silent is not said to have");

    // Two signing secrets, and an address that has none.
    page = await open();
    const add = async (kind, label, address) => {
      await page.type("Send results to", kind);
      await page.type(label, address);
      await page.press("Add");
      await page.until(`af.field(${JSON.stringify(label)})?.value === ""`, `${address} was not added`);
    };
    await add("webhook", "Address", "https://one.example/hook-aaaa");
    await page.until(`af.text().includes("secret-of-c0")`, "the signing secret is not shown");
    await add("webhook", "Address", "https://two.example/hook-bbbb");
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    await page.picture("secrets");
    let text = await page.ask("af.text()");
    for (const [secret, name] of [["secret-of-c0", "It is for one.example, ending in aaaa"], ["secret-of-c1", "It is for two.example, ending in bbbb"]]) {
      check(text.includes(secret), `${secret} is gone after another address was added`);
      check(text.includes(name), `the page does not say "${name}"`);
    }
    await page.ask(`(() => { const s = document.getElementById("repository"); s.value = "harbor/website"; s.dispatchEvent(new Event("change", { bubbles: true })); })()`);
    await page.until(`af.text().includes("Nobody is told yet")`, "the other repository was not opened");
    text = await page.ask("af.text()");
    check(text.includes("secret-of-c0") && text.includes("of harbor/ledger"), "another repository takes away a secret that was not copied");
    await page.press("I have it");
    text = await page.ask("af.text()");
    check(!text.includes("secret-of-c0") && text.includes("secret-of-c1"), "I have it takes away its own secret and no other");

    // Two people. The other one saves while this page is open.
    page = await open();
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    timer = { ...timer, time: "04:00" };
    await page.press("Send a test");
    await page.until(`af.field("Time").value === "04:00"`, "a form nobody changed does not follow what is saved");

    // The person who saved last may no longer start runs. The next one opens the
    // page, reads that, and saves the same timer.
    page = await open();
    const same = JSON.stringify(timer);
    mayStart = false;
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    await page.until(`/Somebody who may has to save it again/.test(af.text())`, "the page does not say that somebody has to save it again");
    await page.press("Save");
    await page.until(`/Saved\\./.test(af.text()) && !/has to save it again/.test(af.text())`, "an unchanged timer cannot be saved again");
    check(saves.length === 1 && mayStart && JSON.stringify(timer) === same, `the save that arrived is ${JSON.stringify(saves)}`);

    // Typed while the save is on its way.
    await page.type("Time", "03:00");
    slowSave = 800;
    await page.press("Save");
    await page.type("Workflows", "pay, late");
    await page.until(`/Saved\\./.test(af.text())`, "the slow save did not end");
    slowSave = 0;
    await sleep(300);
    check(await page.ask(`af.field("Workflows").value === "pay, late" && af.field("Time").value === "03:00"`), "what was typed during a save is gone");
    check(!/Somebody changed/.test(await page.ask("af.text()")), "what was typed during a save is taken for somebody else's change");

    // The save arrives and its answer does not, so the person presses it again.
    page = await open();
    await page.type("Time", "03:30");
    loseAnswer = true;
    await page.press("Save");
    await page.until(`!af.button("Save").disabled`, "Save stays closed after an answer that was lost");
    check(timer.time === "03:30", "the save whose answer was lost did not arrive");
    await page.press("Save");
    await page.until(`!/nothing was saved|Somebody changed|not saved/.test(af.text())`, "a save that arrived is said not to have");
    check(await page.ask(`af.field("Time").value === "03:30"`), "the saved time is not in the form");
    page = await open();
    timer = null;
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    loseAnswer = true;
    await page.press("Turn on");
    await page.until(`!!af.button("Turn on") && !af.button("Turn on").disabled`, "Turn on stays closed after an answer that was lost");
    await page.press("Turn on");
    await page.until(`!!af.button("Turn off") && !/nothing was saved|Somebody changed|not saved/.test(af.text())`,
      "a timer that was turned on is said not to have been");

    // A reload that was asked for before the save is there before its answer.
    page = await open();
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    slow = 500;
    await page.press("Send a test");
    slowSave = 1200;
    await page.type("Time", "07:00");
    await page.press("Save");
    await sleep(600);
    slow = 1500;
    await page.until(`/Saved\\./.test(af.text())`, "the save during a reload did not end");
    check(!/Somebody changed/.test(await page.ask("af.text()")), "an older reload makes this person's save somebody else's");
    await sleep(slow + 300);
    slow = 0;
    slowSave = 0;

    // Two people again, with a change in the form.
    page = await open();
    await add("slack", "Address of the incoming webhook", "https://hooks.slack.com/services/T0/B0/cccc");
    await page.type("Workflows", "pay, refund");
    timer = { ...timer, time: "05:00" };
    await page.press("Save");
    await page.until(`/It now runs at 05:00/.test(af.text())`, "somebody else's change is not said");
    check(timer.time === "05:00" && saves.length === 0, "somebody else's change was written over");
    check(await page.ask(`af.field("Workflows").value === "pay, refund"`), "what this person typed is gone");
    check(await page.ask(`af.button("Save").disabled`), "Save is offered before the person has chosen");
    await page.picture("changed");
    await page.press("Keep my changes");
    slow = 1500;
    await page.press("Save");
    await page.until(`/Saved\\./.test(af.text())`, "the chosen changes are not saved");
    check(!/Somebody changed/.test(await page.ask("af.text()")), "before the reload, this person's own save is taken for somebody else's");
    await sleep(slow + 300);
    slow = 0;
    check(timer.time === "05:00" && timer.workflows.join() === "pay,refund", `the timer that was saved is ${JSON.stringify(timer)}`);
    check(!/Somebody changed/.test(await page.ask("af.text()")), "this person's own save is taken for somebody else's");

    await page.type("Time", "06:00");
    timer = null;
    await page.press("Send a test");
    await page.until(`/It is now off/.test(af.text())`, "a timer that somebody turned off is not said");
    await page.press("Use what is saved");
    check(await page.ask(`!af.button("Turn off") && !!af.button("Turn on")`), "what is saved is not what the form shows");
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
for (const line of wrong) console.error(`alerts: ${line}`);
if (wrong.length > 0) process.exit(1);
console.log("alerts: a refused value, two secrets, two people, a save again, a slow one, a lost answer and two silent runs");
process.exit(0);
