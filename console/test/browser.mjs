// A headless Chrome over the DevTools protocol, for the checks in this
// directory that need a real render. No dependency: Node has a WebSocket client
// built in, the same approach as tools/preview/shots.mjs.

import { spawn } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, rmSync } from "node:fs";
import os from "node:os";
import path from "node:path";

// AF_LAYOUT_LAUNCH_MS exists for layout.test.mjs, which drives layout.mjs
// against a fake browser to prove a failed launch ends the run.
const LAUNCH_MS = Number(process.env.AF_LAYOUT_LAUNCH_MS) || 20_000;
const ANSWER_MS = 30_000;

/** A Chrome to drive: named, on PATH, or the newest one Playwright cached. */
export function findBrowser() {
  if (process.env.AF_CHROME) return process.env.AF_CHROME;
  for (const dir of (process.env.PATH ?? "").split(path.delimiter)) {
    for (const name of ["google-chrome", "google-chrome-stable", "chromium", "chromium-browser"]) {
      const full = path.join(dir, name);
      if (existsSync(full)) return full;
    }
  }
  const caches = [
    path.join(os.homedir(), "Library", "Caches", "ms-playwright"),
    path.join(os.homedir(), ".cache", "ms-playwright"),
  ];
  for (const cache of caches) {
    if (!existsSync(cache)) continue;
    const builds = readdirSync(cache)
      .filter((name) => /^chromium-\d+$/.test(name))
      .sort((a, b) => Number(b.split("-")[1]) - Number(a.split("-")[1]));
    for (const build of builds) {
      for (const tail of [
        ["chrome-mac-arm64", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"],
        ["chrome-mac", "Google Chrome for Testing.app", "Contents", "MacOS", "Google Chrome for Testing"],
        ["chrome-linux64", "chrome"],
        ["chrome-linux", "chrome"],
      ]) {
        const full = path.join(cache, build, ...tail);
        if (existsSync(full)) return full;
      }
    }
  }
  return null;
}

const STARTS = 3;

/** A Chrome that is up. On a busy machine one sometimes hangs while it starts and
 *  the next one comes up at once, so a start that failed is made again from new. */
export async function launch(binary) {
  for (let turn = 1; ; turn++) {
    try {
      return await start(binary);
    } catch (error) {
      if (turn === STARTS) throw error;
      console.error(`start ${turn} of ${STARTS} failed, starting another: ${error.message}`);
    }
  }
}

async function start(binary) {
  const profile = mkdtempSync(path.join(os.tmpdir(), "af-console-layout-"));
  const child = spawn(
    binary,
    [
      "--headless=new",
      "--remote-debugging-port=0",
      `--user-data-dir=${profile}`,
      "--no-first-run",
      "--no-default-browser-check",
      "--no-sandbox",
      "--hide-scrollbars",
      // Without it Chrome asks macOS for its key in the login keychain. A window
      // asks the person at the Mac for their password and the check hangs.
      "--use-mock-keychain",
      "about:blank",
    ],
    { stdio: ["ignore", "ignore", "pipe"] },
  );
  // Waits for the process to be gone before removing its profile, because a
  // browser still flushing into the directory makes the removal fail.
  async function close() {
    if (child.exitCode === null && child.signalCode === null) {
      const gone = new Promise((resolve) => child.once("exit", resolve));
      child.kill("SIGKILL");
      await gone;
    }
    rmSync(profile, { recursive: true, force: true, maxRetries: 5 });
  }
  let endpoint;
  try {
    endpoint = await new Promise((resolve, reject) => {
      let seen = "";
      const timer = setTimeout(
        () => reject(new Error(`the browser never announced a debugging port: ${seen.slice(-400)}`)),
        LAUNCH_MS,
      );
      child.stderr.on("data", (chunk) => {
        seen += chunk.toString();
        const match = seen.match(/DevTools listening on (ws:\/\/\S+)/);
        if (match) {
          clearTimeout(timer);
          resolve(match[1]);
        }
      });
      child.on("exit", (code) => {
        clearTimeout(timer);
        reject(new Error(`the browser exited with ${code}: ${seen.slice(-400)}`));
      });
    });
  } catch (error) {
    // A browser that never announced a port is still running and still holds
    // its stderr pipe open. Left alive, it kept the whole script alive after
    // the failure was printed, and the www job sat silent until its own
    // timeout cancelled it, which reads as a slow job rather than a refusal.
    await close();
    throw error;
  }
  return { endpoint, close };
}

export function connect(url) {
  return new Promise((resolve, reject) => {
    const socket = new WebSocket(url);
    const pending = new Map();
    let nextId = 1;
    socket.addEventListener("message", (event) => {
      const message = JSON.parse(event.data);
      if (message.id === undefined) return;
      const waiting = pending.get(message.id);
      if (!waiting) return;
      pending.delete(message.id);
      if (message.error) waiting.reject(new Error(message.error.message));
      else waiting.resolve(message.result);
    });
    socket.addEventListener("error", () => reject(new Error("the browser socket failed")));
    socket.addEventListener("open", () =>
      resolve({
        send(method, params = {}, sessionId) {
          const id = nextId++;
          socket.send(JSON.stringify({ id, method, params, ...(sessionId ? { sessionId } : {}) }));
          return new Promise((ok, bad) => {
            // A browser that stops answering is said so. Without this the call
            // never settles, and the check sits silent until its job is cancelled.
            const timer = setTimeout(() => {
              pending.delete(id);
              bad(new Error(`the browser did not answer ${method} within ${ANSWER_MS / 1000} seconds`));
            }, ANSWER_MS);
            pending.set(id, {
              resolve: (value) => (clearTimeout(timer), ok(value)),
              reject: (error) => (clearTimeout(timer), bad(error)),
            });
          });
        },
        close: () => socket.close(),
      }),
    );
  });
}

export const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
