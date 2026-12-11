// net::ERR_NETWORK_CHANGED is raised by Chromium when the host's network
// interfaces change while a navigation is in flight: a Docker network or
// container started by a parallel test on a CI runner, a VPN connecting,
// Docker starting on a laptop. The request itself is fine and a plain retry
// succeeds, so this module retries exactly that error and fails fast on
// anything else. retries counts attempts after the first, so the total is
// one plus retries.

export const NETWORK_CHANGED_RETRIES = 3;

export function isNetworkChanged(error: unknown): boolean {
  return error instanceof Error && error.message.includes('net::ERR_NETWORK_CHANGED');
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
        // Every attempt failed with net::ERR_NETWORK_CHANGED, so surface the
        // last error's message with the total attempt count, and chain it as
        // the cause so nothing is lost.
        throw new Error(
          `${lastError.message} (ERR_NETWORK_CHANGED persisted across ${attempts} attempts)`,
          { cause: lastError },
        );
      }
      // pauseMs multiplied by the attempt number: 400, 800, 1200, and so on.
      await sleep(pauseMs * attempts);
    }
  }
}
