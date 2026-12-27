#!/usr/bin/env node
// The link under a problem opens the recording at the second it names, for
// somebody who has to sign in first as well.
//
// The recording is a real one, made by the runner: a white page that turns red
// at the second in RED. So the video is asked for its own colour, and a player
// that opens at the wrong place cannot pass. It fails when it could not look.
//
//   node test/recording.mjs
//   AF_RECORDING_SHOTS=<dir>            the player on a phone and on a laptop

import { createServer } from "node:http";
import { existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { connect, findBrowser, launch, sleep } from "./browser.mjs";
import { sendFile } from "./export.mjs";
import { session } from "./steady-fixture.mjs";

const here = path.dirname(fileURLToPath(import.meta.url));
const out = process.env.AF_LAYOUT_OUT ? path.resolve(process.env.AF_LAYOUT_OUT) : path.resolve(here, "..", "out");
const film = readFileSync(path.join(here, "recording-fixture.webm"));
const RED = JSON.parse(readFileSync(path.join(here, "recording-fixture.json"), "utf8")).redAt;

const id = (n) => `0b9f6a52-1111-4222-8333-44445555000${n}`;
const RUN = id(0);
const LINK = `/runs?run=${RUN}&file=${id(1)}&at=${RED}`;
const file = (n, more = {}) => ({ id: id(n), kind: "video", step: null, workflow: "Pay for an order", content_type: "video/webm",
  size_bytes: film.length, sha256: "ab".repeat(32), retained: true, expires_at: new Date(Date.now() + 9e8).toISOString(), ...more });
const answers = {
  "runs.get": { id: RUN, state: "failed", kind: "agents", repository: "acme/shop", env_id: "af-1", branch: "pay", pull_request: 7,
    started_at: new Date().toISOString(), finished_at: new Date().toISOString() },
  "runs.verdicts": [],
  "runs.artifacts": [file(1), file(2, { retained: false }), file(3), file(4, { kind: "screenshot", content_type: "image/png" })],
};

let signedIn = false;
const ranges = [];
const server = createServer((req, res) => {
  const url = new URL(req.url ?? "/", "http://fixture");
  const json = (status, body) => { res.writeHead(status, { "content-type": "application/json" }); res.end(JSON.stringify(body)); };
  if (url.pathname === "/auth/session") return json(200, signedIn ? session : { signedIn: false });
  if (url.pathname === "/auth/github") {
    signedIn = true;
    res.writeHead(302, { location: url.searchParams.get("redirect_to") === LINK ? LINK : "/" });
    return res.end();
  }
  if (url.pathname === `/v1/artifacts/${id(1)}`) {
    const [, from, to] = /^bytes=(\d+)-(\d*)$/.exec(req.headers.range ?? "") ?? [];
    ranges.push(req.headers.range ?? "all");
    const start = Number(from ?? 0); const end = to ? Number(to) : film.length - 1;
    res.writeHead(from === undefined ? 200 : 206, {
      "content-type": "video/webm", "accept-ranges": "bytes", "content-length": end - start + 1, "x-content-type-options": "nosniff",
      "content-security-policy": "default-src 'none'; sandbox", "cache-control": "private, no-store",
      ...(from === undefined ? {} : { "content-range": `bytes ${start}-${end}/${film.length}` }),
    });
    return res.end(film.subarray(start, end + 1));
  }
  if (url.pathname.startsWith("/v1/artifacts/")) return json(410, { error: "gone" });
  if (url.pathname.startsWith("/trpc/")) {
    const names = url.pathname.slice(6).split(",");
    const data = names.map((n) => ({ result: { data: answers[n] ?? null } }));
    return json(200, url.searchParams.has("batch") ? data : data[0]);
  }
  return sendFile(out, url.pathname, res);
});

const READ = `(() => { const v = document.querySelector("video"); return {
  text: document.body.innerText, github: [...document.querySelectorAll("a")].map((a) => a.getAttribute("href")).find((h) => h?.startsWith("/auth/github")) ?? null,
  video: v && v.readyState >= 2 && !v.seeking ? { at: v.currentTime, ready: v.readyState, paused: v.paused, wide: v.getBoundingClientRect().width } : null,
  over: document.documentElement.scrollWidth - innerWidth }; })()`;
const COLOUR = (s) => `new Promise((ok) => { const v = document.querySelector("video"); v.onseeked = () => { const c = document.createElement("canvas"); c.width = c.height = 1;
  const x = c.getContext("2d"); x.drawImage(v, v.videoWidth / 2, v.videoHeight / 2, 1, 1, 0, 0, 1, 1); const [r, g] = x.getImageData(0, 0, 1, 1).data; ok(r > 180 && g < 90 ? "red" : "not red"); };
  v.currentTime = ${s}; })`;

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
    const evaluate = async (tab, expression) => (await client.send("Runtime.evaluate", { expression, returnByValue: true, awaitPromise: true }, tab)).result.value;
    const open = async (to, done) => {
      const { targetId } = await client.send("Target.createTarget", { url: "about:blank" });
      const { sessionId } = await client.send("Target.attachToTarget", { targetId, flatten: true });
      await client.send("Page.navigate", { url: base + to }, sessionId);
      return { tab: sessionId, seen: await until(sessionId, done) };
    };
    const until = async (tab, done) => {
      let last = { text: "", video: null, github: null, over: 0 };
      for (let i = 0; i < 150; i += 1) {
        await sleep(100);
        last = (await evaluate(tab, READ)) ?? last;
        if (done(last)) break;
      }
      return last;
    };

    const link = LINK;
    const { tab, seen } = await open(link, (v) => v.github);
    const back = seen.github && new URL(seen.github, base).searchParams.get("redirect_to");
    expect(back === link, `the sign in goes back to ${back}, not to ${link}`);
    await evaluate(tab, `document.querySelector('a[href^="/auth/github"]').click()`);
    const played = await until(tab, (v) => v.video && v.video.at > 0);
    expect(played.video && Math.abs(played.video.at - (RED - 3)) < 0.3, `after the sign in the video stands at ${played.video?.at}, not three seconds before ${RED}`);
    expect(played.video?.paused, "the video plays by itself");
    // Less than this and the browser leaves its loading sign over the picture.
    const settled = await until(tab, (v) => v.video?.ready === 4);
    expect(settled.video?.ready === 4, `the video is still loading, at ready state ${settled.video?.ready}`);
    expect(played.text.includes(`0:0${Math.floor(RED)}`), "the page does not say at which second it happened");
    expect(ranges.some((r) => r.startsWith("bytes=")), "the video was not asked for in ranges");
    for (const width of [390, 1280]) {
      await client.send("Emulation.setDeviceMetricsOverride", { width, height: 900, deviceScaleFactor: 1, mobile: width < 500 }, tab);
      await sleep(1_500);
      const now = await evaluate(tab, READ);
      expect(now.over <= 0, `at ${width} the page is ${now.over} pixels too wide`);
      expect(now.video?.wide > width * 0.6 && now.video?.wide <= width, `at ${width} the video is ${now.video?.wide} wide`);
      if (process.env.AF_RECORDING_SHOTS) {
        mkdirSync(process.env.AF_RECORDING_SHOTS, { recursive: true });
        const { data } = await client.send("Page.captureScreenshot", { format: "png" }, tab);
        writeFileSync(path.join(process.env.AF_RECORDING_SHOTS, `recording-${width}.png`), Buffer.from(data, "base64"));
      }
    }
    expect((await evaluate(tab, COLOUR(RED - 3))) === "not red", "the page is already red where the video starts");
    expect((await evaluate(tab, COLOUR(RED))) === "red", "the page is not red at the second the link names");

    const none = (await open(`/runs?run=${RUN}&file=${id(1)}`, (v) => v.video)).seen;
    expect(none.video?.at === 0 && !none.text.includes("The last step happened"), "a link without a second names one");
    for (const [n, says] of [[2, "This recording is gone"], [9, "This recording is gone"], [4, "This recording is gone"], [3, "This recording could not be played"]]) {
      const { seen: it } = await open(`/runs?run=${RUN}&file=${id(n)}&at=2`, (v) => v.text.includes(says));
      expect(it.text.includes(says) && it.text.includes("acme/shop"), `file ${n} does not say "${says}" above the run`);
    }
    // The run is there before its files are, so wait for the line of a file.
    const expires = /expires in \d+d/;
    const plain = (await open(`/runs?run=${RUN}`, (v) => v.text.includes("acme/shop") && expires.test(v.text))).seen;
    expect(!plain.text.includes("Recording\n") && plain.video === null, "a run opened without a file shows a player");
    expect(expires.test(plain.text), "the list does not say when a recording expires");
    answers["runs.artifacts"] = [];
    const empty = (await open(`/runs?run=${RUN}`, (v) => v.text.includes("No recordings"))).seen;
    expect(empty.text.includes("when the space is full"), "a run with no recordings does not say that storage may be full");
  } finally {
    await browser.close();
  }
}

try {
  await main();
} catch (err) {
  wrong.push(`could not look: ${err instanceof Error ? err.message : String(err)}`);
}
server.closeAllConnections();
server.close();
for (const w of wrong) console.error(`recording: ${w}`);
console.log(wrong.length === 0 ? "recording: the link opens the video at the second it names" : `recording: ${wrong.length} wrong`);
process.exit(wrong.length === 0 ? 0 : 1);
