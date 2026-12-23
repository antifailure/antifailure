// Whose window it is. An application that opens a help site or somebody's sign in
// page shows a window of the same kind as its own, and what this inspection types
// and presses is meant for the application only.

/** ownPlaces answers whether an address belongs to the application: the folder or
 *  the origin its first window came from, and the backend it was given. A port is
 *  part of an origin. Two programs on one machine are two owners. */
export function ownPlaces(first: string, backends: readonly string[]): (address: string) => boolean {
  const origin = (a: string): string | undefined => { try { const u = new URL(a); return u.protocol === 'file:' ? undefined : `${u.protocol}//${u.host}`; } catch { return undefined; } };
  // As addresses and not as paths, which are written differently on each system.
  // Reading one as an address has already followed every .. in it.
  const folder = (a: string): string | undefined => { try { const u = new URL(a); return u.protocol === 'file:' ? `${u.host}${u.pathname.slice(0, u.pathname.lastIndexOf('/') + 1)}` : undefined; } catch { return undefined; } };
  const own = new Set([first, ...backends].map(origin).filter((o): o is string => o !== undefined)); const home = folder(first);
  return (address) => {
    // Made by the application itself, with nobody's address on it.
    if (address.startsWith('data:') || /^blob:(?:file|null)/.test(address)) return true;
    if (address.startsWith('blob:')) return own.has(origin(address.slice(5)) ?? '');
    const at = folder(address);
    if (at !== undefined) return home !== undefined && at.startsWith(home);
    const o = origin(address);
    return o !== undefined && own.has(o);
  };
}
/** nobodys is a window that has no page yet, which is not somebody else's. */
export const nobodys = (address: string): boolean => address === '' || address === 'about:blank' || address.startsWith('devtools:') || address.startsWith('chrome-extension:');
