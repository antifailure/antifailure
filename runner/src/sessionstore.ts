// Installs a session bundle into a browser context so the application's auth
// library finds it on every navigation without driving the sign in page.

import type { SessionBundle, SessionItem } from './inbox.ts';

/** Minimal surface a browser context must provide to receive a session. */
export interface SessionTarget {
  addCookies(cookies: ReadonlyArray<{
    name: string;
    value: string;
    url: string;
    sameSite?: 'Lax' | 'Strict' | 'None';
    httpOnly?: boolean;
    secure?: boolean;
    expires?: number;
  }>): Promise<void>;

  addInitScript<Arg>(script: (arg: unknown) => void | Promise<void>, arg?: Arg): Promise<unknown>;
}

/** Validates that baseURL is a web address (http or https). */
function validateBaseURL(baseURL: string): URL {
  let parsed: URL;
  try {
    parsed = new URL(baseURL);
  } catch {
    throw new Error('the environment address is not a web address');
  }
  if (parsed.protocol !== 'http:' && parsed.protocol !== 'https:') {
    throw new Error('the environment address is not a web address');
  }
  return parsed;
}

/** Applies a session bundle to a browser context. */
export async function applySessionBundle(
  target: SessionTarget,
  bundle: SessionBundle,
  baseURL: string,
): Promise<void> {
  const parsed = validateBaseURL(baseURL);
  const isSecure = parsed.protocol === 'https:';

  if (bundle.storage === 'cookie') {
    const cookieItems = bundle.items.filter(
      (item): item is SessionItem & { kind: 'cookie' } => item.kind === 'cookie',
    );
    if (cookieItems.length === 0) {
      throw new Error('the session bundle held nothing to install');
    }
    // host only, no Domain; cookies cannot be port scoped by the web platform,
    // so another port on the same host would see them, which is why the
    // environment address must be the app's own; httpOnly stays false because
    // @supabase/ssr's browser client sets its cookies readable by script, and
    // the application's own browser code reads them.
    await target.addCookies(
      cookieItems.map((item) => ({
        name: item.name,
        value: item.value,
        url: baseURL,
        sameSite: 'Lax' as const,
        httpOnly: false,
        secure: isSecure,
      })),
    );
    return;
  }

  if (bundle.storage === 'local_storage') {
    const storageItems = bundle.items.filter(
      (item): item is SessionItem & { kind: 'local_storage' } => item.kind === 'local_storage',
    );
    if (storageItems.length === 0) {
      throw new Error('the session bundle held nothing to install');
    }
    const itemsArg = storageItems.map((item) => ({ name: item.name, value: item.value }));
    const origin = parsed.origin;
    await target.addInitScript(
      (arg: unknown) => {
        const { origin: expectedOrigin, items } = arg as { origin: string; items: ReadonlyArray<{ name: string; value: string }> };
        if (window.location.origin !== expectedOrigin) {
          return;
        }
        for (const i of items) {
          try {
            window.localStorage.setItem(i.name, i.value);
          } catch {
            // Ignore failures (private mode, quota, etc.) and continue.
          }
        }
      },
      { origin, items: itemsArg },
    );
    return;
  }

  // Should not reach here with valid SessionBundle, but guard anyway.
  throw new Error('the session bundle held nothing to install');
}