// Proves the runner's browser can launch and open a page.
// Runs as: node scripts/probe-browser.mjs from the runner directory.
// Prints exactly one line of JSON to stdout and exits 0 whatever happens.

import { chromium } from 'playwright';

async function main() {
  let executable = '';
  try {
    const browser = await chromium.launch({ headless: true, timeout: 20000 });
    executable = browser.executablePath();
    const page = await browser.newPage();
    await page.goto('about:blank');
    await page.close();
    await browser.close();
    console.log(JSON.stringify({ ok: true, executable }));
  } catch (err) {
    const msg = err instanceof Error ? err.message : String(err);
    const firstLine = msg.split('\n')[0];
    const trimmed = firstLine.slice(0, 300);
    console.log(JSON.stringify({ ok: false, executable, error: trimmed }));
  }
}

main();

