// net::ERR_NETWORK_CHANGED is raised by Chromium when the host's network
// interfaces change while a navigation is in flight: a Docker network or
// container started by a parallel test on a CI runner, a VPN connecting,
// Docker starting on a laptop. The request itself is fine and a plain retry
// succeeds, so this module retries exactly that error and fails fast on
// anything else. retries counts attempts after the first, so the total is
// one plus retries.
//
// A navigation that a press or a form started cannot be retried here, because
// what it sent may have arrived. It is reported as lost instead.

/** MACHINE names the errors a browser gives when it dropped a request because the
 *  network of the machine it runs on changed, as it does whenever another job starts or
 *  stops a container. The application did nothing, and its next visitor gets the page. */
export const MACHINE = /ERR_(?:NETWORK_CHANGED|INTERNET_DISCONNECTED)/;

/** PageLost is thrown where a page would be read that this machine lost. */
export class PageLost extends Error {
  constructor(error: string) { super(pageLost(error)); }
}

/** pageLost is what a report says about a page that was lost that way. */
export function pageLost(error: string): string {
  const name = MACHINE.exec(error)?.[0] ?? 'ERR_NETWORK_CHANGED';
  return `The network of the machine that ran this check ${name === 'ERR_INTERNET_DISCONNECTED' ? 'was gone' : 'changed'} ` +
    `while a page was loading (net::${name}). ` +
    `This says nothing about the application. Run the check again.`;
}

export const NETWORK_CHANGED_RETRIES = 3;

export function isNetworkChanged(error: unknown): boolean {
  return error instanceof Error && MACHINE.test(error.message);
}

export async function retryNetworkChange<T>(
  attempt: () => Promise<T>,
  options: {
    retries?: number;
    pauseMs?: number;
    sleep?: (ms: number) => Promise<void>;
  } = {},
): Promise<T> {
  const retries = options.retries ?? NETWORK_CHANGED_RETRIES;
  const pauseMs = options.pauseMs ?? 400;
  const sleep = options.sleep ?? ((ms: number) => new Promise((resolve) => setTimeout(resolve, ms)));

  let attempts = 0;
  let lastError: Error | undefined;

  for (;;) {
    attempts += 1;
    try {
      return await attempt();
    } catch (error) {
      lastError = error instanceof Error ? error : new Error(String(error));
      if (!isNetworkChanged(error)) {
        // Not the transient network error: rethrow at once with no retry.
        throw error;
      }
      if (attempts - 1 >= retries) {
        // Every attempt failed with a network error of the machine, so surface the
        // last error's message with the total attempt count, and chain it as
        // the cause so nothing is lost.
        throw new Error(
          `${lastError.message} (${MACHINE.exec(lastError.message)![0]} persisted across ${attempts} attempts)`,
          { cause: lastError },
        );
      }
      // pauseMs multiplied by the attempt number: 400, 800, 1200, and so on.
      await sleep(pauseMs * attempts);
    }
  }
}

/** Keep the application's base path even when the route starts with a slash. */
export function joinURL(base: string, path: string): string {
  if (/^https?:\/\//.test(path)) return path;
  return base.replace(/\/+$/, '') + '/' + path.replace(/^\/+/, '');
}
