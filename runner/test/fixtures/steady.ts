import type { Page } from 'playwright';
import { retryNetworkChange } from '../../src/navigate.ts';

/** steady loads a page again when a Docker network came or went on the machine
 *  under it, as the inspection does for the pages it opens itself. Any other
 *  failure of a load stays a failure. */
export function steady(pw: Page): Page {
  const go = pw.goto.bind(pw);
  pw.goto = (url, how) => retryNetworkChange(() => go(url, how));
  return pw;
}
