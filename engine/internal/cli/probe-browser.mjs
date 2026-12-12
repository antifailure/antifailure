// Proves the runner's browser can launch and open a page.
// Runs as: node --input-type=module with this script on stdin, from the runner directory.
// Prints exactly one line of JSON to stdout and exits 0 whatever happens.
// The executable is reported even when the launch fails, so the caller can
// inspect the browser's libraries.

import { chromium } from 'playwright';

async function main() {
  let executable = '';
  let browser;
  try {
    // executablePath() lives on the browser type, not on the browser it
    // launched. Asking the browser threw after a successful launch, the catch
    // below never closed it, and node then waited on the open browser until
    // the caller's timeout killed it, which is the 45 seconds doctor spent.
    executable = chromium.executablePath();
    browser = await chromium.launch({ headless: true, timeout: 20000 });
    const page = await browser.newPage();
    await page.goto('about:blank');
    await page.close();
    console.log(JSON.stringify({ ok: true, executable }));
  } catch (err) {
    // A failed launch never assigned executable above. executablePath() does
    // not launch anything, so asking for it here still names the browser the
    // proof is about, and the Go side can inspect its libraries.
    if (!executable) {
      try {
        executable = chromium.executablePath();
      } catch {
        executable = '';
      }
    }
    const msg = err instanceof Error ? err.message : String(err);
    const firstLine = msg.split('\n')[0];
    const trimmed = firstLine.slice(0, 300);
    console.log(JSON.stringify({ ok: false, executable, error: trimmed }));
  } finally {
    // Closed on every path, and the process ends here whatever else is still
    // open, so a probe never waits on a browser it started.
    if (browser) {
      await browser.close().catch(() => {});
    }
  }
}

main().finally(() => process.exit(0));

