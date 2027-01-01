// Windows for tests, opened the way an inspection opens them.
//
// The client waits for a window and for a tab without end. On a busy Windows machine a
// browser that had just started opened neither, and test/ui_map.test.ts waited until its
// job was stopped after half an hour, with nothing in the log that named it. With these a
// window that does not come is tried once more, and then the test fails and says so.
import type { Browser, BrowserContext, BrowserContextOptions, Page } from 'playwright';
import { limitCalls, ofTheBrowser, openWindow } from '../../src/ui/limit.ts';
import { Watch } from '../../src/ui/watch.ts';

/** windowOf opens a window with one tab. */
export const windowOf = (browser: Browser, options?: BrowserContextOptions): Promise<{ c: BrowserContext; pw: Page }> =>
  openWindow(() => browser.newContext(options), async (c, step) => ({ c, pw: await step('opening a tab', c.newPage()) }));

/** watchedWindow opens one that is listened to, with a limit on every call to its tab. */
export const watchedWindow = (browser: Browser): Promise<{ pw: Page; watch: Watch; close: () => Promise<void> }> =>
  openWindow(() => browser.newContext(), async (c, step) => {
    const pw = await step('opening a tab', c.newPage()); limitCalls(pw);
    return { pw, watch: await step('listening to a tab', Watch.attach(c, pw)), close: () => c.close() };
  });

/** emptyWindow opens a window without a tab, for a test that gets it ready first. */
export const emptyWindow = (browser: Browser, options?: BrowserContextOptions): Promise<BrowserContext> => openWindow(() => browser.newContext(options), async (c) => c);

/** tabOf opens a tab in a window that is there. It is not tried twice, because the
 *  window may have been made ready for the first one. */
export const tabOf = (c: BrowserContext): Promise<Page> => ofTheBrowser('opening a tab', c.newPage());
